// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"io"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// Setters for the package's timing and size knobs. Lanes read them while a
// test runs, so each write takes the same lock or atomic the reads do.

func setDrainGrace(d time.Duration) { drainGrace.Store(int64(d)) }

func setMaxLineBytes(n int) { maxLineBytes.Store(int64(n)) }

func setOpenTranscript(f openTranscriptFunc) { openTranscript.Store(&f) }

func setRetryDelays(base, max time.Duration) {
	retryDelayMu.Lock()
	defer retryDelayMu.Unlock()
	retryBaseDelay, retryMaxDelay = base, max
}

func probeExecCount() int64 { return probeExecs.Load() }

func runProbe[T any](store map[acpProbeKey]T, key acpProbeKey, fn func() (T, bool)) T {
	return runProbeCtx(context.Background(), store, key, fn)
}

// acpExchange is acpSession without a cost report.
func acpExchange(in io.Reader, out io.Writer, dir, prompt, model, effort, resume, mode string, allow, requireResume bool, text, progress func(string), usage func(agent.Usage), sessionID func(string), rejectKimiCode ...bool) error {
	return acpSession(in, out, dir, prompt, model, effort, resume, mode, allow, requireResume,
		text, progress, usage, sessionID, nil, nil, len(rejectKimiCode) > 0 && rejectKimiCode[0])
}

// pendingQueue is what the current loop has not started.
func (r *Runner) pendingQueue() []string {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	queue, _ := r.queueSnapshotLocked(false)
	return queue
}

// unfinished is what a crash now would leave undone.
func (r *Runner) unfinished() []string {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	queue, _ := r.queueSnapshotLocked(true)
	return queue
}

func (r *Runner) order(loopNo int) []string {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.orderLocked(loopNo)
}

// setPending arms the queue with names.
func (r *Runner) setPending(names []string) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	r.setPendingLocked(names, 0)
}

// schedule arms the queue with loop loopNo's order and returns it.
func (r *Runner) schedule(loopNo int) []string {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	order := r.orderLocked(loopNo)
	r.setPendingLocked(order, 0)
	return order
}
