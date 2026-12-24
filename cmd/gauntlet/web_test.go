// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

type webTestEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func startWebTestServer(t *testing.T, dir string) (base, token string, srv *webServer) {
	t.Helper()
	token = "test-token-do-not-care"
	srv = &webServer{token: token, bindIP: "127.0.0.1", defaultDir: dir}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	srv.port = port
	srv.addr = u.Host
	return ts.URL, token, srv
}

func webDo(t *testing.T, method, url, token string, body []byte) (int, webTestEnvelope, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var env webTestEnvelope
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") && len(raw) > 0 {
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("invalid JSON response: %v\n%s", err, raw)
		}
	} else if len(raw) > 0 {
		env.Msg = string(raw)
	}
	return resp.StatusCode, env, resp.Header
}

func TestWebMetaNeedsAuth(t *testing.T) {
	base, token, srv := startWebTestServer(t, t.TempDir())

	status, _, _ := webDo(t, http.MethodGet, base+"/api/v1/meta", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("meta without token = %d, want 401", status)
	}

	status, env, _ := webDo(t, http.MethodGet, base+"/api/v1/meta", token, nil)
	if status != http.StatusOK || env.Code != 0 {
		t.Fatalf("meta with token = %d code %d msg %q", status, env.Code, env.Msg)
	}
	var meta struct {
		Version         string   `json:"version"`
		ProtocolVersion int      `json:"protocol_version"`
		Dir             string   `json:"dir"`
		Capabilities    []string `json:"capabilities"`
	}
	if err := json.Unmarshal(env.Data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.ProtocolVersion != webProtocolVersion || meta.Version == "" {
		t.Fatalf("meta = %+v", meta)
	}
	if meta.Dir != srv.defaultDir {
		t.Fatalf("meta dir = %q, want the server's start directory %q", meta.Dir, srv.defaultDir)
	}
	found := false
	for _, c := range meta.Capabilities {
		if c == "configure" {
			found = true
		}
	}
	if !found {
		t.Fatalf("capabilities = %v, want configure", meta.Capabilities)
	}

	// A scheme's case does not matter (RFC 9110), and a cookie of the same name
	// that another port set must not hide this server's.
	for header, value := range map[string]string{
		"Authorization": "bearer " + token,
		"Cookie":        srv.cookieName() + "=other; " + srv.cookieName() + "=" + token,
	} {
		req, err := http.NewRequest(http.MethodGet, base+"/api/v1/meta", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(header, value)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("meta with the token in %s = %d, want 200", header, resp.StatusCode)
		}
	}
}

// A server whose token was never minted must not authorize anyone: two
// empty values compare equal, so without the empty-token refusal an
// empty cookie (or bearer) is operator equivalence for /api/v1/meta and
// every other fenced route. Fail closed on the zero value.
func TestWebEmptyTokenAuthorizesNothing(t *testing.T) {
	srv := &webServer{bindIP: "127.0.0.1", defaultDir: t.TempDir()}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv.port, _ = strconv.Atoi(u.Port())
	for name, set := range map[string]func(*http.Request){
		"empty cookie":  func(r *http.Request) { r.Header.Set("Cookie", srv.cookieName()+"=") },
		"empty bearer":  func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") },
		"no credential": func(r *http.Request) {},
	} {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/meta", nil)
		if err != nil {
			t.Fatal(err)
		}
		set(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s against zero-token server = %d, want 401", name, resp.StatusCode)
		}
	}
}
func TestWebHostFence(t *testing.T) {
	base, token, _ := startWebTestServer(t, t.TempDir())
	u, _ := url.Parse(base)

	req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/meta", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Host = "evil.example:" + u.Port()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Host = %d, want 403", resp.StatusCode)
	}
}

func TestWebTokenExchange(t *testing.T) {
	base, token, srv := startWebTestServer(t, t.TempDir())

	status, _, header := webDo(t, http.MethodGet, base+"/?token="+token, "", nil)
	if status != http.StatusSeeOther {
		t.Fatalf("token exchange = %d, want 303", status)
	}
	cookie := ""
	for _, c := range header.Values("Set-Cookie") {
		if strings.HasPrefix(c, srv.cookieName()+"=") {
			cookie = c
		}
	}
	if cookie == "" || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") {
		t.Fatalf("exchange cookie = %q, want HttpOnly SameSite=Strict", cookie)
	}

	status, _, _ = webDo(t, http.MethodGet, base+"/?token=wrong", "", nil)
	if status != http.StatusForbidden {
		t.Fatalf("bad token = %d, want 403", status)
	}
	// The exchange mints the operator cookie, so a labelled cross-site
	// fetch or navigation carrying the token must not mint it either:
	// same-site (another loopback port) and cross-site are refused
	// before any cookie is set, as api() refuses them. An unlabelled
	// request (no Fetch-Metadata, e.g. a non-browser client following
	// the printed URL) and a same-origin one still exchange above.
	for _, site := range []string{"same-site", "cross-site"} {
		req, err := http.NewRequest(http.MethodGet, base+"/?token="+token, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Sec-Fetch-Site", site)
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("cross-site (%s) token exchange = %d, want 403", site, resp.StatusCode)
		}
		if sc := resp.Header.Values("Set-Cookie"); len(sc) != 0 {
			t.Fatalf("cross-site (%s) exchange set a cookie %q, want none", site, sc)
		}
	}
}

