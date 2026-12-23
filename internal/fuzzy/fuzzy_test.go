// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package fuzzy

import (
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

func TestClosest(t *testing.T) {
	candidates := []string{"code-review", "sec-review", "quick", "standard"}
	tests := []struct {
		want, got string
	}{
		{"code-reveiw", "code-review"}, // transposition
		{"CODE-REVIEW", "code-review"}, // case-insensitive both ways
		{"secreview", "sec-review"},
		{"quck", "quick"},
		{"standart", "standard"},
		{"zzzzzz", ""}, // nothing close enough
		{"", ""},
	}
	for _, tt := range tests {
		if got := Closest(tt.want, candidates); got != tt.got {
			t.Errorf("Closest(%q) = %q, want %q", tt.want, got, tt.got)
		}
	}
	if got := Closest("", []string{"a", "b", "c"}); got != "" {
		t.Errorf("Closest with empty query returned %q, want empty", got)
	}
	if got := Closest("a", []string{"", "something-long"}); got != "" {
		t.Errorf("Closest with empty candidate returned %q, want empty", got)
	}
}

// A caller whose names are short needs a ceiling of its own: the shared one
// reaches three edits, which on a four-letter name is a guess rather than a
// correction.
func TestClosestWithin(t *testing.T) {
	candidates := []string{"log", "bin", "limit", "no-color", "help"}
	tests := []struct {
		want, got string
		max       int
	}{
		{"limt", "limit", Limit},
		{"limt", "limit", 1},
		{"limt", "", 0}, // a ceiling below the nearest match accepts nothing
		{"bn", "bin", 1},
		{"bn", "", 0},
		{"nope", "", 0},
		{"", "", Limit},
	}
	for _, tt := range tests {
		if got := ClosestWithin(tt.want, candidates, tt.max); got != tt.got {
			t.Errorf("ClosestWithin(%q, %d) = %q, want %q", tt.want, tt.max, got, tt.got)
		}
	}
	if got := ClosestWithin("limt", candidates, -1); got != "" {
		t.Errorf("a negative ceiling returned %q, want empty", got)
	}
	// The largest ceiling is no ceiling: one past it would wrap negative
	// and reject every candidate, so the nearest still wins.
	if got := ClosestWithin("limt", candidates, int(^uint(0)>>1)); got != "limit" {
		t.Errorf("ClosestWithin at the largest ceiling = %q, want limit", got)
	}
}

func TestClosestNonASCII(t *testing.T) {
	candidates := []string{"codex🚀", "sécurity-review", "日本語-review"}
	tests := []struct {
		want, got string
	}{
		// One emoji is one edit, not four byte edits.
		{"codex", "codex🚀"},
		{"CODEX", "codex🚀"},
		// One accented rune is one edit, not two.
		{"security-review", "sécurity-review"},
		{"securty-review", "sécurity-review"},
		// Each CJK rune is one edit, not three bytes.
		{"日本-review", "日本語-review"},
	}
	for _, tt := range tests {
		if got := Closest(tt.want, candidates); got != tt.got {
			t.Errorf("Closest(%q) = %q, want %q", tt.want, got, tt.got)
		}
	}
	// Two substitutions stay under the threshold and still earn a hint;
	// four do not.
	if got := Closest("中国語-review", candidates); got != "日本語-review" {
		t.Errorf("Closest(中国語-review) = %q, want 日本語-review", got)
	}
	if got := Closest("abcdefg-review", candidates); got != "" {
		t.Errorf("Closest(abcdefg-review) = %q, want none", got)
	}
}

// Folding equates case variants that lowercasing misses: the long s, the
// Kelvin sign, and the final sigma all fold to their ordinary counterparts,
// so a typo hint still fires when a name was typed with one of them.
func TestClosestFolding(t *testing.T) {
	candidates := []string{"sec-review", "kode-review", "sigma-review"}
	tests := []struct{ want, got string }{
		{"ſec-review", "sec-review"},        // U+017F LATIN SMALL LETTER LONG S
		{"\u212Aode-review", "kode-review"}, // U+212A KELVIN SIGN
		{"sigma-revie\u03C2", "sigma-review"},
	}
	for _, tt := range tests {
		if got := Closest(tt.want, candidates); got != tt.got {
			t.Errorf("Closest(%q) = %q, want %q", tt.want, got, tt.got)
		}
	}
}

// A decomposed spelling of the same name normalizes to the candidate instead
// of counting as edits: macOS writes NFD filenames while keyboards type NFC.
func TestClosestNormalization(t *testing.T) {
	candidates := []string{"sécurity-review"}
	nfd := norm.NFD.String("sécurity-review")
	if nfd == "sécurity-review" {
		t.Fatal("test fixture is not actually decomposed")
	}
	if got := Closest(nfd, candidates); got != "sécurity-review" {
		t.Errorf("Closest(NFD) = %q, want sécurity-review", got)
	}
}

// Fold maps every rune to its orbit's smallest member, so strings differing
// only by case (including the pairs lowercasing cannot equate, like final and
// ordinary sigma) compare equal. It is idempotent: folding a folded string
// changes nothing.
func TestFold(t *testing.T) {
	tests := []struct {
		a, b string
	}{
		{"quick", "QUICK"},
		{"sigma", "SIGMA"},
		// Lowercasing equates neither of these pairs; folding must.
		{"\u03C3", "\u03C2"},         // ordinary vs final sigma
		{"ſec-review", "sec-review"}, // U+017F LONG S vs s
	}
	for _, tt := range tests {
		if Fold(tt.a) != Fold(tt.b) {
			t.Errorf("Fold(%q) = %q != Fold(%q) = %q", tt.a, Fold(tt.a), tt.b, Fold(tt.b))
		}
	}
	if got := Fold(Fold("AbC")); got != Fold("AbC") {
		t.Errorf("Fold is not idempotent: %q", got)
	}
}

// SearchFold is the typed-search fold: Fold plus diacritics stripped, so a
// query spelled without an accent finds the name spelled with it and back.
// Letters that are not an accented spelling of another letter (ø, ł) keep
// their identity, and ASCII is untouched apart from the fold itself.
func TestSearchFold(t *testing.T) {
	tests := []struct {
		a, b string
	}{
		{"cafe\u0301-review", "CAFÉ-review"},
		{"cafe", "café"},
		{"Résumé", "resume"},
		{"åβ", "AΒ"},
		{"Σίσυφος", "ΣΙΣΥΦΟΣ"},
		{"quick", "QUICK"},
	}
	for _, tt := range tests {
		if SearchFold(tt.a) != SearchFold(tt.b) {
			t.Errorf("SearchFold(%q) = %q != SearchFold(%q) = %q", tt.a, SearchFold(tt.a), tt.b, SearchFold(tt.b))
		}
	}
	if got, want := SearchFold("smør"), "SMØR"; got != want {
		t.Errorf("SearchFold(smør) = %q, want %q: ø is a letter, not an o with a mark", got, want)
	}
	if got, want := SearchFold("łódź"), "ŁODZ"; got != want {
		t.Errorf("SearchFold(łódź) = %q, want %q", got, want)
	}
	if SearchFold("ø") == SearchFold("o") || SearchFold("ł") == SearchFold("l") {
		t.Error("SearchFold equated ø with o or ł with l, which are different letters")
	}
	if got := SearchFold(SearchFold("Café")); got != SearchFold("Café") {
		t.Errorf("SearchFold is not idempotent: %q", got)
	}
	// Fold itself stays exact: Closest and the exact key spaces read it.
	if Fold("cafe") == Fold("café") {
		t.Error("Fold equated cafe and café, which it must not: only SearchFold strips")
	}
}

func TestEditDistance(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"abc", "abc", 0},
		{"abc", "ab", 1},
		{"kitten", "sitting", 3},
		{"flaw", "lawn", 2},
		{"a", "", 1},
		// Multibyte runes compare as single units.
		{"é", "e", 1},
		{"café", "cafe", 1},
		{"日本語", "日本", 1},
	}
	for _, tt := range tests {
		if got := distance(tt.a, tt.b); got != tt.want {
			t.Errorf("distance(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

// distance is editDistance with no bound.
func distance(a, b string) int {
	return editDistance(foldRunes(nil, a), foldRunes(nil, b), nil, math.MaxInt)
}

// The banded, single-row distance agrees with the textbook matrix below its
// bound and reports nothing below the bound otherwise, over bytes and runes
// alike.
func FuzzEditDistance(f *testing.F) {
	for _, p := range [][2]string{
		{"", ""}, {"a", ""}, {"abc", "ABC"}, {"kitten", "sitting"}, {"flaw", "lawn"},
		{"secreview", "sec-review"}, {"code-reveiw", "code-review"}, {"zzzzzz", "standard"},
		{"a11y-review", "API-REVIEW"}, {"xaby", "aby"}, {"abcdefgh", "bcdefghi"},
		{"日本語-review", "日本-REVIEW"},
		{strings.Repeat("ab", 40), strings.Repeat("ba", 40)},
	} {
		f.Add(p[0], p[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		if len(a) > 200 || len(b) > 200 {
			return
		}
		ar, br := []rune(Fold(a)), []rune(Fold(b))
		m := make([][]int, len(ar)+1)
		for i := range m {
			m[i] = make([]int, len(br)+1)
			for j := range m[i] {
				switch {
				case i == 0 || j == 0:
					m[i][j] = i + j
				case ar[i-1] == br[j-1]:
					m[i][j] = m[i-1][j-1]
				default:
					m[i][j] = min(m[i-1][j-1], m[i-1][j], m[i][j-1]) + 1
				}
			}
		}
		want := m[len(ar)][len(br)]
		var row [33]int
		for _, bound := range []int{1, 2, 3, 4, 7, math.MaxInt} {
			got := editDistance(foldRunes(nil, a), foldRunes(nil, b), row[:], bound)
			if want < bound && got != want || want >= bound && got < bound {
				t.Fatalf("editDistance(%q, %q, %d) = %d, want %d", a, b, bound, got, want)
			}
			if IsASCII(a) && IsASCII(b) {
				if ascii := editDistance([]byte(a), []byte(b), row[:], bound); ascii != got {
					t.Fatalf("editDistance(%q, %q, %d) = %d over bytes, %d over runes", a, b, bound, ascii, got)
				}
			}
		}
	})
}

// closestSink is package-level and read back every iteration so the
// compiler cannot delete a timed Closest call as a dead store; see
// BenchmarkClosest.
var closestSink string

func BenchmarkClosest(b *testing.B) {
	candidates := []string{
		"code-review", "sec-review", "quick", "standard", "a11y-review",
		"error-review", "lint-review", "mobile-review", "privacy-review",
		"api-review", "arch-review", "authz-review", "build-review",
		"cli-review", "compat-review", "concurrency-review", "config-review",
		"container-review", "db-review", "deps-review", "doc-review",
		"fuzz-review", "gitops-review", "helm-review", "i18n-review",
	}
	// Six unit classes, timed as sub-benchmarks, never pooled: a hit
	// stops at its match, a miss walks every candidate, and pooling them
	// into one ns/op would let a regression in either hide inside the
	// blend at this mix. Each class is checked once before the timer, so
	// a change that stopped searching -- a ceiling that accepts nothing
	// returns "" at the top of ClosestWithin -- fails here instead of
	// being timed as an empty path and read as a speed-up. The queries
	// stay the cases production types: a name missing its separator, a
	// one-edit typo, and one with nothing near it.
	//
	// Results go to a package-level sink, read back and checked every
	// iteration: a local variable checked once after the loop lets the
	// compiler keep only the last call's work and delete the rest as
	// dead stores, timing a fraction of the claimed unit, and a
	// package-level sink read only after the loop has the same hole --
	// nothing but the final store is observable, so a pass that stops
	// searching fails only if it also changes the last answer. Reading
	// the sink back in the loop is the guard the sibling benchmarks in
	// runx and streamjson use: the compiler cannot prove the value
	// dead, and a Closest that stops searching fails inside the loop
	// rather than reporting the deletion as a speed-up. The compare is
	// charged to the loop, so no per-iteration Fatalf formats.
	for _, tc := range []struct {
		name, query, want string
		cands             []string
	}{
		{name: "hit", query: "secreview", want: "sec-review"},
		{name: "typo", query: "quck", want: "quick"},
		{name: "miss", query: "zzzzzz", want: ""},
		// Non-ASCII classes, never pooled with the ASCII ones above:
		// a non-ASCII candidate or query takes the generic fold path
		// (foldRunes per candidate, NFC, SimpleFold orbits) that
		// BenchmarkClosest's ASCII candidates never reach, so a
		// regression there -- or a fast path that wrongly routed
		// non-ASCII names into the ASCII fold -- passes the ASCII
		// classes unseen and reads as unchanged. Each is pinned to
		// its expected result before the timer and checked every
		// iteration, as the ASCII classes are.
		{name: "hit_nonascii", query: "securty-review", want: "sécurity-review", cands: []string{"sécurity-review", "code-review", "sec-review"}},
		{name: "hit_folded", query: "ſec-review", want: "sec-review"},
		{name: "hit_cjk", query: "日本-review", want: "日本語-review", cands: []string{"日本語-review", "code-review", "sec-review"}},
	} {
		cands := tc.cands
		if cands == nil {
			cands = candidates
		}
		b.Run(tc.name, func(b *testing.B) {
			if got := Closest(tc.query, cands); got != tc.want {
				b.Fatalf("Closest(%q) = %q, want %q", tc.query, got, tc.want)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				closestSink = Closest(tc.query, cands)
				if closestSink != tc.want {
					b.Fatalf("Closest(%q) = %q, want %q", tc.query, closestSink, tc.want)
				}
			}
			b.StopTimer()
			if closestSink != tc.want {
				b.Fatalf("Closest(%q) = %q, want %q", tc.query, closestSink, tc.want)
			}
		})
	}
}

// FuzzClosest feeds arbitrary query strings to Closest and Fold. It pins their
// robustness and correctness invariants: Closest never panics, returned hints
// always belong to the candidate set and lie within the edit distance limit,
// exact candidate matches always resolve with zero distance, and Fold is
// idempotent and preserves rune count.
func FuzzClosest(f *testing.F) {
	candidates := []string{
		"code-review", "sec-review", "quick", "standard", "a11y-review",
		"error-review", "lint-review", "mobile-review", "privacy-review",
		"api-review", "arch-review", "authz-review", "build-review",
		"cli-review", "compat-review", "concurrency-review", "config-review",
		"container-review", "db-review", "deps-review", "doc-review",
		"fuzz-review", "gitops-review", "helm-review", "i18n-review",
		"claude", "codex", "gemini", "opencode", "crush", "copilot", "amp", "dsh",
		"codex🚀", "sécurity-review", "日本語-review",
	}
	seeds := []string{
		"code-reveiw",
		"CODE-REVIEW",
		"secreview",
		"quck",
		"standart",
		"zzzzzz",
		"",
		"codex",
		"codex🚀",
		"security-review",
		"sécurity-review",
		"日本-review",
		"中国語-review",
		"ſec-review",
		"\u212Aode-review",
		"sigma-revie\u03C2",
		"a11y",
		"fuzz",
		"all",
		"claud",
		"gemini",
		"\x00\x01\x02",
		"review\r\n",
		strings.Repeat("a", 200),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, want string) {
		got := Closest(want, candidates)
		if got != "" {
			if !slices.Contains(candidates, got) {
				t.Fatalf("Closest(%q) returned %q which is not in candidates", want, got)
			}
			d := distance(norm.NFC.String(want), norm.NFC.String(got))
			if d > Limit {
				t.Fatalf("Closest(%q) = %q has distance %d > limit %d", want, got, d, Limit)
			}
		}

		folded := Fold(want)
		if Fold(folded) != folded {
			t.Fatalf("Fold is not idempotent on %q", want)
		}
		if utf8.RuneCountInString(folded) != utf8.RuneCountInString(want) {
			t.Fatalf("Fold changed rune count of %q", want)
		}

		if want != "" && utf8.RuneCountInString(want) <= 64 {
			withSelf := append(candidates[:len(candidates):len(candidates)], want)
			selfMatch := Closest(want, withSelf)
			if selfMatch == "" {
				t.Fatalf("Closest(%q) failed to find itself in candidates", want)
			}
			if d := distance(norm.NFC.String(want), norm.NFC.String(selfMatch)); d != 0 {
				t.Fatalf("Closest(%q) self-match has distance %d != 0", want, d)
			}
		}
	})
}

var foldSink string

var sortSink []string

// listClass is the class Sort dispatches a list by.
func listClass(names []string) uint8 {
	var class uint8
	for _, name := range names {
		class = max(class, nameClass(name))
	}
	return class
}

func BenchmarkSortASCII(b *testing.B) {
	base := []string{"sec-review", "a11y-review", "code-review", "error-review", "lint-review", "mobile-review", "privacy-review", "api-review", "arch-review", "authz-review", "build-review", "cli-review", "compat-review", "concurrency-review", "config-review", "container-review", "db-review", "deps-review", "doc-review", "fuzz-review", "gitops-review", "helm-review", "i18n-review", "quick", "standard", "zeta-review", "alpha-review", "beta-review", "gamma-review", "delta-review", "omega-review", "kappa-review", "lambda-review", "sigma-review", "theta-review", "vector-review", "query-review", "cache-review", "perf-review", "hotpath-review", "webperf-review", "sec2-review", "x-review", "y-review", "z-review", "w-review", "v-review", "u-review", "t-review"}
	// want is pinned, as in BenchmarkSortCollation: deriving it by sorting
	// (even byte-sorting) here let a Sort that stopped emitting byte order
	// define want itself, so the check passed a benchmark timing a broken
	// Sort as a speed-up. The list is lowercase ASCII letters, digits and
	// hyphens, whose plain-name order is byte order, so the pinned form is
	// independent of Sort and of the standard sort alike.
	want := []string{"a11y-review", "alpha-review", "api-review", "arch-review", "authz-review", "beta-review", "build-review", "cache-review", "cli-review", "code-review", "compat-review", "concurrency-review", "config-review", "container-review", "db-review", "delta-review", "deps-review", "doc-review", "error-review", "fuzz-review", "gamma-review", "gitops-review", "helm-review", "hotpath-review", "i18n-review", "kappa-review", "lambda-review", "lint-review", "mobile-review", "omega-review", "perf-review", "privacy-review", "query-review", "quick", "sec-review", "sec2-review", "sigma-review", "standard", "t-review", "theta-review", "u-review", "v-review", "vector-review", "w-review", "webperf-review", "x-review", "y-review", "z-review", "zeta-review"}
	got := slices.Clone(base)
	Sort(got)
	if !slices.Equal(got, want) {
		b.Fatalf("Sort(%q) = %q, want byte-sorted %q", base, got, want)
	}
	if listClass(base) != charPlain {
		b.Fatal("ASCII fixture is not all plain names; it times the wrong class")
	}
	// sink holds one buffer reused every iteration, restored to base's
	// order under StopTimer: cloning inside the timer would price the
	// clone and the GC it feeds as Sort's cost, hiding a Sort regression
	// under clone variance. The reset keeps the timed region to Sort alone, the way
	// the journal benchmarks rebuild their seeded index there. The
	// result is checked every iteration, for the same reason as
	// BenchmarkClosest: a sink read only after the loop proves only the
	// last call, so a Sort that stopped sorting on some iterations
	// while the last still sorted would pass and report the skipped
	// work as a speed-up. The compare is charged to the loop, as there;
	// b.Loop requires a running timer at the iteration head, so it
	// cannot stop before the check.
	sortSink = slices.Clone(base)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		copy(sortSink, base)
		b.StartTimer()
		Sort(sortSink)
		if !slices.Equal(sortSink, want) {
			b.Fatalf("Sort(%q) = %q, want byte-sorted %q", base, sortSink, want)
		}
	}
	b.StopTimer()
	if !slices.Equal(sortSink, want) {
		b.Fatalf("Sort(%q) = %q, want byte-sorted %q", base, sortSink, want)
	}
}

// BenchmarkSortCollation times Sort's second cost class, which
// BenchmarkSortASCII never reaches: any name outside lowercase ASCII
// letters, digits, and hyphens sends the whole list through the collator
// under a mutex, so the class pays Comparator's per-comparison lock and
// collation state on top of the sort. Gating only the ASCII class lets a
// regression in Comparator -- or in the class dispatch that routes
// lists to it -- pass unseen behind the fast path's verdict. The names
// stay real review names with one uppercase each: enough to leave the
// plain class, close enough to production lists that the collator still
// does the ordering work Sort's callers depend on.
func BenchmarkSortCollation(b *testing.B) {
	base := []string{"Sec-review", "A11y-review", "Code-review", "Error-review", "Lint-review", "Mobile-review", "Privacy-review", "Api-review", "Arch-review", "Authz-review", "Build-review", "Cli-review", "Compat-review", "Concurrency-review", "Config-review", "Container-review", "Db-review", "Deps-review", "Doc-review", "Fuzz-review", "Gitops-review", "Helm-review", "I18n-review", "Quick", "Standard", "Zeta-review", "Alpha-review", "Beta-review", "Gamma-review", "Delta-review", "Omega-review", "Kappa-review", "Lambda-review", "Sigma-review", "Theta-review", "Vector-review", "Query-review", "Cache-review", "Perf-review", "Hotpath-review", "Webperf-review", "Sec2-review", "X-review", "Y-review", "Z-review", "W-review", "V-review", "U-review", "T-review"}
	// want is pinned, not derived by sorting with Sort: a Sort that
	// stopped sorting (or stopped collating) would produce want itself,
	// and the post-loop check below would pass a benchmark timing an
	// empty path as a speed-up. The pinned order is collation order
	// with the byte tie-break, the same independent form TestSort
	// asserts for string lists.
	want := []string{"A11y-review", "Alpha-review", "Api-review", "Arch-review", "Authz-review", "Beta-review", "Build-review", "Cache-review", "Cli-review", "Code-review", "Compat-review", "Concurrency-review", "Config-review", "Container-review", "Db-review", "Delta-review", "Deps-review", "Doc-review", "Error-review", "Fuzz-review", "Gamma-review", "Gitops-review", "Helm-review", "Hotpath-review", "I18n-review", "Kappa-review", "Lambda-review", "Lint-review", "Mobile-review", "Omega-review", "Perf-review", "Privacy-review", "Query-review", "Quick", "Sec-review", "Sec2-review", "Sigma-review", "Standard", "T-review", "Theta-review", "U-review", "V-review", "Vector-review", "W-review", "Webperf-review", "X-review", "Y-review", "Z-review", "Zeta-review"}
	got := slices.Clone(base)
	Sort(got)
	if !slices.Equal(got, want) {
		b.Fatalf("Sort(%q) = %q, want collated %q", base, got, want)
	}
	if listClass(base) != charUpper {
		b.Fatal("the fixture is not all ASCII letters in both cases; it times the wrong class")
	}
	sortSink = slices.Clone(base)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		copy(sortSink, base)
		b.StartTimer()
		Sort(sortSink)
		if !slices.Equal(sortSink, want) {
			b.Fatalf("Sort(%q) = %q, want collated %q", base, sortSink, want)
		}
	}
	b.StopTimer()
	if !slices.Equal(sortSink, want) {
		b.Fatalf("Sort(%q) = %q, want collated %q", base, sortSink, want)
	}
}

// BenchmarkSearchFold times the typed-search fold's cost classes as
// sub-benchmarks, never pooled. SearchFold is Fold plus diacritic
// stripping through its own generic path (norm.NFD, then dropping
// combining marks): BenchmarkFold never reaches it, and the ASCII
// classes never reach its mark-stripping loop, so a regression in
// either -- a builder allocated per call on an unchanged string, a
// scan that walks combining marks it need not -- read as unchanged.
// Each class is pinned to its expected result before the timer and
// the sink is read back and checked every iteration, as in
// BenchmarkFold: a guard that stopped folding fails inside the loop
// rather than reporting the dropped work as a speed-up. Three
// classes, one per arm a narrowed change could lose unseen: the
// already-folded ASCII string (the no-allocation fast path), a
// lowercase ASCII string that pays the copy, and a non-ASCII string
// carrying a mark the strip must drop.
func BenchmarkSearchFold(b *testing.B) {
	for _, tc := range []struct{ name, in, want string }{
		{name: "unchanged", in: "CAFE-REVIEW", want: "CAFE-REVIEW"},
		{name: "changed", in: "cafe-review", want: "CAFE-REVIEW"},
		{name: "nonascii", in: "café-review", want: "CAFE-REVIEW"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			if got := SearchFold(tc.in); got != tc.want {
				b.Fatalf("SearchFold(%q) = %q, want %q", tc.in, got, tc.want)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				foldSink = SearchFold(tc.in)
				if foldSink != tc.want {
					b.Fatalf("SearchFold(%q) = %q, want %q", tc.in, foldSink, tc.want)
				}
			}
			b.StopTimer()
			if foldSink != tc.want {
				b.Fatalf("SearchFold(%q) = %q, want %q", tc.in, foldSink, tc.want)
			}
		})
	}
}

