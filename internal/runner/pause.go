// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"sync"
)

// PauseGate holds the scheduler between reviews: while paused, Wait
// blocks (until resumed or the run context ends) and no new review
// starts; reviews already in flight finish. It is the web UI's
// pause/resume control — distinct from graceful finish (drain and end)
// and from hard stop (cancel). A nil gate means no pausing and is the CLI
// default.
type PauseGate struct {
	mu     sync.Mutex
	paused bool
	wake   chan struct{}
}

// NewPauseGate returns an unpaused gate. A nil *PauseGate is the CLI default and means no pausing.
func NewPauseGate() *PauseGate {
	return &PauseGate{wake: make(chan struct{})}
}

// Pause holds scheduling from the next Wait on. Idempotent.
func (g *PauseGate) Pause() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.paused {
		g.paused = true
		g.wake = make(chan struct{})
	}
}

// Resume releases every waiter. Idempotent.
func (g *PauseGate) Resume() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paused {
		g.paused = false
		close(g.wake)
	}
}

// Paused reports whether scheduling is held. A nil gate reports false.
func (g *PauseGate) Paused() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.paused
}

// Wait blocks while paused, returning ctx.Err() if the run ends first.
func (g *PauseGate) Wait(ctx context.Context) error {
	if g == nil {
		return nil
	}
	for {
		g.mu.Lock()
		if !g.paused {
			g.mu.Unlock()
			return nil
		}
		wake := g.wake
		g.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
