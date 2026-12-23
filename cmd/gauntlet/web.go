// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/runx"
)

// The web UI (docs/WEB.md): a loopback HTTP server in the composition
// root. It launches runs by re-entering run(argv) — the same path pick
// takes — and serves the Configure screen that builds that argv and the
// Run screen that follows it. History pages remain a later phase.
//
// Security stance, in one paragraph: this server launches agent CLIs that
// edit the tree, so it binds loopback (one concrete IP, never a wildcard)
// behind a per-process bearer token. The printed URL's ?token= exchanges
// once for an HttpOnly cookie; every API route requires cookie or bearer,
// and every route passes a Host-header fence first, so a rebinding site
// cannot reach the API even with a token leaked into a page it controls.

//go:embed webassets
var webAssets embed.FS

// webCookiePrefix, with the port after it, names the cookie. A browser sends one
// host's cookies to every port, so two servers on one name would each sign the
// other's page out.
const webCookiePrefix = "gauntlet-web-"

// webCookiesKept is how many of those cookies a browser holds on to: each server
// takes a free port, so a browser left open would collect one for every start.
const webCookiesKept = 8

// webAssetContents lists the shell assets handleWebRoot serves, by URL path.
var webAssetContents = map[string]string{
	"/app.js":     "app.js",
	"/logos.js":   "logos.js",
	"/app.css":    "app.css",
	"/mark.svg":   "mark.svg",
	"/":           "index.html",
	"/index.html": "index.html",
}

// webContentTypes is webAssetContents' Content-Type per asset name.
var webContentTypes = map[string]string{
	"app.js":     "text/javascript; charset=utf-8",
	"logos.js":   "text/javascript; charset=utf-8",
	"app.css":    "text/css; charset=utf-8",
	"mark.svg":   "image/svg+xml",
	"index.html": "text/html; charset=utf-8",
}

// webFiles holds each shell asset prepared once on first web access (see webFile).
// A name absent here failed to load, and its route answers unavailable as
// the per-request read did.
var webFiles = sync.OnceValue(loadWebFiles)

func loadWebFiles() map[string]webFile {
	sub, err := fs.Sub(webAssets, "webassets")
	if err != nil {
		return nil
	}
	files := make(map[string]webFile, len(webContentTypes))
	for name := range webContentTypes {
		if f, ferr := loadWebFile(sub, name); ferr == nil {
			files[name] = f
		}
	}
	return files
}

type webServer struct {
	token      string
	addr       string // listener authority, host:port as dialed
	port       int
	bindIP     string
	defaultDir string

	// pipeline is held by a dry run from start to end, which an agent
	// suggester makes minutes, and by a launch while it claims its slot: both
	// put agent definitions in the one registry. Taken before mu, so a dry run
	// holds up neither the live run's controls nor the argv preview.
	pipeline sync.Mutex

	// mu guards running (the single-flight launch slot), openNonce, and the
	// Idempotency-Key ledgers for POST /api/v1/runs, POST
	// /api/v1/runs/current/controls and the toolbar controls. The flag parser
	// runs under it too, since it writes its usage errors to stderr.
	mu      sync.Mutex
	running bool
	out     io.Writer

	// openNonce stands in for the token in the one URL handed to the browser
	// opener, whose argv every local user can read. The first request that
	// presents it spends it.
	openNonce string

	// launches deduplicates launches by Idempotency-Key: a retry of a
	// launch whose 202 was lost (proxy, browser retry, double-click)
	// replays the original acceptance instead of starting a second run
	// once the first has finished. Guarded by mu. controls and toolbar
	// are the same ledger for live-control POSTs, whose additive
	// commands (extend, review-once) must not apply twice when a retry
	// loses the first response.
	launches webIdempotencyLedger
	controls webIdempotencyLedger
	toolbar  webIdempotencyLedger

	// logLine, when set, receives one structured line per completed
	// request (see logWebRequest); nil discards. tests set it to capture.
	logLine func(string)

	// now and after are the server clock and timer for handler decisions
	// that a seeded replay must reproduce (the suggest preview's churn
	// window, its shuffle seed derivation, and its launch timeout). Nil
	// means wall time and a real timer, as a web server with no run yet
	// has no run clock to read. Tests pin both; production leaves them
	// nil, which is the same fallback the bus clock uses.
	now   func() time.Time
	after runner.TimerFn
}

// clock is the server clock handle: the injected now, or wall time.
// Nil-safe so a zero webServer (tests, a failed-startup path) reads wall
// time exactly as the handlers did before the seam existed.
func (s *webServer) clock() func() time.Time {
	if s != nil && s.now != nil {
		return s.now
	}
	return time.Now
}

