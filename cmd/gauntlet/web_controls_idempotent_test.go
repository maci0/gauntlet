// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

// A retried live-control POST (lost response, proxy or browser retry)
// must not apply its command twice. extend and review-once are the
// additive pair: each second execution would move state again (another
// loop of headroom, another queued occurrence). The page mints one
// Idempotency-Key per Apply click; the server replays the first
// response for a same-key, same-body retry and refuses a same-key,
// different-body reuse, mirroring the launch ledger.
func TestWebControlsIdempotencyKeyReplaysTheCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	catalog, _, err := prompt.Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	bus := runner.NewBus()
	defer bus.Close()
	bin := map[string]string{"claude": "claude"}
	r, err := runner.New(t.Context(), runner.Config{Dir: dir, Set: catalog, Reviews: []string{"doc-review"}, Agents: []agent.Spec{{Tool: "claude"}}, Bin: bin, Jobs: 1, MaxLoops: 3}, bus)
	if err != nil {
		t.Fatal(err)
	}
	before := webRun
	webRun = newWebRunState()
	t.Cleanup(func() { webRun = before })
	webRun.running, webRun.runID, webRun.gate = true, "current", runner.NewPauseGate()
	base, token, srv := startWebTestServer(t, dir)
	webRun.attach(dashboardControls{runs: []*dirRun{{dir: dir, set: catalog, reviews: []string{"doc-review"}, r: r}}, bin: bin})

	post := func(key, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, base+"/api/v1/runs/current/controls", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		srv.routes().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	extend := `{"runId":"current","dir":"` + dir + `","command":{"action":"extend","value":"2"}}`
	code, first := post("ctrl-1", extend)
	if code != http.StatusOK {
		t.Fatalf("first extend = %d %s, want 200", code, first)
	}
	_, _, handoff := r.ControlHandoff(false)
	if handoff.MaxLoops == nil || *handoff.MaxLoops != 5 {
		t.Fatalf("max loops after first extend = %v, want 5", handoff.MaxLoops)
	}
	code, replay := post("ctrl-1", extend)
	if code != http.StatusOK || replay != first {
		t.Fatalf("replayed extend = %d %s, want the first %d %s", code, replay, http.StatusOK, first)
	}
	_, _, handoff = r.ControlHandoff(false)
	if handoff.MaxLoops == nil || *handoff.MaxLoops != 5 {
		t.Fatalf("max loops after replayed extend = %v, want 5 (applied once)", handoff.MaxLoops)
	}
	// Same key, different body: the key already names another operation.
	other := `{"runId":"current","dir":"` + dir + `","command":{"action":"extend","value":"7"}}`
	if code, body := post("ctrl-1", other); code != http.StatusConflict {
		t.Fatalf("same key, different command = %d %s, want 409", code, body)
	}
	// An unkeyed POST keeps today's behaviour: applied every time.
	if code, _ := post("", extend); code != http.StatusOK {
		t.Fatalf("unkeyed extend = %d, want 200", code)
	}
	_, _, handoff = r.ControlHandoff(false)
	if handoff.MaxLoops == nil || *handoff.MaxLoops != 7 {
		t.Fatalf("max loops after unkeyed extend = %v, want 7", handoff.MaxLoops)
	}
	// An over-long key is refused before anything applies.
	if code, _ := post(strings.Repeat("k", webLaunchKeyMax+1), extend); code != http.StatusBadRequest {
		t.Fatalf("over-long key extend = %d, want 400", code)
	}
	_, _, handoff = r.ControlHandoff(false)
	if handoff.MaxLoops == nil || *handoff.MaxLoops != 7 {
		t.Fatalf("max loops after refused extend = %v, want 7", handoff.MaxLoops)
	}
}
