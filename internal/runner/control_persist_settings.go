// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"maps"
	"time"
)

type settingsHandoff struct {
	Limits           *limitsHandoff           `json:"limits,omitempty"`
	Cost             int64                    `json:"cost,omitempty"`
	CostReports      int64                    `json:"cost_reports,omitempty"`
	MissingCosts     int64                    `json:"missing_costs,omitempty"`
	EstimatedCost    int64                    `json:"estimated_cost,omitempty"`
	EstimatedReports int64                    `json:"estimated_reports,omitempty"`
	CostRates        map[string]costRate      `json:"cost_rates,omitempty"`
	Unpriced         map[string]unpricedUsage `json:"unpriced,omitempty"`
	ResumeAt         time.Time                `json:"resume_at,omitzero"`
	JobsEnd          time.Time                `json:"jobs_end,omitzero"`
	JobsFor          int                      `json:"jobs_for,omitempty"`
	BaseJobs         int                      `json:"base_jobs,omitempty"`
	LastJobs         int                      `json:"last_jobs,omitempty"`
	Adaptive         bool                     `json:"adaptive,omitempty"`
	Frequency        bool                     `json:"frequency,omitempty"`
	SkipPaths        bool                     `json:"skip_paths,omitempty"`
	Memory           bool                     `json:"memory,omitempty"`
	StopUnchanged    int                      `json:"stop_unchanged,omitempty"`
	Unchanged        int                      `json:"unchanged,omitempty"`
	// The token spend that no carried result accounts for.
	OtherTokens   int `json:"other_tokens,omitempty"`
	OtherThinking int `json:"other_thinking,omitempty"`
}

type limitsHandoff struct {
	Timeout time.Duration `json:"timeout"`
	Runtime time.Duration `json:"runtime"`
	Retries int           `json:"retries"`
	Tokens  int           `json:"tokens"`
	Cost    int64         `json:"cost"`
}

func (r *Runner) settingsHandoff() settingsHandoff {
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	h := settingsHandoff{
		Cost: s.cost, CostReports: s.costReports, MissingCosts: s.missingCosts,
		EstimatedCost: s.estimatedCost, EstimatedReports: s.estimatedReports,
		CostRates: maps.Clone(s.costRates), Unpriced: maps.Clone(s.unpriced),
		ResumeAt: s.resumeAt, JobsFor: s.jobsFor, JobsEnd: s.jobsEnd, BaseJobs: s.baseJobs, LastJobs: s.lastJobs,
		Adaptive: s.adaptive, Frequency: s.frequency, SkipPaths: s.skipPaths, Memory: s.memory,
		StopUnchanged: s.stopUnchanged, Unchanged: s.unchanged,
	}
	if l := s.limits; l != nil {
		h.Limits = &limitsHandoff{l.timeout, l.runtime, l.retries, l.tokens, l.cost}
	}
	if r.st != nil {
		h.OtherTokens, h.OtherThinking = r.st.unlisted()
	}
	return h
}

func (r *Runner) restoreSettings(ch ControlHandoff) {
	h := ch.Settings
	s := &r.settings
	if l := h.Limits; l != nil {
		limits := r.limitsLocked()
		// A positive timeout is the invariant New, the flag parser, and
		// settingControl all enforce; a delivered zero is a file from a
		// build without one, not a request for an unbounded launch.
		if l.Timeout > 0 {
			limits.timeout = l.Timeout
		}
		if l.Runtime >= 0 {
			limits.runtime = l.Runtime
		}
		if l.Retries >= 0 && l.Retries <= MaxRetriesReruns {
			limits.retries = l.Retries
		}
		if l.Tokens >= 0 && int64(l.Tokens) <= maxPlausibleTotal {
			limits.tokens = l.Tokens
		}
		if l.Cost >= 0 {
			limits.cost = l.Cost
		}
		s.limits = &limits
	}
	s.cost, s.costReports, s.missingCosts = max(h.Cost, 0), max(h.CostReports, 0), max(h.MissingCosts, 0)
	s.estimatedCost, s.estimatedReports = max(h.EstimatedCost, 0), max(h.EstimatedReports, 0)
	s.costRates = make(map[string]costRate, len(h.CostRates))
	for key, rate := range h.CostRates {
		if validCostKey(key) && rate.valid() {
			s.costRates[key] = rate
		}
	}
	s.unpriced = make(map[string]unpricedUsage, len(h.Unpriced))
	for key, usage := range h.Unpriced {
		usage.Count, usage.Missing = max(usage.Count, 0), max(usage.Missing, 0)
		if !validCostKey(key) {
			s.missingCosts = addCost(s.missingCosts, addCost(usage.Count, usage.Missing))
			continue
		}
		if usage.Input < 0 || usage.Output < 0 {
			usage = unpricedUsage{Missing: addCost(usage.Count, usage.Missing)}
		}
		if usage.Count == 0 {
			usage.Input, usage.Output = 0, 0
		}
		if usage.Count > 0 || usage.Missing > 0 {
			s.unpriced[key] = usage
		}
	}
	s.resumeAt = h.ResumeAt
	workerControls := !r.cfg.StackedPRs && !r.cfg.ContinueSessions
	if workerControls && h.JobsFor > 0 && h.JobsFor <= MaxLiveJobs && !h.JobsEnd.IsZero() {
		if jobsEnd := r.restoreDeadline(ch, h.JobsEnd); !jobsEnd.IsZero() {
			s.jobsFor, s.jobsEnd = h.JobsFor, jobsEnd
		}
	}
	if workerControls && h.LastJobs > 0 && h.LastJobs <= MaxLiveJobs && h.BaseJobs > 0 && h.BaseJobs <= MaxLiveJobs {
		s.baseJobs, s.lastJobs = h.BaseJobs, h.LastJobs
	}
	s.adaptive, s.frequency, s.skipPaths, s.memory = h.Adaptive, h.Frequency, h.SkipPaths, h.Memory
	s.stopUnchanged, s.unchanged = max(h.StopUnchanged, 0), max(h.Unchanged, 0)
	r.st.addTokens(h.OtherTokens, h.OtherThinking)
}
