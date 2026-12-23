// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

const (
	inboundTrace  = "4bf92f3577b34da6a3ce929d0e0e4736"
	inboundParent = "00f067aa0ba902b7"
	inbound       = "00-" + inboundTrace + "-" + inboundParent + "-01"
)

// clearEnv unsets every OTel and trace-context variable for the test.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "OTEL_") || name == envTraceparent || name == envTracestate {
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
}

func TestFromEnv(t *testing.T) {
	cases := []struct {
		name   string
		env    map[string]string
		off    bool
		errHas string // substring the error must carry
		errNot string // substring the error must not carry
		does   string // "serve", "metrics", "traces" active, comma-joined
	}{
		{name: "no endpoint, metrics none is off", env: map[string]string{envHeaders: "a=b", envMetricsExport: "none"}, off: true},
		{name: "no endpoint serves metrics", env: map[string]string{}, does: "serve"},
		{name: "endpoint serves and pushes", env: map[string]string{envEndpoint: "http://127.0.0.1:1"}, does: "serve,metrics,traces"},
		{name: "metrics otlp only", env: map[string]string{envMetricsExport: "otlp", envEndpoint: "http://127.0.0.1:1"}, does: "metrics,traces"},
		{name: "metrics otlp without endpoint is off", env: map[string]string{envMetricsExport: "otlp"}, off: true},
		{name: "metrics list", env: map[string]string{envMetricsExport: " otlp , prometheus", envEndpoint: "http://127.0.0.1:1"}, does: "serve,metrics,traces"},
		{name: "metrics none beside otlp refused", env: map[string]string{envMetricsExport: "none,otlp"}, errHas: envMetricsExport},
		{name: "metrics unknown refused", env: map[string]string{envMetricsExport: "console"}, errHas: envMetricsExport},
		{name: "traces none", env: map[string]string{envTracesExport: "none", envEndpoint: "http://127.0.0.1:1"}, does: "serve,metrics"},
		{name: "traces otlp", env: map[string]string{envTracesExport: "otlp", envEndpoint: "http://127.0.0.1:1"}, does: "serve,metrics,traces"},
		{name: "traces prometheus refused", env: map[string]string{envTracesExport: "prometheus"}, errHas: envTracesExport},
		{name: "logs settings left to agents", env: map[string]string{"OTEL_LOGS_EXPORTER": "otlp", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": "http://x", "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL": "grpc"}, does: "serve"},
		{name: "signal sampler refused", env: map[string]string{"OTEL_TRACES_SAMPLER": "always_on"}, errHas: "OTEL_TRACES_SAMPLER"},
		{name: "signal sampler arg refused", env: map[string]string{"OTEL_TRACES_SAMPLER_ARG": "0.1"}, errHas: "OTEL_TRACES_SAMPLER_ARG"},
		{name: "signal batch tuning refused", env: map[string]string{"OTEL_BSP_SCHEDULE_DELAY": "100"}, errHas: "OTEL_BSP_SCHEDULE_DELAY"},
		{name: "signal metric export interval refused", env: map[string]string{"OTEL_METRICS_EXPORT_INTERVAL": "5000"}, errHas: "OTEL_METRICS_EXPORT_INTERVAL"},
		{name: "read metric export interval accepted", env: map[string]string{envMetricInterval: "5000"}, does: "serve"},
		{name: "signal metric temporality refused", env: map[string]string{"OTEL_METRIC_TEMPORALITY_PREFERENCE": "delta"}, errHas: "OTEL_METRIC_TEMPORALITY_PREFERENCE"},
		{name: "signal prometheus tuning refused", env: map[string]string{"OTEL_EXPORTER_PROMETHEUS_WITHOUT_TARGET_INFO": "true"}, errHas: "OTEL_EXPORTER_PROMETHEUS_WITHOUT_TARGET_INFO"},
		{name: "signal span limits refused", env: map[string]string{"OTEL_SPAN_EVENT_COUNT_LIMIT": "10"}, errHas: "OTEL_SPAN_EVENT_COUNT_LIMIT"},
		{name: "signal otlp traces certificate refused", env: map[string]string{"OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE": "/x.pem"}, errHas: "OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE"},
		{name: "signal empty is unset", env: map[string]string{"OTEL_TRACES_SAMPLER": ""}, does: "serve"},
		{name: "signal whitespace is unset", env: map[string]string{"OTEL_BSP_SCHEDULE_DELAY": "  "}, does: "serve"},
		{name: "logs batch tuning left to agents", env: map[string]string{"OTEL_BLRP_SCHEDULE_DELAY": "100"}, does: "serve"},
		{name: "propagators left to agents", env: map[string]string{"OTEL_PROPAGATORS": "baggage"}, does: "serve"},
		{name: "signal metrics header refused", env: map[string]string{"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "a=b"}, errHas: "OTEL_EXPORTER_OTLP_METRICS_HEADERS"},
		{name: "otlp timeout refused", env: map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "5000"}, errHas: "OTEL_EXPORTER_OTLP_TIMEOUT"},
		{name: "metrics prometheus", env: map[string]string{envMetricsExport: "prometheus", envPromPort: "1", envEndpoint: "http://127.0.0.1:1"}, does: "serve,traces"},
		{name: "metrics none with an endpoint", env: map[string]string{envMetricsExport: "none", envEndpoint: "http://127.0.0.1:1"}, does: "traces"},
		{name: "prometheus host refused", env: map[string]string{envPromHost: "0.0.0.0"}, errHas: envPromHost},
		{name: "prometheus host LAN refused", env: map[string]string{envPromHost: "192.168.1.5"}, errHas: envPromHost},
		{name: "prometheus host localhost refused as a name", env: map[string]string{envPromHost: "localhost"}, errHas: envPromHost},
		{name: "prometheus host 127.0.0.1 accepted", env: map[string]string{envPromHost: "127.0.0.1"}, does: "serve"},
		{name: "prometheus host empty is unset", env: map[string]string{envPromHost: ""}, does: "serve"},
		{name: "prometheus host whitespace is unset", env: map[string]string{envPromHost: "  "}, does: "serve"},
		{name: "unsupported otlp var empty is unset", env: map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": ""}, does: "serve"},
		{name: "unsupported otlp var whitespace is unset", env: map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "  "}, does: "serve"},
		{name: "metrics exporter commas only is unset", env: map[string]string{envMetricsExport: " , "}, does: "serve"},
		{name: "port zero refused", env: map[string]string{envPromPort: "0"}, errHas: envPromPort},
		{name: "port too large refused", env: map[string]string{envPromPort: "65536"}, errHas: envPromPort},
		{name: "port not a number refused", env: map[string]string{envPromPort: "http"}, errHas: envPromPort},
		{name: "disabled is off", env: map[string]string{envEndpoint: "http://127.0.0.1:1", envDisabled: "TRUE"}, off: true},
		{name: "disabled numeric refused", env: map[string]string{envEndpoint: "http://127.0.0.1:1", envDisabled: "1"}, errHas: envDisabled},
		{name: "disabled yes refused", env: map[string]string{envEndpoint: "http://127.0.0.1:1", envDisabled: "yes"}, errHas: envDisabled},
		{name: "disabled false is on", env: map[string]string{envEndpoint: "http://127.0.0.1:1", envDisabled: "false"}, does: "serve,metrics,traces"},
		{name: "enabled", env: map[string]string{envEndpoint: "http://127.0.0.1:1", envProtocol: "http/json"}},
		{name: "endpoint query refused", env: map[string]string{envEndpoint: "http://127.0.0.1:4318?x=1"}, errHas: envEndpoint},
		{name: "endpoint fragment refused", env: map[string]string{envEndpoint: "http://127.0.0.1:4318#f"}, errHas: envEndpoint},
		{name: "endpoint userinfo refused", env: map[string]string{envEndpoint: "http://user:s3cret@127.0.0.1:4318"}, errHas: envEndpoint, errNot: "s3cret"},
		{name: "endpoint traces suffix refused", env: map[string]string{envEndpoint: "http://127.0.0.1:4318/v1/traces"}, errHas: envEndpoint},
		{name: "endpoint metrics suffix refused", env: map[string]string{envEndpoint: "http://127.0.0.1:4318/v1/metrics/"}, errHas: envEndpoint},
		{name: "endpoint suffix behind a prefix refused", env: map[string]string{envEndpoint: "http://127.0.0.1:4318/otlp/v1/traces"}, errHas: envEndpoint},
		{name: "endpoint path prefix kept", env: map[string]string{envEndpoint: "http://127.0.0.1:4318/custom"}, does: "serve,metrics,traces"},
		{name: "protobuf refused", env: map[string]string{envEndpoint: "http://127.0.0.1:1", envProtocol: "http/protobuf"},
			errHas: envProtocol},
		{name: "signal endpoint refused", env: map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://127.0.0.1:1"},
			errHas: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"},
		{name: "malformed header hides its value", env: map[string]string{envEndpoint: "http://127.0.0.1:1", envHeaders: "ok=1,secret-token"},
			errHas: envHeaders, errNot: "secret-token"},
		{name: "bad percent escape hides its value", env: map[string]string{envHeaders: "auth=Bearer%zzsecret"},
			errHas: envHeaders, errNot: "secret"},
		{name: "endpoint without scheme", env: map[string]string{envEndpoint: "127.0.0.1:4318"}, errHas: envEndpoint},
		{name: "loopback http with headers", env: map[string]string{envEndpoint: "http://127.0.0.2:4318", envHeaders: "authorization=Bearer%20s3cret"}},
		{name: "ipv6 loopback http with headers", env: map[string]string{envEndpoint: "http://[::1]:4318", envHeaders: "authorization=x"}},
		{name: "localhost http with headers", env: map[string]string{envEndpoint: "http://LocalHost:4318", envHeaders: "authorization=x"}},
		{name: "remote http with headers refused", env: map[string]string{envEndpoint: "http://collector.example:4318", envHeaders: "authorization=Bearer%20s3cret"},
			errHas: envHeaders + " is set, so " + envEndpoint, errNot: "s3cret"},
		{name: "remote http without headers", env: map[string]string{envEndpoint: "http://collector.example:4318"}},
		{name: "remote https with headers", env: map[string]string{envEndpoint: "https://collector.example:4318", envHeaders: "authorization=x"}},
		{name: "zero interval", env: map[string]string{envMetricInterval: "0"}, errHas: envMetricInterval},
		{name: "interval overflowing a duration", env: map[string]string{envMetricInterval: "9223372036854775807"}, errHas: envMetricInterval},
		{name: "malformed resource", env: map[string]string{envResource: "nokey"}, errHas: envResource},
		{name: "header name with a space refused", env: map[string]string{envHeaders: "Bad Name=s3cret"},
			errHas: envHeaders, errNot: "s3cret"},
		{name: "header name with colon refused", env: map[string]string{envHeaders: "X-Bad:=s3cret"},
			errHas: envHeaders, errNot: "s3cret"},
		{name: "header value with CRLF refused", env: map[string]string{envHeaders: "Authorization=Bearer%20x%0d%0aInjected:%20s3cret"},
			errHas: envHeaders, errNot: "s3cret"},
		{name: "header value with LF refused", env: map[string]string{envHeaders: "Authorization=Bearer%0as3cret"},
			errHas: envHeaders, errNot: "s3cret"},
		{name: "header value with another control character refused", env: map[string]string{envHeaders: "Authorization=Bearer%01s3cret"},
			errHas: envHeaders, errNot: "s3cret"},
		{name: "header value with NUL refused", env: map[string]string{envHeaders: "Authorization=Bearer%00s3cret"},
			errHas: envHeaders, errNot: "s3cret"},
		{name: "resource attributes are not headers", env: map[string]string{envResource: "weird key=va%0alue"}, does: "serve"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			tel, err := FromEnv("1.2.3")
			switch {
			case c.errHas != "":
				if err == nil || !strings.Contains(err.Error(), c.errHas) {
					t.Fatalf("err = %v, want one naming %s", err, c.errHas)
				}
				if c.errNot != "" && strings.Contains(err.Error(), c.errNot) {
					t.Fatalf("err %q leaks %q", err, c.errNot)
				}
			case err != nil:
				t.Fatal(err)
			case (tel == nil) != c.off:
				t.Fatalf("telemetry = %v, want off %v", tel, c.off)
			case c.does != "":
				var does []string
				for _, d := range []struct {
					on   bool
					name string
				}{{tel.promAddr != "", "serve"}, {tel.metricsURL != "", "metrics"}, {tel.Tracing(), "traces"}} {
					if d.on {
						does = append(does, d.name)
					}
				}
				if got := strings.Join(does, ","); got != c.does {
					t.Fatalf("active = %q, want %q", got, c.does)
				}
			}
		})
	}
}

func TestHeadersArePercentDecoded(t *testing.T) {
	got, err := keyValues(" Authorization = Bearer%20a%2Cb ,x-tenant=t1,")
	if err != nil {
		t.Fatal(err)
	}
	if got["Authorization"] != "Bearer a,b" || got["x-tenant"] != "t1" || len(got) != 2 {
		t.Fatalf("headers = %q", got)
	}
}

func TestParseTraceparent(t *testing.T) {
	cases := map[string]bool{
		inbound: true,
		"cc-" + inboundTrace + "-" + inboundParent + "-01-future":           true,
		"00-" + inboundTrace + "-" + inboundParent + "-01-extra":            false,
		"ff-" + inboundTrace + "-" + inboundParent + "-01":                  false,
		"00-" + strings.ToUpper(inboundTrace) + "-" + inboundParent + "-01": false,
		"00-00000000000000000000000000000000-" + inboundParent + "-01":      false,
		"00-" + inboundTrace + "-0000000000000000-01":                       false,
		"00-" + inboundTrace + "-" + inboundParent:                          false,
		"": false,
	}
	for in, want := range cases {
		if _, _, ok := parseTraceparent(in); ok != want {
			t.Errorf("parseTraceparent(%q) ok = %v, want %v", in, ok, want)
		}
	}
}

// collector is an OTLP/HTTP endpoint that records each request body by path.
type collector struct {
	mu     sync.Mutex
	bodies map[string][]map[string]any
	auth   []string
	status int
}

func (c *collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	var body map[string]any
	if err := json.Unmarshal(data, &body); err != nil || r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bodies[r.URL.Path] = append(c.bodies[r.URL.Path], body)
	c.auth = append(c.auth, r.Header.Get("Authorization"))
	w.WriteHeader(c.status)
}

func startCollector(t *testing.T, status int) *collector {
	t.Helper()
	c := &collector{bodies: map[string][]map[string]any{}, status: status}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	clearEnv(t)
	t.Setenv(envEndpoint, srv.URL+"/")
	t.Setenv(envPromPort, freePort(t))
	t.Setenv(envHeaders, "Authorization=Bearer%20s3cret")
	return c
}

// path walks decoded JSON by map keys and slice indexes.
func path(v any, keys ...any) any {
	for _, k := range keys {
		switch k := k.(type) {
		case string:
			v = v.(map[string]any)[k]
		case int:
			v = v.([]any)[k]
		}
	}
	return v
}

// attrs flattens an OTLP attribute list to key -> string or int value.
func attrs(v any) map[string]string {
	out := map[string]string{}
	for _, a := range v.([]any) {
		a := a.(map[string]any)
		for _, val := range a["value"].(map[string]any) {
			out[a["key"].(string)] = val.(string)
		}
	}
	return out
}

func TestExportsSpansAndMetrics(t *testing.T) {
	c := startCollector(t, http.StatusOK)
	t.Setenv(envTraceparent, inbound)
	t.Setenv(envTracestate, "vendor=1")
	tel, err := FromEnv("1.2.3")
	if err != nil || tel == nil {
		t.Fatalf("FromEnv = %v, %v", tel, err)
	}
	t0 := time.Unix(1000, 0)
	// Atomic: the export loop reads the clock from its own goroutine, so a
	// plain variable written below races that read under -race.
	var clock atomic.Value // time.Time
	clock.Store(t0)
	tel.Start(func() time.Time { return clock.Load().(time.Time) }, func(s string) { t.Errorf("warned: %s", s) })

	id, env := tel.ChildTrace()
	if want := []string{"TRACEPARENT=00-" + inboundTrace + "-" + id + "-01", "TRACESTATE=vendor=1"}; strings.Join(env, " ") != strings.Join(want, " ") {
		t.Fatalf("child env = %q, want %q", env, want)
	}
	ev := runner.Event{Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Attempt: 2}
	at := func(kind runner.Kind, sec int, edit func(*runner.Event)) runner.Event {
		e := ev
		e.Kind, e.Time = kind, t0.Add(time.Duration(sec)*time.Second)
		if edit != nil {
			edit(&e)
		}
		return e
	}
	events := make(chan runner.Event, 8)
	events <- at(runner.EvReviewStart, 0, func(e *runner.Event) { e.SpanID = id })
	events <- at(runner.EvUsage, 1, func(e *runner.Event) { e.Tokens, e.Thinking = 10, 2 })
	events <- at(runner.EvUsage, 2, func(e *runner.Event) { e.Tokens, e.Thinking = 25, 5 })
	events <- at(runner.EvReviewEnd, 7, func(e *runner.Event) {
		e.Status, e.Tokens, e.Thinking, e.Elapsed = runner.StatusFail, 30, 5, 7
		e.ExitCode, e.Text = new(3), "claude exited 3: dial tcp: connection refused\nagent tail that must not reach the span"
	})
	// A review nothing measured: no token attributes, no token points.
	events <- runner.Event{Kind: runner.EvReviewEnd, Time: t0, Review: "doc-review", Agent: "codex", Status: runner.StatusOK, Attempt: 1}
	close(events)
	tel.Consume(events)
	clock.Store(t0.Add(time.Minute))
	if err := tel.Close(); err != nil {
		t.Fatal(err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.auth {
		if a != "Bearer s3cret" {
			t.Errorf("Authorization = %q", a)
		}
	}
	traces, metrics := c.bodies["/v1/traces"], c.bodies["/v1/metrics"]
	if len(traces) != 1 || len(metrics) != 1 {
		t.Fatalf("requests: %d traces, %d metrics", len(traces), len(metrics))
	}
	res := attrs(path(traces[0], "resourceSpans", 0, "resource", "attributes"))
	if res["service.name"] != "gauntlet" || res["service.version"] != "1.2.3" {
		t.Errorf("resource = %v", res)
	}
	spans := map[string]map[string]any{}
	for _, s := range path(traces[0], "resourceSpans", 0, "scopeSpans", 0, "spans").([]any) {
		s := s.(map[string]any)
		spans[s["name"].(string)] = s
		if s["traceId"] != inboundTrace {
			t.Errorf("span %s traceId = %v", s["name"], s["traceId"])
		}
	}
	run, review, quiet := spans["gauntlet run"], spans["invoke_agent claude"], spans["invoke_agent codex"]
	if run == nil || review == nil || quiet == nil || len(spans) != 3 {
		t.Fatalf("spans = %v", spans)
	}
	if run["parentSpanId"] != inboundParent || run["traceState"] != "vendor=1" || run["endTimeUnixNano"] != "1060000000000" {
		t.Errorf("run span = %v", run)
	}
	if review["spanId"] != id || review["parentSpanId"] != run["spanId"] ||
		review["startTimeUnixNano"] != "1000000000000" || review["endTimeUnixNano"] != "1007000000000" ||
		path(review, "status", "code") != float64(statusCodeError) || review["kind"] != float64(spanKindInternal) {
		t.Errorf("review span = %v", review)
	}
	if path(review, "status", "message") != "claude exited 3: dial tcp: connection refused" {
		t.Errorf("review span status = %v, want the failure detail on the span", review["status"])
	}
	want := map[string]string{
		"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": "claude", "gauntlet.review": "sec-review",
		"gauntlet.attempt": "2", "gauntlet.loop": "1", "gauntlet.status": "fail", "gauntlet.exit_code": "3",
		"gen_ai.usage.output_tokens": "30", "gauntlet.usage.thinking_tokens": "5",
	}
	if got := attrs(review["attributes"]); len(got) != len(want) {
		t.Errorf("review attributes = %v, want %v", got, want)
	} else {
		for k, v := range want {
			if got[k] != v {
				t.Errorf("review attribute %s = %q, want %q", k, got[k], v)
			}
		}
	}
	if got := attrs(quiet["attributes"]); got["gen_ai.usage.output_tokens"] != "" || got["gauntlet.usage.thinking_tokens"] != "" || quiet["status"] != nil {
		t.Errorf("unmeasured review span = %v", quiet)
	}

	ms := map[string]map[string]any{}
	for _, m := range path(metrics[0], "resourceMetrics", 0, "scopeMetrics", 0, "metrics").([]any) {
		ms[m.(map[string]any)["name"].(string)] = m.(map[string]any)
	}
	tokens := path(ms["gauntlet.tokens"], "sum", "dataPoints").([]any)
	if len(tokens) != 2 || ms["gauntlet.tokens"]["unit"] != "{token}" || path(ms["gauntlet.tokens"], "sum", "isMonotonic") != true ||
		path(ms["gauntlet.tokens"], "sum", "aggregationTemporality") != float64(temporalityCum) {
		t.Fatalf("gauntlet.tokens = %v", ms["gauntlet.tokens"])
	}
	for i, wantType := range []string{"output", "thinking"} {
		a := attrs(path(tokens[i], "attributes"))
		if a["gauntlet.token.type"] != wantType || a["gen_ai.agent.name"] != "claude" || a["gauntlet.review"] != "sec-review" ||
			path(tokens[i], "asInt") != map[string]string{"output": "30", "thinking": "5"}[wantType] {
			t.Errorf("token point %d = %v", i, tokens[i])
		}
	}
	reviews := path(ms["gauntlet.reviews"], "sum", "dataPoints").([]any)
	if len(reviews) != 2 || attrs(path(reviews[0], "attributes"))["gauntlet.status"] != "fail" || path(reviews[0], "asInt") != "1" {
		t.Errorf("gauntlet.reviews = %v", reviews)
	}
	hist := path(ms["gauntlet.review.duration"], "histogram", "dataPoints", 0).(map[string]any)
	if ms["gauntlet.review.duration"]["unit"] != "s" || hist["count"] != "1" || hist["sum"] != float64(7) ||
		path(hist, "bucketCounts", 2) != "1" || hist["startTimeUnixNano"] != "1000000000000" {
		t.Errorf("gauntlet.review.duration = %v", hist)
	}
	if ex := path(hist, "exemplars", 0).(map[string]any); ex["asDouble"] != float64(7) || ex["spanId"] != id || ex["traceId"] != inboundTrace {
		t.Errorf("duration exemplar = %v, want the 7s sample of span %s", ex, id)
	}
	if _, ok := attrs(hist["attributes"])["gauntlet.status"]; ok {
		t.Errorf("duration keyed by status: %v", hist["attributes"])
	}
	if f := ms["gauntlet.reviews.in_flight"]; path(f, "sum", "isMonotonic") != false || path(f, "sum", "dataPoints", 0, "asInt") != "0" {
		t.Errorf("gauntlet.reviews.in_flight = %v", f)
	}
}

func TestInvalidTraceparentStartsANewTrace(t *testing.T) {
	startCollector(t, http.StatusOK)
	t.Setenv(envTraceparent, "00-"+inboundTrace+"-"+inboundParent)
	t.Setenv(envTracestate, "vendor=1")
	tel, err := FromEnv("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if tel.traceID == inboundTrace || tel.parentID != "" || len(tel.traceID) != 32 {
		t.Fatalf("trace %q parent %q", tel.traceID, tel.parentID)
	}
	if _, env := tel.ChildTrace(); env[1] != "TRACESTATE=" {
		t.Fatalf("child env = %q, want the inbound tracestate dropped", env)
	}
}

func TestExportFailureWarnsOnceWithoutHeaders(t *testing.T) {
	c := startCollector(t, http.StatusServiceUnavailable)
	tel, err := FromEnv("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	var warned []string
	tel.Start(time.Now, func(s string) { warned = append(warned, s) })
	events := make(chan runner.Event, 1)
	events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK}
	close(events)
	tel.Consume(events)
	tel.report(true, tel.exportSpans(t.Context()))
	tel.mu.Lock()
	tel.queue(span{Name: "y"})
	tel.mu.Unlock()
	tel.report(true, tel.exportSpans(t.Context()))
	if len(warned) != 1 || !strings.Contains(warned[0], "503") {
		t.Fatalf("warned = %q, want one line naming the status", warned)
	}
	// A succeeding signal must not clear another signal's streak, and a
	// second signal failing behind the first must be named: with one
	// shared flag the metrics success below re-armed the spans warning
	// (a line per interval) and a metrics failure behind it stayed silent.
	tel.mu.Lock()
	tel.failingMetrics = false
	tel.mu.Unlock()
	tel.report(false, nil)
	tel.report(true, errors.New("POST http://127.0.0.1/v1/traces: 503 Service Unavailable"))
	if len(warned) != 1 {
		t.Fatalf("warned = %q, want no re-warning while the spans streak continues", warned)
	}
	tel.report(false, errors.New("POST http://127.0.0.1/v1/metrics: 503 Service Unavailable"))
	if len(warned) != 2 || !strings.Contains(warned[1], "metrics") {
		t.Fatalf("warned = %q, want the metrics failure named once", warned)
	}
	err = tel.Close()
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("Close = %v, want a failure without the header", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bodies) == 0 {
		t.Fatal("collector saw no request")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Reviews finish minutes apart. The idle time between two failed batches is
// not a success, so a dead collector stays one warning, and no request goes
// out for an empty queue.
func TestIdleGapKeepsTheFailureStreak(t *testing.T) {
	clearEnv(t)
	t.Setenv(envEndpoint, "http://127.0.0.1:1")
	t.Setenv(envMetricsExport, "none")
	synctest.Test(t, func(t *testing.T) {
		tel, err := FromEnv("1.2.3")
		if err != nil {
			t.Fatal(err)
		}
		posts := 0
		tel.client = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			posts++
			return nil, errors.New("collector down")
		})}
		var warned []string
		tel.Start(time.Now, func(s string) { warned = append(warned, s) })
		for range 3 {
			events := make(chan runner.Event, 1)
			events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK}
			close(events)
			tel.Consume(events)
			time.Sleep(time.Minute)
			synctest.Wait()
		}
		if posts != 3 {
			t.Errorf("posts = %d, want one per batch", posts)
		}
		if len(warned) != 1 {
			t.Errorf("warned = %q, want one line for the streak", warned)
		}
		if err := tel.Close(); err == nil {
			t.Error("Close = nil, want the failed flush of the run span")
		}
	})
}

// A run that measured no tokens sends no gauntlet.tokens metric, not an
// empty one. The same review carries no measured elapsed, so it sends no
// duration histogram either: a zero sample would read as a 0s review.
func TestUnmeasuredTokensAreAbsent(t *testing.T) {
	c := startCollector(t, http.StatusOK)
	tel, err := FromEnv("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	tel.Start(time.Now, func(s string) { t.Errorf("warned: %s", s) })
	events := make(chan runner.Event, 1)
	events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK}
	close(events)
	tel.Consume(events)
	if err := tel.Close(); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var names []string
	for _, m := range path(c.bodies["/v1/metrics"][0], "resourceMetrics", 0, "scopeMetrics", 0, "metrics").([]any) {
		names = append(names, m.(map[string]any)["name"].(string))
	}
	if strings.Join(names, " ") != "gauntlet.reviews.in_flight gauntlet.reviews" {
		t.Fatalf("metrics = %v", names)
	}
}

// An attempt with no measured elapsed (0) is counted as a review but
// records no duration sample: a 0s sample would land in the le="0"
// bucket and drag every percentile toward zero, passing a regression
// in real durations as unchanged. One timed and one untimed attempt
// must therefore give a duration count of one holding only the timed
// sample, in both export shapes.
func TestUntimedReviewRecordsNoDurationSample(t *testing.T) {
	c := startCollector(t, http.StatusOK)
	tel, err := FromEnv("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	tel.Start(time.Now, func(s string) { t.Errorf("warned: %s", s) })
	events := make(chan runner.Event, 2)
	events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK, Elapsed: 7}
	events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK}
	close(events)
	tel.Consume(events)
	if err := tel.Close(); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	var hist map[string]any
	for _, m := range path(c.bodies["/v1/metrics"][0], "resourceMetrics", 0, "scopeMetrics", 0, "metrics").([]any) {
		if m.(map[string]any)["name"] == "gauntlet.review.duration" {
			hist = path(m.(map[string]any), "histogram", "dataPoints", 0).(map[string]any)
		}
	}
	if hist == nil {
		t.Fatal("no duration histogram for the timed review")
	}
	if hist["count"] != "1" || hist["sum"] != float64(7) || path(hist, "bucketCounts", 0) != "0" || path(hist, "bucketCounts", 2) != "1" {
		t.Errorf("duration = %v, want one 7s sample and no 0s sample", hist)
	}
	c.mu.Unlock()
	expo := tel.exposition(false)
	if !strings.Contains(expo, `gauntlet_review_duration_seconds_count{gen_ai_agent_name="a",gauntlet_review="r"} 1`+"\n") {
		t.Errorf("scrape carries no single-sample duration count:\n%s", expo)
	}
	if strings.Contains(expo, `le="0"`+"} 1") {
		t.Errorf("scrape records a 0s sample for the untimed review:\n%s", expo)
	}
}

// Close before Start has no loop to stop, no run span, and no clock: it
// must return nil rather than panic closing a nil stop channel.
func TestCloseWithoutStartIsANoOp(t *testing.T) {
	clearEnv(t)
	t.Setenv(envEndpoint, "http://127.0.0.1:1")
	tel, err := FromEnv("1.2.3")
	if err != nil || tel == nil {
		t.Fatalf("FromEnv = %v, %v", tel, err)
	}
	if err := tel.Close(); err != nil {
		t.Fatalf("Close without Start = %v, want nil", err)
	}
	if err := tel.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}
}

// TestNonFiniteElapsedRecordsNoDurationSample: a non-finite elapsed is
// no measurement either. ev.Elapsed <= 0 is false for NaN, so without the
// guard the bus applies, one NaN sample poisons the histogram sum for
// every later scrape and a +Inf sample lands in the overflow bucket with
// an infinite sum. Both must leave the duration series absent, as zero
// does in TestUntimedReviewRecordsNoDurationSample.
func TestNonFiniteElapsedRecordsNoDurationSample(t *testing.T) {
	for _, elapsed := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		tel := &Telemetry{
			open:      map[openKey]*openReview{},
			tokens:    map[point]int64{},
			reviews:   map[point]int64{},
			durations: map[point]*histogram{},
		}
		events := make(chan runner.Event, 1)
		events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK, Elapsed: elapsed}
		close(events)
		tel.Consume(events)
		if len(tel.durations) != 0 {
			t.Errorf("elapsed %v recorded a duration sample, want none", elapsed)
		}
	}
}

