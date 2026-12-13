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
	"maps"
	"os"
	"path/filepath"
	"slices"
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

// journalIdle reports whether a journal can be moved out of the listing now,
// which is the same question as whether anyone still has it open for writing.
// A writer holds a shared lock on the stream it appends to (lockWriter in
// index.go), so an exclusive lock that cannot be taken names another
// process's run in progress. holdsStream covers this process's own writers,
// whose shared lock flock would not report on every platform.
//
// A journal that cannot be opened is not evidence of anything except a
// failure to open it. A run another gauntlet is appending to is exactly what
// an EACCES or an exhausted descriptor table looks like here, and moving it
// out from under that writer costs a run. Only a journal that is already gone
// is idle, because then there is nothing left to disturb; every other open
// failure keeps the journal and is reported.
// probeJournal is journalIdle's probe with the lock kept: it returns the
// handle still holding the exclusive lock when the journal is idle, so
// pruneLocked can move the file while holding it. Probing, closing, and
// then moving is check-then-act across processes: a writer that opens the
// journal in the window between the probe's close and quarantine's
// link/unlink takes its shared lock on the inode prune is about to move,
// and its appends land under pruned/ while the run reads as gone from the
// listing. Holding the exclusive lock through the move closes that window
// for the listed copy and every stray alike.
type probeHeld struct {
	f    *os.File
	idle bool
}

func probeJournal(path string) (probeHeld, error) {
	if holdsStream(path) {
		return probeHeld{}, nil
	}
	f, _, err := safefile.OpenRead(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return probeHeld{idle: true}, nil
		}
		return probeHeld{}, err
	}
	held := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
	if !held {
		if cerr := f.Close(); cerr != nil {
			return probeHeld{}, fmt.Errorf("cannot release %s after checking it: %w", path, cerr)
		}
		return probeHeld{}, nil
	}
	return probeHeld{f: f, idle: true}, nil
}

func (h probeHeld) close() error {
	if h.f == nil {
		return nil
	}
	// The close releases the lock this probe took. A close that fails
	// leaves the answer untrustworthy: the probe cannot say the journal was
	// idle and then fail to put it back, and treating that as idle is how a
	// live run's journal gets moved out from under its writer.
	if err := h.f.Close(); err != nil {
		return fmt.Errorf("cannot release journal after checking it: %w", err)
	}
	return nil
}

func journalIdle(path string) (bool, error) {
	h, err := probeJournal(path)
	if err != nil {
		return false, err
	}
	if cerr := h.close(); cerr != nil {
		return false, cerr
	}
	return h.idle, nil
}

