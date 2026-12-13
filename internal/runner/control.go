// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/prompt"
)

// ControlCommand applies an action to a row or to the run. The tags
// name the wire fields the web controls POST sends (docs/WEB.md, "API").
type ControlCommand struct {
	Action string `json:"action"`
	Target string `json:"target"`
	Value  string `json:"value"`
}

// ControlRow describes an item available for live control.
type ControlRow struct {
	ID, Label, State, Detail               string
	Weight, Split, Limit, Busy, OK, Failed int
}

// ControlSnapshot contains the current live controls and their history.
type ControlSnapshot struct {
	Reviews, Groups, Agents, Workers, Settings []ControlRow
	History                                    []string
}

// liveControl is guarded by pendingMu, including reads of its limits.
type liveControl struct {
	reviews    map[string]liveReview
	wake       chan struct{}
	paused     bool
	maxLoops   *int
	maxReviews *int
	finishLoop *int
	current    int
	lanes      bool
	seqOpen    bool
	next       []string
	once       []string
}

type liveReview struct {
	disabled bool
	paused   bool
	until    time.Time
	weight   *int
	split    *int
	paths    []string
	skip     bool
}

var errControlsFinished = errors.New("this run has already finished")

// ErrControlsFinished reports whether err refuses a control because the
// run has finished. Callers that answer over a wire map it to a state
// conflict rather than a malformed-request error.
func ErrControlsFinished(err error) bool {
	return errors.Is(err, errControlsFinished)
}

// ControlsFinished reports whether the run has stopped accepting changes and exports.
func (r *Runner) ControlsFinished() bool {
	r.controlJournal.applyMu.Lock()
	defer r.controlJournal.applyMu.Unlock()
	return r.controlJournal.finished
}

// Control applies c to the run and records it in the control history. It returns errControlsFinished once the run has finished.
func (r *Runner) Control(c ControlCommand) error {
	r.controlJournal.applyMu.Lock()
	if r.controlJournal.finished {
		r.controlJournal.applyMu.Unlock()
		return errControlsFinished
	}
	var err error
	switch {
	case c.Action == "reset":
		r.resetSettings()
		r.resetAgentPool()
		r.resetWorkers()
		err = r.scheduleControl(c)
	case strings.HasPrefix(c.Action, "agent-"):
		err = r.agentControl(c)
	case strings.HasPrefix(c.Action, "worker-") || c.Action == "jobs":
		err = r.workerControl(c)
	case strings.HasPrefix(c.Action, "review-") || strings.HasPrefix(c.Action, "group-"),
		c.Action == "pause", c.Action == "resume", c.Action == "finish-loop",
		c.Action == "max-loops", c.Action == "max-reviews", c.Action == "extend":
		err = r.scheduleControl(c)
	default:
		err = r.settingControl(c)
	}
	if err == nil {
		if c.Action == "review-skip" {
			c.Action = "review-skip-once"
		}
		if c.Action == "group-skip" {
			c.Action = "group-skip-once"
		}
		r.recordControl(c)
		r.controlJournal.progress.Add(1)
		defer r.controlJournal.progress.Done()
	}
	r.controlJournal.applyMu.Unlock()
	if err == nil {
		switch c.Action {
		case "runtime", "time-budget", "token-budget", "cost-budget", "reset":
			r.wakeAgentPool()
		default:
			if strings.HasPrefix(c.Action, costRatePrefix) {
				r.wakeAgentPool()
			}
		}
		r.wakeLanes()
		r.progress()
	}
	return err
}

// Controls snapshots the run's live controls, groups, agents, workers, settings, and control history.
func (r *Runner) Controls() ControlSnapshot {
	reviews, settings := r.scheduleRows()
	names := prompt.SetNames()
	groups := make([]ControlRow, 0, len(names))
	for _, name := range names {
		groups = append(groups, ControlRow{ID: name, Label: name, Detail: prompt.DynamicSets[name]})
	}
	r.addReviewAgentDetails(reviews)
	return ControlSnapshot{
		Reviews: reviews, Groups: groups, Agents: r.agentRows(), Workers: r.workerRows(),
		Settings: append(settings, r.settingRows()...), History: r.controlHistory(),
	}
}