// webTimer is the paired timer for clock: a caller with an injected clock
// but no timer (a test that pinned only stamps) still gets a real timer
// rather than a nil one the suggest launch would dereference.
func (s *webServer) webTimer() runner.TimerFn {
	if s != nil && s.after != nil {
		return s.after
	}
	return nil
}

func cmdWeb(ctx context.Context, out io.Writer, opts *options) int {
	if len(opts.resolvedDirs) > 1 {
		return failExit("usage", fmt.Sprintf("web starts in one directory; --dir matched %d", len(opts.resolvedDirs)))
	}
	// Custom agent definitions are loaded the way a run loads them, so
	// the Configure screen lists the same agents a run would auto-detect.
	if path := agent.CustomFilePath(); path != "" {
		if err := agent.LoadCustomFile(path); err != nil {
			return failExit("failed", fmt.Sprintf("cannot load agent definitions: %v", err))
		}
	}
	token, err := webNewToken()
	if err != nil {
		return failExit("failed", fmt.Sprintf("cannot mint a web token: %v", err))
	}
	listenAddr := net.JoinHostPort(opts.webHost, strconv.Itoa(opts.webPort))
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return failExit("failed", fmt.Sprintf("cannot listen on %s: %v", listenAddr, err))
	}
	tcpAddr, _ := ln.Addr().(*net.TCPAddr)
	port := opts.webPort
	if tcpAddr != nil {
		port = tcpAddr.Port
	}
	dir := "."
	if len(opts.resolvedDirs) > 0 {
		dir = opts.resolvedDirs[0]
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	// In JSON mode stdout carries the one ready line a script reads;
	// request and run logs are status, not data, so they go to stderr
	// where a line-at-a-time consumer never mistakes them for records.
	// Text mode keeps both on stdout, as its URL line already is.
	logW := out
	if opts.wantsJSON() {
		logW = os.Stderr
	}
	nonce, err := webNewToken()
	if err != nil {
		return failExit("failed", fmt.Sprintf("cannot mint a web token: %v", err))
	}
	srv := &webServer{
		token:      token,
		openNonce:  nonce,
		addr:       ln.Addr().String(),
		port:       port,
		bindIP:     opts.webHost,
		defaultDir: dir,
		out:        logW,
		logLine: func(line string) {
			fmt.Fprintln(logW, line)
		},
	}
	httpSrv := &http.Server{
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		// Shutdown waits for handlers and cancels none, and an open page
		// always has one: its event stream. This ends them with the server.
		BaseContext: func(net.Listener) context.Context { return ctx },
		// No WriteTimeout: a dry-run with an agent suggester legitimately
		// runs for minutes inside one handler.
	}
	origin := "http://" + srv.addr
	url := origin + "/?token=" + token
	readyLine := "gauntlet web: " + url
	if opts.wantsJSON() {
		line, _ := json.Marshal(map[string]any{
			"origin":           origin,
			"url":              url,
			"token":            token,
			"protocol_version": webProtocolVersion,
		})
		readyLine = string(line)
	}
	// The ready line is the contract a script waits for: if no one can
	// receive it (a closed pipe), serving on would hold the port with
	// the URL unreachable, so fail the way every other command reports
	// an unwritable stdout.
	if _, err := fmt.Fprintln(out, readyLine); err != nil {
		_ = ln.Close()
		return failExit("failed", fmt.Sprintf("cannot write the web ready line: %v", err))
	}
	maybeOpenBrowser(out, opts, origin+"/?open="+nonce, url)

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.Serve(ln) }()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return exitOK
		}
		return failExit("failed", fmt.Sprintf("web server: %v", err))
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if httpSrv.Shutdown(shutdownCtx) != nil {
			_ = httpSrv.Close()
		}
		<-errCh
		// A launched run is a goroutine in this process; returning here
		// would let main os.Exit mid-unwind (journal flush, log sync,
		// lock cleanup). Give it a bounded window to finish cleanly.
		if !srv.waitForRunEnd(30 * time.Second) {
			return failExit("failed", "web server: the launched run did not finish within 30s of shutdown; it was cut off and its journal may be incomplete")
		}
		return exitOK
	}
}

const webProtocolVersion = 1

// openBrowserFunc is the startup browser opener, a var so tests stub it
// instead of launching a real browser.
var openBrowserFunc = openBrowser

// webShouldOpenBrowser: opening is the default desktop behavior (kimi web
// and dsh web both open), suppressed by --no-open or by --json, whose
// ready line is for machine consumers that must not spawn a browser.
func webShouldOpenBrowser(o *options) bool {
	return !o.webNoOpen && !o.json && !o.wantsJSON()
}

// maybeOpenBrowser opens the one-time openURL. The token URL is only printed.
func maybeOpenBrowser(out io.Writer, o *options, openURL, url string) {
	if !webShouldOpenBrowser(o) {
		return
	}
	if err := openBrowserFunc(openURL); err != nil {
		fmt.Fprintf(out, "gauntlet web: could not open a browser (%v); open this URL yourself: %s\n", err, url)
	}
}

