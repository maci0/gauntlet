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
	"encoding/json"
	"errors"
	"io/fs"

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
	// index does not name (a crash between the last Flush and Close, or a
	// listing that has not repaired it yet) plus a row whose journal is gone.
	// The index tail repair appends a journal left at the end of the file;
	// a hole behind a later Close is filled for the listing only and never
	// appended (appending it would make it the newest index row and hide
	// the later Close and its Args), and nothing reconstructs a row whose
	// journal is gone, which is why that counts.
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
	journals, err := listJournals()
	if err != nil {
		return Status{}, err
	}
	// Inspect needs only run ids, so it decodes only run_id per line instead
	// of unmarshaling full Summary structs, slices, top-level keys, and counts.
	var namedIDs []string
	if err := scanIndexIDs(func(id string) bool {
		namedIDs = append(namedIDs, id)
		return true
	}); err != nil {
		return Status{}, err
	}
	// A scan parks its ids in the same cache a full read would, so the
	// listing after an Inspect does not rescan for the duplicate check.
	if len(namedIDs) > 0 {
		cacheIndexIDs(namedIDs)
	}
	held, err := listQuarantined()
	if err != nil {
		return Status{}, err
	}

	// One map serves both sides of the disagreement check: a journal id is
	// present, an index id is named. Building both and a third for the
	// orphans paid two allocations and a second walk over the ids the first
	// walk had just inserted, on a report doctor and runs share.
	present := make(map[string]struct{}, len(journals))
	for _, j := range journals {
		present[j.id] = struct{}{}
	}
	var st Status
	orphanCount := 0
	named := make(map[string]struct{}, len(namedIDs))
	for _, id := range namedIDs {
		if _, dup := named[id]; dup {
			continue
		}
		named[id] = struct{}{}
		if _, ok := present[id]; !ok {
			orphanCount++
		}
	}
	st.Disagreed += orphanCount
	for _, j := range journals {
		if _, ok := named[j.id]; !ok {
			st.Disagreed++
		}
	}
	st.Journals, st.Pruned = len(journals), len(held)
	st.Rows = len(named)
	for _, j := range journals {
		if truncated(j.path) {
			st.Truncated++
		}
	}
	for _, q := range held {
		if truncated(q.path) {
			st.Truncated++
		}
	}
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
// One byte is read, at the end, through safefile.OpenRead, whose stat at
// open time is the one used here rather than a second Stat on the descriptor:
// Inspect asks this for every journal in the tree, twice per listing, so the
// extra syscall was paid per journal for a size the open already returned. A
// file that cannot be opened as a regular journal is left to the walk that
// already reported it, rather than counted as a short one.
func truncated(path string) bool {
	f, fi, err := safefile.OpenRead(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if fi.Size() == 0 {
		return false
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], fi.Size()-1); err != nil {
		return false
	}
	return last[0] != '\n'
}

// scanIndexIDs streams only the run_id of every decodable row in index.jsonl,
// oldest first, skipping malformed JSON and empty-id rows without unmarshaling
// full Summary structs, allocating Dirs/Agents/Args slices, scanning for
// top-level keys, or clamping counts.
func scanIndexIDs(visit func(string) bool) error {
	f, _, err := safefile.OpenRead(indexPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	type rowID struct {
		RunID string `json:"run_id"`
	}
	return indexLines(f, func(line []byte) bool {
		var r rowID
		if err := json.Unmarshal(line, &r); err != nil || r.RunID == "" {
			return true
		}
		return visit(r.RunID)
	})
}
