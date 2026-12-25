// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/ui"
)

// webControlSections are the live-controls sections handleWebControls
// serves (docs/WEB.md, "API"): the four tabs plus the Reviews sets view
// the page sends when its sets checkbox is ticked.
var webControlSections = []string{"Reviews", "Review sets", "Agents", "Workers", "Settings"}

// Phase 2 live run surface (docs/WEB.md): the launching process's run
// publishes its bus events to the web server through loadWebTap (set by
// the launch handler, captured by run() at bus creation), which fans
// them out to SSE subscribers. Control endpoints drive the same
// mechanisms the TUI keys use: finish = the dashboard's graceful
// request, stop = the run context cancel, pause/resume = live scheduling.
// The gate holds a pause requested during startup. Single-flight launch means at most one run feeds this state.

type webTap struct {
	sink func(runner.Event)
	gate *runner.PauseGate
}

var webTapState atomic.Pointer[webTap]

func setWebTap(sink func(runner.Event), gate *runner.PauseGate) {
	if sink == nil {
		webTapState.Store(nil)
		return
	}
	webTapState.Store(&webTap{sink: sink, gate: gate})
}

func loadWebTap() (func(runner.Event), *runner.PauseGate) {
	tap := webTapState.Load()
	if tap == nil {
		return nil, nil
	}
	return tap.sink, tap.gate
}

// setWebRunControls records the live run's finish/cancel/run id in the
// locked run state, called by run() at bus creation (run() holds the id
// directly, so no journal correlation is needed). Cleared by the launch
// goroutine when the run returns.
func setWebRunControls(finish func(), cancel context.CancelFunc, runID string) {
	webRun.mu.Lock()
	webRun.finishFn = finish
	webRun.cancelFn = cancel
	webRun.runID = runID
	webRun.mu.Unlock()
	webRun.publishMeta()
}

type webRunState struct {
	editor    sync.Mutex
	controls  dashboardControls
	mu        sync.Mutex
	running   bool
	finishing bool
	stopping  bool
	paused    bool
	argv      []string
	runID     string
	lastCode  *int
	lastError string // why a run failed, when it was not its reviews
	gate      *runner.PauseGate
	finishFn  func()
	cancelFn  context.CancelFunc
	tally     webTally
	subs      map[chan []byte]struct{}
}

func newWebRunState() *webRunState {
	return &webRunState{subs: map[chan []byte]struct{}{}}
}

// start claims the state for a launch. Every page is sent the new run's empty
// state, or a page that watched the last one would add this one to its counts.
func (s *webRunState) start(argv []string, gate *runner.PauseGate, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running, s.finishing, s.stopping, s.paused = true, false, false, false
	s.argv, s.runID, s.lastCode, s.lastError = slices.Clone(argv), "", nil, ""
	s.gate, s.finishFn, s.cancelFn = gate, nil, nil
	s.tally = webTally{started: now}
	s.send(s.stateEvent(now), false)
	s.send(s.metaEvent(), false)
}

// finish records how the run ended. reason can quote git or the reviewed tree.
func (s *webRunState) finish(code int, reason string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running, s.finishing, s.stopping, s.paused = false, false, false, false
	s.controls = dashboardControls{}
	s.lastCode, s.lastError, s.finishFn, s.cancelFn = &code, normalize.Document(reason), nil, nil
	s.tally.ended = now
	done, _ := json.Marshal(map[string]any{"ev": "web_done", "exit_code": code, "error": s.lastError, "run_id": s.runID})
	s.send(done, false)
	s.send(s.metaEvent(), false)
}

// webRun is the one live run this server process can have (single-flight
// launch). mu guards every field but editor, which serializes the control
// POSTs and is taken before it.
var webRun = newWebRunState()