// browserOpenTimeout bounds one xdg-open/open helper. It is the same 5s the
// ACP capability probes allow a `--help` exec, which is the same kind of
// fire-and-forget launcher; without it a helper that waits for a browser
// handshake holds a child and the Wait goroutine below forever. Tests write
// it through setBrowserOpenTimeout: openBrowser runs on the launch goroutine
// while a test may still be holding the old value, so a plain write races
// that read.
var browserOpenTimeout = 5 * time.Second

var browserOpenTimeoutMu sync.RWMutex

func getBrowserOpenTimeout() time.Duration {
	browserOpenTimeoutMu.RLock()
	defer browserOpenTimeoutMu.RUnlock()
	return browserOpenTimeout
}

func setBrowserOpenTimeout(d time.Duration) {
	browserOpenTimeoutMu.Lock()
	defer browserOpenTimeoutMu.Unlock()
	browserOpenTimeout = d
}

// openBrowser asks the desktop to open url with the default browser.
// Argv exec only, no shell; best-effort — the caller reports failure and
// the server keeps serving. The URL is separated with `--` so a value
// beginning with `-` cannot be read as an opener flag by either tool.
// The opener is resolved through runx.LookPath (absolute PATH entries
// only) before exec, never by exec's ambient-PATH lookup: a reviewed
// tree's environment must not plant an `open`/`xdg-open` that runs
// unsandboxed at web startup, the same rule every agent launch follows.
func openBrowser(url string) error {
	bin, args := browserArgv(runtime.GOOS, url)
	if bin == "" {
		return fmt.Errorf("unsupported platform %s", runtime.GOOS)
	}
	resolved := runx.LookPath(bin)
	if resolved == "" {
		return fmt.Errorf("%s not found on PATH", bin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), getBrowserOpenTimeout())
	cmd := exec.CommandContext(ctx, resolved, args...)
	cmd.Env = runx.AbsPATHEnv()
	runx.Guard(cmd, runx.WaitGrace)
	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}
	// Wait reaps the helper; its exit status is the browser opener's own
	// verdict and the caller already told the operator to open the URL
	// by hand if Start failed, so a late failure here has no path back.
	// The goroutine owns the cancel: the deadline kills the whole group
	// (Guard's Cancel, not exec's process-only kill), and only then is the
	// context released. A defer here fired on return, cancelling the
	// context the helper still ran under.
	go func() {
		defer cancel()
		defer runx.KillGroup(cmd, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	return nil
}

// browserArgv builds the opener argv for goos, or an empty bin on a
// platform with no opener. Split from openBrowser so tests pin the
// `--` separator without launching a real browser.
func browserArgv(goos, url string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{"--", url}
	case "linux":
		return "xdg-open", []string{"--", url}
	default:
		return "", nil
	}
}

func webNewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *webServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/meta", s.api(s.handleWebMeta))
	mux.HandleFunc("/api/v1/config", s.api(s.handleWebConfig))
	mux.HandleFunc("/api/v1/config/prompt", s.api(s.handleWebPromptPreview))
	mux.HandleFunc("/api/v1/config/suggest-preview", s.api(s.handleWebSuggestPreview))
	mux.HandleFunc("/api/v1/runs/argv", s.api(s.handleWebArgv))
	mux.HandleFunc("/api/v1/runs/dry-run", s.api(s.handleWebDryRun))
	mux.HandleFunc("/api/v1/runs", s.api(s.handleWebLaunch))
	mux.HandleFunc("/api/v1/runs/current", s.api(s.handleWebCurrent))
	mux.HandleFunc("/api/v1/runs/current/controls", s.api(s.handleWebControls))
	mux.HandleFunc("/api/v1/runs/current/events", s.api(s.handleWebCurrentEvents))
	mux.HandleFunc("/api/v1/runs/current/pause", s.api(s.handleWebRunControl("pause")))
	mux.HandleFunc("/api/v1/runs/current/resume", s.api(s.handleWebRunControl("resume")))
	mux.HandleFunc("/api/v1/runs/current/finish", s.api(s.handleWebRunControl("finish")))
	mux.HandleFunc("/api/v1/runs/current/stop", s.api(s.handleWebRunControl("stop")))
	// The catch-all is fenced like the API: an unregistered path must not
	// answer 404 ahead of the host and auth checks, or an unauthenticated
	// caller can probe which API paths exist. Only the exchange (?token= or
	// ?open= on the document) and the assets it unlocks pass through
	// handleWebRoot. The pattern is the API prefix's parent so /api/v1 and
	// every /api/v1/<unknown> land here rather than on a bare mux 404.
	mux.HandleFunc("/api/", s.api(s.handleWebNotFound))
	mux.HandleFunc("/", s.handleWebRoot)
	return s.logWebRequest(mux)
}

