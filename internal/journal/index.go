// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// index.jsonl: one summary line per finished run, and the recovery that keeps
// it honest. The journals under runs/ are the source of truth; a missing or
// stale index is rebuilt from them, so a process that flushed its events and
// died before Close still lists.

package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/safefile"
)

func indexPath() string { return filepath.Join(Home(), "index.jsonl") }

// runsDir holds the dated shards under which every run journal is filed.
func runsDir() string { return filepath.Join(Home(), "runs") }

func indexLockPath() string { return filepath.Join(Home(), ".index.lock") }

// indexLockWait bounds how long a mutation waits for the cross-process index
// lock. The holder walks the whole journal tree on a rebuild or a prune, so on
// a long history or a network home the wait is not instant. It is bounded
// anyway: an unbounded LOCK_EX parks `gauntlet runs`, `gauntlet show`, and
// the exit-time Prune behind a peer that may never release it, and a wait that
// ends is reportable where a hang is not.
const indexLockWait = 30 * time.Second

// indexLockPoll is how often a blocked acquisition retries the lock.
const indexLockPoll = 50 * time.Millisecond

// lockIndex takes the cross-process index lock, giving up after wait.
// LOCK_EX alone would block forever, so LOCK_NB is retried until the deadline
// and the failure names the holder's lock file.
//
// The bound is an elapsed duration, not a wall-clock deadline: a clock with
// no monotonic reading (an injected one) is measured by accumulating the
// sleeps it asked for, and the default time.Now carries one, so an NTP step
// during the wait can neither extend it without bound (step back) nor cut a
// reachable lock short (step forward).
//
// now and sleep are the wait loop's clock and pause, nil meaning time.Now and
// time.Sleep. They are the two reads that decide when a contended lock gives
// up, so a caller that owns a clock supplies both and the bound is reached on
// that clock instead of on however long the retries happened to take.
func lockIndex(fd int, wait time.Duration, now func() time.Time, sleep func(time.Duration)) error {
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	start := now()
	var waited, slept time.Duration
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		// Bound the wait by the larger of the clock's elapsed reading and
		// the sleeps spent: the reading alone is reset by a step back and
		// then forward again (a 20s step back would let a 30s bound wait
		// 50s), and the sleeps alone never advance when the injected
		// clock jumps past the deadline. Sleeps accumulate on every
		// failed try, so neither reading can discard the other.
		waited = slept
		if elapsed := now().Sub(start); elapsed > waited {
			waited = elapsed
		}
		if waited >= wait {
			return fmt.Errorf("index lock %s is held by another gauntlet: %w",
				indexLockPath(), err)
		}
		sleep(indexLockPoll)
		slept += indexLockPoll
	}
}

// lockWriter marks an open journal as still being written, for as long as the
// handle lives: the kernel drops the lock when the file closes, so nothing has
// to release it.
//
// It is a shared lock, because two handles on one stream are two writers of the
// same run, not two runs: a hot reload's successor appends to the journal its
// predecessor closed. Prune asks the other half of the question with
// journalIdle, which needs an exclusive lock, so one writer never blocks
// another and a prune still sees every one of them.
//
// A filesystem that does not implement flock takes no lock. Prune then moves
// whatever the keep window names, which is what it did before the lock existed,
// so the journal is never lost to a lock this kernel cannot hold.
func lockWriter(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
}

// openStreams is the journal files this process has open for writing, and
// journalIdle consults it because the kernel cannot be asked the question
// portably. The writer's shared lock is per open file description on Linux, so
// the probe's separate descriptor conflicts with it and the run reads as busy;
// on macOS a lock belongs to the process, so the probe converts this process's
// own shared lock to an exclusive one, succeeds, and reports a stream it is
// still appending to as idle for a prune to move aside. Naming the streams
// this process holds answers the question the same way on both.
//
// The count, not a bool: two handles on one stream are two writers of the
// same run (lockWriter above), so closing one must not release the stream
// while the other is still appending. A bool set deleted the entry on the
// first close, and a prune in the same process then saw the still-live
// stream as idle and quarantined it out from under its writer.
var openStreams = struct {
	sync.Mutex
	byPath map[string]int
}{byPath: map[string]int{}}

func holdStream(path string) {
	openStreams.Lock()
	defer openStreams.Unlock()
	openStreams.byPath[path]++
}

func forgetStream(path string) {
	openStreams.Lock()
	defer openStreams.Unlock()
	if n := openStreams.byPath[path]; n > 1 {
		openStreams.byPath[path] = n - 1
	} else {
		delete(openStreams.byPath, path)
	}
}

func holdsStream(path string) bool {
	openStreams.Lock()
	defer openStreams.Unlock()
	return openStreams.byPath[path] > 0
}

// homeForWrite makes the state root exist before a file is written directly
// into it, and leaves a root that is already there alone.
//
// MkdirAllPrivateDurable walks the whole chain from the filesystem root and
// refuses a component that is a link, which is the answer a journal directory
// needs: runs/ and pruned/ are directories the reviewed tree can plant, and a
// tree that ships one as a symlink must not decide where the record goes. The
// root itself is a different question, and it is the only one this call asks.
//
// A tree restored under a path whose ancestor is a link -- /var on macOS, the
// system temporary directory, a home directory that is itself a link -- holds
// its journals already, and reading them works, because no reader walks that
// chain. Re-walking it here made the derived index the one thing a restore
// could not rebuild: the listing then exited nonzero and reported a
// disagreement it was not allowed to repair, which reads as an archive that
// lost runs when the archive is whole. The index is a cache, so it is written
// whenever the root itself is a real directory, which is the one component
// below the operator's path that a reviewed repository can be planting. A
// missing root is still created through the chain, and a root that is a link
// is still refused.
func homeForWrite() error {
	home := Home()
	if fi, err := os.Lstat(home); err == nil && fi.IsDir() {
		return nil
	}
	return gauntlethome.MkdirAllPrivateDurable(home)
}

// withIndexLock serializes index mutations across processes. writeIndex
// replaces index.jsonl by rename, so the lock lives in a sibling file: a
// flock on the index itself would be left on the old inode after the swap.
func withIndexLock(fn func() error) error {
	if err := homeForWrite(); err != nil {
		return err
	}
	lockPath := indexLockPath()
	fd, err := syscall.Open(lockPath,
		syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		return fmt.Errorf("index lock path is not a regular file: %s", lockPath)
	}
	if err := lockIndex(fd, indexLockWait, nil, nil); err != nil {
		return err
	}
	defer syscall.Flock(fd, syscall.LOCK_UN)
	return fn()
}

func appendIndex(s Summary) error {
	return withIndexLock(func() error {
		return appendIndexLocked(s)
	})
}

// indexGeneration reads the generation counter beside the index: the number
// of times the file has been rewritten since this process last parked its
// ids. The counter is a plain decimal with no terminator, written by
// rewriteIndex under the index lock before it renames the new file over the
// old, so a reader holding the lock sees a value at least as new as the
// file it is about to append to, and a stale cache can never outlive a
// rewrite: the append that resumes after the bump re-checks every id
// against the file on disk before trusting the cache again.
func indexGeneration() (uint64, error) {
	f, _, err := safefile.OpenRead(indexGenPath())
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()
	var buf [32]byte
	n, err := f.Read(buf[:])
	if err != nil && err != io.EOF {
		return 0, err
	}
	text := strings.TrimSpace(string(buf[:n]))
	if text == "" {
		return 0, nil
	}
	v, perr := strconv.ParseUint(text, 10, 64)
	if perr != nil {
		return 0, nil
	}
	return v, nil
}

func indexGenPath() string { return filepath.Join(Home(), "index.gen") }

// The run id is the key, and a run can reach an ending twice: the process
// that owns it Closes, while another process reading the history meanwhile
// reconstructs the row from the journal on disk, because a run that has not
// Closed yet has no row. Appending both would leave two rows for one run, and
// the listing would show the right one only because dedupeRunIDs prefers the
// newest. A row already naming this run is therefore dropped and the new one
// written in its place, so the index holds one row per run and the file grows
// by exactly one line per run however often the ending is reached.
// cachedIndexKnown reports whether a row naming runID is known to the
// slice this process already read: Recent and readAllIndex park every id
// they decode, and appendIndexLocked adds each row it writes, so a batch
// of appends after one read pays one read rather than a rescan per row.
// A known id still takes the rewrite path below (its row must be replaced
// in place, not appended to); an unknown id falls through to indexNamesRun,
// because another process may have appended it after the slice was taken.
var cachedIndexState = struct {
	sync.Mutex
	ids      map[string]struct{}
	gen      uint64
	genKnown bool
	home     string
}{}

func cachedIndexKnown(runID string) bool {
	if runID == "" {
		return false
	}
	home := Home()
	cachedIndexState.Lock()
	if cachedIndexState.ids == nil || cachedIndexState.home != home {
		cachedIndexState.Unlock()
		return false
	}
	genKnown, gen := cachedIndexState.genKnown, cachedIndexState.gen
	if !genKnown {
		_, ok := cachedIndexState.ids[runID]
		cachedIndexState.Unlock()
		return ok
	}
	cachedIndexState.Unlock()
	// The generation read is file I/O, kept outside mu so a slow state root
	// does not stall every concurrent cache update behind it. The re-lock
	// re-validates: a rewrite landing while the counter was read bumps gen
	// under mu, so a stale snapshot is answered as a miss.
	cur, err := indexGeneration()
	cachedIndexState.Lock()
	defer cachedIndexState.Unlock()
	if err != nil || cur != gen {
		cachedIndexState.ids = nil
		cachedIndexState.genKnown = false
		return false
	}
	if cachedIndexState.ids == nil || cachedIndexState.home != home ||
		!cachedIndexState.genKnown || cachedIndexState.gen != gen {
		return false
	}
	_, ok := cachedIndexState.ids[runID]
	return ok
}

func cacheIndexID(runID string) {
	cacheIndexIDs([]string{runID})
}

// cacheIndexAdd parks ids in the in-memory index cache in one update.
// count reports how many non-empty ids add will park, checked before
// Home() so an all-empty batch costs no lookup; add runs under mu.
func cacheIndexAdd(count func() int, add func()) {
	if count() == 0 {
		return
	}
	home := Home()
	cachedIndexState.Lock()
	if cachedIndexState.ids != nil && cachedIndexState.home == home {
		add()
		cachedIndexState.Unlock()
		return
	}
	cachedIndexState.Unlock()
	// Seed a fresh cache outside mu (see cachedIndexKnown); a concurrent
	// seeder that landed first wins, and these ids join its map.
	gen, err := indexGeneration()
	cachedIndexState.Lock()
	defer cachedIndexState.Unlock()
	if cachedIndexState.ids == nil || cachedIndexState.home != home {
		cachedIndexState.ids = map[string]struct{}{}
		cachedIndexState.home = home
		cachedIndexState.genKnown = err == nil
		cachedIndexState.gen = gen
	} else if err == nil && cachedIndexState.genKnown && gen != cachedIndexState.gen {
		// A rewrite landed while the generation was read: the ids parked
		// so far name rows that rewrite may have dropped. Clear them and
		// adopt the new generation rather than re-seeding stale ids under it.
		cachedIndexState.ids = map[string]struct{}{}
		cachedIndexState.gen = gen
	}
	add()
}

// cacheIndexIDs parks every id in one cache update. Home() resolves the
// state root with a stat and an env expansion on every call, so a caller
// parking a whole listing (readAllIndex over every row ever written) paid
// that resolution, and one lock round-trip, per row for ids that all
// share one home.
func cacheIndexIDs(runIDs []string) {
	// Drop empty ids before resolving Home(): a batch of them (rows with
	// no run id) must stay as cheap as the single-id form was.
	count := 0
	for _, id := range runIDs {
		if id != "" {
			count++
		}
	}
	cacheIndexAdd(func() int { return count }, func() {
		for _, id := range runIDs {
			if id != "" {
				cachedIndexState.ids[id] = struct{}{}
			}
		}
	})
}

