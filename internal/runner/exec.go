// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runx"
	"github.com/maci0/gauntlet/internal/streamjson"
)

// killGrace is how long a process group gets between SIGTERM and SIGKILL.
const killGrace = 10 * time.Second

// ACP servers should exit when their input closes, but some keep running.
const acpExitGrace = time.Second

// drainGrace is how long the output readers get to see EOF after the child
// is gone before runProc returns and closes their descriptors out from under
// them. A var only so tests can shrink it; production always sees the
// default. Lanes run concurrent launches that read it, so tests write it
// through setDrainGrace: a plain write racing a lane's read is a data race.
// Same guard as retryDelays in attempt.go.
var drainGrace = 5 * time.Second

var drainGraceMu sync.RWMutex

func getDrainGrace() time.Duration {
	drainGraceMu.RLock()
	defer drainGraceMu.RUnlock()
	return drainGrace
}

func setDrainGrace(d time.Duration) {
	if d < 0 {
		d = 0
	}
	drainGraceMu.Lock()
	defer drainGraceMu.Unlock()
	drainGrace = d
}

// maxLineBytes bounds one logical line handed to the parsers. Agent output is
// untrusted, and a single physical line can be megabytes (a minified bundle,
// an embedded tool result). Above the cap a line is emitted in chunks rather
// than ending the read: a reader that gives up on an overlong line stops
// draining the pipe, the child then blocks on write and sits there until the
// timeout kills it, so one huge line would burn the review's whole budget on
// display plumbing. A var only so tests can shrink it; production always
// sees the default. Pump goroutines read it per chunk, so tests write it
// through setMaxLineBytes for the same reason as setDrainGrace.
var maxLineBytes = 4 << 20

var maxLineBytesMu sync.RWMutex

func getMaxLineBytes() int {
	maxLineBytesMu.RLock()
	defer maxLineBytesMu.RUnlock()
	return maxLineBytes
}

func setMaxLineBytes(n int) {
	// A non-positive cap disables the chunking bound scanLines chunks
	// against: len(buf) >= limit holds from the first bufferful, so
	// every line arrives pre-cut at the read-buffer size instead of
	// whole. The production default is positive; a test shrinking the
	// cap below it still passes a positive n.
	if n <= 0 {
		n = 1
	}
	maxLineBytesMu.Lock()
	defer maxLineBytesMu.Unlock()
	maxLineBytes = n
}

// streamLineCols is the cap on one line of agent output, shared by the
// normalizer and by stream events that bypass it (thinking lines, raw echo).
// It counts code points, not terminal cells, so it bounds how much text a line
// can carry rather than how wide it renders.
const streamLineCols = 2000

// live is every agent process group this process has started and has not yet
// released. It exists for one exit path: a force-kill leaves the process
// through os.Exit, which runs no deferred function, so the group kill runProc
// defers on every other exit never fires and the agent subtree is reparented to
// init and keeps running with the reviewed worktree still open. The registry is
// what KillAgents can reach when there is no longer a deferred call to run.
var live = struct {
	sync.Mutex
	groups map[*exec.Cmd]struct{}
}{groups: map[*exec.Cmd]struct{}{}}

// trackAgent registers a started agent's process group and returns the release
// that drops it. It is deferred by the caller, so the registry holds a child
// only while that child is one runProc has not returned from.
func trackAgent(cmd *exec.Cmd) func() {
	live.Lock()
	live.groups[cmd] = struct{}{}
	live.Unlock()
	return func() {
		live.Lock()
		delete(live.groups, cmd)
		live.Unlock()
	}
}

// KillAgents SIGKILLs every agent process group still running in this process.
// It is what an abrupt exit calls before leaving, so no agent outlives the run
// that launched it.
func KillAgents() {
	live.Lock()
	groups := make([]*exec.Cmd, 0, len(live.groups))
	for cmd := range live.groups {
		groups = append(groups, cmd)
	}
	live.Unlock()
	for _, cmd := range groups {
		runx.KillGroup(cmd, syscall.SIGKILL)
	}
}

// procResult is the outcome of one agent process.
type procResult struct {
	ACPSession string
	// ExitCode is the agent's own status: 0 on success, its exit code on a
	// normal failure, 128+signal when a signal ended it, and -1 only when no
	// status is available (a launch failure, or a child left unreaped).
	ExitCode int
	TimedOut bool
	Canceled bool
	Usage    agent.Usage
	Billing  billingReport
	// Subject is the commit subject the agent printed for its change, empty
	// when it printed none.
	Subject string
	// FileNotes are the per-file "what was done" lines the agent printed.
	FileNotes []agent.FileNote
	// Skipped is set when the agent's last RESULT line declined the review,
	// and SkipReason is the reason it printed, which may be empty.
	Skipped    bool
	SkipReason string
	// Note is the agent's last non-empty output line, redacted and cut to one
	// line. It is the only statement of why a run stopped where it did: an
	// agent reports a spent quota, a rejected key, or an unknown model on that
	// line and nowhere else. The caller uses it to explain a failure and to
	// decide whether running the same launch again could differ.
	Note string
	Err  error // launch failure only
	// StreamErr is set when the agent's output pipe broke part way through,
	// so the tail this result was parsed from is short. Subject, FileNotes,
	// Note, and Usage are then whatever the agent managed to print before the
	// break, which reads as a complete answer unless a caller checks. It is
	// separate from Err because the process ran and exited on its own terms.
	StreamErr error
	// OverBudget is set when a helper launch was stopped by its token
	// cap (cappedLaunch), so the caller can say the budget, not a
	// timeout or a failure, ended it. A review launch reports the same
	// fact through its cap's spent() instead.
	OverBudget bool
}