// webStatusWriter captures the status writeWebJSON/writeWebError/ServeContent
// chose, so the access line names the outcome the client saw. The default
// is 200: a handler that never calls WriteHeader still answered 200.
type webStatusWriter struct {
	http.ResponseWriter
	status int
	head   bool
}

func (w *webStatusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *webStatusWriter) headRequest() bool { return w.head }

// Flush forwards to the wrapped writer: the events stream asserts
// http.Flusher on the writer it is handed, and through routes() that
// writer is this wrapper, so without Flush (and Unwrap, for
// http.ResponseController) every SSE connect answers 500. A writer that
// cannot flush is a no-op here, as the stream's own assert reports
// unsupported before it ever flushes through a real connection.
func (w *webStatusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the wrapped writer so http.ResponseController still
// reaches the real connection's optional interfaces.
func (w *webStatusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logWebRequest is the one observability hook on the web path: the run
// path already journals every event and exports spans/metrics, but a
// request that fails before a run starts (host fence, auth, a 400 from
// config building) left no line anywhere, so "did it succeed, which route
// failed" was unanswerable from the server's own output. One line per
// completed request, to s.out: method, route pattern (never the raw
// path, which would carry ?token=), status, whole milliseconds. Query
// strings and headers are never logged. Traceparent in is echoed
// nowhere: this process starts its own run trace, and no span covers
// the web hop, so an id here would correlate to nothing.
func (s *webServer) logWebRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &webStatusWriter{ResponseWriter: w, head: r.Method == http.MethodHead}
		next.ServeHTTP(sw, r)
		if s.out == nil || s.logLine == nil {
			return
		}
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		// Pattern is the matched route ("GET /api/v1/meta"); empty on a
		// 404 the mux answered itself. The verb is logged separately, so
		// strip it to keep one line saying both.
		pattern := r.Pattern
		if _, p, ok := strings.Cut(pattern, " "); ok {
			pattern = p
		}
		if pattern == "" {
			pattern = "unmatched"
		}
		s.logLine(fmt.Sprintf("gauntlet web: %s %s %d %dms", r.Method, pattern, status, time.Since(start).Milliseconds()))
	})
}

// api fences an API handler: Host header first (a rebinding page fails
// here even before auth), then cookie-or-bearer auth, then — for
// state-changing methods — a cross-site request check. Any other loopback
// port is same-site with this origin (site ignores ports), so a page on
// some other local server could otherwise POST here with the cookie
// attached and no preflight. Requiring a JSON content type (which the UI
// sends, and a no-cors simple request cannot forge cross-origin) plus a
// same-host Origin when one is sent closes that; bearer-only API clients
// are unaffected in practice because they send JSON bodies too.
func (s *webServer) api(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowedHost(r.Host) {
			writeWebError(w, http.StatusForbidden, "host not allowed")
			return
		}
		if !s.authorized(r) {
			// RFC 9110 requires a challenge on 401; the API's non-cookie
			// scheme is the bearer token the printed URL's token equals.
			w.Header().Set("WWW-Authenticate", `Bearer realm="gauntlet web"`)
			writeWebError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		// A page on another loopback port is same-site, so even its GETs
		// carry the cookie and could aim git and prompt discovery at any
		// directory. Browsers label such fetches; non-browser clients send
		// no Sec-Fetch-Site and are unaffected.
		if webCrossSiteRefused(w, r) {
			return
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			mediaType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if !strings.EqualFold(mediaType, "application/json") {
				writeWebError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
				return
			}
			// JSON bodies are decoded as UTF-8 below (RFC 8259 §8.1).
			// A charset naming another encoding is an explicit statement
			// this server will not honor: latin-1 bytes would otherwise
			// mojibake silently through the decoder (caf\xe9 -> caf�,
			// a directory the operator never named). Refuse rather
			// than misread. An absent charset means UTF-8 by default.
			if charset, ok := params["charset"]; ok && !strings.EqualFold(charset, "utf-8") {
				writeWebError(w, http.StatusUnsupportedMediaType, "content type must be application/json; charset=utf-8")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || !s.allowedHost(u.Host) {
					writeWebError(w, http.StatusForbidden, "origin not allowed")
					return
				}
			}
		}
		h(w, r)
	}
}

