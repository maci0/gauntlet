// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/safefile"
)

// Stats are cumulative worktree line changes against a baseline commit.
type Stats struct {
	Ins, Del int
}

// insertionWord/deletionWord are parseShortstat's keyword needles,
// built once: the []byte conversion per digit run copied the literal
// on every shortstat Sample parses.
var (
	nulByte       = []byte{0}
	nlByte        = []byte{'\n'}
	insertionWord = []byte(" insertion")
	deletionWord  = []byte(" deletion")
)

// maxPlausibleCount bounds a line count read out of git output. A diff of
// this many lines does not exist; the bound is what keeps a misparse a
// misparse. See parseCount. It is a uint64 so the constant fits every word
// size: as a plain 1<<40 compared against a uint64 n it compiles on 32-bit,
// and the MaxInt check beside it is what refuses figures a 32-bit int
// cannot hold.
const maxPlausibleCount uint64 = 1 << 40

// parseCount reads one line count out of git's output. A count that does not
// fit, or that clears maxPlausibleCount, is no count at all: the caller adds
// these to one another and writes the sum to the journal, so one 20-digit
// figure that parsed as a huge positive count would be reported as a review
// that deleted nine quintillion lines. Zero is the miss: it is the value a
// misparse and an absent count already read as.
func parseCount(b []byte) int {
	// Digit loop over the capture directly: string(b) copied the
	// capture for ParseUint on every shortstat, and the capture is
	// digits by construction, so no copy is owed.
	if len(b) == 0 {
		return 0
	}
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0
		}
		d := uint64(c - '0')
		if n > (math.MaxUint64-d)/10 {
			return 0
		}
		n = n*10 + d
		if n > maxPlausibleCount {
			return 0
		}
	}
	if n > uint64(math.MaxInt) {
		return 0
	}
	return int(n)
}

