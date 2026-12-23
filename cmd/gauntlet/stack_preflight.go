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
	"slices"

	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// stackPreflight runs one directory's stacked-mode checks before any agent
// starts, the suggest step's included: the dirty-checkout consent, the
// remote and gh validation, the pinned base fetch, and the snapshot worktree
// that discovery and the suggest step read (dirRun.scanDir).
func stackPreflight(ctx context.Context, d *dirRun, opts *options, carried dirHandoff,
	resumed bool, runID string, ownArtifacts map[string]bool,
	in *bufio.Reader, interactive bool, out io.Writer) error {

	cfg := runner.Config{
		Dir: d.dir, StackedPRs: true, PRBase: opts.prBase, PushRemote: opts.pushRemote,
		OwnArtifacts: ownArtifacts, RunID: runID,
		// A hot-reload successor keeps the consent and the base its
		// predecessor pinned: asking again could strand the run, and a base
		// that moved would split the resumed stack in two.
		AllowDirtyStack: resumed,
		ResumeStackTip:  carried.StackBaseTip,
	}
	if resumed && carried.StackBase != "" {
		cfg.PRBase = carried.StackBase
	}
	prep, err := runner.PrepareStack(ctx, cfg)
	if dirty, ok := errors.AsType[*runner.StackDirtyError](err); ok {
		proceed, confirmErr := confirmStackIsolationWith(ctx, out, in, interactive, opts, dirty)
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

// cleanupSnapshots removes the base snapshot checkouts of a stacked run.
// Only discovery and the suggest step read them.
func cleanupSnapshots(runs []*dirRun) {
	for _, d := range runs {
		if d.snapshot == nil {
			continue
		}
		if err := d.snapshot.Remove(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: cannot remove snapshot worktree %s: %v\n", d.snapshot.Dir, err)
			continue
		}
		d.snapshot = nil
		if d.repo != nil {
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

// confirmStackIsolationWith names what a stacked run leaves out. It starts
// from a fetched commit, not from the tree on screen, so without a terminal
// it needs --yes.
func confirmStackIsolationWith(ctx context.Context, out io.Writer, in *bufio.Reader, interactive bool, opts *options,
	dirty *runner.StackDirtyError) (bool, error) {
	// Only the paths shown are sanitized: a tree can hold thousands of
	// untracked files.
	const displayLimit = 20
	paths := slices.Concat(dirty.Tracked, dirty.Untracked)
	fmt.Fprintf(out, "\nUNCOMMITTED FILES (%d)\n", len(paths))
	for _, path := range paths[:min(len(paths), displayLimit)] {
		fmt.Fprintf(out, "  %s\n", normalize.Sanitize(path))
	}
	if len(paths) > displayLimit {
		fmt.Fprintf(out, "  ... and %d more\n", len(paths)-displayLimit)
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "These files stay in the original checkout.")
	fmt.Fprintln(out, "They will not be reviewed or included in the PRs.")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "STACK BASE")
	fmt.Fprintf(out, "  remote  %s\n", normalize.Sanitize(dirty.Remote))
	fmt.Fprintf(out, "  branch  %s\n", normalize.Sanitize(dirty.Base))
	fmt.Fprintln(out, "  After confirmation, gauntlet fetches this remote branch and starts")
	fmt.Fprintln(out, "  the isolated worktree from the fetched commit.")
	if flag := assumeFlag(opts); flag != "" {
		fmt.Fprintf(out, "Proceeding (%s).\n", flag)
		return true, nil
	}
	if !interactive {
		return false, errStackConfirm
	}
	return ask(ctx, out, in, opts, "Continue? [y/N] ", false), ctx.Err()
}
