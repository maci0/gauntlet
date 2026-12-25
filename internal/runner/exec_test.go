// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
)

// runFakeProc runs one fake agent and returns every line its sink received.
func runFakeProc(t *testing.T, body string, tune func(*procOpts)) ([]normalize.Line, procResult) {
	t.Helper()
	bin := fakeAgent(t, t.TempDir(), "agent", body)
	var got []normalize.Line
	opts := procOpts{
		Argv:    []string{bin},
		Timeout: 30 * time.Second,
		Sink:    func(l normalize.Line) { got = append(got, l) },
	}
	if tune != nil {
		tune(&opts)
	}
	return got, runProc(context.Background(), opts)
}

// Timeout 0 is "no bound", the same contract --runtime 0 has. time.NewTimer(0)
// fires immediately, so a zero timeout must not kill the child before it ran.
func TestZeroTimeoutMeansUnlimited(t *testing.T) {
	_, res := runFakeProc(t, "sleep 0.3\necho done", func(o *procOpts) { o.Timeout = 0 })
	if res.TimedOut {
		t.Fatal("Timeout 0 fired immediately; it must mean no timeout")
	}
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
}

// A launch timeout fires on the injected timer, not on host speed: with a
// pinned (immediately firing) After, a child that would sleep past any
// real timeout reports TimedOut at once, the same outcome on a fast host
// and a loaded one. This is the seam a seeded replay drives: the timeout
// is a function of the run's clock, not of wall time spent in the child.
//
// The verdict reads TimedOut alone, never wall time: a loaded host can
// stall process start past any fixed bound while the injected timer
// still fired first, so a time.Since limit fails an unchanged build for
// host load rather than for firing on the real clock -- the opposite of
// the same-outcome-on-a-loaded-host claim above. A child whose sleep
// ends before its own expiry cannot pass here (its timeout is an hour
// and the fake sleeps thirty seconds), so TimedOut already proves the
// injected channel, not the child's clock, ended the launch; the test
// binary's own timeout bounds a hang.
func TestLaunchTimeoutFiresOnInjectedTimer(t *testing.T) {
	_, res := runFakeProc(t, "sleep 30", func(o *procOpts) {
		o.Timeout = time.Hour
		o.After = func(time.Duration) (<-chan time.Time, func()) {
			ch := make(chan time.Time, 1)
			ch <- time.Now()
			return ch, nil
		}
	})
	if !res.TimedOut {
		t.Fatalf("pinned timer did not time the launch out: %+v", res)
	}
}

// Production reaches runProcOnce through Bus.AfterFn with no clock
// injected. That handle must return a stop that releases the timer it
// armed, or every launch in a long-lived run leaves its timeout armed in
// the runtime until it fires. The launch timeout and the drain grace are
// the two timers a launch that ends inside its timeout arms; both stops
// must run.
func TestLaunchTimersAreStoppedOnEveryExit(t *testing.T) {
	prod := NewBus().AfterFn()
	got := map[time.Duration]int{}
	_, res := runFakeProc(t, "echo done", func(o *procOpts) {
		o.Timeout = time.Hour
		o.After = func(d time.Duration) (<-chan time.Time, func()) {
			ch, stop := prod(d)
			return ch, func() {
				stop()
				got[d]++
			}
		}
	})
	if res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	for _, want := range []time.Duration{time.Hour, getDrainGrace()} {
		if got[want] == 0 {
			t.Fatalf("timer for %v was never stopped (stopped %v)", want, got)
		}
	}
}

// A force-kill leaves the process through os.Exit, which runs no deferred
// function, so the group kill runProc defers on every other exit does not fire
// there. The live registry is what KillAgents reads instead, and it must hold a
// running agent and nothing else.
func TestKillAgentsStopsARunningAgentAndForgetsAFinishedOne(t *testing.T) {
	live.Lock()
	before := len(live.groups)
	live.Unlock()
	if before != 0 {
		t.Fatalf("%d agents registered before the test started", before)
	}

	bin := fakeAgent(t, t.TempDir(), "agent", "sleep 30")
	res := make(chan procResult, 1)
	go func() { res <- runProc(context.Background(), procOpts{Argv: []string{bin}}) }()
	waitForTracked(t)
	if got := trackedAgents(); got != 1 {
		t.Fatalf("%d live agents during a launch, want 1", got)
	}

	// The exit path that skips every defer: no deferred group kill, no deferred
	// release, and no chance to wait.
	KillAgents()
	select {
	case r := <-res:
		if r.ExitCode == 0 {
			t.Fatal("the killed agent reported success")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("KillAgents left the agent running")
	}
	// A launch that came back must not stay registered: the pid it names can
	// belong to an unrelated process by the time this process force-kills.
	if got := trackedAgents(); got != 0 {
		t.Fatalf("%d agents still registered after their launch returned", got)
	}
}

func trackedAgents() int {
	live.Lock()
	defer live.Unlock()
	return len(live.groups)
}

// waitForTracked waits until a launch has registered its process group.
func waitForTracked(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for trackedAgents() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the launch never registered its process group")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestTerminateKillsChildrenAfterLeaderExits(t *testing.T) {
	leader := exec.Command("sleep", "30")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	waitErr := make(chan error, 1)
	leaderDone := make(chan struct{})
	go func() {
		waitErr <- leader.Wait()
		close(leaderDone)
	}()
	t.Cleanup(func() {
		_ = leader.Process.Kill()
		<-leaderDone
	})

	child := exec.Command("sh", "-c", "trap '' TERM; printf x; exec sleep 30")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: leader.Process.Pid}
	ready, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	childDone := make(chan struct{})
	go func() {
		_ = child.Wait()
		close(childDone)
	}()
	t.Cleanup(func() {
		_ = child.Process.Kill()
		<-childDone
	})
	if err := ready.(*os.File).SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := io.ReadFull(ready, b[:]); err != nil {
		t.Fatal(err)
	}

	if code := terminate(leader, waitErr, procOpts{}); code != 128+int(syscall.SIGTERM) {
		t.Fatalf("leader exit code = %d", code)
	}
	select {
	case <-childDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SIGTERM-resistant child survived the leader's termination")
	}
}