// addLinesSaturating folds one file's line count into a running total,
// holding the sum at the largest int rather than wrapping negative. Each
// per-file count is capped (untrackedLineCap for untracked files,
// maxPlausibleCount for the diff), but Sample sums over every live file,
// and a tree with enough of them would otherwise wrap the total into a
// negative insertion count the journal then records as a review that
// deleted lines. A negative addend is not a count and changes nothing; a
// negative accumulator reads as zero and takes the addend, as the
// runner's and report's saturating sums read the same pair.
func addLinesSaturating(a, b int) int {
	if b <= 0 {
		return a
	}
	if a <= 0 {
		return b
	}
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

// parseShortstat reads the counts out of a `git diff --shortstat` output.
func parseShortstat(out []byte) Stats {
	// One scan for "<digits> insertion" and "<digits> deletion", first
	// match each: Sample calls this on every (debounced) sample, and two
	// regex scans over the same short line were the whole cost of the
	// parse. The digit run is kept exactly as the regex capture was:
	// parseCount applies the same bounds, and a digit cluster with no
	// space+keyword after it is not a count, as the regex required.
	var st Stats
	seenIns, seenDel := len(out) == 0, len(out) == 0
	for i := 0; i < len(out) && !(seenIns && seenDel); i++ {
		if out[i] < '0' || out[i] > '9' {
			continue
		}
		j := i
		for j < len(out) && out[j] >= '0' && out[j] <= '9' {
			j++
		}
		switch {
		case !seenIns && bytes.HasPrefix(out[j:], insertionWord):
			st.Ins, seenIns = parseCount(out[i:j]), true
		case !seenDel && bytes.HasPrefix(out[j:], deletionWord):
			st.Del, seenDel = parseCount(out[i:j]), true
		}
		i = j - 1
	}
	return st
}

// untrackedLineCap bounds the bytes read, not lines counted, per untracked
// file: a larger file counts only the newlines in its first 8 MiB. This stat
// runs repeatedly for the life of the loop, so one huge untracked file must
// not make every sample re-read gigabytes.
const untrackedLineCap = 8 << 20

// countReadBytes is the size of one read chunk over an untracked file.
const countReadBytes = 1 << 20

// binarySniffBytes is how much of a file's head is checked for a NUL. git's
// own binary heuristic looks at a prefix, not the whole file; a NUL later
// than this still leaves a line count, which is the same tradeoff.
const binarySniffBytes = 64 << 10

// lineBufs recycles read buffers across the untracked-file walk. Sample is
// debounced by minSampleInterval, but each uncached sample still touches
// every untracked file, so a fresh 1 MiB per file would hand the GC tens of
// megabytes of garbage per sample while reviews accumulate new files.
var lineBufs = sync.Pool{
	New: func() any {
		buf := make([]byte, countReadBytes)
		return &buf
	},
}

// minSampleInterval debounces sampling. Two lanes finishing together, or a
// review that ends in under a second, must not each pay for a full git walk.
const minSampleInterval = 750 * time.Millisecond

// Sample returns cumulative (insertions, deletions) since the baseline, and
// whether the measurement is available at all. Results are cached briefly and
// shared across callers holding the same own-artifact set; a caller with
// another set is measured afresh rather than handed the previous set's number.
//
// git diff never sees untracked files, but reviews are told to add tests (new
// files), so their lines are counted as insertions.
func (r *Repo) Sample(ctx context.Context, ownArtifacts map[string]bool) (Stats, bool) {
	if !r.HasBaseline() {
		return Stats{}, false
	}
	// Snapshot the caller's set before measuring: the run shares one map
	// across runners, and a concurrent add during the walk below would race
	// the checker reads (a fatal concurrent map access). One snapshot makes
	// the whole sample read one set.
	ownArtifacts = maps.Clone(ownArtifacts)
	// Read the sha before taking r.mu: a baseline is retired exactly once,
	// so the value read here is the one the diff below is taken against.
	base := r.baselineSHA()
	r.mu.Lock()
	defer r.mu.Unlock()
	// The >= 0 half matters: a clock stepped backwards leaves lastAt in the
	// future, and a sample from a future cache entry would report a tree the
	// reviews have not produced yet. The set comparison matters for the same
	// reason from the other side: the cached value was measured under one set
	// of own artifacts, and a caller holding another is owed a measurement of
	// its own.
	if r.haveLast && maps.Equal(r.lastOwn, ownArtifacts) {
		if since := r.now().Sub(r.lastAt); since >= 0 && since < minSampleInterval {
			return r.lastVal, true
		}
	}

	// The two queries are independent reads of the same tree: running them
	// together cuts sample latency in half, and they only hold r.mu because
	// the cached result they fill is shared. extraSafeConfig and gitPath
	// serialize themselves.
	var diff, untracked []byte
	var diffErr, lsErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		diff, diffErr = r.run(ctx, gitQuick, "diff", "--shortstat", base, "--")
	})
	wg.Go(func() {
		untracked, lsErr = r.run(ctx, gitQuick, "ls-files", "--others", "--exclude-standard", "-z")
	})
	wg.Wait()
	if diffErr != nil || lsErr != nil {
		return Stats{}, false
	}

	st := parseShortstat(diff)
	var live []string
	// One checker for the scan, not one per file: a fresh checker (and its
	// parent-directory memo) per call would pay the EvalSymlinks walk for
	// every untracked file instead of once per directory. The checker holds
	// the set by reference and memoizes only within this scan, so the answer
	// is byte-identical to the per-file form.
	checker := newOwnArtifactChecker(ownArtifacts)
	for name := range bytes.SplitSeq(untracked, nulByte) {
		// A trailing slash is a nested repository (a vendored clone, a lane
		// checkout): its lines are its own, and reading it as a file would
		// fail the whole sample.
		if len(name) == 0 || name[len(name)-1] == '/' {
			continue
		}
		p := filepath.Join(r.Dir, string(name))
		if checker.isOwn(p) {
			continue
		}
		live = append(live, p)
	}
	r.pruneLineCounts(live)
	for _, p := range live {
		n, ok := r.countLinesMeasured(p)
		if !ok {
			// A file git listed but this sample could not read (a symlink
			// it refuses to follow, a permission error, a race past
			// ls-files) measured nothing: counting it as zero would pass
			// a tree that grew, and caching that zero would pin the
			// pass. Report the sample unavailable, as a failed git call
			// does, and leave the last good cache untouched.
			return Stats{}, false
		}
		st.Ins = addLinesSaturating(st.Ins, n)
	}

	r.lastVal, r.lastAt, r.haveLast = st, r.now(), true
	// The snapshot taken at entry, not the caller's map: the run adds a
	// directory's lock file to the one map it shares with every other
	// directory's runner, and a stored reference would then describe a
	// set that never existed. Nothing writes ownArtifacts after the
	// entry clone (the walk and checker only read it), so the snapshot
	// already describes this sample exactly and a second clone would
	// copy the same set again.
	r.lastOwn = ownArtifacts
	return st, true
}

// Invalidate drops the cached sample so the next call measures fresh. Called
// right before and after a review, and around a merge or a rebase, where an
// up-to-date number matters more than the saved walk.
func (r *Repo) Invalidate() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.haveLast, r.lastOwn = false, nil
	r.mu.Unlock()
}

// pruneLineCounts drops entries that are not in this sample's untracked
// set. Reviews commit or delete files they created; without this those
// paths occupy the cap forever and later untracked files are never cached.
func (r *Repo) pruneLineCounts(live []string) {
	if len(r.lineCounts) == 0 {
		return
	}
	keep := make(map[string]struct{}, len(live))
	for _, p := range live {
		keep[p] = struct{}{}
	}
	for p := range r.lineCounts {
		if _, ok := keep[p]; !ok {
			delete(r.lineCounts, p)
		}
	}
}