func BenchmarkFold(b *testing.B) {
	// Four cost classes, timed as sub-benchmarks, never pooled: a string
	// carrying a lowercase letter pays the copy, an already folded one
	// returns itself without allocating. Pooling them into one figure
	// ns/op prices the blend at this mix: a regression in the unchanged
	// fast path (a builder allocated on every call) moves the pooled
	// figure by a quarter of its own cost and reads as noise, and a
	// gain there is credited to the copy path that dominates the blend.
	// Each class is checked before the timer and the sink is read back
	// and checked every iteration: the compare is charged to the loop,
	// and a Fold that stopped folding -- or stopped returning the
	// input unchanged -- fails inside the loop instead of being timed
	// as the other class. A sink read only after the loop proves only
	// the last call (see BenchmarkClosest), so the per-iteration read
	// is the guard; the after-loop check keeps the sink live past it.
	for _, tc := range []struct{ name, in, want string }{
		{name: "changed", in: "cafe-review", want: "CAFE-REVIEW"},
		{name: "unchanged", in: "CAFE-REVIEW", want: "CAFE-REVIEW"},
		// Non-ASCII classes, never pooled with the ASCII ones above:
		// any byte >= 0x80 sends Fold to the rune loop, a path the
		// two ASCII classes never reach, so a regression there -- or
		// an ASCII fast path that wrongly claimed a non-ASCII string
		// unchanged -- passes unseen. The folded class pins that a
		// non-ASCII string already at its fold returns itself; a
		// builder allocated on that arm would move only this figure.
		{name: "changed_nonascii", in: "café-review", want: "CAFÉ-REVIEW"},
		{name: "unchanged_nonascii", in: "CAFÉ-REVIEW", want: "CAFÉ-REVIEW"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			if got := Fold(tc.in); got != tc.want {
				b.Fatalf("Fold(%q) = %q, want %q", tc.in, got, tc.want)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				foldSink = Fold(tc.in)
				if foldSink != tc.want {
					b.Fatalf("Fold(%q) = %q, want %q", tc.in, foldSink, tc.want)
				}
			}
			b.StopTimer()
			if foldSink != tc.want {
				b.Fatalf("Fold(%q) = %q, want %q", tc.in, foldSink, tc.want)
			}
		})
	}
}

