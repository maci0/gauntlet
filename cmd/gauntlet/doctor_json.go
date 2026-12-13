// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/runx"
)

// doctorAt is doctor with a JSON document beside it. The text printer stays
// as it is. JSON probes again and keeps the same exit: 1 when no agent can
// be launched and no --bin override is runnable, or the state root cannot
// be written or created. A history that cannot be read is a null field
// and does not change the exit. The JSON error block names the failure
// class in code; the text printer has no code field.
func doctorAt(out io.Writer, pal report.Palette, overrides map[string]string, width int, asJSON bool) int {
	if !asJSON {
		return doctor(out, pal, overrides, width)
	}
	return writeDoctorJSON(out, overrides)
}

type doctorAgent struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Usable    bool   `json:"usable"`
	Note      string `json:"note,omitempty"`
}

type doctorCore struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Purpose   string `json:"purpose"`
}

type doctorGit struct {
	Version    string `json:"version"`
	BelowFloor bool   `json:"below_floor"`
	// VersionKnown is false exactly when the version could not be read
	// against the floor: below_floor then decides nothing, and a consumer
	// must not read it as "meets the floor" (the text doctor prints "no
	// version in ..." beside the same line). Pointer so "unknown" is a
	// value distinct from a known false; omitempty would drop that
	// distinction into the same byte shape as a pass.
	VersionKnown *bool `json:"version_known,omitempty"`
}

type doctorSandbox struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type doctorState struct {
	Path    string `json:"path"`
	Source  string `json:"source"`
	Problem string `json:"problem,omitempty"`
}

type doctorHistory struct {
	Journals  int `json:"journals"`
	Rows      int `json:"rows"`
	Disagreed int `json:"disagreed"`
	Pruned    int `json:"pruned"`
	Truncated int `json:"truncated"`
	Agents    int `json:"agents"`
	Presets   int `json:"presets"`
}

type doctorDoc struct {
	Agents             []doctorAgent  `json:"agents"`
	Core               []doctorCore   `json:"core"`
	Git                *doctorGit     `json:"git"`
	Sandbox            doctorSandbox  `json:"sandbox"`
	RecommendedMissing []string       `json:"recommended_missing"`
	State              doctorState    `json:"state"`
	History            *doctorHistory `json:"history"`
	Unlanded           []string       `json:"unlanded"`
	UnlandedErr        string         `json:"unlanded_error,omitempty"`
	// AgentsJSONErr names a corrupt agents.json or unreadable presets/
	// the history counts above report: omitempty keeps it absent on a
	// clean tree, and a failed count carries the failure beside a zero
	// rather than reading as a tree that held neither. It never changes
	// ok: the failure is the count's, not the verdict's.
	AgentsJSONErr string `json:"agents_json_error,omitempty"`
	OK            bool   `json:"ok"`
}

func writeDoctorJSON(out io.Writer, overrides map[string]string) int {
	doc, code := doctorDocument(overrides)
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write doctor report: %v", err))
	}
	if code == exitFail {
		// Noted only after the document is on stdout: the envelope is the
		// last stderr line, and it has to name the verdict the report just
		// printed, not a write failure that replaced it.
		noteExit("failed", "no usable agent, or the state root is unusable",
			"Install an agent, or fix the state root named in the report.")
	}
	return code
}

