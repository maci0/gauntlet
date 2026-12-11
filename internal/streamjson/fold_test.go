// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package streamjson

import (
	"strings"
	"testing"
)

// TestFoldHelpersMatchStdlib pins the allocation-free fold and switch
// helpers against the stdlib forms they replaced, on the shapes that
// fold differently. These helpers decide text classification, usage
// assignment and fragment/status handling, so a disagreement changes
// which keys Parse recognizes; the golden cases exercise only some
// aliases and casings. The helpers are also called on values already
// lowered by lowerKey (typeStr, kindStr, role), where the fold must
// stay exact, and on raw values in typeIsThinking's caller, so both
// casings are checked here.
func TestFoldHelpersMatchStdlib(t *testing.T) {
	lower := func(s string) string { return strings.ToLower(s) }
	cases := []string{
		"", "tool_", "TOOL_", "tool_input_delta", "TOOL_INPUT_DELTA",
		"text_delta", "TEXT_DELTA", "reasoning_delta", "REASONING_DELTA",
		"thinking", "THINKING", "reasoning", "REASONING",
		"prethinkingpost", "PreReasoningPost", "xreasoning", "thinkingx",
		"tool.updated", "TOOL.UPDATED", "session.updated", "SESSION.UPDATED",
		"AÄ", "Ätool_", "tool_Ä", "Ktool_", "thinkingK", "İ",
		"output_tokens", "OUTPUT_TOKENS", "OutputTokens", "completion_tokens",
		"candidatestokencount", "output", "outputtokencount",
		"thinking_tokens", "reasoning_tokens", "reasoning_output_tokens",
		"thoughtstokencount", "reasoningtokens", "reasoning", "thinking",
		"total_tokens", "totaltokens", "totaltokencount",
		"text", "content", "delta", "message", "thought", "reasoning_content",
		"TEXT", "Content", "Delta", "MESSAGE", "Thought", "REASONING_CONTENT",
		"unrelated", "tool", "toolx_", "_tool_", "x_delta", "_delta", "delta_",
	}
	for _, s := range cases {
		if got, want := containsFold(s, "thinking"), strings.Contains(lower(s), "thinking"); got != want {
			t.Errorf("containsFold(%q, thinking) = %v, want strings.Contains(ToLower) %v", s, got, want)
		}
		if got, want := containsFold(s, "reasoning"), strings.Contains(lower(s), "reasoning"); got != want {
			t.Errorf("containsFold(%q, reasoning) = %v, want strings.Contains(ToLower) %v", s, got, want)
		}
		if got, want := hasPrefixFold(s, "tool_"), strings.HasPrefix(lower(s), "tool_"); got != want {
			t.Errorf("hasPrefixFold(%q, tool_) = %v, want strings.HasPrefix(ToLower) %v", s, got, want)
		}
		if got, want := hasSuffixFold(s, "_delta"), strings.HasSuffix(lower(s), "_delta"); got != want {
			t.Errorf("hasSuffixFold(%q, _delta) = %v, want strings.HasSuffix(ToLower) %v", s, got, want)
		}
		if got, want := typeIsThinking(s), strings.Contains(lower(s), "thinking") || strings.Contains(lower(s), "reasoning"); got != want {
			t.Errorf("typeIsThinking(%q) = %v, want %v", s, got, want)
		}
		ls := lowerKey(s)
		if got, want := hasPrefixFold(ls, "tool_"), strings.HasPrefix(lower(ls), "tool_"); got != want {
			t.Errorf("hasPrefixFold(lowerKey(%q), tool_) = %v, want %v", s, got, want)
		}
		if got, want := hasSuffixFold(ls, "_delta"), strings.HasSuffix(lower(ls), "_delta"); got != want {
			t.Errorf("hasSuffixFold(lowerKey(%q), _delta) = %v, want %v", s, got, want)
		}
		for _, check := range []struct {
			name string
			got  bool
			want bool
		}{
			{"outputKey", outputKey(ls), ls == "output_tokens" || ls == "outputtokens" || ls == "completion_tokens" || ls == "completiontokens" || ls == "candidatestokencount" || ls == "output" || ls == "outputtokencount"},
			{"thinkingKey", thinkingKey(ls), ls == "thinking_tokens" || ls == "thinkingtokens" || ls == "reasoning_tokens" || ls == "reasoning_output_tokens" || ls == "thoughtstokencount" || ls == "reasoningtokens" || ls == "reasoning" || ls == "thinking"},
			{"totalKey", totalKey(ls), ls == "total_tokens" || ls == "totaltokens" || ls == "totaltokencount"},
			{"textKey", textKey(ls), ls == "text" || ls == "content" || ls == "delta" || ls == "message"},
			{"thinkingTextKey", thinkingTextKey(ls), ls == "thinking" || ls == "reasoning" || ls == "thought" || ls == "reasoning_content"},
		} {
			if check.got != check.want {
				t.Errorf("%s(lowerKey(%q)=%q) = %v, want %v", check.name, s, ls, check.got, check.want)
			}
		}
	}
	for _, c := range []struct {
		typ, kind string
		want      bool
	}{
		{"tool.updated", "", true}, {"TOOL.UPDATED", "", true},
		{"session.updated", "", true}, {"SESSION.UPDATED", "", true},
		{"", "tool_call", true}, {"", "TOOL_CALL", true},
		{"", "text_delta", false}, {"model.streaming", "text_delta", false},
		{"turn.completed", "", false},
	} {
		if got := isStatusRecord(lowerKey(c.typ), lowerKey(c.kind)); got != c.want {
			t.Errorf("isStatusRecord(%q,%q) = %v, want %v", c.typ, c.kind, got, c.want)
		}
	}
}