func (r *Runner) scheduleControl(c ControlCommand) error {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if strings.HasPrefix(c.Action, "review-") || strings.HasPrefix(c.Action, "group-") {
		if err := r.changeReviewsLocked(c); err != nil {
			return err
		}
	} else {
		switch c.Action {
		case "pause", "resume":
			r.live.paused = c.Action == "pause"
		case "finish-loop":
			loop := max(r.live.current, r.Loops())
			if r.roll != nil {
				loop = max(loop, r.roll.next-1)
			}
			r.live.finishLoop = &loop
		case "max-loops", "max-reviews", "extend":
			n, err := strconv.Atoi(c.Value)
			if err != nil || n < 0 || c.Action == "extend" && n == 0 {
				return fmt.Errorf("invalid %s value %q", c.Action, c.Value)
			}
			switch c.Action {
			case "max-reviews":
				if r.cfg.StackedPRs {
					return errors.New("max-reviews in stacked mode is fixed to preserve layer positions")
				}
				r.live.maxReviews = &n
			case "max-loops":
				r.live.maxLoops = &n
			case "extend":
				limit := r.loopLimitLocked()
				if limit == 0 {
					return errors.New("cannot extend an unlimited run")
				}
				limit = saturatingAdd(max(limit, r.Loops()), n)
				r.live.maxLoops = &limit
				r.live.finishLoop = nil
			}
		case "reset":
			for name, review := range r.live.reviews {
				if review.split != nil {
					r.resizeSplitLocked(name, max(r.cfg.Split[name], 0))
				}
			}
			r.live.reviews = nil
			r.live.paused = false
			r.live.maxLoops, r.live.maxReviews = nil, nil
			r.live.finishLoop = nil
			r.live.next, r.live.once = nil, nil
			for i := range r.pending {
				r.pending[i].skip = false
			}
		}
	}
	return nil
}

