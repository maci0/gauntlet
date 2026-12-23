// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/humanize"
)

type runLimits struct {
	timeout, runtime time.Duration
	retries, tokens  int
	cost             int64
}

type liveSettings struct {
	mu     sync.Mutex
	limits *runLimits
	wake   chan struct{}

	cost, costReports, missingCosts int64
	estimatedCost, estimatedReports int64
	costRates                       map[string]costRate
	unpriced                        map[string]unpricedUsage

	resumeAt time.Time
	jobsFor  int
	jobsEnd  time.Time
	baseJobs int
	lastJobs int

	adaptive, frequency, skipPaths, memory bool
	lowMemory                              bool
	memoryKnown                            bool
	stopUnchanged, unchanged               int
	reviews                                map[policyKey]policyResult
}

func (s *liveSettings) wakeChan() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	return s.wake
}

func (s *liveSettings) signalWakeLocked() {
	if s.wake == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *liveSettings) needsPolling() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.resumeAt.IsZero() || s.jobsFor > 0 || s.memory || s.lastJobs != 0
}

func (r *Runner) limitsLocked() runLimits {
	if r.settings.limits != nil {
		return *r.settings.limits
	}
	return runLimits{
		timeout: r.cfg.Timeout, runtime: r.cfg.Runtime,
		retries: r.cfg.Retries, tokens: r.cfg.TokenBudget,
	}
}

func (r *Runner) liveLimits() runLimits {
	r.settings.mu.Lock()
	defer r.settings.mu.Unlock()
	return r.limitsLocked()
}

func (r *Runner) settingControl(c ControlCommand) error {
	if key, ok := strings.CutPrefix(c.Action, costRatePrefix); ok {
		return r.settingCostRate(key, c.Value)
	}
	s := &r.settings
	now := r.now()
	s.mu.Lock()
	defer s.mu.Unlock()

	value := strings.TrimSpace(c.Value)
	limits := r.limitsLocked()
	switch c.Action {
	case "timeout", "time-budget", "runtime":
		d, err := settingDuration(value)
		if err != nil {
			return err
		}
		if c.Action == "timeout" {
			// Zero means no per-attempt cap, which removes the bound a
			// wedged agent is killed by. The flag parser refuses --timeout 0
			// for the same reason; the live setting must not reopen it. The
			// whole-run runtime budget still takes 0 to disable.
			if d == 0 {
				return fmt.Errorf("timeout requires a positive duration, such as 30m")
			}
			limits.timeout = d
		} else {
			limits.runtime = d
		}
	case "retries", "token-budget", "stop-unchanged-loops":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return fmt.Errorf("%s requires a nonnegative integer", c.Action)
		}
		switch c.Action {
		case "retries":
			if n > maxRetriesReruns {
				return fmt.Errorf("retries cannot exceed %d", maxRetriesReruns)
			}
			limits.retries = n
		case "token-budget":
			if int64(n) > maxPlausibleTotal {
				return fmt.Errorf("token budget cannot exceed %d", maxPlausibleTotal)
			}
			limits.tokens = n
		case "stop-unchanged-loops":
			if s.stopUnchanged != n {
				s.stopUnchanged, s.unchanged = n, 0
			}
			return nil
		}
	case "cost-budget":
		cost, ok := parseCostAmount(value)
		if !ok {
			return fmt.Errorf("cost budget requires a nonnegative USD amount in increments of at least 0.000000001")
		}
		limits.cost = cost
	case "resume-at":
		if value == "0" || value == "off" {
			s.resumeAt = time.Time{}
			return nil
		}
		at, err := time.Parse(time.RFC3339, value)
		// A wall schedule is future against the wall clock, not the run
		// clock: after an NTP step the two disagree by the step, and the
		// run clock would refuse a wall-future instant or accept a
		// wall-past one.
		if err != nil || !at.After(r.wallNow()) {
			return fmt.Errorf("resume-at requires a future RFC3339 timestamp or 0")
		}
		s.resumeAt = at
		s.signalWakeLocked()
		return nil
	case "jobs-for":
		if value == "0" || value == "off" {
			s.jobsFor, s.jobsEnd = 0, time.Time{}
			s.signalWakeLocked()
			return nil
		}
		count, duration, found := strings.Cut(value, "@")
		n, countErr := strconv.Atoi(count)
		d, durationErr := settingDuration(duration)
		if !found || countErr != nil || n < 1 || n > maxLiveJobs || durationErr != nil || d == 0 {
			return fmt.Errorf("jobs-for requires N@duration, with 1 to %d jobs and a positive duration, or 0", maxLiveJobs)
		}
		s.jobsFor, s.jobsEnd = n, now.Add(d)
		s.signalWakeLocked()
		return nil
	case "adaptive-priority", "reduce-frequency", "skip-unchanged-paths", "memory-pressure":
		on, err := strconv.ParseBool(value)
		if value == "on" || value == "off" {
			on, err = value == "on", nil
		}
		if err != nil {
			return fmt.Errorf("%s requires on or off", c.Action)
		}
		switch c.Action {
		case "adaptive-priority":
			s.adaptive = on
		case "reduce-frequency":
			s.frequency = on
		case "skip-unchanged-paths":
			s.skipPaths = on
		case "memory-pressure":
			s.memory = on
			if !on {
				s.lowMemory, s.memoryKnown = false, false
			}
			s.signalWakeLocked()
		}
		if !s.adaptive && !s.frequency && !s.skipPaths {
			s.reviews = nil
		}
		return nil
	default:
		return fmt.Errorf("unknown run setting %q", c.Action)
	}
	s.limits = &limits
	return nil
}

