// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
)

// MaxLiveJobs caps live lanes per directory however the count arrives
// (flag, live worker control, or handoff): a lane sizes a slice entry, a
// goroutine, and an agent process. Exported so the CLI --jobs ceiling
// derives from the same constant instead of restating 64, for the same
// drift reason as MaxRetriesReruns.
const MaxLiveJobs = 64

// liveWorkers is guarded by pendingMu, so worker commands and queue claims
// have the same ordering. Worker IDs are stable slice positions.
type liveWorkers struct {
	jobs   int
	lanes  []liveWorker
	shared bool
	closed bool
	wake   chan struct{}
}

type liveWorker struct {
	enabled, paused, live, finished bool
	review, err                     string
	ok, failed                      int
}

func (r *Runner) workerJobs() int {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.workerJobsLocked()
}

func (r *Runner) workerJobsLocked() int {
	if r.workers.jobs != 0 || r.workers.lanes != nil || r.resumeWorkers != nil {
		return r.workers.jobs
	}
	return max(r.cfg.Jobs, 1)
}

func (r *Runner) workerControl(c ControlCommand) error {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	p := &r.workers
	if p.closed || r.soft.Load() || r.finish.Load() {
		return fmt.Errorf("the run is stopping")
	}
	if r.cfg.StackedPRs {
		return fmt.Errorf("worker controls require a non-stacked run")
	}
	switch c.Action {
	case "jobs":
		n, err := strconv.Atoi(c.Value)
		if err != nil || n < 1 || n > MaxLiveJobs {
			return fmt.Errorf("jobs must be between 1 and %d", MaxLiveJobs)
		}
		if n > 1 && r.cfg.ContinueSessions {
			return fmt.Errorf("--continue-sessions cannot be used with more than one worker")
		}
		if !p.shared && n == r.workerJobsLocked() {
			return nil
		}
		p.jobs = n
		if p.lanes == nil {
			if r.resumeWorkers != nil {
				// Apply explicit changes to the staged slots before a checkpoint.
				r.restoreWorkerSlotsLocked()
				h := r.workersHandoffLocked()
				r.resumeWorkers = &h
				p.lanes = nil
			}
			return nil // Run applies this at the next in-place loop boundary.
		}
		p.resize(n)
	case "worker-pause", "worker-resume", "worker-drain":
		id, err := strconv.Atoi(c.Target)
		if err != nil || id < 1 || id > len(p.lanes) {
			return fmt.Errorf("unknown worker %q", c.Target)
		}
		w := &p.lanes[id-1]
		switch c.Action {
		case "worker-pause":
			if !w.enabled || w.err != "" {
				return fmt.Errorf("worker %d must be resumed before it can be paused", id)
			}
			w.paused = true
		case "worker-resume":
			if !w.enabled {
				if p.jobs >= MaxLiveJobs {
					return fmt.Errorf("jobs cannot exceed %d", MaxLiveJobs)
				}
				p.jobs++
			}
			w.enabled, w.paused, w.finished, w.err = true, false, false, ""
		case "worker-drain":
			if w.enabled {
				p.jobs--
				w.enabled, w.paused = false, false
			}
		}
	default:
		return fmt.Errorf("unknown worker action %q", c.Action)
	}

	if !p.shared {
		p.shared = true
		// A worker past the original lane width may have already exited.
		for i := range p.lanes {
			p.lanes[i].finished = false
		}
	}
	p.signal()
	r.wakeLanesLocked()
	return nil
}

// resetWorkers restores the launch slots and wakes any parked workers.
func (r *Runner) resetWorkers() {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	p := &r.workers
	if p.closed || r.soft.Load() || r.finish.Load() || r.cfg.StackedPRs {
		return
	}

	p.jobs = max(r.cfg.Jobs, 1)
	r.resumeWorkers = nil
	if !p.shared || p.lanes == nil {
		return
	}
	for len(p.lanes) < p.jobs {
		p.lanes = append(p.lanes, liveWorker{})
	}
	for i := range p.lanes {
		w := &p.lanes[i]
		w.enabled, w.paused = i < p.jobs, false
		w.finished, w.err = false, ""
	}
	p.signal()
	r.wakeLanesLocked()
}

// resize keeps enabled workers in ID order and reuses vacant slots on growth.
func (p *liveWorkers) resize(n int) {
	left := n
	for i := range p.lanes {
		w := &p.lanes[i]
		if w.enabled {
			w.enabled = left > 0
			if w.enabled {
				left--
				if w.err != "" {
					w.finished, w.err = false, ""
				}
			} else {
				w.paused = false
			}
		}
	}
	for i := range p.lanes {
		if left == 0 {
			break
		}
		if !p.lanes[i].enabled {
			w := &p.lanes[i]
			w.enabled, w.finished, w.err = true, false, ""
			left--
		}
	}
	for range left {
		p.lanes = append(p.lanes, liveWorker{enabled: true})
	}
}

func (p *liveWorkers) signal() {
	close(p.wake)
	p.wake = make(chan struct{})
}

