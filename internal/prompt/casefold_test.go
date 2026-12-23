// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A prompt file whose stem carries capitals (SEC-review.md, as a
// case-insensitive volume or a deliberate spelling produces) is stored
// under that stem, but the lowercase name every doc and the bundled set
// use must still find it: before the fold, Get("sec-review") missed and
// --reviews sec reported an unknown review for a file discovery had
// just listed.
func TestPromptNameLookupFoldsCase(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "SEC-review.md"), "Your goal is to stay.\n")
	if err := os.WriteFile(filepath.Join(dir, "Mixed-review.md"), []byte("Your goal is to stay.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _, err := DiscoverBundled(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"sec-review", "SEC-review", "Sec-Review"} {
		r, ok := set.Get(q)
		if !ok || r.Name != "SEC-review" {
			t.Fatalf("Get(%q) = %+v ok=%v, want SEC-review", q, r, ok)
		}
	}
	for _, list := range []string{"sec", "SEC", "sec-review", "Mixed", "mixed-review"} {
		out, err := set.Expand(list, "--reviews", false)
		if err != nil {
			t.Fatalf("Expand(%q): %v", list, err)
		}
		if len(out) != 1 {
			t.Fatalf("Expand(%q) = %v, want one review", list, out)
		}
	}
	// Set names fold too: ALL and Quick are suggestions today, so they
	// must be accepted inputs.
	for _, list := range []string{"ALL", "Quick"} {
		want, _ := set.Expand(strings.ToLower(list), "--reviews", false)
		out, err := set.Expand(list, "--reviews", false)
		if err != nil || len(out) == 0 || !slices.Equal(out, want) {
			t.Fatalf("Expand(%q) = %v, %v, want the set's members %v", list, out, err, want)
		}
	}
}
