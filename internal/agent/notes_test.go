// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/runx"
)

func TestParseFileNotes(t *testing.T) {
	tail := []byte(strings.Join([]string{
		"noise before",
		"PATH: internal/cache/store.go: drop the stale entry before the refill",
		"  path: b.go: lowercase prefix still counts",
		"PATH: no-note-here",
		"PATH: internal/cache/store.go: the later line wins",
		"PATH: evil.go: text\u202ewith a bidi override\tand controls",
		"SUBJECT: fix: unrelated",
	}, "\n"))
	notes := ParseFileNotes(tail)
	if len(notes) != 3 {
		t.Fatalf("notes = %+v", notes)
	}
	if notes[0].Path != "internal/cache/store.go" || notes[0].Note != "the later line wins" {
		t.Fatalf("last note for a repeated path must win in place: %+v", notes[0])
	}
	if notes[1].Path != "b.go" || notes[1].Note != "lowercase prefix still counts" {
		t.Fatalf("notes[1] = %+v", notes[1])
	}
	if notes[2].Path != "evil.go" || notes[2].Note != "textwith a bidi override and controls" {
		t.Fatalf("notes[2] = %+v, want evil.go sanitized note", notes[2])
	}
	if strings.ContainsRune(notes[2].Note, '\u202e') || strings.ContainsRune(notes[2].Note, '\t') {
		t.Fatalf("control and format characters survived: %q", notes[2].Note)
	}
}

func TestParseFileNotesLineBoundaries(t *testing.T) {
	for _, newline := range []string{"\n", "\r\n"} {
		for _, empty := range []string{"PATH:", "PATH: \t"} {
			for _, next := range []string{"SUBJECT: fix: unrelated", "file.go: ordinary prose"} {
				input := empty + newline + next + newline
				if got := ParseFileNotes([]byte(input)); len(got) != 0 {
					t.Errorf("ParseFileNotes(%q) = %+v, want no notes", input, got)
				}
			}
			input := empty + newline + "\tPATH:\tfile.go: keep this\t" + newline
			got := ParseFileNotes([]byte(input))
			if len(got) != 1 || got[0] != (FileNote{Path: "file.go", Note: "keep this"}) {
				t.Errorf("ParseFileNotes(%q) = %+v, want the valid note", input, got)
			}
		}
	}
}

func TestParseFileNotesBounds(t *testing.T) {
	var sb strings.Builder
	for i := range fileNotesMax + 10 {
		sb.WriteString("PATH: file")
		sb.WriteString(strings.Repeat("x", i+1))
		sb.WriteString(".go: a note\n")
	}
	sb.WriteString("PATH: filex.go: " + strings.Repeat("y", 2000) + "\n")
	notes := ParseFileNotes([]byte(sb.String()))
	if len(notes) != fileNotesMax {
		t.Fatalf("count = %d, want the cap %d", len(notes), fileNotesMax)
	}
	for _, n := range notes {
		if utf8.RuneCountInString(n.Note) > fileNoteMax {
			t.Fatalf("note rune count %d exceeds max %d", utf8.RuneCountInString(n.Note), fileNoteMax)
		}
		if utf8.RuneCountInString(n.Path) > filePathMax {
			t.Fatalf("path rune count %d exceeds max %d", utf8.RuneCountInString(n.Path), filePathMax)
		}
	}
}

func TestParseFileNotesEmpty(t *testing.T) {
	for _, tail := range []string{"", "PATH: x\nRESULT: changed=1", "PATH: a.go:", "PATH: : note"} {
		if notes := ParseFileNotes([]byte(tail)); len(notes) != 0 {
			t.Fatalf("ParseFileNotes(%q) = %+v, want none", tail, notes)
		}
	}
}

// One file has two Unicode spellings, and a review may report it in either.
// The last note still wins, but the file is listed once: keying the index on
// the raw bytes gave one file two overview lines in a stacked PR body.
func TestParseFileNotesUnifiesNormalizationForms(t *testing.T) {
	tail := "PATH: src/café.go: first note\n" +
		"PATH: src/café.go: second note\n"
	notes := ParseFileNotes([]byte(tail))
	if len(notes) != 1 {
		t.Fatalf("one file in two spellings gave %d notes: %+v", len(notes), notes)
	}
	if notes[0].Note != "second note" {
		t.Fatalf("note = %q, want the later one", notes[0].Note)
	}
	// The path is kept as the agent printed it: this is display text, and
	// normalizing it is not this function's to do.
	if notes[0].Path != "src/café.go" {
		t.Fatalf("path = %q, want the spelling the agent printed", notes[0].Path)
	}
}

