// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One run, one index row: a duplicate row for a run whose journal is
// present is a uniqueness violation the prune rewrite must retire, not
// copy forward forever. rows is newest-first, so the Close row (appended
// last) is the one kept, as Recent already prefers it.
func TestPruneDropsDuplicateRowsForPresentJournal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)

	f, err := os.OpenFile(indexPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"run_id":"20260825T090000Z-0001","start":"2026-08-25T09:00:00Z","end":"2026-08-25T09:01:00Z","timeouts":0,"tokens":999}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if res, err := Prune(100); err != nil || res.Moved != 0 {
		t.Fatalf("Prune(100) = %+v, %v; want no journal moved", res, err)
	}
	raw, err := os.ReadFile(filepath.Join(home, "index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if c := strings.Count(string(raw), `"run_id":"20260825T090000Z-0001"`); c != 1 {
		t.Fatalf("index holds %d rows for one run after prune, want 1:\n%s", c, raw)
	}
	if !strings.Contains(string(raw), `"tokens":999`) {
		t.Fatalf("prune kept the older row and dropped the Close row:\n%s", raw)
	}
}

// Reviews is the sum of its status buckets: every counted review lands in
// exactly one (summarizeFile and the runner tally both hold that), so a row
// whose total disagrees with its buckets is corrupt. The read and write
// clamps derive Reviews from the buckets (saturating), so a hand-edited or
// torn row cannot print a total no column explains, nor exceed the run
// that produced it on the next prune rewrite.
func TestReviewsReconciledToBuckets(t *testing.T) {
	under, ok := decodeSummary([]byte(`{"run_id":"x","reviews":5,"ok":1,"failed":1,"timeouts":0}`))
	if !ok || under.Reviews != 2 {
		t.Fatalf("under-bucketed row = %+v, %v; want reviews derived as 2", under, ok)
	}
	over, ok := decodeSummary([]byte(`{"run_id":"x","reviews":1,"ok":3,"failed":2,"timeouts":0}`))
	if !ok || over.Reviews != 5 {
		t.Fatalf("over-bucketed row = %+v, %v; want reviews derived as 5", over, ok)
	}
	sat, ok := decodeSummary([]byte(`{"run_id":"x","reviews":0,"ok":9223372036854775807,"failed":9223372036854775807,"timeouts":0}`))
	if !ok || sat.Reviews != 9223372036854775807 {
		t.Fatalf("saturating row = %+v, %v; want reviews at the ceiling, not wrapped", sat, ok)
	}
	// A row this build wrote already reconciles and round-trips unchanged.
	good, ok := decodeSummary([]byte(`{"run_id":"x","reviews":2,"ok":1,"failed":1,"timeouts":0}`))
	if !ok || good.Reviews != 2 || good.OK != 1 || good.Failed != 1 {
		t.Fatalf("reconciled row drifted: %+v, %v", good, ok)
	}

	// Write side: a Summary handed to Close with an unreconciled total
	// persists the derived one, never the contradiction.
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	j, err := Open(NewRunID(time.Now()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{Reviews: 9, OK: 1, Failed: 1}); err != nil {
		t.Fatal(err)
	}
	rows, err := Recent(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Reviews != 2 {
		t.Fatalf("persisted row = %+v, want reviews derived as 2", rows)
	}
	raw, err := os.ReadFile(filepath.Join(Home(), "index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"reviews":9`) {
		t.Fatalf("persisted row carries unreconciled reviews:\n%s", raw)
	}
}

// Thinking is a subset of total tokens; a row with thinking > tokens is
// corrupt for both numbers. The read clamp bounds thinking to tokens, and
// the write side (sanitizedElapsed, which calls clampCounts) never
// persists the violation either.
func TestThinkingClampedToTokens(t *testing.T) {
	got, ok := decodeSummary([]byte(`{"run_id":"x","tokens":10,"thinking":99,"timeouts":0}`))
	if !ok || got.Thinking != 10 || got.Tokens != 10 {
		t.Fatalf("decodeSummary(thinking 99, tokens 10) = %+v, %v; want thinking clamped to 10", got, ok)
	}

	t.Setenv("GAUNTLET_HOME", t.TempDir())
	j, err := Open(NewRunID(time.Now()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{Tokens: 10, Thinking: 99}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(Home(), "index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"thinking":99`) {
		t.Fatalf("persisted row carries thinking > tokens:\n%s", raw)
	}
	rows, err := Recent(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Thinking != 10 || rows[0].Tokens != 10 {
		t.Fatalf("read back %+v, want thinking clamped to tokens", rows)
	}
}
