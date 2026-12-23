// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package fuzzy

import (
	"slices"
	"testing"
)

// One name outside ASCII letters, digits, and hyphens sends the whole list
// through the collator, which the lists of BenchmarkSortASCII and
// BenchmarkSortCollation never reach.
func BenchmarkSortCollator(b *testing.B) {
	base := []string{"Ätna-review", "Sec-review", "A11y-review", "Code-review", "Error-review", "Lint-review", "Mobile-review", "Privacy-review", "Api-review", "Arch-review", "Authz-review", "Build-review", "Cli-review", "Compat-review", "Concurrency-review", "Config-review", "Container-review", "Db-review", "Deps-review", "Doc-review", "Fuzz-review", "Gitops-review", "Helm-review", "I18n-review", "Quick", "Standard", "Zeta-review", "Alpha-review", "Beta-review", "Gamma-review", "Delta-review", "Omega-review", "Kappa-review", "Lambda-review", "Sigma-review", "Theta-review", "Vector-review", "Query-review", "Cache-review", "Perf-review", "Hotpath-review", "Webperf-review", "Sec2-review", "X-review", "Y-review", "Z-review", "W-review", "V-review", "U-review", "T-review"}
	want := []string{"A11y-review", "Alpha-review", "Api-review", "Arch-review", "Ätna-review", "Authz-review", "Beta-review", "Build-review", "Cache-review", "Cli-review", "Code-review", "Compat-review", "Concurrency-review", "Config-review", "Container-review", "Db-review", "Delta-review", "Deps-review", "Doc-review", "Error-review", "Fuzz-review", "Gamma-review", "Gitops-review", "Helm-review", "Hotpath-review", "I18n-review", "Kappa-review", "Lambda-review", "Lint-review", "Mobile-review", "Omega-review", "Perf-review", "Privacy-review", "Query-review", "Quick", "Sec-review", "Sec2-review", "Sigma-review", "Standard", "T-review", "Theta-review", "U-review", "V-review", "Vector-review", "W-review", "Webperf-review", "X-review", "Y-review", "Z-review", "Zeta-review"}
	names := slices.Clone(base)
	b.ReportAllocs()
	for b.Loop() {
		copy(names, base)
		Sort(names)
		if !slices.Equal(names, want) {
			b.Fatalf("Sort(%q) = %q, want %q", base, names, want)
		}
	}
}

// A caller that sorts records pays for one comparison at a time.
func BenchmarkComparator(b *testing.B) {
	compare := Comparator()
	for _, bc := range []struct{ name, less, more string }{
		{"plain", "perf-review", "power-review"},
		{"cased", "Perf-review", "power-review"},
		{"collator", "claude:opus", "claude:sonnet"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if compare(bc.less, bc.more) >= 0 {
					b.Fatalf("%q does not sort before %q", bc.less, bc.more)
				}
			}
		})
	}
}

// SearchFold past the short names of BenchmarkSearchFold: a description, and
// the scripts whose letters the tables do not hold.
func BenchmarkSearchFoldText(b *testing.B) {
	for _, bc := range []struct{ name, in, want string }{
		{"ascii_long", "Review the error paths: every failure is handled once, reported, and tested.", "REVIEW THE ERROR PATHS: EVERY FAILURE IS HANDLED ONCE, REPORTED, AND TESTED."},
		{"latin_long", "Prüft die Fehlerpfade: jeder Fehler wird einmal behandelt, gemeldet und getestet.", "PRUFT DIE FEHLERPFADE: JEDER FEHLER WIRD EINMAL BEHANDELT, GEMELDET UND GETESTET."},
		{"cyrillic", "обзор-кода", "ОБЗОР-КОДА"},
		{"cyrillic_marked", "мой-обзор", "МОИ-ОБЗОР"},
		{"vietnamese", "tiếng-việt", "TIENG-VIET"},
		{"cjk", "日本語-REVIEW", "日本語-REVIEW"},
		{"hangul", "한국어", "\u1112\u1161\u11ab\u1100\u116e\u11a8\u110b\u1165"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if got := SearchFold(bc.in); got != bc.want {
					b.Fatalf("SearchFold(%q) = %q, want %q", bc.in, got, bc.want)
				}
			}
		})
	}
}

func BenchmarkFoldKey(b *testing.B) {
	for _, bc := range []struct{ name, in, want string }{
		{"plain", "perf-review", "perf-review"},
		{"cased", "Perf-Review", "perf-review"},
		{"path", "/home/reader/Projects/service/internal/handlers/README.md", "/home/reader/projects/service/internal/handlers/readme.md"},
		{"nonascii", "Café-Review", "café-review"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if got := FoldKey(bc.in); got != bc.want {
					b.Fatalf("FoldKey(%q) = %q, want %q", bc.in, got, bc.want)
				}
			}
		})
	}
}

func BenchmarkIsASCII(b *testing.B) {
	for _, bc := range []struct {
		name, in string
		want     bool
	}{
		{"short", "quick", true},
		{"name", "perf-review", true},
		{"path", "/home/reader/projects/service/internal/handlers/readme.md", true},
		{"nonascii", "café-review", false},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if got := IsASCII(bc.in); got != bc.want {
					b.Fatalf("IsASCII(%q) = %v", bc.in, got)
				}
			}
		})
	}
}
