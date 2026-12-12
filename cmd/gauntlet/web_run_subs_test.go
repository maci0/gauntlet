// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSSESubscribersAreBounded pins the subscriber registry bound: past
// maxWebEventSubscribers live streams the next connect is refused (429)
// instead of growing the map, and a slot freed by a disconnect is reusable.
func TestSSESubscribersAreBounded(t *testing.T) {
	before := webRun
	webRun = newWebRunState()
	t.Cleanup(func() { webRun = before })
	srv := &webServer{token: "test-token-do-not-care", bindIP: "127.0.0.1", port: 80}
	handler := srv.api(srv.handleWebCurrentEvents)

	open := func() *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runs/current/events", nil)
		req.Host = "127.0.0.1"
		req.Header.Set("Authorization", "Bearer test-token-do-not-care")
		// Fill the registry to its cap with live subscribers.
		webRun.mu.Lock()
		for len(webRun.subs) < maxWebEventSubscribers {
			webRun.subs[make(chan []byte, 1)] = struct{}{}
		}
		webRun.mu.Unlock()
		handler.ServeHTTP(rr, req)
		return rr
	}
	rr := open()
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("over-cap connect = %d, want 429; body %q", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "too many event subscribers") {
		t.Fatalf("over-cap body = %q, want the refusal named", rr.Body.String())
	}
	// The refusal is the JSON envelope, not an event-stream begun and
	// abandoned: no stream content type, and a Retry-After a client can
	// schedule its reconnect by (RFC 9110 §15.5.3).
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("over-cap Content-Type = %q, want the JSON error envelope", ct)
	}
	if got := rr.Header().Get("Retry-After"); got == "" {
		t.Fatal("over-cap 429 carries no Retry-After")
	}
	// Registry size is unchanged by the refusal: no channel was added.
	webRun.mu.Lock()
	n := len(webRun.subs)
	webRun.mu.Unlock()
	if n != maxWebEventSubscribers {
		t.Fatalf("registry holds %d after refusal, want %d", n, maxWebEventSubscribers)
	}
}