// doctorDocument repeats the probes doctor prints, without the text layout.
// The usable-agent rule and the state-root rule are the same ones the text
// path returns on.
func doctorDocument(overrides map[string]string) (doctorDoc, int) {
	found, have := probeTools()

	doc := doctorDoc{
		Agents:             []doctorAgent{},
		Core:               []doctorCore{},
		RecommendedMissing: []string{},
		Unlanded:           []string{},
	}
	usable := 0
	pinned := false
	for _, a := range agent.AllNames() {
		row := buildDoctorAgentRow(a, found, overrides)
		if row.Usable {
			usable++
		}
		if path := overrides[a]; path != "" && binRunnable(path) {
			pinned = true
		}
		doc.Agents = append(doc.Agents, doctorAgent{Name: row.Name, Installed: row.Installed, Usable: row.Usable, Note: redactJournalText(runx.RedactSecrets(row.Note))})
	}
	for _, c := range agent.CoreTools {
		doc.Core = append(doc.Core, doctorCore{Name: c.Name, Installed: have(c.Name), Purpose: c.Purpose})
	}
	if have("git") {
		line := gitx.Version(context.Background())
		below, known := gitx.BelowFloor(line)
		knownPtr := &known
		// An empty line is an unreadable probe, not an absent git: the
		// text printer names it "no version read ... floor not
		// checked", and omitting the object here read as a floor
		// check that passed. Carry the unknown beside an empty
		// version, as the unparseable line below carries it.
		doc.Git = &doctorGit{Version: line, BelowFloor: known && below, VersionKnown: knownPtr}
	}
	if detail, ok, err := runner.SandboxSupport(); err != nil {
		doc.Sandbox = doctorSandbox{OK: false, Detail: err.Error()}
	} else {
		doc.Sandbox = doctorSandbox{OK: ok, Detail: detail}
	}
	doc.RecommendedMissing = missingRecommended(have)

	root, _ := gauntlethome.Dir()
	problem := stateRootProblem(root)
	doc.State = doctorState{Path: normalize.RedactHome(root), Source: gauntlethome.Source(), Problem: problem}

	if st, err := journal.Inspect(); err != nil {
		// History is null, but the counts are independent reads: a tree
		// whose journals cannot be walked can still name a corrupt
		// agents.json, and a null must not hide that.
		doc.History = nil
		doc.AgentsJSONErr = countsErr(root)
	} else {
		history := &doctorHistory{
			Journals: st.Journals, Rows: st.Rows, Disagreed: st.Disagreed,
			Pruned: st.Pruned, Truncated: st.Truncated,
		}
		// The same two counts runs --json carries, from the tree this
		// document reports on: a restored tree that lost agents.json or
		// presets/ must read short here too, or the drill's second half
		// passes a copy the first half would fail. A parse failure is
		// named in agents_json_error beside the zero, never as the
		// zero an absent file reports; the counts read even with no
		// journals, which is where a lost-definitions restore shows.
		var agentsErr, presetsErr error
		history.Agents, agentsErr = agent.DefinitionsOnDisk(filepath.Join(root, "agents.json"))
		history.Presets, presetsErr = presetsOnDisk(filepath.Join(root, "presets"))
		doc.History = history
		// Name a parse failure from the reads above, not a re-read: a
		// file deleted between the reads would report no error beside a
		// zero the first read earned.
		doc.AgentsJSONErr = countsErrOf(agentsErr, presetsErr)
	}
	if branches, err := laneBranches(); err == nil && len(branches) > 0 {
		doc.Unlanded = branches
	} else if err != nil {
		// An empty list over a failed listing reads as "nothing unlanded",
		// which is the one claim this field must not make unchecked: null
		// with the failure named beside it, rather than [].
		doc.Unlanded = nil
		doc.UnlandedErr = err.Error()
	}

	code := exitOK
	if (usable == 0 && !pinned) || problem != "" {
		code = exitFail
	}
	doc.OK = code == exitOK
	return doc, code
}

// doctorAgentRow builds one inventory row. Note is unstyled text; the text
// printer applies the palette when it prints it.
type doctorAgentRow struct {
	Name      string
	Installed bool
	Usable    bool
	Note      string
	// NoteKind selects the text printer's styling for Note: "dim" for a
	// dim note, "red" for a broken override or an unusable definition.
	NoteKind string
}

func buildDoctorAgentRow(name string, found map[string]string, overrides map[string]string) doctorAgentRow {
	bin := agent.Binary(name)
	ok := found[name] != "" || found[bin] != ""
	note, kind := "", ""
	if def, defined := agent.CustomDef(name); defined {
		// A definition names its own binary, which may not have been in
		// the probe list.
		if !ok && agent.Resolve(bin) != "" {
			ok = true
		}
		extra := "defined"
		if def.Note != "" {
			extra += ": " + def.Note
		}
		note, kind = extra, "dim"
		// An executable the definition names through a variable the
		// operator has not exported expands to nothing, and the launch
		// path refuses it. The row says which variable, rather than
		// showing a missing mark beside a definition that reads as
		// complete.
		if err := agent.BinaryError(name); err != nil {
			note, kind = err.Error(), "red"
		}
	}
	if path := overrides[name]; path != "" {
		if binRunnable(path) {
			ok = true
			note, kind = "--bin "+path, "dim"
		} else {
			ok = false
			note, kind = "--bin "+path+" is not a runnable file", "red"
		}
	} else if agent.IsOptIn(name) && note == "" {
		note, kind = "opt-in: name it with --agents", "dim"
	} else if name == "dsh" && !ok && found["bunx"] != "" {
		ok = true // launchable, but only when named: bunx fetches on first use
		note, kind = "via bunx ("+agent.DshNpmPackage+"); name it with --agents", "dim"
	}
	usable := ok && !agent.IsOptIn(name) && !(name == "dsh" && found["dsh"] == "")
	return doctorAgentRow{Name: name, Installed: ok, Usable: usable, Note: note, NoteKind: kind}
}

func missingRecommended(have func(string) bool) []string {
	seen := map[string]bool{}
	reviews := agent.AllReviews()
	for _, review := range reviews {
		for _, t := range agent.ReviewTools[review] {
			primary, _, _ := strings.Cut(t, "|")
			if !agent.RecommendedTools[primary] {
				continue
			}
			seen[primary] = have(t) || seen[primary]
		}
	}
	var missing []string
	for name, ok := range seen {
		if !ok {
			missing = append(missing, name)
		}
	}
	fuzzy.Sort(missing)
	if missing == nil {
		missing = []string{}
	}
	return missing
}
