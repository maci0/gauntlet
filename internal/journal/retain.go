// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// retain.go: the bound on the run history. A run files a journal and an index
// row, and nothing else in the package ever deletes either, so an install that
// reviews daily keeps a file per run for the life of the machine. Prune is the
// counterpart: it drops the runs past the newest keep, from both copies, so the
// two stay in agreement and the listing never names a run whose journal is gone.

package journal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"github.com/maci0/gauntlet/internal/safefile"
)

// PruneResult is what one Prune did to the history: Moved runs left the listing for
// the quarantine and are still restorable, Evicted runs were unlinked from it
// and are gone from the machine. The two are reported apart because they are
// not the same loss, and only the second one is permanent.
type PruneResult struct {
	Moved   int
	Evicted int
}

// Prune drops the run journals and index rows older than the newest keep, and
// removes any shard directory left empty. It reports what it did to the
// history, so a run can say what the bound cost rather than leaving the
// operator to find out.
//
// A dropped journal is renamed into pruned/, not unlinked, and the quarantine
// is bounded by the same keep, so a run stays recoverable until keep newer
// runs have replaced it. Restore puts one back. Lowering the bound is the one
// way to destroy history the quarantine still held, and the runs that fell
// outside it come back in Evicted.
//
// A keep of zero or less keeps everything and does nothing, so a caller that
// has no configured bound never deletes history by accident.
//
// The walk orders by run id, which embeds a UTC start time, so a run in
// progress usually sorts above every run it can evict. A journal that is still
// open is never evicted whatever its id says, and keeps its index row with it:
// the run holding it open is another gauntlet on the same state tree that
// began earlier and is still working. Moving that journal would file a live
// event stream under pruned/ and leave the row its Close appends naming a file
// that is no longer in the listing, which is a finished run that never lists
// and a Status that reports a disagreement. A run whose clock sits behind the
// run that started after it is the one case the ordering mis-orders, and that
// is the ordering the listing already trusts to mean "latest".
func Prune(keep int) (PruneResult, error) {
	if keep <= 0 {
		return PruneResult{}, nil
	}
	var res PruneResult
	err := withIndexLock(func() error {
		var err error
		res, err = pruneLocked(keep)
		return err
	})
	return res, err
}

// probeJournal reports whether a journal can leave the listing now, which is
// whether nobody has it open for writing. A writer holds a shared lock on the
// stream it appends to (lockWriter in index.go), so an exclusive lock that
// cannot be taken names another process's run in progress. holdsStream covers
// this process's own writers, whose shared lock flock would not report on
// every platform.
//
// An idle journal comes back as the handle holding that exclusive lock, for
// the caller to keep until the move is done: a writer that opened the journal
// after a released probe would append to a file already filed under pruned/.
// A journal that is already gone is idle, with no handle. Every other open
// failure (EACCES, EMFILE) says nothing about a writer and is returned.
func probeJournal(path string) (held *os.File, idle bool, err error) {
	if holdsStream(path) {
		return nil, false, nil
	}
	f, _, err := safefile.OpenRead(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil, false, f.Close()
	}
	return f, true, nil
}