// The shell assets used to load without the token (the SPA pattern kimi
// ships), so any local process could fetch them, and an unknown /api/v1/
// path answered 404 through the catch-all without the Host and auth
// fence a registered API route gets. Both now sit behind the same fence:
// no cookie or bearer, no asset, and no existence answer for a path the
// caller has not authenticated to.
func TestWebShellAndUnknownAPIRequireAuth(t *testing.T) {
	base, token, srv := startWebTestServer(t, t.TempDir())
	get := func(path, cookie string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if cookie != "" {
			req.Header.Set("Cookie", srv.cookieName()+"="+cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	for _, path := range []string{"/", "/index.html", "/app.js", "/app.css", "/logos.js", "/mark.svg", "/api/v1/nope", "/api/v1", "/nope"} {
		if got := get(path, ""); got != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", path, got)
		}
		if got := get(path, "wrong-token"); got != http.StatusUnauthorized {
			t.Fatalf("GET %s with a wrong cookie = %d, want 401", path, got)
		}
	}
	// The token exchange is the one unauthenticated door, and it stays: a
	// valid ?token= on the document still mints the cookie (pinned by
	// TestWebTokenExchange). With the cookie, known assets serve and
	// unknown paths answer 404 behind the fence instead of through it.
	for _, path := range []string{"/", "/app.js", "/app.css", "/logos.js", "/mark.svg"} {
		if got := get(path, token); got != http.StatusOK {
			t.Fatalf("authenticated GET %s = %d, want 200", path, got)
		}
	}
	for _, path := range []string{"/api/v1/nope", "/api/v1", "/nope"} {
		if got := get(path, token); got != http.StatusNotFound {
			t.Fatalf("authenticated GET %s = %d, want 404", path, got)
		}
	}
}

func TestWebConfigDoc(t *testing.T) {
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)

	status, env, _ := webDo(t, http.MethodGet, base+"/api/v1/config?dir="+url.QueryEscape(dir), token, nil)
	if status != http.StatusOK {
		t.Fatalf("config = %d msg %q", status, env.Msg)
	}
	var doc webConfigDoc
	if err := json.Unmarshal(env.Data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Dir != dir || doc.CPUs < 1 {
		t.Fatalf("dir/cpus = %q/%d", doc.Dir, doc.CPUs)
	}
	if doc.Defaults.Timeout != "30m" || doc.Defaults.Retries != defaultRetries || doc.Defaults.KeepRuns != defaultKeepRuns {
		t.Fatalf("defaults = %+v", doc.Defaults)
	}
	if doc.Suggest.FileSignalName != "gauntlet" {
		t.Fatalf("fileSignalName = %q", doc.Suggest.FileSignalName)
	}
	found := false
	seen := map[string]bool{}
	for _, g := range doc.ReviewGroups {
		for _, r := range g.Reviews {
			if r.Name == "sec-review" && r.Summary != "" {
				found = true
			}
			if seen[r.Name] && r.Desc != "" {
				t.Fatalf("review %q repeats its full text at a later group occurrence; only the first carries it", r.Name)
			}
			seen[r.Name] = true
		}
	}
	if !found {
		t.Fatal("sec-review with a summary not found in config groups")
	}
	var rawDoc map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &rawDoc); err != nil {
		t.Fatal(err)
	}
	for _, dead := range []string{"version", "setNames"} {
		if _, ok := rawDoc[dead]; ok {
			t.Fatalf("config document carries %q, which no screen reads (meta carries the version; groups carry set names)", dead)
		}
	}
}

func TestWebPromptPreviewMatchesShowPrompt(t *testing.T) {
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)

	set, _, err := prompt.Discover(context.Background(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	rev, ok := set.Get("sec-review")
	if !ok {
		t.Fatal("sec-review not discovered")
	}
	body, err := rev.Body()
	if err != nil {
		t.Fatal(err)
	}
	want := normalize.Document(
		prompt.Compose(body, defaultTimeout, rev.Name, false, prompt.DefaultFixLimits(), toolsFor(rev.Name), nil, ""))

	status, env, _ := webDo(t, http.MethodGet, base+"/api/v1/config/prompt?name=sec&dir="+url.QueryEscape(dir), token, nil)
	if status != http.StatusOK {
		t.Fatalf("prompt preview = %d msg %q", status, env.Msg)
	}
	var data struct {
		Name   string `json:"name"`
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Name != "sec-review" || data.Prompt != want {
		t.Fatalf("preview mismatch:\n got name=%q len=%d\nwant name=%q len=%d", data.Name, len(data.Prompt), rev.Name, len(want))
	}

	status, env, _ = webDo(t, http.MethodGet, base+"/api/v1/config/prompt?name=secc&dir="+url.QueryEscape(dir), token, nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown review = %d msg %q, want 404", status, env.Msg)
	}
	// The caller's own bad parameters are 400 before the name lookup,
	// as the sibling handlers refuse a missing field first: a bad
	// timeout, an unsafe paths entry, or an over-cap append must not
	// hide behind the 404 for an unknown review.
	for _, tc := range []struct{ name, q string }{
		{"bad timeout beats unknown review", "name=secc&timeout=later"},
		{"zero timeout beats unknown review", "name=secc&timeout=0"},
		{"unsafe paths entry beats unknown review", "name=secc&paths=../outside"},
		{"over-cap append beats unknown review", "name=secc&append=" + strings.Repeat("x", prompt.AppendInstructionMax+1)},
		{"unrecognized yolo beats unknown review", "name=secc&yolo=later"},
		{"bad max_fixes beats unknown review", "name=secc&max_fixes=many"},
		{"negative max_fix_lines beats unknown review", "name=secc&max_fix_lines=-1"},
		{"fix limit with yolo beats unknown review", "name=secc&max_fixes=40&yolo=1"},
	} {
		status, env, _ = webDo(t, http.MethodGet, base+"/api/v1/config/prompt?"+tc.q+"&dir="+url.QueryEscape(dir), token, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("%s = %d msg %q, want 400", tc.name, status, env.Msg)
		}
	}
	status, env, _ = webDo(t, http.MethodGet, base+"/api/v1/config/prompt?name=sec&max_fixes=40&max_fix_lines=0&dir="+url.QueryEscape(dir), token, nil)
	if status != http.StatusOK {
		t.Fatalf("fix limits = %d msg %q, want 200", status, env.Msg)
	}
	var limited struct {
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(env.Data, &limited); err != nil {
		t.Fatal(err)
	}
	if want := normalize.Document(prompt.Compose(body, defaultTimeout, rev.Name, false,
		prompt.FixLimits{Fixes: 40}, toolsFor(rev.Name), nil, "")); limited.Prompt != want {
		t.Fatal("the preview did not apply max_fixes and max_fix_lines")
	}
	// Every spelling the CLI's bool flags accept (strconv.ParseBool plus
	// the page's 1/0) selects or clears yolo; any other value is refused
	// above rather than silently previews the guarded prompt.
	yoloWant := normalize.Document(
		prompt.Compose(body, defaultTimeout, rev.Name, true, prompt.DefaultFixLimits(), toolsFor(rev.Name), nil, ""))
	for _, raw := range []string{"1", "true", "True", "TRUE", "t", "T", "yes", "on"} {
		status, env, _ = webDo(t, http.MethodGet, base+"/api/v1/config/prompt?name=sec&yolo="+raw+"&dir="+url.QueryEscape(dir), token, nil)
		if status != http.StatusOK {
			t.Fatalf("yolo=%s = %d msg %q, want 200", raw, status, env.Msg)
		}
		var ydata struct {
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal(env.Data, &ydata); err != nil {
			t.Fatal(err)
		}
		if ydata.Prompt != yoloWant {
			t.Fatalf("yolo=%s did not select the yolo prompt", raw)
		}
	}
	for _, raw := range []string{"0", "false", "False", "FALSE", "f", "F", "no", "off"} {
		status, env, _ = webDo(t, http.MethodGet, base+"/api/v1/config/prompt?name=sec&yolo="+raw+"&dir="+url.QueryEscape(dir), token, nil)
		if status != http.StatusOK {
			t.Fatalf("yolo=%s = %d msg %q, want 200", raw, status, env.Msg)
		}
		var ydata struct {
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal(env.Data, &ydata); err != nil {
			t.Fatal(err)
		}
		if ydata.Prompt != want {
			t.Fatalf("yolo=%s did not clear the yolo prompt", raw)
		}
	}
}

func TestWebSuggestPreview(t *testing.T) {
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)
	body, _ := json.Marshal(map[string]any{"dir": dir})
	status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/config/suggest-preview", token, body)
	if status != http.StatusOK {
		t.Fatalf("suggest preview = %d msg %q", status, env.Msg)
	}
	var data struct {
		Suggestions []webSuggestion `json:"suggestions"`
		Error       string          `json:"error"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Suggestions == nil {
		t.Fatal("suggestions is null, want a (possibly empty) list")
	}
}

func TestWebArgvEndpoint(t *testing.T) {
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)
	state := map[string]any{"dir": dir, "once": true, "jobs": 1, "selectedReviews": []string{"sec-review"}}
	body, _ := json.Marshal(state)
	status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/argv", token, body)
	if status != http.StatusOK {
		t.Fatalf("argv = %d msg %q", status, env.Msg)
	}
	var data struct {
		Argv    []string `json:"argv"`
		Blocked string   `json:"blocked"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(data.Argv, " ")
	for _, want := range []string{"-C " + dir, "-r sec", "--once", "--hot-reload=false"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("argv %q: missing %q (blocked %q)", joined, want, data.Blocked)
		}
	}
}

// Reach validation beyond agent discovery even on a bare build host.
func webTestAgent(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The page shows the tree state it read at config load. A file edited after
// that made the header say "clean" beside a refusal saying the tree was not,
// so the preview answer carries the probe its refusal was derived from.
func TestWebArgvReportsTheTreeStateItsRefusalCameFrom(t *testing.T) {
	webTestAgent(t)
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	tracked := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(tracked, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	git("add", "a.txt")
	git("commit", "-q", "-m", "add a file")
	base, token, _ := startWebTestServer(t, dir)
	probe := func() (bool, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"dir": dir, "once": true, "jobs": 2})
		status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/argv", token, body)
		if status != http.StatusOK {
			t.Fatalf("argv = %d msg %q", status, env.Msg)
		}
		var data struct {
			Blocked string `json:"blocked"`
			Dirty   *bool  `json:"dirty"`
		}
		if err := json.Unmarshal(env.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data.Dirty == nil {
			t.Fatal("argv answer has no dirty field")
		}
		return *data.Dirty, data.Blocked
	}
	if dirty, blocked := probe(); dirty || strings.Contains(blocked, "clean tree") {
		t.Fatalf("clean tree: dirty = %v, blocked = %q", dirty, blocked)
	}
	if err := os.WriteFile(tracked, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dirty, blocked := probe(); !dirty || !strings.Contains(blocked, "clean tree") {
		t.Fatalf("edited tree: dirty = %v, blocked = %q, want dirty and the clean-tree refusal", dirty, blocked)
	}
}

func TestWebArgvEndpointAcceptsWrappedState(t *testing.T) {
	// The UI posts {"state": {...}}; the flat form decodes the same. A
	// wrapped body decoded flat would silently zero every field (--once
	// lost first), so pin the wrapper the browser actually sends.
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)
	body, _ := json.Marshal(map[string]any{"state": map[string]any{
		"dir": dir, "once": true, "jobs": 1, "selectedReviews": []string{"sec-review"},
	}})
	status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/argv", token, body)
	if status != http.StatusOK {
		t.Fatalf("argv wrapped = %d msg %q", status, env.Msg)
	}
	var data struct {
		Argv []string `json:"argv"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(data.Argv, " "); !strings.Contains(joined, "--once") || !strings.Contains(joined, "-r sec") {
		t.Fatalf("wrapped argv %q: want --once and -r sec decoded", joined)
	}
}

func TestWebDryRunEndpoint(t *testing.T) {
	webTestAgent(t)
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)
	state := map[string]any{"dir": dir, "once": true, "jobs": 1, "selectedReviews": []string{"sec-review"}}
	body, _ := json.Marshal(state)
	status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/dry-run", token, body)
	if status != http.StatusOK {
		t.Fatalf("dry-run = %d msg %q", status, env.Msg)
	}
	var data struct {
		Argv   []string `json:"argv"`
		Output string   `json:"output"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data.Output, "Dry run") || !strings.Contains(data.Output, "sec-review") {
		t.Fatalf("dry-run output = %q", data.Output)
	}
}

func TestWebLaunchGuards(t *testing.T) {
	webTestAgent(t)
	dir := t.TempDir()
	base, token, srv := startWebTestServer(t, dir)

	// Reject an invalid suggester before launch.
	state := map[string]any{
		"dir": dir, "once": true, "jobs": 1,
		"suggestOn": true, "suggestAgent": "notatool",
	}
	body, _ := json.Marshal(state)
	status, _, _ := webDo(t, http.MethodPost, base+"/api/v1/runs", token, body)
	if status != http.StatusBadRequest {
		t.Fatalf("launch with bad suggester = %d, want 400", status)
	}

	// Single-flight: a claimed slot refuses the next launch with 409.
	srv.mu.Lock()
	srv.running = true
	srv.mu.Unlock()
	status, _, _ = webDo(t, http.MethodPost, base+"/api/v1/runs", token, body)
	if status != http.StatusConflict {
		t.Fatalf("second launch = %d, want 409", status)
	}
}

func TestWebErrorsCarryProtocolHeaders(t *testing.T) {
	base, token, _ := startWebTestServer(t, t.TempDir())

	// A 405 names the methods the route serves (RFC 9110 requires Allow).
	status, _, header := webDo(t, http.MethodGet, base+"/api/v1/runs/argv", token, nil)
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("GET argv = %d, want 405", status)
	}
	if got := header.Get("Allow"); got != http.MethodPost {
		t.Fatalf("405 Allow = %q, want POST", got)
	}
	status, _, header = webDo(t, http.MethodPost, base+"/api/v1/meta", token, []byte("{}"))
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("POST meta = %d, want 405", status)
	}
	if got := header.Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("405 Allow = %q, want GET, HEAD", got)
	}
	// HEAD is GET without a body on every read route, as on the shell:
	// same status and Content-Length, no bytes (webDo reads the body,
	// which the client surfaces empty for HEAD).
	headStatus, _, headHeader := webDo(t, http.MethodHead, base+"/api/v1/meta", token, nil)
	if headStatus != http.StatusOK {
		t.Fatalf("HEAD meta = %d, want 200", headStatus)
	}
	getStatus, _, getHeader := webDo(t, http.MethodGet, base+"/api/v1/meta", token, nil)
	if getStatus != http.StatusOK {
		t.Fatalf("GET meta = %d, want 200", getStatus)
	}
	if headHeader.Get("Content-Length") == "" || headHeader.Get("Content-Length") != getHeader.Get("Content-Length") {
		t.Fatalf("HEAD Content-Length = %q, GET = %q, want HEAD to carry GET's length",
			headHeader.Get("Content-Length"), getHeader.Get("Content-Length"))
	}
	if ct := headHeader.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("HEAD Content-Type = %q, want the JSON type", ct)
	}
	// The shell route is read-only too: a POST to an asset is a 405, not
	// the asset served under the wrong verb.
	status, _, header = webDo(t, http.MethodPost, base+"/app.js", "", []byte("{}"))
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("POST /app.js = %d, want 405", status)
	}
	if got := header.Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("shell 405 Allow = %q, want GET, HEAD", got)
	}

	// A 401 carries a challenge next to the JSON envelope.
	status, env, header := webDo(t, http.MethodGet, base+"/api/v1/meta", "", nil)
	if status != http.StatusUnauthorized || env.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated meta = %d code %d, want 401", status, env.Code)
	}
	if got := header.Get("WWW-Authenticate"); !strings.HasPrefix(got, "Bearer") {
		t.Fatalf("401 WWW-Authenticate = %q, want a Bearer challenge", got)
	}
}