// allowedHost is the DNS-rebinding fence: the authority must name this
// listener. The bind is loopback-only (enforced at parse), so any
// loopback spelling — 127.0.0.1, 127.0.0.2, ::1, localhost — reaches a
// loopback bind; a specific bound address would compare equal instead.
// A missing port is accepted only on port 80, where browsers omit it.
func (s *webServer) allowedHost(authority string) bool {
	host, portStr, err := net.SplitHostPort(authority)
	if err != nil {
		if s.port != 80 {
			return false
		}
		host, portStr = strings.Trim(authority, "[]"), "80"
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port != s.port {
		return false
	}
	bound := net.ParseIP(s.bindIP)
	loopbackBind := bound != nil && bound.IsLoopback()
	if strings.EqualFold(host, "localhost") {
		return loopbackBind
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if loopbackBind {
		return ip.IsLoopback()
	}
	return bound != nil && ip.Equal(bound)
}

// waitForRunEnd reports whether no launch is in flight, waiting up to
// timeout for one to finish. The budget is measured elapsed (the monotonic
// reading time.Now carries), never a wall-clock deadline: a clock stepped
// back during the shutdown wait would otherwise extend the 30s grace
// without bound, and a step forward would cut a finishing run off at once.
func (s *webServer) waitForRunEnd(timeout time.Duration) bool {
	start := time.Now()
	for {
		s.mu.Lock()
		running := s.running
		s.mu.Unlock()
		if !running {
			return true
		}
		if time.Since(start) >= timeout {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (s *webServer) cookieName() string { return webCookiePrefix + strconv.Itoa(s.port) }

// spendOpenNonce reports whether r presents the nonce the opener was given, and
// retires it. A HEAD is a probe of the URL, not the browser.
func (s *webServer) spendOpenNonce(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method != http.MethodGet || !webTokenEqual(r.URL.Query().Get("open"), s.openNonce) {
		return false
	}
	s.openNonce = ""
	return true
}

// signIn sets the operator cookie and drops the oldest ones other servers left,
// which a browser lists first.
func (s *webServer) signIn(w http.ResponseWriter, r *http.Request) {
	cookie := http.Cookie{Name: s.cookieName(), Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode}
	http.SetCookie(w, &cookie)
	others := slices.DeleteFunc(r.Cookies(), func(c *http.Cookie) bool {
		return !strings.HasPrefix(c.Name, webCookiePrefix) || c.Name == cookie.Name
	})
	for _, old := range others[:max(len(others)-(webCookiesKept-1), 0)] {
		cookie.Name, cookie.Value, cookie.MaxAge = old.Name, "", -1
		http.SetCookie(w, &cookie)
	}
}

func (s *webServer) authorized(r *http.Request) bool {
	// An empty configured token authorizes nothing: ConstantTimeCompare
	// reports two empty values equal, so a zero-value server (a failed
	// startup path, a future constructor that forgets to mint) would
	// otherwise accept an empty cookie as operator equivalence.
	if s.token == "" {
		return false
	}
	if c, err := r.Cookie(s.cookieName()); err == nil && webTokenEqual(c.Value, s.token) {
		return true
	}
	auth := r.Header.Get("Authorization")
	if after, ok := strings.CutPrefix(auth, "Bearer "); ok && after != "" {
		return webTokenEqual(after, s.token)
	}
	return false
}

func webTokenEqual(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// handleWebNotFound answers an unregistered /api/ path. routes() wraps
// it in api(), so the host fence, auth, and cross-site checks run first:
// a caller without the token gets 401 for a path that does not exist
// exactly as for one that does, and only an authenticated caller learns
// it is missing.
func (s *webServer) handleWebNotFound(w http.ResponseWriter, r *http.Request) {
	writeWebError(w, http.StatusNotFound, "not found")
}

func (s *webServer) handleWebRoot(w http.ResponseWriter, r *http.Request) {
	if !s.allowedHost(r.Host) {
		writeWebError(w, http.StatusForbidden, "host not allowed")
		return
	}
	// The shell is read-only, as every API handler is: a POST to an asset
	// is a 405 naming GET, not the asset served under the wrong verb.
	if !webGetOnly(w, r) {
		return
	}
	// Assets sit behind the same fence as the API: the exchange below (a
	// ?token= or ?open= on the document) and a cookie or bearer already in
	// hand are the only doors.
	q := r.URL.Query()
	exchange := (r.URL.Path == "/" || r.URL.Path == "/index.html") && (q.Get("token") != "" || q.Get("open") != "")
	if !exchange && !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="gauntlet web"`)
		writeWebError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	// A page on another loopback port is same-site and its fetches carry the
	// cookie, so refuse a labelled cross-site fetch here too, as api() does. It
	// also keeps a page that got hold of a URL from trading it for the cookie.
	// Following the printed URL is same-origin, none, or unlabelled.
	if webCrossSiteRefused(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
	name, known := webAssetContents[r.URL.Path]
	if !known {
		writeWebError(w, http.StatusNotFound, "not found")
		return
	}
	if exchange {
		// A signed-in browser that comes back with a spent opener URL is let in.
		if !webTokenEqual(q.Get("token"), s.token) && !s.spendOpenNonce(r) && (q.Get("open") == "" || !s.authorized(r)) {
			writeWebError(w, http.StatusForbidden, "invalid token")
			return
		}
		s.signIn(w, r)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	f, ok := webFiles()[name]
	if !ok {
		writeWebError(w, http.StatusInternalServerError, "web assets unavailable")
		return
	}
	serveWebFile(w, r, f, name, webContentTypes[name])
}

// webGzipMinBytes is the floor below which gzip overhead and CPU buy
// nothing. It sits below the smallest shipped asset: mark.svg is 700
// bytes identity against 356 gzipped at BestCompression, a halving on
// the favicon/brand every session requests, so the old 1024 floor
// serving it as identity spent more wire bytes than compressing it
// costs. webGzipped still keeps a body only when gzip shrinks it, so
// a small incompressible asset under the floor serves identity.
const webGzipMinBytes = 512

// webGzipped returns the BestCompression bytes for one embedded asset,
// computed once per asset inside loadWebFiles (webFiles = sync.OnceValue).
// The assets change only with the binary, so the compressed form is as fixed
// as the identity bytes: recompressing per request spent a measured 8.4 ms
// for app.js (21,256 gzipped after the comment strip, 29,901 before it)
// before the first byte could go out, on every load and every reload. A nil
// result means compression failed or did not shrink the body, so the
// caller serves identity.
func webGzipped(b []byte) []byte {
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil
	}
	if _, err := gz.Write(b); err != nil || gz.Close() != nil || buf.Len() >= len(b) {
		return nil
	}
	return buf.Bytes()
}

// webAcceptsGzip reports whether Accept-Encoding admits gzip: by name, or by *
// where gzip is not named, and with a weight above zero (RFC 9110 §12.5.3). The
// shell is the only response this gates; the JSON API and the SSE stream are
// left uncompressed (streaming responses must not buffer for compression, and
// loopback JSON is costlier to compress than to send).
func webAcceptsGzip(r *http.Request) bool {
	accepts := false
	for part := range strings.SplitSeq(strings.ToLower(r.Header.Get("Accept-Encoding")), ",") {
		coding, params, _ := strings.Cut(part, ";")
		coding = strings.TrimSpace(coding)
		if coding != "gzip" && coding != "*" {
			continue
		}
		weight, weighted := strings.CutPrefix(strings.TrimSpace(params), "q=")
		q, err := strconv.ParseFloat(weight, 64)
		accepts = !weighted || err != nil || q > 0
		if coding == "gzip" {
			break
		}
	}
	return accepts
}

// webFile is one embedded shell asset, prepared once: identity bytes, their
// ETag, and the BestCompression gzip body. The assets change only with the
// binary, so preparing them per request paid a SHA-256 and a gzip pass over
// every byte on every load for a result that cannot differ; the gzip body is
// kept only when it is smaller, as before, and nil otherwise.
type webFile struct {
	identity []byte
	etag     string
	gzipped  []byte // nil when gzip does not shrink the asset
}

// loadWebFile reads one asset and precomputes its ETag and gzip body.
func loadWebFile(sub fs.FS, name string) (webFile, error) {
	b, err := fs.ReadFile(sub, name)
	if err != nil {
		return webFile{}, err
	}
	b = webStripComments(name, b)
	sum := sha256.Sum256(b)
	f := webFile{identity: b, etag: `"` + hex.EncodeToString(sum[:16]) + `"`}
	if len(b) >= webGzipMinBytes {
		f.gzipped = webGzipped(b)
	}
	return f, nil
}

// webStripComments drops comments from the text shell assets before they
// are hashed, gzipped, and served: the embedded source stays readable and
// lint-checked in the tree, but a comment is bytes on the wire that no
// browser executes. Measured at BestCompression: app.js 29,901 -> 21,256
// gzipped (111,282 -> 92,885 raw), logos.js 5,328 -> 4,392, app.css 6,406
// -> 5,096, so every web session downloads roughly 10 KB less gzipped
// shell. The stdlib-only constraint in docs/WEB.md rules out a bundler,
// so this is a small scanner, not a minifier: it removes comments only,
// never whitespace or identifiers, and strings, template literals, and
// regex literals pass through byte-identical. A biome-ignore directive
// stays (the shipped CSS is not linted, but keeping it costs nine bytes
// and preserves the suppression if the file is ever linted as served).
// HTML comments go too, biome-ignore ones included: the served document
// is never linted, and the directives annotate source lines the browser
// does not need. SVG and any other asset ship as embedded.
func webStripComments(name string, b []byte) []byte {
	var out []byte
	switch name {
	case "app.js", "logos.js":
		out = stripJSComments(b)
	case "app.css":
		out = stripCSSComments(b)
	case "index.html":
		out = stripHTMLComments(b)
	}
	if len(out) == 0 {
		return b
	}
	return out
}

// stripJSComments removes // and block comments from JavaScript source.
// It tracks quoted strings, template literals (whose ${} expressions are
// copied verbatim, comments inside them included: keeping a comment is
// safe, dropping code is not), and regex literals, so a comment marker
// inside any of them is never mistaken for a comment. A '/' opens a regex
// when the previous significant byte cannot end an expression, the usual
// heuristic; a misread there keeps bytes (a regex scanned as division
// still copies its slashes) rather than deleting code, because comment
// openers are only recognised outside those spans. Newlines inside a
// removed block comment are kept, and one space replaces the comment, so
// line structure and token separation survive.
func stripJSComments(src []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(src))
	prev := byte(0)
	i := 0
	for i < len(src) {
		c := src[i]
		var next byte
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch {
		case c == '/' && next == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		case c == '/' && next == '*':
			end, closed := scanBlockComment(src, i)
			if !closed {
				// Unterminated: copy the rest verbatim rather than guess.
				out.Write(src[i:])
				return out.Bytes()
			}
			writeNewlinesAndSpace(&out, src[i:end])
			i = end
			continue
		case c == '"' || c == '\'':
			i = copyJSQuoted(&out, src, i, c)
			prev = c
			continue
		case c == '`':
			i = copyJSTemplate(&out, src, i)
			prev = '`'
			continue
		case c == '/' && webRegexCanStart(prev):
			i = copyJSRegex(&out, src, i)
			prev = '/'
			continue
		}
		out.WriteByte(c)
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			prev = c
		}
		i++
	}
	return out.Bytes()
}

func webRegexCanStart(prev byte) bool {
	switch prev {
	case 0, '(', ',', '=', ':', '[', '!', '&', '|', '?', '{', ';', '+', '-', '*', '%', '<', '>', '^', '~':
		return true
	}
	return false
}

func copyJSQuoted(out *bytes.Buffer, src []byte, i int, q byte) int {
	out.WriteByte(src[i])
	i++
	for i < len(src) {
		ch := src[i]
		out.WriteByte(ch)
		i++
		if ch == '\\' && i < len(src) {
			out.WriteByte(src[i])
			i++
			continue
		}
		if ch == q {
			break
		}
	}
	return i
}

func copyJSTemplate(out *bytes.Buffer, src []byte, i int) int {
	out.WriteByte(src[i])
	i++
	depth := 0
	for i < len(src) {
		ch := src[i]
		if depth == 0 && ch == '\\' {
			out.WriteByte(ch)
			i++
			if i < len(src) {
				out.WriteByte(src[i])
				i++
			}
			continue
		}
		if depth == 0 && ch == '$' && i+1 < len(src) && src[i+1] == '{' {
			depth++
			out.WriteString("${")
			i += 2
			continue
		}
		if depth > 0 && ch == '{' {
			depth++
		}
		if ch == '}' && depth > 0 {
			depth--
			out.WriteByte(ch)
			i++
			continue
		}
		out.WriteByte(ch)
		i++
		if depth == 0 && ch == '`' {
			break
		}
	}
	return i
}

func copyJSRegex(out *bytes.Buffer, src []byte, i int) int {
	out.WriteByte(src[i])
	i++
	inClass := false
	for i < len(src) {
		ch := src[i]
		out.WriteByte(ch)
		i++
		if ch == '\\' && i < len(src) {
			out.WriteByte(src[i])
			i++
			continue
		}
		switch ch {
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				goto flags
			}
		case '\n':
			return i
		}
	}
flags:
	for i < len(src) && src[i] >= 'a' && src[i] <= 'z' {
		out.WriteByte(src[i])
		i++
	}
	return i
}

func scanBlockComment(src []byte, start int) (int, bool) {
	j := start + 2
	for j+1 < len(src) && (src[j] != '*' || src[j+1] != '/') {
		j++
	}
	if j+1 >= len(src) {
		return len(src), false
	}
	return j + 2, true
}

func writeNewlinesAndSpace(out *bytes.Buffer, seg []byte) {
	for _, ch := range seg {
		if ch == '\n' {
			out.WriteByte('\n')
		}
	}
	out.WriteByte(' ')
}

// stripCSSComments removes block comments from CSS, keeping biome-ignore
// directives (the one suppression the shipped file's lint would need).
// Quoted strings pass through byte-identical, so a comment opener inside
// one is never mistaken for a comment.
func stripCSSComments(src []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(src))
	i := 0
	for i < len(src) {
		if src[i] == '/' && i+1 < len(src) && src[i+1] == '*' {
			end, closed := scanBlockComment(src, i)
			if !closed {
				out.Write(src[i:])
				return out.Bytes()
			}
			seg := src[i:end]
			if bytes.Contains(seg, []byte("biome-ignore")) {
				out.Write(seg)
			} else {
				writeNewlinesAndSpace(&out, seg)
			}
			i = end
			continue
		}
		if src[i] == '"' || src[i] == '\'' {
			i = copyJSQuoted(&out, src, i, src[i])
			continue
		}
		out.WriteByte(src[i])
		i++
	}
	return out.Bytes()
}

// stripHTMLComments removes HTML comments. The shell carries no script
// text that could hold a comment opener, and its one attribute-shaped
// false friend (a URL is not an HTML comment) cannot occur: the document
// has no comment opener in attribute values. An unterminated comment
// copies the rest verbatim.
func stripHTMLComments(src []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(src))
	s := src
	for {
		i := bytes.Index(s, []byte("<!--"))
		if i < 0 {
			out.Write(s)
			break
		}
		j := bytes.Index(s[i+4:], []byte("-->"))
		if j < 0 {
			out.Write(s)
			break
		}
		out.Write(s[:i])
		s = s[i+4+j+3:]
	}
	return out.Bytes()
}

