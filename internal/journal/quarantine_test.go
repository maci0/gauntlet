// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A prune is unattended and the keep is a flag, so what it drops has to stay
// recoverable: the journal is moved to pruned/ and Restore puts it back with
// its index row.
func TestPruneQuarantinesAndRestore(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	ids := []string{
		"20260825T090000Z-0001", "20260825T100000Z-0002", "20260825T110000Z-0003",
		"20260825T120000Z-0004",
	}
	for i, id := range ids {
		record(t, id, base.Add(time.Duration(i)*time.Hour))
	}

	if res, err := Prune(2); err != nil || res.Moved != 2 {
		t.Fatalf("Prune(2) = %+v, %v; want 2 moved, nil", res, err)
	}

	held, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 2 || held[0] != ids[1] || held[1] != ids[0] {
		t.Fatalf("quarantine is %v, want %v newest first", held, ids[:2])
	}
	if _, err := os.Stat(filepath.Join(Home(), "runs", "2026-08-25", ids[0]+".jsonl")); err == nil {
		t.Error("a pruned journal is still under runs/")
	}
	if _, err := os.Stat(quarantinePath(ids[0])); err != nil {
		t.Errorf("a pruned journal is not in the quarantine: %v", err)
	}

	if err := Restore(ids[0]); err != nil {
		t.Fatalf("Restore(%s): %v", ids[0], err)
	}
	// A repeat converges instead of failing over finished work: the run is
	// already listed and nothing of it is left in the quarantine, and the
	// retry must leave exactly the one index row below.
	if err := Restore(ids[0]); err != nil {
		t.Fatalf("second Restore(%s): %v, want convergence", ids[0], err)
	}
	rows, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("listing has %d runs after the restore, want 3", len(rows))
	}
	if !readIndexFile(t)[ids[0]] {
		t.Error("the restored run has no index row")
	}
	held, err = Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || held[0] != ids[1] {
		t.Errorf("quarantine after the restore is %v, want just %s", held, ids[1])
	}
}

// Pruned is what separates "this run is recoverable" from "this run never
// happened", so a caller that found nothing under runs/ can say which. It must
// flip exactly at the prune and the restore, and never answer true for an id
// that was never written.
func TestPrunedTracksTheQuarantine(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	old, kept := "20260825T090000Z-0001", "20260825T100000Z-0002"
	record(t, old, base)
	record(t, kept, base.Add(time.Hour))

	for _, id := range []string{old, kept, "20260825T110000Z-0003", "../escape"} {
		if Pruned(id) {
			t.Errorf("Pruned(%q) = true before any prune", id)
		}
	}

	if res, err := Prune(1); err != nil || res.Moved != 1 {
		t.Fatalf("Prune(1) = %+v, %v; want 1 moved, nil", res, err)
	}
	if !Pruned(old) {
		t.Error("Pruned is false for the run the prune took out")
	}
	if Pruned(kept) {
		t.Error("Pruned is true for a run the listing still holds")
	}

	if err := Restore(old); err != nil {
		t.Fatalf("Restore(%s): %v", old, err)
	}
	if Pruned(old) {
		t.Error("Pruned is still true after the restore")
	}
}

// The quarantine is bounded by the same keep as the listing, or it is a second
// unbounded history beside the one Prune exists to bound.
func TestQuarantineIsBoundedByKeep(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	// A run in progress, so each Prune has a newest journal it cannot take.
	live, err := Open("20260825T120000Z-00ff", base.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	live.Write(map[string]string{"ev": "run_start"})
	live.Flush()

	for i := range 6 {
		record(t, "20260825T09000"+string(rune('0'+i))+"-000"+string(rune('1'+i)), base.Add(time.Duration(i)*time.Hour))
		if _, err := Prune(1); err != nil {
			t.Fatalf("Prune(1) at run %d: %v", i, err)
		}
	}
	held, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	// The exact set, not a ceiling: six prunes against a keep of 1, and a
	// trim that unlinked everything (or a Prune that quarantined nothing)
	// satisfied `len(held) > 1`. The survivor is the newest evicted run,
	// which is the order listQuarantined promises.
	want := []string{"20260825T090005-0006"}
	if !slices.Equal(held, want) {
		t.Errorf("quarantine holds %v, want %v", held, want)
	}
}

// A restore that quietly did nothing is how a lost run stays lost, so a
// run that was never quarantined says so. A run already in the listing with
// nothing quarantined is a restore that already landed, and a repeat
// succeeds without moving anything, so a retry cannot fail over work done.
func TestRestoreRejectsWhatItCannotRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)

	err := Restore("20260825T100000Z-0002")
	if !errors.Is(err, ErrNotPruned) {
		t.Errorf("restoring an unknown run: %v, want ErrNotPruned", err)
	}
	if err := Restore("../escape"); !errors.Is(err, ErrInvalidRunID) {
		t.Errorf("restoring a malformed run id: %v, want ErrInvalidRunID", err)
	}
	if err := Restore("20260825T090000Z-0001"); err != nil {
		t.Errorf("restoring a run already in the listing: %v, want nil (already restored)", err)
	}
}

