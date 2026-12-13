// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package report renders a run for a reader, on a plain stream rather than on
// a screen. It is the counterpart to internal/ui: both consume the same event
// bus and the same result types, one drawing a dashboard and one writing lines,
// and a run with no TTY is not a run with no report.
//
// It takes a run's contribution as values (a Dir per directory, a Result per
// review) rather than the composition root's own run state, so the layering
// stays one-way: cmd/gauntlet decides what ran, this decides how it reads.
package report

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// Serialized makes one writer safe for several goroutines. The plain run
// writes to the same destination from the Reporter goroutine and from both
// signal handlers, and with --log that destination is an io.MultiWriter: its
// Write is a loop of independent writes, so an interleaved one leaves a signal
// line wedged into the middle of an agent's output line and a truncated line
// in the log file. The lock makes each caller's line one unit of work.
type Serialized struct {
	mu sync.Mutex
	W  io.Writer
}

// Write locks, writes p as one unit, and unlocks.
func (s *Serialized) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.W.Write(p)
}

// WriteString locks, writes str as one unit without allocating a byte copy
// when the underlying writer implements io.StringWriter, and unlocks.
func (s *Serialized) WriteString(str string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return io.WriteString(s.W, str)
}

// LogWriters returns the --log destination and the console stream that tees to
// it. The file carries a lock of its own rather than borrowing the console
// stream's: while the dashboard owns the screen, the run-control messages, the
// file Reporter, and both signal handlers write to the file alone, and only the
// lines the console stream copies would otherwise be covered. Two writers on
// the same file without one lock between them can split a line, since a write
// the kernel accepts only in part is finished in a second call.
func LogWriters(console, f io.Writer) (log, out io.Writer) {
	log = &Serialized{W: f}
	return log, io.MultiWriter(console, log)
}

// ErrWriter remembers the first write error and ignores every write after it,
// so a command built line by line can report the failure once, at the end,
// instead of checking after each line. mu serializes Printf/Println: parallel
// lanes may build a listing concurrently over one writer, and an unsynchronized
// check-then-write on Err races and can interleave two lines' bytes in an
// underlying writer that is not goroutine-safe. Err is written under mu, so a
// concurrent reader must use FirstErr; a direct read is only safe once every
// writer has finished, as the sequential listings do.
type ErrWriter struct {
	mu  sync.Mutex
	Out io.Writer
	Err error
}

// FirstErr returns the first write error, if any, synchronized with
// concurrent Printf and Println calls.
func (e *ErrWriter) FirstErr() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Err
}

// Printf writes one formatted line unless an earlier write already failed.
func (e *ErrWriter) Printf(format string, args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Err == nil {
		_, e.Err = fmt.Fprintf(e.Out, format, args...)
	}
}

// Println writes one line unless an earlier write already failed.
func (e *ErrWriter) Println(args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Err == nil {
		_, e.Err = fmt.Fprintln(e.Out, args...)
	}
}

// Reporter turns the event stream into terminal output. It is the non-TUI
// consumer, and the only one that writes to stdout.
//
// One Reporter is shared by the Consume goroutine and the goroutine that
// writes the run header lines through Logf before the run starts (main.go),
// so the writes to Out go through mu: a caller-supplied writer is not
// required to be goroutine-safe, and without the lock the two writers can
// interleave one line's bytes with another's. Two Consume goroutines
// sharing one Reporter (two subscriptions) race the same way, so the
// handle memo below carries its own lock: memoMu guards the tag/prefix
// maps, never held across a write.
type Reporter struct {
	mu     sync.Mutex
	outBuf bytes.Buffer // scratch line buffer guarded by mu
	// prefixes memoizes the sanitized prefix handle rebuilds per output
	// line, keyed by the resolved (tag, review), bounded
	// (memoMaxEntries) so alternating lanes keep hits a one-slot memo
	// lost; the last slot serves a burst from one lane before either map
	// is read. Logf, the other caller, writes under mu and does not touch
	// them. A miss recomputes verbatim, so output bytes are unchanged.
	// A map hit renews touched, so eviction drops the least recently
	// measured entry, not the oldest inserted; the counter is the
	// existing touched seq, no extra per-hit state.
	memoMu   sync.Mutex
	lastKey  outputKey
	lastVal  string
	lastOK   bool
	tags     []tagEntry
	prefixes []prefixEntry
	Out      io.Writer
	Pal      Palette
	MultiDir bool
	Quiet    bool
	// now stamps a line whose event carried no timestamp of its own. Nil
	// means time.Now; the run's own clock is passed in so a line written
	// outside the event stream reads the same clock the events do.
	Now func() time.Time
}