func serveWebFile(w http.ResponseWriter, r *http.Request, f webFile, name, contentType string) {
	w.Header().Set("Content-Type", contentType)
	// The shell and its assets change only with the binary, so a content
	// hash is a validator that never goes stale: no-store would make every
	// reload re-send and re-parse them, while a long max-age could serve a
	// previous build's bytes.
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", f.etag)
	w.Header().Set("Vary", "Accept-Encoding")
	if f.gzipped != nil && webAcceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.gzipped))
		return
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.identity))
}

type webEnvelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

func marshalWebEnvelope(code int, msg string, data any) ([]byte, error) {
	return json.Marshal(webEnvelope{Code: code, Msg: msg, Data: data})
}

func marshalWebSuccess(data any) ([]byte, error) {
	b, err := marshalWebEnvelope(0, "success", data)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func writeWebJSON(w http.ResponseWriter, status int, data any) {
	writeWebEnvelope(w, status, 0, "success", data)
}

func writeWebError(w http.ResponseWriter, status int, msg string) {
	writeWebEnvelope(w, status, status, msg, nil)
}

func writeWebJSONHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeWebEnvelope(w http.ResponseWriter, status, code int, msg string, data any) {
	writeWebJSONHeaders(w)
	body, err := marshalWebEnvelope(code, msg, data)
	if err != nil {
		body, _ = marshalWebEnvelope(http.StatusInternalServerError, "response encoding failed", nil)
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)+1))
	w.WriteHeader(status)
	// HEAD carries GET's headers and no body (RFC 9110 §9.3.2); the Go
	// server drops a GET handler's body on HEAD itself, but writing it
	// would spend the bytes the caller asked not to receive.
	if !webIsHead(w) {
		_, _ = w.Write(append(body, '\n'))
	}
}

