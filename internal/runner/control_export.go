// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"errors"
	"slices"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// ControlExport holds settings that can start a fresh run.
type ControlExport struct {
	Reviews                    []string
	Split                      map[string]int
	Agents                     []agent.Spec
	Seed                       uint64
	Jobs, MaxLoops, MaxReviews int
	Retries, TokenBudget       int
	Timeout, Runtime           time.Duration
}

// ExportControls refuses policies that a fresh CLI invocation cannot reproduce.
func (r *Runner) ExportControls() (ControlExport, error) {
	r.controlJournal.applyMu.Lock()
	defer r.controlJournal.applyMu.Unlock()
	if r.controlJournal.finished {
		return ControlExport{}, errControlsFinished
	}

	s := &r.settings
	s.mu.Lock()
	limits := r.limitsLocked()
	policy := s.adaptive || s.frequency || s.skipPaths || s.memory || s.stopUnchanged != 0
	timed := !s.resumeAt.IsZero() || s.jobsFor != 0 || s.lastJobs != 0
	billing := len(s.costRates) > 0 || s.costReports > 0 || s.estimatedReports > 0 || s.unpricedCount() > 0
	s.mu.Unlock()
	if limits.cost != 0 {
		return ControlExport{}, errors.New("the live cost budget cannot be exported")
	}
	if billing {
		return ControlExport{}, errors.New("live cost rates or accounting history cannot be exported")
	}
	if policy || timed {
		return ControlExport{}, errors.New("live adaptive or timed policies cannot be exported")
	}

	export := ControlExport{
		Seed: r.seed, Timeout: limits.timeout, Runtime: limits.runtime,
		Retries: limits.retries, TokenBudget: limits.tokens,
	}
	if err := r.exportSchedule(&export); err != nil {
		return ControlExport{}, err
	}
	p := r.lockPool()
	defer p.mu.Unlock()
	for _, route := range p.routes {
		if len(route.prefer)+len(route.pin)+len(route.exclude)+len(route.fallback) != 0 {
			return ControlExport{}, errors.New("live agent routing cannot be exported")
		}
	}
	weighted := false
	now := r.now()
	for _, id := range p.order {
		a := p.agents[id]
		switch a.mode {
		case "disabled", "draining", "removed":
			continue
		case "paused":
			if a.pauseUntil.IsZero() || now.Before(a.pauseUntil) {
				return ControlExport{}, errors.New("a paused agent cannot be exported")
			}
		}
		if a.weight == 0 {
			continue
		}
		if a.budget > 0 || a.failureThreshold > 0 {
			return ControlExport{}, errors.New("per-agent budgets and failure thresholds cannot be exported")
		}
		if now.Before(a.cooldown) {
			return ControlExport{}, errors.New("an agent in cooldown cannot be exported")
		}
		if a.limit > 0 {
			return ControlExport{}, errors.New("per-agent limits cannot be exported")
		}
		if slices.Contains(export.Agents, a.spec) {
			return ControlExport{}, errors.New("multiple enabled agents have the same effective spec")
		}
		weighted = weighted || a.weight != 1
		export.Agents = append(export.Agents, a.spec)
	}
	if weighted && len(export.Agents) > 1 {
		return ControlExport{}, errors.New("non-default agent weights cannot be exported")
	}
	return export, nil
}

func (r *Runner) exportSchedule(export *ControlExport) error {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if r.live.paused || r.live.finishLoop != nil || len(r.live.next)+len(r.live.once) != 0 {
		return errors.New("a paused run, finish-loop request, or one-time review queue cannot be exported")
	}
	if r.cfg.ResumeBaseLoopLimitReached && r.live.maxLoops == nil {
		return errors.New("a completed loop limit cannot be exported as an unlimited run")
	}
	if len(r.resumeStackSkips) > 0 || slices.ContainsFunc(r.pending, func(q queued) bool { return q.skip }) {
		return errors.New("pending stacked review skips cannot be exported")
	}
	export.Jobs = r.workerJobsLocked()
	export.MaxLoops, export.MaxReviews = r.loopLimitLocked(), r.reviewLimitLocked()
	if export.Jobs == 1 && (r.cfg.Jobs > 1 || r.workers.lanes != nil || r.resumeWorkers != nil) {
		return errors.New("a single isolated live worker cannot be exported as --jobs=1")
	}
	for _, slot := range r.workersHandoffLocked().Slots {
		if slot.Enabled && slot.Paused {
			return errors.New("paused workers cannot be exported")
		}
	}
	export.Reviews = slices.Clone(r.scheduledReviewsLocked())
	export.Split = make(map[string]int)
	now := r.now()
	for _, name := range export.Reviews {
		review := r.live.reviews[name]
		switch {
		case len(review.paths) != 0:
			return errors.New("live per-review paths cannot be exported")
		case review.disabled || review.paused || now.Before(review.until) || review.skip:
			return errors.New("live review pauses or skips cannot be exported with the same schedule")
		}
		if n := r.splitLocked(name); n > 1 {
			export.Split[name] = n
		}
	}
	return nil
}
