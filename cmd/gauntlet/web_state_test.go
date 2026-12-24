// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

// freshWebRun gives a test its own run state. Call it before the server starts,
// so the server's handlers are gone when the old state comes back.
func freshWebRun(t *testing.T) {
	t.Helper()
	before := webRun
	webRun = newWebRunState()
	t.Cleanup(func() { webRun = before })
}

// openWebEvents subscribes to the event stream and returns a reader of the next
// frame, which is nil once the server has ended the stream.
func openWebEvents(t *testing.T, base, token string) func() []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/runs/current/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("event stream = %d, want 200", resp.StatusCode)
	}
	lines := bufio.NewScanner(resp.Body)
	return func() []byte {
		for lines.Scan() {
			if data, ok := bytes.CutPrefix(lines.Bytes(), []byte("data: ")); ok {
				return bytes.Clone(data)
			}
		}
		return nil
	}
}

type webStateFrame struct {
	Ev        string             `json:"ev"`
	RunID     string             `json:"run_id"`
	Argv      []string           `json:"argv"`
	ExitCode  *int               `json:"exit_code"`
	ElapsedMS int64              `json:"elapsed_ms"`
	Total     int                `json:"total"`
	Loop      int                `json:"loop"`
	Agents    []string           `json:"agents"`
	Done      []webReviewsDone   `json:"done"`
	Running   []webReviewRunning `json:"running"`
	Steps     []webStep          `json:"steps"`
}

func decodeStateFrame(t *testing.T, frame []byte) webStateFrame {
	t.Helper()
	var got webStateFrame
	if err := json.Unmarshal(frame, &got); err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	if got.Ev != "web_state" {
		t.Fatalf("frame %q, want web_state", frame)
	}
	return got
}

