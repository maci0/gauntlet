// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// freePort returns a loopback port nothing was listening on a moment ago.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

const wantScrape = `# HELP target_info Target metadata
# TYPE target_info gauge
target_info{service_name="gauntlet",service_version="1.2.3"} 1
# HELP gauntlet_tokens_total Tokens agents reported; thinking is part of output.
# TYPE gauntlet_tokens_total counter
gauntlet_tokens_total{gen_ai_agent_name="claude",gauntlet_review="sec-review",gauntlet_token_type="output"} 30
gauntlet_tokens_total{gen_ai_agent_name="claude",gauntlet_review="sec-review",gauntlet_token_type="thinking"} 5
# HELP gauntlet_reviews_total Review attempts finished, by status.
# TYPE gauntlet_reviews_total counter
gauntlet_reviews_total{gen_ai_agent_name="claude",gauntlet_review="sec-review",gauntlet_status="ok"} 1
gauntlet_reviews_total{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",gauntlet_status="fail"} 1
# HELP gauntlet_review_duration_seconds Review attempt wall time.
# TYPE gauntlet_review_duration_seconds histogram
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="0"} 0
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="5"} 0
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="10"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="25"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="50"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="75"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="100"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="250"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="500"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="750"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="1000"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="2500"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="5000"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="7500"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="10000"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="claude",gauntlet_review="sec-review",le="+Inf"} 1
gauntlet_review_duration_seconds_sum{gen_ai_agent_name="claude",gauntlet_review="sec-review"} 7.5
gauntlet_review_duration_seconds_count{gen_ai_agent_name="claude",gauntlet_review="sec-review"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="0"} 0
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="5"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="10"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="25"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="50"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="75"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="100"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="250"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="500"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="750"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="1000"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="2500"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="5000"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="7500"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="10000"} 1
gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview",le="+Inf"} 1
gauntlet_review_duration_seconds_sum{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview"} 5
gauntlet_review_duration_seconds_count{gen_ai_agent_name="co\"dex\\x",gauntlet_review="doc\nreview"} 1
# HELP gauntlet_reviews_in_flight Review attempts running now.
# TYPE gauntlet_reviews_in_flight gauge
gauntlet_reviews_in_flight 1
`