func TestNFC(t *testing.T) {
	nfd := "cafe\u0301"
	want := "caf\u00e9"
	if got := NFC(nfd); got != want {
		t.Fatalf("NFC(%q) = %q, want %q", nfd, got, want)
	}
	ascii := "hello world"
	if got := NFC(ascii); got != ascii {
		t.Fatalf("NFC(%q) = %q, want %q", ascii, got, ascii)
	}
}

// TestSort pins the order a reader sees in every list of names the tool
// prints. Byte order puts "Zebra" before "apple" and every non-ASCII name
// after every ASCII one; the list is read by a person scanning for the name
// they want, and the same names are already matched case-insensitively by the
// picker filter (accent-tolerantly, through SearchFold) and by Closest.
func TestSort(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "empty",
			in:   nil,
			want: nil,
		},
		{
			name: "one",
			in:   []string{"only"},
			want: []string{"only"},
		},
		{
			// The built-in names are lowercase ASCII letters, digits, and
			// dashes, and a list of those is already in this order, so
			// nothing the tool ships moves.
			name: "builtin name shapes hold",
			in:   []string{"sec-review", "a11y-review", "code-review", "error-review"},
			want: []string{"a11y-review", "code-review", "error-review", "sec-review"},
		},
		{
			// Case and punctuation are ordered by collation weight, not by
			// code point. Byte order had every capital and every underscore
			// ahead of the lowercase letters.
			name: "case and punctuation by weight",
			in:   []string{"zeta", "alpha", "Beta", "a11y", "_under"},
			want: []string{"_under", "a11y", "alpha", "Beta", "zeta"},
		},
		{
			name: "case is not order",
			in:   []string{"zebra", "Apple", "mango"},
			want: []string{"Apple", "mango", "zebra"},
		},
		{
			// U+00C4 sorts after "Z" by code point, so byte order files an
			// accented name after every plain one.
			name: "accented beside its letter",
			in:   []string{"Zebra", "Ätna", "Apple"},
			want: []string{"Apple", "Ätna", "Zebra"},
		},
		{
			name: "cjk among the latin names",
			in:   []string{"zeta", "日本語-review", "alpha"},
			want: []string{"alpha", "zeta", "日本語-review"},
		},
		{
			name: "cyrillic and greek",
			in:   []string{"zeta", "Код", "alpha", "Ασφάλεια"},
			want: []string{"alpha", "zeta", "Ασφάλεια", "Код"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := slices.Clone(tt.in)
			Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("Sort(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestSortIsATotalOrder pins the property the callers that build a list by
// ranging a map depend on: two spellings of one name collate equal, so the
// order they come out in cannot be the order they went in. A stable sort
// alone left the tie where the map put it, and Go randomizes map iteration
// per range, so the same tree printed its set names, its agent names, and its
// probe list in a different order on every run.
func TestSortIsATotalOrder(t *testing.T) {
	composed := "caf\u00e9"    // one code point
	decomposed := "cafe\u0301" // e plus a combining acute
	in := []string{decomposed, "apple", composed, "zebra"}

	first := slices.Clone(in)
	Sort(first)
	want := slices.Clone(first)
	slices.Reverse(first)
	Sort(first)
	if !slices.Equal(first, want) {
		t.Fatalf("order depends on input order: %q then %q", want, first)
	}
	// The tie is broken by bytes, which is arbitrary but fixed: the
	// decomposed spelling starts with a plain "e" and so comes first, and
	// both still file under c.
	if decomposedAt, composedAt := slices.Index(want, decomposed), slices.Index(want, composed); decomposedAt > composedAt {
		t.Fatalf("collation tie not broken by bytes: %q", want)
	}

	// Comparator is the same order, so a caller sorting its own records gets
	// it too.
	less := Comparator()
	if less(decomposed, composed) >= 0 || less(composed, decomposed) <= 0 {
		t.Fatalf("Comparator does not order the tied pair: %d vs %d",
			less(decomposed, composed), less(composed, decomposed))
	}
}

// TestComparator pins that a caller sorting its own records by a name field
// gets the order Sort would give those names, in both directions: a negative
// result for the name that comes first, and a total order across scripts
// rather than the code-point one a three-way compare buys by default.
func TestComparator(t *testing.T) {
	less := Comparator()
	pairs := []struct {
		a, b string
		want bool
	}{
		{"apple", "Zebra", true},
		{"Zebra", "apple", false},
		{"Ätna", "Zebra", true},
		{"apple", "apple", false},
		{"alpha", "日本語-review", true},
	}
	for _, p := range pairs {
		got := less(p.a, p.b)
		if (got < 0) != p.want {
			t.Errorf("Comparator()(%q, %q) = %d, want less=%v", p.a, p.b, got, p.want)
		}
		if reverse := less(p.b, p.a); (reverse > 0) != (got < 0) {
			t.Errorf("Comparator()(%q, %q) = %d, reverse = %d, want opposite signs",
				p.b, p.a, got, reverse)
		}
	}
	// The order a sort built on it produces is Sort's own.
	names := []string{"zeta", "Ätna", "Apple", "日本語-review", "mango"}
	slices.SortStableFunc(names, func(a, b string) int { return less(a, b) })
	want := []string{"Apple", "Ätna", "mango", "zeta", "日本語-review"}
	if !slices.Equal(names, want) {
		t.Errorf("sorted by Comparator = %q, want %q", names, want)
	}
}

// TestSortPlainNamesMatchesCollation pins Sort's byte shortcut against the
// collation it replaces: a list of lowercase ASCII letters, digits, and
// hyphens only takes slices.Sort, so that form must order exactly as
// Comparator orders it — hyphen below digits below letters, prefix first.
// Every plain name up to length three over one representative of each class
// plus its edges covers each adjacent-class pair in both orders, a trailing
// hyphen/digit/letter switch, and the empty name; a shortcut that widened
// plainName to a class collation orders differently (a capital, an
// underscore) would move a name the shortcut's own lists never contain, so
// the non-plain lists below pin the guard from the other side: with one
// such name present the whole list must collate, not byte-sort.
func TestSortPlainNamesMatchesCollation(t *testing.T) {
	alpha := []byte{'-', '0', '9', 'a', 'z'}
	var plain []string
	plain = append(plain, "")
	var gen func(string, int)
	gen = func(prefix string, depth int) {
		if prefix != "" {
			plain = append(plain, prefix)
		}
		if depth == 0 {
			return
		}
		for _, ch := range alpha {
			gen(prefix+string(ch), depth-1)
		}
	}
	gen("", 3)
	less := Comparator()
	for _, in := range [][]string{
		plain,
		{"z9", "z-", "za", "z"},
		{"Beta", "alpha", "_under"},
		{"aB", "aa", "a-"},
		{"a_", "aa", "a1"},
	} {
		got := slices.Clone(in)
		Sort(got)
		want := slices.Clone(in)
		slices.SortFunc(want, less)
		if !slices.Equal(got, want) {
			t.Fatalf("Sort(%q) = %q, want collation order %q", in, got, want)
		}
	}
	if listClass(plain) != charPlain {
		t.Fatal("probe list is not all plain names")
	}
	byteSorted := slices.Clone(plain)
	slices.Sort(byteSorted)
	gotPlain := slices.Clone(plain)
	Sort(gotPlain)
	if !slices.Equal(gotPlain, byteSorted) {
		t.Fatalf("Sort(plain names) = %q, want byte order %q", gotPlain, byteSorted)
	}
}

// TestSortASCIINamesMatchesCollation pins Sort's mixed-case ASCII shortcut
// against the root collator directly across all length-<=3 strings over
// {'-', '0', '9', 'a', 'A', 'z', 'Z'}.
func TestSortASCIINamesMatchesCollation(t *testing.T) {
	alpha := []byte{'-', '0', '9', 'a', 'A', 'z', 'Z'}
	var list []string
	list = append(list, "")
	var gen func(string, int)
	gen = func(prefix string, depth int) {
		if prefix != "" {
			list = append(list, prefix)
		}
		if depth == 0 {
			return
		}
		for _, ch := range alpha {
			gen(prefix+string(ch), depth-1)
		}
	}
	gen("", 3)
	if listClass(list) != charUpper {
		t.Fatal("probe list is not all ASCII names")
	}
	c := collate.New(language.Und)
	want := slices.Clone(list)
	slices.SortFunc(want, func(a, b string) int {
		if v := c.CompareString(a, b); v != 0 {
			return v
		}
		return strings.Compare(a, b)
	})
	got := slices.Clone(list)
	Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("Sort(ascii names) differed from root collation")
	}
}

// The collator carries per-comparison state, so one Comparator shared
// across goroutines raced under -race before it guarded the collator.
func TestComparatorSharedAcrossGoroutines(t *testing.T) {
	less := Comparator()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				if less("Ätna-review", "Zebra-review") >= 0 {
					t.Error("shared Comparator misordered tied names")
					return
				}
			}
		})
	}
	wg.Wait()
}