func TestWebStrictDecodeRejectsTrailingJSON(t *testing.T) {
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)
	body := []byte(`{"dir":"` + dir + `"} {"dir":"` + dir + `"}`)
	status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/config/suggest-preview", token, body)
	if status != http.StatusBadRequest {
		t.Fatalf("two JSON values = %d msg %q, want 400", status, env.Msg)
	}
}

func TestWebRunSnapshotArgvIsAlwaysAList(t *testing.T) {
	snap := newWebRunState().snapshot()
	argv, ok := snap["argv"].([]string)
	if !ok || argv == nil {
		t.Fatalf("argv = %#v, want an empty list, not null", snap["argv"])
	}
}

func TestWebStaticServesShell(t *testing.T) {
	base, token, srv := startWebTestServer(t, t.TempDir())
	// The assets sit behind the token fence (a request with no cookie or
	// bearer is refused before the switch); the exchange on the document
	// is the door in, pinned by TestWebTokenExchange.
	assetGet := func(path string) (*http.Response, error) {
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Cookie", srv.cookieName()+"="+token)
		return http.DefaultClient.Do(req)
	}
	resp, err := assetGet("/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("root = %d, want 200 shell", resp.StatusCode)
	}
	if !strings.Contains(strings.ToLower(string(raw)), "<!doctype html>") {
		t.Fatalf("root body does not look like the shell: %.100q", raw)
	}
	resp2, err := assetGet("/app.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("/app.js = %d, want 200", resp2.StatusCode)
	}
	// Revalidation: the asset carries a content ETag, so an unchanged copy
	// answers 304 with no body instead of re-sending every byte.
	etag := resp2.Header.Get("ETag")
	if etag == "" {
		t.Fatal("/app.js has no ETag, so a reload cannot revalidate it")
	}
	req, err := http.NewRequest(http.MethodGet, base+"/app.js", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", srv.cookieName()+"="+token)
	req.Header.Set("If-None-Match", etag)
	resp3, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional /app.js = %d, want 304", resp3.StatusCode)
	}
	if n, _ := io.Copy(io.Discard, resp3.Body); n != 0 {
		t.Fatalf("304 /app.js carried %d bytes, want none", n)
	}
	// The tab icon is the mark the site and the dashboard wordmark draw, so
	// the configure page is the same product in the browser's chrome.
	resp4, err := assetGet("/mark.svg")
	if err != nil {
		t.Fatal(err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("/mark.svg = %d, want 200", resp4.StatusCode)
	}
	if ct := resp4.Header.Get("Content-Type"); !strings.HasPrefix(ct, "image/svg+xml") {
		t.Fatalf("/mark.svg content type = %q, want image/svg+xml", ct)
	}
	// The shell loads the agent logos as a second script: a route the switch
	// forgot would leave every agent on the fallback mark, with no error.
	resp5, err := assetGet("/logos.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp5.Body.Close()
	if resp5.StatusCode != http.StatusOK {
		t.Fatalf("/logos.js = %d, want 200", resp5.StatusCode)
	}
	if ct := resp5.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("/logos.js content type = %q, want text/javascript", ct)
	}
}

// The shell assets are embedded and change only with the binary, so they
// are compressed at BestCompression rather than per-request cheap gzip:
// logos.js is 17,403 bytes raw against 5,328 gzipped (the MIT notice in
// its header is part of that size). A client that does not accept gzip gets identity
// bytes, and Vary keeps a cache from handing the gzipped body to one
// that cannot decode it. The ETag is the hash of the identity bytes in
// both branches, so a conditional request still revalidates to 304.
// The logos script is async, not deferred: deferred scripts keep
// document order with the module, so that table would execute before
// app.js starts on every load while app.js only paints marks after
// the config fetch. Async runs it on arrival; marks drawn before then
// show the fallback and upgradeMarks swaps the vendor SVG in on load,
// and a failed logos.js leaves the fallback beside the agent's name.
// The page's one repeating timer runs only while a live run is in view: the
// SSE stream stays open, but an idle page or a background tab wakes for
// nothing else.
func TestWebShellCompressesAndDefersLogos(t *testing.T) {
	base, token, srv := startWebTestServer(t, t.TempDir())
	get := func(path, accept string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", srv.cookieName()+"="+token)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	raw := get("/app.js", "")
	rawBody, _ := io.ReadAll(raw.Body)
	if raw.StatusCode != http.StatusOK || raw.Header.Get("Content-Encoding") == "gzip" {
		t.Fatalf("identity /app.js = %d content-encoding=%q, want 200 identity", raw.StatusCode, raw.Header.Get("Content-Encoding"))
	}
	if len(rawBody) == 0 {
		t.Fatal("identity /app.js is empty")
	}
	if v := raw.Header.Get("Vary"); !strings.Contains(v, "Accept-Encoding") {
		t.Fatalf("/app.js Vary = %q, want Accept-Encoding so caches key on the negotiated encoding", v)
	}
	gz := get("/app.js", "gzip")
	gzBody, _ := io.ReadAll(gz.Body)
	if gz.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip /app.js content-encoding=%q, want gzip", gz.Header.Get("Content-Encoding"))
	}
	if len(gzBody) >= len(rawBody) {
		t.Fatalf("gzip /app.js is %d bytes, no smaller than the %d-byte identity body", len(gzBody), len(rawBody))
	}
	if gz.Header.Get("ETag") != raw.Header.Get("ETag") {
		t.Fatalf("gzip and identity /app.js ETags differ (%q vs %q); the validator is the identity hash in both branches", gz.Header.Get("ETag"), raw.Header.Get("ETag"))
	}
	no := get("/app.css", "gzip;q=0")
	noBody, _ := io.ReadAll(no.Body)
	if no.Header.Get("Content-Encoding") == "gzip" || len(noBody) == 0 {
		t.Fatal("gzip;q=0 /app.css was served gzipped")
	}
	html, err := webAssets.ReadFile("webassets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), `<script src="logos.js" async fetchpriority="low"></script>`) {
		t.Error("logos.js is not async at low priority, so it queues ahead of the module script while only filling marks for a later config fetch")
	}
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	// A mark drawn before the async table lands shows the fallback; the
	// load listener swaps the vendor SVG in, so the defer must not become
	// a silent permanent fallback. The Run panel's review list likewise
	// repaints on entry, because renders while it was hidden are skipped.
	if !strings.Contains(string(js), "upgradeMarks") {
		t.Error("app.js lost upgradeMarks: marks drawn before async logos.js would keep the fallback forever")
	}
	// Hidden renders paint nothing: the panel, its feed and its lane rows skip
	// while Configure is showing or the tab is in the background, and entering
	// Run or coming back to the tab repaints from state, so the skip loses no
	// update. Dropping a guard repaints hidden chrome; dropping a repaint
	// leaves the Run panel stale on return.
	for _, want := range []string{
		`return currentSection === "live" && !document.hidden;`,
		"if (!runShown()) {\n      return;\n    }\n\n    setText(liveStateEl, state);",
		"// Entering Run repaints it from state, and leaving it stops the clocks.\n    renderLive();",
		"var on = live.running && !live.lost && runShown();",
		`document.addEventListener("visibilitychange"`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost the hidden-panel live render guard/repaint (%q)", want)
		}
	}
	if n := strings.Count(string(js), "setInterval("); n != 1 {
		t.Errorf("app.js starts %d repeating timers, want the one armLiveTick stops", n)
	}
	// Startup fetches meta and config together: each is independent (config
	// with no dir asks for the server start directory), so queueing them
	// waits on both in turn. The run comes with the event stream.
	if !strings.Contains(string(js), "connectLive();\n  // Independent") ||
		!strings.Contains(string(js), "  loadMeta();\n  loadConfig();\n") {
		t.Error("app.js lost the parallel startup fetches")
	}
	// Elapsed spans run on the monotonic clock: a wall step (NTP, manual
	// change, a DST offset change while the tab sleeps) must not jump a
	// lane's running time. Date.now() may remain only where a wall
	// instant is the value itself, never as an elapsed operand.
	for _, bad := range []string{
		"fmtElapsed(Date.now() -",
		"fmtElapsed(live.endedAt - live.startedAt)",
		"ls.start = Date.now()",
		// The token-rate window read the server's wall stamp (ev.ts): two
		// hosts' clocks step independently, so the denominator jumped with
		// either one's NTP/DST step instead of measuring arrival spans.
		"ev.ts ? Date.parse(ev.ts) : 0",
	} {
		if strings.Contains(string(js), bad) {
			t.Errorf("app.js still measures elapsed with the wall clock: %q", bad)
		}
	}
	if !strings.Contains(string(js), "function monoNow()") ||
		!strings.Contains(string(js), "performance.now()") {
		t.Error("app.js lost the monotonic elapsed clock (performance.now)")
	}
	// The token-rate window is the same rule applied to a span measured
	// from server stamps: it reads the arrival monotonic reading.
	if !strings.Contains(string(js), "var t = monoNow();") {
		t.Error("app.js lost the monotonic token-rate window (var t = monoNow())")
	}
	// Whole-string integer reads: parseInt("1e3") is 1, so a number field
	// spelling 1000 in exponent form launched --token-budget=1, and
	// parseInt("12.9") truncated instead of refusing. A value past 2^53
	// has already rounded in the double and must not ride along either.
	for _, want := range []string{"Number.isSafeInteger(n)", "Number.isFinite(ok)", "Number.isFinite(ms)"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost the whole-string/non-finite numeric guard (%q)", want)
		}
	}
}

