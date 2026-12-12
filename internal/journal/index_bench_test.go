// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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
// summary row to an index that already holds rows: the real loop is
// appendIndex under withIndexLock (index.go), the only caller shape a
// finished run takes, so the timed call is that wrapper. Timing the
// unlocked helper this benchmark names measured the scan, write and sync
// alone and read a lock regression -- the lock file open, the flock, the
// home check -- as no change, while a figure naming what a finished run
// pays passed the cheaper path as its price. The row is removed
// between iterations. Left in place, the file would grow with b.N and a
// faster machine, running more iterations, would time a different scan than
// a slower one. The timed row is always absent, so this is the append
// (memmem miss, then write and sync), not the duplicate path: a run id the
// index already holds takes rewriteIndexDropping, which streams and
// rewrites the whole file and can cost orders of magnitude more. That
// branch is BenchmarkAppendIndexLockedDuplicate below; reading this case
// as the cost of a repeated ending would pass that regression unseen.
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
			// Every timed iteration re-proves it untimed (below): a probe
			// alone passes a branch taken only on the first pass, e.g. a
			// parked id rerouting later passes to the rewrite, timed as
			// the append this benchmark names.
			restore := func() {
				if err := os.WriteFile(path, snapshot, 0o600); err != nil {
					b.Fatal(err)
				}
			}
			// checkAppend is the probe's verdict, rerun after every timed
			// append: the row landed exactly once, by append, not rewrite.
			needle := `"run_id":"bench-row"`
			checkAppend := func(beforeDev, beforeIno uint64) {
				grown, err := os.ReadFile(path)
				if err != nil {
					b.Fatal(err)
				}
				if len(grown) <= len(snapshot) {
					b.Fatalf("appendIndexLocked left the index at %d bytes, was %d: the row never landed", len(grown), len(snapshot))
				}
				if n := strings.Count(string(grown), needle); n != 1 {
					b.Fatalf("append left %d rows naming bench-row, want 1: the append did not land as one row", n)
				}
				// The fresh id must take the append, not a rewrite: the timed
				// loop restores these bytes with WriteFile (same inode), so a
				// rewrite here would time commitIndex against a snapshot its
				// own restore undoes, and a later rewrite would read a file
				// this probe never rewrote.
				if dev, ino := indexIno(b, path); dev != beforeDev || ino != beforeIno {
					b.Fatalf("fresh append replaced the index (dev %d ino %d, was %d %d): the rewrite ran, not the append this benchmark names", dev, ino, beforeDev, beforeIno)
				}
			}
			beforeDev, beforeIno := indexIno(b, path)
			if err := appendIndex(row); err != nil {
				b.Fatal(err)
			}
			checkAppend(beforeDev, beforeIno)
			restore()
			clearIndexCache()
			b.ReportAllocs()
			b.ResetTimer()
			b.StopTimer()
			for i := 0; i < b.N; i++ {
				beforeDev, beforeIno := indexIno(b, path)
				b.StartTimer()
				if err := appendIndex(row); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				checkAppend(beforeDev, beforeIno)
				restore()
				// The append parked the timed id; the restore put the
				// file back without it, so the next iteration must start
				// cold or it takes the cached-known rewrite instead of
				// the scan and append this benchmark names.
				clearIndexCache()
			}
		})
	}
}

// indexIno is the file identity a rewrite changes and an append keeps:
// WriteStreamAtomic renames a fresh temp over index.jsonl, so inode (and
// device) differ after commitIndex while appendLinesLocked keeps both. The
// append benchmarks pin their branch on it because row counts alone cannot:
// a rewrite that dropped and re-added the timed row leaves one row, as an
// append of a fresh id does.
func indexIno(b *testing.B, path string) (uint64, uint64) {
	b.Helper()
	st, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		b.Fatalf("stat %s: no syscall.Stat_t", path)
	}
	return uint64(sys.Dev), sys.Ino
}

// clearIndexCache drops every parked id, as commitIndex does on a rewrite,
// so a benchmark iteration starts from the cold cache its snapshot implies:
// no prior iteration's append may park the timed id and reroute the next
// iteration through cachedIndexKnown instead of the scan it names.
func clearIndexCache() {
	cachedIndexState.Lock()
	cachedIndexState.ids = nil
	cachedIndexState.genKnown = false
	cachedIndexState.Unlock()
}