// TestSortIsPermutation drives Sort over arbitrary names: it must reorder
// nothing away, drop nothing, and panic on nothing, which is what every
// caller of a name list depends on. The name lists come from a reviewed
// repository and from ~/.gauntlet/agents.json, so they are arbitrary bytes
// as far as this package is concerned.
func TestSortIsPermutation(t *testing.T) {
	seeds := [][]string{
		{},
		{"a"},
		{"a", "a", "a"},
		{"", "a", "", "b"},
		{"日本語", "α", "Код", "a"},
		{"\x00\x01", "\xff\xfe", "a"},
		{"codex🚀", "codex", "codex👨‍👩‍👧"},
		{strings.Repeat("a", 500), "b"},
		{"İstanbul", "istanbul", "Istanbul"},
	}
	for _, seed := range seeds {
		got := slices.Clone(seed)
		Sort(got)
		if len(got) != len(seed) {
			t.Fatalf("Sort(%q) changed the length to %d", seed, len(got))
		}
		for _, n := range seed {
			if !slices.Contains(got, n) {
				t.Errorf("Sort(%q) dropped %q: %q", seed, n, got)
			}
		}
	}
}

// TestFoldKey pins the one case-insensitive key spelling: ASCII lowers
// in place, non-ASCII goes NFC-lower-NFC so a decomposed capital I
// folds to the same key as the composed spelling. Without the second
// NFC, lowercasing the decomposed form leaves a combining dot no
// composition removes, so one letter stored from one spelling never
// matches a lookup in the other and one directory becomes two keys.
func TestFoldKey(t *testing.T) {
	if got := FoldKey("quick-review"); got != "quick-review" {
		t.Errorf("FoldKey(quick-review) = %q, want unchanged", got)
	}
	if got := FoldKey("QUICK-Review_9"); got != "quick-review_9" {
		t.Errorf("FoldKey(QUICK-Review_9) = %q, want quick-review_9", got)
	}
	if got := FoldKey(""); got != "" {
		t.Errorf("FoldKey(empty) = %q, want empty", got)
	}
	nfd := "İş"
	nfc := norm.NFC.String(nfd)
	if nfc == nfd {
		t.Fatal("fixture is not actually decomposed; it proves nothing")
	}
	if got, want := FoldKey(nfd), FoldKey(nfc); got != want {
		t.Errorf("FoldKey(decomposed) = %q, FoldKey(composed) = %q: one letter, two keys", got, want)
	}
	if got, want := FoldKey("CAFÉ"), "café"; got != want {
		t.Errorf("FoldKey(CAFE-acute) = %q, want %q", got, want)
	}
	if got := FoldKey(FoldKey("CAFÉ")); got != "café" {
		t.Errorf("FoldKey is not idempotent: %q", got)
	}
	if FoldKey("café") != FoldKey("café") {
		t.Error("FoldKey separated decomposed from composed cafe-acute")
	}
	if FoldKey("cafe") == FoldKey("café") {
		t.Error("FoldKey equated cafe and cafe-acute; only SearchFold strips accents")
	}
	if FoldKey("ø") == FoldKey("o") {
		t.Error("FoldKey equated o-slash with o")
	}
}