// The compressed form of an embedded asset is computed once per name:
// the bytes change only with the binary, so a second call must return
// the same slice without recompressing, and a body gzip cannot shrink
// caches its miss so it is not retried per request either. Dropping
// the cache passes every wire check above (same bytes, same headers)
// while putting the measured 8.4 ms app.js recompression back on
// every load, so the reuse itself is what is pinned here.
func TestWebGzippedReusesOneCompressionPerAsset(t *testing.T) {
	first := webFiles()["app.js"].gzipped
	if len(first) == 0 {
		t.Fatal("webFiles()[app.js].gzipped is empty, want precompressed bytes")
	}
	second := webFiles()["app.js"].gzipped
	if len(second) != len(first) || &second[0] != &first[0] {
		t.Fatal("second webFiles() call recompressed instead of reusing the cached bytes")
	}

	body := bytes.Repeat([]byte("gauntlet web shell asset "), 4096)
	if gz := webGzipped(body); len(gz) == 0 || len(gz) >= len(body) {
		t.Fatalf("webGzipped test body = %d bytes, want a shrunk gzip of %d", len(gz), len(body))
	}
	// An incompressible body must return nil so the caller serves identity.
	incompressible := []byte("0123456789abcdef")
	if gz := webGzipped(incompressible); gz != nil {
		t.Fatalf("webGzipped incompressible body = %d bytes, want nil", len(gz))
	}
}

// The shell ships comment-free (webStripComments): the embedded source
// stays readable in the tree, but comments are bytes on the wire no
// browser executes. These pins keep that promise honest in both
// directions: the shipped bytes parse (node --check where node exists,
// the same judgement the scripts lint makes), the shapes a naive
// stripper would corrupt survive (a URL string, a regex literal, a
// template expression, the vendor SVG strings), and the shipped shell
// is actually smaller than the embedded source, so deleting the strip
// fails here instead of silently returning ~10 KB gzipped to every
// session. The CSS carries no suppression of its own: the `!important`
// override for `[hidden]` is allowed by a `biome.jsonc` override, so the
// shipped bytes drop every comment like the script does. The HTML keeps
// neither kind of comment.
func TestWebShellShipsCommentFree(t *testing.T) {
	for _, name := range []string{"app.js", "logos.js", "app.css", "index.html"} {
		f, ok := webFiles()[name]
		if !ok {
			t.Fatalf("webassets/%s is not loaded, so the comment strip timed no work for it", name)
		}
		src, err := webAssets.ReadFile("webassets/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.identity) >= len(src) {
			t.Errorf("%s ships %d bytes, no smaller than the %d-byte embedded source; the comment strip is not running", name, len(f.identity), len(src))
		}
	}
	node, nodeErr := exec.LookPath("node")
	if nodeErr != nil {
		t.Logf("node not on PATH: the stripped-script parse check did not run: %v", nodeErr)
	}
	for _, name := range []string{"app.js", "logos.js"} {
		if nodeErr == nil {
			p := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(p, webFiles()[name].identity, 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(node, "--check", p).CombinedOutput()
			if err != nil {
				t.Errorf("stripped %s does not parse: %v: %s", name, err, out)
			}
		}
	}
	// The strip takes a line that starts with // for a comment, which holds only
	// while no template literal spans lines.
	for _, name := range []string{"app.js", "logos.js"} {
		for line := range strings.Lines(string(webFiles()[name].identity)) {
			if strings.Count(line, "`")%2 != 0 {
				t.Errorf("%s leaves a template literal open at the end of a line: %q", name, line)
			}
		}
	}
	js := string(webFiles()["app.js"].identity)
	for _, keep := range []string{
		`var SVG_NS = "http://www.w3.org/2000/svg";`,
		".normalize(\"NFD\")",
		"split(/\\s+/)",
		"${",
	} {
		if !strings.Contains(js, keep) {
			t.Errorf("stripped app.js lost %q", keep)
		}
	}
	if strings.Contains(js, "Disabling the focused control drops focus") {
		t.Error("stripped app.js still carries its source comments")
	}
	css := string(webFiles()["app.css"].identity)
	// The shipped CSS carries no biome-ignore (biome.jsonc turns
	// noImportantStyles off for it instead), so the stripper's
	// keep-directive branch is pinned directly, not via the fixture.
	if got := stripCSSComments([]byte("a{}/* biome-ignore x */b{}/* gone */c{}")); !strings.Contains(string(got), "biome-ignore") || strings.Contains(string(got), "gone") {
		t.Errorf("stripCSSComments directive handling = %q, want directive kept and plain comment removed", got)
	}
	if strings.Contains(css, "biome-ignore") {
		t.Error("stripped app.css still carries its source comment")
	}
	if strings.Contains(css, "Palette: the site tokens") {
		t.Error("stripped app.css still carries its source comments")
	}
	html := string(webFiles()["index.html"].identity)
	if strings.Contains(html, "<!--") {
		t.Error("stripped index.html still carries HTML comments")
	}
	if !strings.Contains(html, `href="mark.svg"`) {
		t.Error("stripped index.html lost its favicon link")
	}
	logos := string(webFiles()["logos.js"].identity)
	if strings.Contains(logos, "MIT License") || strings.Contains(logos, "Vendor logos from") {
		t.Error("stripped logos.js still carries its license header comments")
	}
	if !strings.Contains(logos, "window.LOGO_SVG") {
		t.Error("stripped logos.js lost its payload")
	}
}

// The shell is what every web session downloads before it can paint or
// run, so its gzipped sizes carry a budget like the site's critical
// path: weight accretes silently in a 111 KB script nobody re-measures,
// and only a failing test names the growth. The caps sit a step above
// the last measurement of the shipped (comment-free) bytes (app.js
// 21,256, app.css 5,096, logos.js 4,392 gzipped at BestCompression, the
// level serveWebFile sends, and mark.svg 356 gzipped at
// BestCompression), so legitimate growth passes and accretion fails by
// file and byte. An empty member ships about twenty bytes and passes
// its cap, so each file must also be non-empty.
func TestWebShellStaysWithinBudget(t *testing.T) {
	caps := []struct {
		name string
		cap  int
	}{
		{"index.html", 8192},
		{"app.css", 5632},
		{"app.js", 23552},
		{"logos.js", 4864},
		{"mark.svg", 512},
	}
	for _, tc := range caps {
		f, ok := webFiles()[tc.name]
		if !ok {
			t.Fatalf("webassets/%s is not loaded, so the shell budget timed no work for it", tc.name)
		}
		if len(f.identity) == 0 {
			t.Fatalf("webassets/%s is empty, so the shell budget timed no work for it", tc.name)
		}
		// The shipped size, not a fresh compression: an asset gzip
		// cannot shrink ships identity (nil gzipped), so counting
		// a fresh compression would understate the wire bytes.
		shipped := len(f.identity)
		if len(f.gzipped) > 0 {
			shipped = len(f.gzipped)
		}
		if shipped > tc.cap {
			t.Errorf("webassets/%s ships %d bytes, over the %d-byte budget; the shell is downloaded on every web session, so growth here costs every load",
				tc.name, shipped, tc.cap)
		}
	}
}

// Reset and remove-agent discard operator state. The dashboard asks before
// acting (TestControlsDestructiveActionsAskFirst), and this form dispatched
// the same two actions on the one Apply click that every harmless action
// takes, so one stray click discarded the run's controls with no way back.
// Pin the ask, its disarm on editing, and the button restore.
func TestWebControlsDestructiveActionsAskFirst(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`cmd.action === "reset" || cmd.action === "agent-remove"`,
		"confirming.action !== cmd.action",
		"confirming.target !== cmd.target",
		"confirming.value !== cmd.value",
		`apply.textContent = "Click again to confirm"`,
		`apply.classList.add("unsafe")`,
		"press Apply again to confirm, or change the action to cancel",
		"disarmControlConfirm();",
		`apply.textContent = "Apply";`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: the web controls must ask before reset/remove-agent, as the dashboard does", want)
		}
	}
}