// prefixKey is the EvOutput prefix memo's exact key: the review name and
// the directory tag it is printed under. Both must match, or the line
// recomputes.
type prefixKey struct{ review, tag string }

// outputKey is the last output prefix's exact key: the raw directory
// (blanked where no tag prints) and review, so a burst from one lane hits
// without a map lookup, a Base, or a Sanitize.
type outputKey struct{ dir, review string }

// Logf writes one timestamped line through the Reporter lock.
func (r *Reporter) Logf(at time.Time, format string, args ...any) {
	r.write(r.timestamped(at, fmt.Sprintf(format, args...)))
}

// timestamped is Logf's line, built without writing it, so a caller that
// writes around the line (EvLoopEnd's blank lines) can hold the lock once
// for the whole block instead of letting a concurrent Logf land between
// the blanks.
func (r *Reporter) timestamped(at time.Time, msg string) string {
	if at.IsZero() {
		now := r.Now
		if now == nil {
			now = time.Now
		}
		at = now()
	}
	clean := normalize.Sanitize(msg)
	var clockBuf [16]byte
	clock := humanize.AppendClock(clockBuf[:0], at)
	var b strings.Builder
	b.Grow(1 + len(clock) + 2 + len(clean) + 1)
	b.WriteByte('[')
	b.Write(clock)
	b.WriteString("] ")
	b.WriteString(clean)
	b.WriteByte('\n')
	return b.String()
}

func (r *Reporter) write(s string) {
	r.mu.Lock()
	_, _ = io.WriteString(r.Out, s)
	r.mu.Unlock()
}

// Consume drains the bus until it closes.
func (r *Reporter) Consume(events <-chan runner.Event) {
	for ev := range events {
		r.handle(ev)
	}
}

type tagKey struct{ dir string }

type tagEntry struct {
	key tagKey
	val string
}

type prefixEntry struct {
	key prefixKey
	val string
}

const memoMaxEntries = 16

func (r *Reporter) tagFor(dir string) string {
	r.memoMu.Lock()
	defer r.memoMu.Unlock()
	return r.tagLocked(dir)
}

// tagLocked builds or reads a directory tag; memoMu held.
func (r *Reporter) tagLocked(dir string) string {
	k := tagKey{dir}
	for i := range r.tags {
		if r.tags[i].key == k {
			v := r.tags[i].val
			if i > 0 {
				e := r.tags[i]
				copy(r.tags[1:i+1], r.tags[:i])
				r.tags[0] = e
			}
			return v
		}
	}
	clean := normalize.Sanitize(filepath.Base(dir))
	var b strings.Builder
	b.Grow(len(clean) + 3)
	b.WriteByte('[')
	b.WriteString(clean)
	b.WriteString("] ")
	v := b.String()
	if len(r.tags) < memoMaxEntries {
		if r.tags == nil {
			r.tags = make([]tagEntry, 0, memoMaxEntries)
		}
		r.tags = append(r.tags, tagEntry{})
	}
	copy(r.tags[1:], r.tags[:len(r.tags)-1])
	r.tags[0] = tagEntry{key: k, val: v}
	return v
}

// outputPrefix resolves an EvOutput prefix under one lock. The last-key
// slot serves a burst from one lane with no lookup; an alternating
// lane falls through to the bounded MRU slice, keeping the interleaved hits
// a one-slot memo lost. Tag and review are the key's inputs, so a hit
// returns the prefix built from exactly them.
func (r *Reporter) outputPrefix(ev runner.Event) string {
	dir := ""
	if r.MultiDir {
		dir = ev.Dir
	}
	k := outputKey{dir: dir, review: ev.Review}
	r.memoMu.Lock()
	if r.lastOK && r.lastKey == k {
		v := r.lastVal
		r.memoMu.Unlock()
		return v
	}
	tag := ""
	if dir != "" {
		tag = r.tagLocked(dir)
	}
	v := r.prefixLocked(ev.Review, tag)
	r.lastKey, r.lastVal, r.lastOK = k, v, true
	r.memoMu.Unlock()
	return v
}

// lookupPrefix checks whether k is currently cached in the prefix memo.
func (r *Reporter) lookupPrefix(k prefixKey) (string, bool) {
	r.memoMu.Lock()
	defer r.memoMu.Unlock()
	for i := range r.prefixes {
		if r.prefixes[i].key == k {
			return r.prefixes[i].val, true
		}
	}
	return "", false
}

