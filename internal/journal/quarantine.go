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

// journalPath is where a run's journal lives while it is in the listing.
//
// A run id names the shard it is filed under, but Open falls back to the run's
// own start date for an id that names none, so the derived path is not where
// such a run sits. The tree is asked instead, and the derived path is what a
// run that is not written yet gets.
func journalPath(runID string) string {
	if p, ok, err := locateRun(runID); err == nil && ok {
		return p
	}
	return filepath.Join(runsDir(), shardFromRunID(runID), runID+".jsonl")
}

// quarantine moves one pruned journal out of the listing and into pruned/.
//
// A link plus an unlink of the source, not a copy: it is the same
// filesystem, the listing loses the run at once the second step lands, and
// a crash leaves the journal under one name or both rather than half of
// it. Both directories are synced, since neither the removal nor the
// arrival is recorded anywhere else.
//
// The move is refused when the destination already holds this run's
// journal: replacing it would make the copy that just arrived the one the
// quarantine kept -- possibly the shorter one, possibly a
// stray filed where the id does not name, while a live journal is appended
// to under the stated id. Prune already moves the run's listed copy first
// (allJournals dedupes by id); a second copy that arrives at this path is
// the same run by the id-is-the-key rule, so dropping it loses no run.
//
// Only a regular file there earns that duplicate drop, though. A symlink,
// a FIFO, or a directory planted at the destination is not this run's
// journal, and dropping the listed copy into it would lose the run while
// the planted node stays: the quarantine would hold a link to somewhere
// else and the listing would have lost its only real copy. Anything but a
// regular file is refused and the source stays.
//
// The check and the move are one atomic step, not Lstat then Rename: a
// copy planted at dst between the two would be silently replaced by
// Rename, which does not refuse an existing destination. Link refuses
// EEXIST instead, so the loser falls through to the duplicate handling
// (or the non-regular refusal) with the held copy intact. Link + unlink
// of the source is the same one-inode move Rename made, synced the same
// way; the unlink follows the link, so a crash leaves the journal under
// both names or only the destination, never nowhere.
func quarantine(runID, path string) error {
	dstDirs := make(map[string]struct{}, 1)
	srcDirs := make(map[string]struct{}, 1)
	if err := quarantineDeferred(runID, path, nil, dstDirs, srcDirs); err != nil {
		return err
	}
	for dir := range dstDirs {
		if err := safefile.SyncDir(dir); err != nil {
			return err
		}
	}
	for dir := range srcDirs {
		if err := safefile.SyncDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// quarantineDeferred moves one pruned journal into pruned/ without syncing
// directories immediately, recording each modified destination and source
// directory in syncDstDirs and syncSrcDirs so a batch caller (pruneLocked)
// can sync each unique directory once after the loop. When createdDstDirs is
// non-nil, destination directories already created during the batch skip
// redundant MkdirAllPrivateDurable walks.
func quarantineDeferred(runID, path string, createdDstDirs, syncDstDirs, syncSrcDirs map[string]struct{}) error {
	dst := quarantinePath(runID)
	dstDir := filepath.Dir(dst)
	if createdDstDirs == nil {
		if err := gauntlethome.MkdirAllPrivateDurable(dstDir); err != nil {
			return err
		}
	} else if _, ok := createdDstDirs[dstDir]; !ok {
		if err := gauntlethome.MkdirAllPrivateDurable(dstDir); err != nil {
			return err
		}
		createdDstDirs[dstDir] = struct{}{}
	}
	if fi, err := os.Lstat(dst); err == nil {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("quarantine destination %s is not a regular file", dst)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		syncSrcDirs[filepath.Dir(path)] = struct{}{}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Link(path, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			// Planted between the check and the link: judge it by the
			// same rule the check above applied.
			fi, lerr := os.Lstat(dst)
			if lerr != nil {
				return err
			}
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("quarantine destination %s is not a regular file", dst)
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			syncSrcDirs[filepath.Dir(path)] = struct{}{}
			return nil
		}
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	syncDstDirs[dstDir] = struct{}{}
	syncSrcDirs[filepath.Dir(path)] = struct{}{}
	return nil
}

// removeQuarantineDuplicate unlinks a second copy of a run the quarantine
// already holds, and syncs its directory so the removal is durable. The
// caller holds the index lock (Prune), so no Close can append a row for a
// journal this copy's removal would orphan mid-pass.
func removeQuarantineDuplicate(path string) error {
	if err := os.Remove(path); err != nil {
		return err
	}
	return safefile.SyncDir(filepath.Dir(path))
}

// copiesByID groups every journal file under root by run id, in walk order
// (top of root, then shards in ReadDir order). Callers with many ids to look
// up walk once here rather than re-walking the tree per id: a prune that
// evicts past the window paid a full tree read per run. A partial walk
// returns the batch it read beside the error: acting on it as though it were
// the whole tree drops copies the walk never reached (a prune unlinks them
// as strays, a restore leaves one behind), so callers must refuse on error.
func copiesByID(root string) (map[string][]namedJournal, error) {
	all, err := walkShards(root, journalsInDir)
	byID := make(map[string][]namedJournal, len(all))
	for _, j := range all {
		byID[j.id] = append(byID[j.id], j)
	}
	return byID, err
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
	// One walk serves the listing and the duplicate grouping alike:
	// listQuarantined then copiesByID re-read the whole pruned/ tree
	// (every shard's ReadDir plus a stat per entry) a second time to
	// recover copies the listing had already dropped. sortNewestFirst
	// dedupes in place over its own backing, so all still holds every
	// copy for the grouping below.
	all, err := walkShards(prunedDir(), journalsInDir)
	if err != nil {
		return 0, err
	}
	held := sortNewestFirst(all)
	if len(held) <= keep {
		return 0, nil
	}
	// Every copy of an evicted run goes: held dedupes by id, so
	// unlinking only the listed copy would leave its duplicates behind,
	// past every keep, and the next trim would count the run as held again.
	byID := make(map[string][]namedJournal, len(all))
	for _, j := range all {
		byID[j.id] = append(byID[j.id], j)
	}
	touched := make(map[string]struct{}, 4)
	evicted := 0
	for _, q := range slices.Backward(held[keep:]) {
		copies := byID[q.id]
		if len(copies) == 0 {
			copies = []namedJournal{q}
		}
		removed := false
		for _, copy := range copies {
			// A file already gone was destroyed by something else, and the
			// caller warns about permanent loss, so it does not enter the
			// count. It does enter touched's sync: an evicted run stays
			// evicted only where the removal is recorded.
			if err := os.Remove(copy.path); err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return evicted, err
			}
			removed = true
			touched[filepath.Dir(copy.path)] = struct{}{}
		}
		if removed {
			evicted++
		}
	}
	// One sync per directory that lost a copy, after every unlink: syncing
	// per file repeats the same directory sync for each run a shard held.
	for _, dir := range slices.Sorted(maps.Keys(touched)) {
		if err := safefile.SyncDir(dir); err != nil {
			return evicted, err
		}
	}
	return evicted, removeEmptyDirs(touched, prunedDir())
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
	// pruned/ itself is walked as well as its shards, by walkShards: a
	// journal whose run id names no shard, which a hand-named run or a
	// rearranged tree produces, is filed at the top of the directory, and a
	// quarantine that could not see it would leave it there past every keep,
	// which is the unbounded history Prune exists to stop, and would tell a
	// user after a prune that a run they can still restore is not
	// quarantined.
	//
	// An id is held once however many files carry it, the rule allJournals
	// applies to runs/ and for the same reason: the keep window trims by
	// position, so a second copy spends a slot and can push a real
	// quarantined run out, and a user is told about a run they can restore
	// once. sortNewestFirst applies both rules.
	out, err := walkShards(prunedDir(), journalsInDir)
	if err != nil {
		return nil, err
	}
	return sortNewestFirst(out), nil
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
		dst := journalPath(runID)
		if err := gauntlethome.MkdirAllPrivateDurable(filepath.Dir(dst)); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		if err := safefile.SyncDir(filepath.Dir(dst)); err != nil {
			return err
		}
		if err := safefile.SyncDir(filepath.Dir(src)); err != nil {
			return err
		}
		emptied := map[string]struct{}{filepath.Dir(src): {}}
		for _, c := range copies {
			if c.path == src {
				continue
			}
			if err := removeQuarantineDuplicate(c.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			emptied[filepath.Dir(c.path)] = struct{}{}
		}
		// The move is what empties the shard it came out of, so the directory
		// goes with it, the way the prune's own move does. Left behind, one
		// empty directory per restore is the unbounded growth the quarantine
		// bound exists to stop, and no later trim can remove it: trim removes
		// only directories it emptied itself, and this shard held no file
		// for it to unlink.
		if err := removeEmptyDirs(emptied, prunedDir()); err != nil {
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

// removeEmptyDirs deletes the directories a set of removals emptied, and
// syncs the parent of each one that goes, since a directory stays until its
// parent records the removal. root is the tree whose own removal is the end of
// the walk rather than something to sync the parent of: it is recreated on
// demand, so syncing a parent that still holds it would sync a directory that
// is no longer there.
func removeEmptyDirs(touched map[string]struct{}, root string) error {
	emptied, removedRoot := false, false
	// Sorted so two runs of the same prune over the same tree remove dirs
	// in the same order and report the same errors.
	for _, dir := range slices.Sorted(maps.Keys(touched)) {
		switch err := os.Remove(dir); {
		case err == nil:
			emptied = true
			removedRoot = removedRoot || dir == root
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, syscall.ENOTEMPTY), errors.Is(err, syscall.EEXIST):
		default:
			return err
		}
	}
	if !emptied || removedRoot {
		// The root is the tree the bound applies to, and it is recreated on
		// demand, so there is no parent here whose sync records its removal.
		return nil
	}
	return safefile.SyncDir(root)
}