func appendIndexLocked(s Summary) (err error) {
	// run_id is the index's primary key: a row naming no run can never be
	// listed, deduplicated, or pruned by id, so refuse it here as
	// writeIndex does on its rewrite path rather than appending a
	// PK-less row every bounded walk must skip.
	if s.RunID == "" {
		return errors.New("index row has no run id")
	}
	if err := homeForWrite(); err != nil {
		return err
	}
	line, err := json.Marshal(sanitizedElapsed(s))
	if err != nil {
		return err
	}
	// A row past indexLineMax (an argv grown multi-megabyte) would be
	// skipped by every reader that honours the bound, so appending it
	// writes a run no listing can show and no walk can pass whole.
	// Refuse it here instead: Close reports the failure, and the journal
	// still rebuilds the run without the oversized Args.
	if len(line) > indexLineMax {
		return fmt.Errorf("index row for %s exceeds %d bytes", s.RunID, indexLineMax)
	}
	line = append(line, '\n')
	if cachedIndexKnown(s.RunID) {
		if err := rewriteIndexDropping(s.RunID, line); err != nil {
			return err
		}
		cacheIndexID(s.RunID)
		return nil
	}
	drop, err := indexNamesRun(s.RunID)
	if err != nil {
		return err
	}
	if drop {
		if err := rewriteIndexDropping(s.RunID, line); err != nil {
			return err
		}
		cacheIndexID(s.RunID)
		return nil
	}
	if err := appendLinesLocked(line); err != nil {
		return err
	}
	cacheIndexID(s.RunID)
	return nil
}

// appendLinesLocked writes already-marshalled, newline-terminated index
// lines in one append and one sync, with no duplicate check: the caller has
// already settled that none of these rows names a run the index holds.
// appendIndexLocked is that caller for one row; recoverIndexTail is it for a
// batch, where indexLookup has already read the whole index once and a
// per-row rescan would re-read it once per recovered run.
func appendLinesLocked(lines ...[]byte) (err error) {
	f, created, err := openIndexForAppend()
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	// os.File.Write reports how much of the line it wrote and returns an
	// error for the rest, and the bytes it did write stay in the file. The
	// next append starts at the end of the file, so the fragment would be
	// welded onto its own row and the two would parse as neither: the
	// interrupted run and the run that follows it both stop listing.
	// Truncating back to where this call started is the only way to keep
	// the file whole-line, and the truncation joins the error so a rollback
	// that itself failed is visible rather than assumed.
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	// A previous append cut mid-line (a process that died between Write
	// and its rollback, or a power cut the rollback never ran for) leaves
	// a fragment with no terminator. Appending raw would weld this row
	// onto it and lose both lines; the listing rebuilds welded rows from
	// journals, which drops the Close-only fields (Args, ExitCode, Elapsed).
	// Terminate the fragment first: it stays unparseable on its own line,
	// skipped by every reader, and this row parses whole.
	if end > 0 {
		var last [1]byte
		if _, rerr := f.ReadAt(last[:], end-1); rerr == nil && last[0] != '\n' {
			if _, werr := f.Write([]byte{'\n'}); werr != nil {
				return errors.Join(werr, f.Truncate(end))
			}
		}
	}
	for _, line := range lines {
		if _, err = f.Write(line); err != nil {
			return errors.Join(err, f.Truncate(end))
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if !created {
		return nil
	}
	// The row is durable once the file is synced, but a file this call
	// created has no directory entry until the state root records it: a power
	// cut between the two loses the row of the install's first run, which the
	// caller is told was written. The same requirement Open has for a new
	// journal, and the one commitIndex meets for a rename.
	return safefile.SyncDir(Home())
}

// openIndexForAppend opens index.jsonl for appending and reports whether this
// call is the one that created it, which is what decides whether the append has
// a directory entry left to record.
//
// O_EXCL proves the create rather than a stat guessing at it: the two writers
// this file has are serialized by the index lock, and an install whose first
// run creates the index and loses power is exactly the case the flag is here
// for. An existing file takes the plain append path, which is the one this
// replaces.
func openIndexForAppend() (*os.File, bool, error) {
	path := indexPath()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err == nil {
		return f, true, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, false, err
	}
	// RDWR, not WRONLY: appendIndexLocked reads the last byte back to spot
	// a fragment a killed append left unterminated, before it writes.
	f, err = openNoFollow(path, os.O_RDWR|os.O_APPEND)
	if err != nil {
		return nil, false, err
	}
	return f, false, nil
}

// indexNamesRun reports whether the index already holds a row for runID. A
// missing index holds none, not an error: the first run of an install has no
// index yet.
//
// The index is append-only and lives for the life of the install, so this
// streams it in bounded chunks and stops at the first row that matches:
// nothing the size of the file is held, and only a line that already carries
// the run id is decoded at all.
//
// A Close is the common case, and its row is absent — the duplicate this
// exists to prevent is the rare one (a reconstruction, a second ending). The
// absent answer is the one a line walk pays for in full on every Close, so it
// is settled first by searching the raw bytes for the needle in bounded
// chunks: memmem over the stream, off memmem's word-parallel search rather
// than a decode attempt per row. Only a hit pays the exact line walk, which
// confirms the needle is this run's id and not the same bytes inside another
// field, and keeps the oversized-line refusal a line walk makes on a corrupt
// file. An id with no needle has no raw spelling to search for, so it takes
// the line walk directly.
func indexNamesRun(runID string) (bool, error) {
	if runID == "" {
		return false, nil
	}
	// safefile.OpenRead, not os.Open: the state root is beside the reviewed tree
	// whenever GAUNTLET_HOME is unusable and no HOME resolves, and a planted
	// FIFO named index.jsonl otherwise blocks every run's Close on an open
	// that waits for a writer who never comes, before the write side's
	// O_NOFOLLOW open below is ever reached.
	f, _, err := safefile.OpenRead(indexPath())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	needle := runIDNeedle(runID)
	if needle != nil {
		hit, confirmed, at, err := indexScanNeedle(f, needle, func(line []byte) bool {
			return namesRun(line, needle, runID)
		})
		if err != nil || !hit {
			return hit, err
		}
		if confirmed {
			return true, nil
		}
		// Confirm from the start of the line holding the hit, not from 0:
		// the hit may sit at the end of a long index, and re-walking the
		// prefix would pay the full scan twice for the rare duplicate.
		// Seek to the line start and let indexLines read from there.
		start, err := lineStartBefore(f, at)
		if err != nil {
			return false, err
		}
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return false, err
		}
	}
	found := false
	err = indexLines(f, func(line []byte) bool {
		if !namesRun(line, needle, runID) {
			return true
		}
		found = true
		return false
	})
	return found, err
}

// indexScanBufs pools the needle-scan buffers, so a run's Close does not
// zero and drop 64KiB per duplicate check. A reused buffer's stale tail is
// never searched: the scan only looks at buf[:overlap+n], and the overlap
// is copied there from the current read's tail each round. A needle longer
// than the pool's buffer allocates its own, as before.
var indexScanBufs = sync.Pool{New: func() any {
	b := make([]byte, indexBufBytes)
	return &b
}}

// indexHasNeedle streams f in indexBufBytes chunks and reports whether any
// chunk holds needle, overlapping each read by len(needle)-1 bytes so a
// needle straddling a chunk boundary is still found. The overlap is the
// whole carry: nothing the size of the file is held, and a needle longer
// than the buffer is still a contiguous substring of one chunk because the
// buffer grows to hold it whole. at is the file offset of the first hit, for
// the caller to confirm from its line start. The caller treats a miss as
// settled — no row can name the run, so no row is decoded — and a hit as
// only a candidate for the exact line walk to confirm.
//
// The scan is written against an io.Reader so a short read is a shape the
// tests can force: a regular file almost always fills the buffer, but a
// short read (a pipe, a signal-interrupted syscall) leaves overlap+n
// shorter than the buffer, and the carry must still hold the last
// len(needle)-1 bytes of what was actually read, in file order. A
// recycled pooled buffer holds a previous scan's bytes past n, so only
// buf[:overlap+n] may be searched or carried.
func indexHasNeedle(r io.Reader, needle []byte) (bool, int64, error) {
	hit, _, at, err := indexScanNeedle(r, needle, nil)
	return hit, at, err
}

// indexScanNeedle implements indexHasNeedle and, when confirm is non-nil,
// checks the complete line holding the first hit in place whenever both line
// boundaries already lie inside the current chunk. That skips lineStartBefore,
// Seek, and indexLines on the common hit path while falling back to the exact
// line walk whenever a hit straddles a chunk boundary or confirm returns false.
func indexScanNeedle(r io.Reader, needle []byte, confirm func([]byte) bool) (hit, confirmed bool, at int64, err error) {
	size := max(indexBufBytes, len(needle))
	if f, ok := r.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && fi.Size() > 0 && fi.Size() < int64(size) {
			// Never below len(needle): a full overlap would leave the read no
			// room and spin at EOF instead of ending.
			size = max(int(fi.Size()), len(needle))
		}
	}
	var buf []byte
	if size <= indexBufBytes {
		bp := indexScanBufs.Get().(*[]byte)
		buf = (*bp)[:size]
		defer indexScanBufs.Put(bp)
	} else {
		buf = make([]byte, size)
	}
	overlap := 0
	var base int64
	for {
		n, rerr := r.Read(buf[overlap:])
		if n > 0 {
			chunk := buf[:overlap+n]
			if i := bytes.Index(chunk, needle); i >= 0 {
				if confirm != nil {
					prevNL := bytes.LastIndexByte(chunk[:i], '\n')
					hasStart := prevNL >= 0 || base == 0
					after := i + len(needle)
					nextNL := bytes.IndexByte(chunk[after:], '\n')
					hasEnd := nextNL >= 0 || errors.Is(rerr, io.EOF)
					if hasStart && hasEnd {
						lineStart := 0
						if prevNL >= 0 {
							lineStart = prevNL + 1
						}
						lineEnd := len(chunk)
						if nextNL >= 0 {
							lineEnd = after + nextNL
						}
						if lineEnd-lineStart <= indexLineMax {
							line := bytes.TrimRight(chunk[lineStart:lineEnd], "\r \t")
							if len(line) > 0 && confirm(line) {
								return true, true, base + int64(i), nil
							}
						}
					}
				}
				return true, false, base + int64(i), nil
			}
			carry := min(len(needle)-1, overlap+n)
			base += int64(overlap + n - carry)
			copy(buf, chunk[overlap+n-carry:overlap+n])
			overlap = carry
		}
		if errors.Is(rerr, io.EOF) {
			return false, false, 0, nil
		}
		if rerr != nil {
			return false, false, 0, rerr
		}
		if n == 0 {
			// A (0, nil) read makes no progress; keep reading rather
			// than spin on a reader that violates the io contract
			// only transiently. os.File never returns it with data
			// pending, and a test reader returns data or EOF.
			continue
		}
	}
}

// lineStartBefore returns the offset of the start of the line holding
// offset at: one backward chunk at a time until the preceding newline (or
// the file start) is found. A needle cannot span a newline in a marshalled
// row, so the hit's line is the candidate row; a corrupt file with no
// newline before the hit walks back to 0 and indexLines refuses it from
// there, exactly as a walk from 0 would.
func lineStartBefore(f *os.File, offset int64) (int64, error) {
	if offset == 0 {
		return 0, nil
	}
	const back = indexBufBytes
	bp := indexScanBufs.Get().(*[]byte)
	buf := *bp
	defer indexScanBufs.Put(bp)
	for end := offset; end > 0; {
		start := max(end-back, 0)
		n, err := f.ReadAt(buf[:end-start], start)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return 0, nil
}

// runIDNeedle is how a marshalled row spells the run id, used to skip rows
// that cannot name this run before they are decoded. A generated id passes
// ValidRunID, and that charset is written verbatim, so the needle is exact.
// An id outside it gets no needle: json would escape the raw line and the
// needle would then be a substring the line does not have.
func runIDNeedle(runID string) []byte {
	if !ValidRunID(runID) {
		return nil
	}
	return []byte(`"run_id":"` + runID + `"`)
}

// rewriteIndexDropping replaces the index with every row but the ones naming
// runID, and puts newLine at the end. The rows are streamed to the temporary
// file rather than gathered first, so a rewrite costs the size of the index
// once instead of holding it, and a copy of it, in memory. The caller holds
// the index lock.
func rewriteIndexDropping(runID string, newLine []byte) error {
	needle := runIDNeedle(runID)
	return commitIndex(func(w io.Writer) error {
		f, _, err := safefile.OpenRead(indexPath())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			defer f.Close()
			var writeErr error
			walkErr := indexLines(f, func(line []byte) bool {
				if namesRun(line, needle, runID) {
					return true // drop this row and keep walking the rest
				}
				_, writeErr = w.Write(append(line, '\n'))
				return writeErr == nil
			})
			if writeErr != nil {
				return writeErr
			}
			if walkErr != nil {
				return walkErr
			}
		}
		_, err = w.Write(newLine)
		return err
	})
}

