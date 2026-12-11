// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// A repository whose history is in its own script has to get the same branch
// names out of a stacked run as an ASCII one:
//
//   - An ASCII-only BranchSlug erased a Japanese or Russian review name to
//     the placeholder "review".
//   - An ASCII-only TopicSlug distilled a non-Latin subject to "", so the
//     layer never shed its provisional "-wip-" name and a reader opening the
//     published branch found the internal name instead of the topic.
func TestSlugsNameNonLatinReviewsAndSubjects(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	cases := []struct{ review, subject, topic string }{
		{"日本語-review", "fix: 検索を高速化した", "検索を高速化した"},
		{"검증-review", "fix: 검색 속도 개선", "검색-속도-개선"},
		{"тест-review", "исправить: ускорить поиск", "ускорить-поиск"},
		{"مراجعة", "إصلاح: تسريع البحث", "تسريع-البحث"},
		{"Ασφάλεια", "fix: ενίσχυση ελέγχου", "ενίσχυση-ελέγχου"},
	}
	for _, c := range cases {
		if got := BranchSlug(c.review); got != c.review {
			t.Errorf("BranchSlug(%q) = %q, want the name whole", c.review, got)
		}
		if got := TopicSlug(c.subject); got != c.topic {
			t.Errorf("TopicSlug(%q) = %q, want %q", c.subject, got, c.topic)
		}
		// The composed and the decomposed spelling of one subject are one
		// commit, so they name one branch. A macOS filesystem hands out the
		// second spelling.
		const nfd = "fix: café" // "café" with a combining acute
		if got := TopicSlug(nfd); got != "café" {
			t.Errorf("TopicSlug(%q) = %q, want the composed spelling", nfd, got)
		}
		// Whatever the script, the result is a ref git will create.
		for _, name := range []string{
			StackLoopFinalBranch(1, 0, c.review, c.subject),
			StackLoopProvisionalBranch("abc1234def", 1, 0, c.review),
		} {
			if name == "" {
				t.Fatalf("review %q produced no branch name", c.review)
			}
			if err := r.ValidateBranchName(ctx, name); err != nil {
				t.Errorf("review %q made invalid ref %q: %v", c.review, name, err)
			}
		}
	}

	// Two distinct non-Latin reviews must not share a ref fragment, a lane
	// worktree directory, or a merge scratch directory. Under the ASCII-only
	// slug all three collapsed to "review", so two unrelated reviews shared
	// one checkout and one branch and overwrote each other.
	seen := map[string]string{}
	for _, review := range []string{
		"日本語-review", "한국어-review", "тест-review", "مراجعة", "Ασφάλεια",
	} {
		slug := BranchSlug(review)
		if prev, dup := seen[slug]; dup {
			t.Fatalf("reviews %q and %q share ref fragment %q", prev, review, slug)
		}
		seen[slug] = review
	}
}

// A letter with case is lowered by Unicode's own mapping, not by an ASCII
// comparison, so a Greek, Cyrillic, or Turkish letter reaches a reader of that
// language in the form they look for.
//
// The mapping is the locale-independent one, and that is the right choice for
// a ref name. A locale-dependent branch name would differ between the
// writer's machine and the reader's.
func TestTopicSlugLowercasesInEveryScript(t *testing.T) {
	cases := map[string]string{
		"fix: ΕΛΕΓΧΟΣ ΚΑΙ ΕΛΕΓΧΟΣ": "ελεγχοσ-και-ελεγχοσ",
		"fix: ПРОВЕРКА ФАЙЛА":      "проверка-файла",
		"fix: İŞLEM KAYDI":         "işlem-kaydi",
		"fix: ÜBER UND ÜBER":       "über-und-über",
	}
	for subject, want := range cases {
		if got := TopicSlug(subject); got != want {
			t.Errorf("TopicSlug(%q) = %q, want %q", subject, got, want)
		}
	}

	// The decomposed capital I a macOS history hands out and the composed "İ"
	// an author types are one letter, so they name one branch. Lowercasing the
	// decomposed form leaves a combining dot no composition removes, and a
	// slug cut from that spelling used to differ from the composed one.
	nfd := "fix: I\u0307\u015flem" // "İşlem", capital I plus combining dot
	if norm.NFC.String(nfd) == nfd {
		t.Fatal("fixture is not decomposed; it proves nothing")
	}
	if got, want := TopicSlug(nfd), TopicSlug(norm.NFC.String(nfd)); got != want {
		t.Errorf("TopicSlug of the two spellings of İşlem: %q and %q; one subject named two branches", got, want)
	}
}

func TestProvisionalTipFragmentCutsOnRuneBoundary(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	for _, baseTip := range []string{"a漢字漢字", "ab漢字", "é漢字漢", "abcdef123456"} {
		name := StackLoopProvisionalBranch(baseTip, 1, 0, "sec-review")
		if !utf8.ValidString(name) {
			t.Errorf("StackLoopProvisionalBranch(%q) = %q, not valid UTF-8", baseTip, name)
		}
		if err := r.ValidateBranchName(ctx, name); err != nil {
			t.Errorf("StackLoopProvisionalBranch(%q) = %q is not a valid ref: %v", baseTip, name, err)
		}
		tip := name[strings.LastIndex(name, "-wip-")+5:]
		if len(tip) > 6 || len(tip) == 0 {
			t.Errorf("tip fragment %q for %q is %d bytes, want 1..6 on a rune boundary", tip, baseTip, len(tip))
		}
	}
	if got := StackLoopProvisionalBranch("abcdef123456", 1, 0, "sec-review"); !strings.HasSuffix(got, "-wip-abcdef") {
		t.Fatalf("ASCII tip fragment = %q, want -wip-abcdef (6 bytes unchanged)", got)
	}
}

// topicSlugMax bounds the bytes of the ref fragment, not its runes. Charging a
// multi-byte letter one unit let a subject of two-byte Cyrillic overshoot the
// budget, and the fragment is what lands in refs/heads.
func TestTopicSlugBudgetCountsBytes(t *testing.T) {
	for _, subject := range []string{
		"исправить: " + strings.Repeat("слово ", 40),
		"修正: " + strings.Repeat("漢字 ", 40),
		"إصلاح: " + strings.Repeat("كلمة ", 40),
		"έλεγχος: " + strings.Repeat("λέξη ", 40),
		strings.Repeat("é", 100),
	} {
		got := TopicSlug(subject)
		if len(got) > topicSlugMax {
			t.Errorf("TopicSlug(%q) is %d bytes, over the %d budget: %q",
				subject, len(got), topicSlugMax, got)
		}
		if !utf8.ValidString(got) {
			t.Errorf("TopicSlug(%q) cut a UTF-8 sequence: %q", subject, got)
		}
		if strings.HasSuffix(got, "-") {
			t.Errorf("TopicSlug(%q) ends on a hyphen: %q", subject, got)
		}
	}
}
