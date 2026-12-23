// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// FuzzAllowedHost drives the DNS-rebinding fence in front of every web
// route. The authority is the Host header: any page a browser can be
// tricked into sending to the loopback listener controls every byte of
// it, and an accepted host reaches handlers that launch agent runs. The
// contract the fence claims is narrow — a loopback bind admits only
// loopback spellings on the bound port (or a missing port on 80), a
// specific bind admits only its own address, and anything else, however
// it is spelled, is refused. The reference below rebuilds that contract
// from the net package's own parsing so a drift in allowedHost's port
// or address handling shows as a disagreement, and the negative half
// pins that no accepted authority names a non-loopback address.
func FuzzAllowedHost(f *testing.F) {
	type seed struct {
		authority, bind string
		port            int
	}
	for _, s := range []seed{
		{"127.0.0.1:8080", "127.0.0.1", 8080},
		{"localhost:8080", "127.0.0.1", 8080},
		{"LOCALHOST:8080", "127.0.0.1", 8080},
		{"[::1]:8080", "127.0.0.1", 8080},
		{"127.0.0.2:8080", "127.0.0.1", 8080},
		{"127.0.0.1", "127.0.0.1", 80},
		{"127.0.0.1", "127.0.0.1", 8080},
		{"evil.example:8080", "127.0.0.1", 8080},
		{"127.0.0.1:9999", "127.0.0.1", 8080},
		{"127.0.0.1:8080", "192.0.2.1", 8080},
		{"192.0.2.1:8080", "192.0.2.1", 8080},
		{"localhost:8080", "192.0.2.1", 8080},
		{"127.0.0.1@evil.example:8080", "127.0.0.1", 8080},
		{`127.0.0.1%09@evil.example:8080`, "127.0.0.1", 8080},
		{"0177.0.0.1:8080", "127.0.0.1", 8080},
		{"0x7f000001:8080", "127.0.0.1", 8080},
		{"2130706433:8080", "127.0.0.1", 8080},
		{"127.1:8080", "127.0.0.1", 8080},
		{"[0:0:0:0:0:0:0:1]:8080", "127.0.0.1", 8080},
		{"[::ffff:127.0.0.1]:8080", "127.0.0.1", 8080},
		{"localhost.:8080", "127.0.0.1", 8080},
		{"127.0.0.1.:8080", "127.0.0.1", 8080},
		{"", "127.0.0.1", 8080},
		{":8080", "127.0.0.1", 8080},
		{"127.0.0.1:", "127.0.0.1", 8080},
		{"127.0.0.1:abc", "127.0.0.1", 8080},
		{"127.0.0.1:-1", "127.0.0.1", 8080},
		{"127.0.0.1:99999999999999999999", "127.0.0.1", 8080},
		{"127.0.0.1:8080:extra", "127.0.0.1", 8080},
		{"[::1]", "::1", 80},
		{"[::1]", "127.0.0.1", 80},
		{"::1", "127.0.0.1", 80},
		{"127.0.0.1:8080", "", 8080},
		{"localhost:8080", "not-an-ip", 8080},
	} {
		f.Add(s.authority, s.bind, s.port)
	}
	f.Fuzz(func(t *testing.T, authority, bind string, port int) {
		s := &webServer{bindIP: bind, port: port}
		got := s.allowedHost(authority)
		want := referenceAllowedHost(authority, bind, port)
		if got != want {
			t.Fatalf("allowedHost(%q, bind %q, port %d) = %v, reference %v", authority, bind, port, got, want)
		}
		if !got {
			return
		}
		// The negative half, stated without the reference: whatever the
		// fence accepted, it names this listener — the bound port, and
		// (on a loopback bind) a loopback address or localhost. An
		// accepted authority that parses to a public address would name
		// a rebinding victim, not this server.
		host, portStr, err := net.SplitHostPort(authority)
		if err != nil {
			if port != 80 {
				t.Fatalf("accepted %q with port %d through the missing-port path", authority, port)
			}
			host, portStr = strings.Trim(authority, "[]"), "80"
		}
		if p, err := strconv.Atoi(portStr); err != nil || p != port {
			t.Fatalf("accepted %q naming port %q, bound port is %d", authority, portStr, port)
		}
		bound := net.ParseIP(bind)
		loopbackBind := bound != nil && bound.IsLoopback()
		switch {
		case strings.EqualFold(host, "localhost"):
			if !loopbackBind {
				t.Fatalf("accepted localhost %q on non-loopback bind %q", authority, bind)
			}
		case loopbackBind:
			ip := net.ParseIP(host)
			if ip == nil || !ip.IsLoopback() {
				t.Fatalf("accepted %q (host %q) on loopback bind %q: not a loopback address", authority, host, bind)
			}
		default:
			ip := net.ParseIP(host)
			if ip == nil || bound == nil || !ip.Equal(bound) {
				t.Fatalf("accepted %q (host %q) on bind %q: not the bound address", authority, host, bind)
			}
		}
	})
}