func (r *Runner) workerRows() []ControlRow {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	var rows []ControlRow
	for i, w := range r.workers.lanes {
		row := ControlRow{ID: strconv.Itoa(i + 1), Label: fmt.Sprintf("Worker %d", i+1), Limit: 1,
			OK: w.ok, Failed: w.failed, Detail: normalize.Display(w.review), State: "ready"}
		if w.review != "" {
			row.Busy = 1
			row.State = "busy"
		}
		switch {
		case !w.enabled && w.live:
			row.State = "draining"
		case !w.enabled:
			row.State = "drained"
		case w.err != "":
			row.State, row.Detail = "failed", normalize.Display(w.err)
		case w.finished || r.workers.closed:
			row.State = "stopped"
		case w.paused:
			row.State = "paused"
		case !w.live:
			row.State = "starting"
		}
		rows = append(rows, row)
	}
	return rows
}

// workerTurnLocked runs before the scheduler's queue claim. A paused lane
// keeps its checkout, and a disabled lane releases it after its last result.
func (r *Runner) workerTurnLocked(lane int, moreLoops bool) (stop, wait bool) {
	if r.workers.lanes == nil {
		return false, false
	}
	w := &r.workers.lanes[lane]
	if !w.enabled {
		return true, false
	}
	if w.paused && len(r.roll.queue) == 0 && !moreLoops {
		w.finished = true
		return true, false
	}
	return false, w.paused
}

func (r *Runner) workerFinishedLocked(lane int) {
	if r.workers.lanes != nil {
		r.workers.lanes[lane].finished = true
	}
}

func (r *Runner) workerResultLocked(lane int, status Status) {
	if r.workers.lanes == nil {
		return
	}
	w := &r.workers.lanes[lane]
	w.review = ""
	if status == StatusOK {
		addBounded(&w.ok, 1)
	} else if status.Failed() {
		addBounded(&w.failed, 1)
	}
}

func (r *Runner) addLane(ctx context.Context, lane int, base string) (*gitx.Worktree, error) {
	if base == "" {
		var err error
		base, err = r.repo.Tip(ctx, r.jobsBase(ctx))
		if err != nil {
			return nil, err
		}
	}
	return r.repo.AddWorktree(ctx, fmt.Sprintf("lane-%d", lane), r.laneTag(1), base)
}

func (r *Runner) startLane(ctx context.Context, lane int, wt *gitx.Worktree) {
	go func() {
		r.runLane(ctx, wt, lane)
		r.removeLanes(ctx, []*gitx.Worktree{wt})

		r.pendingMu.Lock()
		p := &r.workers
		p.lanes[lane].live = false
		p.signal()
		r.pendingMu.Unlock()
	}()
}

// coordinateLanes is the only caller that creates workers after startup.
// It cannot replace a worker until that worker has finished cleanup.
func (r *Runner) coordinateLanes(ctx context.Context) {
	p := &r.workers
	for {
		r.stopForBudget()
		r.pendingMu.Lock()
		stopping := r.dispatchStopped(ctx)
		live, failed := false, false
		next := -1
		for i, w := range p.lanes {
			live = live || w.live
			failed = failed || (w.enabled && w.err != "")
			if !stopping && next < 0 && w.enabled && !w.live && !w.finished {
				next = i
			}
		}
		if next >= 0 {
			r.pendingMu.Unlock()
			wt, err := r.addLane(ctx, next, "")
			r.pendingMu.Lock()
			w := &p.lanes[next]
			if err == nil {
				w.live = true
				r.pendingMu.Unlock()
				r.startLane(ctx, next, wt)
			} else {
				w.finished, w.err = true, err.Error()
				p.shared = true // the others take its share of the queue
				r.wakeLanesLocked()
				r.pendingMu.Unlock()
				if ctx.Err() == nil {
					r.log("Cannot create worker %d: %v", next+1, err)
				}
			}
			continue
		}
		// A full drain or a setup failure can leave work with no runnable lane.
		// Wait for a worker to resume or a stop.
		more := len(r.roll.queue) > 0 || r.canOpenLocked(r.roll.next)
		if more && failed && !live && !stopping && !r.cfg.Attended {
			r.pendingMu.Unlock()
			r.log("Stopping: no worker could be created, and nobody is there to retry one")
			r.st.addCommitFail()
			r.RequestFinish()
			continue
		}
		parked := more && (failed || p.jobs == 0)
		if !live && (stopping || !parked) {
			p.closed = true
			r.pendingMu.Unlock()
			return
		}
		wake := p.wake
		if stopping {
			r.wakeLanesLocked()
			r.pendingMu.Unlock()
			<-wake
			continue
		}
		r.pendingMu.Unlock()
		r.waitDispatchDeadline(ctx, wake, time.Time{})
	}
}

func (r *Runner) resetWorkerJobs(attempted int) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if r.workerJobsLocked() == attempted {
		r.workers.jobs = 1
	}
}
