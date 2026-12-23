// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// quarantine.go: what a prune puts aside instead of unlinking. Prune is the
// only path in the package that deletes a run, and it fires unattended at the
// end of every run: one mistyped --keep-runs and a year of history is gone
// with nothing to restore from. So a pruned journal is renamed into pruned/
// and the quarantine is bounded by the same keep, which gives a pruned run
// the same lifetime in runs terms as a retained one has until the next prune
// pushes it out. Restoring is a rename back to where the run's id files it,
// the shard it names or the top of runs/, and the index row is rewritten from
// the journal right there rather than left to the next listing.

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

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/safefile"
)

// prunedDir holds the journals a prune took out of runs/. The name says what
// the files are: pruned, still readable, one shard per day like runs/.
func prunedDir() string { return filepath.Join(Home(), "pruned") }

// quarantinePath is where the journal of runID waits after a prune.
func quarantinePath(runID string) string {
	return filepath.Join(prunedDir(), shardFromRunID(runID), runID+".jsonl")
}

// quarantiner moves a batch of runs from runs/ into pruned/. It collects the
// directories the moves change, so sync records each one once.
type quarantiner struct {
	made    map[string]bool // shards of pruned/ created or found by this batch
	arrived map[string]bool // directories that gained a journal
	left    map[string]bool // directories that lost one
}

func newQuarantiner() *quarantiner {
	return &quarantiner{made: map[string]bool{}, arrived: map[string]bool{}, left: map[string]bool{}}
}

// sync records the arrivals before the departures, so no crash can keep a
// removal whose journal never arrived.
func (q *quarantiner) sync() error {
	return errors.Join(syncDirs(q.arrived), syncDirs(q.left))
}

// moveRun moves the first of one run's copies into pruned/ and unlinks the
// others, which are the same run by the one-entry-per-id rule.
//
// Every copy is held under an exclusive lock from its probe to the last
// unlink, and one open copy keeps the whole run: its writer would otherwise
// append to a journal filed under pruned/, or to an unlinked one. The locks
// are released before the next run is probed, so a prune holds a few
// descriptors however many runs it moves.
func (q *quarantiner) moveRun(copies []namedJournal) (moved bool, err error) {
	var held []*os.File
	defer func() {
		for _, f := range held {
			err = errors.Join(err, f.Close())
		}
	}()
	for _, c := range copies {
		f, idle, err := probeJournal(c.path)
		if err != nil {
			return false, fmt.Errorf("cannot tell whether %s is in use: %w", c.id, err)
		}
		if !idle {
			return false, nil
		}
		if f != nil {
			held = append(held, f)
		}
	}
	// Asked again now that every probe has answered: on macOS a probe's lock
	// replaces this process's own shared lock, so a stream opened here since
	// its probe is known only by name.
	for _, c := range copies {
		if holdsStream(c.path) {
			return false, nil
		}
	}
	if err := q.move(copies[0].id, copies[0].path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil // already gone, which is what the move wanted
		}
		return false, err
	}
	for _, c := range copies[1:] {
		switch rerr := os.Remove(c.path); {
		case rerr == nil:
			q.left[filepath.Dir(c.path)] = true
		case !errors.Is(rerr, fs.ErrNotExist):
			err = errors.Join(err, rerr)
		}
	}
	return true, err
}

// move files one journal under pruned/ by a link and an unlink, so the listing
// loses the run at once and a crash leaves the journal under one name or both,
// never neither. Link refuses an existing destination, where Rename would
// replace it.
//
// A regular file already at the destination is this run by the id-is-the-key
// rule, so the arriving copy is dropped and the held one stays. Anything else
// there (a symlink, a FIFO, a directory) is not this run's journal, and
// dropping the listed copy for it would lose the run, so it is refused.
func (q *quarantiner) move(runID, path string) error {
	dst := quarantinePath(runID)
	dstDir := filepath.Dir(dst)
	if !q.made[dstDir] {
		if err := gauntlethome.MkdirAllPrivateDurable(dstDir); err != nil {
			return err
		}
		q.made[dstDir] = true
	}
	switch err := os.Link(path, dst); {
	case err == nil:
		q.arrived[dstDir] = true
	case errors.Is(err, fs.ErrExist):
		fi, err := os.Lstat(dst)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("quarantine destination %s is not a regular file", dst)
		}
	default:
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	q.left[filepath.Dir(path)] = true
	return nil
}

