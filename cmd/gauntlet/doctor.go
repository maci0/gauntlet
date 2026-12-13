// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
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
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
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

// doctor reports which agent CLIs and helper tools are installed. It returns
// exitFail when no agent can be launched at all, when the state root cannot be
// written to, or when the report cannot be written.
func doctor(out io.Writer, pal report.Palette, overrides map[string]string, width int) (code int) {
	w := report.ErrWriter{Out: out}
	defer func() {
		if w.Err != nil {
			code = failExit("failed", fmt.Sprintf("cannot write doctor report: %v", w.Err))
		}
	}()

	// One parallel probe for every binary, instead of one blocking lookup per
	// question. A blocking lookup per question costs repeated stat calls on a
	// cold cache.
	found, have := probeTools()
	mark := func(ok bool, missing string) string {
		if ok {
			return pal.Green("✓")
		}
		if missing == "yellow" {
			return pal.Yellow("✗")
		}
		return pal.Dim("✗")
	}
	ratio := func(n, total int) string {
		return ratioLabel(pal, n, total)
	}

	// Defined agents (the pi family, and anything in the state root's agents.json)
	// are as real as the compiled-in ones and belong in the inventory.
	agents := agent.AllNames()

	w.Println(pal.Bold("Agent CLIs") +
		pal.Dim("  (✓ installed, ✗ missing; at least one required)"))
	installed, usable := 0, 0
	for _, a := range agents {
		row := buildDoctorAgentRow(a, found, overrides)
		note := ""
		if row.Note != "" {
			if row.NoteKind == "red" {
				note = pal.Red("  " + row.Note)
			} else {
				note = pal.Dim("  " + row.Note)
			}
		}
		if row.Installed {
			installed++
			if row.Usable {
				usable++
			}
		}
		w.Printf("  %s %s%s\n", mark(row.Installed, "dim"), a, note)
	}

	w.Println()
	w.Println(pal.Bold("Core tools") + pal.Dim("  (used by every review)"))
	coreHave := 0
	for _, c := range agent.CoreTools {
		ok := have(c.Name)
		if ok {
			coreHave++
		}
		label := strings.ReplaceAll(c.Name, "|", " or ")
		w.Printf("  %s %-24s %s\n", mark(ok, "yellow"), label, pal.Dim(c.Purpose))
	}
	// git's floor is a documented requirement, and an older one fails every
	// review with "unknown option: --end-of-options" rather than anything that
	// names the cause. Report the version beside the tool that has one, only
	// when git resolved: a missing git is already the line above. A resolved
	// git whose --version probe prints nothing (it hangs past its deadline,
	// exits without a line, or cannot start) is named unreadable rather than
	// omitted: no line at all reads as a floor check that passed, and the
	// first run then fails on the option error the floor exists to pre-empt.
	if have("git") {
		line := gitx.Version(context.Background())
		below, known := gitx.BelowFloor(line)
		switch {
		case line == "":
			w.Printf("  %s %-24s %s\n", pal.Yellow("✗"), "git version",
				pal.Yellow("no version read from git --version; floor "+gitx.MinVersion+" not checked"))
		case known && below:
			w.Printf("  %s %-24s %s\n", pal.Red("✗"), "git version",
				pal.Red(line+" is older than "+gitx.MinVersion+", which every review needs"))
		case known:
			w.Printf("  %s %-24s %s\n", pal.Green("✓"), "git version", pal.Dim(line))
		default:
			w.Printf("  %s %-24s %s\n", pal.Yellow("✗"), "git version",
				pal.Yellow("no version in "+strconv.Quote(line)))
		}
	}

	// Whether this host can confine filesystem writes decides whether a
	// default (non---no-sandbox) run starts; the answer comes from probing
	// this host, not its platform name: a kernel without Landlock
	// (too old, or built without CONFIG_SECURITY_LANDLOCK) or a macOS
	// without /usr/bin/sandbox-exec leaves every default launch with no
	// confinement to apply. Reported beside the git version because both
	// are floors the probe checks before a run starts.
	if detail, ok, err := runner.SandboxSupport(); err != nil {
		w.Printf("  %s %-24s %s\n", pal.Red("✗"), "filesystem sandbox",
			pal.Red("unavailable ("+err.Error()+"); runs need --no-sandbox here"))
	} else if ok {
		w.Printf("  %s %-24s %s\n", pal.Green("✓"), "filesystem sandbox", pal.Dim(detail))
	}

	w.Println()
	w.Println(pal.Bold("Per-review helpers") + pal.Dim("  (* = worth installing anywhere)"))
	reviews := agent.AllReviews()
	fuzzy.Sort(reviews)
	// Cells, not bytes and not runes: a CJK review name is two columns per
	// character, so a nameCol counted either other way is short by the width
	// of the double-width glyphs in the longest name and every column after
	// it lands further left than the header above.
	nameCol := report.ReviewNameColumn(reviews)

	// Tallies are over unique binaries: many tools serve more than one review.
	seenRec := map[string]bool{}
	seenOpt := map[string]bool{}
	for _, review := range reviews {
		tools := agent.ReviewTools[review]
		if len(tools) == 0 {
			w.Printf("  %s %s\n", report.PadCells(review, nameCol), pal.Dim("no external tools"))
			continue
		}
		n := 0
		var cells []string
		for _, t := range tools {
			// An entry with alternatives is present when any of its binaries
			// resolved, and is named by its primary, the way SplitTools
			// hands the same entry to the prompt. Looking the whole entry up
			// would never match: the probe is per binary.
			primary, _, _ := strings.Cut(t, "|")
			ok, rec := have(t), agent.RecommendedTools[primary]
			if ok {
				n++
			}
			if rec {
				seenRec[primary] = ok || seenRec[primary]
			} else {
				seenOpt[primary] = ok || seenOpt[primary]
			}
			star := ""
			if rec {
				star = "*"
			}
			label := primary + star
			if !ok {
				// The '*' carries the recommended distinction when color is
				// off; styling only reinforces it.
				if rec {
					label = pal.Bold(label)
				} else {
					label = pal.Dim(label)
				}
			}
			missing := "dim"
			if rec {
				missing = "yellow"
			}
			cells = append(cells, mark(ok, missing)+" "+label)
		}
		head := fmt.Sprintf("  %s %s ", report.PadCells(review, nameCol), ratio(n, len(tools)))
		w.Println(head + strings.Join(cells, "  "))
	}

	recHave, optHave := 0, 0
	var missingRec []string
	for t, ok := range seenRec {
		if ok {
			recHave++
		} else {
			missingRec = append(missingRec, t)
		}
	}
	for _, ok := range seenOpt {
		if ok {
			optHave++
		}
	}
	fuzzy.Sort(missingRec)

	w.Println()
	w.Printf("%s %s   %s %s   %s %s   %s %s\n",
		pal.Bold("Agents"), ratio(installed, len(agents)),
		pal.Bold("Core"), ratio(coreHave, len(agent.CoreTools)),
		pal.Bold("Recommended"), ratio(recHave, len(seenRec)),
		pal.Bold("Stack-specific"), ratio(optHave, len(seenOpt)))

	// An explicit --bin is the user vouching for one exact file, so a
	// runnable override counts as an agent even when nothing auto-detects.
	// A broken override vouches for nothing: with no working agent anywhere,
	// this is the empty box again and gets its answer.
	pinned := false
	for _, path := range overrides {
		if binRunnable(path) {
			pinned = true
			break
		}
	}
	// Which tree this process reads, and where the answer came from, plus
	// where persistent definitions are read from. Neither is shown anywhere
	// else on the screen, so a run that wrote somewhere unexpected cannot be
	// told apart from one that did not. Printed before the verdict, because a
	// box with no agent CLI is exactly the box whose state root is in
	// question. The definitions file is named only when it exists: missing is
	// missing.
	var stateBad bool
	root, _ := gauntlethome.Dir()
	w.Println(pal.Dim("State: " + root + "  (" + gauntlethome.Source() + ")"))
	if p := agent.CustomFilePath(); p != "" {
		if _, err := os.Stat(p); err == nil {
			w.Println(pal.Dim("Definitions: " + p))
		}
	}
	for _, line := range envSettingLines() {
		w.Println(pal.Dim(line))
	}
	// A root that cannot be written loses the run journal, and a run that
	// cannot journal is only reported by one line of a warning that scrolls
	// past mid-run. Here it is the finding, before the verdict.
	if problem := stateRootProblem(root); problem != "" {
		w.Println(pal.Red("State root unusable: " + problem))
		stateBad = true
	}
	// What the state tree holds, so a restore is checked rather than assumed:
	// a journal without its index row is a run a listing will reconstruct,
	// and an index row without its journal is a run nothing can read back.
	// Neither changes the verdict, both change what the operator believes they
	// have.
	if st, err := journal.Inspect(); err != nil {
		w.Println(pal.Yellow("Run history unreadable: " + err.Error()))
	} else if st.Journals > 0 || st.Pruned > 0 || st.Rows > 0 {
		line := fmt.Sprintf("Run history: %s", humanize.Plural(st.Journals, "journal", "journals"))
		if st.Disagreed > 0 {
			w.Println(pal.Yellow(line + ", " + unmatchedRuns(st)))
		} else {
			w.Println(pal.Dim(line + ", index agrees"))
		}
		if st.Pruned > 0 {
			w.Println(pal.Dim(fmt.Sprintf(
				"  %s still recoverable: gauntlet runs --restore <run-id>",
				humanize.Plural(st.Pruned, "pruned run", "pruned runs"))))
		}
		// A journal cut mid-line is the one loss the counts above cannot show:
		// the half-line is not JSON, so the run replays as a shorter run that
		// looks whole, and a restored archive is checked by its counts.
		if st.Truncated > 0 {
			w.Println(pal.Yellow(fmt.Sprintf(
				"  %s mid-line: its last events are missing, so it lists as a shorter run",
				humanize.Plural(st.Truncated, "journal ends", "journals end"))))
		}
		// The two counts a journal comparison cannot see: a tree that restored
		// without agents.json or presets/ lists its history whole and has lost
		// both anyway, which is why runs --json counts them from the tree it
		// reports on. Doctor is the other half of that drill, so it carries
		// them too; a file that cannot be parsed is named, never read as the
		// zero an absent one reports.
		stateCountsLine(&w, pal, root)
	} else {
		// No journals is not no state: a tree restored without its runs
		// can still hold definitions and presets, and a corrupt one
		// still must not read as a clean zero.
		stateCountsLine(&w, pal, root)
	}
	// The one output no copy of the state tree holds. A run deletes a lane
	// branch once its review lands and keeps it when the merge did not, and
	// then the commits are in the reviewed repository, under a branch the
	// journal names but cannot replace. A machine retired with them on it
	// loses the review itself, so they are named here, beside the counts an
	// operator checks a restored tree against.
	if branches, err := laneBranches(); err != nil {
		w.Println(pal.Yellow("Unlanded reviews unreadable: " + err.Error()))
	} else if len(branches) > 0 {
		w.Println(pal.Yellow(fmt.Sprintf("Unlanded reviews: %s a run kept after a merge that did not land",
			humanize.Plural(len(branches), "branch", "branches"))))
		for _, name := range branches[:min(len(branches), unlandedShown)] {
			w.Println("  " + name)
		}
		if rest := len(branches) - unlandedShown; rest > 0 {
			w.Println(pal.Dim(fmt.Sprintf("  and %d more", rest)))
		}
		w.Println(pal.Dim("  nothing else holds their commits: " + laneBundleHint))
	}
	if usable == 0 && !pinned {
		msg := "No agent CLI found: install one to run reviews."
		if installed > 0 {
			msg = "No auto-detectable agent CLI found: install one, or name an opt-in agent with --agents."
		}
		w.Println(pal.Red(msg))
		return exitFail
	}
	if len(missingRec) > 0 {
		w.Println(pal.Dim("Worth installing: ") + report.WrapIndent(strings.Join(missingRec, " "), width, 2))
	}
	w.Println(pal.Dim(tokenSourceLine))
	w.Println(pal.Dim("Stack-specific tools only matter for the languages you review."))
	if stateBad {
		return exitFail
	}
	return exitOK
}

