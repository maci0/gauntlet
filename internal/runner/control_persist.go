// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	applyMu  sync.Mutex  // orders mutations, records, handoffs, and completion
	finished atomic.Bool // set under applyMu
	progress sync.WaitGroup
	mu       sync.Mutex // guards history, and is never held across a publish
	history  []ControlChange
}

const controlHistoryLimit = 64

func controlText(s string) string {
	// Display first: it strips the control bytes that separate an
	// address, so "0@\x120" cleans to "0@0", an email only the pass
	// after Display sees.
	s = normalize.RedactEmails(normalize.Display(normalize.RedactEmails(normalize.RedactHome(runx.RedactSecrets(s)))))
	// The same join hides a credential name from RedactSecrets:
	// "tok\x00en=..." reads "token=..." only once Display stripped the
	// byte, so the secret passes below Display scrub it too.
	s = normalize.RedactEmails(normalize.RedactHome(runx.RedactSecrets(s)))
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

// recordControl runs under applyMu, which keeps the log and the history in one order.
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
	if r.bus != nil {
		r.bus.Publish(Event{Kind: EvLog, Dir: r.cfg.Dir, Text: change.summary(), Control: &change})
	}
	r.controlJournal.mu.Lock()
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
	// Anchor is this process's run-clock anchor (Stats.Start) when the
	// handoff was written, and Elapsed the run's elapsed at the same
	// moment. Duration deadlines below (a review pause, an agent pause or
	// cooldown, a jobs-for window) are wall instants on this process's
	// clock; the successor re-anchors at exec, so it translates them by
	// the anchor shift and judges expiry against its own elapsed. Zero
	// in a handoff written before these fields existed: instants then
	// restore against the successor's wall clock as written.
	Anchor     time.Time                `json:"anchor,omitzero"`
	Elapsed    time.Duration            `json:"elapsed_ns,omitempty"`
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
	// Results are the rows the tokens in Settings leave out. The caller saves
	// these, not a later reading: that one could hold a row whose tokens
	// Settings already counts.
	Results []Result `json:"-"`
	// StackHead, StackHeadTip, and StackPublished are the stack as of the
	// queue: a layer is either still queued or part of it.
	StackHead      string `json:"-"`
	StackHeadTip   string `json:"-"`
	StackPublished int    `json:"-"`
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

// ControlHandoff captures the queue and its live state under the same lock, and
// the results after them: a review that finishes in between is then in both and
// runs again on resume, rather than in neither and lost.
func (r *Runner) ControlHandoff(includeRunning bool) (int, []string, ControlHandoff) {
	r.controlJournal.applyMu.Lock()
	defer r.controlJournal.applyMu.Unlock()
	r.pendingMu.Lock()
	loops := r.Loops()
	h := ControlHandoff{Paused: r.live.paused, MaxReviews: r.live.maxReviews,
		Next: slices.Clone(r.live.next), Once: slices.Clone(r.live.once)}
	if r.st != nil && !r.st.Start.IsZero() {
		h.Anchor = r.st.Start.Round(0)
		h.Elapsed = max(r.now().Sub(r.st.Start), 0)
	}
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
	queue, stackSkips := r.queueSnapshotLocked(includeRunning)
	h.StackSkips = stackSkips
	if len(queue) == 0 {
		queue = slices.Clone(r.resume)
		h.StackSkips = slices.Clone(r.resumeStackSkips)
	}
	h.Workers = r.workersHandoffLocked()
	h.StackHead, h.StackHeadTip, h.StackPublished = r.stack.branch, r.stack.tip, r.stack.published
	r.pendingMu.Unlock()
	h.Pool = r.poolHandoff()
	h.Settings = r.settingsHandoff()
	if r.st != nil {
		h.Results, h.Settings.OtherTokens, h.Settings.OtherThinking = r.st.handoff()
	}
	r.controlJournal.mu.Lock()
	h.History = slices.Clone(r.controlJournal.history)
	r.controlJournal.mu.Unlock()
	return loops, queue, h
}

// SeedOther adds the spend that no carried result accounts for to the stats of
// a directory that gets no runner; New does it for one that does.
func (h ControlHandoff) SeedOther(s *Stats) {
	s.addTokens(h.Settings.OtherTokens, h.Settings.OtherThinking)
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
		review := liveReview{disabled: saved.Disabled, paused: saved.Paused, skip: saved.Skip, until: r.restoreDeadline(h, saved.Until)}
		if !r.cfg.StackedPRs && saved.Weight != nil && *saved.Weight >= 0 && *saved.Weight <= 1000 {
			review.weight = new(*saved.Weight)
		}
		if saved.Split != nil && (*saved.Split == 0 ||
			canSplit && *saved.Split >= 2 && *saved.Split <= MaxLiveJobs && len(r.cfg.Paths) == 0) {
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
		if start := len(r.cfg.Reviews) - len(r.resume); start >= 0 && slices.Equal(r.cfg.Reviews[start:], r.resume) {
			for _, i := range h.StackSkips {
				if i >= 0 && i < len(r.resume) {
					r.resumeStackSkips = append(r.resumeStackSkips, i)
				}
			}
		}
	} else if !r.cfg.StackedPRs {
		restoreQueued := func(src []string, cap int) []string {
			var out []string
			for _, name := range src[:min(len(src), cap)] {
				if r.allowedControlReview(name) && !r.live.reviews[name].disabled {
					out = append(out, name)
				}
			}
			return out
		}
		r.live.next = restoreQueued(h.Next, maxPendingControlItems)
		r.live.once = restoreQueued(h.Once, maxPendingControlItems-len(r.live.next))
	}
	r.restorePool(h)
	r.restoreSettings(h)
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

func (r *Runner) runStart() time.Time {
	if !r.cfg.Started.IsZero() {
		return r.cfg.Started
	}
	if r.st != nil {
		return r.st.Start
	}
	return time.Time{}
}

// restoreInstant translates one persisted duration deadline into this
// process's run clock. The predecessor wrote wall instants on its own run
// clock, anchored at the Anchor its handoff recorded; this process anchors
// at its own start, so the same instant is a different elapsed here. The
// shift between the two anchors is the translation. A handoff with no
// recorded anchor (written before the fields existed) restores instants
// as written. resumeAt never passes through here: it is a wall-clock
// schedule, not a duration from the run start, so a clock step during the
// exec rightly moves it. All anchor arithmetic is wall-only: subtraction
// mixing a monotonic-carrying anchor with a wall reading saturates.
func (r *Runner) restoreInstant(h ControlHandoff, t time.Time) time.Time {
	start := r.runStart()
	if t.IsZero() || h.Anchor.IsZero() || start.IsZero() {
		return t
	}
	return t.Add(start.Round(0).Sub(h.Anchor.Round(0)))
}

// restoreDeadline is restoreInstant for a deadline that has already passed
// on the translated clock: the zero time, so the caller drops it. Expiry
// is judged on the run's elapsed, not the wall reading: a clock stepped
// during the exec shifts every translated deadline with it, and comparing
// to the stepped wall would expire or rearm them all. The judgment point
// is this process's anchor plus the elapsed the predecessor recorded.
func (r *Runner) restoreDeadline(h ControlHandoff, t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	translated := r.restoreInstant(h, t)
	if h.Anchor.IsZero() {
		if !r.now().Before(translated) {
			return time.Time{}
		}
		return translated
	}
	start := r.runStart()
	if !start.IsZero() && !translated.Round(0).After(start.Add(h.Elapsed).Round(0)) {
		return time.Time{}
	}
	return translated
}

func (r *Runner) restoreStackSkipsLocked() {
	for _, i := range r.resumeStackSkips {
		if i >= 0 && i < len(r.pending) {
			r.pending[i].skip = true
		}
	}
	r.resumeStackSkips = nil
}
