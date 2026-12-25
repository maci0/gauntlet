// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// status.go: what the state tree holds and whether the two copies of the run
// history agree. Inspect itself writes nothing, but a listing calls it
// around a repair (Recent rebuilds a missing index), so a caller must not
// read a Status as a snapshot taken at one instant: `runs` reads again after
// the repair and reports the second read. The report answers "is what
// survived complete", not "can a run list".

package journal

import (
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/maci0/gauntlet/internal/safefile"
)

// Status is the state tree read as a whole: the journals, the index built
// from them, and the pruned journals still recoverable.
type Status struct {
	// Journals is how many event streams are under runs/. It is the
	// irreplaceable count: the index is derived from these files.
	Journals int
	// Rows is how many distinct runs index.jsonl can answer with, whether
	// or not they name a journal still on disk. A second row for one run
	// (a Close retried after a crash, a backup restored over a live tree)
	// is one run held twice, not two rows: Recent dedupes by run id, so a
	// line count would report rows no listing can show and inflate the
	// fallback total pageRuns sizes a page from. Id-less rows do not
	// count: run_id is the primary key, decodeSummary refuses them, and
	// no listing can show one.
	Rows int
	// Disagreed is how many runs the two copies tell apart: a journal the
	// index does not name (a run in progress, or one that died before Close,
	// until a listing that shows it appends its row) plus a row whose journal
	// is gone, which nothing can reconstruct.
	Disagreed int
	// Pruned is how many journals the retention bound moved to pruned/ and
	// can still restore.
	Pruned int
	// Truncated is how many journals, under runs/ or in the quarantine, end
	// without the newline every recorded event ends with: a file cut mid-line
	// by a power cut, or copied while a run was still writing it. Nothing
	// else reports such a file, because the half-line it ends on is not JSON
	// and every reader drops it, so the run replays as a shorter run that
	// looks complete. A restore verified only on the counts above cannot see
	// it; this count is what tells a whole archive from a short one.
	Truncated int
}

// Inspect reads the state tree and reports what it holds. A missing tree is
// zero runs, not an error: an install that has never run has nothing wrong
// with it. A walk error is returned, since a tree that cannot be read is a
// finding in itself.
func Inspect() (Status, error) {
	journals, err := allJournals()
	if err != nil {
		return Status{}, err
	}
	named, err := indexedRuns()
	if err != nil {
		return Status{}, err
	}
	held, err := listQuarantined()
	if err != nil {
		return Status{}, err
	}

	agreed := 0
	for _, j := range journals {
		if named[j.id] {
			agreed++
		}
	}
	st := Status{
		Journals:  len(journals),
		Rows:      len(named),
		Disagreed: len(journals) + len(named) - 2*agreed,
		Pruned:    len(held),
	}
	total := len(journals) + len(held)
	workers := min(runtime.GOMAXPROCS(0), 8, total)
	if workers <= 1 {
		for _, list := range [][]namedJournal{journals, held} {
			for _, j := range list {
				if truncated(j.path()) {
					st.Truncated++
				}
			}
		}
		return st, nil
	}
	var next, truncCount atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= total {
					return
				}
				var j namedJournal
				if idx < len(journals) {
					j = journals[idx]
				} else {
					j = held[idx-len(journals)]
				}
				if truncated(j.path()) {
					truncCount.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	st.Truncated = int(truncCount.Load())
	return st, nil
}

// truncated reports whether the JSONL file at path ends mid-line: its last
// byte is not the newline a recorded event always ends with.
//
// A journal is only ever written whole lines (json.Encoder terminates every
// value it writes), so a file that ends on anything else was cut: a power cut
// part way through a write, a filesystem that lost the tail, or an archive job
// that copied the tree with a run still writing to it. The half-line reads as
// nothing to every reader here, so the run it belongs to lists, replays, and
// summarizes as a complete run that is missing its last events, and a restore
// checked only on how many runs survived cannot tell. An empty file is not
// truncated: it is a run that has not recorded anything yet, or one whose
// events are all still in the write buffer.
//
// A file that cannot be opened as a regular journal is left to the walk that
// already reported it, rather than counted as a short one.
func truncated(path string) bool {
	last, ok := safefile.LastByte(path)
	return ok && last != '\n'
}