func (r *Runner) changeReviewsLocked(c ControlCommand) error {
	action := strings.TrimPrefix(c.Action, "review-")
	if action == "skip" {
		action = "skip-once"
	}
	names := []string{c.Target}
	roster := r.reviewRosterLocked()
	if groupAction, ok := strings.CutPrefix(c.Action, "group-"); ok {
		action = groupAction
		if action == "skip" {
			action = "skip-once"
		}
		switch action {
		case "enable", "disable", "pause", "resume", "pause-for", "skip", "skip-once":
		default:
			return fmt.Errorf("unknown group action %q", c.Action)
		}
		switch c.Target {
		case "all":
			names = roster
		case "project":
			names = r.cfg.Set.ProjectNames()
		default:
			members, ok := prompt.Sets[c.Target]
			if !ok {
				return fmt.Errorf("unknown review group %q", c.Target)
			}
			names = members
		}
		names = slices.DeleteFunc(slices.Clone(names), func(name string) bool {
			return !r.allowedControlReview(name) ||
				r.cfg.StackedPRs && !slices.Contains(r.cfg.Reviews, name)
		})
	}
	if len(names) == 0 {
		return fmt.Errorf("no reviews match %q", c.Target)
	}

	var number int
	var until time.Time
	var paths []string
	switch action {
	case "enable", "disable", "resume", "skip-once":
	case "pause", "pause-for":
		if action == "pause" && c.Value == "" {
			break
		}
		d, err := time.ParseDuration(c.Value)
		if err != nil || d <= 0 {
			return fmt.Errorf("invalid pause duration %q", c.Value)
		}
		until = r.now().Add(d)
	case "weight", "split":
		n, err := strconv.Atoi(c.Value)
		if err != nil || n < 0 || action == "weight" && n > 1000 ||
			action == "split" && (n == 1 || n > r.workerJobsLocked() || !r.live.lanes && r.cfg.Jobs < 2) {
			return fmt.Errorf("invalid review %s %q", action, c.Value)
		}
		number = n
	case "paths":
		if c.Value != "" {
			for path := range strings.SplitSeq(c.Value, ",") {
				if !prompt.PathEntrySafe(path) {
					return fmt.Errorf("invalid review path %q", path)
				}
				paths = append(paths, path)
			}
		}
	case "once", "next", "retry":
	default:
		return fmt.Errorf("unknown review action %q", c.Action)
	}
	for _, name := range names {
		if !slices.Contains(roster, name) {
			return fmt.Errorf("unknown review %q", name)
		}
		if !r.allowedControlReview(name) {
			return fmt.Errorf("%q is outside the available schedule", name)
		}
		review := r.live.reviews[name]
		if r.cfg.StackedPRs {
			switch action {
			case "weight", "split", "once", "next", "retry":
				return errors.New("stacked mode requires stable layer positions")
			case "enable":
				if !slices.Contains(r.cfg.Reviews, name) {
					return fmt.Errorf("%q is outside the stacked schedule", name)
				}
			}
		}
		if action == "paths" && !r.pathsWithinLaunch(paths) {
			return errors.New("review paths must select entries from launch --paths")
		}
		if action == "split" && number > 0 && (len(review.paths) != 0 || len(r.cfg.Paths) != 0) ||
			action == "paths" && len(paths) > 0 && r.splitLocked(name) > 0 {
			return errors.New("review paths and split are mutually exclusive")
		}
		if (action == "once" || action == "next" || action == "retry") && review.disabled {
			return fmt.Errorf("%q is disabled", name)
		}
		if action == "retry" && !r.lastReviewFailed(name) {
			return fmt.Errorf("%q has no latest failed result", name)
		}
	}
	if r.live.reviews == nil {
		r.live.reviews = make(map[string]liveReview)
	}
	for _, name := range names {
		review := r.live.reviews[name]
		switch action {
		case "enable":
			review.disabled = false
			if r.weightLocked(name) == 0 {
				review.weight = new(1)
			}
		case "disable":
			review.disabled = true
			r.removeReviewLocked(name)
		case "pause", "pause-for", "resume":
			review.paused = action == "pause" && until.IsZero()
			review.until = until
		case "weight":
			review.weight = &number
		case "split":
			r.resizeSplitLocked(name, number)
			review.split = &number
		case "paths":
			review.paths = paths
		case "once", "next", "retry":
			if err := r.insertReviewLocked(name, action != "once", action == "next"); err != nil {
				return err
			}
		case "skip-once":
			review.skip = !r.skipReviewLocked(name)
		}
		r.live.reviews[name] = review
	}
	return nil
}

func (r *Runner) pathsWithinLaunch(paths []string) bool {
	if len(paths) == 0 || len(r.cfg.Paths) == 0 {
		return true
	}
	allowed := prompt.PathsNamed(r.cfg.Paths)
	for _, path := range prompt.PathsNamed(paths) {
		if !slices.Contains(allowed, path) {
			return false
		}
	}
	return true
}

func (r *Runner) lastReviewFailed(name string) bool {
	if r.st == nil {
		return false
	}
	r.st.mu.Lock()
	defer r.st.mu.Unlock()
	return r.st.byReview[name].last.Failed()
}

func (r *Runner) reviewRosterLocked() []string {
	names := r.cfg.Set.Names()
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		seen[name] = true
	}
	for _, list := range [][]string{r.cfg.Reviews, r.resume} {
		for _, name := range list {
			if !seen[name] {
				names = append(names, name)
				seen[name] = true
			}
		}
	}
	return slices.DeleteFunc(names, func(name string) bool { return r.cfg.ExcludedReviews[name] })
}

func (r *Runner) weightLocked(name string) int {
	if weight := r.live.reviews[name].weight; weight != nil {
		return *weight
	}
	n := 0
	for _, review := range r.cfg.Reviews {
		if review == name {
			n++
		}
	}
	return n
}

