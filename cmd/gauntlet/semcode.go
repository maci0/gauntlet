// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// --semcode: the optional index the semantic queries in some reviews need.
// Building it is a precondition of the run rather than a review of its own, so
// it runs once per directory before the loop and its failure is the run's.

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runx"
)

// semcodeIndexTimeout bounds one directory's index build. The indexer walks
// the whole tree before the first review starts; without a cap a wedged build
// would hang the run indefinitely. It is a var so tests can shrink it;
// production always sees 30 minutes. Concurrent builds read it, so tests
// write it through setSemcodeIndexTimeout.
var semcodeIndexTimeout = 30 * time.Minute

var semcodeIndexTimeoutMu sync.RWMutex

func getSemcodeIndexTimeout() time.Duration {
	semcodeIndexTimeoutMu.RLock()
	defer semcodeIndexTimeoutMu.RUnlock()
	return semcodeIndexTimeout
}

func setSemcodeIndexTimeout(d time.Duration) {
	semcodeIndexTimeoutMu.Lock()
	defer semcodeIndexTimeoutMu.Unlock()
	semcodeIndexTimeout = d
}

// indexerWait is how long Run may outlive the indexer before its pipes are
// closed. It is runx.WaitGrace; a var only so tests can shrink it, through
// setIndexerWait for the same reason.
var indexerWait = runx.WaitGrace

var indexerWaitMu sync.RWMutex

func getIndexerWait() time.Duration {
	indexerWaitMu.RLock()
	defer indexerWaitMu.RUnlock()
	return indexerWait
}

func setIndexerWait(d time.Duration) {
	indexerWaitMu.Lock()
	defer indexerWaitMu.Unlock()
	indexerWait = d
}

// semcodeIndexLanes caps how many indexer processes run at once. It defaults
// to availableCPUs (pick.go): the live GOMAXPROCS reading capped by the
// affinity-mask NumCPU, so a process pinned to few CPUs spawns few indexers
// rather than one per --dirs entry. Atomic because buildSemcodeIndex calls
// it on its launching goroutine while a test may swap it, the same swap
// dumpDshConfig guards in internal/agent.
type semcodeLanesFunc func() int

var semcodeIndexLanes atomic.Pointer[semcodeLanesFunc]

func init() {
	f := semcodeLanesFunc(func() int { return availableCPUs() })
	semcodeIndexLanes.Store(&f)
}

func getSemcodeIndexLanes() int { return (*semcodeIndexLanes.Load())() }

func setSemcodeIndexLanes(f semcodeLanesFunc) { semcodeIndexLanes.Store(&f) }

// semcodeIndexer is the helper --semcode builds the index with. Named once so
// the check run() makes before taking the locks, the one buildSemcodeIndex
// makes when it gets there, and the dry-run warning in dryRun cannot each go
// looking for a different binary.
const semcodeIndexer = "semcode-index"

// buildSemcodeIndex runs the indexer once per directory before the loop, so
// reviews can answer call-graph and type queries from an index.
//
// The builds are independent (one tree each) and the indexer is CPU/disk
// bound, so they run concurrently through a semaphore capped at
// semcodeIndexLanes: on a machine with more CPUs than directories every
// build starts at once, and on one with fewer the surplus waits instead of
// oversubscribing the CPUs the process may run on. Every directory still
// gets exactly one build; the cap changes only how many run at once. Output
// still goes to the terminal through runIndexer's DisplayWriters, so
// concurrent streams interleave line-wise as parallel reviews' output
// already does; the failure report names the first failing directory in run
// order, not whichever goroutine finished first. The per-directory timeout
// and the parent-context interrupt keep the sequential verdicts: a parent
// cancel still answers exitInterrupted before any per-directory failure is
// reported.
func buildSemcodeIndex(ctx context.Context, out io.Writer, runs []*dirRun) int {
	idx := agent.Resolve(semcodeIndexer)
	if idx == "" {
		return failExit("usage", fmt.Sprintf("Required tool not found in PATH: %s", semcodeIndexer))
	}
	for _, d := range runs {
		fmt.Fprintf(out, "Building semcode index in %s\n", d.dir)
	}
	type result struct {
		code     int
		timedOut bool
	}
	results := make([]result, len(runs))
	lanes := min(max(getSemcodeIndexLanes(), 1), len(runs))
	sem := make(chan struct{}, lanes)
	var wg sync.WaitGroup
	for i, d := range runs {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i] = result{code: 1}
				return
			}
			ictx, cancel := context.WithTimeout(ctx, getSemcodeIndexTimeout())
			code := runIndexer(ictx, idx, []string{"-s", "."}, d.dir)
			// The deadline is latched by the context that fired it, so reading it
			// after the cancel below still answers DeadlineExceeded for a build
			// that ran out of budget; a deadline that had not fired yet is not a
			// timeout to report.
			timedOut := errors.Is(ictx.Err(), context.DeadlineExceeded)
			cancel()
			results[i] = result{code: code, timedOut: timedOut}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return exitInterrupted
	}
	for i, d := range runs {
		r := results[i]
		if r.code == 0 {
			continue
		}
		var msg string
		switch {
		case r.timedOut:
			msg = fmt.Sprintf("semcode-index timed out after %v in %s", getSemcodeIndexTimeout(), d.dir)
		case r.code < 0:
			msg = fmt.Sprintf("semcode-index failed in %s (interrupted or killed)", d.dir)
		default:
			msg = fmt.Sprintf("semcode-index failed in %s with exit code %d", d.dir, r.code)
		}
		return failExit("failed", msg)
	}
	return exitOK
}

// runIndexer runs a helper binary to completion. Its output is not parsed or
// stored, only filtered on its way to the terminal.
//
// Both streams pass through the same display filter as every other child
// output, because the indexer reports what it walked and the reviewed tree
// names the files: a repository that ships a file name carrying an escape
// sequence or a bidi override would otherwise drive the operator's terminal
// through the one child whose output nobody filters.
//
// The child gets its own process group and the deadline kill takes down the
// whole group: semcode-index is an external binary that may have children of
// its own, and killing only its pid would orphan them (see runProc for the
// same rule applied to agents).
//
// Concurrent indexer runs share the terminal handles, and DisplayWriter
// writes a clean line as two dst writes (text, then newline) under only its
// own per-stream lock: without a lock shared across every writer on a
// handle, two directories' lines interleave mid-line. stdoutLock and
// stderrLock are held for one whole DisplayWriter Write or Flush call —
// one line's worth of output from one copy goroutine — so lines from
// different runs never split. (A lock per dst Write would not cover the
// text/newline pair.)
var stdoutLock, stderrLock sync.Mutex

type lockedStream struct {
	mu *sync.Mutex
	w  *normalize.DisplayWriter
}

func (s lockedStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func (s lockedStream) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Flush()
}

func runIndexer(ctx context.Context, bin string, args []string, dir string) int {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = runx.AbsPATHEnv()
	// One writer per stream: DisplayWriter is per-stream state, and the copy
	// goroutines for stdout and stderr run concurrently. The stream locks
	// serialize each handle across every concurrent run.
	stdout := lockedStream{&stdoutLock, normalize.NewDisplayWriter(os.Stdout)}
	stderr := lockedStream{&stderrLock, normalize.NewDisplayWriter(os.Stderr)}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runx.Guard(cmd, getIndexerWait())
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	err := cmd.Run()
	// Run has joined both copy goroutines, so whatever each held is final.
	if ferr := errors.Join(stdout.Flush(), stderr.Flush()); err == nil {
		err = ferr
	}
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return ee.ExitCode()
		}
		return 1
	}
	return 0
}
