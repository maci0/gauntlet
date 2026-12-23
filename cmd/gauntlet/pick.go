// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/term"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/selfupdate"
	"github.com/maci0/gauntlet/internal/ui"
)

// cmdPick opens the launcher and runs what it composed. The launcher itself
// decides nothing: it hands back an argv, which goes through the same parser
// and the same run path as a hand-typed one, so there is no second way to
// start a run that could drift from the first.
func cmdPick(ctx context.Context, out io.Writer, opts *options) int {
	// The launcher composes one run for one tree, so a --dirs that names
	// several is refused rather than narrowed: taking the first would drop
	// the rest of the list without a word, and the run the user composed would
	// cover a different set of trees than the one they named.
	if len(opts.resolvedDirs) > 1 {
		return failExit("usage", fmt.Sprintf("pick reviews one directory; --dirs named %d. "+
			"Run gauntlet once per directory instead.", len(opts.resolvedDirs)))
	}
	if ui.NoTUI() {
		noteExit("tty_required", "pick refused: GAUNTLET_TUI is set",
			"Compose the run with flags, or unset GAUNTLET_TUI.")
		return failExit("tty_required", "pick was asked for, but GAUNTLET_TUI turns the alt-screen launcher off: a screen reader cannot navigate its repainted grid. Compose the run with flags instead (see gauntlet --help), or unset GAUNTLET_TUI.")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		const msg = "pick needs a terminal on stdin and stdout"
		noteExit("tty_required", msg, "Run gauntlet with flags instead of pick.")
		return failExit("tty_required", msg)
	}
	dir := opts.resolvedDirs[0]

	set, warnings, err := prompt.Discover(ctx, opts.promptDir, dir)
	if err != nil {
		if interrupted(ctx, err) {
			return exitInterrupted
		}
		return failExit("usage", err.Error())
	}
	// A dropped project prompt is a review the launcher will not offer and the
	// run will not schedule, and a conflicting duplicate is one of two files
	// where only one is ever read. main.go prints the same warnings for the
	// hand-typed path; a launcher that omitted them would let the same tree
	// report two different review sets depending on which way the run was
	// started.
	for _, w := range warnings {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", w)
	}
	if set.Len() == 0 {
		return failExit("usage", fmt.Sprintf("No reviews found for %s", dir))
	}

	branch, targets, dirty, err := treeState(ctx, dir)
	if err != nil {
		if interrupted(ctx, err) {
			return exitInterrupted
		}
		// A git failure leaves the launcher with no branch to name, and the
		// screen renders an empty branch as "this checkout".
		// An operator composing a run would read that as a tree with nothing to
		// merge into and nothing uncommitted, when the truth is that git never
		// answered. Saying so costs one line and keeps the composed run from
		// being chosen against a repository state nobody could read. A detached
		// HEAD is not an error here: CurrentBranch reports ("", nil) for it,
		// so it reaches the picker branchless instead of failing it.
		return failExit("failed", fmt.Sprintf("cannot read the repository state of %s: %v", dir, err))
	}
	selfupdate.Remember() // the screen may stay open for hours
	argv, ok, err := ui.Pick(ctx, ui.PickConfig{
		Dir:         dir,
		PromptDir:   opts.promptDir,
		Groups:      pickGroups(set),
		Reserved:    append(prompt.SetNames(), prompt.Suggest),
		FastSuggest: evidence.AgentName,
		Agents:      agent.Labels(agent.Installed()),
		Branch:      branch,
		Merge:       targets,
		Dirty:       dirty,
		CPUs:        availableCPUs(),
		Version:     version,
	})
	if err != nil {
		if interrupted(ctx, err) {
			return exitInterrupted
		}
		return failExit("failed", err.Error())
	}
	if !ok {
		if ctx.Err() != nil {
			return exitInterrupted
		}
		return exitOK
	}
	argv = append(argv, everyCommandFlags(opts)...)
	fmt.Fprintln(out, commandLine(argv))
	return run(argv)
}

// everyCommandFlags is the part of pick's own command line that the run it
// starts must repeat: the log file and the color choice. The output format
// stays behind: the schema says a launched run is not re-encoded.
func everyCommandFlags(opts *options) []string {
	var out []string
	if opts.logFile != "" {
		out = append(out, "--log="+opts.logFile)
	}
	if opts.noColor {
		out = append(out, "--no-color")
	}
	return out
}

// commandLine is the command that starts the CLI with argv, quoted so that a
// shell reads the same arguments from it.
func commandLine(argv []string) string {
	return normalize.Sanitize("gauntlet " + strings.Join(mapSlice(argv, humanize.ShellWord), " "))
}

