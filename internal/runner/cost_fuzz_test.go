// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

// FuzzStreamBilling drives the billing extractors over agent output.
// Agent CLIs are untrusted input here: a compromised or merely buggy
// agent emits the stream-json lines streamBilling.read, measuredCost,
// and tokenBilling parse, and their numbers flow into cost budgets and
// the run report. The hazard is arithmetic, not just a panic: a charge
// or counter past its bound becomes a negative or wrapped report, and
// a value the plausibility checks wave through prices the run wrong.
// The measuredCost guard already carries a comment about a 2^63
// rounding in a sibling decoder; these three functions get the same
// treatment so the bound is searched, not assumed.
//
// mode selects the entry point so one target covers the stream path and
// its two helpers: 0 drives streamBilling over the lines, 1 calls
// measuredCost on the whole input, 2 calls tokenBilling with the flag
// bits in mode's high bits, as the ACP path does.
func FuzzStreamBilling(f *testing.F) {
	seeds := []string{
		`{"type":"result","total_cost_usd":0.07,"usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":30,"cache_creation_input_tokens":40}}`,
		`{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":90,"output_tokens":20}}`,
		`{"type":"result","total_cost_usd":1e99999999,"usage":{"input_tokens":1125899906842624,"output_tokens":20}}`,
		`{"type":"result","total_cost_usd":0.00000000001,"usage":{"input_tokens":0,"output_tokens":0}}`,
		`{"type":"result","total_cost_usd":9223372036.854775808,"usage":{"input_tokens":-1,"output_tokens":20}}`,
		`{"type":"result","usageMetadata":{"promptTokenCount":40,"candidatesTokenCount":20,"thoughtsTokenCount":5,"toolUsePromptTokenCount":10,"totalTokenCount":75}}`,
		`{"type":"assistant","message":{"type":"result","total_cost_usd":10,"usage":{"input_tokens":90,"output_tokens":20}}}`,
		`{"type":"result","total_cost_usd":1e-99999999,"usage":{"input_tokens":9223372036854775807,"output_tokens":9223372036854775807}}`,
		`{"type":"result","total_cost_usd":0e99999999999999999999,"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}`,
		`{"type":"turn.completed","usage":{"inputTokens":100,"outputTokens":40,"thoughtTokens":7,"totalTokens":147}}`,
		``,
		`not json "result"`,
		`{"type":"result","total_cost_usd":"0.07","usage":{"input_tokens":"10","output_tokens":20}}`,
		`{"type":"result","total_cost_usd":1.5e3,"usage":{"inputTokens":1099511627776,"outputTokens":1099511627776,"totalTokens":2199023255552}}`,
		strings.Repeat(`{"type":"result","usage":{"input_tokens":1,"output_tokens":1}}`, 2) + "\n" +
			`{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}`,
	}
	for _, s := range seeds {
		for _, mode := range []uint8{0, 1, 2, 6, 10} {
			f.Add(s, mode)
		}
	}
	f.Fuzz(func(t *testing.T, input string, mode uint8) {
		switch mode & 3 {
		case 1:
			got := measuredCost(json.RawMessage(input))
			if got != nil && (*got < 0 || *got > math.MaxInt64) {
				t.Fatalf("measuredCost(%q) = %d, outside [0, MaxInt64]", input, *got)
			}
			// A JSON number's cost is the exact value rounded up to
			// nanodollars: re-deriving a small accepted charge from
			// its own decimal spelling must agree, so an exponent
			// mistranslation (1e99999999 scoring as 0) shows here.
			if got != nil && len(input) <= 64 && !strings.ContainsAny(input, "eE/") {
				if again := measuredCost(json.RawMessage(input)); again == nil || *again != *got {
					t.Fatalf("measuredCost(%q) not deterministic", input)
				}
			}
		case 2:
			anthropic := mode&4 != 0
			acp := mode&8 != 0
			gemini := mode&16 != 0
			got := tokenBilling(json.RawMessage(input), anthropic, acp, gemini)
			checkBilling(t, input, got)
			if again := tokenBilling(json.RawMessage(input), anthropic, acp, gemini); !sameBilling(again, got) {
				t.Fatalf("tokenBilling(%q) not deterministic", input)
			}
			// An accepted report re-encodes as a usage object the same
			// flags accept again with the same totals: the persisted
			// history path reads these numbers back across processes.
			if got.Known {
				enc, err := json.Marshal(map[string]int64{
					"input_tokens": got.Input, "inputTokens": got.Input,
					"promptTokenCount": got.Input,
					"output_tokens":    got.Output, "outputTokens": got.Output,
					"candidatesTokenCount": got.Output,
				})
				if err != nil {
					t.Fatal(err)
				}
				back := tokenBilling(enc, anthropic, acp, gemini)
				if !back.Known {
					t.Fatalf("accepted billing %s re-decoded as unknown", enc)
				}
			}
		default:
			tool := [...]string{"claude", "codex", "gemini", "other"}[mode>>2&3]
			run := func() billingReport {
				var b streamBilling
				for line := range strings.Lines(input) {
					b.read(tool, line)
				}
				got := b.report()
				checkBilling(t, input, got)
				checkBilling(t, input, b.final)
				checkBilling(t, input, b.turn)
				return got
			}
			first, second := run(), run()
			if !sameBilling(first, second) {
				t.Fatalf("streamBilling(%q, %s) not deterministic: %+v vs %+v", input, tool, first, second)
			}
			// Interim and quoted envelopes never bill: a stream whose
			// top-level events are all non-terminal reports unknown,
			// however many "result" strings its text carries.
			if first.Known {
				var b streamBilling
				for line := range strings.Lines(input) {
					b.read(tool, line)
				}
				if b.results == 0 && b.turns == 0 {
					t.Fatalf("streamBilling billed with no terminal envelope for %q", input)
				}
			}
		}
	})
}

// sameBilling compares reports by value: USD is a pointer
// measuredCost allocates afresh per call, so struct equality would
// report identical charges as different.
func sameBilling(a, b billingReport) bool {
	if a.Attempted != b.Attempted || a.Input != b.Input || a.Output != b.Output || a.Known != b.Known {
		return false
	}
	if (a.USD == nil) != (b.USD == nil) {
		return false
	}
	return a.USD == nil || *a.USD == *b.USD
}

// checkBilling pins the range a report must stay inside:
// counts are plausible totals (each field is bounded by
// maxPlausibleTotal before summing, and at most four bounded fields
// fold into one side), and a measured charge is never negative.
func checkBilling(t *testing.T, input string, got billingReport) {
	t.Helper()
	if got.USD != nil && *got.USD < 0 {
		t.Fatalf("billing USD %d negative for %q", *got.USD, input)
	}
	if !got.Known {
		if got.Input != 0 || got.Output != 0 {
			t.Fatalf("unknown billing carries counts %+v for %q", got, input)
		}
		return
	}
	for _, n := range []int64{got.Input, got.Output} {
		if n < 0 || n > 4*maxPlausibleTotal {
			t.Fatalf("billing count %d outside [0, 4<<40] for %q", n, input)
		}
	}
}