func TestScrapeRendersTheInstruments(t *testing.T) {
	clearEnv(t)
	port := freePort(t)
	t.Setenv(envPromPort, port)
	t.Setenv(envResource, `deployment.environment=c%22i%5C,2x=y`)
	tel, err := FromEnv("1.2.3")
	if err != nil || tel == nil || tel.Tracing() {
		t.Fatalf("FromEnv = %v, %v; want metrics only", tel, err)
	}
	tel.Start(time.Now, func(s string) { t.Errorf("warned: %s", s) })
	defer tel.Close()
	base := "http://127.0.0.1:" + port

	// Before any review: only the target and the in-flight gauge, no invented series.
	if _, body := get(t, base+"/metrics"); strings.Contains(body, "gauntlet_tokens_total") ||
		strings.Contains(body, "gauntlet_reviews_total") || !strings.Contains(body, "gauntlet_reviews_in_flight 0\n") {
		t.Fatalf("idle scrape:\n%s", body)
	}

	sec := runner.Event{Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1}
	with := func(kind runner.Kind, e runner.Event, edit func(*runner.Event)) runner.Event {
		e.Kind = kind
		if edit != nil {
			edit(&e)
		}
		return e
	}
	events := make(chan runner.Event, 8)
	events <- with(runner.EvReviewStart, sec, nil)
	events <- with(runner.EvUsage, sec, func(e *runner.Event) { e.Tokens, e.Thinking = 10, 2 })
	events <- with(runner.EvUsage, sec, func(e *runner.Event) { e.Tokens, e.Thinking = 25, 5 })
	events <- with(runner.EvReviewEnd, sec, func(e *runner.Event) {
		e.Status, e.Tokens, e.Thinking, e.Elapsed = runner.StatusOK, 30, 5, 7.5
	})
	// A review that never launched, on a bucket bound, with names to escape.
	events <- runner.Event{Kind: runner.EvReviewEnd, Review: "doc\nreview", Agent: `co"dex\x`, Status: runner.StatusFail, Elapsed: 5}
	events <- with(runner.EvReviewStart, runner.Event{Dir: "/r", Review: "perf-review", Agent: "claude", Loop: 1}, nil)
	close(events)
	tel.Consume(events)

	resp, body := get(t, base+"/metrics")
	if ct := resp.Header.Get("Content-Type"); ct != promContentType {
		t.Errorf("Content-Type = %q", ct)
	}
	if body != wantScrape {
		t.Errorf("scrape:\n%s\nwant:\n%s", body, wantScrape)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	// HEAD is GET without a body, with GET's length; other verbs are a
	// 405 naming GET, HEAD, as every sibling read route answers.
	headResp, err := http.Head(base + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	headBody, _ := io.ReadAll(headResp.Body)
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || len(headBody) != 0 {
		t.Errorf("HEAD /metrics = %d body %d bytes, want 200 empty", headResp.StatusCode, len(headBody))
	}
	if headResp.ContentLength != int64(len(body)) {
		t.Errorf("HEAD Content-Length = %d, GET body = %d bytes", headResp.ContentLength, len(body))
	}
	postResp, err := http.Post(base+"/metrics", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /metrics = %d, want 405", postResp.StatusCode)
	}
	if allow := postResp.Header.Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("POST /metrics Allow = %q, want GET, HEAD", allow)
	}
	if resp, _ := get(t, base+"/"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET / = %d, want 404", resp.StatusCode)
	}
	if resp, _ := get(t, base+"/metrics/x"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /metrics/x = %d, want 404", resp.StatusCode)
	}
}

func TestPromTokenGate(t *testing.T) {
	clearEnv(t)
	port := freePort(t)
	t.Setenv(envPromPort, port)
	t.Setenv(envPromToken, "s3cret-scrape-token")
	tel, err := FromEnv("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	tel.Start(time.Now, func(s string) { t.Errorf("warned: %s", s) })
	defer tel.Close()
	base := "http://127.0.0.1:" + port + "/metrics"
	for name, hdr := range map[string]string{
		"none":         "",
		"empty":        "Bearer ",
		"wrong":        "Bearer nope",
		"basic-prefix": "Basic s3cret-scrape-token",
	} {
		req, _ := http.NewRequest(http.MethodGet, base, nil)
		if hdr != "" {
			req.Header.Set("Authorization", hdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s scrape = %d, want 401", name, resp.StatusCode)
		}
		if resp.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("%s scrape 401 lacks WWW-Authenticate", name)
		}
	}
	req2, _ := http.NewRequest(http.MethodGet, base, nil)
	req2.Header.Set("Authorization", "Bearer s3cret-scrape-token")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("authorized scrape = %d, want 200", resp2.StatusCode)
	}
}

// A port another process holds is one warning; the run goes on without the
// endpoint and closes cleanly.
func TestTakenPortWarnsAndContinues(t *testing.T) {
	clearEnv(t)
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	port := strconv.Itoa(held.Addr().(*net.TCPAddr).Port)
	t.Setenv(envPromPort, port)
	tel, err := FromEnv("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	var warned []string
	tel.Start(time.Now, func(s string) { warned = append(warned, s) })
	events := make(chan runner.Event, 1)
	events <- runner.Event{Kind: runner.EvReviewEnd, Review: "r", Agent: "a", Status: runner.StatusOK}
	close(events)
	tel.Consume(events)
	if err := tel.Close(); err != nil {
		t.Fatal(err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], port) {
		t.Fatalf("warned = %q, want one line naming port %s", warned, port)
	}
}

// An OTLP endpoint that redirects must not carry the configured
// Authorization header to the redirect target: the target is chosen by
// whoever answered the endpoint, not by the operator who set the header.
func TestPostRefusesRedirectAndKeepsHeaders(t *testing.T) {
	var leaked string
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/v1/metrics", http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	tel := &Telemetry{
		headers: map[string]string{"Authorization": "Bearer s3cret"},
		client:  &http.Client{Timeout: 5 * time.Second, CheckRedirect: refuseRedirect},
	}
	err := tel.post(t.Context(), first.URL+"/v1/metrics", map[string]any{"k": "v"})
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("post err = %v, want a refused redirect", err)
	}
	if leaked != "" {
		t.Fatalf("redirect target received Authorization %q", leaked)
	}
}

// loopbackAuthority is the DNS-rebinding fence in front of /metrics:
// accepting too much lets a rebound page scrape run metadata, refusing
// too much breaks a legitimate same-machine scraper configured with a
// different loopback spelling than the bind. The handler test above pins
// only the two end points (evil.example refused, 127.0.0.1 accepted); a
// regression that compared host strings literally would pass both while
// refusing LOCALHOST, 127.0.0.2 and [::1], and one that dropped the port
// check would pass both while admitting any port on a loopback host.
// Pin the spellings the comments promise: case-insensitive localhost,
// any 127.0.0.0/8 address, bracketed IPv6 loopback, and the no-port
// form only when the listener is on port 80.
func TestLoopbackAuthorityPinsItsSpellings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		authority string
		listen    string
		want      bool
	}{
		{"loopback ip exact", "127.0.0.1:9464", "127.0.0.1:9464", true},
		{"localhost exact", "localhost:9464", "127.0.0.1:9464", true},
		{"localhost upper case", "LOCALHOST:9464", "127.0.0.1:9464", true},
		{"localhost mixed case", "LocalHost:9464", "127.0.0.1:9464", true},
		{"other loopback octet", "127.0.0.2:9464", "127.0.0.1:9464", true},
		{"ipv6 loopback", "[::1]:9464", "127.0.0.1:9464", true},
		{"foreign host same port", "evil.example:9464", "127.0.0.1:9464", false},
		{"loopback wrong port", "127.0.0.1:9465", "127.0.0.1:9464", false},
		{"localhost wrong port", "localhost:80", "127.0.0.1:9464", false},
		{"missing port non-80 listener", "127.0.0.1", "127.0.0.1:9464", false},
		{"missing port on port 80", "127.0.0.1", "127.0.0.1:80", true},
		{"localhost missing port on port 80", "localhost", "127.0.0.1:80", true},
		{"ipv6 missing port on port 80", "[::1]", "127.0.0.1:80", true},
		{"empty authority", "", "127.0.0.1:9464", false},
		{"unbracketed ipv6", "::1:9464", "127.0.0.1:9464", false},
		{"malformed listen addr", "127.0.0.1:9464", "127.0.0.1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := loopbackAuthority(tc.authority, tc.listen); got != tc.want {
				t.Errorf("loopbackAuthority(%q, %q) = %v, want %v", tc.authority, tc.listen, got, tc.want)
			}
		})
	}
}

