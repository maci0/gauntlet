// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runx"
)

// Kind identifies what an Event reports. Values are stable: they are the "ev"
// field of every line written to the run journal.
type Kind string

const (
	EvRunStart    Kind = "run_start"
	EvLoopStart   Kind = "loop_start"
	EvReviewStart Kind = "review_start"
	EvReviewEnd   Kind = "review_end"
	EvMerge       Kind = "merge"
	EvPullRequest Kind = "pull_request"
	EvCommit      Kind = "commit"
	EvLoopEnd     Kind = "loop_end"
	EvRunEnd      Kind = "run_end"
	EvStepStart   Kind = "step_start" // an agent began a step that is no review
	EvStepEnd     Kind = "step_end"
	EvUsage       Kind = "usage"  // an agent reported more tokens mid-run
	EvLog         Kind = "log"    // runner narration; a Status says how the named attempt ended
	EvOutput      Kind = "output" // one normalized line from an agent
	EvReload      Kind = "reload" // a new binary is on disk
)

// Status is the outcome of one review.
type Status string

const (
	StatusOK          Status = "ok"
	StatusFail        Status = "fail"
	StatusTimeout     Status = "timeout"
	StatusInterrupted Status = "interrupted"
	StatusSkipped     Status = "skipped"  // the agent said the review does not apply here
	StatusConflict    Status = "conflict" // ran fine, but its branch would not merge
)

// Failed reports whether a status should make the run exit nonzero. A skip
// does not: the review ran and found nothing of its subject to work on.
//
// The default is failure for a status this build does not name: one a
// newer binary wrote across a hot reload is not a pass. Reading it as
// success would exit 0 over a review whose outcome this build cannot affirm,
// and would disagree with the journal index, which buckets it in `other`
// and counts `other` in its FAILED column (docs/RUNS.md). Only the statuses
// that affirmatively say the run is intact pass: ok, skipped, interrupted.
//
// The empty status does not fail: publishReviewEnd always stamps one, so
// empty reaches here only as publication metadata recovered without an
// agent (see Stats.fold), which is no outcome to count either way. It is
// excluded from the tally there, not failed here.
func (s Status) Failed() bool {
	switch s {
	case StatusOK, StatusSkipped, StatusInterrupted, "":
		return false
	}
	return true
}

// NeverStarted reports whether ev ends a review that a stop reached before its
// agent launched. The journal keeps the ending, but nothing ran.
func (ev Event) NeverStarted() bool {
	return ev.Kind == EvReviewEnd && ev.Status == StatusInterrupted && ev.PromptSHA == ""
}

// NotLanded reports whether ev overturns the passing end of a review: it ran,
// but its work was not merged or published. Agent is who ran it, and Status the
// outcome the run counts.
func (ev Event) NotLanded() bool {
	return (ev.Kind == EvMerge || ev.Kind == EvPullRequest) && ev.Agent != "" && ev.Status != StatusOK
}

