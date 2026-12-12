// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"slices"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

type poolHandoff struct {
	Agents []agentHandoff          `json:"agents,omitempty"`
	Routes map[string]routeHandoff `json:"routes,omitempty"`
}

type agentHandoff struct {
	ID               string    `json:"id"`
	Model            string    `json:"model,omitempty"`
	Effort           string    `json:"effort,omitempty"`
	Mode             string    `json:"mode,omitempty"`
	PauseUntil       time.Time `json:"pause_until,omitzero"`
	Cooldown         time.Time `json:"cooldown,omitzero"`
	Weight           int       `json:"weight"`
	Limit            int       `json:"limit,omitempty"`
	Retries          int       `json:"retries"`
	Budget           int       `json:"budget,omitempty"`
	FailureThreshold int       `json:"failure_threshold,omitempty"`
	OK               int       `json:"ok,omitempty"`
	Failed           int       `json:"failed,omitempty"`
	Streak           int       `json:"streak,omitempty"`
	Tokens           int       `json:"tokens,omitempty"`
}

type routeHandoff struct {
	Prefer   string   `json:"prefer,omitempty"`
	Pin      string   `json:"pin,omitempty"`
	Exclude  []string `json:"exclude,omitempty"`
	Fallback []string `json:"fallback,omitempty"`
}

func (r *Runner) poolHandoff() poolHandoff {
	p := &r.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	var h poolHandoff
	for _, id := range p.order {
		a := p.agents[id]
		h.Agents = append(h.Agents, agentHandoff{
			ID: id, Model: a.spec.Model, Effort: a.spec.Effort, Mode: a.mode,
			PauseUntil: a.pauseUntil, Cooldown: a.cooldown,
			Weight: a.weight, Limit: a.limit, Retries: a.retries, Budget: a.budget,
			FailureThreshold: a.failureThreshold, OK: a.ok, Failed: a.failed, Streak: a.streak, Tokens: a.tokens,
		})
	}
	for name, route := range p.routes {
		if h.Routes == nil {
			h.Routes = make(map[string]routeHandoff)
		}
		h.Routes[name] = routeHandoff{route.prefer, route.pin, slices.Clone(route.exclude), slices.Clone(route.fallback)}
	}
	return h
}

func (r *Runner) restorePool(h poolHandoff) {
	if len(h.Agents) == 0 {
		return
	}
	p := r.lockPool()
	defer p.mu.Unlock()
	now := r.now()
	seen := make(map[string]bool, len(h.Agents))
	for _, saved := range h.Agents {
		if seen[saved.ID] {
			continue
		}
		switch saved.Mode {
		case "", "disabled", "draining", "removed", "paused":
		default:
			continue
		}
		a := p.agents[saved.ID]
		if a == nil {
			spec, err := singleAgentSpec(saved.ID)
			if err != nil || spec.Label() != saved.ID || r.addPoolAgent(p, saved.ID) != nil {
				continue
			}
			a = p.agents[saved.ID]
		}
		spec := agent.Spec{Tool: a.spec.Tool, Model: saved.Model, Effort: saved.Effort}
		if parsed, err := singleAgentSpec(spec.Label()); err == nil && parsed == spec {
			a.spec = spec
		}
		a.mode = saved.Mode
		if a.mode == "paused" {
			if !saved.PauseUntil.IsZero() && !now.Before(saved.PauseUntil) {
				a.mode = ""
			} else {
				a.pauseUntil = saved.PauseUntil
			}
		}
		if now.Before(saved.Cooldown) {
			a.cooldown = saved.Cooldown
		}
		a.weight, a.limit, a.budget = max(saved.Weight, 0), max(saved.Limit, 0), max(saved.Budget, 0)
		a.retries = min(max(saved.Retries, 0), maxRetriesReruns)
		a.failureThreshold = max(saved.FailureThreshold, 0)
		a.ok, a.failed, a.tokens = max(saved.OK, 0), max(saved.Failed, 0), max(saved.Tokens, 0)
		a.streak = min(max(saved.Streak, 0), a.failed)
		seen[saved.ID] = true
	}
	// Keep the sampling order, then append newly auto-detected agents.
	order := make([]string, 0, len(p.order))
	for _, saved := range h.Agents {
		if seen[saved.ID] && !slices.Contains(order, saved.ID) {
			order = append(order, saved.ID)
		}
	}
	for _, id := range p.order {
		if !seen[id] {
			order = append(order, id)
		}
	}
	p.order = order
	for name, saved := range h.Routes {
		if name != "commit" && name != "conflict" && !r.allowedControlReview(name) {
			continue
		}
		unknown := func(id string) bool { return p.agents[id] == nil }
		if saved.Prefer != "" && unknown(saved.Prefer) {
			saved.Prefer = ""
		}
		// Keep a pin when its agent is unavailable. Clearing it could route
		// the review to an agent the operator did not authorize.
		if saved.Pin != "" && unknown(saved.Pin) {
			spec, err := singleAgentSpec(saved.Pin)
			if err != nil || spec.Label() != saved.Pin {
				continue
			}
		}
		p.routes[name] = agentRoute{prefer: saved.Prefer, pin: saved.Pin,
			exclude:  slices.DeleteFunc(slices.Clone(saved.Exclude), unknown),
			fallback: slices.DeleteFunc(slices.Clone(saved.Fallback), unknown)}
	}
}
