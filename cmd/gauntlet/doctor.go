// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/runx"
)

func probeTools() (map[string]string, func(string) bool) {
	custom := agent.CustomNames()
	probeNames := append(agent.AllProbeNames(), custom...)
	for _, n := range custom {
		probeNames = append(probeNames, agent.Binary(n))
	}
	found := agent.ResolveMany(probeNames)
	have := func(name string) bool {
		for alt := range strings.SplitSeq(name, "|") {
			if found[alt] != "" {
				return true
			}
		}
		return false
	}
	return found, have
}

// ratioLabel reports n of total installed, green only when every one is
// present. An empty total is red: 0 of 0 would claim a complete inventory.
func ratioLabel(pal report.Palette, n, total int) string {
	s := fmt.Sprintf("%d/%d", n, total)
	switch {
	case total > 0 && n == total:
		return pal.Green(s)
	case n > 0:
		return pal.Yellow(s)
	default:
		return pal.Red(s)
	}
}

// doctorProbe is one reading of this machine. The text report prints it as
// read; the JSON one redacts it, because that copy is pasted into issues.
type doctorProbe struct {
	agents []doctorAgentRow
	// runnable is whether a run here could launch an agent.
	runnable bool
	have     func(string) bool
	// gitVersion is the `git --version` line, empty when none was read.
	gitVersion    string
	sandbox       string
	sandboxErr    error
	root, problem string
	// The counts behind a restore drill. Each failure is kept beside its zero,
	// so an unreadable file never reads as an absent one.
	history                          journal.Status
	customAgents, presets            int
	historyErr, agentsErr, presetErr error
	unlanded                         []string
	unlandedErr                      error
}

func probeDoctor(overrides map[string]string) *doctorProbe {
	found, have := probeTools()
	root, _ := gauntlethome.Dir()
	p := &doctorProbe{have: have, root: root, problem: stateRootProblem(root)}
	for _, a := range agent.AllNames() {
		row := buildDoctorAgentRow(a, found, overrides)
		// An explicit --bin is the user vouching for one exact file, so a
		// runnable override counts even when nothing auto-detects.
		p.runnable = p.runnable || row.Usable || binRunnable(overrides[a])
		p.agents = append(p.agents, row)
	}
	if have("git") {
		p.gitVersion = gitx.Version(context.Background())
	}
	p.sandbox, _, p.sandboxErr = runner.SandboxSupport()
	p.history, p.historyErr = journal.Inspect()
	p.customAgents, p.agentsErr = agent.DefinitionsOnDisk(filepath.Join(root, "agents.json"))
	p.presets, p.presetErr = presetsOnDisk(filepath.Join(root, "presets"))
	p.unlanded, p.unlandedErr = laneBranches()
	return p
}

// code is exitFail when no agent can be launched at all or the state root
// cannot hold a journal.
func (p *doctorProbe) code() int {
	if p.runnable && p.problem == "" {
		return exitOK
	}
	return exitFail
}

