// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func runIDs(rows []Summary) []string {
	ids := make([]string, len(rows))
	for i, s := range rows {
		ids[i] = s.RunID
	}
	return ids
}

// replaceWithDeadLink leaves a file at path that lists as a journal and cannot
// be opened as one.
func replaceWithDeadLink(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(Home(), "gone"), path); err != nil {
		t.Fatal(err)
	}
}

// A listing during a run writes that run's row from the events so far. Every
// later listing has to count what the run recorded since, whether it is still
// going or died before it could Close.
func TestRecentFollowsARunItIndexedEarly(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	j, err := Open(NewRunID(at), at)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.CloseQuiet() })
	reviews := []string{"doc-review", "sec-review", "test-review"}
	for i, review := range reviews {
		j.Write(map[string]any{
			"ev": "review_end", "ts": at.Add(time.Duration(i) * time.Minute),
			"dir": "/repo", "review": review, "status": "ok", "loop": 1,
		})
		j.Flush()
		rows, err := Recent(10)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].OK != i+1 {
			t.Fatalf("after %d reviews the listing is %+v", i+1, rows)
		}
	}
	if err := j.CloseQuiet(); err != nil {
		t.Fatal(err)
	}
	rows, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].OK != len(reviews) {
		t.Fatalf("after the run died the listing is %+v, want %d reviews", rows, len(reviews))
	}
	// The row Close writes replaces the early one and is final.
	want := Summary{Start: at, End: at, Args: []string{"--once"}, Reviews: 7, OK: 7}
	if err := j.Close(want); err != nil {
		t.Fatal(err)
	}
	rows, err = Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].OK != 7 || !slices.Equal(rows[0].Args, want.Args) {
		t.Fatalf("after Close the listing is %+v, want the row Close wrote", rows)
	}
}

// A row keeps the size of its journal, to be recounted once that grows, unless
// every runner that wrote to it is through.
func TestSummaryKeepsTheSizeOfAnUnfinishedJournal(t *testing.T) {
	const start, end, reload = "run_start", "run_end", "reload"
	for _, tc := range []struct {
		name     string
		events   []string
		finished bool
	}{
		{"nothing yet", nil, false},
		{"going", []string{start, "review_end"}, false},
		{"finished", []string{start, "review_end", end}, true},
		{"one of two directories finished", []string{start, start, end}, false},
		{"two directories finished", []string{start, start, end, end}, true},
		{"stopped for a reload", []string{start, reload, end}, false},
		{"resumed after it stopped", []string{start, end, start}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
			j, err := Open(NewRunID(at), at)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range tc.events {
				j.Write(map[string]any{"ev": ev, "ts": at, "dir": "/a"})
			}
			if err := j.CloseQuiet(); err != nil {
				t.Fatal(err)
			}
			s, err := summarizeFile(j.runID, j.path)
			if err != nil {
				t.Fatal(err)
			}
			if finished := s.journalSize == nil; finished != tc.finished {
				t.Errorf("finished = %v, want %v", finished, tc.finished)
			}
		})
	}
}

// A run that died behind a later Close gets its index row from the first
// listing that shows it, once, and the rows Close wrote stay as they are, that
// of a journal which no longer opens included.
func TestRecentRepairsAHoleOnce(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	broken := closedRun(t, at, "/a", "--broken")
	hole := orphanRun(t, at.Add(time.Hour), "/b", "doc-review")
	newest := closedRun(t, at.Add(2*time.Hour), "/c", "--newest")
	replaceWithDeadLink(t, journalPath(broken))
	closed, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		runs, err := Recent(10)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := runIDs(runs), []string{newest, hole, broken}; !slices.Equal(got, want) {
			t.Fatalf("listing is %v, want %v", got, want)
		}
		if !slices.Equal(runs[0].Args, []string{"--newest"}) || !slices.Equal(runs[2].Args, []string{"--broken"}) {
			t.Fatalf("the repair spent a row Close wrote: %+v", runs)
		}
		// Args, ExitCode, and Elapsed are on those rows alone, so the repair
		// adds to the file and never writes them again.
		if index, err := os.ReadFile(indexPath()); err != nil || !bytes.HasPrefix(index, closed) {
			t.Fatalf("the repair rewrote the rows Close wrote (%v):\n%s\nwere\n%s", err, index, closed)
		}
	}
	rows, err := readAllIndex()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := runIDs(rows), []string{broken, newest, hole}; !slices.Equal(got, want) {
		t.Fatalf("index holds %v, want %v", got, want)
	}
	if st, err := Inspect(); err != nil || st.Disagreed != 0 {
		t.Fatalf("Inspect = %+v (%v), want no disagreement", st, err)
	}
}