// stateCountsLine prints the agents and presets counts for the tree at root:
// the two state-tree members no journal count names, so losing either in a
// restore is invisible to a journals-only drill. Absent reads as zero (a
// fresh install's answer); unreadable is an error line, never a zero, because
// `runs --json` fails its whole document on the same bytes.
func stateCountsLine(w *report.ErrWriter, pal report.Palette, root string) {
	definitions, defErr := agent.DefinitionsOnDisk(filepath.Join(root, "agents.json"))
	if defErr != nil {
		w.Println(pal.Yellow("Agent definitions unreadable: " + defErr.Error()))
	} else if definitions > 0 {
		w.Println(pal.Dim("  " + humanize.Plural(definitions, "custom agent definition", "custom agent definitions")))
	}
	presets, presetErr := presetsOnDisk(filepath.Join(root, "presets"))
	if presetErr != nil {
		w.Println(pal.Yellow("Dashboard presets unreadable: " + presetErr.Error()))
	} else if presets > 0 {
		w.Println(pal.Dim("  " + humanize.Plural(presets, "saved dashboard preset", "saved dashboard presets")))
	}
}

// countsErr reports a state-tree count a restore drill compares across two
// trees but cannot read: the DefinitionsOnDisk or presetsOnDisk error for
// root, or "" when neither failed. Used only where no count was read (the
// Inspect-error branch), so it reads here; doctorDocument's other branch
// names its already-read errors via countsErrOf.
func countsErr(root string) string {
	_, agentsErr := agent.DefinitionsOnDisk(filepath.Join(root, "agents.json"))
	_, presetsErr := presetsOnDisk(filepath.Join(root, "presets"))
	return countsErrOf(agentsErr, presetsErr)
}