// TestSubNanosecondElapsedRecordsNoDurationSample: an elapsed under one
// nanosecond is below the resolution every producer rounds to, and
// humanize.Seconds refuses it as missing because the +0.5 round still
// lands under 1.5ns. Recording it would put a sample in the le="0"
// bucket, dragging percentiles toward zero for a measured attempt,
// the same false-zero the zero guard exists to refuse, reached through
// a journaled or replayed event rather than the bus. At the floor
// (1ns) a sample is recorded, as humanize.Seconds accepts it.
func TestSubNanosecondElapsedRecordsNoDurationSample(t *testing.T) {
	for _, tc := range []struct {
		name    string
		elapsed float64
		want    int
	}{
		{"below floor", 1e-12, 0},
		{"at floor", 1e-9, 1},
		{"timed", 7, 1},
	} {
		tel := &Telemetry{
			open:      map[openKey]*openReview{},
			tokens:    map[point]int64{},
			reviews:   map[point]int64{},
			durations: map[point]*histogram{},
		}
		events := make(chan runner.Event, 1)
		events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK, Elapsed: tc.elapsed}
		close(events)
		tel.Consume(events)
		got := 0
		for _, h := range tel.durations {
			got += int(h.count)
		}
		if got != tc.want {
			t.Errorf("%s: elapsed %v recorded %d duration samples, want %d", tc.name, tc.elapsed, got, tc.want)
		}
	}
}

