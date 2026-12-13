// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// webAPIStatus issues one authenticated request and returns its status
// and body, for the consistency checks below.
func webAPIStatus(t *testing.T, base, token, method, path, body string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(data), resp.Header
}

// TestWebRunControlStrictBody pins the toolbar POSTs to the sibling
// strict-decode contract: a malformed body is a 400 before the
// run-state checks, never a 409 naming the run.
func TestWebRunControlStrictBody(t *testing.T) {
	base, token, _ := startWebTestServer(t, t.TempDir())
	for _, tc := range []struct{ name, path, body string }{
		{"unknown field", "/api/v1/runs/current/pause", `{"bogus":1}`},
		{"trailing value", "/api/v1/runs/current/resume", `{} {}`},
		{"empty body", "/api/v1/runs/current/finish", ""},
		{"not an object", "/api/v1/runs/current/stop", `[]`},
	} {
		status, body, _ := webAPIStatus(t, base, token, http.MethodPost, tc.path, tc.body)
		if status != http.StatusBadRequest {
			t.Errorf("%s: POST %s = %d body %s, want 400", tc.name, tc.path, status, body)
		}
	}
	// A well-formed {} keeps the run-state answer (409, no run here).
	status, _, _ := webAPIStatus(t, base, token, http.MethodPost, "/api/v1/runs/current/pause", `{}`)
	if status != http.StatusConflict {
		t.Fatalf("well-formed pause with no run = %d, want 409", status)
	}
	// A non-POST verb names POST alone: HEAD has no form here, as on
	// every POST-only sibling.
	_, _, header := webAPIStatus(t, base, token, http.MethodGet, "/api/v1/runs/current/pause", "")
	if got := header.Get("Allow"); got != http.MethodPost {
		t.Fatalf("GET pause Allow = %q, want POST", got)
	}
	if status, _, _ := webAPIStatus(t, base, token, http.MethodHead, "/api/v1/runs/current/pause", ""); status != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD pause = %d, want 405", status)
	}
}

// TestWebControlsHeadIsGet pins HEAD on the controls read half: same
// validation and status as GET, no body, GET's Content-Length.
func TestWebControlsHeadIsGet(t *testing.T) {
	base, token, _ := startWebTestServer(t, t.TempDir())
	getStatus, _, getHeader := webAPIStatus(t, base, token, http.MethodGet, "/api/v1/runs/current/controls?section=Reviews", "")
	headStatus, headBody, headHeader := webAPIStatus(t, base, token, http.MethodHead, "/api/v1/runs/current/controls?section=Reviews", "")
	if headStatus != getStatus {
		t.Fatalf("HEAD controls = %d, GET = %d, want parity", headStatus, getStatus)
	}
	if headBody != "" {
		t.Fatalf("HEAD controls body = %q, want empty", headBody)
	}
	if headHeader.Get("Content-Length") != getHeader.Get("Content-Length") {
		t.Fatalf("HEAD Content-Length = %q, GET = %q, want GET's length",
			headHeader.Get("Content-Length"), getHeader.Get("Content-Length"))
	}
	if _, err := strconv.Atoi(headHeader.Get("Content-Length")); headHeader.Get("Content-Length") == "" || err != nil {
		t.Fatalf("HEAD Content-Length = %q, want a number", headHeader.Get("Content-Length"))
	}
	// A verb the route does not serve names all three.
	_, _, header := webAPIStatus(t, base, token, http.MethodPut, "/api/v1/runs/current/controls?section=Reviews", `{}`)
	if got := header.Get("Allow"); got != "GET, HEAD, POST" {
		t.Fatalf("PUT controls Allow = %q, want GET, HEAD, POST", got)
	}
}