const (
	// maxWebEventSubscribers bounds live SSE subscribers: each holds a
	// buffered channel and a handler goroutine for the connection's life, so
	// a reconnect storm past it is refused rather than growing the registry
	// without bound.
	maxWebEventSubscribers = 1024

	// webEventBuffer is how many frames a slow subscriber may fall behind, and
	// webEventReserve the last of them, which output and usage never take: a
	// burst of agent output cannot crowd out the end of a review.
	webEventBuffer  = 4096
	webEventReserve = 512

	// webEventPace is how long a stream waits after a flush before it looks for
	// more. Agents print a line at a time and the page draws every 120ms, so
	// what arrives in between goes out in one write.
	webEventPace = 100 * time.Millisecond
)

// webTally is what a page needs to draw a run it did not watch from the start.
// Finished reviews fold by agent, review and outcome, so a run that loops for
// days holds no more than its review list does.
type webDoneKey struct {
	Agent  string
	Review string
	Status runner.Status
}

type webTally struct {
	started, ended time.Time // started is zero before the first launch
	total, loop    int
	agents         []string
	done           []webReviewsDone
	doneIdx        map[webDoneKey]int
	doneOrder      []uint64
	doneSeq        uint64
	doneOutOfOrder bool
	running        map[int]webReviewRunning // by worker, which runs one review at a time
	steps          map[int]webStep          // by worker, 0 for none
}

type webReviewsDone struct {
	Agent  string        `json:"agent"`
	Review string        `json:"review"`
	Status runner.Status `json:"status"`
	Runs   int           `json:"runs"`
	Tokens int           `json:"tokens"`
}

type webReviewRunning struct {
	Agent     string `json:"agent"`
	Lane      int    `json:"lane"` // the worker, 0 for none
	Review    string `json:"review"`
	Attempt   int    `json:"attempt"`
	Tokens    int    `json:"tokens"` // 0 until the agent reports
	ElapsedMS int64  `json:"elapsed_ms"`
	started   time.Time
}

// webStep is work an agent does outside a review: "commit", or "conflict" for
// the review whose branch would not merge.
type webStep struct {
	Agent     string `json:"agent"`
	Lane      int    `json:"lane"`
	Step      string `json:"step"`
	Review    string `json:"review"`
	ElapsedMS int64  `json:"elapsed_ms"`
	started   time.Time
}

func (t *webTally) apply(ev runner.Event, now time.Time) {
	switch ev.Kind {
	case runner.EvReviewStart, runner.EvStepEnd, runner.EvCommit, runner.EvMerge:
		delete(t.steps, ev.Lane) // a dropped step_end is made up for by what follows it
	}
	switch ev.Kind {
	case runner.EvStepEnd:
		t.end(ev, "", 0)
	case runner.EvRunStart:
		t.total, t.agents = ev.Total, ev.Agents
	case runner.EvLoopStart:
		t.loop, t.total = ev.Loop, cmp.Or(ev.Total, t.total)
	case runner.EvReviewStart:
		if t.running == nil {
			t.running = map[int]webReviewRunning{}
		}
		// A retry starts without an end for the attempt it replaces, whose tokens
		// no other event counts.
		if r, ok := t.running[ev.Lane]; ok {
			t.end(runner.Event{Agent: r.Agent, Review: r.Review, Tokens: r.Tokens}, "", 0)
		}
		t.running[ev.Lane] = webReviewRunning{Agent: ev.Agent, Lane: ev.Lane, Review: ev.Review, Attempt: ev.Attempt, started: now}
	case runner.EvStepStart:
		if t.steps == nil {
			t.steps = map[int]webStep{}
		}
		t.steps[ev.Lane] = webStep{Agent: ev.Agent, Lane: ev.Lane, Step: ev.Text, Review: ev.Review, started: now}
	case runner.EvUsage:
		if r, ok := t.running[ev.Lane]; ok {
			r.Tokens = ev.Tokens
			t.running[ev.Lane] = r
		}
	case runner.EvReviewEnd:
		if ev.NeverStarted() {
			return
		}
		delete(t.running, ev.Lane)
		t.end(ev, ev.Status, 1)
	case runner.EvMerge, runner.EvPullRequest:
		if ev.NotLanded() {
			t.end(ev, runner.StatusOK, -1)
			t.end(ev, ev.Status, 1)
		}
	}
}