// countLinesCached counts the newlines in a regular file through the repo's
// sample cache: an unchanged file (same size and mtime) returns its
// remembered count instead of being read again. Sample calls this for every
// untracked file every sample, so the cache is what keeps repeated sampling
// at stat cost. A file that cannot be opened counts 0 here; Sample does not
// use this form, because a zero it cannot tell from a measured empty file
// would pass as one. The discarded verdict is the point of the split: a
// caller that must tell unmeasured from empty uses countLinesMeasured and
// refuses, rather than summing this zero as a measured one.
func (r *Repo) countLinesCached(path string) int {
	// Sample holds r.mu; this form is also reached without it (tests, and
	// any future caller), so take the same lock rather than racing the map.
	r.mu.Lock()
	defer r.mu.Unlock()
	n, _ := r.countLinesMeasured(path)
	return n
}

// countLinesMeasured is countLinesCached with the verdict Sample owes its
// caller: a file that vanished between ls-files and the open is decided
// absent (0, true, cache dropped), while a file still present but unreadable
// — a symlink OpenRead refuses to follow, a permission error — is not
// measured at all (0, false). Callers with no file left to account for use
// countLinesCached; Sample sums only measured counts.
func (r *Repo) countLinesMeasured(path string) (int, bool) {
	// Answer from the cache off an Lstat, before opening. A cached file is one
	// the previous sample already read, so this is the whole cost of it: the
	// open is not skipped for a hit, and a no-follow open of an unchanged tree
	// spends three times the syscalls to learn what one stat says. A symlink
	// carries the link's own size and mtime, which never match a cached regular
	// file, so it falls through to the open that refuses it.
	if li, err := os.Lstat(path); err == nil {
		if e, ok := r.lineCounts[path]; ok && li.Mode().IsRegular() &&
			e.size == li.Size() && e.modTime.Equal(li.ModTime()) {
			return e.lines, true
		}
	} else if os.IsNotExist(err) {
		delete(r.lineCounts, path)
		return 0, true // vanished between ls-files and here: absent, not unmeasured
	}
	f, fi, err := safefile.OpenRead(path)
	if err != nil {
		if _, lerr := os.Lstat(path); lerr != nil && os.IsNotExist(lerr) {
			delete(r.lineCounts, path)
			return 0, true
		}
		delete(r.lineCounts, path)
		return 0, false
	}
	defer f.Close()
	size, mod := fi.Size(), fi.ModTime()
	if e, ok := r.lineCounts[path]; ok && e.size == size && e.modTime.Equal(mod) {
		return e.lines, true
	}
	n := countLinesFrom(f)
	if r.lineCounts == nil {
		r.lineCounts = make(map[string]lineCount)
	}
	if _, exists := r.lineCounts[path]; exists || len(r.lineCounts) < getLineCountCacheMax() {
		r.lineCounts[path] = lineCount{size: size, modTime: mod, lines: n}
	}
	return n, true
}

// countLinesFrom counts newlines on an open regular file.
func countLinesFrom(f *os.File) int {
	return countLinesRead(f)
}

// countLinesRead is countLinesFrom over any reader, so a test can drive
// the shipped loop with short reads — the pipe shape a regular file's
// Read does not produce on demand — instead of a copy of the loop that
// could drift from it.
func countLinesRead(f io.Reader) int {
	bp := lineBufs.Get().(*[]byte)
	defer lineBufs.Put(bp)
	buf := *bp
	n, read := 0, 0
	var last byte
	seen := false // a last byte of 0 is a real final byte past the sniff window, not an empty file
	truncated := false
	for {
		if read >= untrackedLineCap {
			// A file exactly at the cap is not truncated: peek one byte
			// to tell EOF there from more data past it. Without the peek
			// an exact-cap file ending without a newline lost its final
			// line, while one byte less counted it.
			var probe [1]byte
			if c, err := f.Read(probe[:]); c == 0 && err != nil {
				break
			}
			truncated = true
			break
		}
		c, err := f.Read(buf)
		if c > 0 {
			// Sniff the first binarySniffBytes bytes in total, across reads:
			// a short first read (pipe-like file) must not shrink the window.
			if read < binarySniffBytes && bytes.IndexByte(buf[:min(c, binarySniffBytes-read)], 0) >= 0 {
				return 0 // binary: no line count to speak of
			}
			n += bytes.Count(buf[:c], nlByte)
			read += c
			last, seen = buf[c-1], true
		}
		if err != nil {
			break
		}
	}
	// Count like git: a final line with no trailing newline still counts.
	if !truncated && seen && last != '\n' {
		n++
	}
	return n
}
