// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"strings"
	"testing"
)

// TestMaskNonCodePinsRegexSemantics pins maskNonCode to the former
// domainNonCode regex: each non-code span becomes one space, code bytes
// pass through, line comments keep their newline, unterminated spans run
// to EOF, and backslash escapes hold inside quoted literals.
// The trailing-backslash rows below pin the one departure documented
// on maskNonCode: the regex left that tail verbatim, the scan masks it.
func TestMaskNonCodePinsRegexSemantics(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"a/*x*/b", "a b"},
		{"a/*x", "a "},
		{"a//x\nb", "a \nb"},
		{"a#x\nb", "a \nb"},
		{"a/*x\n*/b", "a b"},
		{`a"x\"y"b`, "a b"},
		{`a'x\'y'b`, "a b"},
		{"a`x`b", "a b"},
		{"a`x", "a "},
		{`a"""x"""b`, "a b"},
		{"a'''x'''b", "a b"},
		{`a"""x`, "a "},
		{"a\"x", "a "},
		{`a"x\`, "a "},
		{`a'x\`, "a "},
		{`"#\`, " "},
		{"OrderAggregateRoot", "OrderAggregateRoot"},
		{"s := \"hi\" // c\nt := 1", "s :=    \nt := 1"},
	} {
		if got := string(maskNonCode([]byte(tc.in))); got != tc.want {
			t.Errorf("maskNonCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, s := range []string{"", "a", "ABC", "A/B/C.GO", "already/lower.go", "Mix_ED--x"} {
		if got, want := foldKey(s), strings.ToLower(s); got != want {
			t.Errorf("foldKey(%q) = %q, want %q", s, got, want)
		}
	}
}

// TestIsDomainArrowPinsRegexSemantics pins isDomainArrow to the former
// domainArrow regex, as TestMaskNonCodePinsRegexSemantics pins maskNonCode.
// The regex was: ^=\\s*(?:async\\s+)?(?:\\([^{};\\n]*\\)|[A-Za-z_$][A-Za-z_0-9$]*)\\s*=>
// Each case below is the regex's answer, rest starting with "=". The rows
// the hand scan needed care on are pinned by name: the bare-async fallback
// (=async => reads async as the identifier, the prefixed path alone would
// miss it), the greedy last-closer choice ((a) => (b) still matches only
// via the earlier closer), and a forbidden byte ending the paren search.
// A future edit that breaks one of these changes which identifiers count
// as callable arrows, and with it the domain marks, silently.
func TestIsDomainArrowPinsRegexSemantics(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"= x =>", true},
		{"=async x =>", true},
		{"= async =>", true},
		{"=(a, b) =>", true},
		{"=(a) => (b) =>", true},
		{"=x=>", true},
		{"=$_x9 =>", true},
		{"= async (a) =>", true},
		{"=", false},
		{"= ", false},
		{"= 9x =>", false},
		{"= (a =>", false},
		{"= (a;b) =>", false},
		{"= (a\nb) =>", false},
		{"= x => y", true},
		{"= x", false},
		{"= _ =>", true},
		{"= $ =>", true},
		{"= async =>", true},
		{"= asyncx =>", true},
		{"= (a) x =>", false},
	} {
		if got := isDomainArrow([]byte(tc.in)); got != tc.want {
			t.Errorf("isDomainArrow(%q) = %v, want %v (former domainArrow regex)", tc.in, got, tc.want)
		}
	}
}

// domainBenchHead builds one production-sized head: peekBytes bytes, the
// bound peek reads in suggest.go, holding one copy of the seeded domain
// code. seedLast puts that code at the end, so the scan's early exit (it
// stops once both ddd marks can no longer change) cannot skip the walk;
// seed first measures that exit. Filler identifiers are neutral: no
// business suffix, guard keyword, Err prefix, or state name, so they
// settle neither mark. A head longer than peekBytes, as this bench once
// timed, charges the mask for bytes peek never reads and lets a walk
// regression past the settling identifiers pass unseen.
func domainBenchHead(seedLast bool) []byte {
	seed := "package order\n\ntype OrderAggregateRoot struct { Status int }\n\n" +
		"func (o *Order) ApprovePayment(amount Money) error {\n" +
		"\tif o.Status == Rejected { return ErrInvalid }\n" +
		"\tif amount.IsNegative() { return errors.New(\"negative money\") }\n" +
		"\to.balance = o.balance.Subtract(amount)\n\treturn nil\n}\n\n"
	const filler = "func w0001(x int) int { return x }\n"
	var sb strings.Builder
	for sb.Len()+len(filler)+len(seed) <= peekBytes {
		sb.WriteString(filler)
	}
	for sb.Len()+len(seed) < peekBytes {
		sb.WriteByte('\n')
	}
	fillerText := sb.String()
	if seedLast {
		return []byte(fillerText + seed)
	}
	return []byte(seed + fillerText)
}

// domainBenchSink is package-level so the compiler cannot delete a timed
// domainSignals call as dead work. A result read only inside the loop
// (the marks check below) lets the compiler keep the flag writes and drop
// the mask and walk that price them: map writes are the visible effect,
// the walk behind them is not proven live by the check that reads it.
var domainBenchSink int

// BenchmarkDomainSignals times the domain scan over one peekBytes head in
// the two cost classes production holds: a head that settles both marks
// only at its end, and one that settles them at its start and exits. The
// head is probed once before the timer: a scan that marked nothing would
// time its entry checks and report them as the cost of the walk, so the
// probe fails unless the seeded code lands both marks there and in the
// timed sink (the sink check after the loop is the per-sub-benchmark
// verdict: a scan that settled early would still pass a marks-only probe
// while timing the early exit). Fresh signals are
// built under StopTimer, so their maps are the harness's cost, not the
// scan's; peek reuses one signals across files, and fresh state prices
// the cold scan that sets the marks. The marks are reset ({0, 0}) under
// StopTimer each iteration and the sum lands in domainBenchSink: reusing
// settled marks would time the early exit, and a sink the compiler cannot
// prove dead forces the mask and walk to materialize every iteration.
func BenchmarkDomainSignals(b *testing.B) {
	for _, tc := range []struct {
		name     string
		seedLast bool
	}{
		{"walks_to_seed_at_end", true},
		{"settles_on_seed_at_start", false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			head := domainBenchHead(tc.seedLast)
			if len(head) != peekBytes {
				b.Fatalf("bench head is %d bytes, want one peek head of %d bytes", len(head), peekBytes)
			}
			probe := freshSignals()
			domainSignals(&probe, "domain/order.go", head)
			for _, key := range []string{"ddd_model", "ddd_behavior"} {
				if probe.mark[key] == 0 {
					b.Fatalf("seeded head set no %s mark: the timed scan never reaches its walk", key)
				}
			}
			// One signals value reused across iterations, its marks reset under
			// StopTimer: freshSignals per iteration paid six map allocations
			// the scan never pays (peek reuses one signals across files), so
			// the figure priced the harness beside the cold scan it names.
			// Each iteration's marks are still checked, not just the probe's:
			// a scan that stopped marking between probe and loop would
			// otherwise be timed as the empty path it leaves.
			s := freshSignals()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				s.mark["ddd_model"] = 0
				s.mark["ddd_behavior"] = 0
				b.StartTimer()
				domainSignals(&s, "domain/order.go", head)
				if s.mark["ddd_model"] == 0 || s.mark["ddd_behavior"] == 0 {
					b.Fatalf("iteration %d set no ddd mark: timed scan never reaches its walk", i)
				}
				domainBenchSink = s.mark["ddd_model"] + s.mark["ddd_behavior"]
			}
			if domainBenchSink != 2 {
				b.Fatalf("domainBenchSink = %d, want both marks set (2)", domainBenchSink)
			}
		})
	}
}