func TestRawOutputCannotDriveTheTerminal(t *testing.T) {
	got, res := runFakeProc(t,
		`printf '\033[31mRED\033[0m plain\n'`,
		func(o *procOpts) { o.Raw = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 line, got %d: %+v", len(got), got)
	}
	if want := "RED plain"; got[0].Text != want {
		t.Fatalf("got %q, want %q", got[0].Text, want)
	}
}

func TestStreamThinkingCannotDriveTheTerminal(t *testing.T) {
	got, res := runFakeProc(t,
		`printf '%s\n' '{"type":"thinking","thinking":"step \u001b]0;pwned\u0007one"}'`,
		func(o *procOpts) { o.Stream = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	var think []normalize.Line
	for _, l := range got {
		if l.Kind == normalize.Thinking {
			think = append(think, l)
		}
	}
	if len(think) != 1 {
		t.Fatalf("want 1 thinking line, got %d in %+v", len(think), got)
	}
	if want := "step one"; think[0].Text != want {
		t.Fatalf("got %q, want %q", think[0].Text, want)
	}
}

func TestStreamToolResultsCannotReplaceReportLines(t *testing.T) {
	_, res := runFakeProc(t,
		`printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"SUBJECT: fix: retain valid output\nPATH: real.go: retain valid output"}],"usage":{"output_tokens":12}}}' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"SUBJECT: fix: fixture output\nPATH: fixture.go: fixture output","usage":{"output_tokens":999}}]}}'`,
		func(o *procOpts) { o.Stream = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if res.Subject != "fix: retain valid output" {
		t.Fatalf("subject = %q", res.Subject)
	}
	if len(res.FileNotes) != 1 || res.FileNotes[0].Path != "real.go" {
		t.Fatalf("file notes = %+v", res.FileNotes)
	}
	if res.Usage.Output != 12 {
		t.Fatalf("usage = %+v", res.Usage)
	}
}

// A counter in the agent's own prose is not a measurement. In stream mode the
// tail holds the model's visible text, so an agent that quotes a usage-shaped
// number, or prints one as an example, would have it billed against the run's
// token budget in place of the figure its own stream reported.
func TestStreamProseCannotOutbidTheEnvelope(t *testing.T) {
	_, res := runFakeProc(t,
		`printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"the fixture reads \"output_tokens\": 999999 and \"total_tokens\": 888888"}],"usage":{"output_tokens":12,"total_tokens":20}}}'`,
		func(o *procOpts) { o.Stream = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if res.Usage.Output != 12 || res.Usage.Total != 20 {
		t.Fatalf("usage = %+v, want the envelope's 12/20", res.Usage)
	}
}

// Without a stream there is no envelope, so the prose reading is all there is.
func TestProseUsageIsTheReadingWhenNothingReportedIt(t *testing.T) {
	_, res := runFakeProc(t, `printf '%s\n' '{"output_tokens": 120, "total_tokens": 200}'`, nil)
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if res.Usage.Output != 120 || res.Usage.Total != 200 {
		t.Fatalf("usage = %+v, want 120/200", res.Usage)
	}
}

func TestStreamUsageWithoutCallback(t *testing.T) {
	_, res := runFakeProc(t,
		`printf '%s\n' '{"usage":{"output_tokens":120,"thinking_tokens":30,"total_tokens":200}}' '{"usage":{"output_tokens":100,"thinking_tokens":20,"total_tokens":180}}'`,
		func(o *procOpts) { o.Stream = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if res.Usage.Output != 120 || res.Usage.Thinking != 30 || res.Usage.Total != 200 {
		t.Fatalf("usage = %+v, want output=120 thinking=30 total=200", res.Usage)
	}
}

func TestOverlongLineDoesNotStallTheStream(t *testing.T) {
	// One physical line past maxLineBytes must not end the read: the child
	// would then block on a full pipe until the timeout killed it. The whole
	// stream must survive.
	got, res := runFakeProc(t,
		`{ printf 'x'; head -c 5000000 /dev/zero | tr '\0' 'x'; printf '\nafter\nRESULT: ok\n'; }`,
		func(o *procOpts) { o.Timeout = 15 * time.Second })
	if res.Err != nil || res.ExitCode != 0 || res.TimedOut || res.Canceled {
		t.Fatalf("run failed: %+v", res)
	}
	sawAfter, sawResult, sawBlob := false, false, false
	for _, l := range got {
		switch l.Text {
		case "after":
			sawAfter = true
		case "RESULT: ok":
			sawResult = true
		default:
			if strings.HasPrefix(l.Text, "xxxx") {
				sawBlob = true
			}
		}
	}
	if !sawBlob {
		t.Fatalf("the oversized line never surfaced: %d lines", len(got))
	}
	if !sawAfter || !sawResult {
		t.Fatalf("output after the oversized line was lost (after=%t result=%t): %d lines",
			sawAfter, sawResult, len(got))
	}
}

// A chunk boundary must land between UTF-8 sequences, not inside one: the
// chunks go to display and JSON parsing downstream, where a split character
// turns into replacement garbage.
func TestOverlongLineChunksOnRuneBoundary(t *testing.T) {
	old := getMaxLineBytes()
	setMaxLineBytes(16)
	defer func() { setMaxLineBytes(old) }()

	// One ASCII byte shifts every following 2-byte rune by an odd offset, so
	// the flush at the cap lands strictly inside a rune. The line must also
	// exceed scanLines' own read buffer for the chunking path to run at all.
	for _, runeText := range []string{"é", "界", "\U00020000", "\uFFFD"} {
		for _, ending := range []string{"\n", ""} {
			t.Run(fmt.Sprintf("%d-byte/newline=%t", len(runeText), ending != ""), func(t *testing.T) {
				want := "x" + strings.Repeat(runeText, 80000) + "tail"
				var chunks []string
				scanLines(strings.NewReader(want+ending), func(line string) {
					chunks = append(chunks, line)
				})
				if len(chunks) < 2 {
					t.Fatalf("want several chunks, got %d", len(chunks))
				}
				for i, c := range chunks {
					if !utf8.ValidString(c) {
						t.Fatalf("chunk %d split a rune: %.32q", i, c)
					}
				}
				if got := strings.Join(chunks, ""); got != want {
					t.Fatalf("chunking changed the output: got %d bytes, want %d", len(got), len(want))
				}
			})
		}
	}
}

func TestHelperCaptureKeepsTheTailOfHugeOutput(t *testing.T) {
	// The triage protocol lines sit at the very end; an output loop before
	// them must not cost the suggestion or unbounded memory.
	bin := fakeAgent(t, t.TempDir(), "agent",
		`{ head -c 3000000 /dev/zero | tr '\0' 'n'; printf '\nRELEVANT: sec-review: handles secrets\n'; }`)
	out, res := new(helperCap).capture(context.Background(), procOpts{Argv: []string{bin}, Dir: t.TempDir(), Timeout: 30 * time.Second})
	if res.Err != nil || res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("run failed: %+v", res)
	}
	picked, _, _ := prompt.ParseSuggestions(out, []string{"sec-review"})
	if len(picked) != 1 || picked[0].Name != "sec-review" {
		t.Fatalf("tail lost the suggestion: %+v", picked)
	}
}

func TestRunProcPumpsEndWhenAGrandchildHoldsThePipe(t *testing.T) {
	// An agent that daemonizes a helper (setsid escapes the process group)
	// leaves it holding the pipe's write end, so no EOF ever arrives. The
	// deferred closes must still evict the reads parked on our ends: without
	// that, both pump goroutines outlive runProc by as long as the escapee
	// lives, one pair per such review.
	if _, err := exec.LookPath("perl"); err != nil {
		t.Fatal("perl is required to simulate a detached grandchild: a skipped gate reads as a passed pump-leak check")
	}
	oldDrain := getDrainGrace()
	setDrainGrace(250 * time.Millisecond)
	t.Cleanup(func() { setDrainGrace(oldDrain) })

	// detachSleep forks immediately, so the sleeping grandchild is in a session
	// of its own while the direct child stays killable by the group SIGTERM.
	bin := fakeAgent(t, t.TempDir(), "agent", detachSleep+"\nexec sleep 20\n")

	var seen, late atomic.Int64
	var finished atomic.Bool
	res := runProc(context.Background(), procOpts{
		Argv:    []string{bin},
		Timeout: 500 * time.Millisecond,
		Raw:     true,
		Sink: func(normalize.Line) {
			seen.Add(1)
			if finished.Load() {
				late.Add(1)
			}
		},
	})
	finished.Store(true)
	if !res.TimedOut {
		t.Fatalf("want timeout, got %+v", res)
	}
	// The side effect a leaked pump commits is a sink call after
	// runProc returned (attributed to the next review of that agent).
	// Goroutine counts cannot pin that here without depending on every
	// other goroutine in the process, so poll the sink itself: a leaked
	// pump on the held pipe either delivers (late > 0) or stays parked
	// on a closed descriptor, and neither outlives this window.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if n := late.Load(); n > 0 {
			t.Fatalf("sink ran %d times after runProc returned (pump outlived the launch)", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A grandchild that keeps writing after the agent is killed leaves the pumps
// running past drainGrace. Output is keyed by agent, so a line published after
// runProc returns is attributed to whatever that agent starts next.
func TestRunProcDoesNotSinkAfterReturn(t *testing.T) {
	if _, err := exec.LookPath("perl"); err != nil {
		t.Fatal("perl is required to simulate a detached grandchild: a skipped gate reads as a passed pump-leak check")
	}
	oldDrain := getDrainGrace()
	setDrainGrace(100 * time.Millisecond)
	t.Cleanup(func() { setDrainGrace(oldDrain) })

	bin := fakeAgent(t, t.TempDir(), "agent",
		detachSleep+"\n"+
			"while true; do echo tick; done\n")

	var seen, late atomic.Int64
	var finished atomic.Bool
	res := runProc(context.Background(), procOpts{
		Argv:    []string{bin},
		Timeout: 500 * time.Millisecond,
		Raw:     true,
		Sink: func(normalize.Line) {
			seen.Add(1)
			if finished.Load() {
				late.Add(1)
			}
		},
	})
	finished.Store(true)
	if !res.TimedOut {
		t.Fatalf("want timeout, got %+v", res)
	}
	if seen.Load() == 0 {
		t.Fatal("sink never ran")
	}
	// A still-writing grandchild delivers a late line the moment its
	// pipe is read again; poll for that delivery rather than counting
	// goroutines, whose total depends on every other goroutine in the
	// process. runProc joins its pumps before returning, so any late
	// delivery inside this window is a leaked pump.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if n := late.Load(); n > 0 {
			t.Fatalf("sink ran %d times after runProc returned (pump outlived the launch)", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// An agent must run in its own session, not just its own process group. A
// process group of the runner's session still shares its controlling
// terminal, and an agent that opens /dev/tty can put it into raw mode, at
// which point Ctrl-C stops generating SIGINT for anyone and the operator
// cannot stop the run. The kernel's SIGTTOU guard does not cover this: a
// runtime that ignores SIGTTOU (Node-style CLIs routinely do) changes the
// termios from a background group without breaking stride. A new session has
// no controlling terminal to grab.
//
// Session ids are read with python3's os.getsid because there is no portable
// shell spelling: macOS ps prints 0 for the sess column.
func TestAgentsRunInTheirOwnSession(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal("python3 is required to read session ids: a skipped gate reads as a passed session-isolation check")
	}

	// This test's own session, read via a plain child, which inherits it.
	own, err := exec.Command(py, "-c", "import os; print(os.getsid(0))").Output()
	if err != nil {
		t.Fatal(err)
	}

	// The agent's session, read from inside a runProc launch.
	got, res := runFakeProc(t, py+` -c 'import os; print("SID=%d" % os.getsid(0))'`, nil)
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	agent := ""
	for _, l := range got {
		if _, sid, ok := strings.Cut(l.Text, "SID="); ok {
			agent = strings.TrimSpace(sid)
		}
	}
	if agent == "" {
		t.Fatalf("the agent never reported a session id: %+v", got)
	}
	if agent == strings.TrimSpace(string(own)) {
		t.Fatalf("the agent shares the runner's session (%s): it holds the controlling terminal and can disable Ctrl-C", agent)
	}
}

// The report lines (SUBJECT:, PATH:) arrive inside a stream event's JSON
// string, where the parsers' line anchors match nothing: the tail must keep
// the event's decoded text, not the envelope. Before this held, every
// streamed run lost its commit subject to the generated fallback and its
// per-file notes entirely.
func TestStreamTailKeepsDecodedTextForReportParsers(t *testing.T) {
	_, res := runFakeProc(t, `printf '%s\n' `+
		`'{"type":"assistant","message":{"content":[{"type":"text",`+
		`"text":"done\nPATH: a.go: guard the nil map write\n`+
		`SUBJECT: fix: guard the nil map write\nRESULT: changed=1"}]}}'`,
		func(o *procOpts) { o.Stream = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if want := "fix: guard the nil map write"; res.Subject != want {
		t.Fatalf("subject = %q, want %q: the tail is not seeing decoded stream text", res.Subject, want)
	}
	if len(res.FileNotes) != 1 || res.FileNotes[0].Path != "a.go" ||
		res.FileNotes[0].Note != "guard the nil map write" {
		t.Fatalf("file notes = %+v", res.FileNotes)
	}
}

// A delta stream delivers its answer a few tokens per record, so one report
// line spans several records. Kept per record, the tail holds the fragments
// and the SUBJECT: and PATH: parsers read a cut-off line. The tool traffic in
// the same stream carries file contents under a text key and has to stay out
// of the tail. The records are the captured run's.
func TestStreamTailJoinsDeltaFragmentsIntoLines(t *testing.T) {
	stream := func(kind, delta string) string {
		return `{"type":"model.streaming","payload":{"kind":"` + kind + `","delta":"` + delta + `"}}`
	}
	lines := []string{
		stream("text_start", ""),
		stream("text_delta", `RESULT: mock review fini`),
		stream("text_delta", `shed\nSUBJECT: mock: exer`),
		stream("text_delta", `cise the stream\nPATH: /t`),
		stream("text_delta", `mp/zcode-probe/run/hello`),
		stream("text_delta", `.txt: created by the moc`),
		stream("text_delta", `k`),
		stream("text_end", ""),
		`{"type":"session.updated","payload":{"cacheHit":{"totalInputTokens":3300},` +
			`"content":"RESULT: mock review finished\nSUBJECT: mock: exercise the stream",` +
			`"usage":{"outputTokens":96,"reasoningTokens":30,"totalTokens":2196}}}`,
		`{"type":"tool.updated","payload":{"kind":"result","result":{"success":true,` +
			`"content":"1\tPATH: trap.go: tool output"}}}`,
		`{"type":"turn.completed","payload":{"response":"RESULT: mock review finished",` +
			`"usage":{"outputTokens":96,"reasoningTokens":30,"totalTokens":2196}}}`,
		`{"type":"result","response":"PATH: trap.go: the answer, delivered again",` +
			`"usage":{"outputTokens":96,"reasoningTokens":30,"totalTokens":2196},` +
			`"projection":{"totalTokenCount":2196}}`,
	}
	quoted := make([]string, len(lines))
	for i, l := range lines {
		quoted[i] = "'" + l + "'"
	}
	got, res := runFakeProc(t, `printf '%s\n' `+strings.Join(quoted, " "),
		func(o *procOpts) { o.Stream = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if want := "mock: exercise the stream"; res.Subject != want {
		t.Fatalf("subject = %q, want %q", res.Subject, want)
	}
	wantNote := agent.FileNote{Path: "/tmp/zcode-probe/run/hello.txt", Note: "created by the mock"}
	if len(res.FileNotes) != 1 || res.FileNotes[0] != wantNote {
		t.Fatalf("file notes = %+v, want [%+v]", res.FileNotes, wantNote)
	}
	if res.Usage != (agent.Usage{Output: 96, Thinking: 30, Total: 2196}) {
		t.Fatalf("usage = %+v", res.Usage)
	}
	var text []string
	for _, l := range got {
		text = append(text, l.Text)
	}
	for _, want := range []string{
		"RESULT: mock review finished",
		"SUBJECT: mock: exercise the stream",
		"PATH: " + wantNote.Path + ": " + wantNote.Note,
	} {
		n := 0
		for _, line := range text {
			if line == want {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d feed lines read %q, want 1: %q", n, want, text)
		}
	}
	for _, line := range text {
		if strings.Contains(line, "trap.go") {
			t.Errorf("tool traffic reached the feed: %q", line)
		}
	}
}

// A stream that ends cleanly is not an error. A stream that breaks part way
// through is, because everything the caller parses out of the tail afterwards
// is then short and reads as complete.
func TestScanLinesReportsABrokenStream(t *testing.T) {
	t.Run("clean end", func(t *testing.T) {
		var got []string
		err := scanLines(strings.NewReader("one\ntwo\n"), func(l string) { got = append(got, l) })
		if err != nil {
			t.Fatalf("a stream that ended on EOF is not a failure, got: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %v, want two lines", got)
		}
	})

	t.Run("broken mid-line", func(t *testing.T) {
		var got []string
		err := scanLines(iotest.ErrReader(errors.New("read: input/output error")),
			func(l string) { got = append(got, l) })
		if err == nil {
			t.Fatal("a failed read must be reported, not swallowed")
		}
		if !strings.Contains(err.Error(), "input/output error") {
			t.Fatalf("the cause must survive, got: %v", err)
		}
	})

	t.Run("lines before the break still arrive", func(t *testing.T) {
		r := io.MultiReader(strings.NewReader("kept\n"), iotest.ErrReader(errors.New("boom")))
		var got []string
		if err := scanLines(r, func(l string) { got = append(got, l) }); err == nil {
			t.Fatal("want the read error")
		}
		if len(got) != 1 || got[0] != "kept" {
			t.Fatalf("got %v, want the line read before the break", got)
		}
	})
}

// A pipe hands out whatever has arrived, so where a read ends must not show in
// the lines: not between the two bytes of a line ending, not inside a
// character, and not in the middle of a line longer than several reads.
func TestScanLinesAreTheSameForEveryReadSize(t *testing.T) {
	long := strings.Repeat("0123456789é", 20_000)
	want := []string{"", "one", "", "two\r", long, "é界", "", "last"}
	input := "\none\r\n\r\ntwo\r\r\n" + long + "\r\né界\n\nlast"
	for _, size := range []int{1, 2, 3, 7, 4096, 65_536, len(input)} {
		var got []string
		r := iotest.DataErrReader(sizedReader{strings.NewReader(input), size})
		if err := scanLines(r, func(l string) { got = append(got, strings.Clone(l)) }); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("reads of %d bytes gave %d lines, want %d: %.80q", size, len(got), len(want), got)
		}
	}
}

// sizedReader returns at most n bytes a read.
type sizedReader struct {
	r io.Reader
	n int
}

func (s sizedReader) Read(p []byte) (int, error) { return s.r.Read(p[:min(len(p), s.n)]) }

func TestScanLinesCarriageReturn(t *testing.T) {
	input := "hello\r\nworld\r\nlast line\r"
	var got []string
	scanLines(strings.NewReader(input), func(line string) {
		got = append(got, line)
	})
	want := []string{"hello", "world", "last line"}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestScanLinesLineSplitter(t *testing.T) {
	t.Run("chunks and crlf", func(t *testing.T) {
		var got []string
		ls := newLineSplitter(func(line string) { got = append(got, line) })
		for _, chunk := range []string{"hel", "lo\r", "\nworld\n", "\nlast\r"} {
			ls.WriteString(chunk)
		}
		ls.Flush()
		want := []string{"hello", "world", "", "last"}
		if len(got) != len(want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("line %d: got %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("maxLineBytes utf8 boundary and exact limit", func(t *testing.T) {
		var got []string
		ls := &lineSplitter{
			limit:  5,
			handle: func(line string) { got = append(got, line) },
		}
		// "abc日" is 6 bytes (3 ASCII + 3-byte rune); limit=5 must split before "日".
		ls.WriteString("abc日\n")
		// Exact limit followed by newline must not emit an extra empty line.
		ls.WriteString("12345\n")
		ls.Flush()
		want := []string{"abc", "日", "12345"}
		if len(got) != len(want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("line %d: got %q, want %q", i, got[i], want[i])
			}
		}
	})
}

func TestSinkSerializedAcrossStdoutAndStderr(t *testing.T) {
	// A subprocess writing concurrently to stdout and stderr must not trigger
	// data races on unsynchronized sink callbacks.
	script := "for i in $(seq 1 200); do\n" +
		"  echo \"out $i\"\n" +
		"  echo \"err $i\" >&2\n" +
		"done\n"
	got, res := runFakeProc(t, script, func(o *procOpts) { o.Raw = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	if len(got) < 400 {
		t.Fatalf("got %d lines, want at least 400", len(got))
	}
}

// The two pumps run concurrently into one sink and one Tail, so the
// threaded form has to prove it still yields the one-thread result:
// every stdout line and every stderr line arrives whole and in its own
// stream's order, and the report lines the tail parses at the join
// (SUBJECT:, PATH:) survive the interleave under load. A pump that
// dropped, reordered within its stream, or interleaved mid-line into
// the tail passes TestSinkSerializedAcrossStdoutAndStderr's count yet
// loses the subject to the fallback and the notes outright. The
// trailing sleep holds the report lines inside the 64KiB tail's last
// window while stderr floods: without it the subject is the last line
// written and nothing can evict it, so the flood would prove nothing.
func TestConcurrentStreamsKeepPerStreamOrderAndTail(t *testing.T) {
	script := "for i in $(seq 1 300); do\n" +
		"  echo \"out $i\"\n" +
		"  echo \"err $i\" >&2\n" +
		"done\n" +
		"printf 'SUBJECT: fix: concurrent streams\\nPATH: real.go: kept under load\\nRESULT: changed=1\\n'\n" +
		"for i in $(seq 301 600); do echo \"err $i\" >&2; done\n"
	got, res := runFakeProc(t, script, func(o *procOpts) { o.Raw = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	outs, errs := 0, 0
	for _, l := range got {
		text := l.Text
		if strings.HasPrefix(text, "out ") {
			outs++
			if want := fmt.Sprintf("out %d", outs); text != want {
				t.Fatalf("stdout line %d = %q, want %q: lines dropped, split, or reordered within the stream", outs, text, want)
			}
			continue
		}
		if strings.HasPrefix(text, "err ") {
			errs++
			if want := fmt.Sprintf("err %d", errs); text != want {
				t.Fatalf("stderr line %d = %q, want %q: lines dropped, split, or reordered within the stream", errs, text, want)
			}
		}
	}
	if outs != 300 || errs != 600 {
		t.Fatalf("got %d stdout and %d stderr lines, want 300 and 600", outs, errs)
	}
	if want := "fix: concurrent streams"; res.Subject != want {
		t.Fatalf("subject = %q, want %q: the interleaved tail lost the report line", res.Subject, want)
	}
	if len(res.FileNotes) != 1 || res.FileNotes[0].Path != "real.go" ||
		res.FileNotes[0].Note != "kept under load" {
		t.Fatalf("file notes = %+v, want real.go under load", res.FileNotes)
	}
}

func TestRunProcPreCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	opts := procOpts{
		Argv: []string{"sleep", "5"},
	}
	res := runProc(ctx, opts)
	if !res.Canceled {
		t.Fatalf("expected res.Canceled to be true, got %+v", res)
	}
}

// An agent launched with an explicit environment keeps the runner's PWD
// unless the launch names the directory the child runs in. os/exec rewrites
// PWD only when Env is nil, and a runtime that resolves its project from PWD
// before getcwd then edits the checkout the run was started from. The child
// here is env itself: a shell repairs a stale PWD and would hide the bug.
func TestAgentPWDNamesItsWorkingDirectory(t *testing.T) {
	envBin, err := exec.LookPath("env")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PWD", t.TempDir())
	for _, noSandbox := range []bool{false, true} {
		t.Run(fmt.Sprintf("NoSandbox=%v", noSandbox), func(t *testing.T) {
			dir := t.TempDir()
			var got []string
			res := runProc(context.Background(), procOpts{
				Argv:      []string{envBin},
				Dir:       dir,
				NoSandbox: noSandbox,
				Raw:       true,
				Timeout:   30 * time.Second,
				Sink: func(l normalize.Line) {
					if name, value, ok := strings.Cut(l.Text, "="); ok && name == "PWD" {
						got = append(got, value)
					}
				},
			})
			if res.Err != nil || res.ExitCode != 0 {
				t.Fatalf("run failed: %+v", res)
			}
			if len(got) != 1 || got[0] != dir {
				t.Fatalf("PWD = %q, want [%s]", got, dir)
			}
		})
	}
}

func TestRunProcCanceledDuringExecution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	bin := fakeAgent(t, t.TempDir(), "agent", "sleep 10")
	opts := procOpts{
		Argv: []string{bin},
	}
	time.AfterFunc(100*time.Millisecond, cancel)
	res := runProc(ctx, opts)
	if !res.Canceled {
		t.Fatalf("expected res.Canceled to be true, got %+v", res)
	}
}

// A model can stream its reasoning one token per record: a short prompt
// produced 727 of them. Emitted per record, the feed shows a single word on
// every line. Reasoning fragments are joined into lines the way text ones are,
// and a fragment that carries no line break joins the next one.
func TestStreamFeedJoinsReasoningFragmentsIntoLines(t *testing.T) {
	// delta is JSON source, so a line break is written as its escape.
	record := func(kind, delta string) string {
		return `{"type":"model.streaming","payload":{"kind":"` + kind + `","delta":"` + delta + `"}}`
	}
	quoted := make([]string, 0, 8)
	for _, l := range []string{
		record("reasoning_start", ""),
		record("reasoning_delta", "The"),
		record("reasoning_delta", " user"),
		record("reasoning_delta", " asks"),
		record("reasoning_delta", ` me.\nNow`),
		record("reasoning_delta", " I"),
		record("reasoning_delta", " check."),
		// EOF before reasoning_end must flush the held line.
	} {
		quoted = append(quoted, "'"+l+"'")
	}
	got, res := runFakeProc(t, `printf '%s\n' `+strings.Join(quoted, " "),
		func(o *procOpts) { o.Stream = true })
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run failed: %+v", res)
	}
	var thinking []string
	for _, l := range got {
		if l.Kind == normalize.Thinking {
			thinking = append(thinking, l.Text)
		}
	}
	if want := []string{"The user asks me.", "Now I check."}; !slices.Equal(thinking, want) {
		t.Fatalf("thinking lines = %q, want %q", thinking, want)
	}
}

// detachSleep is `setsid -f sleep 20` for a shell script: the parent returns
// at once and the sleeper runs in a session of its own. macOS has no setsid
// binary, and perl ships on both supported platforms.
const detachSleep = `perl -MPOSIX -e 'fork and exit; POSIX::setsid(); exec @ARGV' sleep 20`

func TestChildMetrics(t *testing.T) {
	for input, want := range map[string]string{"prometheus": "none", "otlp, prometheus": "otlp", "prometheus,otlp": "otlp", "none": "none", "otlp": "otlp", "bad": "bad"} {
		if got := childMetrics(input); got != "OTEL_METRICS_EXPORTER="+want {
			t.Errorf("%q: %q", input, got)
		}
	}
}

// agentLines is an agent that prints n distinct lines, and the launch options
// a review in a run gives it.
func agentLines(tb testing.TB, n int, now func() time.Time, sink func(normalize.Line)) procOpts {
	tb.Helper()
	return agentWrites(tb, func(w *bufio.Writer) error {
		for i := range n {
			if _, err := fmt.Fprintf(w, "internal/pkg/file%d.go: checked the bounds before copy %d\n", i, i); err != nil {
				return err
			}
		}
		return nil
	}, now, sink)
}

func agentWrites(tb testing.TB, write func(*bufio.Writer) error, now func() time.Time, sink func(normalize.Line)) procOpts {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "lines.txt")
	f, err := os.Create(path)
	if err != nil {
		tb.Fatal(err)
	}
	w := bufio.NewWriter(f)
	if err := write(w); err != nil {
		_ = f.Close()
		tb.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		tb.Fatal(err)
	}
	if err := f.Close(); err != nil {
		tb.Fatal(err)
	}
	return procOpts{
		Argv: []string{"cat", path}, NoSandbox: true, Timeout: time.Minute, Now: now,
		Stream: true, MaxLinesPerSec: outputRateLimit, Sink: sink, Usage: func(agent.Usage) {},
	}
}

// The rate limit needs the time an output arrived, and everything one read of
// the pipe returns arrived together: a flood costs a clock reading per read,
// and a line that comes later is judged by a later time.
func TestAgentOutputReadsTheClockPerRead(t *testing.T) {
	const lines = 5000
	var reads atomic.Int64
	start := time.Now()
	var got []normalize.Line
	res := runProc(t.Context(), agentLines(t, lines, func() time.Time {
		reads.Add(1)
		return start
	}, func(l normalize.Line) { got = append(got, l) }))
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("launch = %+v", res)
	}
	if n := reads.Load(); n > lines/10 {
		t.Errorf("%d lines cost %d clock readings", lines, n)
	}
	// A pause of the agent, on a loaded machine, splits the note in two.
	suppressed := 0
	for _, l := range got[min(outputRateLimit, len(got)):] {
		var n int
		if _, err := fmt.Sscanf(l.Text, "… %d lines suppressed (rate limit)", &n); err != nil {
			t.Fatalf("line %q past the rate limit", l.Text)
		}
		suppressed += n
	}
	if suppressed != lines-outputRateLimit {
		t.Errorf("%d lines noted as suppressed, want %d", suppressed, lines-outputRateLimit)
	}

	now := start
	pipe := &agentPipe{pipe: &scriptedPipe{reads: []string{"a", "b"}}, now: func() time.Time { return now }}
	for i := range 2 {
		now = start.Add(time.Duration(i) * time.Second)
		if _, err := pipe.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		if at := pipe.Now(); !at.Equal(now) {
			t.Errorf("read %d is dated %s, want %s", i, at, now)
		}
	}
}

// scriptedPipe returns one of reads at a time. An empty one is a pause that
// outlasts the deadline, if one is set: it ends the read, and log tells the two
// apart. A passed deadline fails every read until another is set, as a file's.
type scriptedPipe struct {
	reads         []string
	armed, passed bool
	log           []string
}

func (p *scriptedPipe) SetReadDeadline(at time.Time) error {
	p.armed, p.passed = !at.IsZero(), false
	if p.armed {
		p.log = append(p.log, "armed")
	}
	return nil
}

func (p *scriptedPipe) Read(b []byte) (int, error) {
	if p.passed {
		return 0, os.ErrDeadlineExceeded
	}
	for len(p.reads) > 0 {
		next := p.reads[0]
		p.reads = p.reads[1:]
		switch {
		case next != "":
			return copy(b, next), nil
		case p.armed:
			p.log = append(p.log, "woke")
			p.passed = true
			return 0, os.ErrDeadlineExceeded
		}
		p.log = append(p.log, "slept")
	}
	return 0, io.EOF
}

// A held line goes out when the agent pauses, and a pause with nothing held
// wakes nobody. Duplicates that arrive before a pause fold. A burst of reads
// shares one deadline: a line that came while it ran gets another.
func TestAgentPauseShowsTheHeldLineOnce(t *testing.T) {
	const pause = ""
	pipe := &scriptedPipe{reads: []string{
		pause, "same\n", "same\n", "same\n", pause, pause, pause,
		"same\nother\n", pause,
		"reading a\n", pause, "reading b\n", pause, // folded into the line above
		"cut", pause, " short\n", "last\n",
	}}
	norm := normalize.New(normalize.Config{})
	emit := func(l normalize.Line) { pipe.log = append(pipe.log, fmt.Sprintf("%s x%d", l.Text, l.Repeat)) }
	agentPipe := &agentPipe{pipe: pipe, now: time.Now, held: []heldLines{{norm, emit}}}
	if err := scanLines(agentPipe, func(line string) {
		for _, l := range norm.Push(line) {
			emit(l)
		}
	}); err != nil {
		t.Fatal(err)
	}
	agentPipe.flush()

	if want := []string{
		"slept", "armed", "woke", "armed", "woke", "same x3", "slept",
		"same x1", "armed", "woke", "other x1",
		"armed", "woke", "reading a x1", "slept",
		"slept", "armed", "cut short x1", "last x1",
	}; !slices.Equal(pipe.log, want) {
		t.Errorf("got  %q\nwant %q", pipe.log, want)
	}
}

// Every way an agent prints shows a line while the agent waits: here, for the
// test to have seen that line.
func TestAgentLineShowsBeforeTheNextOne(t *testing.T) {
	update := func(fields string) string {
		return `{"method":"session/update","params":{"sessionId":"s","update":{` + fields + `}}}`
	}
	acp := func(update string) string {
		return `
read -r init; echo '{"id":1,"result":{"protocolVersion":1}}'
read -r session; echo '{"id":2,"result":{"sessionId":"s"}}'
read -r prompt; printf '%s\n' '` + update + `'; wait_seen
echo '{"id":5,"result":{"stopReason":"end_turn"}}'`
	}
	prompt := "review"
	for name, c := range map[string]struct {
		script string
		opts   procOpts
	}{
		"stdout": {script: "echo first; wait_seen"},
		"stderr": {script: "echo first >&2; wait_seen"},
		"stream": {opts: procOpts{Stream: true},
			script: `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"first"}]}}'; wait_seen`},
		"ACP text": {opts: procOpts{ACPPrompt: &prompt},
			script: acp(update(`"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"first\n"}`))},
		"ACP tool": {opts: procOpts{ACPPrompt: &prompt},
			script: acp(update(`"sessionUpdate":"tool_call","title":"first"`))},
	} {
		t.Run(name, func(t *testing.T) {
			fifo := filepath.Join(t.TempDir(), "seen")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			seen, err := os.OpenFile(fifo, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer seen.Close()
			o := c.opts
			o.Argv = []string{fakeAgent(t, t.TempDir(), "agent", "wait_seen() { read -r seen < '"+fifo+"'; }\n"+c.script)}
			o.NoSandbox, o.Timeout = true, 10*time.Second
			o.Sink = func(l normalize.Line) {
				if l.Text == "first" {
					_, _ = seen.WriteString("seen\n")
				}
			}
			if res := runProc(t.Context(), o); res.TimedOut || res.Err != nil || res.StreamErr != nil {
				t.Errorf("the line stayed hidden while the agent waited: %+v", res)
			}
		})
	}
}

// Reasoning and raw lines are not folded, so they do not wait. The line held
// back before them must still show first.
func TestUnfoldedLineKeepsItsPlaceInAStream(t *testing.T) {
	block := func(kind, text string) string {
		return `{"type":"assistant","message":{"content":[{"type":"` + kind + `","` + kind + `":"` + text + `"}]}}`
	}
	for _, c := range []struct {
		name string
		raw  bool
		then string
	}{
		{"reasoning", false, block("thinking", "second")},
		{"raw", true, "second"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, res := runFakeProc(t, "printf '%s\\n' '"+block("text", "first")+"' '"+c.then+"' '"+block("text", "third")+"'",
				func(o *procOpts) { o.Stream, o.Raw = true, c.raw })
			if res.Err != nil || res.ExitCode != 0 {
				t.Fatalf("launch = %+v", res)
			}
			var got []string
			for _, l := range lines {
				got = append(got, l.Text)
			}
			if want := []string{"first", "second", "third"}; !slices.Equal(got, want) {
				t.Errorf("shown %q, want %q", got, want)
			}
		})
	}
}

func BenchmarkAgentOutput(b *testing.B) {
	start := time.Now()
	now := func() time.Time { return start.Add(time.Since(start)) }
	sink := func(normalize.Line) {}
	// A tool result of 200 kB in one JSON line, longer than any single read.
	event := `{"type":"assistant","message":{"content":[{"type":"text","text":"` +
		strings.Repeat("read the file again ", 10_000) + "\"}]}}\n"
	for name, o := range map[string]procOpts{
		"lines": agentLines(b, 200_000, now, sink),
		"events": agentWrites(b, func(w *bufio.Writer) error {
			for range 100 {
				if _, err := w.WriteString(event); err != nil {
					return err
				}
			}
			return nil
		}, now, sink),
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if res := runProc(b.Context(), o); res.Err != nil || res.ExitCode != 0 {
					b.Fatalf("launch = %+v", res)
				}
			}
		})
	}
}