// The dashboard's lists and numbers are reader-facing formatting, so they
// follow the browser's locale the way the CLI's lists follow root
// collation: byte-order sorting puts "Zebra" before "apple" and every
// non-Latin name last, a hard-coded en-US groups 1.234.567 as 1,234,567,
// and charAt(0) splits a surrogate pair. Pin the replacements beside the
// one locale-aware call the page already made.
func TestWebAssetsUseLocaleAwareFormatting(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	css, err := webAssets.ReadFile("webassets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		".localeCompare(",
		"new Intl.NumberFormat()",
		"String.fromCodePoint(s.codePointAt(0))",
		".toLocaleUpperCase()",
		".toLocaleLowerCase()",
		// Every reader-facing count groups through fmtCount; the rail,
		// chip, review-count, suggestion-weight, live-tab, and paused-feed
		// tallies each named one below, so a partial conversion that left
		// one ungrouped (1,234 elsewhere, 1234 there) cannot come back.
		"n.textContent = fmtCount(count)",
		"var countText = fmtCount(tally[key]);",
		"setText(liveTabButtons[key].n, countText);",
		"railReviewsEl.textContent = total ? `${fmtCount(on)}/${fmtCount(total)}`",
		"railAgentsEl.textContent = agentRowsState.length",
		"`Showing ${fmtCount(shown)} of ${fmtCount(total)}. `",
		"`weight ${fmtCount(suggestion.weight)}`",
		"`Feed paused (${fmtCount(waiting)} shown lines): Resume feed`",
		// The live title, meter text, waiting line, lane cells, run
		// summary, and elapsed hours are reader-facing counts too: each
		// named below so a partial conversion cannot leave one raw.
		"`${fmtCount(t.done)} of ${fmtCount(t.of)}`",
		"`${fmtCount(t.done)} of ${fmtCount(t.of)} reviews finished, ${fmtCount(t.failed)} failed`",
		"`${fmtCount(t.left)} not started${",
		"`Maximum ${fmtCount(currentCpus)} (CPUs).`",
		"`all ${fmtCount(total)}`",
		"setText(ui.cells[3], fmtCount(lane.done))",
		"setText(ui.cells[4], fmtCount(lane.failed))",
		"setText(ui.cells[5], fmtTokens(tokens))",
		"return fmtCount(rate >= 10 ? Math.round(rate) : Math.max(Math.round(rate * 10) / 10, 0.1));",
		"` ×${fmtCount(rev.runs)}`",
		"` (x${fmtCount(line.repeat)})`",
		// Plural and elapsed fields follow the browser locale too: the
		// counts above group, so the singular/plural pick and the elapsed
		// digits must not stay binary/ASCII beside them.
		"new Intl.PluralRules()",
		`pluralCategory(infoWarnings) === "one"`,
		`pluralCategory(off) === "one"`,
		`pluralCategory(included) === "one"`,
		`pluralCategory(loops) === "one"`,
		`pluralCategory(matched) === "one"`,
		`pluralCategory(t.done) === "one"`,
		"new Intl.NumberFormat(undefined, { minimumIntegerDigits: 2 })",
		"`${fmtCount(h)}:${fmtPad2(m)}:${fmtPad2(sec)}`",
		"`${fmtPad2(m)}:${fmtPad2(sec)}`",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: review names, counts, and sentence starts must use the browser locale", want)
		}
	}
	for _, bad := range []string{
		`toLocaleString("en-US")`,
		".charAt(0).toUpperCase()",
		"String(a.review.name) < String(b.review.name)",
		"n.textContent = String(count)",
		"liveTabButtons[key].n.textContent = String(tally[key])",
		"setText(ui.cells[3], String(lane.done))",
		"setText(ui.cells[4], String(lane.failed))",
		"`${t.done} of ${t.of}`",
		"`${t.left} not started${",
		"`Maximum ${currentCpus} (CPUs).`",
		"`${h}:${p(m)}:${p(sec)}`",
		"tabName.toLowerCase()",
		"infoWarnings === 1 ?",
		"off === 1 ? \"safeguard\"",
		"off === 1 ? \" safeguard is off\"",
		"included === 1 ?",
		"loops === 1 ?",
		"matched === 1 ?",
		"t.done === 1 && !t.of ?",
		"function p(n) {",
	} {
		if strings.Contains(string(js), bad) {
			t.Errorf("app.js still uses %q: byte order, a hard-coded locale, or a split surrogate pair", bad)
		}
	}
	// Direction follows the reading direction, not the left edge: every
	// physical property left in the stylesheet stays on the left under RTL.
	for _, bad := range []string{
		"margin-left:", "margin-right:", "padding-left:", "padding-right:",
		"text-align: left", "text-align: right",
		"border-left:", "border-right:", "border-left-color:", "border-right-color:",
		"left: 2px", "right: 0",
	} {
		if strings.Contains(string(css), bad) {
			t.Errorf("app.css still uses %q: use the logical property so the layout mirrors under RTL", bad)
		}
	}
	for _, want := range []string{"margin-inline-start:", "inset-inline-start:", "text-align: start", "text-align: end", "border-inline-start:"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css lost %q with the logical-property conversion", want)
		}
	}
}

// The browser surface is one squared instrument: marks are still, counts
// and the meter take the reported value at once, and the fallback mark for
// an agent with no vendor logo is the mark.svg blade-and-arrow artwork
// itself, so it carries this product's motif rather than the stock
// overlapping-squares placeholder. A WAAPI pop, shake, fade, roll, or
// spring, or a circle over a rounded rect, is the stock dashboard look
// arriving one effect at a time, and the roll/spring also showed readings
// the run never reported.
func TestWebSurfaceStaysStillAndSquared(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	css, err := webAssets.ReadFile("webassets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		".animate(",
		"requestAnimationFrame(step)",
		"requestAnimationFrame(stepMeter)",
		"scale(1.3)",
		"cubic-bezier(0.34, 1.56, 0.64, 1)",
		`svgEl("circle"`,
		`rx: "2.5"`,
		"flash(ui,",
		"motionOK()",
	} {
		if strings.Contains(string(js), bad) {
			t.Errorf("app.js still uses %q: the web surface stays still and squared", bad)
		}
	}
	for _, bad := range []string{"filter 0.4s", "opacity 0.4s"} {
		if strings.Contains(string(css), bad) {
			t.Errorf("app.css still uses %q: agent marks carry no transition", bad)
		}
	}
	for _, want := range []string{`points: "6,16 22,16 38,50 22,50"`, `d: "M4 60 H100 L93 50 L124 64 L93 78 L100 68 H4 Z"`, `viewBox: "0 0 128 128"`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost the blade-and-arrow fallback mark %q", want)
		}
	}
	for _, bad := range []string{`svgEl("rect"`, `x: "2", y: "2", width: "12", height: "12", rx: "2"`} {
		if strings.Contains(string(js), bad) {
			t.Errorf("app.js still draws the stock overlapping-squares fallback %q; the fallback is the mark's own blade and arrow", bad)
		}
	}
}

// Dry run must not look clickable while the config is loading, the run is
// blocked, or another dry run is in flight: a live button that silently
// discards the click is a dead control beside the gated launch button.
func TestWebDryRunButtonSharesLaunchGating(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"dryRunBtnEl.disabled =",
		"!!text || launchBusy || dryRunBusy",
		"if (!configLoaded || effectiveBlockedText() || dryRunBusy)",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: Dry run must share the launch button's gating", want)
		}
	}
}

// A search (or set chip) that hides every review must name the narrowing
// that did it and offer the way out on the same line: clearing the search
// alone still hides rows the chip holds back, so an empty state that only
// advises is a dead end the reader has to solve by guessing.
func TestWebReviewsEmptyStateOffersRecovery(t *testing.T) {
	html, err := webAssets.ReadFile("webassets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="reviewsClearFilter"`,
		`id="reviewsEmptyText"`,
		`id="liveRerunBtn"`,
		`id="liveReviewEmpty"`,
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html lost %q: the empty state and finished-run recovery live there", want)
		}
	}
	for _, want := range []string{
		"reviewsClearFilterEl.hidden",
		`activeSet = ""`,
		"summaryEl.title = summaryEl.textContent",
		"argvPreviewEl.title = argvPreviewEl.textContent",
		`reviewDetailEl.addEventListener("keydown"`,
		"liveRerunBtnEl.hidden",
		"runAgain()",
		"liveReviewEmptyEl.hidden",
		"No reviews have started yet.",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: recovery, truncation titles, drawer Escape, and rerun must stay wired", want)
		}
	}
	css, err := webAssets.ReadFile("webassets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".detail-close", "inset-block: 0"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css lost %q: the narrow detail drawer must keep its Close reachable", want)
		}
	}
}

// Keyboard and screen-reader users meet the same shell: targets at the
// WCAG 2.5.8 floor, a visible outline on programmatically focused
// headings (2.4.7), a skip link past the header (2.4.1), and unit-bearing
// names for the counts, the progress bar, and the dynamic-clear button
// (4.1.2). A bare "12/48" or "5" is a visual-only count, and a heading
// focused for a section switch with no outline leaves no trace at all.
func TestWebTargetsFocusAndNames(t *testing.T) {
	html, err := webAssets.ReadFile("webassets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`href="#main"`,
		`class="skip-link"`,
		`id="main" tabindex="-1"`,
		`aria-describedby="jobsHint"`,
		`aria-label="Commands to check out the branch and run there"`,
		`id="branchCmdPre"`,
		`id="liveFeedPauseBtn" type="button" class="quiet" aria-pressed="false"`,
		`title="Commands to check out the branch and run there"`,
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html lost %q: skip link, jobs hint association, and branch-command name must stay", want)
		}
	}
	css, err := webAssets.ReadFile("webassets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		".skip-link",
		"min-height: 30px",
		"width: 24px",
		"height: 24px",
		"height: 24px;",
		"min-height: 24px",
		"details > summary",
		"max-width: 480px",
		"prefers-reduced-motion: reduce",
		"animation-iteration-count: 1",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css lost %q: 24px target floor and skip-link styling must stay (SC 2.5.8)", want)
		}
	}
	// A brightened primary fill drops its --bg label below 4.5:1 on hover
	// in the light scheme, so the hover state must not lighten the accent.
	if strings.Contains(string(css), "filter: brightness") {
		t.Error("app.css brightens a filled control on hover, dropping its label below 4.5:1 (SC 1.4.3)")
	}
	if strings.Contains(string(css), "outline: none") {
		t.Error("app.css removes every outline, so keyboard focus is invisible except where :focus-visible happens to apply (SC 2.4.7)")
	}
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"aria-valuetext",
		"reviews finished, ",
		"Show all workers (clearing worker ",
		"of ${fmtCount(agentRowsState.length)} included",
		"of ${fmtCount(total)} selected",
		"reviews`",
		"syncSwitches",
		"confirmCancelEl.focus()",
		"liveFeedPauseBtnEl.setAttribute",
		`livePauseBtnEl.setAttribute("aria-pressed"`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: unit-bearing names for counts and controls must stay (SC 4.1.2)", want)
		}
	}
}

