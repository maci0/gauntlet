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

// cmdPick opens the launcher and runs what it composed: an argv, parsed and
// run like a hand-typed one, so there is no second way to start a run.
func cmdPick(ctx context.Context, out io.Writer, opts *options) int {
	// Taking the first of several would run the composed review on a tree
	// list other than the one named.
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
	// As in run, so that both ways to start show which project prompts were
	// dropped or duplicated.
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
		// The screen renders an empty branch as "this checkout", so a
		// failing git would read as a clean tree with nothing to merge into.
		// A detached HEAD is not an error: CurrentBranch reports ("", nil).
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
	argv = append(inPlace(argv, dir), everyCommandFlags(opts)...)
	fmt.Fprintln(out, commandLine(argv))
	return runArgs(argv)
}

// inPlace is argv without the "-C dir" the launcher begins it with, when the run
// starts in dir as it is and --dir would read the name as another one.
func inPlace(argv []string, dir string) []string {
	if cwd, err := os.Getwd(); err != nil || cwd != dir || literalDir(dir) || len(argv) < 2 || argv[0] != "-C" {
		return argv
	}
	return argv[2:]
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

// availableCPUs is the picker's concurrency ceiling: the CPUs a run started
// from here can use, and no more --jobs than the parser accepts. GOMAXPROCS
// leads because the runtime keeps it current with the affinity mask and the
// cgroup quota. A pinned value does not follow them, so NumCPU, counted at
// startup, caps it.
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
// branch a run would sit on, the local branches it could be merged into, and
// whether tracked files are dirty, which --jobs refuses. Untracked files do
// not count.
//
// Outside a repository all of it is empty, and the launcher does not offer
// those choices. A git that cannot answer is an error: rendered as a clean
// checkout without a branch, it would mislead whoever composes the run. A
// detached HEAD has an empty branch and no error.
func treeState(ctx context.Context, dir string) (branch string, targets []string, dirty bool, err error) {
	branch, targets, dirty, _, err = treeStateRepo(ctx, dir)
	return branch, targets, dirty, err
}

// treeStateRepo is treeState plus whether dir is in a repository, for the
// web preview, which picks the bundled set without one. Asking git again
// took one more process per request.
func treeStateRepo(ctx context.Context, dir string) (branch string, targets []string, dirty bool, isRepo bool, err error) {
	repo := gitx.Open(dir)
	// Three independent reads, each a git process, so they run together.
	// Each keeps its own error for the distinctions above.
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
	// dir is in a repository, so these are genuine failures.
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
