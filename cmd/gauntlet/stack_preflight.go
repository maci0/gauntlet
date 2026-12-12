// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// stackPreflight runs one directory's stacked-mode checks before any agent
// (the suggestion agent included) can start: the dirty-checkout consent, the
// remote and gh validation, the pinned base fetch, and the snapshot worktree
// that prompt discovery reads instead of the checkout. The suggest step also
// reads the snapshot, through dirRun.scanDir.
func stackPreflight(ctx context.Context, d *dirRun, opts *options, carried dirHandoff,
	resumed bool, runID string, ownArtifacts map[string]bool,
	in *bufio.Reader, interactive bool, out io.Writer) error {

	cfg := runner.Config{
		Dir: d.dir, StackedPRs: true, PRBase: opts.prBase, PushRemote: opts.pushRemote,
		OwnArtifacts: ownArtifacts, RunID: runID,
		// A hot-reload successor continues an isolation decision already made
		// by the original process, and keeps the base commit it pinned:
		// prompting again could strand the run, and fetching again could hand
		// it a base that moved, splitting the resumed stack into a new one.
		AllowDirtyStack: resumed,
		ResumeStackTip:  carried.StackBaseTip,
	}
	if resumed && carried.StackBase != "" {
		cfg.PRBase = carried.StackBase
	}
	prep, err := runner.PrepareStack(ctx, cfg)
	if dirty, ok := errors.AsType[*runner.StackDirtyError](err); ok {
		proceed, confirmErr := confirmStackIsolationWith(out, in, interactive, opts, dirty)
		if confirmErr != nil {
			return confirmErr
		}
		if !proceed {
			return errAborted
		}
		cfg.AllowDirtyStack = true
		prep, err = runner.PrepareStack(ctx, cfg)
	}
	if err != nil {
		return err
	}
	for _, w := range prep.Warnings {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", w)
	}
	d.prep = prep
	d.repo = gitx.Open(d.dir)
	snap, err := d.repo.AddSnapshotWorktree(ctx, runID, prep.BaseTip)
	if err != nil {
		return fmt.Errorf("cannot create the base snapshot worktree in %s: %w", d.dir, err)
	}
	d.snapshot = snap
	return nil
}

// cleanupSnapshots removes the base snapshot checkouts a stacked run read its
// prompts and suggestion signals from. Callers defer it until the run ends;
// the snapshot is read only by prompt discovery and the suggest step, which
// run before the reviewers.
func cleanupSnapshots(runs []*dirRun) {
	for _, d := range runs {
		if d.snapshot == nil {
			continue
		}
		if err := d.snapshot.Remove(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: cannot remove snapshot worktree %s: %v\n", d.snapshot.Dir, err)
		} else if d.repo != nil {
			if err := d.repo.CleanWorktreeRoot(); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
			}
		}
	}
}

// errStackConfirm is the unattended refusal to review a dirty checkout from
// a fetched base. It is a sentinel so a path that happens to contain "--yes"
// is not read as this refusal.
var errStackConfirm = errors.New("stacked PRs need confirmation to exclude uncommitted changes; rerun with --yes")

// confirmStackIsolationWith makes the omission boundary explicit. A stacked
// run is safe beside a dirty checkout because it starts from a fetched remote
// commit, but silently reviewing a different tree from the one on screen is
// surprising. Unattended callers must opt in with --yes.
func confirmStackIsolationWith(out io.Writer, in *bufio.Reader, interactive bool, opts *options,
	dirty *runner.StackDirtyError) (bool, error) {
	// Only the first displayLimit names print and the total is a count of
	// the two lists, so read PathList's shown prefix off the raw lists
	// instead of sanitizing every path in a tree with thousands of
	// untracked files to print twenty (DisplayPaths). Tracked-then-
	// untracked order and sanitization match PathList and DisplayPaths.
	const displayLimit = 20
	total := len(dirty.Tracked) + len(dirty.Untracked)
	fmt.Fprintf(out, "\nUNCOMMITTED FILES (%d)\n", total)
	shown := 0
	for _, group := range [...][]string{dirty.Tracked, dirty.Untracked} {
		for _, path := range group {
			if shown == displayLimit {
				break
			}
			shown++
			fmt.Fprintf(out, "  %s\n", normalize.Sanitize(path))
		}
		if shown == displayLimit {
			break
		}
	}
	if total > displayLimit {
		fmt.Fprintf(out, "  ... and %d more\n", total-displayLimit)
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "These files stay in the original checkout.")
	fmt.Fprintln(out, "They will not be reviewed or included in the PRs.")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "STACK BASE")
	fmt.Fprintf(out, "  remote  %s\n", dirty.Remote)
	fmt.Fprintf(out, "  branch  %s\n", dirty.Base)
	fmt.Fprintln(out, "  After confirmation, gauntlet fetches this remote branch and starts")
	fmt.Fprintln(out, "  the isolated worktree from the fetched commit.")
	if flag := assumeFlag(opts); flag != "" {
		fmt.Fprintf(out, "Proceeding (%s).\n", flag)
		return true, nil
	}
	if !interactive {
		return false, errStackConfirm
	}
	fmt.Fprint(out, "Continue? [y/N] ")
	yes, ok := answeredYes(in, false)
	if !ok {
		fmt.Fprintln(out)
	}
	return yes, nil
}
