// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import "slices"

type workersHandoff struct {
	Jobs   int             `json:"jobs,omitempty"`
	Shared bool            `json:"shared,omitempty"`
	Slots  []workerHandoff `json:"slots,omitempty"`
}

type workerHandoff struct {
	Enabled bool `json:"enabled,omitempty"`
	Paused  bool `json:"paused,omitempty"`
	OK      int  `json:"ok,omitempty"`
	Failed  int  `json:"failed,omitempty"`
}

func (r *Runner) workersHandoffLocked() workersHandoff {
	if r.workers.lanes == nil && r.resumeWorkers != nil {
		return workersHandoff{r.workers.jobs, r.workers.shared, slices.Clone(r.resumeWorkers.Slots)}
	}
	h := workersHandoff{Jobs: r.workers.jobs, Shared: r.workers.shared}
	for _, w := range r.workers.lanes[:min(len(r.workers.lanes), MaxLiveJobs)] {
		h.Slots = append(h.Slots, workerHandoff{w.enabled, w.paused, w.ok, w.failed})
	}
	return h
}

func (r *Runner) restoreWorkers(h workersHandoff) {
	if r.cfg.StackedPRs || r.cfg.ContinueSessions {
		return
	}
	h.Slots = h.Slots[:min(len(h.Slots), MaxLiveJobs)]
	if len(h.Slots) == 0 {
		if h.Jobs > 0 && h.Jobs <= MaxLiveJobs {
			r.workers.jobs = h.Jobs
		}
		return
	}
	enabled := 0
	for _, slot := range h.Slots {
		if slot.Enabled {
			enabled++
		}
	}
	// Slots carry eligibility even if a saved count disagrees.
	h.Jobs = enabled
	h.Shared = h.Shared || enabled != len(h.Slots) || enabled != r.cfg.Jobs
	h.Slots = slices.Clone(h.Slots)
	r.workers.jobs, r.workers.shared = h.Jobs, h.Shared
	r.resumeWorkers = &h
}

// restoreWorkerSlotsLocked restores stable worker IDs before they take work.
func (r *Runner) restoreWorkerSlotsLocked() {
	p := &r.workers
	if r.resumeWorkers == nil {
		return
	}
	p.shared = p.shared || r.resumeWorkers.Shared
	for i, saved := range r.resumeWorkers.Slots {
		if i == len(p.lanes) {
			p.lanes = append(p.lanes, liveWorker{})
		}
		w := &p.lanes[i]
		w.enabled, w.paused = saved.Enabled, saved.Enabled && saved.Paused
		w.ok, w.failed = max(saved.OK, 0), max(saved.Failed, 0)
	}
	p.resize(p.jobs)
	r.resumeWorkers = nil
}

// hasResumeWorkerSlots keeps restored workers in worktree mode at zero or one job.
func (r *Runner) hasResumeWorkerSlots() bool {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.resumeWorkers != nil
}
