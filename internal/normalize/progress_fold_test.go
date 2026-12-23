// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestProgressPrefilterDeferToFoldedVerbs pins matchProgress, whose ASCII
// bucket prefilter in front of progressRe, to the regex: progressRe is
// (?i) and Go folds ſ (U+017F) to s and K (U+212A) to k, so a verb
// spelled with either matches the regex while no ASCII bucket compares
// equal -- the first byte of "ſearching" is not an s bucket key, and
// "reaſding"/"proceſsing" fail the byte compare in the interior. Without
// the deferral classify downgraded those verbs to Plain. Every spelling
// below is derived from the words progressRe names by substituting the
// fold rune at each letter position it folds, kept only where
// progressRe actually matches, so a word added to the alternation
// without the prefilter covering its folded spellings fails here.
func TestProgressPrefilterDeferToFoldedVerbs(t *testing.T) {
	words := []string{"reading", "searching", "scanning", "thinking", "indexing", "analyzing", "analysing", "processing", "loading", "writing", "compiling", "running", "checking", "fetching", "downloading", "uploading", "applying", "saving", "generating", "querying", "watching", "waiting"}
	checked := 0
	for _, w := range words {
		runes := []rune(w)
		for i, r := range runes {
			var alt rune
			switch r {
			case 's':
				alt = 'ſ'
			case 'k':
				alt = 'K'
			default:
				continue
			}
			cp := append([]rune(nil), runes...)
			cp[i] = alt
			in := string(cp) + " files"
			if !progressRe().MatchString(in) {
				continue
			}
			checked++
			kind, verb := New(Config{}).classify(in)
			if kind != Progress {
				t.Errorf("classify(%q) = %v, want Progress (progressRe matches %q)", in, kind, w)
				continue
			}
			// The fallback returns ToLower of the matched text; ToLower
			// leaves ſ/K standing, so the verb keeps the folded rune.
			if want := strings.ToLower(string(cp)); verb != want {
				t.Errorf("classify(%q) verb = %q, want ToLower of the matched spelling %q", in, verb, want)
			}
			// The prefilter must trip: a folded spelling the ASCII
			// bucket admits only through the regex gate.
			start := anchoredStart(in, "")
			if _, ok := matchProgress(in, start); !ok {
				t.Errorf("matchProgress(%q) = false, progressRe matches", in)
			}
			// Leading spaces and an upper-case fold partner defer too.
			if kind, _ := New(Config{}).classify("  " + in); kind != Progress {
				t.Errorf("classify(%q) = %v, want Progress", "  "+in, kind)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no folded progress spelling checked: progressRe fold changed")
	}
	// The deferral is bounded by the verb window: a folded rune past the
	// longest word cannot be part of a verb, and an ordinary accented
	// narration line inside it must not downgrade or upgrade -- it stays
	// Plain unless progressRe matches it.
	for _, in := range []string{"café résumé, no verbs here", "résumé reading files", "reaſding files"} {
		want := Plain
		if progressRe().MatchString(in) {
			want = Progress
		}
		if kind, _ := New(Config{}).classify(in); kind != want {
			t.Errorf("classify(%q) = %v, want %v (progressRe match=%v)", in, kind, want, progressRe().MatchString(in))
		}
	}
	// A folded rune beyond the verb window does not trip the prefilter:
	// the anchor is the long word itself, whose rune count exceeds the
	// longest progress word, so the scan never reaches the ſ.
	long := strings.Repeat("a", maxProgressRunes+2) + "ſearching files"
	if hasNonASCIIPrefix(long, maxProgressRunes) {
		t.Errorf("hasNonASCIIPrefix(%q) = true, folded rune sits past the verb window", long)
	}
	if utf8.RuneCountInString(long) <= maxProgressRunes {
		t.Fatal("long probe no longer exceeds the verb window")
	}
}