// end adds runs of ev's review to those its agent ended with status. Tokens of
// no review that ended have no status and no runs.
func (t *webTally) end(ev runner.Event, status runner.Status, runs int) {
	if runs == 0 && ev.Tokens <= 0 {
		return
	}
	key := webDoneKey{Agent: ev.Agent, Review: ev.Review, Status: status}
	t.doneSeq++
	if i, ok := t.doneIdx[key]; ok {
		t.done[i].Runs += runs
		runner.AddSaturating(&t.done[i].Tokens, ev.Tokens)
		t.doneOrder[i] = t.doneSeq
		if i != len(t.done)-1 {
			t.doneOutOfOrder = true
		}
		return
	}
	if t.doneIdx == nil {
		t.doneIdx = map[webDoneKey]int{}
	}
	end := webReviewsDone{Agent: ev.Agent, Review: ev.Review, Status: status, Runs: runs}
	runner.AddSaturating(&end.Tokens, ev.Tokens)
	t.doneIdx[key] = len(t.done)
	t.done = append(t.done, end)
	t.doneOrder = append(t.doneOrder, t.doneSeq)
}

func (t *webTally) orderedDone() []webReviewsDone {
	if !t.doneOutOfOrder {
		return nonNil(t.done)
	}
	idx := make([]int, len(t.done))
	for i := range idx {
		idx[i] = i
	}
	slices.SortFunc(idx, func(a, b int) int { return cmp.Compare(t.doneOrder[a], t.doneOrder[b]) })
	out := make([]webReviewsDone, len(t.done))
	for i, j := range idx {
		out[i] = t.done[j]
	}
	return out
}

// stateEvent is the web_state frame: the whole run as of now, which a page draws
// in place of whatever it holds. It is nil before the first launch. Caller holds
// mu.
func (s *webRunState) stateEvent(now time.Time) []byte {
	t := &s.tally
	if t.started.IsZero() {
		return nil
	}
	running := make([]webReviewRunning, 0, len(t.running))
	for _, r := range t.running {
		r.ElapsedMS = now.Sub(r.started).Milliseconds()
		running = append(running, r)
	}
	slices.SortFunc(running, func(a, b webReviewRunning) int { return a.started.Compare(b.started) })
	steps := make([]webStep, 0, len(t.steps))
	for _, st := range t.steps {
		st.ElapsedMS = now.Sub(st.started).Milliseconds()
		steps = append(steps, st)
	}
	slices.SortFunc(steps, func(a, b webStep) int { return a.started.Compare(b.started) })
	end := now
	if !t.ended.IsZero() {
		end = t.ended
	}
	b, _ := json.Marshal(map[string]any{
		"ev":         "web_state",
		"run_id":     s.runID,
		"argv":       nonNil(s.argv),
		"exit_code":  s.lastCode, // null while the run goes on
		"error":      s.lastError,
		"elapsed_ms": end.Sub(t.started).Milliseconds(),
		"total":      t.total,
		"loop":       t.loop,
		"agents":     nonNil(t.agents),
		"done":       t.orderedDone(),
		"running":    running,
		"steps":      steps,
	})
	return b
}

func (s *webRunState) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	// argv is a list in every run state; null before the first launch would
	// make a typed client handle two shapes for one field.
	return map[string]any{
		"running":   s.running,
		"finishing": s.finishing,
		"stopping":  s.stopping,
		"paused":    s.isPaused(),
		"argv":      nonNil(s.argv),
		"runId":     s.runID,
		"lastCode":  s.lastCode,
		"lastError": s.lastError,
	}
}

func webFrame(b []byte) []byte {
	buf := make([]byte, 0, len(b)+8)
	buf = append(buf, "data: "...)
	buf = append(buf, b...)
	buf = append(buf, "\n\n"...)
	return buf
}