// resetSettings restores launch limits while keeping cost rates and consumption.
func (r *Runner) resetSettings() {
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = nil
	s.resumeAt = time.Time{}
	s.jobsFor, s.jobsEnd = 0, time.Time{}
	// The next tick restores launch concurrency if a reduction was applied.
	s.baseJobs = max(r.cfg.Jobs, 1)
	s.adaptive, s.frequency, s.skipPaths, s.memory = false, false, false, false
	s.lowMemory, s.memoryKnown = false, false
	s.stopUnchanged, s.unchanged = 0, 0
	s.reviews = nil
	s.signalWakeLocked()
}

// liveDuration reads a duration typed into the live controls: the syntax the
// duration flags take, so 2d works in both, and the rest of Go's.
func liveDuration(value string) (time.Duration, error) {
	if d, err := humanize.ParseDuration(value); err == nil {
		return d, nil
	}
	return time.ParseDuration(value)
}

func settingDuration(value string) (time.Duration, error) {
	d, err := liveDuration(value)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("expected a nonnegative duration, such as 30m or 0")
	}
	return d, nil
}

const nanosPerDollar = 1_000_000_000

func costString(nanos int64) string {
	whole, fraction := nanos/nanosPerDollar, nanos%nanosPerDollar
	if fraction == 0 {
		return strconv.FormatInt(whole, 10)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%09d", whole, fraction), "0")
}

func (r *Runner) settingRows() []ControlRow {
	now := r.now()
	p := r.lockPool()
	keys := make([]string, 0, len(p.order))
	for _, id := range p.order {
		if a := p.agents[id]; a.mode != "removed" {
			keys = append(keys, costKey(a.spec))
		}
	}
	p.mu.Unlock()

	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	limits := r.limitsLocked()
	resume, jobs := "0", "0"
	if !s.resumeAt.IsZero() {
		resume = s.resumeAt.Format(time.RFC3339Nano)
	}
	if s.jobsFor > 0 && now.Before(s.jobsEnd) {
		jobs = fmt.Sprintf("%d@%s", s.jobsFor, s.jobsEnd.Sub(now))
	}
	memoryDetail := "Pressure signal: n/a"
	if s.memoryKnown {
		memoryDetail = "Pressure signal: normal"
		if s.lowMemory {
			memoryDetail = "Pressure signal: low available memory"
		}
	}
	rows := []ControlRow{
		{ID: "timeout", Label: "Attempt timeout", State: limits.timeout.String()},
		{ID: "retries", Label: "Retries", State: strconv.Itoa(limits.retries)},
		{ID: "time-budget", Label: "Time budget", State: limits.runtime.String()},
		{ID: "token-budget", Label: "Token budget", State: strconv.Itoa(limits.tokens)},
		{ID: "cost-budget", Label: "Cost budget (USD)", State: costString(limits.cost), Detail: s.costDetail(limits.cost)},
		{ID: "resume-at", Label: "Scheduled resume", State: resume},
		{ID: "jobs-for", Label: "Temporary jobs limit", State: jobs, Detail: "N@duration"},
		{ID: "adaptive-priority", Label: "Adaptive priority", State: strconv.FormatBool(s.adaptive)},
		{ID: "reduce-frequency", Label: "Reduce frequency on no changes", State: strconv.FormatBool(s.frequency)},
		{ID: "skip-unchanged-paths", Label: "Skip unchanged paths", State: strconv.FormatBool(s.skipPaths)},
		{ID: "memory-pressure", Label: "Reduce jobs under memory pressure", State: strconv.FormatBool(s.memory), Detail: memoryDetail},
		{ID: "stop-unchanged-loops", Label: "Stop after unchanged loops", State: strconv.Itoa(s.stopUnchanged), Detail: strconv.Itoa(s.unchanged) + " consecutive unchanged"},
	}
	return append(rows, s.costRows(keys)...)
}

// timedActions retains one baseline across overlapping limits. A jobs edit
// supersedes the baseline when it differs from the last limit we applied.
// now is the run clock the jobs window is measured on; wallNow is the wall
// clock resume-at is judged on, because it names a wall instant and the
// run clock does not move when the wall clock steps.
func (s *liveSettings) timedActions(now, wallNow time.Time, jobs int, low, known bool) (resume bool, next int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resume = !s.resumeAt.IsZero() && !wallNow.Before(s.resumeAt)
	if resume {
		s.resumeAt = time.Time{}
	}
	if !now.Before(s.jobsEnd) {
		s.jobsFor, s.jobsEnd = 0, time.Time{}
	}
	if s.memory {
		s.memoryKnown = known
		if known {
			s.lowMemory = low
		}
	}
	if jobs < 1 {
		return resume, jobs
	}
	if s.lastJobs != jobs {
		s.lastJobs, s.baseJobs = 0, jobs
	}
	next = s.baseJobs
	if s.jobsFor > 0 {
		next = min(next, s.jobsFor)
	}
	if s.memory && s.lowMemory {
		next = min(next, max(1, s.baseJobs/2))
	}
	return resume, next
}