func (r *Runner) splitLocked(name string) int {
	if split := r.live.reviews[name].split; split != nil {
		return *split
	}
	return max(r.cfg.Split[name], 0)
}

func (r *Runner) loopLimitLocked() int {
	if r.live.maxLoops != nil {
		return *r.live.maxLoops
	}
	return r.cfg.MaxLoops
}

func (r *Runner) canOpenLocked(loop int) bool {
	if r.cfg.ResumeBaseLoopLimitReached && r.live.maxLoops == nil {
		return false
	}
	limit := r.loopLimitLocked()
	return (limit <= 0 || loop <= limit) && (r.live.finishLoop == nil || loop <= *r.live.finishLoop)
}

func (r *Runner) reviewLimitLocked() int {
	if r.live.maxReviews != nil {
		return *r.live.maxReviews
	}
	return r.cfg.MaxReviews
}

func (r *Runner) scheduleRows() (reviews, settings []ControlRow) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	busy, pending := make(map[string]int), make(map[string]int)
	positions := make(map[string][]string)
	queueReview := func(review string, index, loop int) {
		pending[review]++
		if len(positions[review]) < controlDetailLimit {
			positions[review] = append(positions[review], fmt.Sprintf("#%d (loop %d)", index+1, r.stackPass(loop)))
		}
	}
	for _, q := range r.taken {
		busy[q.review]++
	}
	next := nextLoopNo(r.Loops())
	now := r.now()
	stackBlocked := ""
	if r.cfg.StackedPRs && len(r.pending) > 0 {
		head := r.pending[0]
		review := r.live.reviews[head.review]
		if paused, _ := review.pauseAt(now); paused && !head.skip && !review.disabled {
			stackBlocked = head.review
		}
	}
	for i, q := range r.pending {
		queueReview(q.review, i, max(r.live.current, next))
	}
	if len(r.pending) == 0 && (r.roll == nil || len(r.roll.queue) == 0) {
		for i, name := range r.resume {
			queueReview(name, i, next)
		}
	}
	waitingForEarlier := make(map[string]bool)
	if r.roll != nil {
		activeLoop := make(map[string]int)
		for _, q := range r.roll.running {
			busy[q.review]++
			if earlier := activeLoop[q.review]; earlier == 0 || earlier > q.loop {
				activeLoop[q.review] = q.loop
			}
		}
		for i, q := range r.roll.queue {
			queueReview(q.review, i, q.loop)
			if earlier := activeLoop[q.review]; earlier > 0 && earlier < q.loop {
				waitingForEarlier[q.review] = true
			}
		}
	}
	var summaries map[string]reviewSummary
	var results map[string]controlReviewResults
	if r.st != nil {
		summaries, results = r.st.reviewControlResults()
	}
	for _, name := range r.reviewRosterLocked() {
		review := r.live.reviews[name]
		weight := r.weightLocked(name)
		summary := summaries[name]
		row := ControlRow{ID: name, Label: name, State: "enabled", Weight: weight, Split: r.splitLocked(name),
			Busy: busy[name], OK: summary.ok, Failed: summary.failed}
		switch {
		case review.disabled || !r.allowedControlReview(name):
			row.State = "disabled"
		case review.paused || now.Before(review.until):
			row.State = "paused"
		case weight == 0:
			row.State = "unscheduled"
		}
		var detail []string
		if n := pending[name]; n > 0 {
			detail = append(detail, fmt.Sprintf("%d pending", n))
		}
		if now.Before(review.until) {
			detail = append(detail, "until "+review.until.Format(time.RFC3339))
		}
		if len(review.paths) > 0 {
			detail = append(detail, strings.Join(review.paths, ", "))
		}
		row.Detail = strings.Join(detail, " · ")
		if n := pending[name]; n > 0 {
			addControlDetail(&row, "Queue positions: "+controlDetailList(positions[name], n))
			switch {
			case r.live.paused:
				addControlDetail(&row, "Waiting: run dispatch paused")
			case review.paused || now.Before(review.until):
				addControlDetail(&row, "Review is paused")
			case stackBlocked != "":
				addControlDetail(&row, "Waiting: paused stack layer "+controlText(stackBlocked))
			case r.roll != nil && r.workerJobsLocked() == 0:
				addControlDetail(&row, "Waiting: all workers drained")
			case r.roll != nil && len(r.workers.lanes) > 0 && !slices.ContainsFunc(r.workers.lanes, func(w liveWorker) bool {
				return w.enabled && !w.paused && w.err == ""
			}):
				addControlDetail(&row, "Waiting: no unpaused worker ready")
			case waitingForEarlier[name]:
				addControlDetail(&row, "An earlier occurrence is still active")
			default:
				addControlDetail(&row, "Waiting for dispatch")
			}
		}
		recorded := results[name]
		if len(recorded.recent) > 0 {
			addControlDetail(&row, "Recorded results")
			for _, res := range recorded.recent {
				addControlDetail(&row, controlResultDetail(res))
			}
		}
		if recorded.conflictCount > 0 {
			for i, branch := range recorded.conflicts {
				recorded.conflicts[i] = controlText(branch)
			}
			addControlDetail(&row, "Branches retained at conflict: "+controlDetailList(recorded.conflicts, recorded.conflictCount))
		}
		reviews = append(reviews, row)
	}
	runState := "running"
	if r.live.paused {
		runState = "paused"
	}
	finish := ControlRow{ID: "finish-loop", Label: "Finish loop"}
	if r.live.finishLoop != nil {
		finish.State, finish.Limit = "pending", *r.live.finishLoop
	}
	settings = []ControlRow{
		{ID: "pause", Label: "Pause", State: runState},
		{ID: "resume", Label: "Resume", State: runState},
		finish,
		{ID: "max-loops", Label: "Max loops", Limit: r.loopLimitLocked()},
		{ID: "max-reviews", Label: "Max reviews", Limit: r.reviewLimitLocked()},
		{ID: "extend", Label: "Extend"},
		{ID: "jobs", Label: "Workers", Limit: r.workerJobsLocked()},
	}
	return reviews, settings
}