// doctor prints which agent CLIs and helper tools are installed and returns
// the probe's code, or exitFail when the report cannot be written.
func doctor(out io.Writer, pal report.Palette, overrides map[string]string, width int) int {
	p := probeDoctor(overrides)
	var w bytes.Buffer
	line := func(s string) { fmt.Fprintln(&w, s) }
	mark := func(ok bool, missing func(string) string) string {
		if ok {
			return pal.Green("✓")
		}
		return missing("✗")
	}
	tool := func(mark, name, detail string) { fmt.Fprintf(&w, "  %s %-24s %s\n", mark, name, detail) }

	line(pal.Bold("Agent CLIs") + pal.Dim("  (✓ installed, ✗ missing; at least one required)"))
	installed := 0
	for _, a := range p.agents {
		if a.Installed {
			installed++
		}
		note := ""
		if a.Note != "" {
			style := pal.Dim
			if a.broken {
				style = pal.Red
			}
			note = style("  " + normalize.Sanitize(a.Note))
		}
		fmt.Fprintf(&w, "  %s %s%s\n", mark(a.Installed, pal.Dim), a.Name, note)
	}

	line("\n" + pal.Bold("Core tools") + pal.Dim("  (used by every review)"))
	coreHave := 0
	for _, c := range agent.CoreTools {
		ok := p.have(c.Name)
		if ok {
			coreHave++
		}
		tool(mark(ok, pal.Yellow), strings.ReplaceAll(c.Name, "|", " or "), pal.Dim(c.Purpose))
	}
	// An older git fails every review with "unknown option:
	// --end-of-options", which names no cause. An unread version is named
	// too, or the check would seem to have passed.
	if p.have("git") {
		below, known := gitx.BelowFloor(p.gitVersion)
		switch {
		case p.gitVersion == "":
			tool(pal.Yellow("✗"), "git version",
				pal.Yellow("no version read from git --version; floor "+gitx.MinVersion+" not checked"))
		case !known:
			tool(pal.Yellow("✗"), "git version", pal.Yellow("no version in "+strconv.Quote(p.gitVersion)))
		case below:
			tool(pal.Red("✗"), "git version",
				pal.Red(p.gitVersion+" is older than "+gitx.MinVersion+", which every review needs"))
		default:
			tool(pal.Green("✓"), "git version", pal.Dim(p.gitVersion))
		}
	}
	// Whether this host can confine filesystem writes decides whether a
	// default (non---no-sandbox) run starts, so it sits beside the git floor.
	if p.sandboxErr != nil {
		tool(pal.Red("✗"), "filesystem sandbox",
			pal.Red("unavailable ("+p.sandboxErr.Error()+"); runs need --no-sandbox here"))
	} else {
		tool(pal.Green("✓"), "filesystem sandbox", pal.Dim(p.sandbox))
	}

	line("\n" + pal.Bold("Per-review helpers") + pal.Dim("  (* = worth installing anywhere)"))
	reviews := agent.AllReviews()
	fuzzy.Sort(reviews)
	nameCol := report.ReviewNameColumn(reviews)
	// Tallies are over unique binaries: many tools serve more than one review.
	seen := map[string]bool{}
	for _, review := range reviews {
		tools := agent.ReviewTools[review]
		if len(tools) == 0 {
			line("  " + report.PadCells(review, nameCol) + " " + pal.Dim("no external tools"))
			continue
		}
		n := 0
		cells := make([]string, len(tools))
		for i, t := range tools {
			// Present when any alternative resolved, and named by its
			// primary, as in the prompt.
			label, _, _ := strings.Cut(t, "|")
			ok := p.have(t)
			if ok {
				n++
			}
			seen[label] = ok || seen[label]
			// The '*' carries the recommended distinction when color is off;
			// styling only reinforces it.
			missing, emphasis := pal.Dim, pal.Dim
			if agent.RecommendedTools[label] {
				label += "*"
				missing, emphasis = pal.Yellow, pal.Bold
			}
			if !ok {
				label = emphasis(label)
			}
			cells[i] = mark(ok, missing) + " " + label
		}
		line("  " + report.PadCells(review, nameCol) + " " + ratioLabel(pal, n, len(tools)) + " " +
			strings.Join(cells, "  "))
	}

	var recHave, recAll, optHave int
	for t, ok := range seen {
		rec := agent.RecommendedTools[t]
		if rec {
			recAll++
		}
		switch {
		case ok && rec:
			recHave++
		case ok:
			optHave++
		}
	}
	fmt.Fprintf(&w, "\n%s %s   %s %s   %s %s   %s %s\n",
		pal.Bold("Agents"), ratioLabel(pal, installed, len(p.agents)),
		pal.Bold("Core"), ratioLabel(pal, coreHave, len(agent.CoreTools)),
		pal.Bold("Recommended"), ratioLabel(pal, recHave, recAll),
		pal.Bold("Stack-specific"), ratioLabel(pal, optHave, len(seen)-recAll))

	// The tree this process reads, where that answer came from, and the
	// definitions file if there is one. Before the verdict, since a machine
	// with no agent CLI is the one whose state root is in question.
	line(pal.Dim("State: " + p.root + "  (" + gauntlethome.Source() + ")"))
	if f := agent.CustomFilePath(); f != "" {
		if _, err := os.Stat(f); err == nil {
			line(pal.Dim("Definitions: " + f))
		}
	}
	line(pal.Dim(envSettingLine()))
	// A run that cannot journal says so in one warning that scrolls past
	// mid-run. Here it is the finding, before the verdict.
	if p.problem != "" {
		line(pal.Red("State root unusable: " + p.problem))
	}
	p.printHistory(line, pal)
	p.printUnlanded(line, pal)
	if !p.runnable {
		msg := "No agent CLI found: install one to run reviews."
		if installed > 0 {
			msg = "No auto-detectable agent CLI found: install one, or name an opt-in agent with --agents."
		}
		line(pal.Red(msg))
	} else {
		if missing := missingRecommended(p.have); len(missing) > 0 {
			line(pal.Dim("Worth installing: ") + report.WrapIndent(strings.Join(missing, " "), width, 2))
		}
		line(pal.Dim(tokenSourceLine))
		line(pal.Dim("Stack-specific tools only matter for the languages you review."))
	}
	if _, err := out.Write(w.Bytes()); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write doctor report: %v", err))
	}
	return p.code()
}

