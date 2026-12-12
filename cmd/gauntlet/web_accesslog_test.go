// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The web hop had no log line at all: a 401/403/400 before a run started
// was invisible in the server's own output. routes() now logs one line
// per request — method, route pattern, status, elapsed — and never the
// raw path, whose query carries ?token=.
func TestWebAccessLineNamesPatternStatusAndNeverToken(t *testing.T) {
	for _, tc := range []struct {
		name    string
		method  string
		path    string
		token   string
		want    string // substring the line must carry
		notWant string
		oneLine bool // expect exactly one captured line
	}{
		{name: "ok meta", method: http.MethodGet, path: "/api/v1/meta", token: "test-token-do-not-care", want: "GET /api/v1/meta 200 ", oneLine: true},
		{name: "unauthorized", method: http.MethodGet, path: "/api/v1/meta", token: "", want: "GET /api/v1/meta 401 ", oneLine: true},
		{name: "token query never logged", method: http.MethodGet, path: "/?token=test-token-do-not-care", token: "", want: "GET / 303 ", notWant: "test-token-do-not-care", oneLine: true},
		// An unmatched path is refused before the asset switch: without
		// the token it is a 401 under the "/" pattern, never a 404 that
		// would confirm the path does not exist.
		{name: "unmatched", method: http.MethodGet, path: "/nope", token: "", want: "GET / 401 ", oneLine: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lines []string
			srv := &webServer{
				token:      "test-token-do-not-care",
				bindIP:     "127.0.0.1",
				defaultDir: t.TempDir(),
				out:        &bytes.Buffer{},
				logLine:    func(line string) { lines = append(lines, line) },
			}
			ts := httptest.NewServer(srv.routes())
			t.Cleanup(ts.Close)
			// port/addr must name this listener for the host fence to pass.
			srv.addr = strings.TrimPrefix(ts.URL, "http://")
			if _, portStr, ok := strings.Cut(srv.addr, ":"); ok {
				srv.port = atoiForWebTest(portStr)
			}

			req, err := http.NewRequest(tc.method, ts.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()

			if tc.oneLine && len(lines) != 1 {
				t.Fatalf("want exactly 1 access line, got %d: %q", len(lines), lines)
			}
			if len(lines) == 0 {
				t.Fatal("want an access line, got none")
			}
			line := lines[0]
			if !strings.Contains(line, tc.want) {
				t.Errorf("access line %q does not contain %q", line, tc.want)
			}
			if tc.notWant != "" && strings.Contains(line, tc.notWant) {
				t.Errorf("access line %q leaks %q", line, tc.notWant)
			}
			if strings.Contains(line, "4bf92f3577b34da6a3ce929d0e0e4736") {
				t.Errorf("access line %q echoes the inbound trace id; no span covers the web hop to correlate it to", line)
			}
			if !strings.HasSuffix(line, "ms") {
				t.Errorf("access line %q does not end with an elapsed ms", line)
			}
		})
	}
}

func atoiForWebTest(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// A server built without logLine (every pre-existing test fixture) stays
// silent: routes() must not panic on a nil hook or a nil out.

// The access-log wrapper must not hide the connection: the events
// stream asserts http.Flusher on the writer it is handed, and through
// routes() that writer is a webStatusWriter. Without Unwrap the assert
// fails and every SSE connect answers 500 "streaming unsupported".
func TestWebStatusWriterExposesFlusher(t *testing.T) {
	rr := httptest.NewRecorder()
	w := &webStatusWriter{ResponseWriter: rr}
	if _, ok := any(w).(http.Flusher); !ok {
		t.Fatal("webStatusWriter does not expose http.Flusher through Unwrap")
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		t.Fatalf("ResponseController.Flush through webStatusWriter: %v", err)
	}
	if unwrapped, ok := w.Unwrap().(*httptest.ResponseRecorder); !ok || unwrapped != rr {
		t.Fatalf("Unwrap = %v, want the wrapped recorder", w.Unwrap())
	}
}

func TestWebAccessLineSilentWithoutHook(t *testing.T) {
	srv := &webServer{token: "test-token-do-not-care", bindIP: "127.0.0.1", defaultDir: t.TempDir()}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)
	srv.addr = strings.TrimPrefix(ts.URL, "http://")
	if _, portStr, ok := strings.Cut(srv.addr, ":"); ok {
		srv.port = atoiForWebTest(portStr)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/meta", nil)
	req.Header.Set("Authorization", "Bearer test-token-do-not-care")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}
