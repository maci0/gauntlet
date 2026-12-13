// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runx"
)

const (
	poolEnabled    = "enabled"
	poolPaused     = "paused"
	poolCooldown   = "cooldown"
	poolAtCapacity = "at capacity"
	poolZeroWeight = "zero weight"
	// poolMode* are poolAgent.mode values set by live control. state()
	// returns them verbatim as the display state, so one spelling serves
	// both: a mode is its state string.
	poolModeDisabled = "disabled"
	poolModeDraining = "draining"
	poolModeRemoved  = "removed"
)

type livePool struct {
	mu      sync.Mutex
	agents  map[string]*poolAgent
	order   []string
	routes  map[string]agentRoute
	changed chan struct{}
}

type poolAgent struct {
	spec agent.Spec
	bin  string

	mode                     string
	pauseUntil, cooldown     time.Time
	weight, limit            int
	budget, failureThreshold int

	busy, ok, failed, streak int
	tokens                   int
	elapsed                  time.Duration
}

type agentRoute struct {
	prefer, pin, exclude, fallback []string
}

// lockPool seeds the zero-value pool from the immutable startup config.
func (r *Runner) lockPool() *livePool {
	p := &r.pool
	p.mu.Lock()
	if p.agents == nil {
		p.agents = make(map[string]*poolAgent)
		p.routes = make(map[string]agentRoute)
		p.changed = make(chan struct{})
		p.restore(r.cfg.Agents, r.cfg.Bin)
	}
	return p
}

// restore keeps retired rows addressable until their leases settle.
func (p *livePool) restore(specs []agent.Spec, bins map[string]string) {
	clear(p.routes)
	for _, a := range p.agents {
		*a = poolAgent{spec: a.spec, bin: a.bin, mode: poolModeRemoved, weight: 1,
			busy: a.busy, ok: a.ok, failed: a.failed, tokens: a.tokens, elapsed: a.elapsed}
	}
	for _, spec := range specs {
		id := spec.Label()
		a := p.agents[id]
		if a == nil {
			a = &poolAgent{mode: poolModeRemoved}
			p.agents[id] = a
			p.order = append(p.order, id)
		}
		if a.mode == poolModeRemoved {
			a.spec, a.bin, a.mode, a.weight = spec, bins[spec.Tool], "", 0
		}
		a.weight++
	}
}

func (r *Runner) resetAgentPool() {
	p := r.lockPool()
	defer p.mu.Unlock()
	r.unavailablePoolAgents = nil
	p.restore(r.cfg.Agents, r.cfg.Bin)
	p.wake()
}

func (p *livePool) wake() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// wakeAgentPool releases waits when a graceful stop changes runner state.
func (r *Runner) wakeAgentPool() {
	p := r.lockPool()
	defer p.mu.Unlock()
	p.wake()
}

func (r *Runner) agentControl(c ControlCommand) error {
	p := r.lockPool()
	defer p.mu.Unlock()
	switch c.Action {
	case "agent-prefer", "agent-pin", "agent-exclude", "agent-fallback":
		if err := r.setAgentRoute(p, c); err != nil {
			return err
		}
	case "agent-add":
		if err := r.addPoolAgent(p, c.Value); err != nil {
			return err
		}
	default:
		a := p.agents[c.Target]
		if a == nil || a.mode == "removed" {
			return fmt.Errorf("unknown agent row %q", c.Target)
		}
		if err := a.control(c, r.now()); err != nil {
			return err
		}
	}
	p.wake()
	return nil
}

func (r *Runner) addPoolAgent(p *livePool, name string) error {
	spec, err := singleAgentSpec(name)
	if err != nil {
		return err
	}
	id := spec.Label()
	old := p.agents[id]
	if old != nil && old.mode != poolModeRemoved {
		return fmt.Errorf("agent %q is already in the pool", id)
	}
	if agent.IsOptIn(spec.Tool) {
		optedIn := false
		for _, configured := range r.cfg.Agents {
			if configured.Tool == spec.Tool {
				optedIn = true
				break
			}
		}
		if !optedIn {
			return fmt.Errorf("agent %q requires startup opt-in", spec.Tool)
		}
	}
	bin := r.cfg.Bin[spec.Tool]
	if bin == "" {
		if err := agent.BinaryError(spec.Tool); err != nil {
			return err
		}
		bin = agent.Binary(spec.Tool)
	}
	bin = runx.LookPathIn(runx.AbsPATH(), bin)
	if bin == "" {
		return fmt.Errorf("agent %q has no installed executable", id)
	}
	if old != nil {
		old.spec, old.bin, old.mode = spec, bin, "" // "" is the enabled mode: no mode set
		return nil
	}
	p.order = append(p.order, id)
	p.agents[id] = &poolAgent{spec: spec, bin: bin, weight: 1}
	return nil
}