// FuzzParseFileNotes feeds arbitrary agent output into ParseFileNotes and pins
// its extraction contract: at most fileNotesMax notes come back, every path is
// unique with later appearances winning in place, paths and notes are bounded
// by filePathMax and fileNoteMax, formatting controls, bidi overrides, and
// line breaks are stripped, and parsing is deterministic.
func FuzzParseFileNotes(f *testing.F) {
	seeds := []string{
		"PATH: internal/cache/store.go: drop the stale entry before the refill",
		"  path: b.go: lowercase prefix still counts",
		"PATH: no-note-here",
		"PATH: internal/cache/store.go: the later line wins",
		"PATH: evil.go: text\u202Ewith a bidi override\tand controls",
		"SUBJECT: fix: unrelated",
		"PATH: file.go: " + strings.Repeat("x", 1000),
		"PATH: " + strings.Repeat("d/", 300) + "file.go: note",
		"   PATH:   spaces.go   :   spaced note   \n",
		"PATH: a.go: note 1\nPATH: b.go: note 2\nPATH: a.go: revised note 1",
		"noise before\nPATH: ok.go: note\nnoise after",
		"",
		"PATH: : note with empty path",
		"PATH: a.go:\n",
		"PATH: \x00\x1b[31mbad.go: \x07evil\n",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	var sb strings.Builder
	for i := range fileNotesMax + 10 {
		sb.WriteString(fmt.Sprintf("PATH: file_%d.go: note_%d\n", i, i))
	}
	f.Add([]byte(sb.String()))

	f.Fuzz(func(t *testing.T, tail []byte) {
		notes := ParseFileNotes(tail)
		if len(notes) > fileNotesMax {
			t.Fatalf("ParseFileNotes returned %d notes, exceeds max %d", len(notes), fileNotesMax)
		}

		again := ParseFileNotes(tail)
		if len(notes) != len(again) {
			t.Fatalf("ParseFileNotes non-deterministic in count: %d vs %d", len(notes), len(again))
		}
		for i := range notes {
			if notes[i] != again[i] {
				t.Fatalf("ParseFileNotes non-deterministic at index %d: %+v vs %+v", i, notes[i], again[i])
			}
		}

		seen := make(map[string]bool, len(notes))
		for _, n := range notes {
			if n.Path == "" || n.Note == "" {
				t.Fatalf("empty path or note in result: %+v", n)
			}
			if seen[n.Path] {
				t.Fatalf("duplicate path in parsed notes: %q", n.Path)
			}
			seen[n.Path] = true

			if runes := utf8.RuneCountInString(n.Path); runes > filePathMax {
				t.Fatalf("path exceeds filePathMax (%d > %d): %q", runes, filePathMax, n.Path)
			}
			if runes := utf8.RuneCountInString(n.Note); runes > fileNoteMax {
				t.Fatalf("note exceeds fileNoteMax (%d > %d): %q", runes, fileNoteMax, n.Note)
			}

			if strings.ContainsAny(n.Path, "\n\r") {
				t.Fatalf("newlines in path: %q", n.Path)
			}
			if strings.ContainsAny(n.Note, "\n\r") {
				t.Fatalf("newlines in note: %q", n.Note)
			}

			if n.Path != strings.TrimSpace(n.Path) {
				t.Fatalf("path has outer whitespace: %q", n.Path)
			}
			if n.Note != strings.TrimSpace(n.Note) {
				t.Fatalf("note has outer whitespace: %q", n.Note)
			}

			for _, r := range n.Path + n.Note {
				if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
					unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
					t.Fatalf("control/format rune %q survived into note: %+v", r, n)
				}
			}
		}
	})
}

// An agent launched with the operator's environment prints a rejected key when
// it reports the failure, and a note an agent prints can carry one it read
// through the CLI. These two lines are the ones that outlive the run, as the
// commit message and as the PR title and body, so a credential in one is
// republished to everyone who can see the repository.
func TestReportedLinesRedactCredentials(t *testing.T) {
	tail := []byte(strings.Join([]string{
		"SUBJECT: the push failed: GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz012345",
		"PATH: internal/cache/store.go: retry with ANTHROPIC_API_KEY=sk-ant-0123456789abcdefXYZ",
	}, "\n"))
	if got := ParseSubject(tail); strings.Contains(got, "ghp_") || strings.Contains(got, "012345") {
		t.Errorf("ParseSubject kept a credential: %q", got)
	} else if !strings.Contains(got, runx.Redacted) {
		t.Errorf("ParseSubject = %q, want the credential replaced", got)
	}
	notes := ParseFileNotes(tail)
	if len(notes) != 1 {
		t.Fatalf("ParseFileNotes returned %d notes, want 1", len(notes))
	}
	if strings.Contains(notes[0].Note, "sk-ant-") || strings.Contains(notes[0].Note, "abcdefXYZ") {
		t.Errorf("ParseFileNotes kept a credential: %q", notes[0].Note)
	} else if !strings.Contains(notes[0].Note, runx.Redacted) {
		t.Errorf("ParseFileNotes note = %q, want the credential replaced", notes[0].Note)
	}
}

