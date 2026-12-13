// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestWebLaunchIdempotencyKeyReplaysTheLaunch runs the same launch twice
// under one Idempotency-Key: the second execution must replay the first
// acceptance (202, same body) and start no second run. The slot is free
// by then (the first run is never actually launched — the ledger is
// seeded as the handler seeds it on accept), so only the key prevents
// the duplicate. The same key with a different state is a 409.
func TestWebLaunchIdempotencyKeyReplaysTheLaunch(t *testing.T) {
	webTestAgent(t)
	dir := t.TempDir()
	base, token, srv := startWebTestServer(t, dir)

	state := map[string]any{"dir": dir, "once": true, "jobs": 1}
	body, _ := json.Marshal(state)

	// Ask the server for the argv its launch would build, then record
	// the acceptance exactly as an accepted launch records it.
	status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/argv", token, body)
	if status != http.StatusOK {
		t.Fatalf("argv preview = %d (%s), want 200", status, env.Msg)
	}
	var preview struct {
		Argv []string `json:"argv"`
	}
	if err := json.Unmarshal(env.Data, &preview); err != nil || len(preview.Argv) == 0 {
		t.Fatalf("argv preview data = %s, err %v", env.Data, err)
	}
	dataRaw, _ := json.Marshal(map[string]any{"accepted": true, "argv": preview.Argv})
	recorded, _ := json.Marshal(webEnvelope{Code: 0, Msg: "success", Data: json.RawMessage(dataRaw)})
	recorded = append(recorded, '\n')
	srv.mu.Lock()
	srv.launches.record("retry-key-1", fingerprintArgv(preview.Argv), http.StatusAccepted, recorded)
	srv.mu.Unlock()

	launchWithKey := func(payload []byte, key string) (int, webTestEnvelope) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, base+"/api/v1/runs", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		var e webTestEnvelope
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Fatalf("launch response %q: %v", raw, err)
		}
		return resp.StatusCode, e
	}

	// Same key, same state: replay, no second launch (running stays false
	// because the handler never claimed the slot).
	status, env = launchWithKey(body, "retry-key-1")
	if status != http.StatusAccepted {
		t.Fatalf("replayed launch = %d (%s), want 202", status, env.Msg)
	}
	var accepted struct {
		Accepted bool     `json:"accepted"`
		Argv     []string `json:"argv"`
	}
	if err := json.Unmarshal(env.Data, &accepted); err != nil || !accepted.Accepted {
		t.Fatalf("replayed acceptance = %s, err %v", env.Data, err)
	}
	srv.mu.Lock()
	if srv.running {
		srv.mu.Unlock()
		t.Fatal("replayed launch claimed the single-flight slot: a second run was started")
	}
	srv.mu.Unlock()

	// Same key, different state: the key already names another operation.
	other, _ := json.Marshal(map[string]any{"dir": dir, "once": true, "jobs": 2})
	status, env = launchWithKey(other, "retry-key-1")
	if status != http.StatusConflict {
		t.Fatalf("key reused for a different launch = %d (%s), want 409", status, env.Msg)
	}
}

// TestWriteWebJSONUnencodableDataIsNamed pins that a response whose data
// cannot be marshaled is answered as an explicit encoding failure, not
// as an empty success body at the caller's status.
func TestWriteWebJSONUnencodableDataIsNamed(t *testing.T) {
	rec := httptest.NewRecorder()
	writeWebJSON(rec, http.StatusOK, func() {})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unencodable response = %d, want 500", rec.Code)
	}
	var env webTestEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unencodable response body %q: %v", rec.Body.String(), err)
	}
	if env.Msg != "response encoding failed" {
		t.Fatalf("unencodable response msg = %q, want encoding failure named", env.Msg)
	}
}