// A page that opens, reloads, or reconnects during a run used to start from
// nothing: it showed 0 reviews finished, and 00:00 elapsed, on a run hours old.
// The stream now opens with the run so far, and what happens after it follows
// once.
func TestWebEventsOpenWithTheRunSoFar(t *testing.T) {
	freshWebRun(t)
	base, token, srv := startWebTestServer(t, t.TempDir())
	now := time.Now()
	srv.now = func() time.Time { return now }
	webRun.start([]string{"--once"}, runner.NewPauseGate(), now)
	webRun.mu.Lock()
	webRun.runID = "run-1"
	webRun.mu.Unlock()
	for _, ev := range []runner.Event{
		{Kind: runner.EvRunStart, Dir: "/repo", Total: 3, Agents: []string{"claude"}},
		{Kind: runner.EvLoopStart, Loop: 2},
		{Kind: runner.EvReviewStart, Dir: "/repo", Review: "sec-review", Agent: "claude", Lane: 1, Attempt: 1},
		{Kind: runner.EvReviewStart, Dir: "/repo", Review: "doc-review", Agent: "claude", Lane: 2, Attempt: 2},
		{Kind: runner.EvReviewEnd, Dir: "/repo", Review: "sec-review", Agent: "claude", Lane: 1, Status: runner.StatusOK, Tokens: 10},
		{Kind: runner.EvReviewStart, Dir: "/repo", Review: "sec-review", Agent: "claude", Lane: 1, Attempt: 1},
		{Kind: runner.EvReviewEnd, Dir: "/repo", Review: "sec-review", Agent: "claude", Lane: 1, Status: runner.StatusOK, Tokens: 5},
		{Kind: runner.EvUsage, Dir: "/repo", Review: "doc-review", Agent: "claude", Lane: 2, Tokens: 7},
		{Kind: runner.EvStepStart, Dir: "/repo", Text: "commit", Agent: "codex"},
		{Kind: runner.EvStepEnd, Dir: "/repo", Text: "commit", Agent: "codex", Tokens: 4},
		{Kind: runner.EvStepStart, Dir: "/repo", Text: "conflict", Review: "sec-review", Agent: "codex", Lane: 1},
	} {
		srv.onRunEvent(ev)
	}
	now = now.Add(5 * time.Second)

	next := openWebEvents(t, base, token)
	got := decodeStateFrame(t, next())
	want := webStateFrame{
		Ev: "web_state", RunID: "run-1", Argv: []string{"--once"}, ElapsedMS: 5000, Total: 3, Loop: 2,
		Agents: []string{"claude"},
		Done: []webReviewsDone{
			{Agent: "claude", Review: "sec-review", Status: runner.StatusOK, Runs: 2, Tokens: 15},
			{Agent: "codex", Tokens: 4},
		},
		Running: []webReviewRunning{{
			Agent: "claude", Lane: 2,
			Review: "doc-review", Attempt: 2, Tokens: 7, ElapsedMS: 5000,
		}},
		Steps: []webStep{{Agent: "codex", Lane: 1, Step: "conflict", Review: "sec-review", ElapsedMS: 5000}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("state = %+v\nwant %+v", got, want)
	}
	if meta := next(); !bytes.Contains(meta, []byte(`"ev":"web_meta"`)) || !bytes.Contains(meta, []byte(`"running":true`)) {
		t.Fatalf("second frame = %q, want the run's web_meta", meta)
	}
	srv.onRunEvent(runner.Event{Kind: runner.EvReviewEnd, Dir: "/repo", Review: "doc-review", Agent: "claude", Lane: 2, Status: runner.StatusFail})
	if end := next(); !bytes.Contains(end, []byte(`"ev":"review_end"`)) {
		t.Fatalf("frame after the state = %q, want the review_end that followed it", end)
	}

	// The clock of a finished run stops with it, for a page opened later too.
	webRun.finish(1, "", now)
	now = now.Add(time.Hour)
	got = decodeStateFrame(t, openWebEvents(t, base, token)())
	if got.ExitCode == nil || *got.ExitCode != 1 || got.ElapsedMS != 5000 || len(got.Running) != 0 {
		t.Fatalf("finished state = %+v, want exit 1 after 5000 ms with nothing running", got)
	}
}

// A review that fails on one agent and is retried on another starts there with
// no end for the first, whose run then stayed in every web_state: the page showed
// the review running for good, and a reload did not help.
func TestWebRetryOnAnotherAgentEndsTheFirstRun(t *testing.T) {
	now := time.Now()
	var tally webTally
	send := func(kind runner.Kind, agent string, attempt int, status runner.Status) {
		tally.apply(runner.Event{Kind: kind, Review: "sec-review", Agent: agent, Lane: 1, Attempt: attempt, Status: status}, now)
	}
	send(runner.EvReviewStart, "claude", 1, "")
	tally.apply(runner.Event{Kind: runner.EvUsage, Review: "sec-review", Agent: "claude", Lane: 1, Tokens: 30}, now)
	send(runner.EvReviewStart, "codex", 2, "")
	if want := (webReviewsDone{Agent: "claude", Review: "sec-review", Tokens: 30}); len(tally.done) != 1 || tally.done[0] != want {
		t.Fatalf("done = %+v, want the first attempt's tokens in %+v", tally.done, want)
	}
	if r := tally.running[1]; len(tally.running) != 1 || r.Agent != "codex" || r.Attempt != 2 {
		t.Fatalf("running = %+v, want codex's second attempt alone", tally.running)
	}
	send(runner.EvReviewEnd, "codex", 2, runner.StatusOK)
	if len(tally.running) != 0 {
		t.Fatalf("running = %+v after the retry passed", tally.running)
	}
	// A retry that cannot launch ends without a start of its own.
	send(runner.EvReviewStart, "claude", 1, "")
	send(runner.EvReviewEnd, "codex", 2, runner.StatusFail)
	if len(tally.running) != 0 {
		t.Fatalf("running = %+v after the retry never launched", tally.running)
	}
}

// A run paused until a set time resumes itself, and pages were told only of
// changes made through the server: they read Paused until the run ended.
func TestWebPagesHearOfAPauseTheRunnerEnds(t *testing.T) {
	freshWebRun(t)
	dir := t.TempDir()
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	catalog, _, err := prompt.Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := parseFlags([]string{"--dir=" + dir, "--agents=claude"})
	if err != nil {
		t.Fatal(err)
	}
	bus := runner.NewBus()
	defer bus.Close()
	r, err := runner.New(t.Context(), runner.Config{Dir: dir, Set: catalog, Reviews: []string{"doc-review"}, Agents: opts.agents, Bin: map[string]string{"claude": "/bin/true"}, Jobs: 1, Timeout: opts.timeout}, bus)
	if err != nil {
		t.Fatal(err)
	}
	srv := &webServer{}
	webRun.start(nil, runner.NewPauseGate(), time.Now())
	if err := webRun.attach(dashboardControls{runs: []*dirRun{{dir: dir, set: catalog, reviews: []string{"doc-review"}, r: r}}}); err != nil {
		t.Fatal(err)
	}
	page := make(chan []byte, webEventBuffer)
	webRun.mu.Lock()
	webRun.subs[page] = struct{}{}
	webRun.mu.Unlock()
	events := bus.Subscribe(16)
	for _, step := range [][2]string{{"pause", `"paused":true`}, {"resume", `"paused":false`}} {
		action, want := step[0], step[1]
		if err := r.Control(runner.ControlCommand{Action: action}); err != nil {
			t.Fatal(err)
		}
		srv.onRunEvent(<-events)
		if log := <-page; !bytes.Contains(log, []byte(`"ev":"log"`)) {
			t.Fatalf("%s: first frame = %q, want the change's log line", action, log)
		}
		select {
		case meta := <-page:
			if !bytes.Contains(meta, []byte(`"ev":"web_meta"`)) || !bytes.Contains(meta, []byte(want)) {
				t.Fatalf("%s: frame = %q, want web_meta with %s", action, meta, want)
			}
		default:
			t.Fatalf("%s: the page got no web_meta", action)
		}
	}
}

// Only the tab that pressed Start used to clear its counts: every other open
// page added the new run's reviews to the last run's.
func TestWebLaunchSendsEveryPageTheNewRun(t *testing.T) {
	freshWebRun(t)
	base, token, srv := startWebTestServer(t, t.TempDir())
	webRun.start(nil, runner.NewPauseGate(), time.Now())
	next := openWebEvents(t, base, token)
	next() // web_state
	next() // web_meta
	srv.onRunEvent(runner.Event{Kind: runner.EvReviewEnd, Review: "sec-review", Agent: "claude", Status: runner.StatusOK})
	next() // review_end
	webRun.finish(0, "", time.Now())
	next() // web_done
	next() // web_meta
	webRun.start([]string{"--once"}, runner.NewPauseGate(), time.Now())
	if got := decodeStateFrame(t, next()); len(got.Done) != 0 || got.ExitCode != nil || !reflect.DeepEqual(got.Argv, []string{"--once"}) {
		t.Fatalf("state at the second launch = %+v, want an empty run", got)
	}
}

// A burst of agent output filled a slow page's queue, and the review_end after
// it was dropped with it: the page showed that review running for good. Output
// now leaves room, and a page that falls behind on results is cut off, so it
// reconnects to the whole state.
func TestWebSlowPageLosesOutputBeforeResults(t *testing.T) {
	s := newWebRunState()
	slow := make(chan []byte, webEventBuffer)
	s.subs[slow] = struct{}{}
	for range webEventBuffer {
		s.send([]byte("output"), true)
	}
	if got, want := len(slow), webEventBuffer-webEventReserve; got != want {
		t.Fatalf("output filled %d frames, want it to stop at %d", got, want)
	}
	for range webEventReserve {
		s.send([]byte("result"), false)
	}
	if len(slow) != webEventBuffer || len(s.subs) != 1 {
		t.Fatalf("results reached %d frames with %d pages left, want a full queue and the page kept", len(slow), len(s.subs))
	}
	s.send([]byte("result"), false)
	if len(s.subs) != 0 {
		t.Fatal("a page that lost a result is still subscribed")
	}
	for range webEventBuffer {
		<-slow
	}
	if _, open := <-slow; open {
		t.Fatal("the stream of a page that lost a result was not ended")
	}
}

// An open page holds an event stream, and Shutdown waits five seconds for a
// handler that never returns: Ctrl-C hung that long whenever a page was open.
func TestWebShutdownEndsOpenEventStreams(t *testing.T) {
	freshWebRun(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		exit <- cmdWeb(ctx, pw, &options{command: "web", output: "json", json: true, webHost: "127.0.0.1", webNoOpen: true, resolvedDirs: []string{t.TempDir()}})
	}()
	var ready struct{ Origin, Token string }
	if err := json.NewDecoder(pr).Decode(&ready); err != nil {
		t.Fatal(err)
	}
	next := openWebEvents(t, ready.Origin, ready.Token)
	if next() == nil {
		t.Fatal("the stream sent no first frame")
	}
	stopped := time.Now()
	cancel()
	select {
	case code := <-exit:
		if took := time.Since(stopped); code != exitOK || took > 3*time.Second {
			t.Fatalf("exit %d after %s with a page open, want %d at once", code, took, exitOK)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the server did not stop")
	}
	if next() != nil {
		t.Fatal("the stream outlived the server")
	}
}

// An agent suggester makes a dry run take minutes, and it held the lock that
// every keyed control, the argv preview, and the launch slot need.
func TestWebDryRunDoesNotHoldUpOtherRequests(t *testing.T) {
	webTestAgent(t)
	freshWebRun(t)
	dir := t.TempDir()
	base, token, srv := startWebTestServer(t, dir)
	srv.pipeline.Lock() // a dry run under way
	defer srv.pipeline.Unlock()
	gate := runner.NewPauseGate()
	webRun.start(nil, gate, time.Now())
	body, err := json.Marshal(map[string]any{"dir": dir, "once": true, "jobs": 1})
	if err != nil {
		t.Fatal(err)
	}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		if status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/argv", token, body); status != http.StatusOK {
			t.Errorf("argv preview = %d %s", status, env.Msg)
		}
		req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/runs/current/pause", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "pause-1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !gate.Paused() {
			t.Errorf("pause = %d, paused %v, want 200 and a paused run", resp.StatusCode, gate.Paused())
		}
	}()
	select {
	case <-answered:
	case <-time.After(20 * time.Second):
		t.Fatal("the argv preview or the pause waited for the dry run")
	}
}