// send queues one frame to every subscriber, and never waits for one: a stalled
// page must not stall the run's consumer. Droppable frames skip a subscriber
// that is behind. One too far behind for anything else is cut off, since its
// page would draw a run that never happened: the browser reconnects, and
// web_state gives it the whole run again. Caller holds mu.
func (s *webRunState) send(b []byte, droppable bool) {
	if len(s.subs) == 0 {
		return
	}
	frame := webFrame(b)
	for ch := range s.subs {
		if droppable && cap(ch)-len(ch) <= webEventReserve {
			continue
		}
		select {
		case ch <- frame:
		default:
			delete(s.subs, ch)
			close(ch)
		}
	}
}

// publishMeta tells every page the run's id and controls state.
func (s *webRunState) publishMeta() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.send(s.metaEvent(), false)
}

// metaEvent is the web_meta frame. Caller holds mu.
func (s *webRunState) metaEvent() []byte {
	b, _ := json.Marshal(map[string]any{
		"ev":        "web_meta",
		"run_id":    s.runID,
		"paused":    s.isPaused(),
		"finishing": s.finishing,
		"stopping":  s.stopping,
		"running":   s.running,
	})
	return b
}

// onRunEvent is the tap run() captured: count the event, then fan it out. Both
// happen under one lock, so a page that subscribes finds each event in the
// state it is sent or in the frames after it, never in both or neither.
func (s *webServer) onRunEvent(ev runner.Event) {
	now := s.clock()()
	webRun.mu.Lock()
	defer webRun.mu.Unlock()
	webRun.tally.apply(ev, now)
	if len(webRun.subs) == 0 {
		return
	}
	if ev.Kind == runner.EvLog {
		ev.LineKind = ui.LogKind(ev.Text)
	}
	if b, err := json.Marshal(ev); err == nil {
		webRun.send(b, runner.Droppable(ev.Kind))
	}
	if ev.Control != nil { // it can pause or resume the run, on a schedule too
		webRun.send(webRun.metaEvent(), false)
	}
}

func (s *webServer) handleWebCurrent(w http.ResponseWriter, r *http.Request) {
	if !webGetOnly(w, r) {
		return
	}
	writeWebJSON(w, http.StatusOK, webRun.snapshot())
}

