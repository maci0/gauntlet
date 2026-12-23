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
