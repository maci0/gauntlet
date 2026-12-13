// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runx

import "testing"

var benchSink string

// BenchmarkRedactPerLine measures one output line through the per-line sink.
// The lines are the two costs that sink pays: the prefilter miss most agent
// output takes, and a secret-carrying line through every regex pass. A
// miss-only set would time the prefilter and report the whole sink at that
// price, so each pass is probed before the timer: a line the prefilter
// rejects or a credential left standing means the case times a path that
// never reaches the work it names.
//
// The probe must pin each pass with a line only that pass rewrites. A
// secret-carrying line alone cannot do it: the API_KEY line is redacted by
// secretAssignRe and by secretPrefixRe alike, so disabling the assignment
// pass still leaves the probe green while the timed loop silently drops
// a whole regex, and no line in the set exercises the flag pass at all. An
// assignment whose value carries
// no token prefix, a --flag credential, and an Authorization header each
// reach exactly one pass, so a pass that stops running fails here before
// the timer rather than reporting a speed-up for work it no longer does.
// The prefix pass is pinned by a bare token with no assignment, flag, or
// header naming it, and the userinfo pass the same way: only it rewrites
// a URL's userinfo, and no other pass touches the line. Every hit line the
// timed loop runs is likewise pinned to its exact rewritten form below,
// the API_KEY line included: name kept, only the value replaced, which
// the prefix pass alone cannot produce, so a pass that stops reaching
// any seeded line fails the probe rather than dropping its cost from
// the figure.
//
// The exact-form pins alone still leave a hole: a hint trigram no seeded
// line carries uniquely can stop setting its bit, and the timed loop —
// whose lines reach their passes through other trigrams — never notices,
// so a regression in that trigram's pass reads green. Each trigram in
// secretHintsOf gets an isolated-token probe below (one line whose only
// hint is that trigram), and the non-ASCII trip gets one, so dropping
// any one fails the probe before the timer. The changed-rearm gets
// none: no input distinguishes it (proof at the probe), so claiming
// coverage for it would be a verdict that passes a deletion.
//
// The two cost classes are timed as sub-benchmarks, never pooled into one
// ns/op. They differ by an order of magnitude (the miss pays the trigram
// scan alone; a hit pays five regex passes), so a pooled figure is the
// blend at this set's mix, not the price of either class: a slower
// prefilter hidden among six hit lines, or a slower regex pass hidden
// among three misses, moves the pooled number by a fraction of its own
// regression and reads as noise. benchstat on the pooled figure would
// credit or blame the blend. The whole probe above runs before either
// sub-benchmark's timer, so a pass that stops running fails both classes
// before the timer rather than reporting speed for work it no longer does.
//
// No gate, budget or saved comparison reads this benchmark: make bench
// runs it in the shipped mode for a human figure, and CI runs no
// benchmark. A speed claim from it therefore owes its own record before
// it is believed: an interleaved A/B run (base and candidate in the
// same session, order swapped per round) naming the base revision,
// hardware and the A/A spread it was judged against. A builder who
// records only a pooled ns/op, or a wall-time delta inside the A/A
// spread, has no verdict: on a shared host the hit class alone swings
// several-fold run to run while the miss class repeats, so the spread
// must come from an A/A run on the machine that produced the figure,
// not from a constant carried here.
func BenchmarkRedactPerLine(b *testing.B) {
	miss := []string{
		"reading internal/foo/bar.go:123: func handleRequest(ctx context.Context) error {",
		"edited internal/runner/exec.go (+42/-3)",
		"thinking: the shard routing should stay separate by tenant",
	}
	hit := []string{
		`API_KEY=sk-live-0123456789abcdefghij`,
		`{"client_secret": "abcd1234efgh5678"}`,
		"myagent --api-key A1b2C3d4E5f6G7h8 -p x",
		"Authorization: Bearer 8f3a9c1d7e5b2a4f6c8d0e1b",
		"https://alice:hunter2secret@example.com/repo.git",
		"ghp_0123456789abcdefABCDEF",
	}
	// hitWant[i] is the exact rewritten form of hit[i], as probeBenchmark
	// pins below. The timed loop checks against it rather than merely
	// "changed": a pass that stops reaching one seeded line while
	// another pass still rewrites it would pass a changed-only check
	// and report the dropped pass as a speed-up.
	hitWant := []string{
		"API_KEY=" + Redacted,
		`{"client_secret": "` + Redacted + `"}`,
		"myagent --api-key " + Redacted + " -p x",
		"Authorization: Bearer " + Redacted,
		"https://example.com/repo.git",
		Redacted,
	}
	probeBenchmark(b, miss, hit)
	for _, tc := range []struct {
		name  string
		lines []string
		want  []string // exact expected output per line; hit only
	}{
		{"miss", miss, nil},
		{"hit", hit, hitWant},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				line := tc.lines[i%len(tc.lines)]
				benchSink = RedactSecrets(line)
				// Package-level sink alone proved only the last call:
				// nothing read benchSink back, so the compiler could
				// keep that call and delete every earlier one as a
				// dead store, timing a fraction of the unit. Reading
				// it back here matches BenchmarkParse's sink: the
				// compiler cannot prove the value dead, and a pass
				// that stops rewriting fails inside the loop, not as
				// a speed-up. The check is a plain compare, charged
				// to the loop, so no per-iteration Fatalf formats.
				if tc.name == "miss" {
					if benchSink != line {
						b.Fatal("miss line was rewritten in the timed loop")
					}
				} else if want := tc.want[i%len(tc.lines)]; benchSink != want {
					b.Fatal("hit line rewritten to the wrong form in the timed loop")
				}
			}
			b.StopTimer()
			// The sink value after N iterations is a known line's
			// output: for miss it is the last line unchanged, for hit
			// it is redacted (never equal to its input). A compiler
			// that collapsed the loop to one call would still pass
			// this, so the per-iteration read above is the guard;
			// this only keeps the sink live past the loop.
			if benchSink == "" {
				b.Fatal("RedactSecrets sink is empty: the timed loop ran no work")
			}
		})
	}
}