// pruneLocked does the work under the index lock, so a concurrent Close cannot
// append a row between the read that decides what to keep and the write that
// keeps it. The caller holds the lock.
func pruneLocked(keep int) (PruneResult, error) {
	// One walk serves both the newest-first keep window and the stray lookup
	// below: a partial walk names fewer copies than the tree holds, so refuse
	// the pass rather than prune over a tree it did not fully read.
	raw, walkErr := walkShards(runsDir(), journalsInDir)
	if walkErr != nil {
		return PruneResult{}, fmt.Errorf("cannot walk %s to prune it: %w", runsDir(), walkErr)
	}
	all := sortNewestFirst(raw)
	// all is newest first, so everything past the window is the tail.
	// A history already inside the bound moves no journal, but it still
	// compacts the index below: recoverIndexFrom appends a reconstructed row
	// for a run that died before Close, and nothing else drops a row whose
	// journal is gone. Without the rewrite such a row outlives its journal
	// forever (Inspect counts it, no listing can show it, and Recent never
	// drops it), and a hand-written id-less row is copied forward by every
	// later rewrite that happens to occur.
	var stale []namedJournal
	if keep < len(all) {
		stale = all[keep:]
	}
	// A run another gauntlet still has open is not stale, whatever the keep
	// window says: it is not movable, so it moves nothing and keeps its row
	// with its journal below.
	//
	// Every failure the probe meets is kept, not just the first, so the count
	// returned below is what moved and the error is everything that did not:
	// a journal kept because it could not be opened, and a journal kept
	// because the move failed, are both a run the operator has to hear about.
	var errs []error
	note := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	// holds keeps the probe's exclusive lock on every copy prune decides
	// to move, released only after that copy's move below: releasing it
	// at probe time is what let a writer opening the journal in between
	// be moved out from under its own appends (see probeJournal). The
	// deferred release covers the early returns between probing and
	// moving; the move loop releases each copy as it goes.
	holds := map[string]probeHeld{}
	releaseHold := func(path string) {
		if h, ok := holds[path]; ok {
			delete(holds, path)
			if err := h.close(); err != nil {
				note(err)
			}
		}
	}
	defer func() {
		for path := range holds {
			releaseHold(path)
		}
	}()
	movable := make([]namedJournal, 0, len(stale))
	for _, j := range stale {
		h, err := probeJournal(j.path)
		if err != nil {
			note(fmt.Errorf("cannot tell whether %s is in use: %w", j.id, err))
			continue
		}
		if !h.idle {
			continue
		}
		holds[j.path] = h
		movable = append(movable, j)
	}

	// Build straysByID only when journals are actually moving and raw held
	// duplicate copies (len(raw) > len(all)): when nothing moves or every id
	// appeared once, no stray exists to probe or unlink.
	var straysByID map[string][]namedJournal
	if len(movable) > 0 && len(raw) > len(all) {
		straysByID = make(map[string][]namedJournal, len(raw))
		for _, j := range raw {
			straysByID[j.id] = append(straysByID[j.id], j)
		}
	}
	releaseRun := func(j namedJournal) {
		releaseHold(j.path)
		for _, stray := range straysByID[j.id] {
			releaseHold(stray.path)
		}
	}
	// A run is movable only when every copy of it is idle: a still-open
	// stray would be unlinked below while its writer appends to the
	// unlinked inode, losing the tail of that run's stream with no error
	// anywhere. One open copy keeps the whole run: its listed copy, its
	// strays, and its index row all stay, the same answer the listed-copy
	// probe already gives for the copy it names.
	if len(movable) > 0 && len(straysByID) > 0 {
		kept := movable[:0]
		for _, j := range movable {
			busy := false
			for _, stray := range straysByID[j.id] {
				if stray.path == j.path {
					continue
				}
				h, err := probeJournal(stray.path)
				if err != nil {
					note(fmt.Errorf("cannot tell whether %s is in use: %w", j.id, err))
					busy = true
					break
				}
				if !h.idle {
					busy = true
					break
				}
				// Held through the unlink below, like the listed copy:
				// a stray probed idle and released here could be
				// reopened by its writer before prune unlinks it.
				holds[stray.path] = h
			}
			if !busy {
				kept = append(kept, j)
			} else {
				releaseRun(j)
			}
		}
		movable = kept
	}
	// Re-ask the in-process question at move time: flock cannot report
	// this process's own writers on every platform (macOS converts the
	// probe's lock over its own shared lock), so a stream this process
	// opened after probing — or one whose probe raced its open — must
	// still keep its whole run. The holds for a run this drops are
	// released with the rest.
	if len(movable) > 0 {
		kept := movable[:0]
		for _, j := range movable {
			busy := holdsStream(j.path)
			if !busy {
				for _, stray := range straysByID[j.id] {
					if holdsStream(stray.path) {
						busy = true
						break
					}
				}
			}
			if !busy {
				kept = append(kept, j)
			} else {
				releaseRun(j)
			}
		}
		movable = kept
	}

	// The index rows are read now, before anything moves, and rewritten
	// after: a row naming a journal that has left runs/ would outlive the
	// file it points at. Reading first keeps the compaction from failing on
	// a read after the moves, but only runs that actually moved lose their
	// row below: a journal whose rename failed is still listed, and dropping
	// its row here would lose the Close-only fields (Args, ExitCode,
	// Elapsed) that no rebuild from the journal can restore.
	rows, err := readAllIndex()
	if err != nil {
		return PruneResult{}, err
	}
	movedIDs := make(map[string]struct{}, len(movable))

	touched := make(map[string]struct{}, 4)
	createdDstDirs := make(map[string]struct{}, 4)
	syncDstDirs := make(map[string]struct{}, 4)
	syncSrcDirs := make(map[string]struct{}, 4)
	res := PruneResult{}
	for _, j := range movable {
		// Held until this run's copies have moved: the exclusive lock
		// is what keeps a writer opening the journal here from being
		// moved out from under its own appends.
		// The journal is renamed into pruned/ rather than unlinked, so a
		// keep the user got wrong is a move and not a loss. A journal that
		// is already gone is the outcome the rename wanted, so it is not
		// an error; anything else leaves the run where it was and is
		// reported with the rest.
		if err := quarantineDeferred(j.id, j.path, createdDstDirs, syncDstDirs, syncSrcDirs); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				note(err)
			}
			releaseRun(j)
			continue
		}
		res.Moved++
		movedIDs[j.id] = struct{}{}
		touched[filepath.Dir(j.path)] = struct{}{}
		// Every other copy of the same run under runs/ goes too:
		// allJournals dedupes by id, so the listed copy is the only one
		// quarantine saw, and a stray copy would stay in the listing tree
		// past the bound, resurrecting the run at the next listing.
		// quarantineDeferred already refused to clobber an existing copy, so a
		// stray is dropped, never renamed over the kept one.
		for _, stray := range straysByID[j.id] {
			if stray.path == j.path {
				continue
			}
			// Unlinked here and synced once per directory after the loop:
			// syncing per stray repeats the same directory sync for every
			// copy a shard holds.
			if err := os.Remove(stray.path); err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					note(err)
				}
				continue
			}
			touched[filepath.Dir(stray.path)] = struct{}{}
			syncSrcDirs[filepath.Dir(stray.path)] = struct{}{}
		}
		releaseRun(j)
	}
	// Sync every destination shard first (durably recording the new links in
	// pruned/) and then every source shard (durably recording the unlinks from
	// runs/), once per unique directory before rewriting the index or removing
	// emptied shards.
	for _, dir := range slices.Sorted(maps.Keys(syncDstDirs)) {
		if err := safefile.SyncDir(dir); err != nil {
			note(err)
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(syncSrcDirs)) {
		if err := safefile.SyncDir(dir); err != nil {
			note(err)
		}
	}
	// Drop the index rows of the runs that actually moved, now that their
	// journals have left runs/: a row that outlived the file it points at
	// would be an orphan, counted as a disagreement. A run whose rename
	// failed above keeps its row, so its Close-only fields survive.
	//
	// The same rewrite drops every row naming no journal still under runs/:
	// a journal deleted by hand, or reconstructed into the index by a
	// listing and then pruned, leaves its row behind, and nothing else
	// retires it. The check is against `all`, the walk taken under this
	// lock before anything moved, so a run that failed to move still counts
	// as present by its file. A retained run the walk could not read still
	// appears in `all` (the walk reports the failure beside the list), so
	// its row survives with it.
	present := make(map[string]struct{}, len(all))
	for _, j := range all {
		present[j.id] = struct{}{}
	}
	kept := rows[:0:0]
	changed := false
	// rows is oldest-first (readAllIndex), so the last row for an id is
	// the Close row readers prefer; pre-mark every id's last position
	// and drop each earlier twin as the walk reaches it.
	lastPos := make(map[string]int, len(rows))
	for i, s := range rows {
		if s.RunID != "" {
			lastPos[s.RunID] = i
		}
	}
	for pos, s := range rows {
		// A row with no run id cannot be matched to a journal and no
		// listing shows it (Recent dedupes them past the exit, and
		// summariesFor only emits rows for wanted journals), so a
		// rewrite that kept it would copy garbage forward forever:
		// every prune that rewrites is a place it can go.
		if s.RunID == "" {
			changed = true
			continue
		}
		if _, moved := movedIDs[s.RunID]; moved {
			changed = true
			continue
		}
		if _, ok := present[s.RunID]; !ok {
			changed = true
			continue
		}
		// One run, one row: a duplicate left by a torn append or a
		// hand edit must not be copied forward by every prune.
		if lastPos[s.RunID] != pos {
			changed = true
			continue
		}
		kept = append(kept, s)
	}
	if changed {
		if err := writeIndex(kept); err != nil {
			note(err)
		}
	}
	// Moving the journals is what empties a shard, and os.Remove on a
	// directory succeeds only when nothing is left in it, so a shard a
	// retained run or a running one still writes into is left where it is
	// rather than named for deletion. A run filed straight into runs/ (an id
	// naming no shard) makes the root itself the emptied directory; the shared
	// helper stops there rather than syncing a parent that still holds it.
	note(removeEmptyDirs(touched, runsDir()))
	// The quarantine is bounded by the same keep, so a run stays recoverable
	// until keep newer runs have pushed it out, and the state tree does not
	// grow a second unbounded history beside the one Prune exists to bound.
	// What falls outside it is unlinked, so the count is carried out with the
	// rest: an evicted journal is the one run no rename put aside.
	evicted, err := trimQuarantine(keep)
	res.Evicted = evicted
	if err != nil {
		note(err)
	}
	if len(errs) > 0 {
		// The runs that did move are gone from runs/ whatever else failed,
		// so the count is what moved and the error is what did not.
		return res, errors.Join(errs...)
	}
	// Every movable run is out of runs/ on the way out of here: a journal that
	// was already gone is the outcome the rename wanted, and one whose rename
	// failed is an error the caller already gets. A run left behind for still
	// being written is not a removal and is not counted as one.
	return res, nil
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

// scanIndex streams the whole index through visit, oldest first. It stops
// when visit returns false; the caller decides what to park, so an audit that
// needs only run ids never materializes every Summary (Dirs, Agents, Args
// slices included) the way readAllIndex does.
func scanIndex(visit func(Summary) bool) error {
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
	return indexLines(f, func(line []byte) bool {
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
