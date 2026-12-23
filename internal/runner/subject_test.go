// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
)

func TestCommitSubjectPrefersTheAgent(t *testing.T) {
	ch := gitx.Changes{Tracked: []string{"internal/foo.go"}}
	got := commitSubject("fix: guard the nil map write", ch)
	if got != "fix: guard the nil map write" {
		t.Fatalf("got %q", got)
	}
	got = commitSubject("  \n", ch)
	if got != "chore: update foo.go" {
		t.Fatalf("blank agent subject must fall through to the files: %q", got)
	}
}

func TestSubjectFromChanges(t *testing.T) {
	cases := []struct {
		name string
		ch   gitx.Changes
		want string
	}{
		{"nothing listed", gitx.Changes{}, "chore: update files"},
		{"one file at the root", gitx.Changes{Tracked: []string{"parse.go"}}, "chore: update parse.go"},
		{"new file", gitx.Changes{Untracked: []string{"parse.go"}}, "chore: add parse.go"},
		{"scope from a shared directory", gitx.Changes{Tracked: []string{"internal/parser/parse.go"}},
			"chore(parser): update parse.go"},
		{"boring parent is not a scope", gitx.Changes{Tracked: []string{"internal/lock.go"}},
			"chore: update lock.go"},
		{"two files", gitx.Changes{Tracked: []string{"b.go", "a.go"}},
			"chore: update a.go and b.go"},
		{"more than two", gitx.Changes{Tracked: []string{"c.go", "a.go", "b.go"}},
			"chore: update a.go and 2 other files"},
		{"tests only", gitx.Changes{Tracked: []string{"foo_test.go", "bar_test.go"}},
			"test: update bar_test.go and foo_test.go"},
		{"docs only", gitx.Changes{Tracked: []string{"README.md", "docs/CLI.md"}},
			"docs: update CLI.md and README.md"},
		{"ci only", gitx.Changes{Tracked: []string{".github/workflows/ci.yml"}},
			"ci: update ci.yml"},
		{"mixed types stay chore", gitx.Changes{Tracked: []string{"foo.go", "foo_test.go"}},
			"chore: update foo_test.go and foo.go"},
		{"same basename keeps the path", gitx.Changes{Tracked: []string{"a/foo.go", "b/foo.go"}},
			"chore: update a/foo.go and b/foo.go"},
		{"different directories drop the scope", gitx.Changes{Tracked: []string{
			"internal/parser/parse.go", "internal/lexer/lex.go",
		}}, "chore: update lex.go and parse.go"},
		// The file a subject names is the one a reader looks for first, so the
		// list is ordered the way it would be read rather than by byte value,
		// which names every capitalized path ahead of every lowercase one.
		{"files are ordered as a reader reads them", gitx.Changes{Tracked: []string{
			"Zebra.go", "apple.go",
		}}, "chore: update apple.go and Zebra.go"},
		// The classification tables are lowercase, so the path is folded before
		// it is looked up. The name in the subject keeps its real spelling.
		{"a capitalized test suffix is still a test", gitx.Changes{Tracked: []string{
			"FOO_TEST.GO",
		}}, "test: update FOO_TEST.GO"},
		{"a capitalized documentation suffix is still a doc", gitx.Changes{Tracked: []string{
			"README.MD",
		}}, "docs: update README.MD"},
		{"extensionless doc names keep their type after folding", gitx.Changes{Tracked: []string{
			"LICENSE", "README",
		}}, "docs: update LICENSE and README"},
		{"a boring directory is boring whatever its case", gitx.Changes{Tracked: []string{
			"SRC/parse.go",
		}}, "chore: update parse.go"},
		{"three files pick collation minimum without byte order", gitx.Changes{Tracked: []string{
			"Zebra.go", "mid.go", "apple.go",
		}}, "chore: update apple.go and 2 other files"},
		{"three files with duplicate minimum basename keep the path", gitx.Changes{Tracked: []string{
			"c/foo.go", "a/foo.go", "b/bar.go",
		}}, "chore: update a/foo.go and 2 other files"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := subjectFromChanges(c.ch); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestSubjectFromChangesStripsControlsAndFits(t *testing.T) {
	got := subjectFromChanges(gitx.Changes{Tracked: []string{"ok\x00\u0085\u202e\u200b\u2028.go"}})
	if strings.ContainsRune(got, 0) || strings.ContainsRune(got, 0x85) ||
		strings.ContainsRune(got, '\u202e') || strings.ContainsRune(got, '\u200b') ||
		strings.ContainsRune(got, '\u2028') {
		t.Fatalf("control/formatting/separator character reached the subject: %q", got)
	}
	if got != "chore: update ok.go" {
		t.Fatalf("visible name did not survive sanitizing: %q", got)
	}
	long := strings.Repeat("x", 80) + ".go"
	got = subjectFromChanges(gitx.Changes{Tracked: []string{long}})
	if n := len([]rune(got)); n > subjectMax {
		t.Fatalf("subject is %d runes, want at most %d: %q", n, subjectMax, got)
	}
	if !strings.HasPrefix(got, "chore: update x") {
		t.Fatalf("truncated subject lost the type and name: %q", got)
	}
}

// A macOS tree hands git NFD filenames. The subject is permanent history, so
// the same word must land in the composed form used everywhere else rather
// than as a combining sequence that a later rune-counted cut can split.
func TestSubjectFromChangesComposesFilenames(t *testing.T) {
	nfd := "cafe\u0301.go"
	if nfd == norm.NFC.String(nfd) {
		t.Fatal("fixture is not decomposed")
	}
	got := subjectFromChanges(gitx.Changes{Tracked: []string{nfd}})
	if want := "chore: update café.go"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestClipSubjectPreservesGraphemeClusters(t *testing.T) {
	// "chore: update " is 14 runes. Fill 57 'a's (14 + 57 = 71 runes).
	// Then a 2-rune cluster: "🇵🇱" (flag) or "e\u0301\u0302".
	// 71 + 2 = 73 runes > 72. A naive rune cut at 72 splits the cluster.
	prefix := "chore: update " + strings.Repeat("a", 57)
	cluster := "🇵🇱"
	got := clipSubject(prefix + cluster + ".go")
	if strings.Contains(got, "🇵") {
		t.Fatalf("clipSubject split the regional indicator sequence: %q", got)
	}
	if got != prefix {
		t.Fatalf("clipSubject = %q, want %q", got, prefix)
	}
}

func TestSubjectFromChangesDisambiguatesNFCNFD(t *testing.T) {
	nfd := "a/cafe\u0301.go"
	nfc := "b/café.go"
	got := subjectFromChanges(gitx.Changes{Tracked: []string{nfd, nfc}})
	if want := "chore: update a/café.go and b/café.go"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCommitSubjectComposesAgentSubject(t *testing.T) {
	nfd := "fix: cafe\u0301"
	got := commitSubject(nfd, gitx.Changes{})
	if want := "fix: café"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got != norm.NFC.String(got) {
		t.Fatalf("commitSubject returned unnormalized text: %q", got)
	}
}

func TestCommitSubjectRejectsAttribution(t *testing.T) {
	ch := gitx.Changes{Tracked: []string{"internal/foo.go"}}
	credited := []string{
		"fix: the nil guard (Co-Authored-By: Claude <noreply@anthropic.com>)",
		"fix: the nil guard, Generated-By: Cursor",
		"fix: the nil guard 🤖",
		"fix: the nil guard, generated with claude code",
		"fix: the nil guard, generated with [Claude Code](https://claude.com/claude-code)",
		"fix: the nil guard, assisted-by: Crush:claude-sonnet-5",
		"fix: the nil guard (by Codex)",
		"fix: the nil guard with Grok.",
		"fix: the nil guard, written by an AI",
		"refactor: co-authored by Opus 5.5",
	}
	for _, s := range credited {
		if got := commitSubject(s, ch); got != "chore: update foo.go" {
			t.Fatalf("commitSubject(%q) = %q, want the generated subject", s, got)
		}
	}
	// A subject that names one of those tools describes the change, and stays.
	legit := []string{
		"fix: cap the gemini token limit",
		"feat: parse the claude stream-json usage field",
		"fix: read journals written by older releases",
		"docs: list the files generated by protoc",
		"fix: scroll with cursor keys",
		"fix: authenticate with openai",
	}
	for _, name := range agent.AllNames() {
		credit := "fix: the nil guard, generated by " + name
		if got := commitSubject(credit, ch); got != "chore: update foo.go" {
			t.Errorf("commitSubject(%q) = %q, want the generated subject", credit, got)
		}
		legit = append(legit, "fix: resume a "+name+" session", "fix: launch "+name+" with a model")
	}
	for _, s := range legit {
		if got := commitSubject(s, ch); got != s {
			t.Errorf("commitSubject(%q) = %q, want it kept", s, got)
		}
	}
}

func TestCommitSubjectClipsTheAgentSubject(t *testing.T) {
	long := "fix: " + strings.Repeat("a", 120)
	got := commitSubject(long, gitx.Changes{})
	if n := utf8.RuneCountInString(got); n > subjectMax {
		t.Fatalf("agent subject kept %d runes, over the %d cap: %q", n, subjectMax, got)
	}
	if !strings.HasPrefix(got, "fix: ") {
		t.Fatalf("clipped subject lost its head: %q", got)
	}
}

func TestNoteKeyNormalizesNFC(t *testing.T) {
	nfd := "./a/cafe\u0301.go"
	nfc := "a/café.go"
	if noteKey(nfd) != noteKey(nfc) {
		t.Fatalf("noteKey(%q) = %q, want matching %q", nfd, noteKey(nfd), noteKey(nfc))
	}
}

// FuzzSubjectFromChanges verifies that git change summarization never panics on
// arbitrary untrusted filenames, always produces valid NFC UTF-8 bounded by
// subjectMax runes, never emits control or formatting characters, and never
// splits grapheme clusters.
func FuzzSubjectFromChanges(f *testing.F) {
	seeds := []struct {
		tracked   string
		untracked string
	}{
		{"internal/foo.go", ""},
		{"internal/parser/parse.go", ""},
		{"README.md\ndocs/CLI.md", ""},
		{".github/workflows/ci.yml", ""},
		{"foo_test.go\nbar_test.go", ""},
		{"ok\x00\u0085\u202e\u200b\u2028.go", ""},
		{"cafe\u0301.go", ""},
		{"a/cafe\u0301.go\nb/café.go", ""},
		{strings.Repeat("x", 80) + ".go", ""},
		{"chore: update " + strings.Repeat("a", 57) + "🇵🇱.go", ""},
		{"", "newfile.go"},
		{"", ""},
		{"\x00\x00\x00", "//////"},
	}
	for _, s := range seeds {
		f.Add(s.tracked, s.untracked)
	}
	f.Fuzz(func(t *testing.T, rawTracked, rawUntracked string) {
		// Invalid UTF-8 is not skipped: git hands out raw filename bytes
		// (a non-UTF-8 name is legal on ext4 and APFS), so the subject is
		// built from them before any repair runs. Skipping here would
		// leave that path -- Sanitize's RuneError rewrite, the collator's
		// sort over raw bytes -- outside the fuzz verdict entirely.
		split := func(s string) []string {
			if s == "" {
				return nil
			}
			return strings.Split(s, "\n")
		}
		ch := gitx.Changes{
			Tracked:   split(rawTracked),
			Untracked: split(rawUntracked),
		}
		got := subjectFromChanges(ch)
		if got == "" {
			t.Fatal("subjectFromChanges returned empty string")
		}
		if !utf8.ValidString(got) {
			t.Fatalf("subjectFromChanges produced invalid UTF-8: %q", got)
		}
		if got != norm.NFC.String(got) {
			t.Fatalf("subjectFromChanges produced unnormalized NFC: %q", got)
		}
		if n := utf8.RuneCountInString(got); n > subjectMax {
			t.Fatalf("subjectFromChanges length %d exceeds %d: %q", n, subjectMax, got)
		}
		for _, r := range got {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				t.Fatalf("subjectFromChanges emitted control/formatting rune %U in %q", r, got)
			}
		}
		// Also verify commitSubject falls back to subjectFromChanges when agent subject is blank.
		if cs := commitSubject("", ch); cs != got {
			t.Fatalf("commitSubject(\"\", ch) = %q, want %q", cs, got)
		}
	})
}

// A subject read back out of history during a recovery pass is whatever the
// commit that landed there holds: an agent that committed on its own, a
// resolved conflict, or an operator. It reaches a pull request title and a
// journal line, so clipSubject has to strip what a reader must never be shown
// even though no SUBJECT: line ever carried it.
func TestClipSubjectStripsWhatHistoryCanHold(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"ansi escape", "fix: \x1b[31mred\x1b[0m write", "fix: [31mred[0m write"},
		{"bidi override", "fix: \u202Eevil\u202C subject", "fix: evil subject"},
		{"nul and bell", "fix: nul\x00 bell\x07 here", "fix: nul bell here"},
		{"line separator", "fix: split\u2028subject", "fix: splitsubject"},
		{"invalid utf-8", "fix: caf\xe9 write", "fix: caf\uFFFD write"},
		{"tab becomes a space", "fix:\tthe write", "fix: the write"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clipSubject(tc.in); got != tc.want {
				t.Fatalf("clipSubject(%q) = %q, want %q", tc.in, got, tc.want)
			}
			// Idempotent: a source that already sanitized must not change.
			if once, twice := clipSubject(tc.in), clipSubject(clipSubject(tc.in)); once != twice {
				t.Fatalf("clipSubject is not idempotent: %q then %q", once, twice)
			}
		})
	}
}

// Sanitizing is not a substitute for the length bound: a subject of nothing
// but control characters still has to come out within the conventional cap.
func TestClipSubjectBoundsAfterSanitizing(t *testing.T) {
	got := clipSubject("fix: " + strings.Repeat("\x1b", subjectMax*2) + strings.Repeat("x", subjectMax*2))
	if n := utf8.RuneCountInString(got); n > subjectMax {
		t.Fatalf("clipSubject returned %d runes, want at most %d: %q", n, subjectMax, got)
	}
}