// Without an index, a journal that cannot be read is a run the rebuilt one does
// not contain. The other runs are listed and indexed all the same, and every
// listing the run belongs on names it, no other.
func TestRebuildNamesTheRunItCannotRead(t *testing.T) {
	for _, limit := range []int{1, 10} {
		t.Setenv("GAUNTLET_HOME", t.TempDir())
		at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
		lost := closedRun(t, at, "/a")
		kept := closedRun(t, at.Add(time.Hour), "/b")
		replaceWithDeadLink(t, journalPath(lost))
		if err := os.Remove(indexPath()); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			runs, err := Recent(limit)
			if named := err != nil && strings.Count(err.Error(), lost+":") == 1; named != (limit > 1) || !named && err != nil {
				t.Errorf("limit %d: error %v about %s", limit, err, lost)
			}
			if got := runIDs(runs); !slices.Equal(got, []string{kept}) {
				t.Errorf("limit %d: listing is %v, want only %s", limit, got, kept)
			}
		}
		rows, err := readAllIndex()
		if err != nil {
			t.Fatal(err)
		}
		if got := runIDs(rows); !slices.Equal(got, []string{kept}) {
			t.Errorf("limit %d: index holds %v, want only %s", limit, got, kept)
		}
	}
}

// With no row to add, a repair leaves a missing index missing.
func TestRepairWithoutARowWritesNoIndex(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	lost := closedRun(t, time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC), "/a")
	replaceWithDeadLink(t, journalPath(lost))
	if err := os.Remove(indexPath()); err != nil {
		t.Fatal(err)
	}
	if runs, err := Recent(1); len(runs) != 0 || err == nil || !strings.Contains(err.Error(), lost+":") {
		t.Errorf("listing is %v with error %v, want no run and an error about %s", runIDs(runs), err, lost)
	}
	if _, err := os.Lstat(indexPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Lstat(%s) = %v, want no index", indexPath(), err)
	}
}

// The repair spares later listings work and adds nothing to this one, which
// therefore neither fails nor waits when the index cannot be written.
func TestRecentListsAHoleItCannotRepair(t *testing.T) {
	cases := map[string]func(t *testing.T){
		"a state directory that cannot be written": func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores mode bits")
			}
			for _, path := range []string{indexPath(), indexLockPath(), Home()} {
				if err := os.Chmod(path, 0o500); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { _ = os.Chmod(Home(), 0o700) })
		},
		"a peer that holds the index": func(t *testing.T) { heldIndexLock(t) },
	}
	for name, block := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
			hole := orphanRun(t, at, "/a", "doc-review")
			newest := closedRun(t, at.Add(time.Hour), "/b", "--newest")
			block(t)
			start := time.Now()
			runs, err := Recent(10)
			if err != nil {
				t.Errorf("a complete listing failed: %v", err)
			}
			if took := time.Since(start); took > indexLockWait/2 {
				t.Errorf("the listing waited %v for the index", took)
			}
			if got, want := runIDs(runs), []string{newest, hole}; !slices.Equal(got, want) {
				t.Errorf("listing is %v, want %v", got, want)
			}
			if rows, err := readAllIndex(); err != nil || !slices.Equal(runIDs(rows), []string{newest}) {
				t.Errorf("index holds %v (%v), want only the closed run", runIDs(rows), err)
			}
		})
	}
}

// A repair larger than its buffer still writes every run once, oldest first.
func TestRecoverIndexPastItsBuffer(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	const runs = 5
	want := make([]string, runs)
	for i := range want {
		want[i] = orphanRun(t, at.Add(time.Duration(i)*time.Hour), "/"+strings.Repeat("d", indexBufBytes/2), "doc-review")
	}
	if _, err := Recent(1); err != nil {
		t.Fatal(err)
	}
	rows, err := readAllIndex()
	if err != nil {
		t.Fatal(err)
	}
	if got := runIDs(rows); !slices.Equal(got, want) {
		t.Fatalf("index holds %v, want %v", got, want)
	}
}

