// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// A retried toolbar POST (lost response) must not toggle twice. The
// page mints one Idempotency-Key per click; the server replays the
// first response for a same-key retry and refuses key reuse.
func TestWebToolbarIdempotencyKeyReplaysTheCommand(t *testing.T) {
	gate := runner.NewPauseGate()
	finished, stopped := 0, 0
	webRun.mu.Lock()
	webRun.running = true
	webRun.gate = gate
	webRun.finishFn = func() { finished++ }
	webRun.cancelFn = func() { stopped++ }
	webRun.mu.Unlock()
	t.Cleanup(func() {
		webRun.mu.Lock()
		webRun.running = false
		webRun.gate = nil
		webRun.finishFn = nil
		webRun.cancelFn = nil
		webRun.paused = false
		webRun.finishing = false
		webRun.mu.Unlock()
	})
	base, token, srv := startWebTestServer(t, t.TempDir())

	post := func(action, key string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, base+"/api/v1/runs/current/"+action, strings.NewReader("{}"))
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
	code, first := post("pause", "toolbar-1")
	if code != http.StatusOK || !gate.Paused() {
		t.Fatalf("first pause = %d paused=%v %s, want 200/true", code, gate.Paused(), first)
	}
	if code, replay := post("pause", "toolbar-1"); code != http.StatusOK || replay != first || !gate.Paused() {
		t.Fatalf("replayed pause = %d paused=%v, want first response replay, once applied", code, gate.Paused())
	}
	if code, _ := post("resume", "toolbar-1"); code != http.StatusConflict {
		t.Fatalf("same key, different action = %d, want 409", code)
	}
	// A fresh key is a new logical operation.
	if code, _ := post("resume", "toolbar-2"); code != http.StatusOK || gate.Paused() {
		t.Fatalf("keyed resume = %d paused=%v, want 200/false", code, gate.Paused())
	}
	// Unkeyed keeps today's behaviour.
	if code, _ := post("pause", ""); code != http.StatusOK || !gate.Paused() {
		t.Fatalf("unkeyed pause = %d paused=%v, want 200/true", code, gate.Paused())
	}
	if code, _ := post("resume", ""); code != http.StatusOK || gate.Paused() {
		t.Fatalf("unkeyed resume = %d paused=%v, want 200/false", code, gate.Paused())
	}
	// finish/stop side effects run once per key.
	if code, _ := post("finish", "toolbar-3"); code != http.StatusOK {
		t.Fatalf("first finish = %d, want 200", code)
	}
	if code, _ := post("finish", "toolbar-3"); code != http.StatusOK {
		t.Fatalf("replayed finish = %d, want 200", code)
	}
	if finished != 1 {
		t.Fatalf("finish applied %d times, want 1", finished)
	}
	if code, _ := post("stop", "toolbar-4"); code != http.StatusOK {
		t.Fatalf("first stop = %d, want 200", code)
	}
	if code, _ := post("stop", "toolbar-4"); code != http.StatusOK {
		t.Fatalf("replayed stop = %d, want 200", code)
	}
	if stopped != 1 {
		t.Fatalf("stop applied %d times, want 1", stopped)
	}
	// Unkeyed keeps today's behaviour.
	longKey := strings.Repeat("k", webLaunchKeyMax+1)
	if code, _ := post("pause", longKey); code != http.StatusBadRequest {
		t.Fatalf("over-long key pause = %d, want 400", code)
	}
	if gate.Paused() {
		t.Fatal("over-long key pause applied; gate must stay unpaused")
	}
}