// prefixLocked resolves a review prefix; memoMu held.
func (r *Reporter) prefixLocked(review, tag string) string {
	k := prefixKey{review, tag}
	for i := range r.prefixes {
		if r.prefixes[i].key == k {
			v := r.prefixes[i].val
			if i > 0 {
				e := r.prefixes[i]
				copy(r.prefixes[1:i+1], r.prefixes[:i])
				r.prefixes[0] = e
			}
			return v
		}
	}
	clean := normalize.Sanitize(review)
	const sep = " │ "
	n := len(tag) + len(clean) + len(sep)
	if r.Pal.On {
		n += len(ansiDim) + len(ansiReset)
	}
	var b strings.Builder
	b.Grow(n)
	if r.Pal.On {
		b.WriteString(ansiDim)
	}
	b.WriteString(tag)
	b.WriteString(clean)
	b.WriteString(sep)
	if r.Pal.On {
		b.WriteString(ansiReset)
	}
	v := b.String()
	if len(r.prefixes) < memoMaxEntries {
		if r.prefixes == nil {
			r.prefixes = make([]prefixEntry, 0, memoMaxEntries)
		}
		r.prefixes = append(r.prefixes, prefixEntry{})
	}
	copy(r.prefixes[1:], r.prefixes[:len(r.prefixes)-1])
	r.prefixes[0] = prefixEntry{key: k, val: v}
	return v
}

func (r *Reporter) handle(ev runner.Event) {
	// Quiet EvOutput is the high-volume kind: drop it before building the
	// tag or sanitizing anything, so a quiet run pays one comparison per
	// line instead of a filepath.Base and two Sanitize scans.
	if ev.Kind == runner.EvOutput && r.Quiet {
		return
	}
	// The tag carries a directory name the reviewed repository chose, so it is
	// sanitized where it is built rather than at each write: EvOutput below
	// prints it next to a review name without going through Logf, and that
	// path is where an escape sequence would otherwise reach a terminal.
	//
	// The memo is keyed by directory, not a single last slot: --jobs lanes
	// interleave their output lines, so two directories alternate on this
	// stream and a one-slot memo misses on every line, re-sanitizing each
	// one. A miss recomputes verbatim, so output bytes are unchanged
	// whichever slot serves a line.
	//
	// The tag is built by the kinds that print it (dirTag), not here:
	// kinds that never read it (EvUsage ticks, a non-conflicting merge)
	// paid a memo lock and an LRU write per event for a string they
	// discarded. Under the same MultiDir and non-empty-Dir tests, so the
	// bytes are unchanged.
	switch ev.Kind {
	case runner.EvRunStart:
		// The effective seed, not the configured one: --seed 0 derives it
		// from the clock, so this is the only place a headless run states
		// the seed that replays it.
		r.Logf(ev.Time, "%sseed %d, rerun with --seed %d", r.dirTag(ev), ev.Seed, ev.Seed)
	case runner.EvLog:
		r.Logf(ev.Time, "%s%s", r.dirTag(ev), ev.Text)
	case runner.EvOutput:
		// The review name is a project prompt's file stem, so it is untrusted
		// the same way the directory is, and this line bypasses Logf's
		// sanitize: sanitize it here or a stem holding an escape sequence
		// draws whatever it names in the reader's terminal.
		//
		// One memo lock for the line: the prefix is keyed on the tag, so
		// the tag and the prefix it builds resolve together. dirTag's
		// MultiDir and non-empty-Dir tests still decide whether a tag
		// exists at all, and a miss on either memo recomputes verbatim.
		prefix := r.outputPrefix(ev)
		// Assemble into a reusable buffer under r.mu instead of string
		// concatenation: EvOutput is the high-volume kind, and writing the
		// assembled bytes directly avoids per-line heap allocations even
		// when colored or carrying a repeat suffix.
		r.mu.Lock()
		r.outBuf.Reset()
		r.outBuf.WriteString(prefix)
		r.writePainted(&r.outBuf, ev.LineKind, ev.Text)
		if ev.Repeat > 1 {
			r.outBuf.WriteByte(' ')
			if r.Pal.On {
				r.outBuf.WriteString(ansiDim)
			}
			r.outBuf.WriteString("(x")
			var numBuf [24]byte
			r.outBuf.Write(strconv.AppendInt(numBuf[:0], int64(ev.Repeat), 10))
			r.outBuf.WriteByte(')')
			if r.Pal.On {
				r.outBuf.WriteString(ansiReset)
			}
		}
		r.outBuf.WriteByte('\n')
		_, _ = r.Out.Write(r.outBuf.Bytes())
		if r.outBuf.Cap() > 64*1024 {
			r.outBuf = bytes.Buffer{}
		}
		r.mu.Unlock()
	case runner.EvMerge:
		if ev.Status == runner.StatusConflict {
			r.Logf(ev.Time, "%sMERGE CONFLICT: %s kept on %s", r.dirTag(ev), ev.Review, ev.Branch)
		}
	case runner.EvLoopEnd:
		lines := ""
		if ev.Ins != nil && ev.Del != nil {
			lines = fmt.Sprintf(", +%d/-%d lines", *ev.Ins, *ev.Del)
		}
		// An elapsed the decoder refused stays missing: "0s" is a
		// measurement of a loop that took no time, and a loop the clock
		// never ticked through is not that.
		loopElapsed := "n/a"
		if d, ok := humanize.Seconds(ev.Elapsed); ok {
			loopElapsed = humanize.Duration(d)
		}
		// One write for the blank-line-wrapped block: three locked writes
		// let a concurrent Logf (the documented sharing) land between the
		// blanks and detach the banner from them.
		r.write("\n" + r.timestamped(ev.Time, fmt.Sprintf("%s=== Loop %d complete in %s%s ===",
			r.dirTag(ev), ev.Loop, loopElapsed, lines)) + "\n")
	}
}

