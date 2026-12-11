// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// seedIndex points GAUNTLET_HOME at a fresh home whose index already holds
// rows, the state the append and scan benchmarks below measure against. It
// returns the index path so a benchmark can put the file back between
// iterations.
func seedIndex(b *testing.B, rows int) string {
	b.Helper()
	home := b.TempDir()
	b.Setenv("GAUNTLET_HOME", home)
	var buf strings.Builder
	for i := range rows {
		buf.WriteString(`{"run_id":"r` + strconv.Itoa(i) + `","path":"/home/u/.gauntlet/runs/2026-08-25/r`)
		buf.WriteString(strconv.Itoa(i))
		buf.WriteString(`.jsonl","version":"0.1.0","dirs":["/w"],"agents":["claude:sonnet"],"start":"2026-08-25T13:00:00Z","end":"2026-08-25T13:10:00Z","loops":1,"reviews":6,"ok":5,"failed":1,"ins":40,"del":12,"lines_measured":true,"tokens":123456}` + "\n")
	}
	path := filepath.Join(home, "index.jsonl")
	if err := os.WriteFile(path, []byte(buf.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	return path
}

// BenchmarkAppendIndexLocked measures what a finished run pays to append one
// summary row to an index that already holds rows. The row is removed
// between iterations. Left in place, the file would grow with b.N and a
// faster machine, running more iterations, would time a different scan than
// a slower one.
func BenchmarkAppendIndexLocked(b *testing.B) {
	for _, rows := range []int{100, 1000, 10000} {
		b.Run(label(rows), func(b *testing.B) {
			path := seedIndex(b, rows)
			snapshot, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			now := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
			row := Summary{
				RunID:         "bench-row",
				Path:          "/home/u/.gauntlet/runs/2026-08-25/new.jsonl",
				Dirs:          []string{"/w"},
				Start:         now,
				End:           now.Add(10 * time.Minute),
				Reviews:       6,
				OK:            5,
				Failed:        1,
				Ins:           40,
				Del:           12,
				LinesMeasured: true,
			}
			// One append before the timer proves the case reaches the write: a
			// row the duplicate check refuses leaves the index as it was, and
			// the loop would then time the refusal b.N times against a file
			// this case never touched. The snapshot goes back afterwards so
			// the timed iterations start from the state the probe found.
			restore := func() {
				if err := os.WriteFile(path, snapshot, 0o600); err != nil {
					b.Fatal(err)
				}
			}
			if err := appendIndexLocked(row); err != nil {
				b.Fatal(err)
			}
			grown, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			if len(grown) <= len(snapshot) {
				b.Fatalf("appendIndexLocked left the index at %d bytes, was %d: the row never landed", len(grown), len(snapshot))
			}
			restore()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := appendIndexLocked(row); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				restore()
				b.StartTimer()
			}
		})
	}
}

// BenchmarkIndexScan measures the duplicate check alone, without the fsync
// that dominates an append.
func BenchmarkIndexScan(b *testing.B) {
	for _, rows := range []int{100, 1000, 10000} {
		b.Run(label(rows), func(b *testing.B) {
			seedIndex(b, rows)
			// The timed needle sits on the last row, so each iteration walks
			// the whole file before it can answer. An absent needle would
			// walk it too, but a scan that stopped at the first row would
			// still answer absent correctly (not found) and time a prefix as
			// a speed-up; the last-row needle fails that probe. A scan that
			// never opens the file still finds nothing, so the probe also
			// covers the empty read.
			last := "r" + strconv.Itoa(rows-1)
			if found, err := scanIndexFor(last); err != nil || !found {
				b.Fatalf("seeded index did not name %s: found=%v err=%v", last, found, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				// The answer is kept rather than dropped, and the last row
				// has to stay found: a walk that stopped looking would report
				// the not-found path as the cost of a whole scan.
				switch found, err := scanIndexFor(last); {
				case err != nil:
					b.Fatal(err)
				case !found:
					b.Fatalf("the index lost its last row %s", last)
				}
			}
		})
	}
}

func scanIndexFor(runID string) (bool, error) {
	return indexNamesRun(runID)
}

func label(n int) string {
	switch {
	case n >= 1000:
		return strconv.Itoa(n/1000) + "k"
	default:
		return strconv.Itoa(n)
	}
}

// BenchmarkAllJournals measures listing the whole runs tree: every journal
// is statted, then ordered newest-first.
func BenchmarkAllJournals(b *testing.B) {
	for _, rows := range []int{100, 1000} {
		b.Run(label(rows), func(b *testing.B) {
			home := b.TempDir()
			b.Setenv("GAUNTLET_HOME", home)
			base := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
			for i := range rows {
				id := NewRunID(base.Add(time.Duration(i) * time.Second))
				dir := filepath.Join(home, "runs", shardFromRunID(id))
				if err := os.MkdirAll(dir, 0o750); err != nil {
					b.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
					b.Fatal(err)
				}
			}
			// Count, identity, and order are the work: a walk that returned
			// rows-many empty entries, or this batch unsorted, would pass a
			// count-only probe and time less than the listing it names.
			got, err := allJournals()
			if err != nil || len(got) != rows {
				b.Fatalf("seeded %d journals, listed %d (%v)", rows, len(got), err)
			}
			for i, j := range got {
				if j.id == "" || j.path == "" {
					b.Fatalf("listed journal %d has an empty id or path: %+v", i, j)
				}
				// Seeded ids differ by second, so text order is newest-first
				// order here; same-second pid ordering is pinned by its own
				// tests, not by this probe.
				if i > 0 && j.id >= got[i-1].id {
					b.Fatalf("listed journals not newest-first at %d: %q then %q", i, got[i-1].id, j.id)
				}
			}
			want := got
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				got, err := allJournals()
				if err != nil || len(got) != rows {
					b.Fatalf("listed %d (%v)", len(got), err)
				}
				if got[0].id != want[0].id || got[len(got)-1].id != want[len(want)-1].id {
					b.Fatalf("listing changed: first %q, last %q, want %q..%q",
						got[0].id, got[len(got)-1].id, want[0].id, want[len(want)-1].id)
				}
			}
		})
	}
}

// BenchmarkNewestJournal measures the recovery check's one-journal question:
// the newest id in the tree, otherwise answered by sorting every journal.
func BenchmarkNewestJournal(b *testing.B) {
	home := b.TempDir()
	b.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	for i := range 1000 {
		id := NewRunID(base.Add(time.Duration(i) * time.Second))
		dir := filepath.Join(home, "runs", shardFromRunID(id))
		if err := os.MkdirAll(dir, 0o750); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	id, _, ok, err := newestJournal()
	if !ok || err != nil || id == "" || id != NewRunID(base.Add(999*time.Second)) {
		b.Fatalf("newest = %q, %v, %v, want the last seeded run", id, ok, err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		gotID, _, ok, err := newestJournal()
		if !ok || err != nil || gotID != id {
			b.Fatalf("newest = %q, %v, %v, want %q", gotID, ok, err, id)
		}
	}
}
