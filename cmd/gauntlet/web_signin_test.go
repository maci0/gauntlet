// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// webVisit sends one request to the shell and returns its status and the
// cookies the answer sets.
func webVisit(s *webServer, method, target string, header http.Header, cookies ...*http.Cookie) (int, []*http.Cookie) {
	req := httptest.NewRequest(method, target, nil)
	req.Host = "127.0.0.1:" + strconv.Itoa(s.port)
	for name, values := range header {
		req.Header[name] = values
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	return rec.Code, rec.Result().Cookies()
}

// The browser opener puts its URL in an argv, which every local user can read,
// and the operator token used to be in it. The URL it gets now works once.
func TestWebOpenerURLWorksOnce(t *testing.T) {
	s := &webServer{token: "operator", openNonce: "once", bindIP: "127.0.0.1", port: 4100}
	if code, set := webVisit(s, http.MethodGet, "/?open=wrong", nil); code != http.StatusForbidden || len(set) != 0 {
		t.Fatalf("wrong nonce = %d with cookies %v, want 403 and none", code, set)
	}
	if code, _ := webVisit(s, http.MethodGet, "/?open=once", http.Header{"Sec-Fetch-Site": {"cross-site"}}); code != http.StatusForbidden {
		t.Fatalf("cross-site open = %d, want 403", code)
	}
	if code, set := webVisit(s, http.MethodHead, "/?open=once", nil); code != http.StatusForbidden || len(set) != 0 {
		t.Fatalf("HEAD open = %d with cookies %v, want 403 and none", code, set)
	}
	code, set := webVisit(s, http.MethodGet, "/?open=once", nil)
	if code != http.StatusSeeOther || len(set) != 1 || set[0].Value != "operator" {
		t.Fatalf("first open = %d with cookies %v, want 303 and the operator cookie", code, set)
	}
	if code, again := webVisit(s, http.MethodGet, "/?open=once", nil); code != http.StatusForbidden || len(again) != 0 {
		t.Fatalf("second open = %d with cookies %v, want 403 and none", code, again)
	}
	if code, _ := webVisit(s, http.MethodGet, "/?open=", nil); code != http.StatusUnauthorized {
		t.Fatalf("empty nonce after it is spent = %d, want 401", code)
	}
	// The browser that used it may reload the address or restore the tab.
	if code, _ := webVisit(s, http.MethodGet, "/?open=once", nil, set[0]); code != http.StatusSeeOther {
		t.Fatalf("spent URL in the signed-in browser = %d, want 303", code)
	}
}

// A browser sends one host's cookies to every port, and both servers called
// theirs by one name, so starting a second server signed the first one's page
// out.
func TestWebServersOnOneHostKeepTheirOwnCookies(t *testing.T) {
	first := &webServer{token: "one", bindIP: "127.0.0.1", port: 4100}
	second := &webServer{token: "two", bindIP: "127.0.0.1", port: 4200}
	jar := map[string]*http.Cookie{}
	for _, s := range []*webServer{first, second} {
		_, set := webVisit(s, http.MethodGet, "/?token="+s.token, nil)
		for _, c := range set {
			jar[c.Name] = c
		}
	}
	var cookies []*http.Cookie
	for _, c := range jar {
		cookies = append(cookies, c)
	}
	for _, s := range []*webServer{first, second} {
		if code, _ := webVisit(s, http.MethodGet, "/", nil, cookies...); code != http.StatusOK {
			t.Fatalf("server on port %d = %d with both cookies in the browser, want 200", s.port, code)
		}
	}
}

// Every server takes a free port, so the names would pile up in the browser.
func TestWebSignInExpiresTheOldestCookies(t *testing.T) {
	s := &webServer{token: "new", bindIP: "127.0.0.1", port: 4100}
	cookies := []*http.Cookie{{Name: "unrelated", Value: "x"}}
	for i := range webCookiesKept + 1 {
		cookies = append(cookies, &http.Cookie{Name: webCookiePrefix + strconv.Itoa(5000+i), Value: "old"})
	}
	_, set := webVisit(s, http.MethodGet, "/?token=new", nil, cookies...)
	var expired []string
	for _, c := range set {
		if c.MaxAge < 0 {
			expired = append(expired, c.Name)
		}
	}
	if len(expired) != 2 || expired[0] != webCookiePrefix+"5000" || expired[1] != webCookiePrefix+"5001" {
		t.Fatalf("expired %v, want the two oldest", expired)
	}
	if set[0].Name != s.cookieName() || set[0].Value != "new" {
		t.Fatalf("first cookie = %v, want the new one", set[0])
	}
}

func TestWebAcceptsGzipReadsTheWholeHeader(t *testing.T) {
	for header, want := range map[string]bool{
		"":                          false,
		"identity":                  false,
		"br, zstd":                  false,
		"gzip":                      true,
		"GZIP":                      true,
		"deflate, gzip;q=1.0, *":    true,
		"gzip ; q=0.5":              true,
		"gzip;q=0":                  false,
		"gzip;q=0.000":              false,
		"gzip; Q=0":                 false,
		"*":                         true,
		"*;q=0":                     false,
		"*, gzip;q=0":               false, // gzip by name outranks *
		"gzip;q=0, *":               false,
		"*;q=0, gzip":               true,
		"x-gzip-like, gzipped;q=1.": false,
	} {
		req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
		req.Header.Set("Accept-Encoding", header)
		if got := webAcceptsGzip(req); got != want {
			t.Errorf("Accept-Encoding %q: gzip = %v, want %v", header, got, want)
		}
	}
}
