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
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runx"
)

// Vars so a test can shrink them before it starts a build and restore them
// once the build has returned.
var (
	// semcodeIndexTimeout bounds one directory's index build, so a wedged
	// one cannot hang the run before its first review.
	semcodeIndexTimeout = 30 * time.Minute
	// indexerWait is how long Run may outlive the indexer before its pipes
	// are closed.
	indexerWait = runx.WaitGrace
	// semcodeIndexLanes caps how many indexer processes run at once.
	semcodeIndexLanes = availableCPUs
)

// semcodeIndexer is the helper --semcode builds the index with, named once
// for run()'s check, the build, and the --dry-run warning.
const semcodeIndexer = "semcode-index"

// buildSemcodeIndex runs the indexer once per directory before the loop, so
// reviews can answer call-graph and type queries from an index.
//
// The builds run together, at most semcodeIndexLanes at once, since the
// indexer is bound by CPU and disk. Their output interleaves by line. The
// failure reported is that of the first directory in run order, and an
// interrupt of the run comes before any failure.
func buildSemcodeIndex(ctx context.Context, out io.Writer, runs []*dirRun) int {
	idx := agent.Resolve(semcodeIndexer)
	if idx == "" {
		return failExit("usage", fmt.Sprintf("Required tool not found in PATH: %s", semcodeIndexer))
	}
	for _, d := range runs {
		fmt.Fprintf(out, "Building semcode index in %s\n", normalize.Sanitize(d.dir))
	}
	type result struct {
		err      error
		timedOut bool
	}
	results := make([]result, len(runs))
	lanes := min(semcodeIndexLanes(), len(runs))
	sem := make(chan struct{}, lanes)
	var wg sync.WaitGroup
	for i, d := range runs {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i] = result{err: ctx.Err()}
				return
			}
			ictx, cancel := context.WithTimeout(ctx, semcodeIndexTimeout)
			err := runIndexer(ictx, out, idx, []string{"-s", "."}, d.dir)
			// A deadline that fired stays readable after the cancel; one
			// that did not is no timeout.
			timedOut := errors.Is(ictx.Err(), context.DeadlineExceeded)
			cancel()
			results[i] = result{err: err, timedOut: timedOut}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return exitInterrupted
	}
	for i, d := range runs {
		r := results[i]
		if r.err == nil {
			continue
		}
		exit, _ := errors.AsType[*exec.ExitError](r.err)
		var msg string
		switch {
		case r.timedOut:
			msg = fmt.Sprintf("semcode-index timed out after %v in %s", semcodeIndexTimeout, d.dir)
		case exit == nil:
			msg = fmt.Sprintf("semcode-index failed in %s: %v", d.dir, r.err)
		case exit.ExitCode() < 0:
			msg = fmt.Sprintf("semcode-index failed in %s (interrupted or killed)", d.dir)
		default:
			msg = fmt.Sprintf("semcode-index failed in %s with exit code %d", d.dir, exit.ExitCode())
		}
		return failExit("failed", msg)
	}
	return exitOK
}

// stdoutLock and stderrLock are held for one Write or Flush, so what one
// indexer writes at a time stays in one piece.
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

// runIndexer runs a helper binary to completion, its stdout on out. The
// reviewed tree names the files the indexer reports, so its output is
// filtered: an escape sequence or a bidi override must not reach the
// terminal.
//
// The deadline kills the child's whole process group, since semcode-index
// may have children of its own (runProc does the same for agents).
func runIndexer(ctx context.Context, out io.Writer, bin string, args []string, dir string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = runx.EnvIn(dir)
	// One writer per stream: a DisplayWriter has state, and stdout and
	// stderr are copied concurrently.
	stdout := lockedStream{&stdoutLock, normalize.NewDisplayWriter(out)}
	stderr := lockedStream{&stderrLock, normalize.NewDisplayWriter(os.Stderr)}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runx.Guard(cmd, indexerWait)
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	err := cmd.Run()
	// Run has joined both copy goroutines, so whatever each held is final.
	if ferr := errors.Join(stdout.Flush(), stderr.Flush()); err == nil {
		err = ferr
	}
	return err
}