// A name this package would not open must not sit in the quarantine either:
// trimQuarantine unlinks whatever falls outside the keep window, so a planted
// unvalidated stem would take a keep slot and push a real quarantined run out.
func TestQuarantineIgnoresUnvalidatedRunIDs(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)
	if err := quarantine("20260825T090000Z-0001", journalPath("20260825T090000Z-0001")); err != nil {
		t.Fatal(err)
	}
	// A stem the run-id rules refuse, sitting beside the real quarantine.
	planted := filepath.Join(prunedDir(), "2026-08-25", "not a run id!.jsonl")
	if err := os.MkdirAll(filepath.Dir(planted), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planted, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || held[0] != "20260825T090000Z-0001" {
		t.Fatalf("quarantine is %v, want only the real run", held)
	}
	// A keep of one covers the real run. The planted stem sorts above it, so
	// counting it would spend the window and unlink the real one.
	if _, err := trimQuarantine(1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(quarantinePath("20260825T090000Z-0001")); err != nil {
		t.Errorf("the real quarantined run was evicted: %v", err)
	}
}

// The run id is the key the index dedupes on and the file is opened by, so a
// second file carrying one id is the same run. Listed twice, it spends a slot
// of the keep window and prints the same run out of order.
func TestListingCountsARunIDOnce(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)
	record(t, "20260825T100000Z-0002", base.Add(time.Hour))
	// The first run's journal a second time, in a later shard: a tree
	// rearranged by hand, or a backup restored beside itself.
	stray := filepath.Join(runsDir(), "2026-08-26", "20260825T090000Z-0001.jsonl")
	if err := os.MkdirAll(filepath.Dir(stray), 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(journalPath("20260825T090000Z-0001"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, body, 0o600); err != nil {
		t.Fatal(err)
	}

	rows, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("listing has %d runs, want 2: %v", len(rows), rows)
	}
	// The copy in the shard its id names is the one listed, and the runs are
	// ordered by the start their ids carry, not by the shard they sit in.
	if rows[0].RunID != "20260825T100000Z-0002" || rows[1].RunID != "20260825T090000Z-0001" {
		t.Fatalf("listing is %s then %s, want the newer run first", rows[0].RunID, rows[1].RunID)
	}
	if rows[1].Path != journalPath("20260825T090000Z-0001") {
		t.Errorf("the listed copy is %s, want the one in the shard the id names", rows[1].Path)
	}
	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Journals != 2 || st.Rows != 2 || st.Disagreed != 0 {
		t.Errorf("Inspect reports %+v, want two runs in agreement", st)
	}
}

// A restore must not put a second copy of a run under a run id already in the
// listing, which is what a journal sitting in a shard its id does not name
// would otherwise produce: the derived path is free, and the rename lands
// beside the file that is already there.
func TestRestoreRejectsARunFiledUnderAnotherShard(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	const id = "20260825T090000Z-0001"
	record(t, id, base)
	// A copy of the same run, filed where the id does not name.
	listed := filepath.Join(runsDir(), "2026-08-27", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(listed), 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(journalPath(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listed, body, 0o600); err != nil {
		t.Fatal(err)
	}
	// And a quarantined copy of it, which is what a restore is asked for.
	if err := quarantine(id, listed); err != nil {
		t.Fatal(err)
	}

	if err := Restore(id); !errors.Is(err, ErrAlreadyListed) {
		t.Fatalf("restoring a run listed under another shard: %v, want ErrAlreadyListed", err)
	}
	if _, err := os.Stat(journalPath(id)); err != nil {
		t.Errorf("the listed run lost its journal: %v", err)
	}
}

// A run id that names no shard is filed at the top of runs/ and of pruned/.
// A quarantine walk that reads only the shards cannot see it, so it survives
// every keep (the unbounded history Prune exists to stop) and a user told
// what a prune left behind is not told about a run that is still restorable.
func TestQuarantineSeesARunFiledWithoutAShard(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	// An id in no generated form, so the quarantine files it at the top of
	// pruned/. It reads as the older of the two, an id with no start to
	// compare falling back to its text.
	record(t, "0handrun", base)
	if err := quarantine("0handrun", journalPath("0handrun")); err != nil {
		t.Fatal(err)
	}

	held, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || held[0] != "0handrun" {
		t.Fatalf("quarantine is %v, want the hand-named run", held)
	}
	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Pruned != 1 {
		t.Errorf("Inspect counts %d pruned runs, want 1", st.Pruned)
	}
	// A keep of one covers it, and a second quarantined run pushes it out.
	record(t, "20260825T100000Z-0001", base.Add(time.Hour))
	if err := quarantine("20260825T100000Z-0001", journalPath("20260825T100000Z-0001")); err != nil {
		t.Fatal(err)
	}
	if _, err := trimQuarantine(1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(quarantinePath("0handrun")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the hand-named quarantine was not bounded by the keep: %v", err)
	}
}

// A restore has to leave the run where the listing looks for it. One whose id
// names no shard is filed at the top of runs/, which the shard walk skipped, so
// a restore that had worked on paper put the run where nothing could read it
// back.
func TestRestoreListsARunFiledWithoutAShard(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "handrun", base)
	if err := quarantine("handrun", journalPath("handrun")); err != nil {
		t.Fatal(err)
	}
	if err := Restore("handrun"); err != nil {
		t.Fatalf("Restore(handrun): %v", err)
	}
	rows, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].RunID != "handrun" {
		t.Fatalf("listing after the restore is %v, want the restored run", rows)
	}
	if !readIndexFile(t)["handrun"] {
		t.Error("the restored run has no index row")
	}
}

// A run id filed twice in pruned/ is one run, the rule the listing already
// applies to runs/. A quarantine that counted the copies separately spends two
// slots of the keep on one run, prints it twice, and can push a real
// quarantined run out of the bound.
func TestQuarantineCountsARunIDOnce(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	for i, id := range []string{"20260825T090000Z-0001", "20260825T100000Z-0002"} {
		record(t, id, base.Add(time.Duration(i)*time.Hour))
		if err := quarantine(id, journalPath(id)); err != nil {
			t.Fatal(err)
		}
	}
	// The older run's journal a second time, in a shard its id does not name:
	// a quarantine tree rearranged by hand.
	stray := filepath.Join(prunedDir(), "2026-08-26", "20260825T090000Z-0001.jsonl")
	if err := os.MkdirAll(filepath.Dir(stray), 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(quarantinePath("20260825T090000Z-0001"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, body, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 2 || held[0] != "20260825T100000Z-0002" || held[1] != "20260825T090000Z-0001" {
		t.Fatalf("quarantine is %v, want each run once, newest first", held)
	}
	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Pruned != 2 {
		t.Errorf("Inspect counts %d pruned runs, want 2", st.Pruned)
	}
	// A keep of two covers both runs. Counting the stray copy would spend a
	// slot on the duplicate and unlink the older run to stay inside it.
	if _, err := trimQuarantine(2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(quarantinePath("20260825T090000Z-0001")); err != nil {
		t.Errorf("the older run was pushed out by its own duplicate: %v", err)
	}
	// Evicting that run outright counts the run once, however many copies
	// the tree holds: Prune reports Evicted as runs permanently lost.
	evicted, err := trimQuarantine(1)
	if err != nil {
		t.Fatal(err)
	}
	if evicted != 1 {
		t.Errorf("trimQuarantine evicted %d, want the one older run", evicted)
	}
}

// A restore is the other move that empties a directory, so the shard it took
// the journal out of goes with it, the way the prune's own move does. No later
// trim can: that one only unlinks files, and the emptied shard holds none.
func TestRestoreRemovesTheShardItEmptied(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	record(t, "20260825T090000Z-0001", time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC))
	if err := quarantine("20260825T090000Z-0001", journalPath("20260825T090000Z-0001")); err != nil {
		t.Fatal(err)
	}
	if err := Restore("20260825T090000Z-0001"); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(prunedDir(), "2026-08-25")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the emptied quarantine shard is still there: %v", err)
	}
	// The run is back in the listing, which is the half that matters.
	rows, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].RunID != "20260825T090000Z-0001" {
		t.Fatalf("listing after the restore is %v, want the restored run", rows)
	}
}

// A second copy of a stale run filed in another shard is the same run:
// pruning the listed copy must take the stray with it, or it stays in
// runs/ past the bound and the next listing resurrects the run.
func TestPruneRemovesEveryCopyOfAStaleRun(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)
	record(t, "20260825T100000Z-0002", base.Add(time.Hour))
	record(t, "20260825T110000Z-0003", base.Add(2*time.Hour))
	stray := filepath.Join(runsDir(), "2026-08-26", "20260825T090000Z-0001.jsonl")
	if err := os.MkdirAll(filepath.Dir(stray), 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(journalPath("20260825T090000Z-0001"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Prune(1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stray); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the stray copy survived the prune: %v", err)
	}
}

// A quarantine rename onto a run it already holds must not replace the
// held copy: the incoming copy may be the shorter one, and the held one
// is what a restore would return.
func TestQuarantineDoesNotClobberTheHeldCopy(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	const id = "20260825T090000Z-0001"
	record(t, id, base)
	record(t, "20260825T100000Z-0002", base.Add(time.Hour))
	if _, err := Prune(1); err != nil {
		t.Fatal(err)
	}
	held, err := os.ReadFile(quarantinePath(id))
	if err != nil {
		t.Fatal(err)
	}
	// A second copy of the same run in a stray shard, with shorter content.
	record(t, id, base)
	stray := filepath.Join(runsDir(), "2026-08-26", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(stray), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := quarantine(id, stray); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(quarantinePath(id))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(held) {
		t.Errorf("the held copy was replaced by the stray: %d bytes, want %d", len(after), len(held))
	}
	if _, err := os.Stat(stray); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the stray copy was not dropped: %v", err)
	}
}

// Inspect is what a restore is checked against, so it counts a row whose
// journal is gone, not just a journal the index never learned of.
func TestInspectCountsBothDisagreements(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)
	record(t, "20260825T100000Z-0002", base.Add(time.Hour))

	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Journals != 2 || st.Rows != 2 || st.Disagreed != 0 {
		t.Fatalf("a closed tree reports %+v, want two runs in agreement", st)
	}

	// A journal removed by hand, its index row left behind.
	if err := os.Remove(journalPath("20260825T090000Z-0001")); err != nil {
		t.Fatal(err)
	}
	st, err = Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Journals != 1 || st.Rows != 2 || st.Disagreed != 1 {
		t.Fatalf("after losing a journal, Inspect reports %+v, want one disagreement", st)
	}

	// A second row for the same missing run is still one disagreement: the
	// run id is the key, so duplicates name one lost run, not two.
	f, err := os.OpenFile(indexPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"run_id":"20260825T090000Z-0001","start":"2026-08-25T09:00:00Z","end":"2026-08-25T09:01:00Z","timeouts":0}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Rows != 2 || st.Disagreed != 1 {
		t.Fatalf("with a duplicate orphan row, Inspect reports %+v, want the run held once and one disagreement", st)
	}
}

// An index line that is valid JSON but names no run violates the run_id
// primary key: no listing can show it and no journal can match it, so
// decodeSummary refuses it and Inspect does not count it as a row.
func TestInspectSkipsAnIndexRowWithNoRunID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)

	f, err := os.OpenFile(indexPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{\"start\":\"2026-08-25T09:00:00Z\"}\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Journals != 1 || st.Rows != 1 || st.Disagreed != 0 {
		t.Fatalf("Inspect reports %+v, want the id-less row refused and not counted", st)
	}
}

// One quarantined journal that will not go must not keep the bound from
// holding for the runs newer than it: the trim walks oldest first, so stopping
// there would evict nothing, now and on every later prune.
func TestTrimQuarantinePassesOverAnUndeletableRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the mode bits this test removes")
	}
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	ids := []string{"20260825T090000Z-0001", "20260826T090000Z-0002", "20260827T090000Z-0003", "20260828T090000Z-0004"}
	for i, id := range ids {
		record(t, id, time.Date(2026, 8, 25+i, 9, 0, 0, 0, time.UTC))
		if i < len(ids)-1 {
			if err := quarantine(id, journalPath(id)); err != nil {
				t.Fatal(err)
			}
		}
	}
	stuck := filepath.Dir(quarantinePath(ids[0]))
	if err := os.Chmod(stuck, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o700) })

	evicted, err := trimQuarantine(1)
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("trim = %v, want the run it could not evict reported", err)
	}
	if evicted != 1 {
		t.Errorf("trim evicted %d runs, want the one it could", evicted)
	}
	held, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{ids[2], ids[0]}; !slices.Equal(held, want) {
		t.Errorf("quarantine holds %v, want %v", held, want)
	}
}