// syncDirs syncs every directory in dirs, in sorted order so two runs over the
// same tree report the same errors.
func syncDirs(dirs map[string]bool) error {
	var errs []error
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		errs = append(errs, safefile.SyncDir(dir))
	}
	return errors.Join(errs...)
}

// groupByID groups journals by run id in walk order.
func groupByID(all []namedJournal) map[string][]namedJournal {
	byID := make(map[string][]namedJournal, len(all))
	for _, j := range all {
		byID[j.id] = append(byID[j.id], j)
	}
	return byID
}

// copiesByID groups every journal file under root by run id, in walk order
// (top of root, then shards in ReadDir order). Callers with many ids to look
// up walk once here rather than re-walking the tree per id: a prune that
// evicts past the window paid a full tree read per run. A partial walk
// returns the batch it read beside the error: acting on it as though it were
// the whole tree drops copies the walk never reached (a prune unlinks them
// as strays, a restore leaves one behind), so callers must refuse on error.
func copiesByID(root string) (map[string][]namedJournal, error) {
	all, err := walkJournals(root)
	return groupByID(all), err
}

func quarantineCopies(runID string) ([]namedJournal, error) {
	byID, err := copiesByID(prunedDir())
	if err != nil {
		return nil, err
	}
	return byID[runID], nil
}

// trimQuarantine deletes the quarantines a keep no longer covers, oldest
// first, so the directory is bounded by the same number the listing is. The
// caller holds the index lock. It returns how many runs it unlinked, which is
// the only count of history the tree deleted outright: unlike a run moved
// into the quarantine, an evicted one is gone from the machine. A run held
// as several copies counts once, the one-entry-per-id rule the listing and
// the keep window apply, so duplicate copies never inflate the loss.
//
// After the unlinks, each directory that lost a copy is synced once, so an
// evicted run stays evicted: a removal the filesystem has not recorded comes
// back after a power cut, and a run the bound was supposed to drop reappearing
// in the quarantine is a bound that does not hold.
func trimQuarantine(keep int) (int, error) {
	if keep < 0 {
		keep = 0 // a negative keep covers nothing: evict all, never slice held[keep:]
	}
	all, err := walkJournals(prunedDir())
	if err != nil {
		return 0, err
	}
	held := sortNewestFirst(all)
	if len(held) <= keep {
		return 0, nil
	}
	// held has one entry per run; every copy of an evicted run goes, or the
	// next trim would count the run as held again.
	byID := groupByID(all)
	left := map[string]bool{}
	evicted := 0
	var errs []error
	for _, q := range slices.Backward(held[keep:]) {
		removed := false
		for _, c := range byID[q.id] {
			// A file already gone was destroyed by something else, so it is
			// not counted as this trim's loss. One that will not go is
			// reported and passed over, so it cannot keep the bound from
			// holding for every other run.
			if err := os.Remove(c.path); err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					errs = append(errs, err)
				}
				continue
			}
			removed = true
			left[filepath.Dir(c.path)] = true
		}
		if removed {
			evicted++
		}
	}
	return evicted, errors.Join(append(errs, syncDirs(left), removeEmptyDirs(left, prunedDir()))...)
}

// Quarantined reports the runs a prune has put aside and can still be
// recovered, newest first. It is what a user is told after a prune, and what
// a restore checks before moving a journal back.
func Quarantined() ([]string, error) {
	held, err := listQuarantined()
	if err != nil {
		return nil, err
	}
	out := make([]string, len(held))
	for i, q := range held {
		out[i] = q.id
	}
	return out, nil
}

// Pruned reports whether runID's journal is waiting in pruned/, which is what
// makes it restorable. It is the one question a caller that found no journal
// under runs/ has left: the run is either recoverable or it never happened, and
// the two want different sentences.
func Pruned(runID string) bool {
	if !ValidRunID(runID) {
		return false
	}
	if _, err := os.Lstat(quarantinePath(runID)); err == nil {
		return true
	}
	copies, err := quarantineCopies(runID)
	return err == nil && len(copies) > 0
}

// listQuarantined walks pruned/ newest first, by the same run id ordering and
// the same one-entry-per-id rule listJournals uses, so a restore names runs in
// the order they happened.
//
// pruned/ itself is walked as well as its shards: a journal whose run id names
// no shard, which a hand-named run or a rearranged tree produces, is filed at
// the top of the directory, and a quarantine that could not see it would leave
// it there past every keep, which is the unbounded history Prune exists to
// stop, and would tell a user after a prune that a run they can still restore
// is not quarantined.
func listQuarantined() ([]namedJournal, error) {
	// An id is held once however many files carry it, the rule allJournals
	// applies to runs/ and for the same reason: the keep window trims by
	// position, so a second copy spends a slot and can push a real
	// quarantined run out, and a user is told about a run they can restore
	// once. allJournalsIn walks pruned/ and its shards and applies both rules.
	return allJournalsIn(prunedDir())
}