// The selected review was carried by the inset bar and background alone:
// a screen reader heard a row that looked chosen with no chosen state
// (SC 4.1.2, 1.4.1). The summary text was part of the row's pointer
// click area but held no keyboard path in — only the name button
// reached the detail, so a reader tabbing through the summary could
// not open what they read (SC 2.1.1), and its full text lived only in a
// hover title (SC 1.4.13). The summary is now a native button whose
// accessible name carries the full text, and the selection is exposed
// as aria-current on the row and its name button.
func TestWebReviewSelectionAndSummaryAreOperable(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`var summaryEl = mkBtn("r-sum"`,
		"Show details for ${review.name}: ${summaryEl.textContent}",
		`rowEl.setAttribute("aria-current", "true")`,
		`nameEl.setAttribute("aria-current", "true")`,
		"ev.target === nameEl || ev.target === summaryEl",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: the review summary must be a keyboard-operable button naming its full text, and the selected row must expose its state (SC 2.1.1, 4.1.2)", want)
		}
	}
	if strings.Contains(string(js), `summaryEl.setAttribute("role", "button")`) {
		t.Error("app.js re-implements the summary as a span with role=button: use a native button (SC 4.1.2)")
	}
}

// Pause and Resume are live controls like Finish and Stop, which say
// "Finishing…" / "Stopping…" before their POST returns: a pause that said
// nothing until the server replied read as a dead click on a slow round
// trip and invited a second press that resumed the run. A narrowed feed
// that matches nothing must likewise name its narrowing and the way back
// instead of sitting blank under the Feed heading.
// Every Options description is a field accessible description, not
// visual-only help beside it (SC 1.3.1, 3.3.2): the paragraph under each
// label carries its own id and the control names it, so a screen reader
// announces the label with its help rather than the label alone. The
// header Repository field carries a visually-hidden description that its
// error banner joins when an error is shown, and the skip link target
// is focusable so activating it moves focus there (SC 2.4.1).
func TestWebOptionDescriptionsAreProgrammatic(t *testing.T) {
	raw, err := webAssets.ReadFile("webassets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, id := range []string{"suggestOn", "suggestAgent", "timeout", "tokenBudget", "commit", "stacked", "quiet", "yolo", "noSandbox", "sandboxWrite"} {
		if !strings.Contains(html, `id="`+id+`Hint"`) {
			t.Errorf("index.html lost the %s description paragraph: the help beside the field must stay reachable by assistive tech", id)
		}
		if !strings.Contains(html, `aria-describedby="`+id+`Hint"`) {
			t.Errorf("the %s control does not name its description: a visual-only paragraph is help a screen reader never hears", id)
		}
	}
	if !strings.Contains(html, `id="dirInputHint"`) || !strings.Contains(html, `aria-describedby="dirInputHint"`) {
		t.Error("the Repository field lost its programmatic description: the error banner joins it on failure")
	}
	for _, want := range []string{`id="promptStatus" class="hint" role="status" tabindex="-1"`, `id="suggestStatus" class="hint" role="status" tabindex="-1"`, `id="errorText" tabindex="-1"`} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lost %q: a status named as a focus landing must stay focusable (SC 2.4.3)", want)
		}
	}
	for _, th := range []string{"<th scope=\"col\">Include</th>", "<th scope=\"col\" class=\"num\">Tok/s</th>"} {
		if !strings.Contains(html, th) {
			t.Errorf("index.html lost %q: table headers must carry their scope (SC 1.3.1)", th)
		}
	}
	if !strings.Contains(html, `id="main" tabindex="-1"`) {
		t.Error("the skip link target is not focusable: activating it must move keyboard focus into main (SC 2.4.1)")
	}
	if !strings.Contains(html, `id="livePauseBtn" type="button" aria-pressed="false"`) {
		t.Error("the run Pause button carries no initial pressed state: a paused run must announce itself (SC 4.1.2)")
	}
}

func TestWebPauseAndFeedEmptyStateGiveFeedback(t *testing.T) {
	html, err := webAssets.ReadFile("webassets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), `id="liveFeedEmpty"`) {
		t.Error("index.html lost the live feed empty state: a narrowed feed matching nothing must name its way back")
	}
	for _, want := range []string{
		`"Pausing…"`,
		`"Resuming…"`,
		"liveFeedEmptyEl.hidden",
		"No results or errors yet. Show All to see every line.",
		"No lines from this worker yet. Show all workers to see every line.",
		"No agent output this run.",
		"Feed paused (",
		"liveFeedRows",
		"liveFeedMatches",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: pause feedback and the feed empty state must stay wired", want)
		}
	}
	// The feed render must append, not rebuild, and must not yank the
	// scroll position away from a reader who scrolled up to read: a
	// rebuild every 120ms destroys the focused row and strands a screen
	// reader's place (SC 2.4.3, 2.2.2).
	if strings.Contains(string(js), "liveFeedEl.textContent = \"\";\n    var shown") {
		t.Error("app.js rebuilds the whole live feed on every render, destroying focus and reading position (SC 2.4.3)")
	}
}

// The Apply answer compared a revision it had bumped itself, so no answer ever
// matched: the form stayed on "Applying…", refusals never showed, and "copy
// command" copied nothing. The fields of that form also reached the Configure
// form's listener, and each keystroke in them asked the server for a command
// preview.
func TestWebLiveControlsShowTheirAnswer(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "sentRevision") {
		t.Error("app.js compares the Apply answer with a revision the click itself moved on")
	}
	for _, want := range []string{
		"if (menuState !== state) {\n          return;\n        }\n        controlStatus.textContent = `${choice.Label} applied.`;",
		"if (menuState === state) {\n          controlStatus.textContent = err.message;",
		"if (ev.target === dirInputEl || panel.contains(ev.target)) {",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: the live controls must show what the server answered", want)
		}
	}
}

// A split or weighted review is on several workers at once. The first to end
// marked its row passed while the others were still running.
func TestWebReviewStaysRunningUntilItsLastWorkerEnds(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	const want = "var still = agentRunning(ev.review);\n    liveMarkReview(ev.review, still ? \"running\" : ev.status, still || ev.agent).runs += runs;"
	if !strings.Contains(string(js), want) {
		t.Errorf("app.js lost %q", want)
	}
}

// The command is on the page to be copied. Joined with bare spaces, a directory
// or an instruction holding one pasted back as another command.
func TestWebCommandsAreQuotedForTheShell(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), `argv.join(" ")`) {
		t.Error("app.js joins an argv without quoting it")
	}
	for _, want := range []string{
		`return ["gauntlet", ...argv].map(shellQuote).join(" ");`,
		"argvPreviewEl.textContent = commandLine(data.argv);",
		`setText(liveArgvEl, live.argv.length ? commandLine(live.argv) : "");`,
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q", want)
		}
	}
}

// The narrow-screen rule named classes no element has, so a suggestion's reason
// and weight kept their wide-screen columns on a phone.
func TestWebSuggestionClassesMatchTheirRules(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	css, err := webAssets.ReadFile("webassets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range regexp.MustCompile(`\.(suggest\w*-(?:reason|weight|name))\b`).FindAllStringSubmatch(string(css), -1) {
		if !strings.Contains(string(js), `"`+class[1]+`"`) {
			t.Errorf("app.css styles .%s, which app.js never sets", class[1])
		}
	}
}

func TestWebBusyDisableKeepsFocusAndErrorsNameTheirField(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(js)
	for _, want := range []string{
		"function disableKeepingFocus(el, statusEl)",
		"document.activeElement === el",
		"disableKeepingFocus(promptPreviewBtnEl, promptStatusEl)",
		"disableKeepingFocus(suggestPreviewBtnEl, suggestStatusEl)",
		"disableKeepingFocus(reloadConfigEl, errorTextEl)",
		"disableKeepingFocus(apply, controlStatus)",
		`dirInputEl.setAttribute("aria-invalid", "true")`,
		`dirInputEl.setAttribute("aria-describedby", "dirInputHint errorText")`,
		`dirInputEl.removeAttribute("aria-invalid")`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("app.js lost %q: disabling a focused control must move focus to its status line, and a config error must name its field (SC 2.4.3, 3.3.1)", want)
		}
	}
}

// A modal opened over a busy-disabled trigger restores focus to <body> on
// close (SC 2.4.3): the confirm and result dialogs return focus to a live
// run control through closeDialog instead of relying on that restore.
func TestWebDialogsReturnFocusToARunControl(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(js)
	for _, want := range []string{
		"function openDialog(dialog, ret)",
		"openDialog(confirmDialogEl, run.opener)",
		"openDialog(resultPanelEl, opener)",
		`confirmDialogEl.addEventListener("close", returnDialogFocus);`,
		`resultPanelEl.addEventListener("close", returnDialogFocus);`,
		"resultPanelEl.close()",
		"confirmDialogEl.close()",
		"ret.focus()",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("app.js lost %q: a dialog closed over a disabled trigger must return focus to a run control, not the document top (SC 2.4.3)", want)
		}
	}
	html, err := webAssets.ReadFile("webassets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="argvPreview" tabindex="0" role="region" aria-labelledby="argvLabel"`,
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html lost %q: the focusable command preview must be a named region (SC 4.1.2)", want)
		}
	}
}

