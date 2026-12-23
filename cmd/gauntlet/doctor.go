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
// present. An empty total (no agent defined, no helper in either class)
// reads red, not green: 0 == 0 would claim a complete inventory of nothing,
// and the red cell is the one asking why the class is empty.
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
	// git's floor is a documented requirement, and an older one fails every
	// review with "unknown option: --end-of-options" rather than anything that
	// names the cause. A resolved git whose version cannot be read is named too:
	// no line at all reads as a floor check that passed.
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
			// An entry with alternatives is present when any of its binaries
			// resolved, and is named by its primary, the way SplitTools
			// hands the same entry to the prompt.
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

	// Which tree this process reads, and where the answer came from, plus
	// where persistent definitions are read from: a run that wrote somewhere
	// unexpected cannot otherwise be told apart from one that did not. Printed
	// before the verdict, because a box with no agent CLI is exactly the box
	// whose state root is in question. The definitions file is named only when
	// it exists.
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

// printHistory reports what the state tree holds, so a restore is checked
// rather than assumed: a journal without its index row is a run a listing will
// reconstruct, and an index row without its journal is a run nothing can read
// back. None of it changes the verdict.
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

// printUnlanded names the lane branches a run kept because their merge did not
// land. Their commits are in the reviewed repository and in no copy of the
// state tree, so a machine retired with them on it loses the review itself.
// The names come from that repository: they are sanitized here.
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

// unlandedShown is how many branch names the unlanded-review line prints.
// A machine that accumulated conflicts is exactly the machine this line is for,
// and a list that scrolls the rest of the report away helps nobody.
const unlandedShown = 5

// laneBundleHint is what keeps the commits those branches hold. The journal
// names the branch and nothing about what is on it, so recovering the work
// means copying the refs, which is one command and is not done by any backup of
// the state tree.
const laneBundleHint = "git bundle create <file> --all"

// laneBranches lists the lane branches the repository this process runs in
// still holds. The working directory, not the reviewed tree a run would pick:
// doctor reports on the machine it was started in, and a directory that is not
// a repository has no branches to name. A listing that fails reports its
// failure rather than nothing: unlanded work is the one output no state-tree
// backup holds, so a doctor that read "no branches" over a store it could
// not list would tell an operator the reviews are safe when it never looked.
func laneBranches() ([]string, error) {
	return gitx.Open(".").LaneBranches(context.Background())
}

// envSettingLine reports which documented variables this process actually
// saw, so an operator can tell a knob that is unset from one set to empty.
// Nothing here interprets a value, because the rules differ per variable.
//
// GAUNTLET_HOME is left out: the State line above already names it and where
// it came from. A variable carrying a secret is reported as present and never
// as a value, and any other value is redacted: an OTLP endpoint can hold a
// password and an SSH command a token, and this report gets pasted.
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
// when it can. A root that does not exist yet is not a problem for that
// reason alone: the first run creates it. What decides there is the chain
// above it, which the same check answers, so nothing here is created on
// doctor's account.
//
// Writability is proved by creating a temp file in the root and removing
// it. The root is gauntlet's own directory and every run writes there, so
// the probe touches nothing the operator has not already agreed to; asking
// the kernel instead needs a direct dependency on x/sys for one call.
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

// uncreatableChain reports why a run could not create the directories it
// journals into under root, or "" when it could.
//
// The writability probe beside it answers a different question: a plain create
// in the root succeeds while every journal write is still refused, because each
// one goes through MkdirAllPrivateDurable, which will not create through a
// component that is not a real directory. That is a root whose runs/ or
// pruned/ arrived as a symlink -- the reviewed tree ships one when the root
// degraded to .gauntlet beside it -- and a root reached through such a
// component, such as /var on macOS or a home directory that is a link. A run
// that cannot journal says so in one warning line that scrolls past mid-run,
// so the tree then stops recording with nothing else to notice it: here it is
// the finding, before the verdict.
func uncreatableChain(root string) string {
	for _, sub := range journal.StateSubdirs() {
		if err := gauntlethome.CheckChain(filepath.Join(root, sub)); err != nil {
			return fmt.Sprintf("%s cannot be created: %v", filepath.Join(root, sub), err)
		}
	}
	return ""
}

// unmatchedRuns names what the index and the journals do not agree about, in
// the direction that decides whether the run can come back. A journal the
// index does not name is a run that died before its summary row, and the next
// listing appends one from the event stream. The other direction cannot be
// repaired: a row whose journal is gone names a run no copy of the tree holds,
// which is the state a half-restored archive leaves behind, and pointing at a
// listing to fix it would send an operator after a command that cannot bring
// the run back.
func unmatchedRuns(st journal.Status) string {
	if st.Journals == 0 {
		return fmt.Sprintf("%s named by the index with no journal on disk, and no listing can rebuild %s",
			humanize.Plural(st.Disagreed, "row", "rows"),
			humanize.Plural(st.Disagreed, "it", "them"))
	}
	return fmt.Sprintf("%d not matched by the index (gauntlet runs repairs what it can reconstruct)", st.Disagreed)
}

// sweepProbeLeftovers removes probe files an earlier doctor was killed before
// it could unlink, so a crash does not leave one behind per run. A removal
// that fails is swallowed on purpose: it means the same thing the probe is
// about to report, and the probe's own create-close-remove is what surfaces
// it with the path and the reason. The prefix cannot match anything but a
// probe file: the name is reserved for this, and every other file the tool
// writes carries a different one. The age cutoff keeps a doctor running now
// from unlinking the probe a second one is in the middle of writing.
func sweepProbeLeftovers(root string) {
	gauntlethome.SweepStaleTemps(root, stateProbePrefix, stateProbeMaxAge, nil)
}

// stateProbePrefix names the temp file the writability probe creates, so one
// left behind by an interrupted doctor is recognizable and never mistaken
// for a run journal.
const stateProbePrefix = ".gauntlet-doctor-"

// stateProbeMaxAge is how old a probe file has to be before the sweep takes it.
// A probe lives for the length of one create, write, close, and remove, so any
// file older than this belongs to a doctor that did not get that far.
const stateProbeMaxAge = time.Minute
