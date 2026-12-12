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
	ID               string        `json:"id"`
	Model            string        `json:"model,omitempty"`
	Effort           string        `json:"effort,omitempty"`
	Mode             string        `json:"mode,omitempty"`
	PauseUntil       time.Time     `json:"pause_until,omitzero"`
	Cooldown         time.Time     `json:"cooldown,omitzero"`
	Elapsed          time.Duration `json:"elapsed_ns,omitempty"`
	Weight           int           `json:"weight"`
	Limit            int           `json:"limit,omitempty"`
	Budget           int           `json:"budget,omitempty"`
	FailureThreshold int           `json:"failure_threshold,omitempty"`
	OK               int           `json:"ok,omitempty"`
	Failed           int           `json:"failed,omitempty"`
	Streak           int           `json:"streak,omitempty"`
	Tokens           int           `json:"tokens,omitempty"`
}

type routeHandoff struct {
	Prefer   []string `json:"prefer,omitempty"`
	Pin      []string `json:"pin,omitempty"`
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
			PauseUntil: a.pauseUntil, Cooldown: a.cooldown, Elapsed: a.elapsed,
			Weight: a.weight, Limit: a.limit, Budget: a.budget,
			FailureThreshold: a.failureThreshold, OK: a.ok, Failed: a.failed, Streak: a.streak, Tokens: a.tokens,
		})
	}
	for _, saved := range r.unavailablePoolAgents {
		if p.agents[saved.ID] == nil {
			h.Agents = append(h.Agents, saved)
		}
	}
	for name, route := range p.routes {
		if h.Routes == nil {
			h.Routes = make(map[string]routeHandoff)
		}
		h.Routes[name] = routeHandoff{slices.Clone(route.prefer), slices.Clone(route.pin), slices.Clone(route.exclude), slices.Clone(route.fallback)}
	}
	return h
}

func (r *Runner) restorePool(ch ControlHandoff) {
	h := ch.Pool
	if len(h.Agents) == 0 && len(h.Routes) == 0 {
		return
	}
	p := r.lockPool()
	defer p.mu.Unlock()
	seen := make(map[string]bool, len(h.Agents))
	order := make([]string, 0, len(p.order))
	for _, saved := range h.Agents {
		if seen[saved.ID] {
			continue
		}
		switch saved.Mode {
		case "", "disabled", "draining", "removed", "paused":
		default:
			saved.Mode = "disabled"
		}
		seen[saved.ID] = true
		a := p.agents[saved.ID]
		if a == nil {
			spec, err := singleAgentSpec(saved.ID)
			if err != nil || spec.Label() != saved.ID {
				continue
			}
			if r.addPoolAgent(p, saved.ID) != nil {
				r.unavailablePoolAgents = append(r.unavailablePoolAgents, saved)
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
			if until := r.restoreDeadline(ch, saved.PauseUntil); !until.IsZero() {
				a.pauseUntil = until
			} else if !saved.PauseUntil.IsZero() {
				a.mode = ""
			} else {
				a.pauseUntil = saved.PauseUntil
			}
		}
		a.cooldown = r.restoreDeadline(ch, saved.Cooldown)
		a.weight, a.limit, a.budget = max(saved.Weight, 0), max(saved.Limit, 0), max(saved.Budget, 0)
		a.failureThreshold = max(saved.FailureThreshold, 0)
		a.ok, a.failed, a.tokens = max(saved.OK, 0), max(saved.Failed, 0), max(saved.Tokens, 0)
		a.elapsed = max(saved.Elapsed, 0)
		a.streak = min(max(saved.Streak, 0), a.failed)
		order = append(order, saved.ID)
	}
	// Keep the sampling order, then append newly auto-detected agents.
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
		// Missing IDs still constrain pins and exclusions if the pool changes.
		p.routes[name] = agentRoute{slices.Clone(saved.Prefer), slices.Clone(saved.Pin), slices.Clone(saved.Exclude), slices.Clone(saved.Fallback)}
	}
}