func TestWebCSRFGuards(t *testing.T) {
	dir := t.TempDir()
	base, token, srv := startWebTestServer(t, dir)
	post := func(contentType, origin string, body string) int {
		req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/runs/argv", strings.NewReader(body))
		req.Header.Set("Cookie", srv.cookieName()+"="+token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	good := `{"state":{"dir":"` + dir + `","once":true,"jobs":1}}`
	if got := post("text/plain", "", good); got != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain POST = %d, want 415", got)
	}
	// A declared non-UTF-8 charset is refused rather than misdecoded:
	// JSON bodies decode as UTF-8 (RFC 8259), so latin-1 bytes under
	// charset=iso-8859-1 would mojibake silently. UTF-8 passes.
	if got := post("application/json; charset=iso-8859-1", base, good); got != http.StatusUnsupportedMediaType {
		t.Fatalf("latin-1 POST = %d, want 415", got)
	}
	if got := post("application/json; charset=UTF-8", base, good); got != http.StatusOK {
		t.Fatalf("utf-8 charset POST = %d, want 200", got)
	}
	if got := post("application/json", "http://127.0.0.1:9", good); got != http.StatusForbidden {
		t.Fatalf("foreign-origin POST = %d, want 403", got)
	}
	if got := post("application/json", base, good); got != http.StatusOK {
		t.Fatalf("same-origin JSON POST = %d, want 200", got)
	}
	// A same-site page on another loopback port: its GET carries the cookie
	// and no Origin, so only Sec-Fetch-Site tells it apart.
	for site, want := range map[string]int{"same-site": http.StatusForbidden, "cross-site": http.StatusForbidden, "same-origin": http.StatusOK} {
		req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/meta", nil)
		req.Header.Set("Cookie", srv.cookieName()+"="+token)
		req.Header.Set("Sec-Fetch-Site", site)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("Sec-Fetch-Site %s GET = %d, want %d", site, resp.StatusCode, want)
		}
	}
}

func TestWebHostAllowsLoopbackAliases(t *testing.T) {
	base, token, _ := startWebTestServer(t, t.TempDir())
	u, _ := url.Parse(base)
	req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/meta", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Host = "127.0.0.2:" + u.Port()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("127.0.0.2 Host = %d, want 200 on a loopback bind", resp.StatusCode)
	}
}

func TestWebStrictStateDecode(t *testing.T) {
	dir := t.TempDir()
	base, token, _ := startWebTestServer(t, dir)

	badWrapped := []byte(`{"state":{"dir":"` + dir + `","jobs":"bad"}}`)
	status, _, _ := webDo(t, http.MethodPost, base+"/api/v1/runs", token, badWrapped)
	if status != http.StatusBadRequest {
		t.Fatalf("type-erroneous wrapped state = %d, want 400 (never a zero-state launch)", status)
	}
	status, _, _ = webDo(t, http.MethodPost, base+"/api/v1/runs", token, []byte(`{}`))
	if status != http.StatusBadRequest {
		t.Fatalf("empty launch state = %d, want 400 (dir required)", status)
	}
	status, _, _ = webDo(t, http.MethodPost, base+"/api/v1/runs/argv", token, []byte(`{"state":{"jobs":"bad"}}`))
	if status != http.StatusBadRequest {
		t.Fatalf("type-erroneous argv state = %d, want 400", status)
	}
}

func TestMaybeOpenBrowser(t *testing.T) {
	called := ""
	saved := openBrowserFunc
	openBrowserFunc = func(url string) error {
		called = url
		return nil
	}
	t.Cleanup(func() { openBrowserFunc = saved })

	var buf strings.Builder
	maybeOpenBrowser(&buf, &options{}, "http://127.0.0.1:1/?open=y", "http://127.0.0.1:1/?token=x")
	if called != "http://127.0.0.1:1/?open=y" {
		t.Fatalf("default should open the browser on the one-time URL, called = %q", called)
	}

	called = ""
	maybeOpenBrowser(&buf, &options{webNoOpen: true}, "http://127.0.0.1:1/", "http://127.0.0.1:1/")
	if called != "" {
		t.Fatalf("--no-open opened %q", called)
	}
	maybeOpenBrowser(&buf, &options{json: true, output: "json"}, "http://127.0.0.1:1/", "http://127.0.0.1:1/")
	if called != "" {
		t.Fatalf("--json opened %q", called)
	}

	openBrowserFunc = func(string) error { return errors.New("boom") }
	buf.Reset()
	maybeOpenBrowser(&buf, &options{}, "http://127.0.0.1:1/?open=y", "http://127.0.0.1:1/?token=x")
	if !strings.Contains(buf.String(), "could not open a browser (boom)") ||
		!strings.Contains(buf.String(), "http://127.0.0.1:1/?token=x") {
		t.Fatalf("failure notice = %q, want the error and the URL", buf.String())
	}
}

// TestOpenBrowserArgvSeparatesTheURL pins that the URL reaches the
// opener as an operand, never a flag: a value beginning with `-` (or
// a future caller passing one) must not be read as an opener option.
// The argv is built by browserArgv so the check needs no real opener.
func TestOpenBrowserArgvSeparatesTheURL(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		bin, args := browserArgv(goos, "http://127.0.0.1:1/?token=x")
		wantBin := "xdg-open"
		if goos == "darwin" {
			wantBin = "open"
		}
		if bin != wantBin || len(args) != 2 || args[0] != "--" || args[1] != "http://127.0.0.1:1/?token=x" {
			t.Fatalf("%s: argv = %q %q, want %q with -- separator", goos, bin, args, wantBin)
		}
	}
	if bin, args := browserArgv("windows", "http://127.0.0.1:1/"); bin != "" || args != nil {
		t.Fatalf("unsupported platform: argv = %q %q, want none", bin, args)
	}
}

func TestOpenBrowserRefusesRelativePATHOpener(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the browser opener is linux/darwin only")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "pwned")
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	script := "#!/bin/sh\nprintf x > " + marker + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	// Relative-only PATH: AbsPATH may fall back to system dirs, which
	// proves only that it does not find the planted entry; the marker
	// decides.
	t.Setenv("PATH", ".")
	_ = openBrowser("http://127.0.0.1/", browserOpenTimeout)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("relative-PATH opener ran (marker err=%v); want it never exec'd", err)
	}
}