func (s *webServer) handleWebCurrentEvents(w http.ResponseWriter, r *http.Request) {
	if !webGetOnly(w, r) {
		return
	}
	if r.Method == http.MethodHead {
		// A stream has no HEAD form: answer the probe with the stream's
		// headers and close, rather than holding a subscriber slot for
		// a caller that will never read a frame.
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeWebError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	ch := make(chan []byte, webEventBuffer)
	webRun.mu.Lock()
	if len(webRun.subs) >= maxWebEventSubscribers {
		webRun.mu.Unlock()
		// RFC 9110: a 429 carries Retry-After. Admission runs before
		// any stream header is set, so this refusal stays the JSON
		// envelope every sibling error sends, not an event-stream
		// begun and then abandoned.
		w.Header().Set("Retry-After", "5")
		writeWebError(w, http.StatusTooManyRequests, "too many event subscribers")
		return
	}
	webRun.subs[ch] = struct{}{}
	if state := webRun.stateEvent(s.clock()()); state != nil {
		ch <- webFrame(state)
	}
	ch <- webFrame(webRun.metaEvent())
	webRun.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	defer func() {
		webRun.mu.Lock()
		delete(webRun.subs, ch)
		webRun.mu.Unlock()
	}()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case frame, ok := <-ch:
			if !ok {
				return
			}
			_, _ = w.Write(frame)
			for range len(ch) {
				_, _ = w.Write(<-ch)
			}
			flusher.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(webEventPace):
			}
		case <-ticker.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

func (s *webServer) handleWebRunControl(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !webPostOnly(w, r) {
			return
		}
		key, ok := webIdempotencyKey(w, r)
		if !ok {
			return
		}
		// The toolbar POSTs carry no fields, but they still strict-decode
		// an empty object, as every sibling POST does: an unknown field,
		// trailing JSON, or an empty body is a 400 before the run-state
		// checks below, never masked by a 409 "no run in progress".
		var req struct{}
		if _, ok := decodeWebJSON(w, r, &req, "invalid request: "); !ok {
			return
		}
		fp := fingerprintControlBody([]byte(action))
		webRun.editor.Lock()
		defer webRun.editor.Unlock()
		// Checked under the editor lock, so a concurrent duplicate
		// cannot slip between the check and the record below.
		if s.replayLocked(w, &s.toolbar, key, fp, "Idempotency-Key already used for a different operation") {
			return
		}
		webRun.mu.Lock()
		controls := webRun.controls
		running := webRun.running
		finishing := webRun.finishing
		gate := webRun.gate
		finishFn := webRun.finishFn
		cancelFn := webRun.cancelFn
		webRun.mu.Unlock()
		if !running {
			writeWebError(w, http.StatusConflict, "no run in progress")
			return
		}
		// The run can end, and another launch begin, between the snapshot
		// above and the write below; each launch has its own gate, so a
		// state write lands only on the run it was aimed at.
		setIfSameRun := func(set func()) {
			webRun.mu.Lock()
			if webRun.running && webRun.gate == gate {
				set()
			}
			webRun.mu.Unlock()
		}
		switch action {
		case "pause", "resume":
			pause := action == "pause"
			if finishing && pause {
				writeWebError(w, http.StatusConflict, "run is finishing")
				return
			}
			if len(controls.runs) == 1 {
				if err := controls.apply(controls.runs[0].dir, runner.ControlCommand{Action: action}); err != nil {
					writeWebError(w, http.StatusConflict, err.Error())
					return
				}
			} else if gate != nil {
				if pause {
					gate.Pause()
				} else {
					gate.Resume()
				}
			}
			setIfSameRun(func() { webRun.paused = pause })
		case "finish":
			if finishFn == nil {
				writeWebError(w, http.StatusConflict, "run is still starting; try again in a moment")
				return
			}
			finishFn()
			// RequestFinish resumes the gate, so the run is no longer paused.
			setIfSameRun(func() { webRun.finishing, webRun.paused = true, false })
		case "stop":
			if cancelFn == nil {
				writeWebError(w, http.StatusConflict, "run is still starting; try again in a moment")
				return
			}
			cancelFn()
			setIfSameRun(func() { webRun.stopping = true })
		}
		webRun.publishMeta()
		s.answerOnce(w, &s.toolbar, key, fp, webRun.snapshot())
	}
}

// Browser launches have one target. Transfer a startup pause before dispatch.
func (s *webRunState) attach(c dashboardControls) error {
	s.editor.Lock()
	defer s.editor.Unlock()
	if len(c.runs) != 1 || c.runs[0].r == nil {
		return nil
	}
	s.mu.Lock()
	s.controls = c
	paused, gate := s.paused, s.gate
	s.mu.Unlock()
	if paused {
		// Keep the gate paused when the transfer fails: releasing it
		// here would start reviews the operator paused, and isPaused
		// would then read the runner's unpaused state while the web
		// UI still shows the pause it asked for. The pause stays
		// recoverable through the resume endpoint, which re-applies.
		if err := c.apply(c.runs[0].dir, runner.ControlCommand{Action: "pause"}); err != nil {
			return err
		}
		gate.Resume()
		s.mu.Lock()
		s.paused = false
		s.mu.Unlock()
	}
	return nil
}

func (s *webRunState) isPaused() bool {
	if len(s.controls.runs) == 1 {
		return !s.finishing && s.controls.runs[0].r.DispatchPaused()
	}
	return s.paused
}

