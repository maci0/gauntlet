// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"strings"
	"testing"
)

// Every bundled review needs search vocabulary: a review without an entry
// is invisible to intent search ("ui appearance", "batch is slow") and
// only finds itself by name.
func TestSemanticTermsCoverBundledReviews(t *testing.T) {
	for _, name := range BundledNames() {
		rev := Review{Name: name}
		e, ok := rev.semantic()
		if !ok {
			t.Errorf("%s: no semantic entry", name)
			continue
		}
		if len(e.Keywords) < 5 {
			t.Errorf("%s: %d keywords, want at least 5", name, len(e.Keywords))
		}
		if len(e.Phrases) < 3 {
			t.Errorf("%s: %d phrases, want at least 3", name, len(e.Phrases))
		}
		if e.Layman == "" {
			t.Errorf("%s: empty layman line", name)
		}
		seen := map[string]bool{}
		for _, k := range e.Keywords {
			if k != strings.ToLower(k) {
				t.Errorf("%s: keyword %q is not lowercase", name, k)
			}
			if seen[k] {
				t.Errorf("%s: duplicate keyword %q", name, k)
			}
			seen[k] = true
		}
	}
}

// The accessors key on the review's stem (the map key), so a project
// review shadowing a bundled name shares its vocabulary, and an unknown
// name gets none.
func TestSemanticAccessorsByName(t *testing.T) {
	rev := Review{Name: "sec-review"}
	if len(rev.Keywords()) == 0 || len(rev.Phrases()) == 0 || rev.Layman() == "" {
		t.Fatalf("sec-review vocabulary missing: %+v", semanticTerms["sec"])
	}
	unknown := Review{Name: "madeup-review"}
	if unknown.Keywords() != nil || unknown.Phrases() != nil || unknown.Layman() != "" {
		t.Fatalf("unknown review got vocabulary: %v %v %q", unknown.Keywords(), unknown.Phrases(), unknown.Layman())
	}
}