// procOpts configures one agent launch.
type procOpts struct {
	Tool                    string
	ACPPrompt               *string
	ACPModel                string
	ACPEffort               string
	ACPResume               string
	ACPMode                 string
	ACPRequireResume        bool
	ACPRejectKimiCode       bool
	ACPPreflightErr         error
	ACPEnv                  []string
	ACPFallbackArgv         []string
	ACPFallbackStream       bool
	ACPFallbackAuth         bool
	ACPFallbackInvalidModel bool
	NoSandbox               bool
	SandboxWrite            []string
	Argv                    []string
	Dir                     string
	Timeout                 time.Duration
	// Sink receives normalized output lines. nil discards output (still
	// drained, so the agent never blocks on a full pipe).
	Sink func(normalize.Line)
	// Raw echoes output verbatim instead of normalizing it.
	Raw bool
	// Stream says the agent was asked for machine-readable output, so lines
	// are parsed as JSON events before falling back to text normalization.
	Stream bool
	// MaxLinesPerSec bounds the sink; 0 is unlimited.
	MaxLinesPerSec int
	// Now is the clock the output normalizer rate-limits against and the
	// span runProc charges the first attempt against. nil means time.Now,
	// matching normalize.Config. Production wiring passes the run clock
	// (startedAt + monotonic elapsed), whose readings carry a monotonic
	// component, so the charged span is immune to NTP steps and, under a
	// pinned replay clock, charges the elapsed simulator time instead of
	// machine speed.
	Now func() time.Time
	// After is the timer the launch timeout and kill graces fire on. Nil
	// means a real stoppable timer. Production wiring passes the run bus's
	// timer, the same handle Now's clock drives, so whether a launch times
	// out is a function of that clock's elapsed time: under a pinned replay
	// clock the timeout fires on simulated time, not on how fast the host
	// happened to run the child. The stop return is what releases the
	// timer a finished launch leaves behind, so it is never dropped.
	After TimerFn
	// Usage is called whenever the agent reports a larger token count than
	// before, so a dashboard can show throughput while the agent is still
	// running. Agents that report usage only at exit call it once.
	Usage func(agent.Usage)
	// Envelope is Usage's narrower half: it is called with what the agent's
	// machine-readable output stated, and never with a figure matched out of
	// the prose. A caller that acts on the number it is given (stopping a
	// review, refusing a result) takes this one, because a model that printed
	// "Total tokens: 4000000" would otherwise be able to act on its own
	// account.
	Envelope   func(agent.Usage)
	admitCost  func() error
	settleCost func(billingReport)
	// Env is appended to the inherited environment after ACPEnv and survives
	// the ACP fallback. os/exec keeps the last value of a duplicated key, so an
	// entry replaces an inherited one.
	Env []string
}

// runProc launches one agent, streams its output, and enforces the timeout.
//
// The child runs in its own session (which is also its own process group, so
// a timeout can kill the whole tree, not just the launcher). The session is
// the part that matters: a new session has no controlling terminal, so the
// agent cannot open /dev/tty at all. Closing its stdin is not enough --
// nothing stops a CLI from opening /dev/tty itself and putting the shared
// terminal into raw mode, at which point Ctrl+C stops generating SIGINT for
// anyone and the operator cannot stop the run. The kernel's own guard against
// this (SIGTTOU stops a background process that touches termios) only
// restrains polite programs: a runtime that ignores SIGTTOU, as Node-style
// CLIs routinely do, sails straight through it. stdin is /dev/null except
// for ACP, where it carries only the protocol messages from the runner.
//
// The span the first attempt costs the fallback is charged from o.Now, the
// injected run clock, not a private wall reading. In production that clock
// is anchored on a monotonic reading, so an NTP step between the two reads
// cannot skip the fallback or extend it. Under a pinned replay clock it
// charges exactly the simulated elapsed time, so whether the fallback runs
// is a function of the seed and the simulated schedule rather than of how
// fast the host happened to execute the first attempt. A caller that passes
// no clock still gets this: nil falls back to time.Now.
func runProc(ctx context.Context, o procOpts) procResult {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	launch := func(o procOpts) procResult {
		if o.admitCost != nil {
			if err := o.admitCost(); err != nil {
				return procResult{ExitCode: -1, Err: err, Canceled: true}
			}
		}
		result := runProcOnce(ctx, o)
		if errors.Is(result.StreamErr, errCostAdmission) {
			result.Err, result.Canceled = result.StreamErr, true
		}
		if result.Billing.Attempted && o.settleCost != nil {
			o.settleCost(result.Billing)
		}
		return result
	}
	started := now()
	result := launch(o)
	if (!errors.Is(result.StreamErr, errACPProtocolUnsupported) && !errors.Is(result.StreamErr, errACPAgentUnsupported) && !errors.Is(result.StreamErr, errACPConfigUnsupported) && !errors.Is(result.StreamErr, errACPResumeUnsupported) && !(o.ACPFallbackAuth && errors.Is(result.StreamErr, errACPAuthenticationRequired)) && !(o.ACPFallbackInvalidModel && errors.Is(result.StreamErr, errACPInvalidModel))) || len(o.ACPFallbackArgv) == 0 || result.TimedOut || result.Canceled || ctx.Err() != nil {
		return result
	}
	if o.Timeout > 0 {
		// max(..., 0): a clock reading before started (a stepped wall
		// clock under a nil Now, a test double) would otherwise grow the
		// fallback's timeout past the review's own budget.
		elapsed := max(now().Sub(started), 0)
		o.Timeout -= elapsed
		if o.Timeout <= 0 {
			// The budget spent on the first attempt is spent: the
			// fallback must not start, or it would pass its verdict
			// (a fallback success) after the launch timeout already
			// elapsed -- a pass on a timed-out launch. Refuse it
			// here rather than in runProcOnce, where a zero Timeout
			// means "no bound" and would run the fallback for free.
			// The ACP result itself stands (not TimedOut): its own
			// clock never fired its timer -- it ended on its own
			// answer before the budget charged here was computed --
			// and callers read its StreamErr/ExitCode as the launch's
			// verdict. Stamping TimedOut would reclassify a fast ACP
			// refusal on a slow host as a timeout; returning the
			// result unchanged is the refusal, and the fallback
			// simply never starts (see
			// TestACPFallbackTimeoutChargesInjectedClock).
			return result
		}
	}
	o.Argv, o.Stream = o.ACPFallbackArgv, o.ACPFallbackStream
	o.ACPPrompt, o.ACPEnv, o.ACPFallbackArgv = nil, nil, nil
	return launch(o)
}

