// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

type runLimits struct {
	timeout, runtime time.Duration
	retries, tokens  int
	cost             int64
}

type liveSettings struct {
	mu     sync.Mutex
	limits *runLimits

	cost, costReports, missingCosts int64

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
		n, err := strconv.ParseFloat(value, 64)
		cost, ok := reportedCost(n)
		if err != nil || !ok || (n > 0 && cost == 0) {
			return fmt.Errorf("cost budget requires a nonnegative USD amount in increments of at least 0.000000001")
		}
		limits.cost = cost
	case "resume-at":
		if value == "0" || value == "off" {
			s.resumeAt = time.Time{}
			return nil
		}
		at, err := time.Parse(time.RFC3339, value)
		if err != nil || !at.After(now) {
			return fmt.Errorf("resume-at requires a future RFC3339 timestamp or 0")
		}
		s.resumeAt = at
		return nil
	case "jobs-for":
		if value == "0" || value == "off" {
			s.jobsFor, s.jobsEnd = 0, time.Time{}
			return nil
		}
		count, duration, found := strings.Cut(value, "@")
		n, countErr := strconv.Atoi(count)
		d, durationErr := settingDuration(duration)
		if !found || countErr != nil || n < 1 || n > maxLiveJobs || durationErr != nil || d == 0 {
			return fmt.Errorf("jobs-for requires N@duration, with 1 to %d jobs and a positive duration, or 0", maxLiveJobs)
		}
		s.jobsFor, s.jobsEnd = n, now.Add(d)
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

// resetSettings restores launch limits while keeping measured consumption.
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
}

func settingDuration(value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("expected a nonnegative duration, such as 30m or 0")
	}
	return d, nil
}

const nanosPerDollar = 1_000_000_000

func reportedCost(usd float64) (int64, bool) {
	nanos := math.Round(usd * nanosPerDollar)
	if !(nanos >= 0 && nanos < math.MaxInt64) || usd < 0 {
		return 0, false
	}
	return int64(nanos), true
}

func costString(nanos int64) string {
	return strconv.FormatFloat(float64(nanos)/nanosPerDollar, 'f', -1, 64)
}

func (r *Runner) recordCost(cost *float64) {
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	if cost != nil {
		if n, ok := reportedCost(*cost); ok {
			s.cost += min(n, math.MaxInt64-s.cost)
			s.costReports++
			return
		}
	}
	s.missingCosts++
}

func (r *Runner) settingRows() []ControlRow {
	now := r.now()
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	limits := r.limitsLocked()
	costDetail := "Reported USD: n/a"
	if s.costReports > 0 {
		costDetail = "Reported USD: " + costString(s.cost)
		if s.missingCosts > 0 {
			costDetail += fmt.Sprintf(" (%d launches without cost data)", s.missingCosts)
		}
	}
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
	return []ControlRow{
		{ID: "timeout", Label: "Attempt timeout", State: limits.timeout.String()},
		{ID: "retries", Label: "Retries", State: strconv.Itoa(limits.retries)},
		{ID: "time-budget", Label: "Time budget", State: limits.runtime.String()},
		{ID: "token-budget", Label: "Token budget", State: strconv.Itoa(limits.tokens)},
		{ID: "cost-budget", Label: "Cost budget (USD)", State: costString(limits.cost), Detail: costDetail},
		{ID: "resume-at", Label: "Scheduled resume", State: resume},
		{ID: "jobs-for", Label: "Temporary jobs limit", State: jobs, Detail: "N@duration"},
		{ID: "adaptive-priority", Label: "Adaptive priority", State: strconv.FormatBool(s.adaptive)},
		{ID: "reduce-frequency", Label: "Reduce frequency on no changes", State: strconv.FormatBool(s.frequency)},
		{ID: "skip-unchanged-paths", Label: "Skip unchanged paths", State: strconv.FormatBool(s.skipPaths)},
		{ID: "memory-pressure", Label: "Reduce jobs under memory pressure", State: strconv.FormatBool(s.memory), Detail: memoryDetail},
		{ID: "stop-unchanged-loops", Label: "Stop after unchanged loops", State: strconv.Itoa(s.stopUnchanged), Detail: strconv.Itoa(s.unchanged) + " consecutive unchanged"},
	}
}

// timedActions retains one baseline across overlapping limits. A jobs edit
// supersedes the baseline when it differs from the last limit we applied.
func (s *liveSettings) timedActions(now time.Time, jobs int, low, known bool) (resume bool, next int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resume = !s.resumeAt.IsZero() && !now.Before(s.resumeAt)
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