// The skip line is the last RESULT line the agent printed, and its reason is
// what follows the word, with or without the parentheses the suffix shows.
// A result that is not a skip, a skip the agent took back, and the phrase
// quoted mid-line are not skips.
func TestParseSkip(t *testing.T) {
	for _, tc := range []struct {
		tail, reason string
		ok           bool
	}{
		{"RESULT: skipped (no charts in this tree)\n", "no charts in this tree", true},
		{"thinking\n  result: Skipped: no charts\r\n", "no charts", true},
		{"RESULT: skipped\u00a0(no charts here)\n", "no charts here", true},
		{"RESULT: skipped\u3000no charts here\n", "no charts here", true},
		{"RESULT: skipped\n", "", true},
		{"RESULT: changed=0\nRESULT: skipped (late)\n", "late", true},
		{"RESULT: skipped (early)\nRESULT: changed=2\n", "", false},
		{"RESULT: skippedness (x)\n", "", false},
		// A multibyte rune in place of the ASCII word's letters is not yet
		// the word; the match must not slice the line mid-rune to learn it.
		{"RESULT: \u00e9kipped (x)\n", "", false},
		{"print 'RESULT: skipped (reason)' and stop\n", "", false},
		{"RESULT: no-changes\n", "", false},
		{"", "", false},
	} {
		if reason, ok := ParseSkip([]byte(tc.tail)); ok != tc.ok || reason != tc.reason {
			t.Errorf("ParseSkip(%q) = %q, %v; want %q, %v", tc.tail, reason, ok, tc.reason, tc.ok)
		}
	}
	// The reason is journaled and printed, so it is redacted like a subject.
	reason, ok := ParseSkip([]byte("RESULT: skipped (GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz012345)\n"))
	if !ok || strings.Contains(reason, "ghp_") || !strings.Contains(reason, runx.Redacted) {
		t.Errorf("ParseSkip kept a credential: %q, %v", reason, ok)
	}
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)
	if reason, ok := ParseSkip([]byte("RESULT: skipped (alice@myhost saw " + home + "/x.go)\n")); ok && (strings.Contains(reason, "alice@myhost") || strings.Contains(reason, home)) {
		t.Errorf("ParseSkip kept an identity: %q", reason)
	}
	subject := ParseSubject([]byte("SUBJECT: fix alice@myhost bug in " + home + "/x.go\n"))
	if strings.Contains(subject, "alice@myhost") || strings.Contains(subject, home) {
		t.Errorf("ParseSubject kept an identity: %q", subject)
	}
	for _, n := range ParseFileNotes([]byte("PATH: src/x.go: fixed by alice@myhost in " + home + "/x.go\n")) {
		if strings.Contains(n.Note, "alice@myhost") || strings.Contains(n.Note, home) {
			t.Errorf("ParseFileNotes kept an identity: %+v", n)
		}
	}
}

// The reason is untrusted text that reaches the journal and the feed, so it
// holds the same shape a file note does whatever the agent printed.
func FuzzParseSkip(f *testing.F) {
	for _, s := range []string{
		"RESULT: skipped (no charts in this tree)",
		"RESULT: skipped",
		"result:\tSKIPPED: lowercase\r\n",
		"RESULT: skipped\u00a0(no charts here)",
		"RESULT: skipped (\x1b[31mred\xe2\x80\xae override\x07)",
		"RESULT: skipped (" + strings.Repeat("x", 1000) + ")",
		"RESULT: changed=1",
		"",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, tail []byte) {
		reason, ok := ParseSkip(tail)
		if !ok && reason != "" {
			t.Fatalf("a reason without a skip: %q", reason)
		}
		if reason != strings.TrimSpace(reason) || len([]rune(reason)) > fileNoteMax {
			t.Fatalf("reason untrimmed or over the cap: %q", reason)
		}
		for _, r := range reason {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
				unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
				t.Fatalf("control/format rune %q survived into the reason %q", r, reason)
			}
		}
	})
}