// printHistory reports what the state tree holds, so that a restore can be
// checked. None of it changes the verdict.
func (p *doctorProbe) printHistory(line func(string), pal report.Palette) {
	if p.historyErr != nil {
		line(pal.Yellow("Run history unreadable: " + p.historyErr.Error()))
		return
	}
	st := p.history
	if st.Journals > 0 || st.Pruned > 0 || st.Rows > 0 {
		held := "Run history: " + humanize.Plural(st.Journals, "journal", "journals")
		if st.Disagreed > 0 {
			line(pal.Yellow(held + ", " + unmatchedRuns(st)))
		} else {
			line(pal.Dim(held + ", index agrees"))
		}
	}
	if st.Pruned > 0 {
		line(pal.Dim("  " + humanize.Plural(st.Pruned, "pruned run", "pruned runs") +
			" still recoverable: gauntlet runs --restore <run-id>"))
	}
	// A journal cut mid-line replays as a shorter run that looks whole, and
	// the counts above cannot show it.
	if st.Truncated > 0 {
		line(pal.Yellow("  " + humanize.Plural(st.Truncated, "journal ends", "journals end") +
			" mid-line: its last events are missing, so it lists as a shorter run"))
	}
	// A tree restored without agents.json or presets/ lists its history whole
	// and has lost both anyway.
	if p.agentsErr != nil {
		line(pal.Yellow("Agent definitions unreadable: " + normalize.Sanitize(p.agentsErr.Error())))
	} else if p.customAgents > 0 {
		line(pal.Dim("  " + humanize.Plural(p.customAgents, "custom agent definition", "custom agent definitions")))
	}
	if p.presetErr != nil {
		line(pal.Yellow("Dashboard presets unreadable: " + p.presetErr.Error()))
	} else if p.presets > 0 {
		line(pal.Dim("  " + humanize.Plural(p.presets, "saved dashboard preset", "saved dashboard presets")))
	}
}

// printUnlanded names the lane branches a run kept because their merge did
// not land. Their commits are only in the reviewed repository, so a machine
// retired with them loses the reviews. The names come from there too, and
// are sanitized.
func (p *doctorProbe) printUnlanded(line func(string), pal report.Palette) {
	if p.unlandedErr != nil {
		line(pal.Yellow("Unlanded reviews unreadable: " + normalize.Sanitize(p.unlandedErr.Error())))
		return
	}
	if len(p.unlanded) == 0 {
		return
	}
	line(pal.Yellow("Unlanded reviews: " + humanize.Plural(len(p.unlanded), "branch", "branches") +
		" a run kept after a merge that did not land"))
	shown := p.unlanded[:min(len(p.unlanded), unlandedShown)]
	for _, name := range shown {
		line("  " + normalize.Sanitize(name))
	}
	if rest := len(p.unlanded) - len(shown); rest > 0 {
		line(pal.Dim(fmt.Sprintf("  and %d more", rest)))
	}
	line(pal.Dim("  nothing else holds their commits: " + laneBundleHint))
}

// unlandedShown bounds the branch names printed, so a long list does not
// scroll the rest of the report away.
const unlandedShown = 5

// laneBundleHint keeps the commits of those branches, which no backup of the
// state tree does: the journal only names the branch.
const laneBundleHint = "git bundle create <file> --all"