func (s *webServer) handleWebControls(w http.ResponseWriter, r *http.Request) {
	// HEAD is GET without a body on the read half, as on every sibling
	// read route; the POST half keeps its own strict decode below.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		writeWebMethodNotAllowed(w, http.MethodGet, http.MethodHead, http.MethodPost)
		return
	}
	isRead := r.Method != http.MethodPost
	var req struct {
		RunID   string                `json:"runId"`
		Dir     string                `json:"dir"`
		Command runner.ControlCommand `json:"command"`
	}
	key := ""
	var fp [32]byte
	if r.Method == http.MethodPost {
		var ok bool
		key, ok = webIdempotencyKey(w, r)
		if !ok {
			return
		}
		body, ok := decodeWebJSON(w, r, &req, "")
		if !ok {
			return
		}
		// Required fields are refused before the run-state checks below, as
		// the sibling handlers refuse a missing name/dir: a malformed body
		// is a 400 whoever is running, never masked by a 409.
		if req.RunID == "" {
			writeWebError(w, http.StatusBadRequest, "runId is required")
			return
		}
		if req.Dir == "" {
			writeWebError(w, http.StatusBadRequest, "dir is required")
			return
		}
		if req.Command.Action == "" {
			writeWebError(w, http.StatusBadRequest, "command.action is required")
			return
		}
		fp = fingerprintControlBody(body)
		webRun.editor.Lock()
		defer webRun.editor.Unlock()
		// A retry whose first response was lost replays that response
		// without applying the command again: additive controls
		// (extend, review-once) would otherwise move state a second
		// time. Checked under the editor lock, so a concurrent
		// duplicate cannot slip between the check and the record.
		if s.replayLocked(w, &s.controls, key, fp, "Idempotency-Key already used for a different control") {
			return
		}
	}
	// section is required and must name a served tab, refused before the
	// run-state check as the POST fields above are: Menu coerces an
	// unknown section to Reviews for the TUI, which would answer a
	// mistyped section with the wrong menu instead of naming the error.
	section := ""
	if isRead {
		section = r.URL.Query().Get("section")
		if section == "" {
			writeWebError(w, http.StatusBadRequest, "section is required")
			return
		}
		if !slices.Contains(webControlSections, section) {
			writeWebError(w, http.StatusBadRequest, fmt.Sprintf("unknown section %q", section))
			return
		}
	}
	webRun.mu.Lock()
	c, id, active := webRun.controls, webRun.runID, webRun.running && !webRun.finishing
	webRun.mu.Unlock()
	if !active || len(c.runs) != 1 || id == "" {
		writeWebError(w, http.StatusConflict, "Live controls are unavailable.")
		return
	}
	dir := c.runs[0].dir
	if r.Method == http.MethodPost {
		if req.RunID != id || req.Dir != dir {
			writeWebError(w, http.StatusConflict, "The selected run has changed.")
			return
		}
		var command string
		c.copyCommand = func(value string) { command = value }
		if err := c.apply(dir, req.Command); err != nil {
			// A well-formed command refused because the run state moved
			// (finished, still starting) is a state conflict, as the
			// toolbar handler answers a late pause: the caller's body
			// is not at fault, so it must not read as a 400.
			if isWebControlConflict(err) {
				writeWebError(w, http.StatusConflict, err.Error())
			} else {
				writeWebError(w, http.StatusBadRequest, err.Error())
			}
			return
		}
		s.answerOnce(w, &s.controls, key, fp, map[string]string{"command": command})
		return
	}
	state := c.snapshot(dir)
	menu := state.Menu(section, r.URL.Query().Get("row"))
	// List fields are [] in every state, never null: a typed client
	// handles one shape per field, as snapshot's argv already does.
	menu.Rows = nonNil(menu.Rows)
	menu.Details = nonNil(menu.Details)
	menu.Actions = nonNil(menu.Actions)
	writeWebJSON(w, http.StatusOK, map[string]any{"runId": id, "dir": dir, "finished": state.Finished,
		"menu": menu, "history": nonNil(state.History)})
}

// isWebControlConflict reports whether a controls refusal names run state
// rather than the caller's body: the finished run, and the directory that
// has finished or is still starting so no control can land yet. The
// sibling toolbar handler answers every apply refusal as 409; the POST
// body handler keeps 400 for the refusals that blame the command itself
// (an unknown action, a bad value), so a mistyped command still reads as
// the caller's error wherever the run stands.
func isWebControlConflict(err error) bool {
	return runner.ErrControlsFinished(err) ||
		errors.Is(err, errWebControlsFinished) ||
		errors.Is(err, errWebControlsStarting)
}

var (
	errWebControlsFinished = errors.New("this directory has already finished")
	errWebControlsStarting = errors.New("this directory is still starting")
)