// pruneLocked does the work under the index lock, so a concurrent Close cannot
// append a row between the read that decides what to keep and the write that
// keeps it. The caller holds the lock.
//
// Every failure is kept, not just the first: the count returned is what moved
// and the error is everything that did not, since a journal that could not be
// opened and a journal whose move failed are both runs the operator has to
// hear about.
func pruneLocked(keep int) (PruneResult, error) {
	// A partial walk names fewer copies than the tree holds, so refuse the
	// pass rather than prune over a tree it did not fully read.
	raw, err := walkJournals(runsDir())
	if err != nil {
		return PruneResult{}, fmt.Errorf("cannot walk %s to prune it: %w", runsDir(), err)
	}
	all := sortNewestFirst(raw)
	stale := all[min(keep, len(all)):]
	// The rows are read before anything moves, so an index that cannot be read
	// refuses the pass instead of leaving rows that name moved journals.
	rows, err := readAllIndex()
	if err != nil {
		return PruneResult{}, err
	}
	// The listing holds one entry per run, so the other copies of a stale run
	// are looked up only when the walk met any.
	var copies map[string][]namedJournal
	if len(stale) > 0 && len(raw) > len(all) {
		copies = groupByID(raw)
	}

	var res PruneResult
	var errs []error
	moved := make(map[string]bool, len(stale))
	q := newQuarantiner()
	for _, j := range stale {
		run := []namedJournal{j}
		for _, c := range copies[j.id] {
			if c != j {
				run = append(run, c)
			}
		}
		ok, err := q.moveRun(run)
		errs = append(errs, err)
		if ok {
			res.Moved++
			moved[j.id] = true
		}
	}
	errs = append(errs, q.sync())

	// A row goes when its run moved, when no journal under runs/ backs it (one
	// deleted by hand, or reconstructed by a listing and then pruned), and when
	// a later row names the same run: rows are oldest first, and the last one
	// is the Close row readers prefer. A run that stayed keeps its row, whose
	// Args, ExitCode, and Elapsed no rebuild can restore. The pass runs even
	// when nothing moved, because nothing else retires an orphan row.
	listed := make(map[string]bool, len(all))
	for _, j := range all {
		listed[j.id] = !moved[j.id]
	}
	last := lastRunPos(rows)
	kept := make([]Summary, 0, len(rows))
	for i, s := range rows {
		if listed[s.RunID] && last[s.RunID] == i {
			kept = append(kept, s)
		}
	}
	if len(kept) < len(rows) {
		errs = append(errs, writeIndex(kept))
	}
	// A shard a retained or running run still writes into is not empty, so it
	// stays.
	errs = append(errs, removeEmptyDirs(q.left, runsDir()))
	// The quarantine is bounded by the same keep, so a run stays recoverable
	// until keep newer runs have pushed it out, and the state tree does not
	// grow a second unbounded history beside the one Prune exists to bound.
	evicted, err := trimQuarantine(keep)
	res.Evicted = evicted
	return res, errors.Join(append(errs, err)...)
}

// readAllIndex parses the whole index, oldest first, skipping the lines it
// cannot read. Unlike readIndex it is unbounded, because compacting the index
// is the one operation that has to see all of it: the file it reads is the one
// this package is about to bound, and reading a bounded tail would drop the
// rows in between.
func readAllIndex() ([]Summary, error) {
	var rows []Summary
	err := scanIndex(func(s Summary) bool {
		rows = append(rows, s)
		return true
	})
	if err != nil {
		return nil, err
	}
	cacheIndexSummaries(rows)
	return rows, nil
}

// scanIndexLines opens index.jsonl safely (treating a missing file as empty)
// and streams each non-empty line to visit.
func scanIndexLines(visit func([]byte) bool) error {
	// safefile.OpenRead, not os.Open, for the reason indexNamesRun and summarizeFile
	// use it: a planted FIFO at this path blocks every reader forever, and a
	// planted symlink is followed.
	f, _, err := safefile.OpenRead(indexPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	// indexLines, not a Scanner: a row past indexLineMax is skipped whole
	// rather than ending the scan with token-too-long, which would refuse
	// every later Close, Prune, and Inspect on one corrupt row.
	return indexLines(f, visit)
}

// scanIndex streams the whole index through visit, oldest first. It stops
// when visit returns false; the caller decides what to park, so an audit that
// needs only run ids never materializes every Summary (Dirs, Agents, Args
// slices included) the way readAllIndex does.
func scanIndex(visit func(Summary) bool) error {
	return scanIndexLines(func(line []byte) bool {
		s, ok := decodeSummary(line)
		if !ok {
			return true
		}
		return visit(s)
	})
}

// indexLineMax bounds one index line. A row carries the argv that produced the
// run, so the line grows with the command, but not without limit: a
// multi-megabyte row is a corrupt file, and the walk must skip it rather than
// allocate whatever the file asks for. The writers hold the same bound
// (appendIndexLocked and writeIndex in index.go): a row past it is refused
// there, so no line this build writes can brick the walks above.
const indexLineMax = 4 << 20

// journalLineMax bounds one journal event line, scanned in History
// (history.go) and summarizeFile (index.go). One name keeps the two readers
// from drifting apart: a line one accepts and the other refuses would count
// differently in the listing and the suggester. The writer holds the same
// bound (Write in journal.go): an event past it is turned away and counted,
// so no line this build writes can make every later reader refuse the whole
// run with "token too long".
const journalLineMax = 8 << 20