// referenceAllowedHost rebuilds the fence's documented contract from
// net.SplitHostPort and net.ParseIP alone.
func referenceAllowedHost(authority, bind string, port int) bool {
	host, portStr, err := net.SplitHostPort(authority)
	if err != nil {
		if port != 80 {
			return false
		}
		host, portStr = strings.Trim(authority, "[]"), "80"
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p != port {
		return false
	}
	bound := net.ParseIP(bind)
	loopback := bound != nil && bound.IsLoopback()
	if strings.EqualFold(host, "localhost") {
		return loopback
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if loopback {
		return ip.IsLoopback()
	}
	return bound != nil && ip.Equal(bound)
}

// FuzzAuthorized drives the token check behind the same fence. The
// credential arrives in a cookie or a Bearer header a request controls
// byte for byte. The invariants are the authentication contract: an
// empty configured token authorizes nothing (ConstantTimeCompare would
// call two empties equal), an empty presented token never matches, the
// right token in either carrier authorizes, and nothing else does —
// including the right token with bytes appended, folded case, or a
// scheme other than Bearer.
func FuzzAuthorized(f *testing.F) {
	const token = "fuzz-token-do-not-print"
	for _, seed := range []string{
		token, "", "wrong", "Bearer " + token, "bearer " + token,
		"Bearer", "Bearer ", token + "x", " " + token, token + " ",
		"\x00" + token, strings.ToUpper(token), "Bearer  " + token,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, presented string) {
		for _, configured := range []string{token, ""} {
			s := &webServer{token: configured}
			for carrier := range 2 {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				if carrier == 0 {
					// The header is set directly: AddCookie drops
					// bytes a cookie value may not carry, which
					// would mutate the presented credential before
					// the check could see it.
					req.Header.Set("Cookie", s.cookieName()+"="+presented)
				} else {
					req.Header.Set("Authorization", "Bearer "+presented)
				}
				got := s.authorized(req)
				// The oracle is the value net/http's cookie parser
				// extracts — the contract authorized reads — not the
				// raw presented string, whose leading and trailing
				// spaces the wire form cannot carry. The Bearer
				// carrier is exact.
				extracted := presented
				if carrier == 0 {
					extracted = ""
					if c, err := req.Cookie(s.cookieName()); err == nil {
						extracted = c.Value
					}
				}
				want := configured != "" && extracted == configured
				if got != want {
					t.Fatalf("authorized(configured set=%v, carrier %d, presented %q) = %v, want %v",
						configured != "", carrier, presented, got, want)
				}
			}
			// The raw header forms a client can send that the two
			// carriers above do not spell: the value itself as the
			// Authorization header, and lower-case or tab-separated
			// schemes. None is the documented Bearer carrier, so none
			// authorizes — on either configured token. A presented
			// value already spelling "Bearer <token>" would make the
			// first form itself valid, so it is skipped there.
			for _, header := range []string{presented, "bearer " + presented, "Bearer\t" + presented, "Token " + presented} {
				if configured != "" && header == "Bearer "+configured {
					continue // the one valid carrier, spelled by presented itself
				}
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.Header.Set("Authorization", header)
				if s.authorized(req) {
					t.Fatalf("authorized accepted header %q (configured set=%v)", header, configured != "")
				}
			}
		}
	})
}