func (r *Runner) wakeLanesLocked() {
	if r.live.wake != nil {
		close(r.live.wake)
		r.live.wake = nil
	}
	if r.roll != nil {
		close(r.roll.wake)
		r.roll.wake = make(chan struct{})
	}
}

func (r *Runner) controlWakeLocked() <-chan struct{} {
	if r.live.wake == nil {
		r.live.wake = make(chan struct{})
	}
	return r.live.wake
}

func (r *Runner) dispatchStopped(ctx context.Context) bool {
	return ctx.Err() != nil || r.soft.Load() || r.finish.Load() || r.budgetStop.Load() || r.budgetExhausted() != ""
}

func (r *Runner) waitSchedule(ctx context.Context, wake <-chan struct{}, until time.Time) {
	if r.dispatchStopped(ctx) {
		return
	}
	r.waitDispatchDeadline(ctx, wake, until)
}

// Read the live deadline after capturing wake so a change cannot strand a wait.
func (r *Runner) waitDispatchDeadline(ctx context.Context, wake <-chan struct{}, until time.Time) {
	if runtime := r.liveLimits().runtime; runtime > 0 && r.st != nil {
		until = earlierDeadline(until, r.st.Start.Add(runtime))
	}
	var timer <-chan time.Time
	if !until.IsZero() {
		delay := until.Sub(r.now())
		if delay <= 0 {
			return
		}
		var stop func()
		timer, stop = r.bus.timer(delay)
		defer stop()
	}
	select {
	case <-timer:
	case <-wake:
	case <-ctx.Done():
	}
}

// DispatchPaused reports the live scheduling state, including scheduled resumes.
func (r *Runner) DispatchPaused() bool {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.live.paused
}
