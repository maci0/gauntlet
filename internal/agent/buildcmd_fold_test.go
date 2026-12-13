// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later
package agent

import (
	"slices"
	"strings"
	"testing"
)

// A Spec built by hand (Config.Agents) carries its tool unfolded: ParseSpecs
// folds text to foldName, but BuildCmd keyed its raw tables (noModel,
// effortFlags, streamFlags, subcommand, buildBuiltin's switch) on the raw
// spelling, so Spec{Tool: "CLAUDE"} was refused as unknown while
// ParseSpecs("CLAUDE") launched, and Spec{Tool: "AGY", Model: "m"} escaped
// the no-model refusal as an unknown tool instead of the named rule.
func TestBuildCmdFoldsHandBuiltTool(t *testing.T) {
	cases := []struct {
		sp   Spec
		want []string
	}{
		{Spec{Tool: "CLAUDE", Model: "opus"}, []string{"claude", "--dangerously-skip-permissions", "--model", "opus", "-p", "P"}},
		{Spec{Tool: "Claude", Effort: "high"}, []string{"claude", "--dangerously-skip-permissions", "--effort", "high", "-p", "P"}},
		{Spec{Tool: " claude ", Model: "opus"}, []string{"claude", "--dangerously-skip-permissions", "--model", "opus", "-p", "P"}},
		{Spec{Tool: "Clanker"}, []string{"clanker", "run", "P"}},
		{Spec{Tool: "Codex", Model: "gpt", Effort: "high"}, []string{"codex", "exec", "--dangerously-bypass-approvals-and-sandbox", "-m", "gpt", "-c", `model_reasoning_effort="high"`, "P"}},
	}
	for _, c := range cases {
		got, err := BuildCmd(c.sp, "P", BuildOpts{})
		if err != nil {
			t.Errorf("BuildCmd(%+v): %v", c.sp, err)
			continue
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("BuildCmd(%+v) = %v, want %v", c.sp, got, c.want)
		}
	}
	// The refusal for a pinned model on a no-model agent names the rule
	// under the folded spelling, not "unknown tool".
	if _, err := BuildCmd(Spec{Tool: "AGY", Model: "m"}, "P", BuildOpts{}); err == nil ||
		!strings.Contains(err.Error(), "agy does not support specifying a model") {
		t.Errorf("BuildCmd(AGY with model) err = %v, want the no-model refusal", err)
	}
	// Stream/continue splicing keys on the folded tool too.
	got, err := BuildCmd(Spec{Tool: "CLAUDE"}, "P", BuildOpts{Stream: true, Continue: true})
	if err != nil {
		t.Fatalf("BuildCmd(CLAUDE stream/continue): %v", err)
	}
	if !slices.Contains(got, "--output-format") || !slices.Contains(got, "-c") {
		t.Errorf("BuildCmd(CLAUDE stream/continue) = %v, want stream and continue flags spliced", got)
	}
	// Label, IsOptIn and Binary agree with the folded identity.
	if got := (Spec{Tool: "CLAUDE", Model: "opus"}).Label(); got != "claude:opus" {
		t.Errorf("Label(CLAUDE) = %q, want claude:opus", got)
	}
	if !IsOptIn("CLANKER") {
		t.Error("IsOptIn(CLANKER) = false, want true for the folded clanker")
	}
	if got := Binary("CLAUDE"); got != "claude" {
		t.Errorf("Binary(CLAUDE) = %q, want claude", got)
	}
}
