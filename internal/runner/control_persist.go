// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runx"
)

// ControlChange describes when a successful live change can first take effect.
type ControlChange struct {
	Action   string `json:"action"`
	Target   string `json:"target,omitempty"`
	Value    string `json:"value,omitempty"`
	Boundary string `json:"boundary"`
	Loop     *int   `json:"effective_loop,omitempty"`
}

type controlJournal struct {
	applyMu  sync.Mutex // orders mutations, records, handoffs, and completion
	finished bool
	progress sync.WaitGroup
	mu       sync.Mutex
	history  []ControlChange
}

const controlHistoryLimit = 64

func controlText(s string) string {
	s = normalize.Display(normalize.RedactEmails(normalize.RedactHome(runx.RedactSecrets(s))))
	// The cap is in code points, as every other text cap in this tree
	// (conflictPathMax, subjectMax): a byte count dropped 600 CJK
	// characters (1800 bytes) that this limit meant to admit.
	if utf8.RuneCountInString(s) > 1024 {
		return ""
	}
	return s
}

func safeControlChange(c ControlCommand) (ControlChange, bool) {
	if key, edit := strings.CutPrefix(c.Action, costRatePrefix); edit || c.Action == "cost-rate" {
		if !edit {
			key = c.Target
		}
		if !validCostKey(key) && (edit || key != "[redacted]") {
			return ControlChange{}, false
		}
		rate, ok := parseCostRate(strings.TrimSpace(c.Value))
		if !ok {
			return ControlChange{}, false
		}
		if controlText(key) != key {
			key = "[redacted]"
		}
		return ControlChange{Action: "cost-rate", Target: key, Value: rate.String(), Boundary: "next dispatch decision"}, true
	}
	boundary := ""
	switch c.Action {
	case "review-enable", "review-weight", "group-enable", "max-reviews", "max-loops", "extend", "finish-loop",
		"adaptive-priority", "reduce-frequency", "skip-unchanged-paths", "stop-unchanged-loops":
		boundary = "loop boundary"
	case "review-once", "review-next", "review-retry", "review-skip-once", "group-skip-once":
		boundary = "one queue occurrence"
	case "review-disable", "review-split", "group-disable", "reset":
		boundary = "unstarted work"
	case "pause", "resume", "resume-at", "review-pause", "review-pause-for", "review-resume",
		"group-pause", "group-pause-for", "group-resume", "review-paths",
		"agent-add", "agent-enable", "agent-disable", "agent-drain", "agent-remove", "agent-pause", "agent-resume",
		"agent-model", "agent-effort", "agent-weight", "agent-limit", "agent-retry", "agent-budget", "agent-failure-threshold",
		"agent-prefer", "agent-pin", "agent-exclude", "agent-fallback", "timeout", "retries", "time-budget", "runtime",
		"token-budget", "cost-budget":
		boundary = "next dispatch decision"
	case "jobs", "jobs-for", "memory-pressure", "worker-drain", "worker-pause", "worker-resume":
		boundary = "next worker assignment"
	default:
		return ControlChange{}, false
	}
	kind, _, _ := strings.Cut(c.Action, "-")
	switch kind {
	case "agent", "group", "review", "worker":
	default:
		c.Target = ""
	}
	switch c.Action {
	case "review-enable", "review-disable", "review-resume", "review-retry", "review-next", "review-once", "review-skip-once",
		"group-enable", "group-disable", "group-resume", "group-skip-once", "agent-enable", "agent-disable", "agent-drain", "agent-resume",
		"agent-remove", "agent-retry", "worker-pause", "worker-resume", "worker-drain", "pause", "resume", "finish-loop", "reset":
		c.Value = ""
	}
	return ControlChange{Action: c.Action, Target: controlText(c.Target), Value: controlText(c.Value), Boundary: boundary}, true
}

func (r *Runner) recordControl(c ControlCommand) {
	change, ok := safeControlChange(c)
	if !ok {
		return
	}
	r.pendingMu.Lock()
	switch c.Action {
	case "max-loops", "extend":
		if n := r.live.maxLoops; n != nil {
			change.Loop = new(0)
			if *n > 0 {
				change.Loop = new(r.stackPass(*n))
			}
		}
	case "finish-loop":
		if n := r.live.finishLoop; n != nil {
			change.Loop = new(r.stackPass(*n))
		}
	case "jobs":
		if r.workers.lanes == nil {
			change.Boundary = "loop boundary"
		}
	}
	r.pendingMu.Unlock()
	r.controlJournal.mu.Lock()
	if r.bus != nil {
		r.bus.Publish(Event{Kind: EvLog, Dir: r.cfg.Dir, Text: change.summary(), Control: &change})
	}
	r.controlJournal.history = append(r.controlJournal.history, change)
	if len(r.controlJournal.history) > controlHistoryLimit {
		r.controlJournal.history = slices.Delete(r.controlJournal.history, 0, 1)
	}
	r.controlJournal.mu.Unlock()
}