// webIsHead reports whether the request being answered is a HEAD, read
// off the writer the access logger wrapped: the status writer carries
// the request, so the JSON writers need no signature change. A writer
// without one (a test recorder) answers as GET, body included.
func webIsHead(w http.ResponseWriter) bool {
	type headReporter interface{ headRequest() bool }
	if h, ok := w.(headReporter); ok {
		return h.headRequest()
	}
	return false
}

// writeWebMethodNotAllowed answers a route with the methods it serves.
// RFC 9110 requires Allow on every 405, so a caller learns the verb from
// the response instead of guessing or parsing prose.
func writeWebMethodNotAllowed(w http.ResponseWriter, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	writeWebError(w, http.StatusMethodNotAllowed, "method not allowed")
}

// webGetOnly refuses every verb but GET and HEAD, the pair every read
// route serves: HEAD is GET without a body (RFC 9110 §9.3.2), so a
// health probe or a link checker naming it is answered by the same
// handler instead of a 405 the shell's assets (which serve both) never
// send. The Allow header names the pair, as handleWebRoot's does.
func webGetOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeWebMethodNotAllowed(w, http.MethodGet, http.MethodHead)
		return false
	}
	return true
}

func webPostOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeWebMethodNotAllowed(w, http.MethodPost)
		return false
	}
	return true
}

func webCrossSiteRefused(w http.ResponseWriter, r *http.Request) bool {
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		writeWebError(w, http.StatusForbidden, "cross-site request refused")
		return true
	}
	return false
}

func (s *webServer) handleWebMeta(w http.ResponseWriter, r *http.Request) {
	if !webGetOnly(w, r) {
		return
	}
	// Every implemented route family is advertised (docs/WEB.md, "API"):
	// live_run is /runs/current and its event stream, run_control the
	// pause/resume/finish/stop routes. Phase 3 stays unadvertised.
	writeWebJSON(w, http.StatusOK, map[string]any{
		"version":          version,
		"protocol_version": webProtocolVersion,
		"dir":              s.defaultDir,
		"capabilities":     []string{"configure", "launch", "dry_run", "prompt_preview", "suggest_preview", "live_run", "run_control", "live_controls"},
	})
}
