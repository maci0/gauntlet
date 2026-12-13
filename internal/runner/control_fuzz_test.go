// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/normalize"
)

// FuzzSafeControlChange drives safeControlChange, the persistence
// boundary for live controls. Its inputs arrive over the web controls
// route and the TUI, strings any holder of the loopback token (or any
// local keyboard) chooses freely, and its output is what recordControl
// journals and a later handoff re-reads: a change that escapes the
// allowlist, smuggles a control byte or an unredacted secret into the
// journal, or does not survive a round trip through JSON would be
// replayed by the successor as if the operator had sent it.
//
// FuzzStreamBilling and FuzzParseUsagePercent cover agent output and
// usage strings; neither touches this grammar. The assertions are the
// contract the journal relies on, stated independently of the scan: an
// accepted change is idempotent under safeControlChange itself (the
// restore path re-runs it on stored rows), its boundary is the one the
// action table assigns, its value-clearing rules hold, and every field
// it carries is display-safe text within the code-point cap, with
// cost-rate targets additionally canonical and rates valid and in
// canonical wire form.
func FuzzSafeControlChange(f *testing.F) {
	seeds := []ControlCommand{
		{Action: "pause"},
		{Action: "resume-at", Value: "2030-01-01T00:00:00Z"},
		{Action: "review-weight", Target: "sec-review", Value: "3"},
		{Action: "review-enable\x1b", Target: "sec-review"},
		{Action: "agent-model", Target: "claude", Value: "model"},
		{Action: "timeout", Value: "30m"},
		{Action: "cost-rate:claude", Value: "flat:1"},
		{Action: "cost-rate:claude:opus", Value: "tokens:1.5,2"},
		{Action: "cost-rate", Target: "claude", Value: "off"},
		{Action: "cost-rate:claude", Value: "tokens:9223372036.854775807,0"},
		{Action: "cost-rate:claude", Value: "flat:0009223372036.854775808"},
		{Action: "cost-rate:[redacted]", Value: "off"},
		{Action: "cost-rate:claude:sk-proj-abcdefghijklmnopqrstuvwxyz0123456789", Value: "flat:.02500"},
		{Action: "unknown-action", Target: "x", Value: "y"},
		{Action: "review-weight", Target: strings.Repeat("界", 2000), Value: strings.Repeat("a", 2000)},
		{Action: "jobs", Value: "4"},
		{Action: "", Target: "", Value: ""},
	}
	for _, s := range seeds {
		f.Add(s.Action, s.Target, s.Value)
	}
	f.Fuzz(func(t *testing.T, action, target, value string) {
		cmd := ControlCommand{Action: action, Target: target, Value: value}
		change, ok := safeControlChange(cmd)
		if !ok {
			return
		}
		// Determinism: the journal and the handoff must agree on the
		// same command read twice.
		again, ok2 := safeControlChange(cmd)
		if !ok2 || again != change {
			t.Fatalf("safeControlChange(%+v) not deterministic: %+v vs %+v", cmd, change, again)
		}
		// Accepted output re-enters accepted unchanged. restoreControls
		// re-runs safeControlChange on journaled rows, so a change that
		// its own validator refuses or rewrites a second time would
		// mutate history on every reload. Loop is not part of the
		// command, so a restored row carries none.
		if change.Loop != nil {
			t.Fatalf("safeControlChange(%+v) set Loop %d; Loop is assigned by recordControl, not the validator", cmd, *change.Loop)
		}
		restored, ok := safeControlChange(ControlCommand{Action: change.Action, Target: change.Target, Value: change.Value})
		if !ok {
			t.Fatalf("accepted change %+v for %+v refused on restore", change, cmd)
		}
		if restored != change {
			t.Fatalf("accepted change %+v for %+v restores as %+v", change, cmd, restored)
		}
		// The journaled row survives the persistence boundary: JSON
		// round trip, then restore, must give the same change back.
		row, err := json.Marshal(change)
		if err != nil {
			t.Fatalf("accepted change %+v does not marshal: %v", change, err)
		}
		var back ControlChange
		if err := json.Unmarshal(row, &back); err != nil {
			t.Fatalf("accepted change %+v does not unmarshal: %v", change, err)
		}
		if !reflect.DeepEqual(back, change) {
			t.Fatalf("change %+v round-tripped to %+v (%q)", change, back, row)
		}
		if replayed, ok := safeControlChange(ControlCommand{Action: back.Action, Target: back.Target, Value: back.Value}); !ok || replayed != back {
			t.Fatalf("round-tripped change %+v replays as %+v, ok=%v", back, replayed, ok)
		}
		// Every journaled field is display-safe text inside the
		// code-point cap: no control byte, no formatting character,
		// no invalid UTF-8, and nothing past 1024 code points reaches
		// the history, the event bus, or a successor's journal.
		for name, s := range map[string]string{"Action": change.Action, "Target": change.Target, "Value": change.Value, "Boundary": change.Boundary} {
			if utf8.RuneCountInString(s) > 1024 {
				t.Fatalf("%s of accepted change %+v exceeds the 1024-code-point cap", name, change)
			}
			if normalize.Sanitize(s) != s {
				t.Fatalf("%s %q of accepted change %+v is not display-safe", name, s, change)
			}
		}
		// The allowlist: an accepted action is assigned a boundary by
		// the table, never an empty or invented one, and the fields
		// the table clears stay cleared.
		if change.Boundary == "" {
			t.Fatalf("accepted change %+v for %+v carries no boundary", change, cmd)
		}
		if _, isRate := strings.CutPrefix(change.Action, costRatePrefix); isRate || change.Action == "cost-rate" {
			checkFuzzCostRateChange(t, cmd, change)
			return
		}
		if change.Action != cmd.Action {
			t.Fatalf("accepted change %+v rewrote action of %+v", change, cmd)
		}
		switch change.Action {
		case "review-enable", "review-disable", "review-resume", "review-retry", "review-next", "review-once", "review-skip-once",
			"group-enable", "group-disable", "group-resume", "group-skip-once", "agent-enable", "agent-disable", "agent-drain", "agent-resume",
			"agent-remove", "agent-retry", "worker-pause", "worker-resume", "worker-drain", "pause", "resume", "finish-loop", "reset":
			if change.Value != "" {
				t.Fatalf("accepted change %+v kept a value the table clears", change)
			}
		}
		kind, _, _ := strings.Cut(change.Action, "-")
		switch kind {
		case "agent", "group", "review", "worker":
		default:
			if change.Target != "" {
				t.Fatalf("accepted change %+v kept a target its action kind does not take", change)
			}
		}
	})
}