func (c ControlChange) summary() string {
	text := c.Action
	if c.Target != "" {
		text += " " + c.Target
	}
	if c.Value != "" {
		text += " = " + c.Value
	}
	if c.Loop != nil && *c.Loop > 0 {
		return fmt.Sprintf("%s (%s %d)", text, c.Boundary, *c.Loop)
	}
	return fmt.Sprintf("%s (%s)", text, c.Boundary)
}

func (r *Runner) controlHistory() []string {
	r.controlJournal.mu.Lock()
	defer r.controlJournal.mu.Unlock()
	var history []string
	for _, c := range r.controlJournal.history {
		history = append(history, c.summary())
	}
	return history
}

// ControlHandoff stores scheduler state and recent history across processes.
type ControlHandoff struct {
	Paused     bool                     `json:"paused,omitempty"`
	MaxLoops   *int                     `json:"max_loops,omitempty"`
	MaxReviews *int                     `json:"max_reviews,omitempty"`
	FinishLoop *int                     `json:"finish_loop,omitempty"`
	Reviews    map[string]reviewHandoff `json:"reviews,omitempty"`
	Next       []string                 `json:"next,omitempty"`
	Once       []string                 `json:"once,omitempty"`
	StackSkips []int                    `json:"stack_skips,omitempty"`
	History    []ControlChange          `json:"history,omitempty"`
	Pool       poolHandoff              `json:"pool,omitzero"`
	Workers    workersHandoff           `json:"workers,omitzero"`
	Settings   settingsHandoff          `json:"settings,omitzero"`
}

type reviewHandoff struct {
	Disabled bool      `json:"disabled,omitempty"`
	Paused   bool      `json:"paused,omitempty"`
	Until    time.Time `json:"until,omitzero"`
	Weight   *int      `json:"weight,omitempty"`
	Split    *int      `json:"split,omitempty"`
	Paths    []string  `json:"paths,omitempty"`
	Skip     bool      `json:"skip,omitempty"`
}

// ControlHandoff captures the queue and its live state under the same lock.
func (r *Runner) ControlHandoff(includeRunning bool) (int, []string, ControlHandoff) {
	r.controlJournal.applyMu.Lock()
	defer r.controlJournal.applyMu.Unlock()
	r.pendingMu.Lock()
	loops := r.Loops()
	h := ControlHandoff{Paused: r.live.paused, MaxReviews: r.live.maxReviews,
		Next: slices.Clone(r.live.next), Once: slices.Clone(r.live.once)}
	if n := r.live.maxLoops; n != nil {
		h.MaxLoops = new(*n)
		if *n > 0 {
			*h.MaxLoops = r.stackPass(*n)
		}
	}
	if n := r.live.finishLoop; n != nil {
		h.FinishLoop = new(r.stackPass(*n))
	}
	for name, review := range r.live.reviews {
		if h.Reviews == nil {
			h.Reviews = make(map[string]reviewHandoff)
		}
		h.Reviews[name] = reviewHandoff{review.disabled, review.paused, review.until,
			review.weight, review.split, slices.Clone(review.paths), review.skip}
	}
	var queue []string
	appendItem := func(q queued) {
		if r.cfg.StackedPRs && q.skip {
			h.StackSkips = append(h.StackSkips, len(queue))
		}
		queue = append(queue, q.review)
	}
	if r.roll != nil {
		running, pending := r.roll.oldestLocked()
		if includeRunning {
			queue = append(queue, running...)
		}
		queue = append(queue, pending...)
	} else {
		if includeRunning {
			for _, q := range r.taken {
				appendItem(q)
			}
		}
		for _, q := range r.pending {
			appendItem(q)
		}
	}
	if len(queue) == 0 {
		queue = slices.Clone(r.resume)
		h.StackSkips = slices.Clone(r.resumeStackSkips)
	}
	h.Workers = r.workersHandoffLocked()
	r.pendingMu.Unlock()
	h.Pool = r.poolHandoff()
	h.Settings = r.settingsHandoff()
	r.controlJournal.mu.Lock()
	h.History = slices.Clone(r.controlJournal.history)
	r.controlJournal.mu.Unlock()
	return loops, queue, h
}

// RemainingLoops resolves the handoff's absolute loop cap against completed loops.
func (h ControlHandoff) RemainingLoops(base, completed int) (remaining int, done bool) {
	limit := base
	if h.MaxLoops != nil && *h.MaxLoops >= 0 {
		limit = *h.MaxLoops
	}
	if n := h.FinishLoop; n != nil && *n >= 0 {
		if *n == 0 {
			return 0, true
		}
		if limit <= 0 || *n < limit {
			limit = *n
		}
	}
	if limit <= 0 {
		return 0, false
	}
	remaining = limit - max(completed, 0)
	return max(remaining, 0), remaining <= 0
}