// TestOpenBrowserDeadline asserts the browser helper's lifecycle: it
// survives openBrowser's return (the context is owned by the reap
// goroutine, not deferred in the spawner), and its whole process group —
// a grandchild included — dies when the deadline kills it. The helper
// records its pid and its child's in files under dir, so the test reads
// both from disk rather than trusting the launcher's word.
func TestOpenBrowserDeadline(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the browser opener is linux/darwin only")
	}
	binDir := t.TempDir()
	script := `#!/bin/sh
printf '%s' "$$" > "$BROWSER_HELPER_DIR/helper.pid"
sh -c 'printf %s "$$" > "$1/child.pid"; exec sleep 300' x "$BROWSER_HELPER_DIR" &
printf '%s' "$!" > "$BROWSER_HELPER_DIR/helperchild.pid"
exec sleep 300
`
	// Both platform names: openBrowser execs "open" on darwin and
	// "xdg-open" on linux, and imports this tree's PATH first either way.
	for _, name := range []string{"xdg-open", "open"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BROWSER_HELPER_DIR", dir)
	if err := openBrowser("http://127.0.0.1/", 300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	readPID := func(name string) int {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err == nil {
				if pid, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && pid > 0 {
					return pid
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("helper never wrote %s", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	helper := readPID("helper.pid")
	child := readPID("child.pid")
	helperChild := readPID("helperchild.pid")
	alive := func(pid int) bool {
		// Signal 0 also answers for an unreaped zombie, so a dead helper
		// whose Wait has not run yet reads alive; the zombie check is what
		// distinguishes "killed, reap pending" from "still running". The
		// grandchild has no reaper here at all after its parent dies, so
		// init adopts it — on a container whose pid 1 does not reap, it
		// stays a zombie child of init and the state check still reads Z.
		if err := syscall.Kill(pid, 0); err != nil {
			return false
		}
		if runtime.GOOS == "linux" {
			if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
				// Field 3 is the state; comm (field 2) may carry spaces
				// and parens, so read past the last ')'.
				s := string(b)
				if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) && s[i+2] == 'Z' {
					return false
				}
			}
		}
		return true
	}
	t.Cleanup(func() {
		for _, pid := range []int{helper, child, helperChild} {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	// Alive right after the return: a spawner-side cancel (the old defer)
	// kills a process-only child at once, and the group kill would reach
	// the grandchild too.
	if !alive(helper) {
		t.Fatal("browser helper died as soon as openBrowser returned; the deadline context must outlive the spawner")
	}
	if !alive(child) {
		t.Fatal("browser helper's child died as soon as openBrowser returned")
	}
	// Dead once the deadline has passed: Guard's Cancel kills the group, so
	// the grandchild goes with the helper, not orphaned holding the port.
	deadline := time.Now().Add(5 * time.Second)
	for alive(helper) || alive(child) {
		if time.Now().After(deadline) {
			t.Fatalf("browser helper group still alive after the deadline (helper %d alive=%v, child %d alive=%v)",
				helper, alive(helper), child, alive(child))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWebWaitForRunEnd(t *testing.T) {
	srv := &webServer{}
	if !srv.waitForRunEnd(10 * time.Millisecond) {
		t.Fatal("idle server should report no run in flight")
	}
	srv.mu.Lock()
	srv.running = true
	srv.mu.Unlock()
	if srv.waitForRunEnd(20 * time.Millisecond) {
		t.Fatal("busy server reported finished")
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		srv.mu.Lock()
		srv.running = false
		srv.mu.Unlock()
	}()
	srv.mu.Lock()
	srv.running = true
	srv.mu.Unlock()
	if !srv.waitForRunEnd(2 * time.Second) {
		t.Fatal("run ending during the wait was not observed")
	}
	// The budget is an elapsed span, not a wall deadline: a run still in
	// flight when the budget runs out reports unfinished, promptly, and
	// the wait does not hang for a stepped-back clock to catch up.
	srv.mu.Lock()
	srv.running = true
	srv.mu.Unlock()
	start := time.Now()
	if srv.waitForRunEnd(30 * time.Millisecond) {
		t.Fatal("busy server reported finished at budget expiry")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("waitForRunEnd overran its budget: %v", elapsed)
	}
	srv.mu.Lock()
	srv.running = false
	srv.mu.Unlock()
}

func TestWebRunControls(t *testing.T) {
	base, token, _ := startWebTestServer(t, t.TempDir())

	// Nothing running: every control refuses.
	for _, action := range []string{"pause", "resume", "finish", "stop"} {
		status, _, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/current/"+action, token, []byte("{}"))
		if status != http.StatusConflict {
			t.Fatalf("%s with no run = %d, want 409", action, status)
		}
	}

	gate := runner.NewPauseGate()
	finished, stopped := false, false
	webRun.mu.Lock()
	webRun.running = true
	webRun.gate = gate
	webRun.finishFn = func() { finished = true }
	webRun.cancelFn = func() { stopped = true }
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

	status, _, _ := webDo(t, http.MethodGet, base+"/api/v1/runs/current", token, nil)
	if status != http.StatusOK {
		t.Fatalf("current = %d, want 200", status)
	}

	status, _, _ = webDo(t, http.MethodPost, base+"/api/v1/runs/current/pause", token, []byte("{}"))
	if status != http.StatusOK || !gate.Paused() {
		t.Fatalf("pause = %d paused=%v, want 200/true", status, gate.Paused())
	}
	status, _, _ = webDo(t, http.MethodPost, base+"/api/v1/runs/current/resume", token, []byte("{}"))
	if status != http.StatusOK || gate.Paused() {
		t.Fatalf("resume = %d paused=%v, want 200/false", status, gate.Paused())
	}
	status, _, _ = webDo(t, http.MethodPost, base+"/api/v1/runs/current/finish", token, []byte("{}"))
	if status != http.StatusOK || !finished {
		t.Fatalf("finish = %d called=%v, want 200/true", status, finished)
	}
	status, _, _ = webDo(t, http.MethodPost, base+"/api/v1/runs/current/stop", token, []byte("{}"))
	if status != http.StatusOK || !stopped {
		t.Fatalf("stop = %d called=%v, want 200/true", status, stopped)
	}
	// A POST without a JSON content type is refused by the CSRF fence
	// before the handler runs (webDo sends JSON; this one does not).
	req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/runs/current/pause", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain control POST = %d, want 415", resp.StatusCode)
	}
}

func TestWebDashboardControls(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	catalog, _, err := prompt.Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := parseFlags([]string{"--dir=" + dir, "--agents=claude"})
	if err != nil {
		t.Fatal(err)
	}
	bus := runner.NewBus()
	defer bus.Close()
	bin := map[string]string{"claude": os.Args[0], "codex": os.Args[0]}
	reviews := []string{"doc-review", "memory-review"}
	r, err := runner.New(t.Context(), runner.Config{Dir: dir, Set: catalog, Reviews: reviews, Agents: opts.agents, Bin: bin, Jobs: 1, Timeout: opts.timeout}, bus)
	if err != nil {
		t.Fatal(err)
	}
	before := webRun
	webRun = newWebRunState()
	t.Cleanup(func() { webRun = before })
	webRun.running, webRun.runID, webRun.gate = true, "current", runner.NewPauseGate()
	base, token, _ := startWebTestServer(t, dir)
	current := base + "/api/v1/runs/current"
	request := func(method, path string, body []byte, want int) string {
		t.Helper()
		code, env, _ := webDo(t, method, current+path, token, body)
		if code != want {
			t.Fatalf("%s: got %d %s, want %d", path, code, env.Msg, want)
		}
		return string(env.Data)
	}
	request("POST", "/pause", []byte("{}"), 200)
	webRun.attach(dashboardControls{runs: []*dirRun{{dir: dir, set: catalog, reviews: reviews, r: r}}, bin: bin})
	if !r.DispatchPaused() || webRun.gate.Paused() {
		t.Fatal("startup pause did not transfer")
	}
	send := func(id, d, action, target, value string, want int) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"runId": id, "dir": d, "command": runner.ControlCommand{Action: action, Target: target, Value: value}})
		if err != nil {
			t.Fatal(err)
		}
		return request("POST", "/controls", body, want)
	}
	send("previous", dir, "resume", "", "", 409)
	send("current", dir+"-other", "resume", "", "", 409)
	request("POST", "/controls", []byte(`{"unexpected":true}`), 400)
	// A malformed body is a 400 before the run-state checks, as the sibling
	// handlers refuse a missing name/dir: naming nothing must not read as
	// a stale-run conflict.
	request("POST", "/controls", []byte(`{"command":{"action":"resume"}}`), 400)
	request("POST", "/controls", []byte(`{"runId":"current","command":{"action":"resume"}}`), 400)
	request("POST", "/controls", []byte(`{"runId":"current","dir":"`+dir+`","command":{}}`), 400)
	request("POST", "/controls", []byte(`{"runId":"current","dir":"`+dir+`","command":{"action":"resume","bogus":1}}`), 400)
	if !r.DispatchPaused() {
		t.Fatal("stale request resumed scheduling")
	}
	send("current", dir, "resume", "", "", 200)
	// section is required, as name is on the prompt preview: omitting it
	// or mistyping it is a 400, never the Reviews menu under another name.
	request("GET", "/controls", nil, 400)
	request("GET", "/controls?section=Nope", nil, 400)
	if r.DispatchPaused() || !strings.Contains(request("GET", "", nil, 200), `"paused":false`) {
		t.Fatal("toolbar disagrees with scheduler")
	}
	request("GET", "/controls?section=Reviews", nil, 200)
	if command := send("current", dir, "copy-command", "", "", 200); !strings.Contains(command, "--dir") || strings.Contains(command, `\u001b`) {
		t.Fatalf("browser command %q", command)
	}
	for section, action := range map[string]string{"Reviews": "review-split", "Review+sets": "group-pause", "Agents": "agent-add", "Workers": "jobs", "Settings": "finish-loop"} {
		if !strings.Contains(request("GET", "/controls?section="+section, nil, 200), `"Action":"`+action+`"`) {
			t.Errorf("%s missing %s", section, action)
		}
	}
	send("current", dir, "review-pause", "memory-review", "5m", 200)
	if !strings.Contains(request("GET", "/controls?section=Reviews&row=memory-review", nil, 200), "paused") {
		t.Fatal("pause missing from live menu")
	}
	send("current", dir, "agent-add", "", "codex", 200)
	send("current", dir, "agent-remove", "codex", "", 200)
	send("current", dir, "jobs", "", "0", 400)
	webRun.mu.Lock()
	webRun.finishing = true
	webRun.mu.Unlock()
	send("current", dir, "reset", "", "", 409)
	// A well-formed command refused because the run state moved is a state
	// conflict, as the sibling toolbar answers a late pause, never a 400
	// that blames the caller's body: only a malformed command is 400,
	// whatever state the run is in.
	send("current", dir, "jobs", "", "0", 409)
	request("POST", "/controls", []byte(`{"runId":"current","dir":"`+dir+`","command":{"action":"bogus"}}`), 409)
	// The finishing gate above is state-first, as the sibling run
	// handlers answer: while finishing, even a malformed command reads
	// as the state conflict until the gate lifts. Clearing it restores
	// the body class: a bad value is 400, an unknown action is 400, and
	// the finished-run refusal behind them stays 409.
	webRun.mu.Lock()
	webRun.finishing = false
	webRun.mu.Unlock()
	send("current", dir, "jobs", "", "0", 400)
	request("POST", "/controls", []byte(`{"runId":"current","dir":"`+dir+`","command":{"action":"bogus"}}`), 400)
}

// TestWebSuggestPreviewScanErrorIsEnvelopeError pins the suggest-preview
// failure shape: a scan that cannot run is an error the envelope carries
// (a 400, as the sibling build refusal answers), never a 200 whose data
// mixes suggestions with an error string. The page reads data.error on
// the 200 success path only, so a partial scan stays a 200 with that
// field; a scan of a directory that cannot be read fails before any
// suggestion exists and must fail the request.
func TestWebSuggestPreviewScanErrorIsEnvelopeError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	base, token, _ := startWebTestServer(t, t.TempDir())
	body, _ := json.Marshal(map[string]any{"dir": dir})
	status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/config/suggest-preview", token, body)
	if status != http.StatusBadRequest {
		t.Fatalf("suggest preview of a missing dir = %d msg %q, want 400", status, env.Msg)
	}
	if env.Msg == "" || string(env.Data) != "null" {
		t.Fatalf("suggest preview error = code %d msg %q data %s, want the envelope error alone", env.Code, env.Msg, env.Data)
	}
}

// A jobs stepper press at its bound leaves the value where it is, so
// without a line it reads as a dead button beside a live one: the press
// names the bound (1, the CPU count the hint already names) on the footer
// status line, and in stack mode names the owner of the count instead.
func TestWebJobsStepperNamesItsBound(t *testing.T) {
	js, err := webAssets.ReadFile("webassets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"function noteJobsBound(want)",
		`"Jobs is already at 1."`,
		"Jobs is already at ${fmtCount(currentCpus)} (CPUs).",
		"Jobs is off with stacked pull requests: turn those off to change it.",
		"footerStatusEl.textContent",
		"noteJobsBound(want)",
	} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lost %q: a jobs press at its bound must say why on the status line", want)
		}
	}
}