// namesRun reports whether one raw index line names runID. A line that does
// not decode, or carries no id, names nothing: the index is a convenience
// log, and a mangled row is not this run's to delete. The needle is a
// prefilter, so only a line that could hold the id is decoded.
func namesRun(line, needle []byte, runID string) bool {
	if needle != nil && !bytes.Contains(line, needle) {
		return false
	}
	var row struct {
		RunID string `json:"run_id"`
	}
	return json.Unmarshal(line, &row) == nil && row.RunID == runID
}

// indexBufBytes sizes the buffers the index is streamed through: a summary
// row is a few hundred bytes, so a line this size is already a corrupt file.
const indexBufBytes = 64 << 10

// indexLineReaders pools indexBufBytes-sized bufio.Readers for indexLines.
var indexLineReaders = sync.Pool{New: func() any {
	return bufio.NewReaderSize(nil, indexBufBytes)
}}

// indexLines walks a file one line at a time, handing each non-empty line to
// visit with its terminator and trailing whitespace trimmed. visit returning
// false stops the walk. The slice is reused between lines, so a visitor that
// keeps one has to copy it.
func indexLines(f *os.File, visit func([]byte) bool) error {
	r := indexLineReaders.Get().(*bufio.Reader)
	r.Reset(f)
	defer func() {
		r.Reset(nil)
		indexLineReaders.Put(r)
	}()
	var long []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line := chunk
		if err == bufio.ErrBufferFull {
			// A row longer than the buffer: gather it, since a visitor may
			// need the whole line and the copy outlives the read. The gather
			// stops at indexLineMax, the ceiling scanIndex puts on a row of
			// this same file, because a line with no newline in it otherwise
			// grows the buffer by whatever the file asks for. A row past
			// the ceiling is skipped whole and the walk continues past its
			// newline: it is a corrupt file, every visitor here answers
			// "not a row" about one, and refusing the whole walk would
			// brick every later Close and Prune on one bad row.
			long = append(long[:0], chunk...)
			over := len(long) > indexLineMax
			for err == bufio.ErrBufferFull {
				chunk, err = r.ReadSlice('\n')
				if over {
					continue
				}
				long = append(long, chunk...)
				if len(long) > indexLineMax {
					over = true
					long = long[:0]
				}
			}
			if over {
				if err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				if errors.Is(err, io.EOF) {
					return nil
				}
				continue
			}
			line = long
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		// ReadSlice hands back the terminator, so the line is cut there and
		// then trimmed of the carriage return and blanks a writer may have
		// left, which is what dropping a line and writing it back did.
		if i := bytes.LastIndexByte(line, '\n'); i >= 0 {
			line = line[:i]
		}
		if line = bytes.TrimRight(line, "\r \t"); len(line) > 0 && !visit(line) {
			return nil
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

// CloseQuiet flushes and closes the journal without writing an index entry.
// A hot reload uses it: the successor continues the same run and writes the
// one summary row that covers all of it. If the exec then fails, a later
// Close still writes that row; nothing is lost by closing quietly first.
//
// It returns the journal's recorded failure, if any: a reload that execs
// away ends this process, so the error has no later Close in this process
// to surface through and the successor is the only place left that can
// report events this process dropped. A caller that does not exec logs it
// instead. The dropped count rides along so the successor's Close can say
// how much was never recorded, as its own Close would have.
func (j *Journal) CloseQuiet() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closeFileLocked()
	if j.err == nil {
		return nil
	}
	if j.dropped > 0 {
		return fmt.Errorf("%w (%d further events were not recorded)", j.err, j.dropped)
	}
	return j.err
}

// SeedError records a failure from a predecessor process's journal stream
// into this one, so this run's Close names the whole run's loss rather
// than only what this process dropped. A hot reload hands its quiet-close
// failure to its successor this way: the events are gone either way, and
// the summary that reads as complete without saying so is the failure.
// The first failure wins, matching Write and Flush.
func (j *Journal) SeedError(err error, dropped int) {
	if j == nil || err == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err == nil {
		j.err = err
	}
	// A negative count is no count: the handoff that carries it is a file
	// this tool reads, and adding one would hide events this process
	// dropped behind a smaller total, or vanish the count entirely. The
	// addition saturates for the same reason: a handoff near math.MaxInt
	// plus a further seed would wrap the total negative, and Close reads
	// a non-positive dropped as no loss at all.
	if dropped > 0 {
		if j.dropped > math.MaxInt-dropped {
			j.dropped = math.MaxInt
		} else {
			j.dropped += dropped
		}
	}
}

// closeFileLocked flushes and closes the journal file under j.mu.
// The same keep-the-first-error rule Flush and CloseQuiet follow: a
// mid-run write failure must not be eclipsed by a later flush result.
//
// The flush is followed by an fsync, once per close, so the event stream
// this package calls the source of truth survives a power cut and not only
// a killed process. The index append is synced for the same reason, and
// syncing only the derived copy would leave a listing that outlives the
// journal it was reconstructed from.
func (j *Journal) closeFileLocked() {
	if j.closed {
		return
	}
	j.closed = true
	forgetStream(j.path)
	if err := j.w.Flush(); err != nil && j.err == nil {
		j.err = err
	}
	if err := j.f.Sync(); err != nil && j.err == nil {
		j.err = err
	}
	if err := j.f.Close(); err != nil && j.err == nil {
		j.err = err
	}
}

// Recent returns the last n runs from the index, newest first. The index is
// append-only and grows for the life of the install, so it is read backwards
// from the end in bounded slices instead of being loaded whole: listing runs
// costs what the listing shows, not the size of every run ever recorded.
// A truncated or partly corrupt index yields what could be parsed rather than
// an error: this is a convenience log, not a ledger.
//
// The journals under runs/ are the durable copy. If the index is missing,
// empty, or does not yet name the newest journal (a process that flushed
// events then died before Close), Recent reconstructs the missing rows from
// those files and writes them back. A crash that is not at the tail, because
// a later run Closed, is filled from its journal for this listing: appending
// it would make it the newest index row and hide that later Close. A
// reconstructed row has no Args, ExitCode, or Elapsed: only Close records
// those.
func Recent(n int) ([]Summary, error) {
	if n <= 0 {
		return nil, nil
	}
	// Every failure below is reported beside the listing, never in place of
	// it: a journal or a shard the walk could not read leaves the other runs
	// the operator ran just as real, and dropping the whole listing names one
	// bad entry as if no run had ever happened. The error is never nil away
	// either, so a caller that has to act on it still can.
	var problems []error
	note := func(err error) {
		if err != nil {
			problems = append(problems, err)
		}
	}
	// One walk serves both the recovery check and the listing below: on a
	// long history each walk stats every journal, so asking twice priced a
	// listing at twice the tree only to learn the newest id and the page.
	// The walk keeps only the newest n (newestFirstN), so the listing's
	// selection cost is the page it shows, not the whole tree's sort; the
	// recovery check refuses a partial walk, so the bounded walk is the
	// newest entry plus the page, and the full walk is taken only when
	// that check finds the index stale.
	want, walkErr := newestFirstN(runsDir(), n)
	note(walkErr)
	note(recoverIndexFrom(want, walkErr))
	out, err := readIndex(n)
	if err != nil {
		note(err)
		return nil, errors.Join(problems...)
	}
	out = dedupeRunIDs(out)
	cacheIndexSummaries(out)
	if len(want) == 0 {
		// No journals: the index is the listing, as tests and a
		// hand-written index rely on.
		return out, errors.Join(problems...)
	}
	lookup, err := indexLookup(want, out)
	if err != nil {
		note(err)
		return out, errors.Join(problems...)
	}
	// A hole behind a later Close cannot be appended: that would make it
	// the newest index row, and recoverIndexLocked would then reconstruct the
	// already-Closed newer run and hide its Args. The listing fills those
	// rows from the journal for this call; the index stays a suffix cache.
	for _, j := range want {
		if _, ok := lookup[j.id]; ok {
			continue
		}
		s, err := summarizeFile(j.id, j.path)
		if err != nil {
			// A journal the index does not name and that cannot be read is a
			// run the listing would otherwise omit with no error at all: the
			// file is there, the walk found it, and the row is simply absent.
			// The rest of the listing still comes back, and the error says
			// which run is missing from it.
			note(fmt.Errorf("cannot read run %s: %w", j.id, err))
			continue
		}
		lookup[j.id] = s
	}
	return summariesFor(want, lookup), errors.Join(problems...)
}

func readIndex(n int) ([]Summary, error) {
	if n <= 0 {
		return nil, nil
	}
	f, _, err := safefile.OpenRead(indexPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := fi.Size()

	// Walk backward once from EOF in recentChunk pieces until n distinct run
	// ids are in hand (or offset 0 is reached). Every decoded row — including
	// duplicates from a torn append — is kept in newest-first order so
	// callers see the exact tail while stopping as soon as n distinct ids
	// fill the page, without re-reading earlier tail chunks on widening.
	out := make([]Summary, 0, min(n, maxTailHint))
	var seen map[string]struct{}
	if n > 1 {
		seen = make(map[string]struct{}, min(n, maxTailHint))
	}
	_, err = walkIndexBackward(f, 0, size, func(s Summary) bool {
		out = append(out, s)
		if n == 1 {
			return false
		}
		seen[s.RunID] = struct{}{}
		return len(seen) < n
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// readIndexWindow parses up to n summaries from the index bytes in
// [start, size), newest first, in pieces of at most recentChunk. It is
// parseTail over that window without materializing it: size-start grows
// to the whole file on a large index, and allocating it
// panics past MaxInt on a 32-bit build (and holds a planted
// multi-gigabyte index whole on any build). The walk goes backward
// piece by piece, carrying only the fragment of the line straddling a
// piece boundary, so no allocation exceeds one piece plus that
// fragment. A start past byte 0 drops its head fragment exactly as
// parseTail drops a line cut at the window's head.
func readIndexWindow(f *os.File, start, size int64, n int) (out []Summary, enough bool, err error) {
	if n <= 0 {
		return nil, false, nil
	}
	out = make([]Summary, 0, min(n, maxTailHint))
	enough, err = walkIndexBackward(f, start, size, func(s Summary) bool {
		out = append(out, s)
		return len(out) < n
	})
	if err != nil {
		return nil, false, err
	}
	return out, enough, nil
}

// walkIndexBackward decodes summaries in [start, size) newest first in pieces
// of at most recentChunk, reusing a single read buffer across pieces. It stops
// early and returns stopped=true when visit returns false.
func walkIndexBackward(f *os.File, start, size int64, visit func(Summary) bool) (stopped bool, err error) {
	// buf is reused across pieces and grown only when a straddling tail
	// needs extra capacity; tail holds the bytes before the first newline
	// of the previous (newer) piece.
	var buf, tail []byte
	end := size
	for end > start {
		from := max(end-recentChunk, start)
		need := int(end - from)
		if cap(buf) < need+len(tail) {
			buf = make([]byte, need, need+len(tail))
		} else {
			buf = buf[:need]
		}
		nRead, rerr := f.ReadAt(buf, from)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return false, rerr
		}
		data := append(buf[:nRead], tail...)
		// Lines in data run from its head to the first newline; every
		// line after a newline is complete. Walk them newest first,
		// leaving the head fragment (before the first newline) as the
		// new tail when the window continues older.
		pos := len(data)
		for pos > 0 {
			lineStart := 0
			if i := bytes.LastIndexByte(data[:pos], '\n'); i >= 0 {
				lineStart = i + 1
			}
			if lineStart > 0 {
				if line := bytes.TrimSpace(data[lineStart:pos]); len(line) > 0 {
					if s, ok := decodeSummary(line); ok {
						if !visit(s) {
							return true, nil
						}
					}
				}
			} else if from == 0 {
				if line := bytes.TrimSpace(data[:pos]); len(line) > 0 {
					if s, ok := decodeSummary(line); ok {
						if !visit(s) {
							return true, nil
						}
					}
				}
			}
			// At from == start > 0 with lineStart == 0 the head
			// fragment is a line cut at the window's head: parseTail
			// drops it, and so does this walk.
			if lineStart == 0 {
				break
			}
			pos = lineStart - 1
		}
		if from == start {
			break
		}
		// Carry the head fragment older: everything before the first
		// newline in data, which the next piece's tail completes. When
		// data holds no newline the whole piece is that fragment.
		if before, _, ok := bytes.Cut(data, []byte{'\n'}); ok {
			tail = append(tail[:0], before...)
		} else {
			tail = append(tail[:0], data...)
		}
		end = from
	}
	return false, nil
}

// recoverIndexFrom restores the listing from the run journals when the index
// cannot answer, over a walk the caller already made so Recent pays for the
// tree once. A healthy index is left alone: Close writes Args, ExitCode, and
// Elapsed that the journals do not carry, and rebuilding would drop them.
// The locked recheck inside the lock still reads the newest journal itself:
// a peer may have appended between the walk and the lock, and the recheck is
// what keeps that race honest.
//
// A stale index is the tail case: one or more processes flushed then died
// before Close. Appending only the newest journal would hide an older crash
// that is still sitting on disk. The missing tail is reconstructed oldest
// first so the listing stays chronological, without rewriting the rows Close
// already wrote.
func recoverIndexFrom(want []namedJournal, walkErr error) error {
	// A bounded walk that could not read a shard cannot vouch for the
	// newest journal: an unread shard may hold a newer one the index does
	// not name, and answering from the page alone would skip the recovery
	// the full walk's check exists to run. Those races belong to the
	// locked recheck inside recoverIndexLocked, which re-walks under the
	// lock, so take it whenever the walk was short.
	if walkErr != nil {
		return withIndexLock(recoverIndexLocked)
	}
	id, indexed, err := indexStateFrom(want)
	if err != nil || id == "" {
		return err
	}
	if indexed == id {
		return nil
	}
	return withIndexLock(recoverIndexLocked)
}

func recoverIndexLocked() error {
	id, indexed, err := indexState()
	if err != nil || id == "" {
		return err
	}
	if indexed == "" {
		_, err := rebuildIndex()
		return err
	}
	if indexed == id {
		return nil
	}
	return recoverIndexTail(indexed)
}

// indexStateFrom is indexState over a walk already made.
func indexStateFrom(all []namedJournal) (journalID, indexedID string, err error) {
	if len(all) == 0 {
		return "", "", nil
	}
	newest, err := readIndex(1)
	if err != nil || len(newest) == 0 {
		return all[0].id, "", err
	}
	return all[0].id, newest[0].RunID, nil
}

// newestFirstN walks root's journals once and returns the newest n, one entry
// per run id, in the same order allJournals would. Keeping only n candidates
// while walking bounds the selection work at O(tree log n) instead of the
// whole tree sort a listing that shows a page of runs does not need. For small
// pages (n <= 64), shard directories are streamed via Readdirnames to skip
// per-entry DirEntry allocations, and only the <= n survivors are Lstat'd to
// confirm they are not directories (falling back to ReadDir if any is).
// n <= 0 keeps every journal, which is allJournals.
//
// A challenger displaces the weakest kept copy only when it ranks strictly
// ahead of it: keys order first, then the shard preference for copies of one
// id, then read order, the last of which the strict test preserves by never
// displacing on a tie (see sortNewestFirst). A kept copy of a challenger's own
// id that ranks behind it is dropped, so a duplicate still spends one slot.
func newestFirstN(root string, n int) ([]namedJournal, error) {
	if n <= 0 {
		return allJournalsIn(root)
	}
	if n <= 64 {
		res, fallback, err := newestFirstNPass(root, n, true)
		if !fallback {
			return res, err
		}
	}
	res, _, err := newestFirstNPass(root, n, false)
	return res, err
}

func newestFirstNPass(root string, n int, namesOnlyShards bool) ([]namedJournal, bool, error) {
	type kept struct {
		dir       string
		name      string
		key       runIDKey
		pref      int // -1 until a key tie owes it; see prefOf
		seq       int
		fromShard bool
	}
	heap := make([]kept, 0, min(n, 64))
	prefOf := func(h *kept) int {
		if h.pref < 0 {
			h.pref = journalPreferenceKeyDir(h.key, h.dir)
		}
		return h.pref
	}
	// ahead reports whether challenger a ranks ahead of b (newest first).
	// *aPref is computed only on a key tie (duplicate id), avoiding path work
	// on distinct ids.
	ahead := func(aK runIDKey, aDir string, aPref *int, aSeq int, b *kept) bool {
		if c := aK.compare(b.key); c != 0 {
			return c > 0
		}
		if *aPref < 0 {
			*aPref = journalPreferenceKeyDir(aK, aDir)
		}
		if bp := prefOf(b); *aPref != bp {
			return *aPref < bp
		}
		return aSeq < b.seq
	}
	weaker := func(a, b *kept) bool { // a ranks behind b
		if c := b.key.compare(a.key); c != 0 {
			return c > 0
		}
		if bp, ap := prefOf(b), prefOf(a); bp != ap {
			return bp < ap
		}
		return b.seq < a.seq
	}
	// at maps each kept id to its heap index only once the heap is wide
	// enough that the per-journal linear scan costs more than a map
	// lookup: a page of ten never pays the map's allocation, a listing
	// at n=10000 no longer pays a 10^4 scan per journal. Sifts move
	// entries between slots, so every swap re-keys both ids; a slot
	// replaced in place keeps its index.
	tracked := n > 64
	var at map[string]int
	if tracked {
		at = make(map[string]int, n)
	}
	swap := func(i, p int) {
		heap[i], heap[p] = heap[p], heap[i]
		if tracked {
			at[heap[i].key.id] = i
			at[heap[p].key.id] = p
		}
	}
	siftUp := func(i int) {
		for i > 0 {
			p := (i - 1) / 2
			if !weaker(&heap[i], &heap[p]) {
				break
			}
			swap(i, p)
			i = p
		}
	}
	siftDown := func(i int) {
		if len(heap) < 2 {
			return
		}
		lastParent := (len(heap) - 2) / 2
		for i <= lastParent {
			// Guard against 2*i+1 overflow via lastParent = (len(heap)-2)/2:
			// any i > lastParent has no left child, and for i <= lastParent,
			// l = i+i+1 <= len(heap)-1 cannot overflow.
			l, m := i+i+1, i
			if weaker(&heap[l], &heap[m]) {
				m = l
			}
			if r := l + 1; r < len(heap) && weaker(&heap[r], &heap[m]) {
				m = r
			}
			if m == i {
				return
			}
			swap(i, m)
			i = m
		}
	}
	seq := 0
	err := streamJournals(root, namesOnlyShards, func(dir, name string, k runIDKey, fromShard bool) {
		curSeq := seq
		seq++
		pv := -1
		sameIdx, dup := -1, false
		if tracked {
			sameIdx, dup = at[k.id]
		} else {
			for i := range heap {
				if heap[i].key.id == k.id {
					sameIdx, dup = i, true
					break
				}
			}
		}
		if dup {
			if ahead(k, dir, &pv, curSeq, &heap[sameIdx]) {
				heap[sameIdx] = kept{dir: dir, name: name, key: k, pref: pv, seq: curSeq, fromShard: fromShard}
				siftUp(sameIdx)
				siftDown(sameIdx)
			}
			return
		}
		if len(heap) < n {
			if tracked {
				at[k.id] = len(heap)
			}
			heap = append(heap, kept{dir: dir, name: name, key: k, pref: -1, seq: curSeq, fromShard: fromShard})
			siftUp(len(heap) - 1)
			return
		}
		if ahead(k, dir, &pv, curSeq, &heap[0]) {
			if tracked {
				delete(at, heap[0].key.id)
				at[k.id] = 0
			}
			heap[0] = kept{dir: dir, name: name, key: k, pref: pv, seq: curSeq, fromShard: fromShard}
			siftDown(0)
		}
	})
	if len(heap) == 0 {
		return nil, false, err
	}
	if namesOnlyShards {
		for i := range heap {
			if !heap[i].fromShard {
				continue
			}
			fi, lerr := os.Lstat(joinDirEntry(heap[i].dir, heap[i].name))
			if lerr != nil || fi.IsDir() {
				return nil, true, nil
			}
		}
	}
	// Order the survivors newest first, ties in read order: the stable sort
	// over a seq-ordered slice keeps read order for equal ranks (same id,
	// same preference), as sortNewestFirst's index sort does.
	slices.SortFunc(heap, func(a, b kept) int {
		switch {
		case a.seq < b.seq:
			return -1
		case a.seq > b.seq:
			return 1
		default:
			return 0
		}
	})
	slices.SortStableFunc(heap, func(a, b kept) int {
		if c := b.key.compare(a.key); c != 0 {
			return c
		}
		return prefOf(&a) - prefOf(&b)
	})
	result := make([]namedJournal, len(heap))
	for i, h := range heap {
		result[i] = namedJournal{id: h.key.id, path: joinDirEntry(h.dir, h.name)}
	}
	return result, false, err
}

// indexState pairs the newest journal on disk with the run the index's newest
// row names. Either may be "": no journal under runs/, or no row the index can
// answer with. Together they say which recovery applies (rebuild, tail
// append, or nothing), and
// both callers read the pair under the same conditions, so a change to what
// "stale" means cannot reach one path and miss the other.
func indexState() (journalID, indexedID string, err error) {
	journalID, _, ok, err := newestJournal()
	if err != nil || !ok {
		return "", "", err
	}
	newest, err := readIndex(1)
	if err != nil || len(newest) == 0 {
		return journalID, "", err
	}
	return journalID, newest[0].RunID, nil
}

// indexLookup is the newest index row for each of want, newest-first so a
// Close row wins over a reconstruction. listed is the already-read tail;
// the healthy path (every wanted id is there) does not widen the read.
func indexLookup(want []namedJournal, listed []Summary) (map[string]Summary, error) {
	lookup := make(map[string]Summary, len(want))
	for _, s := range listed {
		if s.RunID != "" {
			if _, ok := lookup[s.RunID]; !ok {
				lookup[s.RunID] = s
			}
		}
	}
	// wantSet counts the still-missing ids in O(1) per row instead of a
	// rescan of want per widening read: the read is newest-first, so the
	// first occurrence of each still-missing id is its row, and a widen
	// only needs to know when that set empties.
	wantSet := make(map[string]struct{}, len(want))
	for _, j := range want {
		wantSet[j.id] = struct{}{}
	}
	for id := range wantSet {
		if _, ok := lookup[id]; ok {
			delete(wantSet, id)
		}
	}
	if len(wantSet) == 0 {
		return lookup, nil
	}
	// A hole sits behind a later Close, so it is older than the tail of
	// n rows. Widen until every wanted id is present or the file ends;
	// first occurrence still wins, because each wider read is newest-first.
	for limit := max(len(listed)*2, 32); len(wantSet) > 0; {
		rows, err := readIndex(limit)
		if err != nil {
			return nil, err
		}
		for _, s := range rows {
			if s.RunID == "" {
				continue
			}
			if _, ok := lookup[s.RunID]; !ok {
				lookup[s.RunID] = s
			}
			delete(wantSet, s.RunID)
		}
		if len(wantSet) == 0 || len(rows) < limit {
			break
		}
		if limit > math.MaxInt/2 {
			limit = math.MaxInt
			if len(rows) == limit {
				break
			}
		} else {
			limit *= 2
		}
	}
	return lookup, nil
}

func summariesFor(want []namedJournal, lookup map[string]Summary) []Summary {
	out := make([]Summary, 0, len(want))
	for _, j := range want {
		if s, ok := lookup[j.id]; ok {
			out = append(out, s)
		}
	}
	return out
}

// recoverIndexTail appends reconstructed rows for every journal newer than
// anchorID, oldest first. If the indexed run is not among the files (deleted
// journal, rearranged tree), only the true newest is appended, so a full
// walk cannot duplicate every existing row.
func recoverIndexTail(anchorID string) error {
	// The walk is filtered by key before it is sorted, not sorted whole and
	// cut at the anchor: recovery runs on a tree whose history is mostly
	// already indexed, so the sort would order every journal ever kept to
	// append the handful past the anchor. Entries newer than the anchor are
	// exactly the prefix the sorted walk visited before stopping at it (a
	// key compares equal only for the anchor's own id), so filtering first
	// and sorting only what is newer visits the same journals in the same
	// order. A walk error discards the batch: appending
	// a reconstruction from a partially read tree could duplicate rows the
	// unread part already holds.
	out, err := walkShards(runsDir(), journalsInDir)
	if err != nil {
		return err
	}
	anchorKey := keyOf(anchorID)
	found := false
	var newer []namedJournal
	for _, j := range out {
		if j.id == anchorID {
			found = true
			continue
		}
		if keyOf(j.id).compare(anchorKey) > 0 {
			newer = append(newer, j)
		}
	}
	var missing []namedJournal
	if found {
		missing = sortNewestFirst(newer)
	} else if len(out) > 0 {
		// The indexed run's journal is gone, so there is no anchor to cut
		// at: only the true newest is reconstructed.
		missing = sortNewestFirst(out)[:1]
	}
	indexed, err := indexLookup(missing, nil)
	if err != nil {
		return err
	}
	// Every journal past the anchor that the index does not hold is
	// reconstructed and appended in one batch: indexLookup has just read the
	// whole index to say which those are, so the append needs no fresh
	// duplicate check per row (appendIndexLocked would rescan the file once
	// per recovered run, an O(runs^2) recovery scan) and no sync per row.
	// Ids are known absent under the index lock, and this caller holds it,
	// so no peer can append one in between. Summaries that fail to build are
	// skipped as before (!found: only the newest was to be reconstructed, so
	// its failure still fails the recovery); the batch append keeps the
	// oldest-first order the per-row appends wrote.
	var lines [][]byte
	var ids []string
	for _, journal := range slices.Backward(missing) {
		if _, ok := indexed[journal.id]; ok {
			continue
		}
		s, err := summarizeFile(journal.id, journal.path)
		if err != nil {
			if !found {
				return fmt.Errorf("cannot reconstruct run %s: %w", journal.id, err)
			}
			continue
		}
		line, err := json.Marshal(sanitizedElapsed(s))
		if err != nil {
			return fmt.Errorf("cannot append reconstructed run %s to the index: %w", journal.id, err)
		}
		if len(line) > indexLineMax {
			// The bounded walks would skip this row, so appending it
			// lays down a run no listing can show. Refuse the row
			// (the journal still lists for this call); a later Close
			// row, without the rebuilt fields, is the one that lands.
			return fmt.Errorf("cannot append reconstructed run %s to the index: index row exceeds %d bytes", journal.id, indexLineMax)
		}
		lines = append(lines, append(line, '\n'))
		ids = append(ids, journal.id)
	}
	if len(lines) == 0 {
		return nil
	}
	if err := appendLinesLocked(lines...); err != nil {
		// Name the first id of the batch: the caller reports the tail
		// recovery as a unit, and no row of it landed (the append truncates
		// back on failure), so the next listing retries the whole batch.
		return fmt.Errorf("cannot append reconstructed run %s to the index: %w", ids[0], err)
	}
	cacheIndexIDs(ids)
	return nil
}

// cacheIndexSummaries parks the run ids of rows in one cache update,
// without materializing the id slice the []string form would need.
func cacheIndexSummaries(rows []Summary) {
	count := 0
	for _, row := range rows {
		if row.RunID != "" {
			count++
		}
	}
	cacheIndexAdd(func() int { return count }, func() {
		for _, row := range rows {
			if row.RunID != "" {
				cachedIndexState.ids[row.RunID] = struct{}{}
			}
		}
	})
}

// dedupeRunIDs keeps the first occurrence of each run id. Recent is newest
// first, so a Close row appended after a reconstructed one wins. A row with
// no run id is dropped: it violates the primary key decodeSummary now
// refuses, and keeping one here would re-admit it through any other caller.
func dedupeRunIDs(in []Summary) []Summary {
	if len(in) < 2 {
		return in
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]Summary, 0, len(in))
	for _, s := range in {
		if s.RunID == "" {
			continue
		}
		if _, ok := seen[s.RunID]; ok {
			continue
		}
		seen[s.RunID] = struct{}{}
		out = append(out, s)
	}
	return out
}

type namedJournal struct {
	id, path string
}

// allJournals is every run journal under runs/, newest first, one entry per
// run id.
//
// The order is by run id across the whole tree rather than by shard directory.
// A run id carries the UTC start its shard is named for, so a journal filed
// where the id does not say (a hand-named run, a tree rearranged by hand, a
// backup restored beside itself) would otherwise be listed at the position of
// the directory it happens to sit in, and `gauntlet runs` would print runs out
// of order with no way to say which is the newer one.
//
// An id is listed once however many files carry it. The run id is the key the
// index dedupes on and the file is opened by, so a second copy is one run: the
// listing, the keep window, and Inspect all count it once instead of spending
// a slot on a duplicate and printing the same run twice.
func allJournals() ([]namedJournal, error) {
	return allJournalsIn(runsDir())
}

func allJournalsIn(root string) ([]namedJournal, error) {
	rf, err := os.Open(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var shards []string
	var out []namedJournal
	var keys []runIDKey
	var unread []error
	for {
		entries, rerr := rf.ReadDir(128)
		for _, e := range entries {
			if e.IsDir() {
				shards = append(shards, e.Name())
				continue
			}
			if k, name, ok := validJournalEntryKey(root, e, &unread); ok {
				out = append(out, namedJournal{id: k.id, path: joinDirEntry(root, name)})
				keys = append(keys, k)
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				rf.Close()
				return nil, rerr
			}
			break
		}
		if len(entries) == 0 {
			break
		}
	}
	if cerr := rf.Close(); cerr != nil {
		return nil, cerr
	}
	for _, shard := range shards {
		dir := joinDirEntry(root, shard)
		df, oerr := os.Open(dir)
		if oerr != nil {
			unread = append(unread, oerr)
			continue
		}
		files, rerr := df.ReadDir(-1)
		cerr := df.Close()
		if rerr != nil {
			unread = append(unread, rerr)
			continue
		}
		if cerr != nil {
			unread = append(unread, cerr)
			continue
		}
		out = slices.Grow(out, len(files))
		keys = slices.Grow(keys, len(files))
		for _, f := range files {
			if k, name, ok := validJournalEntryKey(dir, f, &unread); ok {
				out = append(out, namedJournal{id: k.id, path: joinDirEntry(dir, name)})
				keys = append(keys, k)
			}
		}
	}
	return sortNewestFirstWithKeys(out, keys), errors.Join(unread...)
}

// sortNewestFirst orders journals newest first by run id, one entry per id.
// os.ReadDir is sorted by name and the sort is stable, so copies of one id
// that the preference cannot separate keep the order they were read in and
// the choice is the same on every machine. Keys are computed once per
// journal (see runIDKey): the comparator otherwise revalidates every stamp
// and reparses every pid on each of the O(n log n) compares.
func sortNewestFirst(out []namedJournal) []namedJournal {
	if len(out) == 0 {
		return out
	}
	keys := make([]runIDKey, len(out))
	for i, j := range out {
		keys[i] = keyOf(j.id)
	}
	return sortNewestFirstWithKeys(out, keys)
}

func sortNewestFirstWithKeys(out []namedJournal, keys []runIDKey) []namedJournal {
	if len(out) <= 1 {
		return out
	}
	// Preferences separate only copies of one id, and compare==0 holds only
	// for the same id (see runIDKey.compare), so prefs is allocated lazily on
	// the rare tie rather than for every listing.
	var prefs []int
	pref := func(i int) int {
		if prefs == nil {
			prefs = make([]int, len(out))
			for j := range prefs {
				prefs[j] = -1
			}
		}
		if prefs[i] < 0 {
			prefs[i] = journalPreferenceKey(keys[i], out[i].path)
		}
		return prefs[i]
	}
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int {
		if c := keys[b].compare(keys[a]); c != 0 {
			return c
		}
		return pref(a) - pref(b)
	})
	sorted := make([]namedJournal, len(out))
	for i, k := range idx {
		sorted[i] = out[k]
	}
	deduped := sorted[:0]
	for i, j := range sorted {
		if i > 0 && j.id == sorted[i-1].id {
			continue
		}
		deduped = append(deduped, j)
	}
	return deduped
}

// walkShards reads root itself, then each shard under it, in ReadDir order.
// A journal filed at the top of the tree is read once here rather than
// once per entry. readDir's errors are collected beside its batch: a shard
// the walk could not read is not a reason to throw the rest of the tree
// away, so the error travels back instead of replacing the batch.
func walkShards(root string, readDir func(string) ([]namedJournal, error)) ([]namedJournal, error) {
	rf, err := os.Open(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	// Collect shard names and top-level journals in one ReadDir pass, then
	// close root before descending into shards so only one fd is open at a
	// time and root is not opened/read twice.
	var shards []string
	var out []namedJournal
	var unread []error
	for {
		entries, rerr := rf.ReadDir(128)
		for _, e := range entries {
			if e.IsDir() {
				shards = append(shards, e.Name())
				continue
			}
			appendJournalEntry(root, e, &out, &unread)
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				rf.Close()
				return nil, rerr
			}
			break
		}
		if len(entries) == 0 {
			break
		}
	}
	if cerr := rf.Close(); cerr != nil {
		return nil, cerr
	}
	for _, name := range shards {
		batch, err := readDir(filepath.Join(root, name))
		if err != nil {
			unread = append(unread, err)
		}
		if len(out) == 0 {
			out = batch
		} else {
			out = append(out, batch...)
		}
	}
	if len(unread) > 0 {
		return out, errors.Join(unread...)
	}
	return out, nil
}

// streamJournals walks root's top-level journals and then each shard directory,
// invoking visit for every valid journal entry without materializing a
// whole-tree slice. When namesOnlyShards is true, shard directories are read
// with Readdirnames to avoid per-entry DirEntry allocations; callers using
// that mode must Lstat any surviving entries (fromShard == true) and fall back
// to namesOnlyShards == false if any survivor is a directory or fails Lstat.
func streamJournals(root string, namesOnlyShards bool, visit func(dir, name string, k runIDKey, fromShard bool)) error {
	rf, err := os.Open(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var shards []string
	var unread []error
	for {
		entries, rerr := rf.ReadDir(128)
		for _, e := range entries {
			if e.IsDir() {
				shards = append(shards, e.Name())
				continue
			}
			if k, name, ok := validJournalEntryKey(root, e, &unread); ok {
				visit(root, name, k, false)
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				rf.Close()
				return rerr
			}
			break
		}
		if len(entries) == 0 {
			break
		}
	}
	if cerr := rf.Close(); cerr != nil {
		return cerr
	}
	for _, shard := range shards {
		dir := joinDirEntry(root, shard)
		df, oerr := os.Open(dir)
		if oerr != nil {
			unread = append(unread, oerr)
			continue
		}
		var readErr error
		if namesOnlyShards {
			for {
				names, rerr := df.Readdirnames(256)
				for _, name := range names {
					if !strings.HasSuffix(name, ".jsonl") {
						continue
					}
					id := name[:len(name)-len(".jsonl")]
					if k, ok := parseJournalID(id); ok {
						visit(dir, name, k, true)
					}
				}
				if rerr != nil {
					if !errors.Is(rerr, io.EOF) {
						readErr = rerr
					}
					break
				}
				if len(names) == 0 {
					break
				}
			}
		} else {
			for {
				entries, rerr := df.ReadDir(256)
				for _, e := range entries {
					if k, name, ok := validJournalEntryKey(dir, e, &unread); ok {
						visit(dir, name, k, false)
					}
				}
				if rerr != nil {
					if !errors.Is(rerr, io.EOF) {
						readErr = rerr
					}
					break
				}
				if len(entries) == 0 {
					break
				}
			}
		}
		cerr := df.Close()
		if readErr != nil {
			unread = append(unread, readErr)
		} else if cerr != nil {
			unread = append(unread, cerr)
		}
	}
	return errors.Join(unread...)
}

// journalPreferenceKey ranks the copies of one run id: the one in the shard
// its id names, which is where Open, Restore, and the prune file a run, ahead
// of a stray filed beside it. It takes a key computed once for the entry: the
// stamp it carries is already validated, so a listing's tie path stamps the
// shard from it instead of revalidating per copy.
func journalPreferenceKey(k runIDKey, path string) int {
	return journalPreferenceKeyDir(k, filepath.Dir(path))
}

func journalPreferenceKeyDir(k runIDKey, dir string) int {
	if k.stamp != 0 {
		if shard := shardFromStamp(k.id[:runIDStampLen]); shard != "" &&
			filepath.Base(dir) == shard {
			return 0
		}
	}
	return 1
}

// validJournalEntry filters one directory entry, returning its run id and file
// name when it is a valid journal file, recording any fallback stat error in
// statErrs.
//
// A directory carrying a run id and a .jsonl suffix, which is what a
// repository volume holding a stray copy of one looks like, is not a journal.
// When the directory entry already carries a type, that settles the directory
// question without a stat: one syscall per journal was the listing's dominant
// cost on a large tree. Only an irregular entry (no type from readdir, for
// example on some network/FUSE mounts) falls back to the stat. A stat that
// fails is collected rather than silently dropped.
func validJournalEntry(dir string, f os.DirEntry, statErrs *[]error) (id, name string, ok bool) {
	name = f.Name()
	if !strings.HasSuffix(name, ".jsonl") {
		return "", "", false
	}
	id = name[:len(name)-len(".jsonl")]
	if !ValidRunID(id) {
		return "", "", false
	}
	if !validJournalEntryType(dir, name, f, statErrs) {
		return "", "", false
	}
	return id, name, true
}

func validJournalEntryKey(dir string, f os.DirEntry, statErrs *[]error) (k runIDKey, name string, ok bool) {
	name = f.Name()
	if !strings.HasSuffix(name, ".jsonl") {
		return runIDKey{}, "", false
	}
	id := name[:len(name)-len(".jsonl")]
	k, ok = parseJournalID(id)
	if !ok {
		return runIDKey{}, "", false
	}
	if !validJournalEntryType(dir, name, f, statErrs) {
		return runIDKey{}, "", false
	}
	return k, name, true
}

func validJournalEntryType(dir, name string, f os.DirEntry, statErrs *[]error) bool {
	typ := f.Type()
	switch {
	case typ.IsDir():
		return false
	case typ.IsRegular():
		return true
	default:
		fi, err := f.Info()
		if err != nil {
			*statErrs = append(*statErrs, fmt.Errorf("%s: %w", filepath.Join(dir, name), err))
			return false
		}
		return !fi.IsDir()
	}
}

func appendJournalEntry(dir string, f os.DirEntry, batch *[]namedJournal, statErrs *[]error) {
	if id, name, ok := validJournalEntry(dir, f, statErrs); ok {
		*batch = append(*batch, namedJournal{id: id, path: joinDirEntry(dir, name)})
	}
}

// joinDirEntry joins an already-clean directory path with a single DirEntry
// name without re-running filepath.Clean on every entry in a large shard.
func joinDirEntry(dir, name string) string {
	if dir == "" {
		return name
	}
	if dir[len(dir)-1] == os.PathSeparator {
		return dir + name
	}
	return dir + string(os.PathSeparator) + name
}

// journalsInDir returns one shard's journals, in the order the directory
// listed them. It does not sort: its callers order the whole tree by run id
// straight after, and runIDOrder (via keyOf) is expensive enough to be
// worth not spending twice on the same pair. Only a name ValidRunID accepts counts: an
// unvalidated stem in pruned/ would take a keep slot trimQuarantine unlinks
// by, and push a real quarantined run out. A read error is the caller's to report: a
// shard that cannot be listed is a finding, and a walk that swallowed it would
// report a tree that is merely short.
func journalsInDir(dir string) ([]namedJournal, error) {
	df, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	files, err := df.ReadDir(-1)
	cerr := df.Close()
	if err != nil {
		return nil, err
	}
	if cerr != nil {
		return nil, cerr
	}
	batch := make([]namedJournal, 0, len(files))
	var statErrs []error
	for _, f := range files {
		appendJournalEntry(dir, f, &batch, &statErrs)
	}
	if len(statErrs) > 0 {
		return batch, errors.Join(statErrs...)
	}
	return batch, nil
}

// newestJournal is the latest run file under runs/. It scans the tree once
// keeping the best entry under the listing's order (newest id, then the
// shard preference for copies of one id, then read order) instead of sorting
// every journal to name one: the recovery check asks this after every lock
// acquisition, on histories that only grow.
func newestJournal() (id, path string, ok bool, err error) {
	root := runsDir()
	id, path, ok, fallback, err := newestJournalPass(root, true)
	if !fallback {
		return id, path, ok, err
	}
	id, path, ok, _, err = newestJournalPass(root, false)
	return id, path, ok, err
}

func newestJournalPass(root string, namesOnlyShards bool) (id, path string, ok, fallback bool, err error) {
	var bestDir, bestName string
	bestKey := runIDKey{}
	bestPref := -1
	bestFromShard := false
	err = streamJournals(root, namesOnlyShards, func(dir, name string, k runIDKey, fromShard bool) {
		pref := -1
		if ok {
			if c := k.compare(bestKey); c < 0 {
				return
			} else if c == 0 {
				// Equal keys: only the shard preference can displace the
				// incumbent. The incumbent's read-order position wins ties
				// the preference cannot separate, as in allJournals.
				if bestPref < 0 {
					bestPref = journalPreferenceKeyDir(bestKey, bestDir)
				}
				pref = journalPreferenceKeyDir(k, dir)
				if pref >= bestPref {
					return
				}
			}
		}
		bestDir, bestName, bestKey, bestPref, bestFromShard, ok = dir, name, k, pref, fromShard, true
	})
	if !ok {
		return "", "", false, false, err
	}
	full := joinDirEntry(bestDir, bestName)
	if namesOnlyShards && bestFromShard {
		fi, lerr := os.Lstat(full)
		if lerr != nil || fi.IsDir() {
			return "", "", false, true, nil
		}
	}
	return bestKey.id, full, true, false, err
}

func listJournals() ([]namedJournal, error) {
	return listJournalsN(0)
}

// listJournalsN returns the newest n journals, newest first. n <= 0 means
// every journal, which is the walk the index rebuild uses.
func listJournalsN(n int) ([]namedJournal, error) {
	// Truncating the list does not make the entries the walk could not read
	// readable, so the report of them rides along with the shorter list.
	return newestFirstN(runsDir(), n)
}

// rebuildIndex rewrites index.jsonl from every run journal, oldest first, so
// a later Close still appends. Args, ExitCode, and Elapsed are on the index
// row alone (only Close writes them), so every rebuilt row carries them
// forward from the row the index already holds: the fold cannot reconstruct
// them, and dropping them would spend the only copy. A journal that cannot
// be read keeps its held row whole. The caller holds the index lock.
func rebuildIndex() (int, error) {
	journals, err := listJournals()
	if err != nil {
		return 0, err
	}
	held, err := readAllIndex()
	if err != nil {
		return 0, err
	}
	byID := make(map[string]Summary, len(held))
	for _, s := range held {
		if s.RunID != "" {
			byID[s.RunID] = s
		}
	}
	var unread []error
	rows := make([]Summary, 0, len(journals))
	for _, journal := range slices.Backward(journals) {
		s, err := summarizeFile(journal.id, journal.path)
		if err != nil {
			if prev, ok := byID[journal.id]; ok {
				prev.Path = journal.path
				rows = append(rows, prev)
				continue
			}
			// No row to keep and a journal that will not read: the run is
			// absent from the index this rebuild just rewrote, and returning
			// the count alone would say the rebuild was complete. The rows
			// that did read are still written, so one bad journal does not
			// throw the rest of the history away.
			unread = append(unread, fmt.Errorf("cannot read run %s: %w", journal.id, err))
			continue
		}
		if prev, ok := byID[s.RunID]; ok {
			// The journal fold rebuilds every counted field, but never
			// the three only Close wrote. Carry them from the held row
			// so a rebuild does not strip argv, exit code, and measured
			// elapsed from every readable run it rewrites.
			s.Args = prev.Args
			s.ExitCode = prev.ExitCode
			s.Elapsed = prev.Elapsed
		}
		rows = append(rows, s)
	}
	if len(rows) > 0 {
		if err := writeIndex(rows); err != nil {
			return 0, errors.Join(append([]error{err}, unread...)...)
		}
	}
	return len(rows), errors.Join(unread...)
}

// writeIndex replaces index.jsonl. The caller holds the index lock.
//
// run_id is the index's primary key, so the rewrite holds the constraint
// the append path holds by scanning: one row per run id, the last row for
// an id winning (rows arrive oldest first, the order readAllIndex and
// rebuildIndex produce), and no row at all for an empty id, which no
// listing can name and every later rewrite would otherwise copy forward.
func writeIndex(rows []Summary) error {
	last := make(map[string]int, len(rows))
	for i, s := range rows {
		if s.RunID != "" {
			last[s.RunID] = i
		}
	}
	return commitIndex(func(w io.Writer) error {
		for i, s := range rows {
			if s.RunID == "" || last[s.RunID] != i {
				continue
			}
			// The same bound appendIndexLocked holds, checked on the
			// encoded row: a rewrite must never lay down a row the
			// bounded walks would skip or refuse.
			line, err := json.Marshal(sanitizedElapsed(s))
			if err != nil {
				return err
			}
			if len(line) > indexLineMax {
				return fmt.Errorf("index row for %s exceeds %d bytes", s.RunID, indexLineMax)
			}
			if _, err := w.Write(append(line, '\n')); err != nil {
				return err
			}
		}
		return nil
	})
}

// commitIndex replaces index.jsonl with what write emits, through a temp file
// and a rename, so a reader sees either the whole old index or the whole new
// one. The rows are streamed rather than gathered, so a rewrite holds one
// buffer's worth of index instead of all of it. The caller holds the index
// lock.
func commitIndex(write func(io.Writer) error) error {
	if err := homeForWrite(); err != nil {
		return err
	}
	// The generation bump comes before the index rename, and a failure to
	// record it aborts the rewrite with the old index untouched. The other
	// order left a window — a crash, or a failed generation write, between
	// the rename and the bump — where the index already held the new rows
	// but every peer's parked ids still read as current against the old
	// counter: a dropped id trusted as present routes the next append to a
	// rewrite, and a kept id trusted as absent routes it to a plain append
	// beside its twin, two rows for one run. Bumping first makes the
	// failure direction safe instead: a counter ahead of the file is only a
	// cache miss every peer rescan recovers from, and a counter that
	// cannot be bumped means no rewrite lands at all.
	current, err := indexGeneration()
	if err != nil {
		return fmt.Errorf("cannot read index generation: %w", err)
	}
	// Saturate at MaxUint64 rather than wrap to 0, the value a missing or
	// unparsable counter reads as: a wrap would collide with a cache seeded
	// before any rewrite, and a stale id would survive it. At the ceiling
	// invalidation stops naming rewrites; it takes 2^64 rewrites to get there.
	next := current + 1
	if current == math.MaxUint64 {
		next = current
	}
	if err := writeIndexGeneration(next); err != nil {
		return fmt.Errorf("cannot record index generation: %w", err)
	}
	// One Home() for the cache stamp and for the target directory and the
	// index path it holds: WriteStreamAtomic joins dir with the index name,
	// so resolving the root once keeps the two spellings the same value and
	// pays one memo lookup instead of two.
	home := Home()
	cachedIndexState.Lock()
	cachedIndexState.gen = next
	cachedIndexState.genKnown = true
	cachedIndexState.ids = nil
	cachedIndexState.home = home
	cachedIndexState.Unlock()
	return gauntlethome.WriteStreamAtomic(home, ".index.jsonl-", filepath.Join(home, "index.jsonl"), 0o600, write)
}

// writeIndexGeneration records next as the index rewrite generation: the
// counter beside index.jsonl every process compares its parked ids
// against before trusting them. The write is tmp-plus-rename with the file
// and then the directory synced, the same shape commitIndex's index write
// takes, so the value a peer reads is whole or the previous one, never
// torn. The caller holds the index lock, which is what makes the fixed
// tmp name safe.
func writeIndexGeneration(next uint64) error {
	body := strconv.FormatUint(next, 10)
	genPath := indexGenPath()
	tmp := genPath + ".tmp"
	gf, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	if _, werr := gf.WriteString(body); werr != nil {
		_ = gf.Close()
		_ = os.Remove(tmp)
		return werr
	}
	if werr := gf.Sync(); werr != nil {
		_ = gf.Close()
		_ = os.Remove(tmp)
		return werr
	}
	if werr := gf.Close(); werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	if err := os.Rename(tmp, genPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return safefile.SyncDir(Home())
}

// indexEvent is the subset of a journal line summarizeFile reads. History
// decodes the narrower historyEvent instead. Extra fields are ignored,
// matching Events.
type indexEvent struct {
	Ev       string    `json:"ev"`
	TS       time.Time `json:"ts"`
	Dir      string    `json:"dir"`
	Review   string    `json:"review"`
	Branch   string    `json:"branch"`
	Status   string    `json:"status"`
	Loop     int       `json:"loop"`
	Ins      *int      `json:"ins"`
	Del      *int      `json:"del"`
	Tokens   int       `json:"tokens"`
	Thinking int       `json:"thinking"`
	Version  string    `json:"version"`
	Agents   []string  `json:"agents"`
}

// claim records which process took a layer key and when, so a later ending
// under the same key can be read as that claim arriving again or as work of its
// own. Both fields earn their place: the process is a boundary the journal
// records, and the instant separates two passes of one process, whose endings
// carry no field that tells them apart.
type claim struct {
	proc int
	at   time.Time
}

// layerKey names one published layer by what its merge or pull_request event
// carries: the directory, the loop, the review, and the branch the work landed
// on.
//
// A branch name is unique to a layer within a run, and a layer's publication
// can reach the journal twice (a hot-reload successor re-recording a layer its
// predecessor already published), so a repeated key is the same work counted a
// second time. The same key names both passes of a review scheduled twice, so
// an ending that finds the key claimed also reads the claim and tells a replay
// from a repeat (see summarizeFile).
type layerKey struct {
	dir, review, branch string
	loop                int
}

// historyEvent holds only the fields History inspects, avoiding the agent
// list allocations on each event line. The timestamp is one of them: it is
// what tells a replayed ending from a review scheduled twice.
type historyEvent struct {
	Ev     string    `json:"ev"`
	TS     time.Time `json:"ts"`
	Dir    string    `json:"dir"`
	Review string    `json:"review"`
	Branch string    `json:"branch"`
	Status string    `json:"status"`
	Loop   int       `json:"loop"`
	Ins    int       `json:"ins"`
	Del    int       `json:"del"`
	// PromptSHA is set on the ending of a review that launched.
	PromptSHA string `json:"prompt_sha256"`
}

// maxPlausibleCount bounds one counted figure read out of a journal, and the
// running total it is added into. The agent, git, and stream paths all bound
// theirs for the same reason: a journal is a file the tool reads, and one
// number in it is whatever the bytes held. The value is the one
// agent.maxPlausible and gitx.maxPlausibleCount already use, so a run's line
// count is bounded the same way whichever path recorded it. It is an int64 so
// the constant fits every word size: as an untyped 1<<40 compared against an
// int it does not compile on a 32-bit target, where no count reaches it.
const maxPlausibleCount int64 = 1 << 40

// maxInt64 is math.MaxInt widened once: comparing the constant bound against
// an untyped MaxInt is a constant comparison, and on a 32-bit target the
// bound overflows int before the branch can be taken.
var maxInt64 int64 = math.MaxInt

// maxPlausibleCountValue is the bound as a value: int(constant) is a constant
// conversion the compiler rejects on a 32-bit target even in a dead branch,
// where converting the variable is a defined value conversion.
var maxPlausibleCountValue int64 = maxPlausibleCount

// plausibleCount is maxPlausibleCount as an int, for the totals that are ints.
// Where int never reaches the bound the cap is MaxInt, which is the same
// refusal: nothing past it is a count a 32-bit total could hold anyway.
func plausibleCount() int {
	if maxInt64 >= maxPlausibleCount {
		return int(maxPlausibleCountValue)
	}
	return math.MaxInt
}

// plausibleCountCached is plausibleCount() evaluated once: maxInt64 and
// maxPlausibleCountValue are set at init and never written, so the branch
// and conversion are the same on every call and recomputing them per
// counted figure — summarizeFile calls addCount per event line — is
// invariant work.
var plausibleCountCached = plausibleCount()

// count reads one counted figure as a measurement or as zero. A figure past
// the bound, and a negative one, are not counts: a git diff has no such line
// count, and reading one as a number is what makes the sum that follows wrap.
// It is applied where a figure is about to be summed, never on the way in, so
// the decoded event is the one the journal wrote.
func count(v int) int {
	if v <= 0 || int64(v) > maxPlausibleCount {
		return 0
	}
	return v
}

// addCount folds one counted figure into a running total, and holds the total
// at the bound rather than letting it wrap. The totals land in the summary
// index and are printed from there, so an int64 that carried past its end
// reports a run that deleted a negative number of lines, and the pairing that
// decides whether a review changed anything reads it as no change at all.
// A negative accumulator reads as zero and takes the addend, as the
// runner's bounded totals read the same pair.
func addCount(total *int, add int) {
	add = count(add)
	if add == 0 {
		return
	}
	if *total <= 0 {
		*total = add
		return
	}
	cap := plausibleCountCached
	if *total > cap-add {
		*total = cap
		return
	}
	*total += add
}

// lines unwraps a counted line delta. An absent field is zero here and
// distinct in LinesMeasured, so "not attributed" never sums as "no change".
// The value is what the line held; what may be counted of it is addCount's.
func lines(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

var dirJSON = []byte(`"dir":"`)

type summarizeAction uint8

const (
	summarizeSkip summarizeAction = iota
	summarizeTSDir
	summarizeDecode
)

// classifySummarizeLine decides in a single pass whether a journal line can be
// skipped, read only for ts/dir, or must go to full JSON decoding. Anchored
// kinds decide by prefix with zero string allocations; lines without an
// anchored `"ev":"` field fall back to whole-line scans so hand-written lines
// still reach the decoder.
func classifySummarizeLine(line []byte) summarizeAction {
	if _, after, ok := bytes.Cut(line, evJSON); ok {
		if bytes.HasPrefix(after, reviewEndJSON[1:]) ||
			bytes.HasPrefix(after, mergeJSON[1:]) ||
			bytes.HasPrefix(after, pullRequestJSON[1:]) ||
			bytes.HasPrefix(after, runStartJSON[1:]) ||
			bytes.HasPrefix(after, loopEndJSON[1:]) {
			return summarizeDecode
		}
		if bytes.Contains(after, summarizeTSJSON) {
			return summarizeTSDir
		}
		return summarizeSkip
	}
	if bytes.Contains(line, reviewEndJSON) || bytes.Contains(line, mergeJSON) ||
		bytes.Contains(line, pullRequestJSON) || bytes.Contains(line, runStartJSON) ||
		bytes.Contains(line, loopEndJSON) || bytes.Contains(line, summarizeTSJSON) {
		return summarizeDecode
	}
	return summarizeSkip
}

func parse2Digits(a, b byte) (int, bool) {
	if a < '0' || a > '9' || b < '0' || b > '9' {
		return 0, false
	}
	return int(a-'0')*10 + int(b-'0'), true
}

// isValidRFC3339Nano reports whether b is a valid, non-zero RFC3339Nano
// timestamp that time.Parse(time.RFC3339Nano, string(b)) is guaranteed to
// accept. Any unusual or invalid input returns false so the caller falls back
// to time.Parse directly.
func isValidRFC3339Nano(b []byte) bool {
	if len(b) < 20 || b[4] != '-' || b[7] != '-' || b[10] != 'T' || b[13] != ':' || b[16] != ':' {
		return false
	}
	yHi, ok1 := parse2Digits(b[0], b[1])
	yLo, ok2 := parse2Digits(b[2], b[3])
	y := yHi*100 + yLo
	if !ok1 || !ok2 || y < 2 {
		return false
	}
	mo, ok := parse2Digits(b[5], b[6])
	if !ok || mo < 1 || mo > 12 {
		return false
	}
	d, ok := parse2Digits(b[8], b[9])
	if !ok || d < 1 {
		return false
	}
	maxDay := 31
	switch mo {
	case 4, 6, 9, 11:
		maxDay = 30
	case 2:
		if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
			maxDay = 29
		} else {
			maxDay = 28
		}
	}
	if d > maxDay {
		return false
	}
	h, ok := parse2Digits(b[11], b[12])
	if !ok || h > 23 {
		return false
	}
	mi, ok := parse2Digits(b[14], b[15])
	if !ok || mi > 59 {
		return false
	}
	se, ok := parse2Digits(b[17], b[18])
	if !ok || se > 59 {
		return false
	}
	i := 19
	if b[i] == '.' {
		i++
		start := i
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			i++
		}
		if i == start || i-start > 9 || i >= len(b) {
			return false
		}
	}
	switch len(b) - i {
	case 1:
		return b[i] == 'Z'
	case 6:
		if (b[i] != '+' && b[i] != '-') || b[i+3] != ':' {
			return false
		}
		tzH, ok1 := parse2Digits(b[i+1], b[i+2])
		tzM, ok2 := parse2Digits(b[i+4], b[i+5])
		return ok1 && ok2 && tzH <= 23 && tzM <= 59
	default:
		return false
	}
}

// summarizeFile rebuilds a Summary from one run's event stream. Args,
// ExitCode, and Elapsed are not on the events, so they stay absent rather
// than zero: only Close knows them.
//
// The line totals are the sum over layers, not over publications: a merge or
// pull_request event repeated in one stream counts once, the way History
// counts one run per review. A review_end repeated in one stream counts once
// too, for the same reason: a review that ends twice in a loop and a lane is
// one review, and a run that resumed under a restarted loop number replays
// those keys. Loops are the exception and are counted as they arrive: a
// successor restarts numbering at 1, and the run really did stop and start
// again.
func summarizeFile(runID, path string) (Summary, error) {
	s := Summary{RunID: runID, Path: path}
	// safefile.OpenRead, not os.Open: the listing that produced path filters on the
	// suffix and the run id only, so a FIFO planted at a run id's name opens
	// for reading and blocks until a writer appears, which for a planted node
	// is never, and the suggester and the run listing wait on it. A symlink
	// is refused for the same reason the write side refuses one.
	f, _, err := safefile.OpenRead(path)
	if err != nil {
		return Summary{}, err
	}
	defer f.Close()
	seenDir := map[string]bool{}
	counted := map[layerKey]bool{}
	// ended maps a key to the process and instant of the ending that claimed
	// it, so a repeat can be read against the one it repeats.
	ended := map[layerKey]claim{}
	// proc counts the processes that have written to this journal, one per
	// run_start. It is the boundary a replayed ending crosses: a hot-reload
	// successor appends its own run_start before it re-runs what its
	// predecessor was interrupted on.
	proc := 0
	var lastTS time.Time
	var lastTSBuf []byte
	// scanJournalLines, not a Scanner: one oversized line (a journal
	// written before the writer held the bound, or by hand) is skipped
	// whole rather than refusing the run, so its later events still fold.
	scanErr := scanJournalLines(f, func(line []byte) bool {
		switch classifySummarizeLine(line) {
		case summarizeSkip:
			return true
		case summarizeTSDir:
			// A line whose kind the fold does not read contributes only its
			// timestamp (Start/End) and dir, read here without a full decode.
			// Valid RFC3339Nano timestamps after s.Start is set are kept raw
			// and parsed once at EOF; invalid timestamps fall back to
			// time.Parse and drop the line just like a failed decode.
			var tsRaw []byte
			var tsParsed time.Time
			hasTS := false
			if _, after, ok := bytes.Cut(line, summarizeTSJSON); ok {
				before, _, ok := bytes.Cut(after, []byte{'"'})
				if !ok {
					return true
				}
				raw := before
				if isValidRFC3339Nano(raw) {
					if s.Start.IsZero() {
						t, err := time.Parse(time.RFC3339Nano, string(raw))
						if err != nil {
							return true
						}
						tsParsed = t
					} else {
						tsRaw = raw
					}
					hasTS = true
				} else {
					t, err := time.Parse(time.RFC3339Nano, string(raw))
					if err != nil {
						return true // a bad timestamp made the decode fail too
					}
					tsParsed = t
					hasTS = true
				}
			}
			var dirRaw []byte
			var dirStr string
			if _, after, ok := bytes.Cut(line, dirJSON); ok {
				if before, _, ok := bytes.Cut(after, []byte{'"'}); ok {
					before := before
					if bytes.IndexByte(before, '\\') < 0 {
						dirRaw = before
					} else {
						var e indexEvent
						if err := json.Unmarshal(line, &e); err != nil {
							return true
						}
						dirStr = e.Dir
					}
				}
			}
			if hasTS {
				if len(tsRaw) > 0 {
					lastTSBuf = append(lastTSBuf[:0], tsRaw...)
				} else if !tsParsed.IsZero() {
					if s.Start.IsZero() {
						s.Start = tsParsed
					}
					lastTS = tsParsed
					lastTSBuf = lastTSBuf[:0]
				}
			}
			if len(dirRaw) > 0 {
				if !seenDir[string(dirRaw)] {
					dir := string(dirRaw)
					seenDir[dir] = true
					s.Dirs = append(s.Dirs, dir)
				}
			} else if dirStr != "" && !seenDir[dirStr] {
				seenDir[dirStr] = true
				s.Dirs = append(s.Dirs, dirStr)
			}
			return true
		}
		var e indexEvent
		if err := json.Unmarshal(line, &e); err != nil {
			return true
		}
		if !e.TS.IsZero() {
			if s.Start.IsZero() {
				s.Start = e.TS
			}
			lastTS = e.TS
			lastTSBuf = lastTSBuf[:0]
		}
		if e.Dir != "" && !seenDir[e.Dir] {
			seenDir[e.Dir] = true
			s.Dirs = append(s.Dirs, e.Dir)
		}
		switch e.Ev {
		case "loop_end":
			// Saturating, like addCount below: a journal is a file this tool
			// reads, and a stream repeating loop_end past MaxInt would wrap
			// the tally negative, where clampCounts on read would then zero
			// a run that plainly looped. Holding at the ceiling keeps the
			// figure a count either way.
			if s.Loops < math.MaxInt {
				s.Loops++
			}
		case "run_start":
			// A run_start opens a process, and the counter is what tells an
			// ending a successor re-wrote from one its predecessor wrote.
			if proc < math.MaxInt {
				proc++
			}
			if s.Version == "" {
				s.Version = e.Version
			}
			if len(s.Agents) == 0 {
				s.Agents = append([]string(nil), e.Agents...)
			}
		case "review_end":
			// The directory, the loop, the review, and the lane that ran it
			// name one execution of a review, and two different things can
			// arrive under that one name.
			//
			// A hot-reload successor restarts loop numbering at 1 and re-runs
			// what its predecessor was interrupted on, repeating every field
			// of this key: counting it twice would report one review as two,
			// and double its tokens and lines against the run's budget and
			// its exit code. A review scheduled twice is weight, though, and
			// its second pass is a launch of its own that happens to share
			// every field of this key with the first.
			//
			// The two are told apart by the process that wrote the ending and
			// by when. A replay is a key an earlier process already claimed:
			// the successor re-ran what its predecessor was interrupted on, so
			// the same key arrives again from a process of its own. A weighted
			// pass is a launch inside the process already running, and a
			// launch that happened afterwards is stamped later, which is the
			// only thing that can tell two passes of an in-place review
			// apart: they share a directory, a loop, a review, and an empty
			// branch.
			//
			// A journal carrying no run_start has no process boundary, so the
			// instant is all it has, and a line carrying no instant is read as
			// the replay, which is the reading that never over-counts a run. A
			// clock coarse enough to stamp two passes alike reads the same
			// way, which costs one repeat and never a whole run.
			//
			// Unlike a publication, the key is claimed unconditionally,
			// because a review that did not finish cleanly still finished.
			key := layerKey{dir: e.Dir, review: e.Review, branch: e.Branch, loop: e.Loop}
			if had, seen := ended[key]; seen &&
				(had.proc != proc || !e.TS.After(had.at)) {
				break
			}
			ended[key] = claim{proc: proc, at: e.TS}
			// Saturating increments, for the same reason as Loops above and
			// addCount: the buckets must always sum to Reviews, and a plain
			// ++ past MaxInt wraps one negative while the others stay, so
			// the row stops reconciling and reads as a corrupt tally on
			// every later listing. At the ceiling the review is counted in
			// neither, which is the smaller lie a saturated stream can tell.
			if s.Reviews < math.MaxInt {
				s.Reviews++
			}
			switch e.Status {
			case "ok":
				if s.OK < math.MaxInt {
					s.OK++
				}
			case "fail":
				if s.Failed < math.MaxInt {
					s.Failed++
				}
			case "timeout":
				// A deadline is not an agent failure. The row this rebuild writes
				// is what a later listing reads, so folding the two here would put
				// the loss back into every index this build repairs.
				if s.Timeouts < math.MaxInt {
					s.Timeouts++
				}
			case "skipped":
				if s.Skipped < math.MaxInt {
					s.Skipped++
				}
			case "conflict":
				if s.Conflicts < math.MaxInt {
					s.Conflicts++
				}
			case "interrupted":
				if s.Interrupted < math.MaxInt {
					s.Interrupted++
				}
			default:
				// A status this build does not know, and a status that is
				// not there at all: an ending cut short, or one an older
				// build wrote before it named the outcome. Neither is a
				// pass. The runner's own tally skips a status it has none
				// of, and a row claiming the review passed where the run
				// counted nothing is the one reading that overstates a
				// result. The switch has to account for every review it
				// counts, or the FAILED column stops explaining the run's
				// exit code, so an unreported one lands in `other` beside
				// the unrecognized ones rather than in `ok`.
				if s.Other < math.MaxInt {
					s.Other++
				}
			}
			addCount(&s.Ins, lines(e.Ins))
			addCount(&s.Del, lines(e.Del))
			// An isolated review publishes its own diffstat on review_end
			// *and* on the merge (or pull_request) that landed it: the two
			// are the same figures under one key. Claim the key here so the
			// publication below adds nothing for a diff this ending already
			// counted. A review_end carrying no counts claims none, which is
			// what keeps the sequential shape, where only the publication
			// carries them, counted exactly once.
			if e.Ins != nil || e.Del != nil {
				counted[key] = true
			}
			addCount(&s.Tokens, e.Tokens)
			// Thinking is a share of this ending's tokens, so it is
			// bounded by them before it is folded: summed raw, one
			// ending reporting more thinking than tokens (a split that
			// does not add up, from an agent or a damaged journal) would
			// leave the row with Thinking > Tokens, and clampCounts on
			// the way into the index would then re-read the part as the
			// whole on every later listing. Bounding per ending keeps
			// the row's invariant without inventing tokens the ending
			// did not report.
			addCount(&s.Thinking, min(count(e.Thinking), count(e.Tokens)))
		case "merge", "pull_request":
			// A layer's counts are added once, keyed by the branch its work
			// landed on. A publication that reaches the journal twice (a
			// hot-reload successor re-recording a layer its predecessor
			// already published) repeats every field the key is built from,
			// and summing it twice would report one diff as two and leave the
			// summary reconciling against nothing. An event carrying no counts
			// claims none, so it never keeps a counted one out, and neither
			// does one whose review's own ending already carried them.
			key := layerKey{dir: e.Dir, review: e.Review, branch: e.Branch, loop: e.Loop}
			if counted[key] {
				break
			}
			if e.Ins != nil || e.Del != nil {
				counted[key] = true
			}
			addCount(&s.Ins, lines(e.Ins))
			addCount(&s.Del, lines(e.Del))
		}
		s.LinesMeasured = s.LinesMeasured || e.Ins != nil || e.Del != nil
		return true
	})
	if scanErr != nil {
		return Summary{}, scanErr
	}
	if len(lastTSBuf) > 0 {
		if t, err := time.Parse(time.RFC3339Nano, string(lastTSBuf)); err == nil {
			lastTS = t
		}
	}
	s.End = lastTS
	// A journal with no dir-carrying line (empty, or crashed before its
	// first event) folds to no dirs: name that as an empty list, not the
	// null a nil slice marshals to. Dirs is the one Summary list field
	// without omitempty, so every row this rebuild writes carries it, and
	// a consumer reading dirs as []string meets one shape per field.
	if s.Dirs == nil {
		s.Dirs = []string{}
	}
	return s, nil
}

// recentChunk is the first slice taken from the end of the index: a few
// hundred runs at ~300 bytes each, so most installs never read twice.
const recentChunk = 256 << 10

// maxTailHint bounds the slice parseTail reserves up front. n is a caller's
// listing limit, and --limit has no upper bound, so reserving n Summary values
// (a few hundred bytes each) made `runs --limit 100000000` reserve gigabytes
// for an index holding a handful of rows. The cap is a hint, not a limit:
// append grows the slice to whatever the index really holds.
const maxTailHint = 1024

// parseTail parses newline-delimited summaries out of data, newest last,
// returning up to n of them newest first. dropFirst says whether the head of
// data may cut a line in half (it does whenever the slice starts past byte 0).
//
// Lines are walked from the end of the buffer so a listing of n runs parses
// n of them, not every line the slice happens to hold. The contract matches
// splitting on '\n' and dropping a truncated head line: FuzzParseTail is the
// oracle.
func parseTail(data []byte, dropFirst bool, n int) (out []Summary, enough bool) {
	if n <= 0 {
		return nil, false // up to zero entries is no entries
	}
	out = make([]Summary, 0, min(n, maxTailHint))
	end := len(data)
	for end >= 0 {
		start := 0
		if i := bytes.LastIndexByte(data[:end], '\n'); i >= 0 {
			start = i + 1
		}
		// A slice that did not begin at byte 0 may start inside a line;
		// that first record is incomplete and must not be parsed.
		if !(dropFirst && start == 0) {
			line := bytes.TrimSpace(data[start:end])
			if len(line) > 0 {
				s, ok := decodeSummary(line)
				if ok {
					out = append(out, s)
					if len(out) == n {
						return out, true
					}
				}
			}
		}
		if start == 0 {
			break
		}
		end = start - 1
	}
	return out, false
}