// dirTag is the memoized directory tag for ev, or "" when single-directory
// or the event names no directory. Only the kinds that print the tag call
// it, so a kind that ignores it costs no memo lock or LRU write.
func (r *Reporter) dirTag(ev runner.Event) string {
	if r.MultiDir && ev.Dir != "" {
		return r.tagFor(ev.Dir)
	}
	return ""
}

// writePainted appends paint(k, text) directly to buf without allocating.
func (r *Reporter) writePainted(buf *bytes.Buffer, k normalize.Kind, text string) {
	if !r.Pal.On {
		if k == normalize.Error {
			buf.WriteByte('!')
		}
		buf.WriteString(text)
		return
	}
	var prefix string
	switch k {
	case normalize.DiffAdd:
		prefix = ansiGreen
	case normalize.DiffDel:
		prefix = ansiRed
	case normalize.DiffMeta:
		prefix = ansiBold
	case normalize.Thinking:
		prefix = ansiThink
	case normalize.Error:
		prefix = "\x1b[31m!"
	default:
		buf.WriteString(text)
		return
	}
	buf.WriteString(prefix)
	buf.WriteString(text)
	buf.WriteString(ansiReset)
}

// paint colors one agent output line by what it is. Diffs are the case that
// matters: a pasted patch is unreadable without the signs standing out.
func (r *Reporter) paint(k normalize.Kind, text string) string {
	// Color off, every kind below wraps to its bare text except Error,
	// whose mark must survive: settle that here instead of switching
	// per line to reach the same default.
	if !r.Pal.On {
		if k == normalize.Error {
			var b strings.Builder
			b.Grow(1 + len(text))
			b.WriteByte('!')
			b.WriteString(text)
			return b.String()
		}
		return text
	}
	switch k {
	case normalize.DiffAdd:
		return r.Pal.Green(text)
	case normalize.DiffDel:
		return r.Pal.Red(text)
	case normalize.DiffMeta:
		return r.Pal.Bold(text)
	case normalize.Thinking:
		return r.Pal.Think(text)
	case normalize.Error:
		// Errors are red everywhere else this program renders them (the
		// dashboard's feed, doctor's failures, the Summary's tally); yellow
		// here would read as a warning, one degree softer than what it is.
		//
		// The ! is the dashboard's feedMarkError, and it is here for the same
		// reason. Every other line kind names itself in its own text: a diff
		// carries the sign it was added or removed with, a result line begins
		// RESULT: or PATH:, reasoning is italic, progress says what it is
		// doing. An error is the agent's own sentence about something that
		// broke, so under --no-color, on a monochrome terminal, or to a reader
		// who cannot separate the hues, the one line kind a narrowed feed
		// exists to surface read as ordinary narration (SC 1.4.1). This is the
		// path a screen reader and a monochrome terminal actually read, so the
		// mark cannot live only on the dashboard.
		return r.Pal.wrapPrefix("\x1b[31m!", text)
	default:
		return text
	}
}