// availableCPUs is the picker's concurrency ceiling: what a run started
// from here can actually run on, intersected with what --jobs accepts.
// GOMAXPROCS(0) reflects the process affinity mask and a cgroup quota,
// and the runtime keeps an unpinned default up to date as the mask
// moves. An explicit GOMAXPROCS=100 on a host pinned to one CPU still
// reads 100, so a pinned value is capped by the mask NumCPU counted at
// startup instead. NumCPU alone stays stale if the mask moves after
// startup, which is why the live GOMAXPROCS reading leads and NumCPU
// only caps it. The ceiling is also bounded by maxJobs: a picker that
// offers more --jobs than the parser accepts (64) composes a run its
// own refusal rejects.
func availableCPUs() int {
	n := runtime.GOMAXPROCS(0)
	if c := runtime.NumCPU(); c > 0 && n > c {
		n = c
	}
	return min(max(n, 1), maxJobs)
}

// pickGroups turns the discovered reviews into the launcher's collapsible
// categories: the named sets first, then whatever no set claims, so every
// review is reachable from the tree.
func pickGroups(set prompt.Set) []ui.PickGroup {
	describe := func(name string, rev prompt.Review) ui.PickReview {
		return ui.PickReview{Name: name, Desc: rev.Summary(), Project: rev.IsProject()}
	}
	claimed := map[string]bool{}
	var groups []ui.PickGroup
	for _, name := range prompt.SetNames() {
		if _, dynamic := prompt.DynamicSets[name]; dynamic {
			continue // "all" and "project" are views, not choices
		}
		var members []ui.PickReview
		for _, r := range prompt.Sets[name] {
			if rev, ok := set.Get(r); ok {
				members = append(members, describe(r, rev))
				claimed[r] = true
			}
		}
		if len(members) > 0 {
			groups = append(groups, ui.PickGroup{Name: name, Reviews: members})
		}
	}
	var rest []ui.PickReview
	for _, name := range set.Names() {
		if !claimed[name] {
			rev, _ := set.Get(name)
			rest = append(rest, describe(name, rev))
		}
	}
	if len(rest) > 0 {
		groups = append(groups, ui.PickGroup{Name: "other", Reviews: rest})
	}
	return groups
}

// treeState is what the launcher needs to know about the repository: the
// branch a run would sit on, the other local branches it could be merged
// into, and whether tracked files are dirty, which is what worktree isolation
// refuses. Untracked files do not block --jobs, so they do not block the
// launcher either. Outside a git repository there is none of it, and the
// launcher simply does not offer those choices.
//
// A git that cannot answer is not a repository with nothing to say.
// CurrentBranch already goes to some lengths to keep a detached HEAD
// ("", nil) apart from a broken repository, and this was the one caller that
// threw the distinction away: a failing git rendered as a branchless, clean
// checkout, and an operator composing a run would read that as a tree with
// nothing to merge into and nothing uncommitted. A directory git does not
// manage is still not a failure (there is no branch to offer), so
// ErrNotRepository keeps the preflight's answers empty instead of refusing
// the launcher over a tree that never had git state to read. A detached
// HEAD likewise reaches the caller as ("", nil): branchless, not an error.
func treeState(ctx context.Context, dir string) (branch string, targets []string, dirty bool, err error) {
	branch, targets, dirty, _, err = treeStateRepo(ctx, dir)
	return branch, targets, dirty, err
}

// treeStateRepo is treeState plus the repository verdict CurrentBranch
// already reached: the web config preview needs it to choose the bundled
// set for a non-repository directory, and asking git a second time for the
// same answer cost one sequential git startup per config, prompt-preview,
// and argv-preview request. isRepo is false only on the not-a-repository
// answer treeState folds to ("", nil, false, nil); a detached HEAD is a
// repository with an empty branch, so it stays true.
func treeStateRepo(ctx context.Context, dir string) (branch string, targets []string, dirty bool, isRepo bool, err error) {
	repo := gitx.Open(dir)
	// The three probes are independent reads of one tree and pay three
	// git startups; run them together instead of in sequence. Repo
	// reads are safe concurrently (status_concurrent_test pins Status
	// against a shared own-artifact set), and each probe
	// keeps its own error so the distinctions above survive: a
	// not-a-repository answer still reads as no branch to offer, and a
	// broken store still fails rather than rendering a clean tree.
	var (
		wg                     sync.WaitGroup
		branches               []string
		ch                     gitx.Changes
		branchesErr, statusErr error
	)
	wg.Go(func() { branches, branchesErr = repo.Branches(ctx) })
	wg.Go(func() { ch, statusErr = repo.Status(ctx, nil) })
	branch, err = repo.CurrentBranch(ctx)
	wg.Wait()
	if err != nil {
		if gitx.IsNotRepository(err) {
			return "", nil, false, false, nil
		}
		return "", nil, false, false, err
	}
	// Branches and Status read the same tree CurrentBranch just proved
	// is a repository; their errors are genuine failures, not the
	// not-a-repository case handled above.
	if err := cmp.Or(branchesErr, statusErr); err != nil {
		return "", nil, false, true, err
	}
	for _, b := range branches {
		if b != branch {
			targets = append(targets, b)
		}
	}
	return branch, targets, len(ch.Tracked) > 0, true, nil
}