func singleAgentSpec(value string) (agent.Spec, error) {
	value = strings.TrimSpace(value)
	// The keyword check folds the way agent.ParseSpecs folds the name
	// (fuzzy.FoldKey): a bare ToLower missed "M" + "I" + combining dot
	// above + "XED", which ParseSpecs then accepted as the "mixed" set,
	// handing a set name back as one unnamed agent.
	switch fuzzy.FoldKey(value) {
	case "", "mixed", "random", "all":
		return agent.Spec{}, fmt.Errorf("expected one named agent, got %q", value)
	}
	if strings.Contains(value, ",") {
		return agent.Spec{}, fmt.Errorf("expected one named agent, got %q", value)
	}
	specs, err := agent.ParseSpecs(value)
	if err != nil {
		return agent.Spec{}, err
	}
	return specs[0], nil
}

func (r *Runner) setAgentRoute(p *livePool, c ControlCommand) error {
	if c.Target != "commit" && c.Target != "conflict" {
		review, ok := r.cfg.Set.Get(c.Target)
		if !ok {
			return fmt.Errorf("unknown review route %q", c.Target)
		}
		c.Target = review.Name
	}
	var ids []string
	seen := make(map[string]bool)
	if strings.TrimSpace(c.Value) != "" {
		for part := range strings.SplitSeq(c.Value, ",") {
			id := strings.TrimSpace(part)
			if a := p.agents[id]; a == nil || a.mode == poolModeRemoved {
				return fmt.Errorf("unknown agent row %q", id)
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	route := p.routes[c.Target]
	switch c.Action {
	case "agent-prefer":
		route.prefer = ids
	case "agent-pin":
		route.pin = ids
	case "agent-exclude":
		route.exclude = ids
	case "agent-fallback":
		route.fallback = ids
	}
	p.routes[c.Target] = route
	return nil
}

func (a *poolAgent) control(c ControlCommand, now time.Time) error {
	switch c.Action {
	case "agent-enable":
		a.mode, a.pauseUntil = "", time.Time{}
	case "agent-disable", "agent-drain", "agent-remove":
		a.mode = map[string]string{"agent-disable": poolModeDisabled, "agent-drain": poolModeDraining, "agent-remove": poolModeRemoved}[c.Action]
		a.pauseUntil = time.Time{}
	case "agent-pause":
		var until time.Time
		if c.Value != "" {
			d, err := time.ParseDuration(c.Value)
			if err != nil || d <= 0 {
				return errors.New("expected a positive pause duration")
			}
			until = now.Add(d)
		}
		a.mode, a.pauseUntil = "paused", until
	case "agent-resume":
		a.mode, a.pauseUntil, a.cooldown, a.streak = "", time.Time{}, time.Time{}, 0
	case "agent-retry":
		if c.Value != "" {
			return errors.New("agent-retry takes no value")
		}
		a.cooldown = time.Time{}
	case "agent-model", "agent-effort":
		spec := a.spec
		if c.Action == "agent-model" {
			spec.Model = c.Value
		} else {
			spec.Effort = c.Value
		}
		// ParseSpecs validates the argv values without launching a probe.
		parsed, err := singleAgentSpec(spec.Label())
		if err != nil {
			return err
		}
		if parsed != spec {
			return errors.New("invalid model or effort")
		}
		a.spec = spec
	case "agent-weight", "agent-limit", "agent-budget", "agent-failure-threshold":
		n, err := strconv.Atoi(c.Value)
		if err != nil || n < 0 {
			return errors.New("expected a nonnegative integer")
		}
		switch c.Action {
		case "agent-weight":
			if n > 10000 {
				return errors.New("weight must be at most 10000")
			}
			a.weight = n
		case "agent-limit":
			a.limit = n
		case "agent-budget":
			a.budget = n
		case "agent-failure-threshold":
			a.failureThreshold = n
			a.streak = 0
		}
	default:
		return fmt.Errorf("unknown agent action %q", c.Action)
	}
	return nil
}

func (a *poolAgent) state(now time.Time) (state string, until time.Time) {
	switch a.mode {
	case poolModeRemoved, poolModeDisabled, poolModeDraining:
		return a.mode, time.Time{} // a mode is its state string
	case "paused":
		if a.pauseUntil.IsZero() || now.Before(a.pauseUntil) {
			return poolPaused, a.pauseUntil
		}
	}
	switch {
	case a.weight == 0:
		return poolZeroWeight, time.Time{}
	case a.budget > 0 && a.tokens >= a.budget:
		return "budget exhausted", time.Time{}
	case a.failureThreshold > 0 && a.streak >= a.failureThreshold:
		return "failure threshold", time.Time{}
	case now.Before(a.cooldown):
		return poolCooldown, a.cooldown
	case a.limit > 0 && a.busy >= a.limit:
		return poolAtCapacity, time.Time{}
	default:
		return poolEnabled, time.Time{}
	}
}

func (r *Runner) agentRows() []ControlRow {
	p := r.lockPool()
	defer p.mu.Unlock()
	now := r.now()
	rows := make([]ControlRow, 0, len(p.order))
	for _, id := range p.order {
		a := p.agents[id]
		state, until := a.state(now)
		if state == "removed" && a.busy == 0 {
			continue
		}
		usage := "n/a"
		if a.tokens > 0 {
			usage = strconv.Itoa(a.tokens)
		}
		if a.budget > 0 {
			usage += "/" + strconv.Itoa(a.budget)
		}
		detail := usage + " tokens"
		if a.failureThreshold > 0 {
			detail += fmt.Sprintf(", %d/%d consecutive failures", a.streak, a.failureThreshold)
		}
		if !until.IsZero() {
			detail += ", available at " + until.Format(time.RFC3339)
		}
		if a.elapsed > 0 {
			detail += "\nMeasured launch time: " + controlDuration(a.elapsed)
		}
		rows = append(rows, ControlRow{ID: id, Label: normalize.Display(a.spec.Label()), State: state,
			Detail: detail, Weight: a.weight, Limit: a.limit, Busy: a.busy, OK: a.ok, Failed: a.failed})
	}
	return rows
}

type agentLease struct {
	id        string
	spec      agent.Spec
	bin       string
	remaining int
	route     string
	active    bool
	elapsed   time.Duration
}

var errPoolStopped = errors.New("stopped waiting for an agent")

// acquireAgent reserves capacity against the same state it used for routing.
// only restricts a same-agent retry to its original row.
func (r *Runner) acquireAgent(ctx context.Context, route string, exclude map[string]bool, only string, review bool) (agentLease, error) {
	firstAttempt := review && only == "" && len(exclude) == 0
	waited := false
	for {
		if err := ctx.Err(); err != nil {
			return agentLease{}, err
		}
		if why := r.costBudgetStop(); why != "" {
			return agentLease{}, fmt.Errorf("%w: %s budget blocks new launches", errPoolStopped, why)
		}
		now := r.now()
		// A soft stop can land between claiming a review and reserving its
		// agent. Let the claim finish if capacity is immediately available.
		stopping := r.finish.Load() || (r.soft.Load() && (waited || !firstAttempt))
		if (waited || review) && (stopping || r.budgetStop.Load() || r.budgetExhausted() != "") {
			return agentLease{}, errPoolStopped
		}
		if review {
			r.pendingMu.Lock()
			if r.live.paused {
				if r.soft.Load() || r.finish.Load() {
					r.pendingMu.Unlock()
					return agentLease{}, errPoolStopped
				}
				wake := r.controlWakeLocked()
				r.pendingMu.Unlock()
				waited = true
				r.waitSchedule(ctx, wake, time.Time{})
				continue
			}
		}
		p := r.lockPool()
		id, wait, until := p.choose(r.seed, now, route, exclude, only, firstAttempt)
		var lease agentLease
		if id != "" {
			a := p.agents[id]
			a.busy++
			lease = agentLease{id: id, spec: a.spec, bin: a.bin, remaining: max(a.budget-a.tokens, 0), route: route, active: true}
		}
		if review {
			r.pendingMu.Unlock()
		}
		if id != "" {
			p.mu.Unlock()
			return lease, nil
		}
		if !wait {
			reason := p.unavailable(now, route, exclude, only)
			p.mu.Unlock()
			return agentLease{}, fmt.Errorf("no eligible agent for %q: %s", route, reason)
		}
		changed := p.changed
		reason := ""
		if review && !waited && r.bus != nil {
			reason = p.unavailable(now, route, exclude, only)
		}
		p.mu.Unlock()
		if r.dispatchStopped(ctx) {
			if err := ctx.Err(); err != nil {
				return agentLease{}, err
			}
			return agentLease{}, errPoolStopped
		}
		if reason != "" {
			r.logReview(0, 0, route, "Waiting for an agent for %q: %s", route, reason)
		}
		waited = true
		clearWait := r.controlActivity.waitForAgent(route)
		r.waitDispatchDeadline(ctx, changed, until)
		clearWait()
	}
}

func (route agentRoute) allows(id string) bool {
	return !slices.Contains(route.exclude, id) &&
		(len(route.pin) == 0 || slices.Contains(route.pin, id) || slices.Contains(route.fallback, id))
}

func (p *livePool) unavailable(now time.Time, name string, exclude map[string]bool, only string) string {
	var reasons []string
	for _, id := range p.order {
		if exclude[id] || (only != "" && id != only) || !p.routes[name].allows(id) {
			continue
		}
		state, _ := p.agents[id].state(now)
		reasons = append(reasons, fmt.Sprintf("%s (%s)", normalize.Display(id), state))
	}
	if len(reasons) == 0 {
		return "route has no remaining candidates"
	}
	return strings.Join(reasons, ", ")
}

func (p *livePool) choose(seed uint64, now time.Time, name string, exclude map[string]bool, only string, pendingReview bool) (id string, wait bool, until time.Time) {
	route := p.routes[name]
	priority := route.prefer
	if len(route.pin) != 0 {
		priority = route.pin
	}
	best, total := len(priority)+len(route.fallback)+2, 0
	var candidates []string
	for _, id := range p.order {
		if exclude[id] || (only != "" && id != only) || !route.allows(id) {
			continue
		}
		fallback := slices.Index(route.fallback, id)
		a := p.agents[id]
		state, readyAt := a.state(now)
		switch state {
		case poolPaused, poolCooldown, poolAtCapacity:
			if only != "" && state == poolPaused && readyAt.IsZero() {
				continue
			}
			wait = true
			if !readyAt.IsZero() && (until.IsZero() || readyAt.Before(until)) {
				until = readyAt
			}
			continue
		case poolModeDisabled, poolModeDraining, poolZeroWeight:
			wait = wait || pendingReview
			continue
		case poolEnabled:
		default:
			continue
		}
		rank := len(priority)
		if index := slices.Index(priority, id); index >= 0 {
			rank = index
		} else if fallback >= 0 {
			rank += 1 + fallback
		} else if len(exclude) != 0 {
			rank += len(route.fallback) + 1
		}
		if rank > best {
			continue
		}
		if rank < best {
			best, total = rank, 0
			candidates = candidates[:0]
		}
		total = saturatingAdd(total, a.weight)
		candidates = append(candidates, id)
	}
	if total > 0 {
		draw := drawIndex(seed, "agent\x00"+name, total)
		for _, id := range candidates {
			draw -= p.agents[id].weight
			if draw < 0 {
				return id, false, time.Time{}
			}
		}
	}
	return "", wait, until
}

// Rate-limit answers are read only from a failed launch's error or last line.
var rateLimitAnswer = regexp.MustCompile(`(?i)\b(?:429\s+too many requests|(?:http|status(?: code)?)\s*[:=]?\s*429|rate[ _-]limit[ _-]exceeded|rate_limit_error|too many requests)\b`)

// Bound delays from untrusted output independently of the retry backoff cap.
const maxProviderCooldown = 24 * time.Hour

const retryAfterPrefix = `(?i)\bretry(?:[ _-]?after|[ _-]?delay| in)["']?(?:\s*[:=]\s*|\s+)["']?`

var (
	retryAfterAnswer = regexp.MustCompile(retryAfterPrefix + `([0-9.]+(?:[a-zµμ]+[0-9.]*)*)(?:\s+(milliseconds?|seconds?|minutes?|hours?|ms|s|m|h))?\b`)
	retryAfterDate   = regexp.MustCompile(retryAfterPrefix + `([a-z]+, [0-9]{2}(?: [a-z]{3} [0-9]{4}|-[a-z]{3}-[0-9]{2}) [0-9:]{8} GMT|[a-z]{3} [a-z]{3} [ 0-9][0-9] [0-9:]{8} [0-9]{4})\b`)
	providerDuration = regexp.MustCompile(`^(?:(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:ns|[uµμ]s|ms|s|m|h))+$`)
)

func explicitRetryDelay(answer string, now time.Time) (time.Duration, bool) {
	if match := retryAfterDate.FindStringSubmatch(answer); match != nil {
		if until, err := http.ParseTime(match[1]); err == nil {
			return min(max(until.Sub(now), 0), maxProviderCooldown), true
		}
	}
	match := retryAfterAnswer.FindStringSubmatch(answer)
	if match == nil {
		return 0, false
	}
	value := strings.ToLower(match[1])
	if !strings.ContainsAny(value, "abcdefghijklmnopqrstuvwxyzµμ") {
		switch strings.ToLower(match[2]) {
		case "ms", "millisecond", "milliseconds":
			value += "ms"
		case "m", "minute", "minutes":
			value += "m"
		case "h", "hour", "hours":
			value += "h"
		default:
			value += "s"
		}
	}
	if !providerDuration.MatchString(value) {
		return 0, false
	}
	delay, err := time.ParseDuration(value)
	if err != nil {
		// A duration with valid syntax can fail to parse if it overflows.
		return maxProviderCooldown, true
	}
	return min(delay, maxProviderCooldown), true
}

func (r *Runner) agentCooldown(pr procResult, route string, now time.Time) (time.Duration, bool) {
	answers := []string{pr.Note}
	if pr.Err != nil {
		answers = append(answers, pr.Err.Error())
	}
	if pr.StreamErr != nil {
		answers = append(answers, pr.StreamErr.Error())
	}
	var delay time.Duration
	var explicit, rateLimited bool
	for _, answer := range answers {
		if d, ok := explicitRetryDelay(answer, now); ok {
			delay, explicit = max(delay, d), true
		}
		rateLimited = rateLimited || rateLimitAnswer.MatchString(answer)
	}
	if explicit {
		return delay, true
	}
	if rateLimited {
		return r.backoff(route, 0), true
	}
	return 0, false
}

func (r *Runner) releaseAgent(lease *agentLease, pr procResult, tokens int, overBudget bool) {
	if !lease.active {
		return
	}
	lease.active = false
	p := r.lockPool()
	defer p.mu.Unlock()
	a := p.agents[lease.id]
	a.busy--
	a.elapsed = addElapsed(a.elapsed, lease.elapsed)
	a.tokens = saturatingAdd(a.tokens, max(tokens, 0))
	switch {
	case pr.Canceled && !overBudget:
	case overBudget || pr.TimedOut || pr.Err != nil || pr.StreamErr != nil || pr.ExitCode != 0:
		a.failed = saturatingAdd(a.failed, 1)
		a.streak = saturatingAdd(a.streak, 1)
		now := r.now()
		// An HTTP-date Retry-After names a wall instant, so its remainder
		// is measured against the wall clock; the cooldown itself is
		// stored on the run clock below, which carries the remainder
		// across an NTP step unchanged.
		if delay, ok := r.agentCooldown(pr, lease.route, r.wallNow()); ok {
			until := now.Add(delay)
			if until.After(a.cooldown) {
				a.cooldown = until
			}
		}
	default:
		a.ok = saturatingAdd(a.ok, 1)
		a.streak = 0
	}
	p.wake()
}