// after is the launch timer: the injected After, or a real timer. Every
// timer runProcOnce arms through here is stopped (or fired) before it
// returns, so a review that finishes inside its 30m timeout does not leave
// a live runtime timer and its channel behind for the rest of a
// --max-loops 0 run. Production reaches here through Bus.AfterFn with no
// clock injected, which arms a real timer whose stop is the one below;
// discarding it was the leak. An injected fake may return a nil stop, a
// no-op here.
func (o procOpts) after(d time.Duration) (<-chan time.Time, func()) {
	if o.After != nil {
		ch, stop := o.After(d)
		return ch, timerStop(stop)
	}
	return realTimer(d)
}

func runProcOnce(ctx context.Context, o procOpts) procResult {
	if ctx.Err() != nil {
		return procResult{ExitCode: -1, Canceled: true}
	}
	if o.ACPPreflightErr != nil {
		return procResult{ExitCode: -1, Err: o.ACPPreflightErr}
	}
	if len(o.Argv) == 0 {
		return procResult{ExitCode: -1, Err: errors.New("empty command")}
	}
	cmd := exec.Command(o.Argv[0], o.Argv[1:]...)
	cmd.Dir = o.Dir
	cmd.Env = append(append(runx.EnvIn(o.Dir), o.ACPEnv...), o.Env...)
	// The bunx dsh fallback fetches the pinned package at launch, so it
	// runs under the registry pin (see agent.DshFetchEnv); other agents
	// inherit the operator environment untouched.
	if agent.IsDshFetch(o.Argv) {
		cmd.Env = runx.OverlayOn(cmd.Env, agent.DshFetchEnv())
	}
	if o.Tool == "microagent" {
		for i, entry := range cmd.Env {
			if value, ok := strings.CutPrefix(entry, "OTEL_METRICS_EXPORTER="); ok {
				cmd.Env[i] = childMetrics(value)
			}
		}
	}
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if !o.NoSandbox {
		var err error
		cmd, err = sandboxCommand(cmd, o)
		if err != nil {
			return procResult{ExitCode: -1, Err: err}
		}
	}
	var acpIn *os.File
	// acpSessionID is written by the ACP goroutine and read after the
	// drain below joins it, so it needs no guard of its own.
	acpSessionID := ""
	if o.ACPPrompt != nil {
		read, write, err := os.Pipe()
		if err != nil {
			return procResult{ExitCode: -1, Err: err}
		}
		cmd.Stdin, acpIn = read, write
		defer read.Close()
		defer write.Close()
	}

	// Explicitly owned pipes, not cmd.StdoutPipe: Wait closes the pipes it
	// created as soon as the process exits, which silently truncates whatever
	// the readers had not consumed yet (the usage line lives at the very end,
	// so it is exactly what gets lost). Here the parent owns the read ends and
	// Wait cannot touch them.
	outR, outW, err := os.Pipe()
	if err != nil {
		return procResult{ExitCode: -1, Err: err}
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return procResult{ExitCode: -1, Err: err}
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	if err := cmd.Start(); err != nil {
		outR.Close()
		outW.Close()
		errR.Close()
		errW.Close()
		return procResult{ExitCode: -1, Err: err}
	}
	// The child holds its own copies now; the parent must drop the write ends
	// or the readers never see EOF.
	outW.Close()
	errW.Close()
	// Kill the entire session group on all exit paths, including the normal
	// one: a grandchild that outlived the agent (a background task, a
	// language server) must not survive the review as an orphaned process.
	// terminate already kills the group on the timeout and cancel paths;
	// this catches the happy path where the agent exited on its own but a
	// grandchild is still running. Matches probeUsage's defer runx.KillGroup.
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	// Registered so KillAgents can reach this child from the one exit that runs
	// no defer at all: the force-kill, which leaves through os.Exit.
	defer trackAgent(cmd)()
	defer func() {
		outR.Close()
		errR.Close()
	}()

	tail := agent.NewTail(agent.TailBytes)
	var wg sync.WaitGroup
	// A pipe that breaks mid-stream truncates the tail, and the subject, note,
	// and file notes parsed from it look exactly like ones the agent really
	// printed. The first error is kept and reported so a caller can treat a
	// cut-short transcript as a failure rather than as the whole answer.
	var streamMu sync.Mutex
	var streamErr error
	recordStreamErr := func(err error) {
		if err == nil {
			return
		}
		streamMu.Lock()
		if streamErr == nil {
			streamErr = err
		}
		streamMu.Unlock()
	}

	// Live usage tracking. Counters an agent prints are cumulative within a
	// run, so the maximum seen so far is the current value.
	var usageMu sync.Mutex
	live := agent.Usage{Output: -1, Thinking: -1, Total: -1}
	// emitting is cleared once the result is being assembled, so a pump that
	// outlives drainGrace cannot publish usage or output for a review that
	// has already ended: those events are keyed by agent, and would land on
	// whatever that agent starts next. The flag is cleared under usageMu, and
	// callbacks is incremented under the same lock, so a Sink or Usage call
	// cannot start after the clear, and in-flight ones finish before return.
	var emitting atomic.Bool
	emitting.Store(true)
	var callbacks sync.WaitGroup
	var usageReportMu sync.Mutex
	// deliver runs f under the same gate every callback goes through: no call
	// starts once emitting is cleared, and the wait for the in-flight ones
	// happens before the result is assembled.
	deliver := func(f func()) {
		if !emitting.Load() {
			return
		}
		usageMu.Lock()
		if !emitting.Load() {
			usageMu.Unlock()
			return
		}
		callbacks.Add(1)
		usageMu.Unlock()
		defer callbacks.Done()
		f()
	}
	report := func(u agent.Usage) {
		if !u.Known() {
			return
		}
		usageMu.Lock()
		if !emitting.Load() {
			usageMu.Unlock()
			return
		}
		grew := false
		if u.Output > live.Output {
			live.Output, grew = u.Output, true
		}
		if u.Total > live.Total {
			live.Total, grew = u.Total, true
		}
		if u.Thinking > live.Thinking {
			live.Thinking, grew = u.Thinking, true
		}
		snapshot := live
		if !grew || o.Usage == nil {
			usageMu.Unlock()
			return
		}
		usageMu.Unlock()
		deliver(func() {
			usageReportMu.Lock()
			defer usageReportMu.Unlock()
			o.Usage(snapshot)
		})
	}
	observe := func(line string) {
		if o.Usage == nil {
			return
		}
		// Fold-free probe: MayCarryUsage folds the whole line (a copy
		// plus allocation) per agent line. The token regexes are (?i)
		// over ASCII "oken", matching the same lines with no copy; the
		// only loss is a non-ASCII fold to those letters (Kelvin sign
		// to k), a display-only live-rate miss the final parse recovers.
		if !containsFoldASCII(line, "oken") {
			return
		}
		report(agent.ParseUsage([]byte(line)))
	}
	// reported is what the agent's machine-readable output stated, held apart
	// from the prose scrapings that share live. A counter in the envelope is
	// the provider's own figure; a number matched out of a line of text is a
	// guess at something the agent wrote, and in stream mode what the tail
	// holds is the model's own prose. live drives the live rate the dashboard
	// shows, which is a display and reads best as the larger of the two; this
	// is the reading the result is billed from, and a guess does not get to
	// outbid a figure.
	var reported = agent.Usage{Output: -1, Thinking: -1, Total: -1}
	reportEnvelope := func(u agent.Usage) {
		if u.Known() {
			usageMu.Lock()
			reported = maxUsage(reported, u)
			snapshot := reported
			usageMu.Unlock()
			// The provider's own figure, and the only one a caller may act on:
			// report below is also fed the numbers scraped out of prose.
			if o.Envelope != nil {
				deliver(func() { o.Envelope(snapshot) })
			}
		}
		report(u)
	}
	// ACP reports this figure in the final prompt response. It counts toward
	// the run budget, but the prompt has already completed and cannot be
	// stopped as an in-flight over-budget review.
	reportACPFinal := func(u agent.Usage) {
		// OpenCode 2 reports visible output and reasoning separately, so the
		// billed figure is their sum. Only synthesize an output when the
		// provider reported neither output nor a total: with a Total present,
		// an absent Output made from Thinking alone would shadow that Total
		// in Reported() (which prefers Output), billing reasoning tokens
		// instead of the session total the provider stated.
		if o.Tool == "opencode" && u.Thinking >= 0 && u.Output < 0 && u.Total < 0 {
			u.Output = u.Thinking
		} else if o.Tool == "opencode" && u.Thinking > 0 && u.Output >= 0 {
			if u.Output > int(^uint(0)>>1)-u.Thinking {
				u.Output = int(^uint(0) >> 1)
			} else {
				u.Output += u.Thinking
			}
		}
		if !u.Known() {
			return
		}
		usageMu.Lock()
		reported = maxUsage(reported, u)
		usageMu.Unlock()
		report(u)
	}

	var sinkMu sync.Mutex
	var streamCost streamBilling // owned by the stdout pump
	var acpCost billingReport    // owned by the ACP goroutine
	newStreamSink := func(name string) (handle func(line string), flush func()) {
		var norm *normalize.Normalizer
		if o.Sink != nil {
			norm = normalize.New(normalize.Config{
				MaxLinesPerSec: o.MaxLinesPerSec,
				MaxWidth:       streamLineCols,
				Now:            o.Now,
			})
		}
		emit := func(l normalize.Line) {
			if o.Sink == nil {
				return
			}
			usageMu.Lock()
			if !emitting.Load() {
				usageMu.Unlock()
				return
			}
			callbacks.Add(1)
			usageMu.Unlock()
			sinkMu.Lock()
			o.Sink(l)
			sinkMu.Unlock()
			callbacks.Done()
		}
		// A stream may deliver its text as fragments, so each stream keeps the
		// decoder that joins them into lines for its own stream.
		var dec streamjson.Decoder
		handle = func(line string) {
			if name == "stdout" && o.Stream && o.ACPPrompt == nil && o.settleCost != nil {
				streamCost.read(o.Tool, line)
			}
			// In stream mode the agent emits JSON events, which carry usage and
			// separate reasoning from visible output. A line that is not JSON
			// (a warning, a crash) still goes through text normalization, so
			// nothing is swallowed.
			if o.Stream {
				if ev, ok := dec.ParseString(line); ok {
					// The tail feeds the report-line parsers (SUBJECT:, PATH:),
					// which anchor on line starts. What the tail keeps is the
					// event's decoded visible text: inside the JSON envelope
					// those lines sit in one escaped string where the anchors
					// match nothing, which lost every streamed subject and note.
					// The envelope's usage is reported live right here, so
					// dropping it from the tail loses nothing.
					if ev.Text != "" {
						tail.WriteLine(ev.Text)
					}
					reportEnvelope(agent.Usage{
						Output:   pick(ev.Usage.Output),
						Thinking: pick(ev.Usage.Thinking),
						Total:    pick(ev.Usage.Total),
					})
					if norm != nil {
						emitStream(ev, norm, emit)
					}
					return
				}
			}
			tail.WriteLine(line)

			observe(line)
			if norm == nil {
				return
			}
			if o.Raw {
				// Verbatim means the visible characters survive untouched; the
				// escape sequences and controls that could drive or spoof the
				// terminal do not. Agent output is untrusted, and this line is
				// headed for a terminal (or a log file) as-is. The cap
				// still applies: it bounds the frame size a reader's terminal has
				// to absorb, without rewriting the text.
				emit(normalize.Line{
					Text:   normalize.Truncate(normalize.Display(line), streamLineCols),
					Repeat: 1,
				})
				return
			}
			for _, l := range norm.Push(line) {
				emit(l)
			}
		}
		flush = func() {
			// A fragmented stream can end on a piece with no line break after it.
			if ev := dec.Flush(); ev.Text != "" || ev.Thinking != "" {
				if ev.Text != "" {
					tail.WriteLine(ev.Text)
				}
				if norm != nil {
					emitStream(ev, norm, emit)
				}
			}
			if norm != nil {
				for _, l := range norm.Flush() {
					emit(l)
				}
			}
		}
		return handle, flush
	}
	pump := func(name string, r io.Reader) {
		handle, flush := newStreamSink(name)
		if err := scanLines(r, handle); err != nil {
			recordStreamErr(fmt.Errorf("reading %s of %s: %w", name, o.Argv[0], err))
		}
		flush()
	}
	var acpDone <-chan error
	if o.ACPPrompt != nil {
		finished := make(chan error, 1)
		acpDone = finished
		wg.Go(func() {
			var norm *normalize.Normalizer
			if o.Sink != nil && !o.Raw {
				norm = normalize.New(normalize.Config{MaxLinesPerSec: o.MaxLinesPerSec, MaxWidth: streamLineCols, Now: o.Now})
			}
			progress := func(s string) {
				if norm == nil {
					return
				}
				for _, line := range norm.Push(s) {
					line.Kind = normalize.Tool
					deliver(func() { sinkMu.Lock(); defer sinkMu.Unlock(); o.Sink(line) })
				}
			}
			handle, flushText := newStreamSink("stdout")
			splitter := newLineSplitter(handle)
			err := acpSessionWithBilling(outR, acpIn, o.Dir, *o.ACPPrompt, o.ACPModel, o.ACPEffort, o.ACPResume, o.ACPMode, true, o.ACPRequireResume, splitter.WriteString, progress, reportACPFinal, func(id string) { acpSessionID = id }, &acpCost, o.admitCost, o.ACPRejectKimiCode)
			if norm != nil {
				for _, line := range norm.Flush() {
					line.Kind = normalize.Tool
					deliver(func() { sinkMu.Lock(); defer sinkMu.Unlock(); o.Sink(line) })
				}
			}
			acpIn.Close()
			splitter.Flush()
			flushText()
			if err != nil {
				recordStreamErr(fmt.Errorf("ACP session: %w", err))
				if errors.Is(err, errACPProtocolUnsupported) || errors.Is(err, errACPAgentUnsupported) || errors.Is(err, errACPConfigUnsupported) || errors.Is(err, errACPInvalidModel) || errors.Is(err, errACPResumeUnsupported) || errors.Is(err, errACPAuthenticationRequired) {
					runx.KillGroup(cmd, syscall.SIGKILL)
				}
			}
			finished <- err
		})
	} else {
		wg.Go(func() { pump("stdout", outR) })
	}
	wg.Go(func() { pump("stderr", errR) })

	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	var res procResult
	// A zero Timeout means no bound. time.NewTimer(0)
	// fires immediately and would kill the child before it could start.
	// The timer is stopped on every exit path below: a review that ends
	// inside its timeout must not leave the 30m timer armed in the runtime
	// for the life of an unbounded (--max-loops 0) run.
	var timeoutC <-chan time.Time
	stopTimeout := func() {}
	if o.Timeout > 0 {
		timeoutC, stopTimeout = o.after(o.Timeout)
	}
	defer stopTimeout()

	select {
	case err := <-waitErr:
		res.ExitCode = exitCode(cmd, err)
	case acpErr := <-acpDone:
		graceC, stopGrace := o.after(acpExitGrace)
		select {
		case err := <-waitErr:
			res.ExitCode = exitCode(cmd, err)
		case <-timeoutC:
			res.ExitCode = terminate(cmd, waitErr, o)
			if acpErr == nil && res.ExitCode != -1 {
				res.ExitCode = 0
			}
		case <-ctx.Done():
			res.Canceled = true
			res.ExitCode = terminate(cmd, waitErr, o)
		case <-graceC:
			runx.KillGroup(cmd, syscall.SIGKILL)
			killC, stopKill := o.after(killGrace)
			select {
			case err := <-waitErr:
				res.ExitCode = exitCode(cmd, err)
				if acpErr == nil {
					res.ExitCode = 0
				}
			case <-killC:
				res.ExitCode = -1
			}
			stopKill()
		}
		stopGrace()
	case <-timeoutC:
		res.TimedOut = true
		res.ExitCode = terminate(cmd, waitErr, o)
	case <-ctx.Done():
		res.Canceled = true
		res.ExitCode = terminate(cmd, waitErr, o)
	}
	if ctx.Err() != nil && res.ExitCode != 0 {
		res.Canceled = true
	}

	// EOF follows the child and, via the group kill, its children. A
	// grandchild that somehow holds a pipe open only costs this grace period:
	// the deferred closes below evict any read still parked on these
	// descriptors, so neither the pumps nor this function outlive it.
	drained := make(chan struct{})
	go func() { wg.Wait(); close(drained) }()
	drainC, stopDrain := o.after(getDrainGrace())
	select {
	case <-drained:
	case <-drainC:
		runx.KillGroup(cmd, syscall.SIGKILL)
		outR.Close()
		errR.Close()
		<-drained
	}
	stopDrain()
	usageMu.Lock()
	emitting.Store(false)
	usageMu.Unlock()
	callbacks.Wait()

	final := tail.Bytes()
	res.Subject = agent.ParseSubject(final)
	res.FileNotes = agent.ParseFileNotes(final)
	res.SkipReason, res.Skipped = agent.ParseSkip(final)
	res.Note = lastNote(final)
	tailUsage := agent.ParseUsage(final)
	usageMu.Lock()
	// An agent that reported its counters reports them here, and the two text
	// scrapings are only what an agent without that mode leaves behind. A run
	// bills what it recorded against --token-budget and reports it as what the
	// model spent, so a number the model printed as an example, or quoted from
	// a fixture it was reading, cannot be the larger of the two.
	if reported.Known() {
		res.Usage = reported
	} else {
		res.Usage = maxUsage(live, tailUsage)
	}
	usageMu.Unlock()
	streamMu.Lock()
	res.StreamErr = streamErr
	streamMu.Unlock()
	if o.ACPPrompt != nil {
		res.Billing = acpCost
	} else {
		res.Billing = streamCost.report()
		res.Billing.Attempted = true
	}
	res.ACPSession = acpSessionID
	return res
}

// containsFoldASCII reports whether needle (lowercase ASCII) occurs in
// s under ASCII case folding, without allocating. A non-ASCII byte never
// matches an ASCII needle letter. The scan gates on needle's first byte
// (either case) before comparing the rest, so a line with no 'o' costs one
// comparison per byte instead of a folded compare per position; the
// benchmark in attribution_test.go pins the saving.
func containsFoldASCII(s, needle string) bool {
	if len(needle) == 0 {
		return true
	}
	first, upperFirst := needle[0], needle[0]
	if 'a' <= upperFirst && upperFirst <= 'z' {
		upperFirst -= 'a' - 'A'
	}
	for i := 0; i+len(needle) <= len(s); i++ {
		if c := s[i]; c != first && c != upperFirst {
			continue
		}
		ok := true
		for j := 1; j < len(needle); j++ {
			c := s[i+j]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// pick maps "absent" (zero) onto the -1 that agent.Usage uses for unknown.
func pick(n int) int {
	if n <= 0 {
		return -1
	}
	return n
}

// maxUsage is the field-wise larger of two readings, where -1 is "not
// reported": it loses to any number and survives only when both sides are
// silent, so an unreported counter stays unreported.
func maxUsage(a, b agent.Usage) agent.Usage {
	return agent.Usage{
		Output:   max(a.Output, b.Output),
		Thinking: max(a.Thinking, b.Thinking),
		Total:    max(a.Total, b.Total),
	}
}

// scanLines splits r into lines and hands each to handle. It is bufio.Scanner
// with ScanLines plus one difference: a line past maxLineBytes is emitted in
// bounded chunks instead of ending the read (see maxLineBytes). A trailing
// carriage return is dropped like ScanLines would; a final line without a
// newline still arrives.
//
// The returned error is nil at a clean end of stream and non-nil when the
// stream broke part way through, so the caller can tell a transcript that
// ended because the agent finished from one cut short by a dead pipe. The
// lines already handled stand either way; what the error adds is the fact
// that the tail is incomplete.
func scanLines(r io.Reader, handle func(line string)) error {
	limit := getMaxLineBytes()
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	emit := func(b []byte) {
		if len(b) > 0 && b[len(b)-1] == '\r' {
			b = b[:len(b)-1]
		}
		handle(string(b))
	}
	for {
		chunk, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			// The line continues past the read buffer: accumulate until it
			// ends or reaches the cap, whichever comes first. A chunk ends at
			// the last rune start so a multibyte character is never split
			// across chunks; bytes that decode as nothing (binary garbage)
			// split as-is rather than buffering forever.
			buf = append(buf, chunk...)
			if len(buf) >= limit {
				cut := len(buf)
				if r, size := utf8.DecodeLastRune(buf); r == utf8.RuneError && size == 1 {
					p := len(buf) - 1
					for p > 0 && len(buf)-p < utf8.UTFMax && !utf8.RuneStart(buf[p]) {
						p--
					}
					if p > 0 && utf8.RuneStart(buf[p]) && !utf8.FullRune(buf[p:]) {
						cut = p
					}
				}
				emit(buf[:cut])
				buf = append(buf[:0], buf[cut:]...)
			}
			continue
		}
		if len(chunk) > 0 {
			if chunk[len(chunk)-1] == '\n' {
				if len(buf) == 0 {
					emit(chunk[:len(chunk)-1])
					if cap(buf) > 64<<10 {
						buf = nil
					}
				} else {
					buf = append(buf, chunk[:len(chunk)-1]...)
					emit(buf)
					if cap(buf) > 64<<10 {
						buf = nil
					} else {
						buf = buf[:0]
					}
				}
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err != nil {
			// EOF or a failed read: whatever is left in the buffer is the
			// stream's last, unterminated line.
			if len(buf) > 0 {
				emit(buf)
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// lineSplitter splits streamed text chunks on '\n' and hands each line to
// handle, applying the same maxLineBytes cap, UTF-8 rune-boundary chunking,
// and trailing '\r' strip as scanLines without an io.Pipe or extra goroutine.
type lineSplitter struct {
	limit  int
	handle func(string)
	buf    []byte
}

func newLineSplitter(handle func(string)) *lineSplitter {
	return &lineSplitter{
		limit:  getMaxLineBytes(),
		handle: handle,
	}
}

func (ls *lineSplitter) WriteString(s string) {
	for len(s) > 0 {
		nl := strings.IndexByte(s, '\n')
		if nl >= 0 {
			seg := s[:nl]
			s = s[nl+1:]
			if len(seg) > 0 && seg[len(seg)-1] == '\r' {
				seg = seg[:len(seg)-1]
			} else if len(seg) == 0 && len(ls.buf) > 0 && ls.buf[len(ls.buf)-1] == '\r' {
				ls.buf = ls.buf[:len(ls.buf)-1]
			}
			if len(ls.buf) == 0 && len(seg) < ls.limit {
				ls.handle(seg)
				continue
			}
			ls.buf = append(ls.buf, seg...)
			drained := ls.drainOverLimit()
			if len(ls.buf) > 0 || !drained {
				ls.handle(string(ls.buf))
			}
			if cap(ls.buf) > 64<<10 {
				ls.buf = nil
			} else {
				ls.buf = ls.buf[:0]
			}
			continue
		}
		ls.buf = append(ls.buf, s...)
		s = ""
		ls.drainOverLimit()
	}
}

func (ls *lineSplitter) drainOverLimit() bool {
	drained := false
	for len(ls.buf) >= ls.limit {
		cut := ls.limit
		if r, size := utf8.DecodeLastRune(ls.buf[:cut]); r == utf8.RuneError && size == 1 {
			p := cut - 1
			for p > 0 && cut-p < utf8.UTFMax && !utf8.RuneStart(ls.buf[p]) {
				p--
			}
			if p > 0 && utf8.RuneStart(ls.buf[p]) && !utf8.FullRune(ls.buf[p:cut]) {
				cut = p
			}
		}
		chunk := ls.buf[:cut]
		if len(chunk) > 0 && chunk[len(chunk)-1] == '\r' {
			chunk = chunk[:len(chunk)-1]
		}
		ls.handle(string(chunk))
		ls.buf = append(ls.buf[:0], ls.buf[cut:]...)
		drained = true
	}
	return drained
}

func (ls *lineSplitter) Flush() {
	if len(ls.buf) > 0 {
		b := ls.buf
		if b[len(b)-1] == '\r' {
			b = b[:len(b)-1]
		}
		ls.handle(string(b))
		if cap(ls.buf) > 64<<10 {
			ls.buf = nil
		} else {
			ls.buf = ls.buf[:0]
		}
	}
}

// blankLine reports whether l holds no visible text, the emitStream gate
// strings.TrimSpace(l) == "" answered without TrimSpace's two-end scan of
// every line: the common line carries text, so one byte settles it once
// its first byte is not whitespace, and only a line opening with
// whitespace (a blank or indented line) pays the full TrimSpace. Exact:
// TrimSpace is "" exactly when every rune is unicode.IsSpace, which the
// fallback still decides.
func blankLine(l string) bool {
	if l == "" {
		return true
	}
	if c := l[0]; c >= '!' && c <= '~' {
		return false
	}
	return strings.TrimSpace(l) == ""
}

// emitStream turns one parsed event into feed lines: reasoning first, then
// visible output. Reasoning lines bypass the normalizer's clean() (they are
// already the text of a JSON event, not terminal output), so they are
// sanitized and width-capped here; visible output still goes through the
// normalizer so duplicates and noise collapse the same way they do for text.
func emitStream(ev streamjson.Event, norm *normalize.Normalizer, emit func(normalize.Line)) {
	for l := range strings.SplitSeq(ev.Thinking, "\n") {
		if blankLine(l) {
			continue
		}
		emit(normalize.Line{
			Text:   normalize.Truncate(normalize.Display(l), streamLineCols),
			Kind:   normalize.Thinking,
			Repeat: 1,
		})
	}
	for l := range strings.SplitSeq(ev.Text, "\n") {
		if blankLine(l) {
			continue
		}
		for _, out := range norm.Push(l) {
			emit(out)
		}
	}
}

// terminate kills the child's process group, escalating to SIGKILL, and
// returns the resulting exit code. o.after is the launch timer, so the
// graces fire on the run's clock too: a pinned replay clock that fires at
// once escalates at once, instead of waiting out real seconds. Each grace
// timer is stopped when the child reaps first, for the same reason the
// launch timeout is: an armed 10s timer outlives every review that ends
// inside it.
func terminate(cmd *exec.Cmd, waitErr <-chan error, o procOpts) int {
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	runx.KillGroup(cmd, syscall.SIGTERM)
	graceC, stopGrace := o.after(killGrace)
	select {
	case err := <-waitErr:
		stopGrace()
		return exitCode(cmd, err)
	case <-graceC:
	}
	runx.KillGroup(cmd, syscall.SIGKILL)
	killC, stopKill := o.after(killGrace)
	defer stopKill()
	select {
	case err := <-waitErr:
		return exitCode(cmd, err)
	case <-killC:
		// Unreapable (uninterruptible I/O): abandon it rather than block the
		// loop forever.
		return -1
	}
}

func exitCode(cmd *exec.Cmd, err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		if ee.ExitCode() >= 0 {
			return ee.ExitCode()
		}
	}
	if cmd.ProcessState != nil {
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
	}
	return -1
}

// captureProc runs a command to completion and returns the tail of its
// output, both streams interleaved in the order they arrived.
// Used for the short helper steps whose output is parsed rather than streamed:
// today that is the suggest triage. The bound is what makes an output loop in
// the child a bounded annoyance instead of unbounded memory growth.
func captureProc(ctx context.Context, o procOpts) (string, procResult) {
	return cappedCaptureProc(ctx, o, nil, nil)
}

// cappedCaptureProc is captureProc under a shared helper cap: when st and
// cap are set the launch runs through cappedLaunch, so its spend joins the
// run tally and a launch reaching the ceiling is stopped. A nil cap keeps
// the uncapped helper behavior callers with no budget rely on.
func cappedCaptureProc(ctx context.Context, o procOpts, cap *reviewCap, st *Stats) (string, procResult) {
	// agent.TailBytes bounds what the triage step keeps. The RELEVANT lines sit
	// at the very end by the prompt, far below it, and memory stays flat no
	// matter how much the agent prints.
	tail := agent.NewTail(agent.TailBytes)
	o.Raw = true
	o.Sink = func(l normalize.Line) { tail.WriteLine(l.Text) }
	var res procResult
	if cap != nil && st != nil {
		var over bool
		res, over = cappedLaunch(ctx, o, cap, st)
		if over {
			res.OverBudget = true
		}
	} else {
		res = runProc(ctx, o)
	}
	return string(tail.Bytes()), res
}

// withNote appends the agent's own last line to msg when it printed one. An
// error that would otherwise carry only an exit code leaves the operator with
// a number and no cause, and an agent states why it stopped there (quota
// exhausted, credentials rejected, model name unknown) on its last line and
// nowhere else. Redacted and cut to one line like every other piece of child
// output that reaches an error string.
func withNote(msg, out string) string {
	if line := lastNote([]byte(out)); line != "" {
		return msg + ": " + line
	}
	return msg
}

// lastNote is the last non-empty line of a child's output, made safe to show
// and to store as one line. The tail of a run holds the whole session and only
// its end carries a reason, so this is the line a failure is explained by.
// Display runs first because raw echo mode stores the line it echoes: without
// it the note a caller reads back out of the tail is the one place untrusted
// bytes reach a log or a screen without having been cleaned. runx.FirstLine
// then cuts at the newline and strips credentials: the shape git prints, and
// the key an agent's provider rejected by naming it.
//
// It walks the newline boundaries from the end rather than splitting: the tail
// is the whole session, and splitting it builds a string per line to read one
// of them.
func lastNote(out []byte) string {
	for rest := out; ; {
		var line []byte
		if i := bytes.LastIndexByte(rest, '\n'); i >= 0 {
			line, rest = rest[i+1:], rest[:i]
		} else {
			line, rest = rest, nil
		}
		if s := normalize.Truncate(normalize.Display(string(line)), streamLineCols); strings.TrimSpace(s) != "" {
			return runx.FirstLine(s)
		}
		if rest == nil {
			return ""
		}
	}
}

// Only the parent serves Prometheus. Preserve OTLP when both exporters are enabled.
func childMetrics(value string) string {
	const key = "OTEL_METRICS_EXPORTER="
	prom, otlp := false, false
	for part := range strings.SplitSeq(value, ",") {
		switch strings.TrimSpace(part) {
		case "prometheus":
			prom = true
		case "otlp":
			otlp = true
		default:
			return key + value
		}
	}
	if otlp {
		return key + "otlp"
	}
	if prom {
		return key + "none"
	}
	return key + value
}
