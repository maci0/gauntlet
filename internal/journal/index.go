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
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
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
// probeJournal, which needs an exclusive lock, so one writer never blocks
// another and a prune still sees every one of them.
//
// A filesystem that does not implement flock takes no lock, and the journal is
// written all the same. No prune runs there: it needs the index lock, which
// that filesystem refuses too.
func lockWriter(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
}

// openStreams is the journal files this process has open for writing, and
// probeJournal consults it because the kernel cannot be asked the question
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

func holdsStream(path string) bool { return streamHandles(path) > 0 }

func streamHandles(path string) int {
	openStreams.Lock()
	defer openStreams.Unlock()
	return openStreams.byPath[path]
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
// A tree restored under a path whose ancestor is a link (/var on macOS, the
// system temporary directory, a home directory that is itself a link) holds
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
	return withIndexLockIn(indexLockWait, fn)
}

// withIndexLockIn gives up on a lock another process holds after wait, with an
// error that is syscall.EWOULDBLOCK.
func withIndexLockIn(wait time.Duration, fn func() error) error {
	if err := homeForWrite(); err != nil {
		return err
	}
	f, _, err := safefile.Open(indexLockPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	// Closing the descriptor releases the lock.
	defer f.Close()
	if err := lockIndex(int(f.Fd()), wait, nil, nil); err != nil {
		return err
	}
	return fn()
}

func appendIndex(s Summary) error {
	return withIndexLock(func() error {
		return appendIndexLocked(s)
	})
}

// marshalIndexLine encodes s as one bounded, newline-terminated index row.
// A row past indexLineMax (an argv grown multi-megabyte) would be skipped by
// every reader that honours the bound, so refusing it here keeps every write
// path (appendIndexLocked, recoverIndexLocked, writeIndex) on the same bound.
func marshalIndexLine(s Summary) ([]byte, error) {
	line, err := json.Marshal(struct {
		Summary
		JournalSize *int64 `json:"journal_size,omitempty"`
	}{sanitizedElapsed(s), s.journalSize})
	if err != nil {
		return nil, err
	}
	if len(line) > indexLineMax {
		return nil, fmt.Errorf("index row for %s exceeds %d bytes", s.RunID, indexLineMax)
	}
	return append(line, '\n'), nil
}

// appendIndexLocked files one run's row. The run id is the key, and a run can
// reach an ending twice: the process that owns it Closes, while another one
// reading the history meanwhile reconstructs the row from the journal on disk.
// A row already naming the run is dropped and the new one written after the
// rest, so the index holds one row per run however often the ending arrives.
// The caller holds the index lock.
func appendIndexLocked(s Summary) (err error) {
	// A row naming no run can never be listed, deduplicated, or pruned.
	if s.RunID == "" {
		return errors.New("index row has no run id")
	}
	line, err := marshalIndexLine(s)
	if err != nil {
		return err
	}
	f, created, err := openIndexForAppend()
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
	}()
	if created {
		return appendToOpenLocked(f, true, func(w io.Writer) error {
			_, err := w.Write(line)
			return err
		})
	}
	needle := runIDNeedle(s.RunID)
	named, err := containsNeedle(f, needle)
	if err != nil {
		return err
	}
	if !named {
		return appendToOpenLocked(f, false, func(w io.Writer) error {
			_, err := w.Write(line)
			return err
		})
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	err = replaceRowFromLocked(f, s.RunID, needle, line)
	cerr := f.Close()
	f = nil
	if err == nil {
		err = cerr
	}
	return err
}

// replaceRowLocked rewrites the index without the rows naming runID and with
// line, nil for none, after the rest. The caller holds the index lock.
func replaceRowLocked(runID string, line []byte) error {
	f, _, err := safefile.OpenRead(indexPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	return replaceRowFromLocked(f, runID, runIDNeedle(runID), line)
}

func replaceRowFromLocked(r io.Reader, runID string, needle, line []byte) error {
	return commitIndex(func(w io.Writer) error {
		var werr error
		err := scanLines(r, indexLineMax, func(row []byte) bool {
			if !namesRun(row, needle, runID) {
				werr = writeLine(w, row)
			}
			return werr == nil
		})
		if err := cmp.Or(werr, err); err != nil {
			return err
		}
		_, err = w.Write(line)
		return err
	})
}

// appendRowsLocked appends the marshalled, newline-terminated index rows write
// produces and syncs once. No row may name a run the index already holds.
func appendRowsLocked(write func(io.Writer) error) (err error) {
	f, created, err := openIndexForAppend()
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	return appendToOpenLocked(f, created, write)
}

func appendToOpenLocked(f *os.File, created bool, write func(io.Writer) error) error {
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
	if err := write(f); err != nil {
		return errors.Join(err, f.Truncate(end))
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
	// RDWR, not WRONLY: appendIndexLocked reads the last byte back to spot
	// a fragment a killed append left unterminated, before it writes.
	return openOrCreateAppend(indexPath(), os.O_RDWR|os.O_APPEND)
}

// indexNamesRun reports whether the index may hold a row for runID. A missing
// index holds none: the first run of an install has no index yet.
//
// It searches the raw bytes, since a Close asks this once per run and the
// answer is almost always no. A row whose bytes merely contain the id's
// spelling reads as a yes, which costs its caller a rewrite that keeps that
// row, never the row itself.
func indexNamesRun(runID string) (bool, error) {
	// safefile.OpenRead, not os.Open: the state root is beside the reviewed tree
	// whenever GAUNTLET_HOME is unusable and no HOME resolves, and a planted
	// FIFO named index.jsonl otherwise blocks every run's Close on an open
	// that waits for a writer who never comes.
	f, _, err := safefile.OpenRead(indexPath())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	return containsNeedle(f, runIDNeedle(runID))
}

// containsNeedle reports whether r holds needle.
func containsNeedle(r io.Reader, needle []byte) (bool, error) {
	br := borrowReader(r)
	defer returnReader(br)
	if len(needle) > br.Size() {
		br = bufio.NewReaderSize(r, 2*len(needle))
	}
	for {
		chunk, err := br.Peek(br.Size())
		if bytes.Contains(chunk, needle) {
			return true, nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return false, err
		}
		// The end of the chunk stays: the needle can begin there.
		_, _ = br.Discard(len(chunk) - len(needle) + 1)
	}
}

// runIDNeedle is how a marshalled row spells its run id. The same bytes cannot
// sit inside another string of the row, where json escapes the quotes.
func runIDNeedle(runID string) []byte {
	if ValidRunID(runID) {
		return []byte(`"run_id":"` + runID + `"`) // nothing to escape
	}
	id, _ := json.Marshal(runID) // a string always marshals
	return append([]byte(`"run_id":`), id...)
}

var newline = []byte{'\n'}

func writeLine(w io.Writer, line []byte) error {
	if _, err := w.Write(line); err != nil {
		return err
	}
	_, err := w.Write(newline)
	return err
}

// namesRun reports whether one raw index line names runID. A line that does
// not decode, or carries no id, names nothing: the index is a convenience
// log, and a mangled row is not this run's to delete. The needle is a
// prefilter, so only a line that could hold the id is decoded.
func namesRun(line, needle []byte, runID string) bool {
	return bytes.Contains(line, needle) && rowRunID(line) == runID
}

var runIDJSON = []byte(`{"run_id":"`)

// rowRunID decodes only the run id of an index line, "" when it has none. A row
// the CLI wrote opens with its id, so all that is left is to check that the
// line is whole.
func rowRunID(line []byte) string {
	if after, ok := bytes.CutPrefix(line, runIDJSON); ok && json.Valid(line) {
		if id, _, _ := bytes.Cut(after, []byte{'"'}); bytes.IndexByte(id, '\\') < 0 {
			return string(id)
		}
	}
	var row struct {
		RunID string `json:"run_id"`
	}
	if json.Unmarshal(line, &row) != nil {
		return ""
	}
	return row.RunID
}

// indexBufBytes sizes the buffers the index and the journals are streamed
// through: a row or an event is a few hundred bytes.
const indexBufBytes = 64 << 10

var lineReaders = sync.Pool{New: func() any {
	return bufio.NewReaderSize(nil, indexBufBytes)
}}

func borrowReader(r io.Reader) *bufio.Reader {
	br := lineReaders.Get().(*bufio.Reader)
	br.Reset(r)
	return br
}

func returnReader(br *bufio.Reader) {
	br.Reset(nil)
	lineReaders.Put(br)
}

// scanLines hands visit each non-empty line of r, its trailing whitespace cut,
// until visit returns false. A line longer than maxLen is passed over whole
// rather than ending the walk, so one corrupt line cannot hide the ones after
// it. The slice is reused, so a visitor that keeps a line has to copy it.
func scanLines(r io.Reader, maxLen int, visit func([]byte) bool) error {
	br := borrowReader(r)
	defer returnReader(br)
	var long []byte
	for {
		line, err := br.ReadSlice('\n')
		over := false
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long[:0], line...)
			for errors.Is(err, bufio.ErrBufferFull) {
				line, err = br.ReadSlice('\n')
				if over = over || len(long)+len(line) > maxLen+len("\n"); !over {
					long = append(long, line...)
				}
			}
			line = long
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		line = bytes.TrimRight(line, " \t\r\n")
		if !over && len(line) > 0 && !visit(line) {
			return nil
		}
		if err != nil {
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
func (j *Journal) CloseQuiet() error { return j.closeQuiet(false) }

// Abandon is CloseQuiet for a run refused before it started. A journal this
// process created and recorded nothing in goes with it, so no listing names a
// run that never was.
func (j *Journal) Abandon() error { return j.closeQuiet(true) }

func (j *Journal) closeQuiet(abandoned bool) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if abandoned && !j.closed && j.created && j.err == nil && len(j.w.buf) == 0 {
		j.discardEmptyLocked()
	}
	j.closeFileLocked()
	return j.formatErrLocked()
}

// discardEmptyLocked removes the open journal file while it is empty, with the
// row a listing may have given it. It is left alone when another handle writes
// or probes it, when a peer holds the index, or when the row cannot be dropped:
// the run then lists as one that recorded nothing. The day directory stays,
// since a run starting now may be about to create its journal there.
func (j *Journal) discardEmptyLocked() {
	_ = withIndexLockIn(0, func() error {
		if streamHandles(j.path) > 1 {
			return nil
		}
		// The shared lock lockWriter took becomes exclusive, until the close.
		if err := syscall.Flock(int(j.f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return err
		}
		if fi, err := j.f.Stat(); err != nil || fi.Size() > 0 {
			return err
		}
		if named, err := indexNamesRun(j.runID); err != nil {
			return err
		} else if named {
			if err := replaceRowLocked(j.runID, nil); err != nil {
				return err
			}
		}
		return os.Remove(j.path)
	})
}

// SeedError records a failure from a predecessor process's journal stream
// into this one, so this run's Close names the whole run's loss rather
// than only what this process dropped. A hot reload hands its quiet-close
// failure to its successor this way: the events are gone either way, and
// the summary that reads as complete without saying so is the failure.
// The first failure wins, matching Write and Flush. This process's own events
// still land: the loss was another process's stream, not this one.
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
	j.dropped = satAddPos(j.dropped, dropped)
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
	j.breakLocked(j.w.Flush())
	j.dropped = satAddPos(j.dropped, bytes.Count(j.w.buf, []byte{'\n'})) // what it could not write
	j.breakLocked(j.f.Sync())
	j.breakLocked(j.f.Close())
}

// Recent returns the newest n runs, newest first. The journals under runs/ say
// which runs those are, and the index what each one did, so listing runs costs
// what the listing shows rather than reading every journal ever recorded.
//
// A run of the page the index does not name (its process flushed events and
// died before Close, or is still running) is folded from its journal, and so is
// one that was still going when its row was reconstructed, once the journal has
// grown. A reconstructed row has no Args, ExitCode, or Elapsed: only Close
// records those.
//
// The listing then appends every run the index lacks, page or not, to spare the
// next one the work. It shows the same runs without, so a peer that holds the
// index is not waited for, and an index that cannot be written is only an error
// when the newest run is what it lacks: it no longer takes new runs.
//
// A truncated or partly corrupt index yields what could be parsed rather than
// an error: this is a convenience log, not a ledger.
func Recent(n int) ([]Summary, error) {
	if n <= 0 {
		return nil, nil
	}
	// Every failure below is reported beside the listing, never in place of
	// it: a journal, a shard, or an index that cannot be read leaves the other
	// runs just as real, and dropping the whole listing names one bad entry as
	// if no run had ever happened.
	want, walkErr := newestFirstN(runsDir(), n)
	if len(want) == 0 {
		// No journals: the index is the listing, as tests and a
		// hand-written index rely on.
		rows, err := readIndex(n)
		return rows, errors.Join(walkErr, err)
	}
	return listRuns(want, walkErr)
}

// listRuns is Recent's listing of the runs its walk found, which ended in
// walkErr. One whose journal is gone by now has left the listing.
func listRuns(want []namedJournal, walkErr error) ([]Summary, error) {
	rows, err := indexLookup(want)
	problems := []error{walkErr, err}
	out := make([]Summary, 0, len(want))
	missing := map[string]Summary{}
	for _, j := range want {
		s, ok := rows[j.id]
		if !ok || s.outgrown(j.path()) {
			fresh, err := summarizeFile(j.id, j.path())
			switch {
			case errors.Is(err, fs.ErrNotExist):
				ok = false
			case err != nil:
				problems = append(problems, fmt.Errorf("cannot read run %s: %w", j.id, err))
			case ok:
				s = fresh
			default:
				s, ok, missing[j.id] = fresh, true, fresh
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	// A tree or an index that cannot be read whole does not say what is missing.
	if len(missing) > 0 && walkErr == nil && err == nil {
		err := withIndexLockIn(0, func() error { return recoverIndexLocked(missing) })
		if _, newest := missing[want[0].id]; newest && err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
			problems = append(problems, fmt.Errorf("cannot add run %s to the index: %w", want[0].id, err))
		}
	}
	return out, errors.Join(problems...)
}

// readIndex returns the newest row of each of the last n runs the index names,
// newest first, reading no further back than that takes. n is a caller's
// listing limit with no upper bound, so nothing is sized by it.
func readIndex(n int) ([]Summary, error) {
	var out []Summary
	seen := map[string]bool{}
	err := walkIndexBackward(func(s Summary) bool {
		if !seen[s.RunID] {
			seen[s.RunID] = true
			out = append(out, s)
		}
		return len(out) < n
	})
	return out, err
}

// walkIndexBackward decodes the index newest row first, in pieces of
// recentChunk, until visit returns false. A missing index has no rows.
func walkIndexBackward(visit func(Summary) bool) error {
	f, fi, err := safefile.OpenRead(indexPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	// head is the start of the newer piece, up to its first newline: the end
	// of a line whose beginning is in the next piece back.
	var buf, head []byte
	for end := fi.Size(); end > 0; {
		from := max(end-recentChunk, 0)
		buf = slices.Grow(buf[:0], int(end-from)+len(head))[:end-from]
		n, err := f.ReadAt(buf, from)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		data := append(buf[:n], head...)
		if walkTailLines(data, from > 0, visit) {
			return nil
		}
		first, _, _ := bytes.Cut(data, []byte{'\n'})
		head = append(head[:0], first...)
		end = from
	}
	return nil
}

// recoverIndexLocked appends a row, oldest run first, for every journal the
// index does not name, which is all of them when the index is gone. The rows
// Close wrote stay as they are. folded holds the summaries the caller already
// made. A journal that yields no row is left out. The caller holds the lock.
func recoverIndexLocked(folded map[string]Summary) error {
	journals, err := allJournals()
	if err != nil {
		return err
	}
	// Read under the lock: a peer may have repaired the index since the
	// caller looked.
	named, err := indexedRuns()
	if err != nil {
		return err
	}
	at := len(journals)
	next := func() []byte {
		for at > 0 {
			at--
			j := journals[at]
			if named[j.id] {
				continue
			}
			s, ok := folded[j.id]
			if !ok {
				if s, err = summarizeFile(j.id, j.path()); err != nil {
					continue
				}
			}
			if line, err := marshalIndexLine(s); err == nil {
				return line
			}
		}
		return nil
	}
	// With no row to add, the index is neither created nor synced.
	line := next()
	if line == nil {
		return nil
	}
	return appendRowsLocked(func(w io.Writer) error {
		bw := bufio.NewWriterSize(w, indexBufBytes)
		for ; line != nil; line = next() {
			if _, err := bw.Write(line); err != nil {
				return err
			}
		}
		return bw.Flush()
	})
}

// indexedRuns is the set of runs the index names.
func indexedRuns() (map[string]bool, error) {
	named := map[string]bool{}
	err := scanIndexLines(func(line []byte) bool {
		if id := rowRunID(line); id != "" {
			named[id] = true
		}
		return true
	})
	return named, err
}

// namesOnlyPage bounds the pages newestFirstN reads by name alone. It pays one
// Lstat per listed run for an allocation saved per journal walked.
const namesOnlyPage = 64

// newestFirstN returns the newest n runs under root, one entry each, in
// sortRuns order. n <= 0 returns every run.
func newestFirstN(root string, n int) ([]namedJournal, error) {
	if n <= 0 {
		all, err := walkJournals(root)
		return sortRuns(all), err
	}
	if n <= namesOnlyPage {
		page, err := newestPage(root, n, true)
		if !slices.ContainsFunc(page, notAFile) {
			return page, err
		}
	}
	return newestPage(root, n, false)
}

// notAFile reports whether j names a directory, which a walk by name alone
// cannot tell from a journal, or nothing at all.
func notAFile(j namedJournal) bool {
	fi, err := os.Lstat(j.path())
	return err != nil || fi.IsDir()
}

// newestPage keeps only the runs that can still make the page: whenever the
// buffer fills, it is sorted and cut back to n, and from then on a journal
// older than the last one kept is passed over without being held.
func newestPage(root string, n int, namesOnly bool) ([]namedJournal, error) {
	var page []namedJournal
	var oldest runIDKey
	full := false
	cut := func() {
		page = sortRuns(page)
		if len(page) >= n {
			page = page[:n]
			oldest, full = page[n-1].runIDKey, true
		}
	}
	err := streamJournals(root, namesOnly, func(j namedJournal) {
		if full && j.compare(oldest) < 0 {
			return
		}
		page = append(page, j)
		if len(page)-n >= max(n, 4) {
			cut()
		}
	})
	cut()
	return page, err
}

// indexLookup is the newest index row of each run in want that has one. The
// index is read back only as far as the last of them.
func indexLookup(want []namedJournal) (map[string]Summary, error) {
	missing := make(map[string]bool, len(want))
	for _, j := range want {
		missing[j.id] = true
	}
	rows := make(map[string]Summary, len(want))
	err := walkIndexBackward(func(s Summary) bool {
		if missing[s.RunID] {
			rows[s.RunID] = s
			delete(missing, s.RunID)
		}
		return len(missing) > 0
	})
	return rows, err
}

// namedJournal is one journal file: the run its name spells, and the directory
// it is in.
type namedJournal struct {
	runIDKey
	dir string
}

func (j namedJournal) path() string { return joinDirEntry(j.dir, j.id+".jsonl") }

// misfiled reports whether j sits outside the shard its id names, which is
// where Open, Restore, and a prune file a run. An id that names none is always
// misfiled, so its copies are told apart by directory alone.
func (j namedJournal) misfiled() bool {
	return filepath.Base(j.dir) != shardFromRunID(j.id)
}

// compareJournals orders journals newest first, and the copies of one run best
// first: the one filed where its id says, then the others by directory.
func compareJournals(a, b namedJournal) int {
	if c := b.compare(a.runIDKey); c != 0 {
		return c
	}
	if am, bm := a.misfiled(), b.misfiled(); am != bm {
		if am {
			return 1
		}
		return -1
	}
	return strings.Compare(a.dir, b.dir)
}

// sortRuns orders js in place by compareJournals and keeps the best copy of
// each run.
//
// The order is by run id across the whole tree rather than by shard directory.
// A run id carries the UTC start its shard is named for, so a journal filed
// where the id does not say (a hand-named run, a tree rearranged by hand, a
// backup restored beside itself) would otherwise be listed at the position of
// the directory it happens to sit in. The run id is also the key the index
// dedupes on and the file is opened by, so a second copy is one run: the
// listing, the keep window, and Inspect all count it once.
func sortRuns(js []namedJournal) []namedJournal {
	slices.SortFunc(js, compareJournals)
	return slices.CompactFunc(js, func(a, b namedJournal) bool { return a.id == b.id })
}

// walkJournals returns every journal under root, duplicate ids included,
// beside the error of any part it could not read.
func walkJournals(root string) ([]namedJournal, error) {
	var out []namedJournal
	err := streamJournals(root, false, func(j namedJournal) { out = append(out, j) })
	return out, err
}

// streamJournals hands visit every journal at the top of root and in each
// shard under it, newest shard first. A missing root is an empty tree. An
// entry or a shard that cannot be read is reported once the rest has been
// visited.
//
// namesOnly reads the shards without entry types, which saves an allocation
// per journal and passes a directory named like a journal to visit, for the
// caller to refuse.
func streamJournals(root string, namesOnly bool, visit func(namedJournal)) error {
	var shards []string
	var unread []error
	entry := func(dir, name string, e os.DirEntry) {
		id, ok := strings.CutSuffix(name, ".jsonl")
		if !ok {
			return
		}
		k, ok := parseJournalID(id)
		if !ok {
			return
		}
		// A regular file needs no stat, which would be one per journal. Some
		// network and FUSE mounts report no type at all.
		if e != nil && !e.Type().IsRegular() {
			fi, err := e.Info()
			if err != nil {
				unread = append(unread, fmt.Errorf("%s: %w", joinDirEntry(dir, name), err))
				return
			}
			if fi.IsDir() {
				return
			}
		}
		visit(namedJournal{k, dir})
	}
	err := readDir(root, false, func(name string, e os.DirEntry) {
		if e.IsDir() {
			shards = append(shards, name)
		} else {
			entry(root, name, e)
		}
	})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	slices.Sort(shards)
	for _, shard := range slices.Backward(shards) {
		dir := joinDirEntry(root, shard)
		err := readDir(dir, namesOnly, func(name string, e os.DirEntry) { entry(dir, name, e) })
		// A shard another process's prune emptied since root was read is gone,
		// not unreadable.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			unread = append(unread, err)
		}
	}
	return errors.Join(unread...)
}

// readDir hands visit each entry of dir, in batches rather than as one list.
// With namesOnly the entry is nil.
func readDir(dir string, namesOnly bool, visit func(name string, e os.DirEntry)) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	for err == nil {
		if namesOnly {
			var names []string
			names, err = f.Readdirnames(256)
			for _, name := range names {
				visit(name, nil)
			}
			continue
		}
		var entries []os.DirEntry
		entries, err = f.ReadDir(256)
		for _, e := range entries {
			visit(e.Name(), e)
		}
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// joinDirEntry joins a clean directory path and one entry name without paying
// filepath.Clean for every entry of a large shard.
func joinDirEntry(dir, name string) string {
	return dir + string(filepath.Separator) + name
}

func allJournals() ([]namedJournal, error) { return newestFirstN(runsDir(), 0) }

// lastRunPos maps each run id to the position of its last row.
func lastRunPos(rows []Summary) map[string]int {
	last := make(map[string]int, len(rows))
	for i, s := range rows {
		last[s.RunID] = i
	}
	return last
}

// writeIndex replaces index.jsonl. The caller holds the index lock.
//
// run_id is the index's primary key, so the rewrite holds the constraint the
// append path holds by scanning: one row per run id, the last one winning
// (rows arrive oldest first), and no row for an empty id, which no listing can
// name.
func writeIndex(rows []Summary) error {
	last := lastRunPos(rows)
	return commitIndex(func(w io.Writer) error {
		for i, s := range rows {
			if s.RunID == "" || last[s.RunID] != i {
				continue
			}
			line, err := marshalIndexLine(s)
			if err != nil {
				return err
			}
			if _, err := w.Write(line); err != nil {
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
	return gauntlethome.WriteStreamAtomic(Home(), ".index.jsonl-", indexPath(), 0o600, write)
}

// indexEvent is the subset of a journal line summarizeFile reads. History
// decodes the narrower historyEvent instead. Extra fields are ignored,
// matching Events.
type indexEvent struct {
	Ev       string    `json:"ev"`
	TS       time.Time `json:"ts"`
	Dir      string    `json:"dir"`
	Review   string    `json:"review"`
	Agent    string    `json:"agent"`
	Branch   string    `json:"branch"`
	Status   string    `json:"status"`
	Loop     int       `json:"loop"`
	Lane     int       `json:"lane"`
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

// passKey names the review a worker last finished. A review's branch can be
// renamed between its ending and its publication, but its worker starts no
// other review before the publication is out.
type passKey struct {
	dir, review string
	loop, lane  int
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
// running total it is added into: a journal is a file the tool reads, and one
// number in it is whatever the bytes held. It is the bound the agent and git
// paths use, or MaxInt where int cannot reach it.
const maxPlausibleCount = min(1<<40, math.MaxInt)

// count reads one counted figure as a measurement or as zero. A figure past
// the bound, and a negative one, are not counts: a git diff has no such line
// count, and reading one as a number is what makes the sum that follows wrap.
// It is applied where a figure is about to be summed, never on the way in, so
// the decoded event is the one the journal wrote.
func count(v int) int {
	if v <= 0 || v > maxPlausibleCount {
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
	if *total > maxPlausibleCount-add {
		*total = maxPlausibleCount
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

// foldedKinds are the event kinds summarizeFile reads more of than the time and
// the directory.
var foldedKinds = [][]byte{
	reviewEndJSON, mergeJSON, pullRequestJSON, runStartJSON, loopEndJSON,
	[]byte(`"run_end"`), []byte(`"reload"`),
}

// classifySummarizeLine decides in a single pass whether a journal line can be
// skipped, read only for ts/dir, or must go to full JSON decoding. Anchored
// kinds decide by prefix with zero string allocations; lines without an
// anchored `"ev":"` field fall back to whole-line scans so hand-written lines
// still reach the decoder.
func classifySummarizeLine(line []byte) summarizeAction {
	if _, after, ok := bytes.Cut(line, evJSON); ok {
		for _, kind := range foldedKinds {
			if bytes.HasPrefix(after, kind[1:]) {
				return summarizeDecode
			}
		}
		if bytes.Contains(after, summarizeTSJSON) {
			return summarizeTSDir
		}
		return summarizeSkip
	}
	for _, kind := range foldedKinds {
		if bytes.Contains(line, kind) {
			return summarizeDecode
		}
	}
	if bytes.Contains(line, summarizeTSJSON) {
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

func parse2InRange(a, b byte, lo, hi int) (int, bool) {
	v, ok := parse2Digits(a, b)
	return v, ok && v >= lo && v <= hi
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
	mo, ok3 := parse2InRange(b[5], b[6], 1, 12)
	if !ok1 || !ok2 || !ok3 || y < 2 {
		return false
	}
	_, okD := parse2InRange(b[8], b[9], 1, daysInMonth(y, mo))
	_, okH := parse2InRange(b[11], b[12], 0, 23)
	_, okMi := parse2InRange(b[14], b[15], 0, 59)
	_, okSe := parse2InRange(b[17], b[18], 0, 59)
	if !okD || !okH || !okMi || !okSe {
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
		_, okH := parse2InRange(b[i+1], b[i+2], 0, 23)
		_, okM := parse2InRange(b[i+4], b[i+5], 0, 59)
		return okH && okM
	default:
		return false
	}
}

// claimEnding reports whether a review_end under key is a review of its own
// rather than one already counted arriving again (see summarizeFile), and
// records it.
func claimEnding(ended map[layerKey]claim, key layerKey, proc int, at time.Time) bool {
	if had, seen := ended[key]; seen && (had.proc != proc || !at.After(had.at)) {
		return false
	}
	ended[key] = claim{proc: proc, at: at}
	return true
}

// bucket is the count of the reviews that ended with status.
func (s *Summary) bucket(status string) *int {
	switch status {
	case "ok":
		return &s.OK
	case "fail":
		return &s.Failed
	case "timeout":
		// A deadline is not an agent failure. The row this rebuild writes
		// is what a later listing reads, so folding the two here would put
		// the loss back into every index this build repairs.
		return &s.Timeouts
	case "skipped":
		return &s.Skipped
	case "conflict":
		return &s.Conflicts
	case "interrupted":
		return &s.Interrupted
	default:
		// A status this build does not know, and a status that is not there
		// at all: an ending cut short, or one an older build wrote before it
		// named the outcome. Neither is a pass, and every review counted has
		// to be in a bucket, or the FAILED column stops explaining the run's
		// exit code.
		return &s.Other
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
// those keys until its first loop_end. Loops are the exception and are counted
// as they arrive: a successor restarts numbering at 1, and the run really did
// stop and start again.
func summarizeFile(runID, path string) (Summary, error) {
	s := Summary{RunID: runID, Path: path}
	// safefile.OpenRead, not os.Open: the listing that produced path filters on the
	// suffix and the run id only, so a FIFO planted at a run id's name opens
	// for reading and blocks until a writer appears, which for a planted node
	// is never, and the suggester and the run listing wait on it. A symlink
	// is refused for the same reason the write side refuses one.
	f, fi, err := safefile.OpenRead(path)
	if err != nil {
		return Summary{}, err
	}
	defer f.Close()
	seenDir := map[string]bool{}
	counted := map[layerKey]bool{}
	// ended maps a key to the process and instant of the ending that claimed
	// it, so a repeat can be read against the one it repeats.
	ended := map[layerKey]claim{}
	// passed holds the reviews that ended ok and are not published yet.
	passed := map[passKey]bool{}
	// proc counts the processes that have written to this journal, one per
	// run_start. It is the boundary a replayed ending crosses: a hot-reload
	// successor appends its own run_start before it re-runs what its
	// predecessor was interrupted on.
	proc := 0
	// ends counts the run_end events. A runner that stops for a reload writes
	// one too, and its successor goes on.
	ends, reloaded := 0, false
	var lastTS time.Time
	var lastTSBuf []byte
	recordTS := func(ts time.Time) {
		if !ts.IsZero() {
			if s.Start.IsZero() {
				s.Start = ts
			}
			lastTS = ts
			lastTSBuf = lastTSBuf[:0]
		}
	}
	recordDir := func(dir string) {
		if dir != "" && !seenDir[dir] {
			seenDir[dir] = true
			s.Dirs = append(s.Dirs, dir)
		}
	}
	recordLayerLines := func(key layerKey, ins, del *int) {
		addCount(&s.Ins, lines(ins))
		addCount(&s.Del, lines(del))
		if ins != nil || del != nil {
			counted[key] = true
		}
	}
	scanErr := scanLines(f, journalLineMax, func(line []byte) bool {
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
			if _, after, ok := bytes.Cut(line, summarizeTSJSON); ok {
				raw, _, ok := bytes.Cut(after, []byte{'"'})
				if !ok {
					return true
				}
				if !s.Start.IsZero() && isValidRFC3339Nano(raw) {
					tsRaw = raw
				} else {
					t, err := time.Parse(time.RFC3339Nano, string(raw))
					if err != nil {
						return true // a bad timestamp made the decode fail too
					}
					tsParsed = t
				}
			}
			var dirRaw []byte
			var dirStr string
			if _, after, ok := bytes.Cut(line, dirJSON); ok {
				if before, _, ok := bytes.Cut(after, []byte{'"'}); ok {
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
			if len(tsRaw) > 0 {
				lastTSBuf = append(lastTSBuf[:0], tsRaw...)
			} else {
				recordTS(tsParsed)
			}
			if len(dirRaw) > 0 {
				if !seenDir[string(dirRaw)] {
					dir := string(dirRaw)
					seenDir[dir] = true
					s.Dirs = append(s.Dirs, dir)
				}
			} else {
				recordDir(dirStr)
			}
			return true
		}
		var e indexEvent
		if err := json.Unmarshal(line, &e); err != nil {
			return true
		}
		recordTS(e.TS)
		recordDir(e.Dir)
		switch e.Ev {
		case "run_end":
			ends++
		case "reload":
			reloaded = true
		case "loop_end":
			// Saturating, like addCount below: a journal is a file this tool
			// reads, and a stream repeating loop_end past MaxInt would wrap
			// the tally negative, where clampCounts on read would then zero
			// a run that plainly looped. Holding at the ceiling keeps the
			// figure a count either way.
			satInc(&s.Loops)
			// A successor starts again at loop 1. What it repeats of a loop
			// that ended is a new pass, not a replay.
			maps.DeleteFunc(ended, func(k layerKey, _ claim) bool { return k.dir == e.Dir })
		case "run_start":
			// A run_start opens a process, and the counter is what tells an
			// ending a successor re-wrote from one its predecessor wrote.
			satInc(&proc)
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
			pass := passKey{dir: e.Dir, review: e.Review, loop: e.Loop, lane: e.Lane}
			delete(passed, pass)
			if !claimEnding(ended, key, proc, e.TS) {
				break
			}
			// Saturating increments, for the same reason as Loops above and
			// addCount: the buckets must always sum to Reviews, and a plain
			// ++ past MaxInt wraps one negative while the others stay, so
			// the row stops reconciling and reads as a corrupt tally on
			// every later listing. At the ceiling the review is counted in
			// neither, which is the smaller lie a saturated stream can tell.
			satInc(&s.Reviews)
			satInc(s.bucket(e.Status))
			passed[pass] = e.Status == "ok"
			// An isolated review publishes its own diffstat on review_end
			// *and* on the merge (or pull_request) that landed it: the two
			// are the same figures under one key. Claim the key here so the
			// publication below adds nothing for a diff this ending already
			// counted. A review_end carrying no counts claims none, which is
			// what keeps the sequential shape, where only the publication
			// carries them, counted exactly once.
			recordLayerLines(key, e.Ins, e.Del)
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
			if !counted[key] {
				recordLayerLines(key, e.Ins, e.Del)
			}
			// A publication that failed names the agent whose passing review it
			// overturns (runner.Event.NotLanded). One without an agent, a merge
			// into another branch or a layer that never ran, is no review's
			// outcome.
			pass := passKey{dir: e.Dir, review: e.Review, loop: e.Loop, lane: e.Lane}
			if e.Agent != "" && e.Status != "ok" && passed[pass] {
				s.OK--
				satInc(s.bucket(e.Status))
			}
			delete(passed, pass)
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
	if ends == 0 || ends < proc || reloaded {
		s.journalSize = new(fi.Size())
	}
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

// walkTailLines walks newline-delimited summaries in data newest first,
// calling visit for each decoded Summary and returning true if visit stops
// the walk early. dropFirst skips the head fragment when data starts mid-line.
func walkTailLines(data []byte, dropFirst bool, visit func(Summary) bool) bool {
	for pos := len(data); pos > 0; {
		lineStart := 0
		if i := bytes.LastIndexByte(data[:pos], '\n'); i >= 0 {
			lineStart = i + 1
		}
		// A slice that did not begin at byte 0 may start inside a line;
		// that first record is incomplete and must not be parsed.
		if !(dropFirst && lineStart == 0) {
			if line := bytes.TrimSpace(data[lineStart:pos]); len(line) > 0 {
				if s, ok := decodeSummary(line); ok && !visit(s) {
					return true
				}
			}
		}
		if lineStart == 0 {
			break
		}
		pos = lineStart - 1
	}
	return false
}
