// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/runner"
)

// The journal is the file a backup, a sync, or a pasted "gauntlet runs --json"
// carries off the machine, so what lands in it must not name the account. Both
// free-text carriers are checked here: the command line on the index row, and
// the event text, which reaches disk with the absolute path of the reviewed
// tree inside git and path errors.
func TestJournalKeepsTheAccountNameOut(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)

	args := journaledArgs([]string{"review", "--dir", home + "/src/gauntlet", "--agent", "agy"})
	if slices.Contains(args, home) {
		t.Fatalf("the index row still carries the home path: %q", args)
	}
	if want := "review"; args[0] != want {
		t.Fatalf("argument %d rewritten: got %q, want %q", 0, args[0], want)
	}
	if want := "~/src/gauntlet"; args[2] != want {
		t.Fatalf("argument 2 = %q, want %q", args[2], want)
	}

	ev := journaledEvent(runner.Event{
		Kind: runner.EvMerge,
		Dir:  home + "/src/gauntlet",
		Text: "CONFLICT (content): Merge conflict in " + home + "/src/gauntlet/a.go",
	})
	if ev.Text == "" {
		t.Fatal("the conflict detail was dropped instead of shortened")
	}
	if want := "CONFLICT (content): Merge conflict in ~/src/gauntlet/a.go"; ev.Text != want {
		t.Fatalf("event text = %q, want %q", ev.Text, want)
	}
	// The dir is a key the run matches its own locks and the index on, so it
	// stays a resolved path: only the free text is shortened.
	if want := home + "/src/gauntlet"; ev.Dir != want {
		t.Fatalf("event dir = %q, want %q", ev.Dir, want)
	}
}

func TestJournaledEventLeavesEmptyTextAlone(t *testing.T) {
	if got := journaledEvent(runner.Event{Kind: runner.EvLoopStart}); got.Text != "" {
		t.Fatalf("text invented for an event that had none: %q", got.Text)
	}
}

func TestJournalRedactsIdentityFromTextAndAgent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)
	ev := journaledEvent(runner.Event{
		Kind:  runner.EvCommit,
		Dir:   home + "/src/gauntlet",
		Agent: "alice@myhost",
		Text:  "fatal: unable to auto-detect email address (got 'alice@myhost.(none)'): sign as plain@example.test at https://alice:hunter2secret@example.com/repo.git",
	})
	if ev.Agent != "[redacted]" {
		t.Fatalf("agent = %q, want %q", ev.Agent, "[redacted]")
	}
	if want := "fatal: unable to auto-detect email address (got '[redacted]'): sign as [redacted] at https://example.com/repo.git"; ev.Text != want {
		t.Fatalf("event text = %q, want %q", ev.Text, want)
	}
	if want := home + "/src/gauntlet"; ev.Dir != want {
		t.Fatalf("event dir = %q, want %q", ev.Dir, want)
	}
}

func TestJournalRedactsIdentityFromAgentsAndURL(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)
	live := []string{"claude:" + home + "/model", "tool:alice@myhost"}
	shared := slices.Clone(live)
	ev := journaledEvent(runner.Event{
		Kind:   runner.EvRunStart,
		Agents: shared,
		URL:    "https://alice:hunter2secret@example.com/o/r/pull/1",
		Branch: "review/alice@myhost",
		Base:   "main",
	})
	if want := "claude:~/model"; ev.Agents[0] != want {
		t.Fatalf("agents[0] = %q, want %q", ev.Agents[0], want)
	}
	if want := "tool:[redacted]"; ev.Agents[1] != want {
		t.Fatalf("agents[1] = %q, want %q", ev.Agents[1], want)
	}
	// The terminal, the dashboard, and the web feed read the same slice from
	// their own goroutines: redacting it in place races them.
	if !slices.Equal(shared, live) {
		t.Fatalf("the event the other subscribers hold was rewritten: %q", shared)
	}
	if want := "https://example.com/o/r/pull/1"; ev.URL != want {
		t.Fatalf("url = %q, want %q", ev.URL, want)
	}
	if want := "review/[redacted]"; ev.Branch != want {
		t.Fatalf("branch = %q, want %q", ev.Branch, want)
	}
	if got := journaledEvent(runner.Event{Kind: runner.EvReviewEnd, Review: "alice@myhost-review"}).Review; got != "[redacted]" {
		t.Fatalf("review = %q, want %q", got, "[redacted]")
	}
	if ev.Base != "main" {
		t.Fatalf("base = %q, want main", ev.Base)
	}
}

// An index row rebuilt from a journal, or written before Args redaction
// covered the field, can carry the home path and a URL password raw, and
// `runs --json` is the copy that leaves the machine: the export shortens
// Args the way journaledArgs does on write, without touching the row.
func TestRunsListingShortensArgsFromARawIndexRow(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)
	raw := []string{"review", "--dir", home + "/src/gauntlet", "alice@myhost", "https://alice:hunter2secret@example.com/o/r.git"}
	rows := redactSummaryPaths([]journal.Summary{{Args: raw, Dirs: []string{home + "/src/gauntlet"}}})
	if want := "~/src/gauntlet"; rows[0].Args[2] != want {
		t.Fatalf("args[2] = %q, want %q", rows[0].Args[2], want)
	}
	if want := "[redacted]"; rows[0].Args[3] != want {
		t.Fatalf("args[3] = %q, want %q", rows[0].Args[3], want)
	}
	if want := "https://example.com/o/r.git"; rows[0].Args[4] != want {
		t.Fatalf("args[4] = %q, want %q", rows[0].Args[4], want)
	}
	if raw[2] != home+"/src/gauntlet" {
		t.Fatalf("the index row was rewritten: %q", raw[2])
	}
	if want := "~/src/gauntlet"; rows[0].Dirs[0] != want {
		t.Fatalf("dirs[0] = %q, want %q", rows[0].Dirs[0], want)
	}
}
