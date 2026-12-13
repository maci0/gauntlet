// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const controlDetailLimit = 5

type controlActivity struct {
	mu      sync.Mutex
	waiting map[string]int
	merging map[string]string // branch to review
}

func (a *controlActivity) waitForAgent(review string) func() {
	a.mu.Lock()
	if a.waiting == nil {
		a.waiting = make(map[string]int)
	}
	a.waiting[review]++
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		if a.waiting[review] == 1 {
			delete(a.waiting, review)
		} else {
			a.waiting[review]--
		}
		a.mu.Unlock()
	}
}

func (a *controlActivity) startMerge(review, branch string) func() {
	a.mu.Lock()
	if a.merging == nil {
		a.merging = make(map[string]string)
	}
	a.merging[branch] = review
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		delete(a.merging, branch)
		a.mu.Unlock()
	}
}

func addControlDetail(row *ControlRow, lines ...string) {
	if row.Detail != "" {
		row.Detail += "\n"
	}
	row.Detail += strings.Join(lines, "\n")
}

func controlDuration(elapsed time.Duration) string {
	if elapsed <= 0 {
		return "n/a"
	}
	if elapsed < time.Millisecond {
		return "<1ms"
	}
	return elapsed.Round(time.Millisecond).String()
}

func controlResultDetail(res Result) string {
	lines := "changes n/a"
	if res.HaveLines {
		lines = fmt.Sprintf("+%d −%d lines", res.Ins, res.Del)
	}
	status := string(res.Status)
	if status == "" {
		status = "n/a"
	}
	return fmt.Sprintf("%s · %s · %s", status, lines, controlDuration(res.Elapsed))
}

type controlReviewResults struct {
	recent        []Result
	conflicts     []string
	conflictCount int
}

// reviewControlResults reads the latest retained entries and aggregate counts.
func (s *Stats) reviewControlResults() (map[string]reviewSummary, map[string]controlReviewResults) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]controlReviewResults)
	for _, res := range slices.Backward(s.detail()) {
		if res.Review == "" || res.Status == "" {
			continue
		}
		entry := out[res.Review]
		changed := false
		if len(entry.recent) < controlDetailLimit {
			entry.recent = append(entry.recent, res)
			changed = true
		}
		if res.Status == StatusConflict && res.Branch != "" {
			entry.conflictCount++
			if len(entry.conflicts) < controlDetailLimit {
				entry.conflicts = append(entry.conflicts, res.Branch)
			}
			changed = true
		}
		if changed {
			out[res.Review] = entry
		}
	}
	return maps.Clone(s.byReview), out
}

func (r *Runner) addReviewAgentDetails(rows []ControlRow) {
	p := r.lockPool()
	defer p.mu.Unlock()
	a := &r.controlActivity
	a.mu.Lock()
	defer a.mu.Unlock()
	now := r.now()
	availability := func(route agentRoute) []string {
		var eligible, unavailable []string
		eligibleCount, unavailableCount := 0, 0
		for _, id := range p.order {
			if !route.allows(id) {
				continue
			}
			state, until := p.agents[id].state(now)
			if state == poolEnabled {
				eligibleCount++
				if len(eligible) < controlDetailLimit {
					eligible = append(eligible, controlText(id))
				}
				continue
			}
			unavailableCount++
			if len(unavailable) < controlDetailLimit {
				note := controlText(id) + " (" + state
				if !until.IsZero() {
					note += " until " + until.Format(time.RFC3339)
				}
				unavailable = append(unavailable, note+")")
			}
		}
		lines := []string{"Eligible for a new assignment: " + controlDetailList(eligible, eligibleCount)}
		if unavailableCount > 0 {
			lines = append(lines, "Unavailable now: "+controlDetailList(unavailable, unavailableCount))
		}
		return lines
	}
	unrestricted := availability(agentRoute{})
	branches := slices.Sorted(maps.Keys(a.merging))
	for i := range rows {
		row := &rows[i]
		if n := a.waiting[row.ID]; n > 0 {
			addControlDetail(row, fmt.Sprintf("Waiting for an agent: %d", n))
		}
		if route := p.routes[row.ID]; len(route.pin) > 0 || len(route.exclude) > 0 {
			addControlDetail(row, availability(route)...)
		} else {
			addControlDetail(row, unrestricted...)
		}
		var merges []string
		total := 0
		for _, branch := range branches {
			if a.merging[branch] == row.ID {
				total++
				if len(merges) < controlDetailLimit {
					merges = append(merges, controlText(branch))
				}
			}
		}
		if total > 0 {
			addControlDetail(row, "Pending or active merges: "+controlDetailList(merges, total))
		}
	}
}

func controlDetailList(items []string, total int) string {
	if len(items) == 0 {
		return "none"
	}
	detail := strings.Join(items, ", ")
	if omitted := total - len(items); omitted > 0 {
		detail += fmt.Sprintf(" (+%d more)", omitted)
	}
	return detail
}