// TestTokenDeltaWidenedBeforeSubtract pins int64 widening before the delta
// subtraction: Tokens and Thinking are ints, so a corrupt large value must
// not wrap the delta before it widens.
func TestTokenDeltaWidenedBeforeSubtract(t *testing.T) {
	tel := &Telemetry{
		open:      map[openKey]*openReview{},
		tokens:    map[point]int64{},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
	}
	key := openKey{base: reviewKey{"", "r", "a", 1}}
	tel.open[key] = &openReview{agent: "a", review: "r", tokens: math.MinInt / 4, thinking: math.MinInt / 4}
	tel.addTokens(tel.open[key], runner.Event{Agent: "a", Review: "r", Tokens: 2000000000, Thinking: 2000000000})
	want := int64(2000000000) - int64(math.MinInt/4)
	if got := tel.tokens[point{"a", "r", "output"}]; got != want {
		t.Fatalf("output delta = %d, want %d", got, want)
	}
	if got := tel.tokens[point{"a", "r", "thinking"}]; got != want {
		t.Fatalf("thinking delta = %d, want %d", got, want)
	}
}

// Start spawns the export loop (and the scrape server, when a port is
// set) before it returns, so its writes to the lifecycle fields race
// every read those goroutines make unless Start publishes them under
// the lock first. Consume running beside Start is the interleaving
// that reported those writes under -race: the loop and the queue read
// warn and now while Start was still publishing them.
func TestStartConsumeCloseConcurrent(t *testing.T) {
	clearEnv(t)
	tel, err := FromEnv("test")
	if err != nil || tel == nil {
		t.Fatalf("FromEnv = %v, %v", tel, err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tel.promAddr = ln.Addr().String()
	_ = ln.Close()
	var clock atomic.Value
	clock.Store(time.Now())
	now := func() time.Time { return clock.Load().(time.Time) }
	events := make(chan runner.Event, 8)
	var wg sync.WaitGroup
	wg.Go(func() { tel.Start(now, func(string) {}) })
	wg.Go(func() { tel.Consume(events) })
	for range 4 {
		events <- runner.Event{Kind: runner.EvReviewStart, Dir: "d", Review: "r", Agent: "a"}
		events <- runner.Event{Kind: runner.EvReviewEnd, Dir: "d", Review: "r", Agent: "a", Status: runner.StatusOK}
	}
	close(events)
	wg.Wait()
	var cwg sync.WaitGroup
	for range 2 {
		cwg.Go(func() { _ = tel.Close() })
	}
	cwg.Wait()
}