func (r *Runner) allowedControlReview(name string) bool {
	_, found := r.cfg.Set.Get(name)
	return !r.cfg.ExcludedReviews[name] && (found || slices.Contains(r.cfg.Reviews, name))
}

func (r *Runner) restoreControls(h ControlHandoff) {
	r.live.paused = h.Paused
	if h.MaxLoops != nil && *h.MaxLoops >= 0 {
		r.live.maxLoops = new(*h.MaxLoops)
		if *h.MaxLoops > 0 {
			*r.live.maxLoops = max(*h.MaxLoops-max(r.cfg.ResumeLoops, 0), 0)
			if *r.live.maxLoops == 0 {
				r.live.finishLoop = new(0)
			}
		}
	}
	if n := h.FinishLoop; r.live.finishLoop == nil && n != nil && *n >= 0 {
		r.live.finishLoop = new(max(*n-max(r.cfg.ResumeLoops, 0), 0))
	}
	if !r.cfg.StackedPRs && h.MaxReviews != nil && *h.MaxReviews >= 0 {
		r.live.maxReviews = new(*h.MaxReviews)
	}
	r.restoreWorkers(h.Workers)
	canSplit := !r.cfg.StackedPRs && (r.cfg.Jobs > 1 || r.workers.jobs > 1 || r.resumeWorkers != nil)
	for name, saved := range h.Reviews {
		if !r.allowedControlReview(name) {
			continue
		}
		review := liveReview{disabled: saved.Disabled, paused: saved.Paused, skip: saved.Skip}
		if r.now().Before(saved.Until) {
			review.until = saved.Until
		}
		if !r.cfg.StackedPRs && saved.Weight != nil && *saved.Weight >= 0 && *saved.Weight <= 1000 {
			review.weight = new(*saved.Weight)
		}
		if saved.Split != nil && (*saved.Split == 0 ||
			canSplit && *saved.Split >= 2 && *saved.Split <= maxLiveJobs && len(r.cfg.Paths) == 0) {
			review.split = new(*saved.Split)
		}
		split := r.cfg.Split[name]
		if review.split != nil {
			split = *review.split
		}
		if split == 0 && r.pathsWithinLaunch(saved.Paths) && !slices.ContainsFunc(saved.Paths, func(path string) bool { return !prompt.PathEntrySafe(path) }) {
			review.paths = slices.Clone(saved.Paths)
		}
		if r.live.reviews == nil {
			r.live.reviews = make(map[string]liveReview)
		}
		r.live.reviews[name] = review
	}
	if r.cfg.StackedPRs && len(h.StackSkips) != 0 {
		start := len(r.cfg.Reviews) - len(r.resume)
		if start < 0 || !slices.Equal(r.cfg.Reviews[start:], r.resume) {
			h.StackSkips = nil
		}
		for _, i := range h.StackSkips {
			if i >= 0 && i < len(r.resume) {
				r.resumeStackSkips = append(r.resumeStackSkips, i)
			}
		}
	} else if !r.cfg.StackedPRs {
		for _, name := range h.Next[:min(len(h.Next), maxPendingControlItems)] {
			if r.allowedControlReview(name) && !r.live.reviews[name].disabled {
				r.live.next = append(r.live.next, name)
			}
		}
		for _, name := range h.Once[:min(len(h.Once), maxPendingControlItems-len(r.live.next))] {
			if r.allowedControlReview(name) && !r.live.reviews[name].disabled {
				r.live.once = append(r.live.once, name)
			}
		}
	}
	r.restorePool(h.Pool)
	r.restoreSettings(h.Settings)
	for _, c := range h.History[max(0, len(h.History)-controlHistoryLimit):] {
		change, ok := safeControlChange(ControlCommand{Action: c.Action, Target: c.Target, Value: c.Value})
		if !ok {
			continue
		}
		if c.Action == "jobs" && c.Boundary == "loop boundary" {
			change.Boundary = c.Boundary
		}
		if c.Loop != nil && *c.Loop >= 0 {
			change.Loop = new(*c.Loop)
		}
		r.controlJournal.history = append(r.controlJournal.history, change)
	}
}

// restoreStackSkipsLocked marks carried queue positions after their suffix matches.
func (r *Runner) restoreStackSkipsLocked() {
	for _, i := range r.resumeStackSkips {
		if i >= 0 && i < len(r.pending) {
			r.pending[i].skip = true
		}
	}
	r.resumeStackSkips = nil
}