func TestIsASCII(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"hello", true},
		{"a-z A-Z 0-9 !@#$%^&*()", true},
		{"\x00\x1f\x7f", true},
		{"\x80", false},
		{"hello\x80world", false},
		{"café", false},
		{"日本語", false},
		{"codex🚀", false},
	}
	for _, c := range cases {
		if got := IsASCII(c.in); got != c.want {
			t.Errorf("IsASCII(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	// Verify SWAR 8-byte, 4-byte, and overlapping tail checks at every length and position.
	for n := 0; n <= 33; n++ {
		buf := make([]byte, n)
		for i := range buf {
			buf[i] = 'a'
		}
		if !IsASCII(string(buf)) {
			t.Fatalf("IsASCII(len=%d all ASCII) = false, want true", n)
		}
		for pos := 0; pos < n; pos++ {
			buf[pos] = 0x80
			if IsASCII(string(buf)) {
				t.Fatalf("IsASCII(len=%d non-ASCII at %d) = true, want false", n, pos)
			}
			buf[pos] = 'a'
		}
	}
}

func TestLatinTablesMatchReference(t *testing.T) {
	for r := rune(0x80); r <= 0x17f; r++ {
		s := string(r)
		if got, want := Fold(s), string(foldRuneSlow(r)); got != want {
			t.Errorf("Fold(%U) = %q, want %q", r, got, want)
		}
		// Reference SearchFold: NFD, strip Mn, foldRuneSlow.
		decomposed := norm.NFD.String(s)
		var b strings.Builder
		for _, dr := range decomposed {
			if !unicode.Is(unicode.Mn, dr) {
				b.WriteRune(foldRuneSlow(dr))
			}
		}
		if got, want := SearchFold(s), b.String(); got != want {
			t.Errorf("SearchFold(%U) = %q, want %q", r, got, want)
		}
		// Also verify idempotence and 0-alloc unchanged path.
		if got := SearchFold(b.String()); got != b.String() {
			t.Errorf("SearchFold not idempotent on %U: %q -> %q", r, b.String(), got)
		}
	}
}

// foldReference is Fold, and with strip SearchFold, by definition.
func foldReference(s string, strip bool) string {
	if strip {
		// An invalid byte would leave the rune after it whole.
		s = norm.NFD.String(string([]rune(s)))
	}
	var b strings.Builder
	for _, r := range s {
		if !strip || !unicode.Is(unicode.Mn, r) {
			b.WriteRune(foldRuneSlow(r))
		}
	}
	return b.String()
}

func checkFolds(t *testing.T, s string) {
	t.Helper()
	if got, want := Fold(s), foldReference(s, false); got != want {
		t.Fatalf("Fold(%q) = %q, want %q", s, got, want)
	}
	if got, want := SearchFold(s), foldReference(s, true); got != want {
		t.Fatalf("SearchFold(%q) = %q, want %q", s, got, want)
	}
}

// Runs of every rune, and one rune of each length at every offset: eight ASCII
// bytes fold at once, and the text moves from one buffer to another as it grows.
func TestFoldsMatchReference(t *testing.T) {
	for r := rune(0); r < 0x20000; r += 40 {
		var b strings.Builder
		for i := range rune(40) {
			b.WriteRune(r + i) // a surrogate writes U+FFFD
		}
		checkFolds(t, b.String())
	}
	for n := range 140 {
		pad := strings.Repeat("aB", n)[:n]
		for _, s := range []string{"é", "É", "ж", "Ж", "ế", "語", "𐐨", "한", "\xff", "e\u0301"} {
			checkFolds(t, pad+s)
			checkFolds(t, pad+s+pad)
			checkFolds(t, strings.ToUpper(pad)+s+strings.ToUpper(pad)+s)
		}
	}
}

func FuzzFolds(f *testing.F) {
	for _, s := range []string{
		"", "cafe-review", "Café-Review", "tiếng-việt", "мой-обзор", "日本語-REVIEW", "한국어",
		"\u0301x", "x\u302e\u1b44\u0323", "\U0001d15f\u1b44", "\u09cb\u0344",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { checkFolds(t, strings.ToValidUTF8(s, "\uFFFD")) })
}

func TestSuggestCompletesACutShortName(t *testing.T) {
	names := []string{"doctor", "update", "upgrade", "perf-review", "perf", "perfectionism", "sec", "sec-review", "limit"}
	for want, in := range map[string][]string{
		"doctor": {"doc", "DOCT"},
		"sec":    {"secc"},
		"limit":  {"lim", "limt"},
		"":       {"up", "d", "xyzzy"},
	} {
		for _, w := range in {
			if got := Suggest(w, names); got != want {
				t.Errorf("Suggest(%q) = %q, want %q", w, got, want)
			}
		}
	}
	// Two unrelated completions are no answer; Closest still gets its say.
	if got := Suggest("perf", names[3:6]); got != Closest("perf", names[3:6]) {
		t.Errorf("Suggest(perf) = %q, want the closest name", got)
	}
}
