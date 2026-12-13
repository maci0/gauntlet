// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	webRun.broadcast(webRun.metaEvent())
}

type webRunState struct {
	editor    sync.Mutex
	controls  dashboardControls
	mu        sync.Mutex
	running   bool
	finishing bool
	paused    bool
	argv      []string
	runID     string
	lastCode  *int
	gate      *runner.PauseGate
	finishFn  func()
	cancelFn  context.CancelFunc
	subs      map[chan []byte]struct{}
	subCount  atomic.Int64
}

func newWebRunState() *webRunState {
	return &webRunState{subs: map[chan []byte]struct{}{}}
}

// webRun is the one live run this server process can have (single-flight
// launch); its mutex guards every field.
var webRun = newWebRunState()

// maxWebEventSubscribers bounds live SSE subscribers: each holds a
// buffered channel and a handler goroutine for the connection's life, and
// an unauthenticated flood (or a reconnect storm) past it is refused
// rather than growing the registry without bound.
const maxWebEventSubscribers = 1024

func (s *webRunState) snapshotJSON() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s.snapshot())
	return buf.Bytes()
}

func (s *webRunState) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var lastCode any
	if s.lastCode != nil {
		lastCode = *s.lastCode
	}
	// argv is a list in every run state; null before the first launch would
	// make a typed client handle two shapes for one field.
	argv := s.argv
	if argv == nil {
		argv = []string{}
	}
	return map[string]any{
		"running":   s.running,
		"finishing": s.finishing,
		"paused":    s.isPaused(),
		"argv":      argv,
		"runId":     s.runID,
		"lastCode":  lastCode,
	}
}

func (s *webRunState) broadcast(b []byte) {
	if s.subCount.Load() == 0 {
		return
	}
	frame := make([]byte, 0, len("data: ")+len(b)+len("\n\n"))
	frame = append(frame, "data: "...)
	frame = append(frame, b...)
	frame = append(frame, "\n\n"...)
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- frame:
		default:
			// Slow client: drop rather than stall the run's consumer.
			// The journal remains the ground truth; the UI re-syncs
			// state from /runs/current on its poll.
		}
	}
}

func (s *webRunState) metaEvent() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(map[string]any{
		"ev":      "web_meta",
		"run_id":  s.runID,
		"paused":  s.isPaused(),
		"running": s.running,
	})
	return b
}

// onRunEvent is the tap run() captured: fan the event out to SSE
// subscribers. The run id arrives via setWebRunControls at bus creation.
func (s *webServer) onRunEvent(ev runner.Event) {
	if webRun.subCount.Load() == 0 {
		return
	}
	if b, err := json.Marshal(ev); err == nil {
		webRun.broadcast(b)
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
	ch := make(chan []byte, 4096)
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
	webRun.subCount.Add(1)
	webRun.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	defer func() {
		webRun.mu.Lock()
		delete(webRun.subs, ch)
		webRun.subCount.Add(-1)
		webRun.mu.Unlock()
	}()

	fmt.Fprintf(w, "data: %s\n\n", webRun.metaEvent())
	flusher.Flush()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case frame := <-ch:
			_, _ = w.Write(frame)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

func (s *webServer) handleWebRunControl(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeWebMethodNotAllowed(w, http.MethodPost)
			return
		}
		key := r.Header.Get("Idempotency-Key")
		if len(key) > webLaunchKeyMax {
			writeWebError(w, http.StatusBadRequest, "Idempotency-Key too long")
			return
		}
		// The toolbar POSTs carry no fields, but they still strict-decode
		// an empty object, as every sibling POST does: an unknown field,
		// trailing JSON, or an empty body is a 400 before the run-state
		// checks below, never masked by a 409 "no run in progress".
		body, ok := readWebBody(w, r)
		if !ok {
			return
		}
		var req struct{}
		if err := decodeWebStrict(body, &req); err != nil {
			writeWebError(w, http.StatusBadRequest, fmt.Sprintf("invalid request: %v", err))
			return
		}
		fp := fingerprintControlBody([]byte(action))
		webRun.editor.Lock()
		defer webRun.editor.Unlock()
		// Checked under the editor lock, so a concurrent duplicate
		// cannot slip between the check and the record below.
		if key != "" {
			s.mu.Lock()
			if status, recorded, handled, conflict := s.toolbarReplay(key, fp); handled {
				s.mu.Unlock()
				if conflict {
					writeWebError(w, http.StatusConflict, "Idempotency-Key already used for a different operation")
					return
				}
				writeWebLaunchResponse(w, status, recorded)
				return
			}
			s.mu.Unlock()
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
		}
		webRun.broadcast(webRun.metaEvent())
		if key != "" {
			body := webRun.snapshotJSON()
			var fpCopy [32]byte
			copy(fpCopy[:], fp[:])
			s.mu.Lock()
			s.recordToolbar(key, fpCopy, http.StatusOK, body)
			s.mu.Unlock()
			writeWebLaunchResponse(w, http.StatusOK, body)
			return
		}
		writeWebJSON(w, http.StatusOK, webRun.snapshot())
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
		key = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if len(key) > webLaunchKeyMax {
			writeWebError(w, http.StatusBadRequest, "Idempotency-Key too long")
			return
		}
		body, ok := readWebBody(w, r)
		if !ok {
			return
		}
		if err := decodeWebStrict(body, &req); err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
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
		s.mu.Lock()
		status, recorded, handled, conflict := s.controlReplay(key, fp)
		s.mu.Unlock()
		if handled {
			if conflict {
				writeWebError(w, http.StatusConflict, "Idempotency-Key already used for a different control")
				return
			}
			writeWebLaunchResponse(w, status, recorded)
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
		if key != "" {
			data, merr := json.Marshal(map[string]string{"command": command})
			if merr == nil {
				var recorded []byte
				recorded, merr = marshalWebEnvelope(0, "success", json.RawMessage(data))
				if merr == nil {
					recorded = append(recorded, '\n')
					s.mu.Lock()
					s.recordControl(key, fp, http.StatusOK, recorded)
					s.mu.Unlock()
					writeWebLaunchResponse(w, http.StatusOK, recorded)
					return
				}
			}
			// The command already landed; an unencodable success
			// falls through to the plain envelope below rather than
			// answering nothing.
		}
		writeWebJSON(w, http.StatusOK, map[string]string{"command": command})
		return
	}
	state := c.snapshot(dir)
	menu := state.Menu(section, r.URL.Query().Get("row"))
	// List fields are [] in every state, never null: a typed client
	// handles one shape per field, as snapshot's argv already does.
	if menu.Rows == nil {
		menu.Rows = []ui.ControlItem{}
	}
	if menu.Details == nil {
		menu.Details = []string{}
	}
	if menu.Actions == nil {
		menu.Actions = []ui.ControlAction{}
	}
	history := state.History
	if history == nil {
		history = []string{}
	}
	writeWebJSON(w, http.StatusOK, map[string]any{"runId": id, "dir": dir, "finished": state.Finished,
		"menu": menu, "history": history})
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