// countsErrOf names the first of two already-read count errors, for
// agents_json_error.
func countsErrOf(agentsErr, presetsErr error) string {
	if agentsErr != nil {
		return agentsErr.Error()
	}
	if presetsErr != nil {
		return presetsErr.Error()
	}
	return ""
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

// envSettingLines reports which documented variables this process actually
// saw, so an operator can tell a knob that is unset from one set to empty
// without reading the source. Presence, not meaning: the value of a variable
// is printed as the operator set it, and nothing here interprets it, because
// the rules differ per variable (NO_COLOR counts at any value but empty after trimming, the
// motion and color-force names count as on above empty, 0, false, no, off (trimmed and case-folded, internal/envx),
// and TERM is compared trimmed and case-folded against dumb).
//
// GAUNTLET_HOME is left out: the State line above already names it and where
// it came from. A variable carrying a secret is reported as present and never
// as a value, so a pasted doctor transcript cannot leak one.
func envSettingLines() []string {
	var set []string
	for _, e := range helpEnvVars {
		if e.Name == "GAUNTLET_HOME" {
			continue
		}
		value, present := os.LookupEnv(e.Name)
		switch {
		case !present:
			continue
		case e.Secret:
			set = append(set, e.Name+"=(set)")
		case value == "":
			set = append(set, e.Name+"=(empty)")
		default:
			set = append(set, e.Name+"="+value)
		}
	}
	if len(set) == 0 {
		return []string{"Environment: no documented variable is set"}
	}
	return []string{"Environment: " + strings.Join(set, ", ")}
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