// BenchmarkAppendIndexLockedDuplicate measures the other ending: a row
// whose run id the index already holds, timed through appendIndex under
// the lock as BenchmarkAppendIndexLocked is, so appendIndexLocked drops the old
// row and rewrites the whole index. The snapshot carries the seeded row
// for the timed id, so every iteration takes that branch; a probe append
// before the timer proves the rewrite lands (the timed id present exactly
// once, carrying the new row) and the snapshot goes back afterwards.
// Without it, a rewrite that silently appended would pass as the cheap
// absent path and report a fast repeated ending.
func BenchmarkAppendIndexLockedDuplicate(b *testing.B) {
	for _, rows := range []int{100, 1000, 10000} {
		b.Run(label(rows), func(b *testing.B) {
			// seedIndex writes r0..rN-1 for rows-1; the duplicate row is
			// appended as the last line so the timed id is present.
			path := seedIndex(b, rows-1)
			last := "r" + strconv.Itoa(rows-1)
			dupLine := `{"run_id":"` + last + `","path":"/home/u/.gauntlet/runs/2026-08-25/r` + strconv.Itoa(rows-1) + `.jsonl","version":"0.1.0","dirs":["/w"],"agents":["claude:sonnet"],"start":"2026-08-25T13:00:00Z","end":"2026-08-25T13:10:00Z","loops":1,"reviews":6,"ok":5,"failed":1,"ins":40,"del":12,"lines_measured":true,"tokens":123456}` + "\n"
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := f.WriteString(dupLine); err != nil {
				b.Fatal(err)
			}
			if err := f.Close(); err != nil {
				b.Fatal(err)
			}
			snapshot, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			now := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
			row := Summary{
				RunID:         last,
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
			restore := func() {
				if err := os.WriteFile(path, snapshot, 0o600); err != nil {
					b.Fatal(err)
				}
			}
			// The probe: the rewrite must leave the timed id present exactly
			// once, carrying the new row. A plain append would leave it
			// twice; a no-op would leave the old row in place. Every timed
			// iteration reruns it untimed (checkRewrite below): the probe
			// alone passes a loop whose later passes stop rewriting.
			needle := `"run_id":"` + last + `"`
			checkRewrite := func(beforeDev, beforeIno uint64) {
				after, err := os.ReadFile(path)
				if err != nil {
					b.Fatal(err)
				}
				if n := strings.Count(string(after), needle); n != 1 {
					b.Fatalf("duplicate append left %d rows naming %s, want 1: the rewrite did not run", n, last)
				}
				if !strings.Contains(string(after), `"path":"/home/u/.gauntlet/runs/2026-08-25/new.jsonl"`) {
					b.Fatalf("duplicate append did not write the new row")
				}
				// Row counts cannot tell a rewrite from a drop-and-append that
				// also leaves one row; the rename can. Without this a rewrite
				// replaced by an in-place edit passes as the rewrite path.
				if dev, ino := indexIno(b, path); dev == beforeDev && ino == beforeIno {
					b.Fatalf("duplicate append kept inode %d: no rewrite ran, the append path took a duplicate this benchmark names", ino)
				}
				if len(after) == 0 || after[len(after)-1] != '\n' {
					b.Fatalf("duplicate append left an unterminated index")
				}
			}
			beforeDev, beforeIno := indexIno(b, path)
			if err := appendIndex(row); err != nil {
				b.Fatal(err)
			}
			checkRewrite(beforeDev, beforeIno)
			restore()
			// The probe's rewrite bumped the generation and cleared the
			// cache; the restore undoes the bytes but not the counter.
			// Clearing here keeps the timed loop on the scan branch:
			// a parked id from the probe would otherwise reroute it
			// through cachedIndexKnown, timing the cache hit for the
			// rewrite this benchmark names.
			clearIndexCache()
			b.ReportAllocs()
			b.ResetTimer()
			b.StopTimer()
			for i := 0; i < b.N; i++ {
				beforeDev, beforeIno := indexIno(b, path)
				b.StartTimer()
				if err := appendIndex(row); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				checkRewrite(beforeDev, beforeIno)
				restore()
				clearIndexCache()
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
			// the whole file before it can answer. A scan that stopped at
			// the first row would still answer an absent needle correctly
			// (not found, BenchmarkIndexScanAbsent below) and time a prefix
			// as a speed-up; the last-row needle fails that probe. A scan
			// that never opens the file still finds nothing, so the probe
			// also covers the empty read.
			last := "r" + strconv.Itoa(rows-1)
			if found, err := scanIndexFor(last); err != nil || !found {
				b.Fatalf("seeded index did not name %s: found=%v err=%v", last, found, err)
			}
			// The probe also names a row by a field other than the id:
			// the seeded path spelling in every row. A scan that answered
			// from the raw bytes alone, returning a hit for any field's
			// spelling, would pass the last-row probe while naming runs
			// the index does not hold; the confirmation is what rejects
			// it. (An id the charset refuses gets no needle and takes the
			// line walk, so this reaches the walk either way.)
			if found, err := scanIndexFor("/home/u/.gauntlet/runs/2026-08-25/r0.jsonl"); err != nil || found {
				b.Fatalf("seeded index named a path needle: found=%v err=%v, want false, true only of a run id", found, err)
			}
			// The probe also names bytes every seeded path carries but no
			// row holds as its id: a scan that searched the raw bytes for
			// the id alone (not the quoted needle) and answered from the
			// memmem hit would pass the probes above — the path spelling
			// above is refused a needle and takes the line walk either
			// way — while timing a memmem-only pass as the hit path,
			// confirmation walk dropped. Naming the date fails it: the
			// bytes are in every row, the id in none.
			if found, err := scanIndexFor("2026-08-25"); err != nil || found {
				b.Fatalf("seeded index named a path substring as a run id: found=%v err=%v, want false", found, err)
			}
			// Shorter valid-charset form of the same fault: "2026" sits in
			// every seeded path and in no run id, so a raw-bytes scan that
			// confirmed only longer needles would pass above and time the
			// memmem pass as the hit path; naming it fails that scan too.
			if found, err := scanIndexFor("2026"); err != nil || found {
				b.Fatalf("seeded index named a path substring as a run id: found=%v err=%v, want false", found, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			// The needle rotates over the last few rows per iteration: a
			// fixed last-row needle passes a scan that stops at the
			// first hit whenever that stop still reaches the last row
			// of that call — and memoizes the probe's answer — so the
			// probe alone would time a prefix as a whole scan. Each
			// iteration's found check proves that iteration's walk
			// reached its needle; a prefix scan fails past its stop.
			needles := []string{last, "r" + strconv.Itoa(rows-2), "r" + strconv.Itoa(rows-3)}
			iter := 0
			for b.Loop() {
				needle := needles[iter%len(needles)]
				iter++
				// The answer is kept rather than dropped, and the row
				// has to stay found: a walk that stopped looking would
				// report the not-found path as the cost of a whole scan.
				switch found, err := scanIndexFor(needle); {
				case err != nil:
					b.Fatal(err)
				case !found:
					b.Fatalf("the index lost its row %s", needle)
				}
			}
		})
	}
}

func scanIndexFor(runID string) (bool, error) {
	return indexNamesRun(runID)
}

// TestIndexScanProbesReachTheWork pins the scan probes to the branches
// they claim to time: the hit probe's needle is the last row, so a scan
// that stopped early fails it; the absent probe's needle is past the
// last row, so a scan that invented a hit fails it; and a hit whose
// needle straddles the memmem chunk boundary is still found, which the
// seeded rows (short, needle early in its line) never exercise.
func TestIndexScanProbesReachTheWork(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	var buf strings.Builder
	for i := range 300 {
		buf.WriteString(`{"run_id":"r` + strconv.Itoa(i) + `","path":"/w` + strconv.Itoa(i) + `"}` + "\n")
	}
	// Pad so the last row's needle straddles the 64KiB chunk boundary.
	for buf.Len() < indexBufBytes-10 {
		buf.WriteString(`{"run_id":"pad","path":"/w"}` + "\n")
	}
	buf.WriteString(`{"run_id":"straddle","path":"/w"}` + "\n")
	path := filepath.Join(home, "index.jsonl")
	if err := os.WriteFile(path, []byte(buf.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if found, err := scanIndexFor("r299"); err != nil || !found {
		t.Fatalf("last-row needle: found=%v err=%v, want true", found, err)
	}
	if found, err := scanIndexFor("r300"); err != nil || found {
		t.Fatalf("absent needle: found=%v err=%v, want false", found, err)
	}
	// A needle whose bytes sit in another field (here the paths) but in
	// no run_id must not answer as a hit from the raw bytes alone: the
	// confirmation walk is what rejects it, and a memmem-only scan
	// would pass the probes above while dropping that walk. "/w299" is
	// refused a needle (the slash) and takes the line walk, so the
	// valid-charset form below is the one that reaches the memmem pass:
	// "w299" is in a path, in no run_id.
	if found, err := scanIndexFor("w299"); err != nil || found {
		t.Fatalf("path substring needle: found=%v err=%v, want false", found, err)
	}
	// Shorter form of the same fault: "w29" sits in the paths of r29 and
	// r290..r299 and in no run id, so a raw-bytes scan that confirmed
	// only longer needles passes above and times the memmem pass alone.
	if found, err := scanIndexFor("w29"); err != nil || found {
		t.Fatalf("short path substring needle: found=%v err=%v, want false", found, err)
	}
	if found, err := scanIndexFor("straddle"); err != nil || !found {
		t.Fatalf("straddling needle: found=%v err=%v, want true", found, err)
	}
}

// BenchmarkIndexScanAbsent measures the other duplicate-check ending: a
// needle the index does not hold. indexNamesRun settles a miss in the
// streaming memmem pass alone, with no per-line decode walk, so this case
// is the miss path's cost on its own. Without it, a change that sped the
// hit path (BenchmarkIndexScan) by making the miss path walk and decode
// every line -- or the reverse -- moved a verdict no figure reported: the
// append benchmarks include this scan, but under a write and sync that
// bury a miss-only regression at small row counts.
//
// The absent-only probe below proves only the miss answer: a scan that
// never opens the file answers it too, and this case would then time an
// empty read as the miss path, reporting a deletion of the scan as its
// speed-up. The present-needle probe fails that scan, as the hit
// benchmark's probes do.
func BenchmarkIndexScanAbsent(b *testing.B) {
	for _, rows := range []int{100, 1000, 10000} {
		b.Run(label(rows), func(b *testing.B) {
			seedIndex(b, rows)
			absent := "r" + strconv.Itoa(rows)
			if found, err := scanIndexFor(absent); err != nil || found {
				b.Fatalf("seeded index named absent %s: found=%v err=%v", absent, found, err)
			}
			present := "r" + strconv.Itoa(rows-1)
			if found, err := scanIndexFor(present); err != nil || !found {
				b.Fatalf("seeded index did not name present %s: found=%v err=%v (a scan that never opens the file settles the absent needle too, and would read as the miss path's speed)", present, found, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				switch found, err := scanIndexFor(absent); {
				case err != nil:
					b.Fatal(err)
				case found:
					b.Fatalf("the index gained a row naming absent %s", absent)
				}
				// The present-needle probe reruns untimed every iteration,
				// as the append benchmarks re-prove their branch: probed
				// once, a scan that settled its first answer and served
				// it from then on would pass setup, then time that cached
				// miss here as the miss path. Checking the present row
				// each pass fails such a scan in the loop it empties.
				b.StopTimer()
				if found, err := scanIndexFor(present); err != nil || !found {
					b.Fatalf("the index lost its row %s: found=%v err=%v", present, found, err)
				}
				b.StartTimer()
			}
		})
	}
}

func label(n int) string {
	if n >= 1000 {
		return strconv.Itoa(n/1000) + "k"
	}
	return strconv.Itoa(n)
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
			// The 1000-row subcase must actually place journals in shards:
			// its point over the 100-row subcase is the sharded tree, so a
			// seeder that flattened every journal into runs/ would time
			// the flat walk at the sharded size and report it as a gain,
			// with the full-compare loop above unable to tell (want was
			// itself listed flat). Require at least one listed path under
			// runs/<shard>/ before timing.
			if rows >= 1000 {
				inShard := false
				for _, j := range got {
					if filepath.Dir(j.path) != filepath.Join(home, "runs") {
						inShard = true
						break
					}
				}
				if !inShard {
					b.Fatalf("seeded %d journals listed none in a shard (all directly under runs/); the sharded subcase timed the flat walk", rows)
				}
			}
			want := got
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				got, err := allJournals()
				// The full check runs every iteration but untimed: charged
				// to the listing, an O(n) comparison beside the O(n) walk
				// would dilute a listing regression by the comparison's
				// share and read a harness change as a listing verdict.
				b.StopTimer()
				if err != nil || len(got) != rows {
					b.Fatalf("listed %d (%v)", len(got), err)
				}
				// Same full check as the probe: endpoints alone would
				// pass a walk that dropped or reordered the middle and
				// timed less than the listing it names. Every id and
				// path must match want, in order, each iteration.
				for i, j := range got {
					if j.id != want[i].id || j.path != want[i].path {
						b.Fatalf("listing changed at %d: %q %q, want %q %q", i, j.id, j.path, want[i].id, want[i].path)
					}
				}
				b.StartTimer()
			}
		})
	}
}

// BenchmarkNewestJournal measures the recovery check's one-journal question:
// the newest id in the tree, otherwise answered by sorting every journal.
// The probe pins the path as well as the id, against the allJournals
// reference (the sort this scan replaces): an id-only check passes a scan
// that names the newest id from the wrong shard copy — a duplicate in a
// stray shard named instead of the copy in the id's own shard — and times
// that wrong answer as the recovery check's cost. The seeded tree holds
// one copy per id, so the reference agrees on the id; the probe's path
// equality is what fails the wrong-copy scan.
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
	id, path, ok, err := newestJournal()
	if !ok || err != nil || id == "" || id != NewRunID(base.Add(999*time.Second)) {
		b.Fatalf("newest = %q, %v, %v, want the last seeded run", id, ok, err)
	}
	if wantPath := filepath.Join(home, "runs", shardFromRunID(id), id+".jsonl"); path != wantPath {
		b.Fatalf("newest path = %q, want %q: the copy in the id's own shard", path, wantPath)
	}
	// The reference is the whole-tree sort this scan replaces: naming
	// the newest id from a stray-shard copy still names the id, so only
	// the sort's path tells the two copies apart.
	if all, err := allJournals(); err != nil || len(all) == 0 {
		b.Fatalf("allJournals reference listed %d (%v)", len(all), err)
	} else if all[0].id != id || all[0].path != path {
		b.Fatalf("newestJournal = %+v, allJournals names %+v: the scan kept a different copy than the sort it replaces", namedJournal{id: id, path: path}, all[0])
	}
	// The timed check below runs inside the timer, unlike the untimed
	// re-probes in BenchmarkAllJournals and BenchmarkNewestFirstN: a few
	// string compares beside a 1000-journal walk, so charging them here
	// dilutes a listing regression only by that share. Left timed so the
	// probe also serves as the result sink: dropping the check would let
	// the compiler delete the scan's result and time an empty path.
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		gotID, gotPath, ok, err := newestJournal()
		if !ok || err != nil || gotID != id || gotPath != path {
			b.Fatalf("newest = %q %q, %v, %v, want %q %q", gotID, gotPath, ok, err, id, path)
		}
	}
}

// TestNewestFirstNMatchesAllJournals pins the bounded listing to the
// whole-tree sort it replaces: newestFirstN keeps only n candidates
// through a heap, so a copy displaced on a tie, or a duplicate id
// spending two slots, reads as a faster page that lost a run. The
// reference is allJournals over the same tree, on cases the seeded
// benchmark never reaches: a duplicate id in its own shard and a stray
// one, same-second ids ordering by pid, and a hand-named id ordering
// as text. The benchmark's probe checks only the newest ten distinct
// stamps, so a heap that kept the wrong copies of a duplicated newest
// id would pass there while Recent returned the stray copy.
//
// The page sizes below span the heap's tracked switch: past 64 kept
// candidates the kept ids move to a map (newestFirstN's tracked branch),
// which the ten-wide probe never runs. A page past the tree size takes
// the whole-sort branch instead, so the cases that reach the heap need
// more journals than the page and a page above the switch; the ids are
// seeded past that count and a duplicated id rides along, so a map
// that lost its slot on a sift swap fails here rather than only on a
// page a reader asked for.
func TestNewestFirstNMatchesAllJournals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	write := func(id, shard string) {
		t.Helper()
		dir := filepath.Join(home, "runs", shard)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Same-second generated ids: order is by numeric pid, not text.
	sameSecond := base
	lo := runIDFor(sameSecond, 0x1f4)
	hi := runIDFor(sameSecond, 0x1f400)
	write(lo, shardFromRunID(lo))
	write(hi, shardFromRunID(hi))
	// The newest id, duplicated: its own shard wins the preference.
	newest := NewRunID(base.Add(999 * time.Second))
	write(newest, shardFromRunID(newest))
	write(newest, "1999-01-01")
	// A hand-named id orders as text against generated ones.
	write("hand-named", "1999-01-01")
	for i := range 50 {
		id := NewRunID(base.Add(time.Duration(i) * time.Second))
		write(id, shardFromRunID(id))
	}
	// Past the tracked switch (n > 64): enough distinct ids that a page
	// above it still goes through the heap, each with its own shard, and
	// the newest of them duplicated so the tracked duplicate path runs
	// at that width too. The stamps sit below `newest` (999s), so the
	// page's head stays the copy compared above.
	for i := range 80 {
		id := NewRunID(base.Add(100*time.Second + time.Duration(i)*time.Second))
		write(id, shardFromRunID(id))
	}
	trackedDup := NewRunID(base.Add(500 * time.Second))
	write(trackedDup, "1999-01-01")
	root := filepath.Join(home, "runs")
	all, err := allJournals()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2, 3, 10, 65, 80, len(all)} {
		got, err := newestFirstN(root, n)
		if err != nil {
			t.Fatal(err)
		}
		want := all
		if n < len(want) {
			want = want[:n]
		}
		if len(got) != len(want) {
			t.Fatalf("newestFirstN(%d) listed %d, want %d (%v)", n, len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("newestFirstN(%d)[%d] = %+v, want %+v (allJournals reference)", n, i, got[i], want[i])
			}
		}
	}
	// The duplicate must resolve to the copy in the id's own shard.
	full, err := newestFirstN(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, j := range full {
		if j.id == newest {
			found = true
			if filepath.Base(filepath.Dir(j.path)) != shardFromRunID(newest) {
				t.Fatalf("duplicate %s resolved to %s, want the copy in shard %s", j.id, j.path, shardFromRunID(newest))
			}
		}
	}
	if !found {
		t.Fatalf("duplicate %s missing from newestFirstN(0): %v", newest, full)
	}
}

// BenchmarkNewestFirstN measures the bounded listing Recent(n) takes: the
// newest page of a long history, otherwise answered by sorting every journal.
func BenchmarkNewestFirstN(b *testing.B) {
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
	root := filepath.Join(home, "runs")
	// The probe compares against allJournals, not the ten newest stamps
	// alone: a heap that displaced a kept copy on a tie or spent two
	// slots on one id would still name ten newest stamps here while
	// Recent returned a different page. TestNewestFirstNMatchesAllJournals
	// pins the same equality on duplicate and same-second cases.
	want, err := newestFirstN(root, 10)
	if err != nil || len(want) != 10 {
		b.Fatalf("seeded 1000 journals, listed %d (%v)", len(want), err)
	}
	for i, j := range want {
		if exp := NewRunID(base.Add(time.Duration(999-i) * time.Second)); j.id != exp {
			b.Fatalf("newestFirstN[%d] = %q, want %q", i, j.id, exp)
		}
	}
	if all, err := allJournals(); err != nil || len(all) < len(want) {
		b.Fatalf("allJournals reference listed %d (%v)", len(all), err)
	} else {
		for i := range want {
			if want[i] != all[i] {
				b.Fatalf("newestFirstN[%d] = %+v, allJournals names %+v: the heap kept a different page than the sort it replaces", i, want[i], all[i])
			}
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := newestFirstN(root, 10)
		// Untimed, as in BenchmarkAllJournals: the per-iteration check
		// is the harness's, not the listing's.
		b.StopTimer()
		if err != nil || len(got) != len(want) {
			b.Fatalf("listed %d (%v)", len(got), err)
		}
		for i, j := range got {
			if j.id != want[i].id || j.path != want[i].path {
				b.Fatalf("listing changed at %d: %q %q, want %q %q", i, j.id, j.path, want[i].id, want[i].path)
			}
		}
		b.StartTimer()
	}
}