// A live run resolves its agents by name each time it launches a review, so a
// dry run that redefines one would hand the run another command.
func TestWebDryRunLeavesALiveRunsAgentsAlone(t *testing.T) {
	webTestAgent(t)
	dir := t.TempDir()
	base, token, srv := startWebTestServer(t, dir)
	srv.running = true
	live, err := agent.ParseAgentCmds([]string{"pi=/bin/false {prompt}"})
	if err != nil {
		t.Fatal(err)
	}
	agent.SetOverrides(live)
	t.Cleanup(func() { agent.SetOverrides(nil) })
	for _, state := range []map[string]any{
		{"suggestAgent": "claude", "agentCmds": []string{"mine=/bin/false {prompt}"}},
		{"suggestAgent": "pi"}, // the live run's, not the shipped one this dry run means
	} {
		maps.Copy(state, map[string]any{"dir": dir, "once": true, "jobs": 1, "suggestOn": true})
		body, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/dry-run", token, body)
		if status != http.StatusConflict || !strings.Contains(env.Msg, "--agent-cmd") {
			t.Errorf("dry run %s beside a live run = %d %q, want 409 naming --agent-cmd", body, status, env.Msg)
		}
	}
	if !agent.Overridden("pi") {
		t.Error("the dry run took the live run's definitions back")
	}
}