// An index that cannot be read costs the listing what only Close records,
// never the runs.
func TestRecentListsTheJournalsBesideAnUnreadableIndex(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	a := orphanRun(t, at, "/a", "doc-review")
	b := orphanRun(t, at.Add(time.Hour), "/b", "doc-review")
	if err := os.Mkdir(indexPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	runs, err := Recent(10)
	if err == nil {
		t.Error("Recent hid the index it could not read")
	}
	if got := runIDs(runs); !slices.Equal(got, []string{b, a}) {
		t.Fatalf("listing is %v, want %v", got, []string{b, a})
	}
}

// A shard a prune in another process empties during the walk is gone, not
// unreadable, and the journals in the other shards are still the listing.
func TestWalkPassesOverAShardThatVanished(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	old := orphanRun(t, at, "/a", "doc-review")
	kept := orphanRun(t, at.Add(24*time.Hour), "/b", "doc-review")
	var seen []string
	err := streamJournals(runsDir(), false, func(j namedJournal) {
		seen = append(seen, j.id)
		if err := os.RemoveAll(filepath.Dir(journalPath(old))); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil || !slices.Equal(seen, []string{kept}) {
		t.Fatalf("walk met %v (%v), want only %s", seen, err, kept)
	}
}

// Two ids that spell one pid name two runs, and the copies of a run count once
// however the walk met them.
func TestSortRunsKeepsTheBestCopyOfEachRun(t *testing.T) {
	const padded, short, stray = "20260825T130000Z-0001", "20260825T130000Z-1", "20260825T120000Z-2"
	journal := func(shard, id string) namedJournal {
		return namedJournal{keyOf(id), filepath.Join("/runs", shard)}
	}
	want := []namedJournal{
		journal("2026-08-25", short), journal("2026-08-25", padded), journal("2026-08-26", stray),
	}
	in := []namedJournal{
		journal("2026-08-24", padded), want[0], journal("2026-08-27", stray), want[1], journal("2026-08-26", padded), want[2],
	}
	for range len(in) {
		in = append(in[1:], in[0])
		if got := sortRuns(slices.Clone(in)); !slices.Equal(got, want) {
			t.Fatalf("sortRuns(%v)\n got %v\nwant %v", in, got, want)
		}
	}
}

// The writers accept a row of exactly indexLineMax, so the readers have to.
func TestIndexRowAtTheLineLimitIsRead(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	s := Summary{RunID: "long", Args: []string{""}}
	line, err := marshalIndexLine(s)
	if err != nil {
		t.Fatal(err)
	}
	s.Args[0] = strings.Repeat("x", indexLineMax-len(line)+1)
	if err := writeIndex([]Summary{s, {RunID: "after"}}); err != nil {
		t.Fatal(err)
	}
	rows, err := readAllIndex()
	if err != nil {
		t.Fatal(err)
	}
	if got := runIDs(rows); !slices.Equal(got, []string{"long", "after"}) {
		t.Fatalf("index holds %v, want both rows", got)
	}
	s.Args[0] += "x"
	if err := writeIndex([]Summary{s}); err == nil {
		t.Fatal("a row past the limit was written")
	}
}

// A rewrite that fails part way reports it and leaves the index it was to
// replace, byte for byte, with nothing beside it.
func TestFailedIndexRewriteLeavesTheOldIndex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	const old = `{"run_id":"old-run","reviews":1}` + "\n"
	if err := os.WriteFile(indexPath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	oversized := Summary{RunID: "long", Args: []string{strings.Repeat("x", indexLineMax)}}
	if err := writeIndex([]Summary{{RunID: "new-run"}, oversized}); err == nil {
		t.Fatal("a rewrite with a row that cannot be written reported success")
	}
	if data, err := os.ReadFile(indexPath()); err != nil || string(data) != old {
		t.Fatalf("index after the failed rewrite = %q (%v), want the old row", data, err)
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 1 {
		t.Fatalf("the failed rewrite left %v (%v), want only the index", entries, err)
	}
}