// Event is one thing that happened during a run. It is both the TUI's input
// and one line of the JSONL journal, so fields stay flat and omitempty.
type Event struct {
	Kind Kind      `json:"ev"`
	Time time.Time `json:"ts"`

	Dir    string `json:"dir,omitempty"`
	Review string `json:"review,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Loop   int    `json:"loop,omitempty"`
	// Lane is the 1-based worker ID for work assigned to a persistent lane.
	// Zero means no worker, including sequential runs and unassigned work.
	Lane int `json:"lane,omitempty"`

	// PromptSHA is the SHA-256, hex-encoded, of the review body this launch
	// ran from, before Compose wraps it in rules and a suffix. It sits on
	// review_start and review_end: the journal then answers which prompt
	// body produced this output without the file still existing or matching
	// what ran. Empty when no body was fingerprinted: an unknown name, an
	// unreadable prompt, or a review taken from the queue after a cancel.
	PromptSHA string `json:"prompt_sha256,omitempty"`

	// Attempt is which try this is, from 1. Above 1 it says a retry is under
	// way, which is otherwise invisible: the review looks like it restarted.
	Attempt int `json:"attempt,omitempty"`

	// SpanID is the review_start span Config.TraceChild named for this
	// attempt; not journaled.
	SpanID string `json:"-"`

	Status   Status  `json:"status,omitempty"`
	ExitCode *int    `json:"exit_code,omitempty"`
	Elapsed  float64 `json:"elapsed_s,omitempty"`

	// Lines added and removed by this review, or by this loop. Nil when git is
	// unavailable, or when concurrent reviews share one tree and no honest
	// attribution is possible.
	Ins *int `json:"ins,omitempty"`
	Del *int `json:"del,omitempty"`

	// Tokens is what the review used: so far on EvUsage, in all on EvReviewEnd,
	// which leaves out the attempts a retry replaced. On EvStepEnd, the step's.
	Tokens int `json:"tokens,omitempty"`
	// Thinking is the reasoning share of Tokens, when the agent reports it.
	Thinking int `json:"thinking,omitempty"`

	Branch string `json:"branch,omitempty"`
	Base   string `json:"base,omitempty"`
	URL    string `json:"url,omitempty"`

	// Text carries narration (EvLog), agent output (EvOutput), the step
	// (EvStepStart, EvStepEnd: "commit", or "conflict" with the Review whose
	// branch would not merge, "upstream" for the remote's), or a detail string
	// on other events.
	Text string `json:"text,omitempty"`
	// Control carries a live change on an EvLog event.
	Control *ControlChange `json:"control,omitempty"`
	// LineKind classifies EvOutput text.
	LineKind normalize.Kind `json:"line_kind,omitempty"`
	Repeat   int            `json:"repeat,omitempty"`

	// Version appears on EvRunStart so a journal line is self-describing.
	Version string   `json:"version,omitempty"`
	Agents  []string `json:"agents,omitempty"`
	Total   int      `json:"total,omitempty"` // reviews scheduled per loop
	// Seed is the effective RNG seed, on EvRunStart only: review shuffles and
	// agent sampling replay from it.
	Seed uint64 `json:"seed,omitempty"`
}

// Bus fans one run's events out to every subscriber (logger, journal, TUI).
//
// Publishing must never block the scheduler: an agent that prints thousands of
// lines per second cannot be allowed to slow the reviews down. Output, live
// usage ticks, and steps are therefore droppable; results are never dropped.
//
// Background publishers (the auto-update check, the hot-reload watcher) can
// still hold a live event when the run ends, so a Publish that lands after
// Close is dropped rather than sent into a closed channel.
type Bus struct {
	mu     sync.RWMutex
	subs   []chan Event
	closed bool

	// inflight counts the Publish calls that have read the subscriber list and
	// are delivering to it. A delivery to a stalled subscriber blocks, and it
	// must not block anything else: Close waits on this counter instead of on
	// the subscriber lock, and a subscriber list that is being read is never
	// mutated under a reader.
	inflight sync.WaitGroup

	// clockMu guards sleepFn and afterFn. nowFn uses an atomic pointer so every
	// Publish reads the clock lock-free.
	clockMu sync.RWMutex

	// nowFn is the run's clock. It stamps events that arrive without a
	// timestamp of their own, and the runner reads it for start time,
	// elapsed, the runtime budget, and a clock-derived seed. Injectable
	// for tests; nil means time.Now.
	nowFn atomic.Pointer[func() time.Time]
	// sleepFn is the run's only wait on the review path, the pause between two
	// attempts of a failed review. Its length is already a pure function of
	// the seed, so the wait is the last thing between a run and a replay that
	// spends simulated time instead of seconds. Injectable for tests and
	// simulation; nil means a real timer.
	sleepFn func(ctx context.Context, d time.Duration) bool
	// afterFn is the run's timer: it fires a channel after d on the same
	// clock now reads, so a launch timeout is a function of simulated
	// elapsed time in a replay rather than of host speed. Injectable for
	// tests and simulation together with now; nil means a real stoppable
	// timer. The channel cannot outlive its stop: a launch that ends
	// inside its timeout stops the timer here, so a long run does not
	// accumulate one live runtime timer per review.
	afterFn TimerFn
}

// NewBus returns an empty bus with the wall clock and real timers. Callers
// that inject a test or simulated clock set the clock, wait, and timer on
// it through SetClock, SetSleep, and SetAfter, which synchronize against
// the publishers already running rather than racing their reads.
func NewBus() *Bus { return &Bus{} }

// SetClock installs now as the bus clock, safe against concurrent
// Publish, Clock, and AfterFn calls. A nil now restores wall time.
func (b *Bus) SetClock(now func() time.Time) {
	if now == nil {
		b.nowFn.Store(nil)
		return
	}
	b.nowFn.Store(&now)
}

// SetSleep installs sleep as the bus wait, safe against concurrent
// sleep calls. A nil sleep restores a real timer.
func (b *Bus) SetSleep(sleep func(ctx context.Context, d time.Duration) bool) {
	b.clockMu.Lock()
	b.sleepFn = sleep
	b.clockMu.Unlock()
}

// TimerFn arms a timer for d and returns its channel plus the stop that
// releases it. Every production caller stops what it arms, on every exit
// (see procOpts.after); an injected fake may return a nil stop, which
// callers treat as a no-op.
type TimerFn func(d time.Duration) (<-chan time.Time, func())

// timerStop adapts a TimerFn stop so a nil one never panics a caller.
func timerStop(stop func()) func() {
	if stop == nil {
		return func() {}
	}
	return stop
}

// realTimer is TimerFn over a runtime timer: the default when no clock
// is injected, and the production path.
func realTimer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

// SetAfter installs after as the bus timer, safe against concurrent
// AfterFn calls. A nil after restores a real stoppable timer.
func (b *Bus) SetAfter(after TimerFn) {
	b.clockMu.Lock()
	b.afterFn = after
	b.clockMu.Unlock()
}

// now is the bus clock: the injected Now, or wall time. Nil-safe so New can
// stamp a start time before the runner exists.
func (b *Bus) now() time.Time {
	if b == nil {
		return time.Now()
	}
	if p := b.nowFn.Load(); p != nil {
		return (*p)()
	}
	return time.Now()
}

// Clock returns the bus's clock as a handle, so a consumer outside this
// package (the dashboard, the reporter) reads the same one the runner does
// rather than its own wall clock. Wall time when none was injected. The
// handle re-reads the clock on every call, so a caller holding it across
// goroutines sees a later set.
func (b *Bus) Clock() func() time.Time {
	if b == nil {
		return time.Now
	}
	return func() time.Time { return b.now() }
}

// AfterFn returns the bus's timer as a handle, so a launch timeout fires on
// the same clock the bus reads rather than on its own wall timer. Wall time
// when none was injected. The handle re-reads the timer on every call, as
// Clock's does.
func (b *Bus) AfterFn() TimerFn {
	if b == nil {
		return realTimer
	}
	return b.timer
}

// timer uses the injected clock or a stoppable wall timer.
func (b *Bus) timer(d time.Duration) (<-chan time.Time, func()) {
	if b != nil {
		b.clockMu.RLock()
		after := b.afterFn
		b.clockMu.RUnlock()
		if after != nil {
			ch, stop := after(d)
			return ch, timerStop(stop)
		}
	}
	return realTimer(d)
}

// sleep waits for d and reports whether the context remained active.
func (b *Bus) sleep(ctx context.Context, d time.Duration) bool {
	if b != nil {
		b.clockMu.RLock()
		sleep := b.sleepFn
		b.clockMu.RUnlock()
		if sleep != nil {
			return sleep(ctx, d)
		}
	}
	return runx.SleepCtx(ctx, d)
}

// Subscribe returns a channel receiving every future event. It is safe to call
// while a run is publishing; the returned channel is closed by Close. On a
// closed bus it returns an already-closed channel, so a late subscriber drains
// immediately instead of waiting forever.
func (b *Bus) Subscribe(buffer int) <-chan Event {
	if buffer < 0 {
		buffer = 0
	}
	ch := make(chan Event, buffer)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		close(ch)
		return ch
	}
	b.subs = append(b.subs, ch)
	return ch
}

// Droppable reports whether a full subscriber may miss this event, and
// whether it is written to the run journal. Output and live usage are
// high-volume and reconstructible (the final counts ride on review_end). A step
// is drawn while it runs, its result is a log line, and a conflict step holds
// the merge lock, where no publish may block. Everything else is a result and
// is delivered and journaled.
func Droppable(k Kind) bool {
	return k == EvOutput || k == EvUsage || k == EvStepStart || k == EvStepEnd
}

// Publish delivers an event to every subscriber. Droppable kinds are skipped
// for a subscriber whose buffer is full; every other kind blocks until
// delivered. After Close it does nothing.
//
// The subscriber list is read under the lock and the deliveries happen outside
// it, because a delivery to a subscriber that stopped draining blocks, and
// holding the lock across it would park every Subscribe and Close behind that
// one subscriber. Close waits for the deliveries already under way before it
// closes the channels, which is why the snapshot is safe.
func (b *Bus) Publish(e Event) {
	// Elapsed is journaled as JSON, which cannot represent NaN or
	// infinities: one such value would fail that event's encode and lose
	// the record. Clock arithmetic on durations cannot produce them in
	// practice, the same guard journal.Summary carries. A negative span
	// (a clock stepped backwards between start and stamp) is likewise
	// dropped to zero, which readers treat as no measurement rather
	// than as a review that ended before it began.
	//
	// The range guard matches the readers (humanize.Seconds, which every
	// consumer of elapsed_s goes through): a finite value at or past the
	// nanosecond ceiling (~292 years of seconds), or one below a
	// nanosecond, marshals fine here but reads back as missing
	// downstream, so the journal would hold a span no reader can use
	// beside a record that claims one. Dropping it to zero at the bus
	// keeps the written value and the read value in agreement. Legitimate
	// producers emit Duration.Seconds(), whose smallest nonzero output
	// is 1e-9 (one nanosecond, admitted) and whose maximum the readers
	// already refuse, so no measurable span is lost.
	if math.IsNaN(e.Elapsed) || math.IsInf(e.Elapsed, 0) || e.Elapsed < 0 ||
		e.Elapsed >= float64(math.MaxInt64)/float64(time.Second) ||
		e.Elapsed*float64(time.Second)+0.5 < 1.5 {
		e.Elapsed = 0
	}
	if e.Time.IsZero() {
		e.Time = b.now()
	}
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return
	}
	subs := b.subs
	b.inflight.Add(1)
	b.mu.RUnlock()
	defer b.inflight.Done()
	droppable := Droppable(e.Kind)
	for _, ch := range subs {
		if droppable {
			select {
			case ch <- e:
			default:
			}
			continue
		}
		ch <- e
	}
}

// Close closes every subscriber channel, after the deliveries already in
// flight have finished, so no send lands on a closed channel. Later Publish
// calls are dropped, and Close itself is idempotent.
func (b *Bus) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := b.subs
	b.subs = nil
	b.mu.Unlock()
	b.inflight.Wait()
	for _, ch := range subs {
		close(ch)
	}
}
