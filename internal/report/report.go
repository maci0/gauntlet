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
// so everything a line touches is guarded by mu: Out, which a caller need not
// make goroutine-safe, and the two scratch fields below it.
type Reporter struct {
	mu       sync.Mutex
	outBuf   bytes.Buffer // the output line being assembled
	prefixes []linePrefix // most recently used first, at most prefixMemoMax
	Out      io.Writer
	Pal      Palette
	Dirs     []string // the run's directories: a line names its own when there are several
	Quiet    bool
	// Now stamps a line whose event carried no timestamp of its own. Nil
	// means time.Now; the run's own clock is passed in so a line written
	// outside the event stream reads the same clock the events do.
	Now func() time.Time
}

// linePrefix is the sanitized "[dir] review │ " that output lines from one
// directory and review open with.
type linePrefix struct{ dir, review, text string }

// prefixMemoMax bounds Reporter.prefixes: more than the lanes a run
// interleaves, and few enough to search in order.
const prefixMemoMax = 16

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
	var buf [16]byte
	clock := humanize.AppendClock(buf[:0], at)
	var b strings.Builder
	b.Grow(len("[] \n") + len(clock) + len(clean))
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

// prefix returns what ev's output line opens with. It is memoized per lane:
// parallel lanes interleave their lines, and each prefix costs a Base and two
// Sanitize scans. r.mu is held.
func (r *Reporter) prefix(ev runner.Event) string {
	for i, p := range r.prefixes {
		if p.dir == ev.Dir && p.review == ev.Review {
			copy(r.prefixes[1:i+1], r.prefixes[:i])
			r.prefixes[0] = p
			return p.text
		}
	}
	if len(r.prefixes) < prefixMemoMax {
		r.prefixes = append(r.prefixes, linePrefix{})
	}
	copy(r.prefixes[1:], r.prefixes)
	text := r.Pal.Dim(r.dirTag(ev) + normalize.Sanitize(ev.Review) + " │ ")
	r.prefixes[0] = linePrefix{dir: ev.Dir, review: ev.Review, text: text}
	return text
}

func (r *Reporter) handle(ev runner.Event) {
	switch ev.Kind {
	case runner.EvRunStart:
		// The effective seed, not the configured one: --seed 0 derives it
		// from the clock, so this is the only place a headless run states
		// the seed that replays it.
		r.Logf(ev.Time, "%sseed %d, rerun with --seed %d", r.dirTag(ev), ev.Seed, ev.Seed)
	case runner.EvLog, runner.EvReload:
		r.Logf(ev.Time, "%s%s", r.dirTag(ev), ev.Text)
	case runner.EvOutput:
		if r.Quiet {
			return
		}
		// The high-volume kind: assembled in a reused buffer, written once.
		r.mu.Lock()
		defer r.mu.Unlock()
		r.outBuf.Reset()
		r.outBuf.WriteString(r.prefix(ev))
		r.writePainted(ev.LineKind, ev.Text)
		if ev.Repeat > 1 {
			r.outBuf.WriteByte(' ')
			if r.Pal.On {
				r.outBuf.WriteString(ansiDim)
			}
			var numBuf [20]byte
			r.outBuf.WriteString("(x")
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

// dirTag names ev's directory in a run over several, and is "" otherwise. The
// reviewed repository chose that name, so it is sanitized here: an output line
// does not go through Logf.
func (r *Reporter) dirTag(ev runner.Event) string {
	if len(r.Dirs) < 2 || ev.Dir == "" {
		return ""
	}
	return "[" + normalize.Sanitize(humanize.ShortestTail(ev.Dir, r.Dirs)) + "] "
}

// writePainted appends one agent output line to outBuf, colored by what it is.
// Diffs are the case that matters: a pasted patch is unreadable without the
// signs standing out. An error keeps its "!" without color, so its state never
// rests on hue alone (SC 1.4.1).
func (r *Reporter) writePainted(k normalize.Kind, text string) {
	if !r.Pal.On {
		if k == normalize.Error {
			r.outBuf.WriteByte('!')
		}
		r.outBuf.WriteString(text)
		return
	}
	style := ""
	bang := false
	switch k {
	case normalize.DiffAdd:
		style = ansiGreen
	case normalize.DiffDel:
		style = ansiRed
	case normalize.DiffMeta:
		style = ansiBold
	case normalize.Thinking:
		style = ansiThink
	case normalize.Error:
		style = ansiRed
		bang = true
	}
	if style == "" {
		r.outBuf.WriteString(text)
		return
	}
	r.outBuf.WriteString(style)
	if bang {
		r.outBuf.WriteByte('!')
	}
	r.outBuf.WriteString(text)
	r.outBuf.WriteString(ansiReset)
}