// probeBenchmark proves each seeded hit reaches the pass that names it, for
// both cost classes: a miss line tripping the prefilter (or a hit line the
// prefilter rejects) misclassifies the class the timed loop costs.
func probeBenchmark(b *testing.B, miss, hit []string) {
	b.Helper()
	// Miss lines must not trip the prefilter, or the "miss" sub-benchmark
	// stops timing the prefilter-alone path its name promises.
	for _, line := range miss {
		if mayCarrySecret(line) {
			b.Fatalf("seeded miss line trips the prefilter, so the miss case times the regex passes: %q", line)
		}
		if got := RedactSecrets(line); got != line {
			b.Fatalf("seeded miss line was rewritten: %q became %q", line, got)
		}
	}
	// Every hit line is pinned to its exact rewritten form, not merely
	// required to change: a pass that stops reaching one seeded line
	// (the assignment pass over the API_KEY line, whose sk- value the
	// prefix pass rewrites anyway) still changes that line, so a
	// changed-only check leaves the probe green while the timed loop
	// drops the pass and reports the drop as a speed-up.
	pinned := []struct{ in, want string }{
		{hit[0], "API_KEY=" + Redacted},
		{hit[1], `{"client_secret": "` + Redacted + `"}`},
		{hit[2], "myagent --api-key " + Redacted + " -p x"},
		{hit[3], "Authorization: Bearer " + Redacted},
		{hit[4], "https://example.com/repo.git"},
		{hit[5], Redacted},
	}
	for _, p := range pinned {
		if !mayCarrySecret(p.in) {
			b.Fatalf("seeded secret line never reaches the regex passes: %q", p.in)
		}
		if got := RedactSecrets(p.in); got != p.want {
			b.Fatalf("seeded secret line was not rewritten by its pass: RedactSecrets(%q) = %q, want %q", p.in, got, p.want)
		}
	}
	// Isolated hint probes: one line per trigram in secretHintsOf, the
	// token chosen so that trigram is the line's only hint. Each gated
	// trigram carries the separator its pass needs (":=" for assign,
	// "-name value" for the flag pass, "aut...:" for the header
	// pass), because a bare trigram in prose arms nothing — see the
	// near-miss probes below. The check is on the hint bit itself,
	// not the rewritten form: most tokens here match no regex (they
	// exist only to prove the bit sets), so pinning the form would
	// pass even with the trigram dead. A trigram that stops setting
	// its bit fails here while the timed loop — which reaches its
	// passes through other trigrams on its seeded lines — would
	// otherwise report the drop as a speed-up.
	hints := []struct {
		name string
		in   string
		want secretHints
	}{
		{"url", "a://b@c", secretHints{url: true}},
		{"key", "xkeyx:v", secretHints{assign: true}},
		{"sec", "xsecx:v", secretHints{assign: true}},
		{"tok", "xtokx=v", secretHints{assign: true}},
		{"pas", "xpasx:v", secretHints{assign: true}},
		{"cre", "xcrex:v", secretHints{assign: true}},
		{"api", "xapix=v", secretHints{assign: true}},
		{"aut", "xautx:v", secretHints{auth: true}},
		{"bea", "--bea v", secretHints{flag: true}},
		{"bot", "--bot v", secretHints{flag: true}},
		{"sk-", "xsk-x", secretHints{prefix: true}},
		{"xox", "xxoxx", secretHints{prefix: true}},
		{"aki", "xakix", secretHints{prefix: true}},
		{"git", "xgitx", secretHints{prefix: true}},
		{"glp", "xglpx", secretHints{prefix: true}},
	}
	// Near-miss probes: a hint word with no separator its pattern
	// needs arms nothing, so ordinary prose ("the token budget is
	// exhausted") stays on the prefilter-alone path instead of
	// paying regex scans that cannot match. Each line carries
	// exactly one gated trigram and no separator for it.
	for _, in := range []string{
		"a://b", "foo@bar https://example.com",
		"xkeyx", "xsecx", "xtokx", "xpasx", "xcrex", "xapix",
		"xautx", "xbeax", "xbotx",
		"héllo world",
		"the token budget is exhausted for this quarter",
		"secret santa is coming to town this weekend ok",
		"authorization failed while reading the remote file",
		"bearer instruments are not accepted here at all",
	} {
		if got := secretHintsOf(in); got != (secretHints{}) {
			b.Fatalf("near-miss probe %q: secretHintsOf = %+v, want no hints (a separator-less hint word must not arm a gated pass)", in, got)
		}
		if mayCarrySecret(in) {
			b.Fatalf("near-miss probe %q trips mayCarrySecret", in)
		}
	}
	for _, h := range hints {
		if got := secretHintsOf(h.in); got != h.want {
			b.Fatalf("isolated %s probe %q: secretHintsOf = %+v, want %+v (a dead trigram times a prefilter path that never reaches the work it names)", h.name, h.in, got, h.want)
		}
	}
	// Prefix heads gh[pousr]_: each variant is its own hint case, so a
	// variant dropped from the switch escapes a probe that names only ghp_.
	// The hint alone is not enough: a variant narrowed in the regex
	// (gho_ dropped from gh[pousr]_) still sets its hint bit here while
	// the timed loop's bare-token work silently vanishes, so each
	// variant at minimum token length is pinned to its exact redacted
	// form, as the {16,} prefix probes below pin the others.
	for _, head := range []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"} {
		in := "zz" + head + "zz"
		if got, want := secretHintsOf(in), (secretHints{prefix: true}); got != want {
			b.Fatalf("isolated %s probe %q: secretHintsOf = %+v, want %+v", head, in, got, want)
		}
		tok := head + "0123456789abcdef"
		if got := RedactSecrets(tok); got != Redacted {
			b.Fatalf("prefix probe: RedactSecrets(%q) = %q, want %q (a dropped gh variant drops its pass from the timed loop)", tok, got, Redacted)
		}
	}
	// Value-length boundary: secretValueMin (8) is each pass's gate, so
	// an 8-byte value must redact and a 7-byte one must stand, per pass
	// family. A boundary drift in one pass (assign exempted, say) would
	// otherwise read as that pass's speed moving while the seeded
	// hit lines — all comfortably over the minimum — stay green.
	for _, tc := range []struct{ in, want string }{
		{"API_KEY=12345678", "API_KEY=" + Redacted},
		{"API_KEY=1234567", "API_KEY=1234567"},
		{"myagent --api-key 12345678", "myagent --api-key " + Redacted},
		{"myagent --api-key 1234567", "myagent --api-key 1234567"},
		{"Authorization: Bearer 12345678", "Authorization: Bearer " + Redacted},
		{"Authorization: Bearer 1234567", "Authorization: Bearer 1234567"},
		// The assignment pattern's value class excludes the single
		// quote, so a single-quoted value never matches and stands;
		// pinning it keeps a widened class (which would redact more
		// and cost more per line) from passing as a speed change.
		{"API_KEY='abcd1234efgh'", "API_KEY='abcd1234efgh'"},
	} {
		if got := RedactSecrets(tc.in); got != tc.want {
			b.Fatalf("value-length probe: RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// First-byte table: a trigram whose first byte leaves secretTrigRound
	// never reaches the switch at all, including trigrams the seeded
	// lines reach only through a second occurrence. 's' and 'x' start
	// sec/sk- and xox, already pinned above; pin the remaining starts
	// with isolated lines that carry no other hint. Gated trigrams
	// carry their separator here, as in the isolated probes above.
	for name, in := range map[string]string{
		"table-g": "xgitx", "table-k": "xkeyx:v", "table-p": "xpasx:v",
		"table-t": "xtokx=v", "table-c": "xcrex:v", "table-b": "--bot v",
		"table-a": "xautx:v", "table-colon": "a://b@c",
	} {
		if secretHintsOf(in) == (secretHints{}) {
			b.Fatalf("isolated %s probe %q sets no hint: its first byte left the trigram table, so the switch never sees it", name, in)
		}
	}
	// Non-ASCII trip: K (U+212A) folds to k under Go's (?i), so
	// "TOKEN=…" matches secretAssignRe while carrying no ASCII trigram.
	// Foldable/invalid non-ASCII arms assign, flag, and auth (never prefix,
	// which is case-sensitive ASCII).
	if got := secretHintsOf("TO\u212aEN=abcd1234efgh"); !got.assign || !got.flag || !got.auth || got.prefix {
		b.Fatalf("non-ASCII probe: secretHintsOf = %+v, want assign, flag, and auth set (prefix unset)", got)
	}
	// A non-ASCII byte arms the gated bits but must not stop the scan
	// before a later scheme: returning there with url unset skipped
	// the userinfo pass on a line like "héllo https://u:p@h/", and
	// the hint probe above (a lone non-ASCII token, expecting no url)
	// passed while the timed hit loop dropped that pass's work.
	for _, in := range []string{
		"héllo https://alice:hunter2secret@example.com/repo.git",
		"TO\u212aEN=abcd1234efgh https://u:p@h/x",
	} {
		if got := secretHintsOf(in); !got.url {
			b.Fatalf("non-ASCII scheme probe %q: secretHintsOf = %+v, want url set (an early return at the non-ASCII byte drops the userinfo pass from the timed loop)", in, got)
		}
		if got, want := RedactSecrets(in), func(s string) string {
			s = userinfoRe.ReplaceAllString(s, "$1")
			s = replaceSubmatch(s, secretFlagRe)
			s = replaceAssign(s)
			s = replaceSubmatch(s, secretAuthRe)
			return secretPrefixRe.ReplaceAllString(s, Redacted)
		}(in); got != want {
			b.Fatalf("non-ASCII scheme probe: RedactSecrets(%q) = %q, want %q", in, got, want)
		}
	}
	// Each fixed-prefix alternative gets a bare token no other pass
	// touches, pinned to Redacted: narrowing sk- from {16,} to {40,}
	// otherwise leaves every seeded form green (the API_KEY line still
	// redacts through the assignment pass) while the timed hit loop
	// drops the prefix pass's work on sk- tokens.
	for _, tok := range []string{
		"sk-" + "a1b2c3d4e5f6g7h8", // {16,} minimum length
		"ghp_0123456789abcdefABCDEF",
		"github_pat_" + "0123456789abcdefghij", // {20,} minimum length
		"glpat-" + "a1b2c3d4e5f6g7h8",
		"xoxb-" + "a1b2c3d4e5f6g7h8",
		"xoxp-" + "a1b2c3d4e5f6g7h8",
		"AKIA0123456789ABCDEF",
	} {
		if !mayCarrySecret(tok) {
			b.Fatalf("prefix probe %q never reaches the regex passes", tok)
		}
		if got := RedactSecrets(tok); got != Redacted {
			b.Fatalf("prefix probe: RedactSecrets(%q) = %q, want %q (a narrowed prefix alternative drops its pass from the timed loop)", tok, got, Redacted)
		}
	}
	// Changed-rearm cannot be pinned by an output probe, and this
	// comment is the proof: a rewrite joins the bytes around the
	// replaced span, which can form a trigram the prefilter never saw.
	// For the userinfo pass (the only deletion) the joined bytes are
	// the scheme head ("https://") and the host tail; a hint trigram
	// formed across it needs a first byte in secretTrigRound at the
	// join, and every such tail starts with a host byte that — with
	// the scheme's "://" still present — was already scanned in the
	// original string. For the [redacted] substitutions the inserted
	// text carries no hint trigram, and a trigram spanning the
	// boundary needs two bytes from one side plus one from the other:
	// "[redacted]" contributes 'd', 'a', 'c', 't', 'e', 'd' sequences
	// ('act', 'cte', 'ted') none of which is a hint trigram, and the
	// single foreign byte on either side cannot complete one without
	// itself having been a hint trigram in the original scan. So no
	// input distinguishes `|| changed` from the bare hint bit, and a
	// probe claiming to pin it (the usual SECRET-after-URL line, whose
	// assign bit the prefilter already set) would pass with the rearm
	// deleted. The rearm stays in RedactSecrets as the conservative
	// guard; the benchmark does not pretend to test it.
}
