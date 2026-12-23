// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"cmp"
	"fmt"
	"io"
	"strings"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/report"
)

// doctorAt prints the doctor report as text or as one JSON document. Both
// exit alike; a history that cannot be read is a null field and does not
// change the exit.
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

type doctorDoc struct {
	Agents             []doctorAgent `json:"agents"`
	Core               []doctorCore  `json:"core"`
	Git                *doctorGit    `json:"git"`
	Sandbox            doctorSandbox `json:"sandbox"`
	RecommendedMissing []string      `json:"recommended_missing"`
	State              doctorState   `json:"state"`
	History            *historyJSON  `json:"history"`
	Unlanded           []string      `json:"unlanded"`
	UnlandedErr        string        `json:"unlanded_error,omitempty"`
	// AgentsJSONErr names a corrupt agents.json or unreadable presets/ beside
	// the zero its count reads. It never changes ok.
	AgentsJSONErr string `json:"agents_json_error,omitempty"`
	OK            bool   `json:"ok"`
}

func writeDoctorJSON(out io.Writer, overrides map[string]string) int {
	p := probeDoctor(overrides)
	if err := writeIndentedJSON(out, p.document()); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write doctor report: %v", err))
	}
	code := p.code()
	if code == exitFail {
		// Noted only after the document is on stdout: the envelope is the
		// last stderr line, and it has to name the verdict the report just
		// printed, not a write failure that replaced it.
		noteExit("failed", "no usable agent, or the state root is unusable",
			"Install an agent, or fix the state root named in the report.")
	}
	return code
}

func (p *doctorProbe) document() doctorDoc {
	doc := doctorDoc{
		Agents:             []doctorAgent{},
		Core:               []doctorCore{},
		Sandbox:            doctorSandbox{OK: p.sandboxErr == nil, Detail: redactJournalEntry(p.sandbox)},
		RecommendedMissing: missingRecommended(p.have),
		State: doctorState{Path: normalize.RedactHome(p.root), Source: gauntlethome.Source(),
			Problem: redactJournalEntry(p.problem)},
		Unlanded: nonNil(p.unlanded),
		OK:       p.code() == exitOK,
	}
	for _, row := range p.agents {
		row.Note = redactJournalEntry(row.Note)
		doc.Agents = append(doc.Agents, row.doctorAgent)
	}
	for _, c := range agent.CoreTools {
		doc.Core = append(doc.Core, doctorCore{Name: c.Name, Installed: p.have(c.Name), Purpose: c.Purpose})
	}
	if p.have("git") {
		below, known := gitx.BelowFloor(p.gitVersion)
		doc.Git = &doctorGit{Version: p.gitVersion, BelowFloor: known && below, VersionKnown: &known}
	}
	if p.sandboxErr != nil {
		doc.Sandbox.Detail = redactJournalEntry(p.sandboxErr.Error())
	}
	if p.historyErr == nil {
		st := p.history
		doc.History = &historyJSON{
			Journals: st.Journals, Rows: st.Rows, Disagreed: st.Disagreed,
			Pruned: st.Pruned, Truncated: st.Truncated,
			Agents: p.customAgents, Presets: p.presets,
		}
	}
	if err := cmp.Or(p.agentsErr, p.presetErr); err != nil {
		doc.AgentsJSONErr = redactJournalEntry(err.Error())
	}
	if p.unlandedErr != nil {
		// An empty list over a failed listing reads as "nothing unlanded",
		// the one claim this field must not make unchecked: null, with the
		// failure named beside it.
		doc.Unlanded = nil
		doc.UnlandedErr = redactJournalEntry(p.unlandedErr.Error())
	}
	return doc
}

// doctorAgentRow is one inventory row. Note is unstyled; broken marks one that
// names a fault, such as an override that cannot run, rather than a detail.
type doctorAgentRow struct {
	doctorAgent
	broken bool
}

func buildDoctorAgentRow(name string, found map[string]string, overrides map[string]string) doctorAgentRow {
	bin := agent.Binary(name)
	ok := found[name] != "" || found[bin] != ""
	note, broken := "", false
	if def, defined := agent.CustomDef(name); defined {
		// A definition names its own binary, which may not have been in
		// the probe list.
		if !ok && agent.Resolve(bin) != "" {
			ok = true
		}
		note = "defined"
		if agent.IsOptIn(name) {
			note += ", opt-in: name it with --agents"
		}
		if def.Note != "" {
			note += ": " + def.Note
		}
		// An executable the definition names through a variable the
		// operator has not exported expands to nothing, and the launch
		// path refuses it. The row says which variable, rather than
		// showing a missing mark beside a definition that reads as
		// complete.
		if err := agent.BinaryError(name); err != nil {
			note, broken = err.Error(), true
		}
	}
	if path := overrides[name]; path != "" {
		ok = binRunnable(path)
		note, broken = "--bin "+path, !ok
		if !ok {
			note += " is not a runnable file"
		}
	} else if agent.IsOptIn(name) && note == "" {
		note = "opt-in: name it with --agents"
	} else if name == "dsh" && !ok && found["bunx"] != "" {
		ok = true // launchable, but only when named: bunx fetches on first use
		note = "via bunx (" + agent.DshNpmPackage + "); name it with --agents"
	}
	usable := ok && !agent.IsOptIn(name) && !(name == "dsh" && found["dsh"] == "")
	return doctorAgentRow{doctorAgent{Name: name, Installed: ok, Usable: usable, Note: note}, broken}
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
	return nonNil(missing)
}
