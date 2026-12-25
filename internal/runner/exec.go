// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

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
var drainGrace atomic.Int64

// maxLineBytes bounds one logical line handed to the parsers. Agent output is
// untrusted, and a single physical line can be megabytes (a minified bundle,
// an embedded tool result). Above the cap a line is emitted in chunks rather
// than ending the read: a reader that gives up on an overlong line stops
// draining the pipe, the child then blocks on write and sits there until the
// timeout kills it, so one huge line would burn the review's whole budget on
// display plumbing. A var only so tests can shrink it; production always
// sees the default. Pump goroutines read it per chunk, so tests write it
// through setMaxLineBytes for the same reason as setDrainGrace.
var maxLineBytes atomic.Int64

func init() {
	drainGrace.Store(int64(5 * time.Second))
	maxLineBytes.Store(4 << 20)
}

func getDrainGrace() time.Duration { return time.Duration(drainGrace.Load()) }

func getMaxLineBytes() int { return int(maxLineBytes.Load()) }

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
	// OverBudget is set when a helper launch was stopped or refused by its
	// token cap (helperCap), so the caller can say the budget, not a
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
// agent cannot open /dev/tty at all. Closing its stdin is not enough:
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
	if o.Now == nil {
		o.Now = time.Now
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
	started := o.Now()
	result := launch(o)
	if (!isACPUnsupportedErr(result.StreamErr) && !(o.ACPFallbackAuth && errors.Is(result.StreamErr, errACPAuthenticationRequired)) && !(o.ACPFallbackInvalidModel && errors.Is(result.StreamErr, errACPInvalidModel))) || len(o.ACPFallbackArgv) == 0 || result.TimedOut || result.Canceled || ctx.Err() != nil {
		return result
	}
	if o.Timeout > 0 {
		// max(..., 0): a clock reading before started (a stepped wall
		// clock under a nil Now, a test double) would otherwise grow the
		// fallback's timeout past the review's own budget.
		elapsed := max(o.Now().Sub(started), 0)
		o.Timeout -= elapsed
		if o.Timeout <= 0 {
			// The budget spent on the first attempt is spent: the
			// fallback must not start, or it would pass its verdict
			// (a fallback success) after the launch timeout already
			// elapsed: a pass on a timed-out launch. Refuse it
			// here rather than in runProcOnce, where a zero Timeout
			// means "no bound" and would run the fallback for free.
			// The ACP result itself stands (not TimedOut): its own
			// clock never fired its timer (it ended on its own
			// answer before the budget charged here was computed),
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

func isACPUnsupportedErr(err error) bool {
	return errors.Is(err, errACPProtocolUnsupported) || errors.Is(err, errACPAgentUnsupported) ||
		errors.Is(err, errACPConfigUnsupported) || errors.Is(err, errACPResumeUnsupported)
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
	var childIn, acpIn *os.File
	// acpSessionID is written by the ACP goroutine and read after the
	// drain below joins it, so it needs no guard of its own.
	acpSessionID := ""
	if o.ACPPrompt != nil {
		var err error
		if childIn, acpIn, err = os.Pipe(); err != nil {
			return procResult{ExitCode: -1, Err: err}
		}
		cmd.Stdin = childIn
		defer childIn.Close()
		defer acpIn.Close()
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
	defer outR.Close()
	errR, errW, err := os.Pipe()
	if err != nil {
		outW.Close()
		return procResult{ExitCode: -1, Err: err}
	}
	defer errR.Close()
	cmd.Stdout, cmd.Stderr = outW, errW
	if err := cmd.Start(); err != nil {
		outW.Close()
		errW.Close()
		return procResult{ExitCode: -1, Err: err}
	}
	// The child holds its own copies now; the parent must drop the write ends
	// or the readers never see EOF, and the ACP read end or a prompt larger
	// than the pipe never gets EPIPE from a child that died without reading it.
	outW.Close()
	errW.Close()
	childIn.Close()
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
	// run, so the maximum seen so far is the current value. Usage and Envelope
	// run under usageMu, so two streams cannot deliver readings out of order.
	var usageMu sync.Mutex
	live := agent.Usage{Output: -1, Thinking: -1, Total: -1}
	report := func(u agent.Usage) {
		usageMu.Lock()
		defer usageMu.Unlock()
		if next := maxUsage(live, u); next != live {
			live = next
			if o.Usage != nil {
				o.Usage(live)
			}
		}
	}
	observe := func(line string) {
		if o.Usage == nil || !agent.MayCarryUsage(line) {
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
		if !u.Known() {
			return
		}
		usageMu.Lock()
		reported = maxUsage(reported, u)
		// The provider's own figure, and the only one a caller may act on:
		// report below is also fed the numbers scraped out of prose.
		if o.Envelope != nil {
			o.Envelope(reported)
		}
		usageMu.Unlock()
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
			u.Output = satAdd(u.Output, u.Thinking, math.MaxInt)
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
	emitSink := func(l normalize.Line) {
		if o.Sink == nil {
			return
		}
		// l can be a slice of a whole read, and a screen keeps what it is given.
		l.Text = strings.Clone(l.Text)
		sinkMu.Lock()
		defer sinkMu.Unlock()
		o.Sink(l)
	}
	var streamCost streamBilling // owned by the stdout pump
	var acpCost billingReport    // owned by the ACP goroutine
	newNorm := func(pipe *agentPipe, emit func(normalize.Line)) *normalize.Normalizer {
		norm := normalize.New(normalize.Config{MaxLinesPerSec: o.MaxLinesPerSec, MaxWidth: streamLineCols, Now: pipe.Now})
		pipe.held = append(pipe.held, heldLines{norm, emit})
		return norm
	}
	newStreamSink := func(name string, pipe *agentPipe) (handle func(line string), handleBytes func(line []byte) bool, flushTail func(), flush func()) {
		var norm *normalize.Normalizer
		if o.Sink != nil {
			norm = newNorm(pipe, emitSink)
		}
		var tailBuf []byte
		flushTail = func() {
			if len(tailBuf) > 0 {
				tail.WriteLine(unsafe.String(unsafe.SliceData(tailBuf), len(tailBuf)-1))
				tailBuf = tailBuf[:0]
			}
		}
		writeTail := func(line string) {
			if tailBuf == nil {
				tailBuf = make([]byte, 0, 64<<10)
			}
			tailBuf = append(tailBuf, line...)
			tailBuf = append(tailBuf, '\n')
		}
		// A stream may deliver its text as fragments, so each stream keeps the
		// decoder that joins them into lines for its own stream.
		var dec streamjson.Decoder
		// verbatim shows text the normalizer does not fold; the caller first
		// flushes what that holds back. The text is untrusted and headed for a
		// terminal or a log file, so escape sequences and controls go, and the
		// cap bounds the frame a reader's terminal has to absorb.
		verbatim := func(text string, kind normalize.Kind, borrowed bool) {
			s := normalize.Truncate(normalize.Display(text), streamLineCols)
			if borrowed {
				s = strings.Clone(s)
			}
			emitSink(normalize.Line{Text: s, Kind: kind, Repeat: 1})
		}
		push := func(text string, borrowed bool) {
			var lines []normalize.Line
			if borrowed {
				lines = norm.PushBorrowed(text)
			} else {
				lines = norm.Push(text)
			}
			for _, l := range lines {
				emitSink(l)
			}
		}
		// show keeps and prints one event: reasoning first, then visible text,
		// which folds duplicates and noise as plain output does.
		show := func(ev streamjson.Event, borrowed bool) {
			// The tail feeds the report-line parsers (SUBJECT:, PATH:), which
			// anchor on line starts. What the tail keeps is the event's decoded
			// visible text: inside the JSON envelope those lines sit in one
			// escaped string where the anchors match nothing, which lost every
			// streamed subject and note.
			if ev.Text != "" {
				flushTail()
				tail.WriteLine(ev.Text)
			}
			if norm == nil {
				return
			}
			if ev.Thinking != "" {
				pipe.flush()
			}
			for l := range strings.SplitSeq(ev.Thinking, "\n") {
				if strings.TrimSpace(l) != "" {
					verbatim(l, normalize.Thinking, borrowed)
				}
			}
			for l := range strings.SplitSeq(ev.Text, "\n") {
				push(l, borrowed)
			}
		}
		handleBytes = func(line []byte) bool {
			if !o.Stream || len(line) == 0 || !mayStartJSONObject(line[0]) {
				return false
			}
			ev, ok := dec.ParseBorrowed(line)
			if !ok {
				return false
			}
			if name == "stdout" && o.ACPPrompt == nil && o.settleCost != nil {
				streamCost.readBytes(o.Tool, line)
			}
			reportEnvelope(agent.Usage{
				Output:   pick(ev.Usage.Output),
				Thinking: pick(ev.Usage.Thinking),
				Total:    pick(ev.Usage.Total),
			})
			show(ev, true)
			return true
		}
		handle = func(line string) {
			maybeJSON := o.Stream && len(line) > 0 && mayStartJSONObject(line[0])
			if maybeJSON && name == "stdout" && o.ACPPrompt == nil && o.settleCost != nil {
				streamCost.read(o.Tool, line)
			}
			// In stream mode the agent emits JSON events, which carry usage and
			// separate reasoning from visible output. A line that is not JSON
			// (a warning, a crash) still goes through text normalization, so
			// nothing is swallowed.
			if maybeJSON {
				if ev, ok := dec.ParseString(line); ok {
					reportEnvelope(agent.Usage{
						Output:   pick(ev.Usage.Output),
						Thinking: pick(ev.Usage.Thinking),
						Total:    pick(ev.Usage.Total),
					})
					show(ev, false)
					return
				}
			}
			writeTail(line)
			observe(line)
			if norm == nil {
				return
			}
			if o.Raw {
				pipe.flush()
				verbatim(line, normalize.Plain, false)
			} else {
				push(line, false)
			}
		}
		flush = func() {
			flushTail()
			// A fragmented stream can end on a piece with no line break after it.
			show(dec.Flush(), false)
			pipe.flush()
		}
		return handle, handleBytes, flushTail, flush
	}
	pump := func(name string, r *os.File) {
		pipe := &agentPipe{pipe: r, now: o.Now}
		handle, handleBytes, flushTail, flush := newStreamSink(name, pipe)
		if err := scanLinesBytes(pipe, handle, handleBytes, flushTail); err != nil {
			recordStreamErr(fmt.Errorf("reading %s of %s: %w", name, o.Argv[0], err))
		}
		flush()
	}
	var acpDone <-chan error
	if o.ACPPrompt != nil {
		finished := make(chan error, 1)
		acpDone = finished
		wg.Go(func() {
			pipe := &agentPipe{pipe: outR, now: o.Now}
			handle, _, _, flushText := newStreamSink("stdout", pipe)
			splitter := newLineSplitter(handle)
			emitTool := func(l normalize.Line) {
				l.Kind = normalize.Tool
				emitSink(l)
			}
			var tools *normalize.Normalizer
			if o.Sink != nil && !o.Raw {
				tools = newNorm(pipe, emitTool)
			}
			// Text and tool titles fold apart, so what one holds goes out
			// before the other's next line.
			inTool := false
			turn := func(tool bool) {
				if inTool != tool {
					pipe.flush()
					inTool = tool
				}
			}
			text := func(s string) {
				turn(false)
				splitter.WriteString(s)
			}
			progress := func(title string) {
				if tools == nil {
					return
				}
				turn(true)
				for _, l := range tools.Push(strings.ReplaceAll(title, "\n", " ")) {
					emitTool(l)
				}
			}
			err := acpSession(pipe, acpIn, o.Dir, *o.ACPPrompt, o.ACPModel, o.ACPEffort, o.ACPResume, o.ACPMode, true, o.ACPRequireResume, text, progress, reportACPFinal, func(id string) { acpSessionID = id }, &acpCost, o.admitCost, o.ACPRejectKimiCode)
			if isACPUnsupportedErr(err) || errors.Is(err, errACPInvalidModel) || errors.Is(err, errACPAuthenticationRequired) {
				// Before its input ends: an agent that goes on from there can
				// start a process the kill misses, which then holds the pipes.
				runx.KillGroup(cmd, syscall.SIGKILL)
			}
			acpIn.Close()
			splitter.Flush()
			flushText()
			if err != nil {
				recordStreamErr(fmt.Errorf("ACP session: %w", err))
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
			res.ExitCode = killAndWait(cmd, waitErr, o)
			if acpErr == nil && res.ExitCode != -1 {
				res.ExitCode = 0
			}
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
	// the closes below evict any read or prompt write still parked on these
	// descriptors, so neither the pumps nor this function outlive it. No
	// callback runs after the drain: Sink and Usage events are keyed by agent,
	// and a late one would land on whatever that agent starts next.
	drained := make(chan struct{})
	go func() { wg.Wait(); close(drained) }()
	drainC, stopDrain := o.after(getDrainGrace())
	select {
	case <-drained:
	case <-drainC:
		runx.KillGroup(cmd, syscall.SIGKILL)
		outR.Close()
		errR.Close()
		acpIn.Close()
		<-drained
	}
	stopDrain()

	final := tail.Bytes()
	res.Subject = agent.ParseSubject(final)
	res.FileNotes = agent.ParseFileNotes(final)
	res.SkipReason, res.Skipped = agent.ParseSkip(final)
	res.Note = lastNote(final)
	tailUsage := agent.ParseUsage(final)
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
	res.StreamErr = streamErr
	if o.ACPPrompt != nil {
		res.Billing = acpCost
	} else {
		res.Billing = streamCost.report()
		res.Billing.Attempted = true
	}
	res.ACPSession = acpSessionID
	return res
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

func cutUTF8Boundary(buf []byte) int {
	if cut := len(dropPartialRune(buf)); cut > 0 {
		return cut
	}
	return len(buf)
}

func trimTrailingCR(b []byte) []byte {
	return bytes.TrimSuffix(b, []byte{'\r'})
}

// lineBufKeep is the line buffer a splitter keeps for its next long line. A
// JSON event that carries a file is commonly a few hundred kilobytes.
const lineBufKeep = 512 << 10

func resetLineBuf(buf []byte) []byte {
	if cap(buf) > lineBufKeep {
		return nil
	}
	return buf[:0]
}

// foldWait is how long an agent prints nothing before the line held for a
// duplicate is shown. A line that ends a longer burst waits up to twice that.
const foldWait = 200 * time.Millisecond

// heldLines is a normalizer and where the line it holds back goes.
type heldLines struct {
	norm *normalize.Normalizer
	emit func(normalize.Line)
}

// agentPipe reads one output pipe of an agent. The lines of one read arrived
// together, so Now reads the clock at most once between two of them. A read
// that waits longer than foldWait first emits what held holds back. That wait
// is the pipe's own read deadline: the reading goroutine is the only one woken,
// and not at all while nothing is held. One deadline serves every read before
// it, so a flood sets five a second and not one per read.
type agentPipe struct {
	pipe interface {
		io.Reader
		SetReadDeadline(time.Time) error
	}
	now   func() time.Time
	at    time.Time
	read  bool // at was taken since the last Read
	armed bool // pipe has a read deadline, which may have passed
	held  []heldLines
}

func (p *agentPipe) Read(b []byte) (int, error) {
	p.read = false
	silent := false // nothing was read since the deadline was set
	for {
		holding := slices.ContainsFunc(p.held, func(h heldLines) bool { return h.norm.Holding() })
		if holding != p.armed {
			var at time.Time
			if holding {
				at, silent = time.Now().Add(foldWait), true
			}
			// A pipe that takes no deadline shows a held line with the next.
			p.armed = p.pipe.SetReadDeadline(at) == nil && holding
		}
		n, err := p.pipe.Read(b)
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			return n, err
		}
		if silent {
			p.flush()
		} else {
			p.armed = false
		}
	}
}

func (p *agentPipe) flush() {
	for _, h := range p.held {
		for _, l := range h.norm.Flush() {
			h.emit(l)
		}
	}
}

func (p *agentPipe) Now() time.Time {
	if !p.read {
		p.at, p.read = p.now(), true
	}
	return p.at
}

// scanLines splits r into lines and hands each to handle, as lineSplitter
// defines them. The lines of one read share its memory, so a caller that keeps
// one longer than the call copies it.
//
// The returned error is nil at a clean end of stream and non-nil when the
// stream broke part way through, so the caller can tell a transcript that
// ended because the agent finished from one cut short by a dead pipe. The
// lines already handled stand either way; what the error adds is the fact
// that the tail is incomplete.
func scanLines(r io.Reader, handle func(line string)) error {
	return scanLinesBytes(r, handle, nil, nil)
}

func scanLinesBytes(r io.Reader, handle func(line string), handleBytes func(line []byte) bool, afterRead func()) error {
	lines := newLineSplitter(handle)
	lines.handleBytes = handleBytes
	buf := make([]byte, 64<<10)
	for {
		n, err := r.Read(buf)
		lines.Write(buf[:n])
		if afterRead != nil {
			afterRead()
		}
		if err != nil {
			lines.Flush()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// mayStartJSONObject reports whether a line starting with byte b could be a
// JSON object after trimming leading whitespace. ASCII printable bytes other
// than '{' are rejected before calling streamjson.Decoder.Parse or
// streamBilling.read.
func mayStartJSONObject(b byte) bool {
	return b == '{' || b <= ' ' || b >= 0x80
}

// lineSplitter splits streamed text chunks on '\n' and hands each line to
// handle without its trailing '\r'. A line past maxLineBytes arrives in bounded
// chunks, each ending at a rune start so no character is split across two; a
// final line without a newline arrives on Flush.
type lineSplitter struct {
	limit       int
	handle      func(string)
	handleBytes func([]byte) bool
	buf         []byte
}

func newLineSplitter(handle func(string)) *lineSplitter {
	return &lineSplitter{
		limit:  getMaxLineBytes(),
		handle: handle,
	}
}

func (ls *lineSplitter) emitBytes(b []byte) {
	if ls.handleBytes != nil && ls.handleBytes(b) {
		return
	}
	ls.handle(string(b))
}

func (ls *lineSplitter) emitJoinedBytes(seg []byte) {
	if len(seg) > 0 && seg[len(seg)-1] == '\r' {
		seg = seg[:len(seg)-1]
	} else if len(seg) == 0 {
		ls.buf = trimTrailingCR(ls.buf)
	}
	ls.buf = append(ls.buf, seg...)
	drained := ls.drainOverLimit()
	if len(ls.buf) > 0 || !drained {
		ls.emitBytes(ls.buf)
	}
	ls.buf = resetLineBuf(ls.buf)
}

func (ls *lineSplitter) WriteString(s string) {
	for len(s) > 0 {
		nl := strings.IndexByte(s, '\n')
		if nl >= 0 {
			seg := s[:nl]
			s = s[nl+1:]
			if len(seg) > 0 && seg[len(seg)-1] == '\r' {
				seg = seg[:len(seg)-1]
			} else if len(seg) == 0 {
				ls.buf = trimTrailingCR(ls.buf)
			}
			if len(ls.buf) == 0 && len(seg) < ls.limit {
				ls.handle(seg)
				continue
			}
			ls.buf = append(ls.buf, seg...)
			drained := ls.drainOverLimit()
			if len(ls.buf) > 0 || !drained {
				ls.emitBytes(ls.buf)
			}
			ls.buf = resetLineBuf(ls.buf)
			continue
		}
		ls.buf = append(ls.buf, s...)
		s = ""
		ls.drainOverLimit()
	}
}

// Write is WriteString for a buffer the caller reuses. The lines after the
// first newline share one copy; a piece of a longer line goes straight to buf.
// When handleBytes is set, a complete buffered line or a line that may start a
// JSON object is passed as a borrowed []byte before falling back to a string.
func (ls *lineSplitter) Write(p []byte) {
	if ls.handleBytes != nil {
		for len(p) > 0 {
			i := bytes.IndexByte(p, '\n')
			if i < 0 {
				ls.buf = append(ls.buf, p...)
				ls.drainOverLimit()
				return
			}
			if len(ls.buf) > 0 {
				seg := p[:i]
				p = p[i+1:]
				ls.emitJoinedBytes(seg)
				continue
			}
			seg := p[:i]
			if len(seg) > 0 && seg[len(seg)-1] == '\r' {
				seg = seg[:len(seg)-1]
			}
			if len(seg) < ls.limit && len(seg) > 0 && mayStartJSONObject(seg[0]) && ls.handleBytes(seg) {
				p = p[i+1:]
				continue
			}
			ls.WriteString(string(p))
			return
		}
		return
	}
	i := bytes.IndexByte(p, '\n')
	if i >= 0 && len(ls.buf) > 0 {
		ls.buf = append(ls.buf, p[:i]...)
		ls.WriteString("\n")
		p = p[i+1:]
		i = bytes.IndexByte(p, '\n')
	}
	if i >= 0 {
		ls.WriteString(string(p))
		return
	}
	ls.buf = append(ls.buf, p...)
	ls.drainOverLimit()
}

func (ls *lineSplitter) drainOverLimit() bool {
	drained := false
	for len(ls.buf) >= ls.limit {
		cut := cutUTF8Boundary(ls.buf[:ls.limit])
		ls.emitBytes(trimTrailingCR(ls.buf[:cut]))
		ls.buf = append(ls.buf[:0], ls.buf[cut:]...)
		drained = true
	}
	return drained
}

func (ls *lineSplitter) Flush() {
	if len(ls.buf) > 0 {
		ls.emitBytes(trimTrailingCR(ls.buf))
		ls.buf = resetLineBuf(ls.buf)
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
	return killAndWait(cmd, waitErr, o)
}

func killAndWait(cmd *exec.Cmd, waitErr <-chan error, o procOpts) int {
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