// laneBranches lists the lane branches in the repository doctor was started
// in, not in a tree a run would review. Outside a repository there are none.
// A listing that fails is an error: "no branches" would call the reviews
// safe unchecked.
func laneBranches() ([]string, error) {
	return gitx.Open(".").LaneBranches(context.Background())
}

// envSettingLine reports which documented variables this process saw, so an
// unset one can be told from an empty one.
//
// The State line already covers GAUNTLET_HOME. A secret is only reported as
// present, and every other value is redacted, because this report gets
// pasted: an OTLP endpoint can hold a password and an SSH command a token.
func envSettingLine() string {
	var set []string
	for _, e := range helpEnvVars {
		value, present := os.LookupEnv(e.Name)
		switch {
		case !present || e.Name == "GAUNTLET_HOME":
			continue
		case e.Secret:
			value = "(set)"
		case value == "":
			value = "(empty)"
		default:
			value = normalize.Sanitize(runx.RedactUserinfo(runx.RedactSecrets(value)))
		}
		set = append(set, e.Name+"="+value)
	}
	if len(set) == 0 {
		return "Environment: no documented variable is set"
	}
	return "Environment: " + strings.Join(set, ", ")
}

// binRunnable reports whether an explicit --bin path names a file that could
// be executed: present, regular, and carrying an execute bit.
func binRunnable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// stateRootProblem says why the state root cannot hold a run journal, or ""
// when it can. The first run creates a missing root, so then the chain above
// it decides, and nothing is created here.
//
// Writability is proved by creating and removing a file in the root, where
// every run writes. Asking the kernel would take a dependency on x/sys.
func stateRootProblem(root string) string {
	fi, err := os.Stat(root)
	switch {
	case os.IsNotExist(err):
		return uncreatableChain(root)
	case err != nil:
		return fmt.Sprintf("%s cannot be read: %v", root, err)
	case !fi.IsDir():
		return root + " is not a directory"
	}
	sweepProbeLeftovers(root)
	f, err := os.CreateTemp(root, stateProbePrefix+"*")
	if err != nil {
		return fmt.Sprintf("%s is not writable: %v", root, err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Sprintf("%s is not writable: %v", root, err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Sprintf("%s holds %s that cannot be removed: %v", root, name, err)
	}
	return uncreatableChain(root)
}

// uncreatableChain reports why a run could not create its journal
// directories under root, or "" when it could.
//
// A plain create in the root can succeed while every journal write is
// refused: MkdirAllPrivateDurable does not create through a symlink, such as
// a planted runs/ or pruned/, /var on macOS, or a home directory that is a
// link. The run itself says so only in a warning that scrolls past.
func uncreatableChain(root string) string {
	for _, sub := range journal.StateSubdirs() {
		if err := gauntlethome.CheckChain(filepath.Join(root, sub)); err != nil {
			return fmt.Sprintf("%s cannot be created: %v", filepath.Join(root, sub), err)
		}
	}
	return ""
}

// unmatchedRuns names what the index and the journals disagree about. A
// journal without a row is a run that died before its summary, and the next
// listing appends one. A row without a journal, as a half-restored archive
// leaves behind, cannot be repaired, so no command is named for it.
func unmatchedRuns(st journal.Status) string {
	if st.Journals == 0 {
		return fmt.Sprintf("%s named by the index with no journal on disk, and no listing can rebuild %s",
			humanize.Plural(st.Disagreed, "row", "rows"),
			humanize.Plural(st.Disagreed, "it", "them"))
	}
	return fmt.Sprintf("%d not matched by the index (gauntlet runs repairs what it can reconstruct)", st.Disagreed)
}

// sweepProbeLeftovers removes the probe files of doctors killed before they
// could. A failed removal is ignored: the probe that follows reports the
// cause. The age spares the probe of a doctor running now.
func sweepProbeLeftovers(root string) {
	gauntlethome.SweepStaleTemps(root, stateProbePrefix, stateProbeMaxAge, nil)
}

// stateProbePrefix names the probe files, and no other file.
const stateProbePrefix = ".gauntlet-doctor-"

// stateProbeMaxAge is far longer than a probe's one create, close, and
// remove.
const stateProbeMaxAge = time.Minute