// The two ways a restore has nothing to move. ErrNotPruned is an argument
// the caller got wrong: a restore that silently did nothing is how a lost
// run stays lost. ErrAlreadyListed is the same run sitting in both trees at
// once, which a restore must not resolve by guessing which copy is current.
var (
	ErrNotPruned     = errors.New("run is not in the quarantine")
	ErrAlreadyListed = errors.New("run is already in the listing")
)

// Restore moves a quarantined journal back under runs/, where the next
// listing rebuilds its index row from the journal itself. A run that is not
// quarantined is an error.
//
// Restore converges: a second Restore of a run the first one already put
// back succeeds without moving anything, so a retry after a lost response
// (or a double-click scripted over the CLI) ends where one call ends. The
// lookup is the same one Open follows rather than a stat of the derived
// path, so a run whose journal sits in a shard its id does not name is still
// found: restoring it would put a second file under the same run id, and
// the listing would show the run twice. A run sitting in both trees is the
// exception: which copy is current is not knowable here, so it stays an
// error rather than succeeding over a duplicate only a human can resolve.
func Restore(runID string) error {
	if !ValidRunID(runID) {
		return fmt.Errorf("%w: %q", ErrInvalidRunID, runID)
	}
	return withIndexLock(func() error {
		_, listed, err := locateRun(runID)
		if err != nil {
			return err
		}
		// Every copy of the run: the one in the shard its id names is the
		// preferred copy, a stray in another shard is the same run. Restore
		// the preferred one and unlink the rest, else the strays stay
		// behind to be counted, trimmed, or restored a second time under
		// an id the listing now holds.
		copies, err := quarantineCopies(runID)
		if err != nil {
			return err
		}
		if listed && len(copies) == 0 {
			return nil // a repeat of a restore that already landed
		}
		if listed {
			return fmt.Errorf("%w: %s", ErrAlreadyListed, runID)
		}
		if len(copies) == 0 {
			return fmt.Errorf("%w: %s under %s", ErrNotPruned, runID, prunedDir())
		}
		src := copies[0].path
		for _, c := range copies {
			if c.path == quarantinePath(runID) {
				src = c.path
				break
			}
		}
		dst := filepath.Join(runsDir(), shardFromRunID(runID), runID+".jsonl")
		if err := gauntlethome.MkdirAllPrivateDurable(filepath.Dir(dst)); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		// The arrival is recorded before any other copy is unlinked.
		if err := safefile.SyncDir(filepath.Dir(dst)); err != nil {
			return err
		}
		left := map[string]bool{filepath.Dir(src): true}
		var errs []error
		for _, c := range copies {
			if c.path == src {
				continue
			}
			if err := os.Remove(c.path); err == nil {
				left[filepath.Dir(c.path)] = true
			} else if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		// The shards the copies left go with them when nothing else is in
		// them: a trim removes only the directories it emptied itself.
		if err := errors.Join(append(errs, syncDirs(left), removeEmptyDirs(left, prunedDir()))...); err != nil {
			return err
		}
		// A row left over from before the prune would be reconstructed from
		// the journal on the next listing anyway, but writing it here makes
		// the restore visible to a reader that has the index cached.
		s, err := summarizeFile(runID, dst)
		if err != nil {
			return fmt.Errorf("cannot read the restored journal %s: %w", runID, err)
		}
		return appendIndexLocked(s)
	})
}

// removeEmptyDirs deletes the directories a set of removals emptied, then syncs
// root, whose entries they were: a directory stays until its parent records the
// removal. root itself may be one of them, for a journal filed at the top of
// the tree; it is recreated on demand, so nothing records its removal.
func removeEmptyDirs(dirs map[string]bool, root string) error {
	emptied := false
	var errs []error
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		switch err := os.Remove(dir); {
		case err == nil:
			emptied = emptied || dir != root
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTEMPTY), errors.Is(err, syscall.EEXIST):
		default:
			errs = append(errs, err)
		}
	}
	if emptied {
		errs = append(errs, safefile.SyncDir(root))
	}
	return errors.Join(errs...)
}