// A rebinding page reaches the loopback socket with its own name as Host;
// the scrape endpoint refuses any Host that does not name the listener.
func TestScrapeRejectsForeignHost(t *testing.T) {
	clearEnv(t)
	port := freePort(t)
	t.Setenv(envPromPort, port)
	tel, err := FromEnv("1.2.3")
	if err != nil || tel == nil {
		t.Fatalf("FromEnv = %v, %v", tel, err)
	}
	tel.Start(time.Now, func(s string) { t.Errorf("warned: %s", s) })
	defer tel.Close()
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+port+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example:" + port
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Host scrape = %d, want 403", resp.StatusCode)
	}
	if resp2, _ := get(t, "http://127.0.0.1:"+port+"/metrics"); resp2.StatusCode != http.StatusOK {
		t.Fatalf("loopback scrape = %d, want 200", resp2.StatusCode)
	}
}

// textSample is one sample line of the 0.0.4 text format: a name, optional
// quoted labels, a value, and an optional integer timestamp. Anything after
// that, an exemplar included, fails the whole scrape in a real parser.
var textSample = regexp.MustCompile(`^[a-z_]+(\{([a-z_]+="([^"\\]|\\.)*",?)*\})? [0-9.eE+-]+( [0-9]+)?$`)

// Exemplars exist only in OpenMetrics, so a plain scrape of a tracing run must
// stay inside the text format and a negotiated one must be OpenMetrics.
func TestScrapeCarriesExemplarsOnlyInOpenMetrics(t *testing.T) {
	clearEnv(t)
	t.Setenv(envEndpoint, "http://127.0.0.1:1")
	tel, err := FromEnv("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan runner.Event, 1)
	events <- runner.Event{Kind: runner.EvReviewEnd, Review: "sec-review", Agent: "claude", Loop: 1,
		SpanID: "aaaaaaaaaaaaaaaa", Status: runner.StatusOK, Tokens: 30, Elapsed: 7.5, Time: time.Unix(1_700_000_000, 0)}
	close(events)
	tel.Consume(events)
	scrape := func(accept string) (string, string) {
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Accept", accept)
		rec := httptest.NewRecorder()
		tel.serveMetrics(rec, req)
		return rec.Header().Get("Content-Type"), rec.Body.String()
	}

	for _, accept := range []string{"", "*/*", "text/plain;version=0.0.4"} {
		ct, body := scrape(accept)
		if ct != promContentType {
			t.Errorf("Accept %q: Content-Type = %q", accept, ct)
		}
		for line := range strings.Lines(body) {
			line = strings.TrimSuffix(line, "\n")
			if !strings.HasPrefix(line, "# HELP ") && !strings.HasPrefix(line, "# TYPE ") && !textSample.MatchString(line) {
				t.Errorf("Accept %q: not a 0.0.4 line: %s", accept, line)
			}
		}
	}

	ct, body := scrape("application/openmetrics-text;version=1.0.0;q=0.5,text/plain;version=0.0.4;q=0.2")
	if ct != openMetricsContentType {
		t.Errorf("negotiated Content-Type = %q", ct)
	}
	const ex = ` # {trace_id="%s",span_id="aaaaaaaaaaaaaaaa"} %s` + "\n"
	for _, want := range []string{
		"# TYPE gauntlet_tokens counter\n",
		"# TYPE gauntlet_reviews counter\n",
		`gauntlet_token_type="output"} 30` + fmt.Sprintf(ex, tel.traceID, "30"),
		`gauntlet_status="ok"} 1` + fmt.Sprintf(ex, tel.traceID, "1"),
		`le="+Inf"} 1` + fmt.Sprintf(ex, tel.traceID, "7.5"),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("OpenMetrics scrape lacks %q:\n%s", want, body)
		}
	}
	if !strings.HasSuffix(body, "\n# EOF\n") {
		t.Errorf("OpenMetrics scrape does not end in # EOF:\n%s", body)
	}
}