// checkFuzzCostRateChange pins the cost-rate branch: the stored action
// is canonical, the target is a valid cost key or the redaction marker,
// and the value parses back to a valid rate that re-renders identically.
func checkFuzzCostRateChange(t *testing.T, cmd ControlCommand, change ControlChange) {
	t.Helper()
	if change.Action != "cost-rate" {
		t.Fatalf("cost-rate change %+v for %+v not canonicalized to cost-rate", change, cmd)
	}
	if change.Boundary != "next dispatch decision" {
		t.Fatalf("cost-rate change %+v boundary %q, want next dispatch decision", change, change.Boundary)
	}
	if !validCostKey(change.Target) && change.Target != "[redacted]" {
		t.Fatalf("cost-rate change %+v target %q is neither a valid cost key nor [redacted]", change, change.Target)
	}
	rate, ok := parseCostRate(change.Value)
	if !ok {
		t.Fatalf("cost-rate change %+v value %q does not parse", change, change.Value)
	}
	if !rate.valid() && change.Value != "off" {
		t.Fatalf("cost-rate change %+v value %q parses to invalid rate %+v", change, change.Value, rate)
	}
	if rate.String() != change.Value {
		t.Fatalf("cost-rate change %+v value %q re-renders as %q", change, change.Value, rate.String())
	}
	// The rate the caller sent, reduced to canonical form, is the rate
	// stored: parsing the caller's value must agree on the numbers.
	sent, sentOK := parseCostRate(strings.TrimSpace(cmd.Value))
	if !sentOK {
		t.Fatalf("accepted cost-rate change %+v from unparseable value %q", change, cmd.Value)
	}
	if sent.String() != change.Value {
		t.Fatalf("cost-rate change %+v value %q from %q canonicalizes to %q, not %q", change, change.Value, cmd.Value, sent.String(), change.Value)
	}
}
