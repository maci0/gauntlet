// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package telemetry serves a run's metrics for Prometheus on loopback and
// exports its spans and metrics as OTLP/HTTP JSON, configured from the
// standard OTel environment variables. It reads the run's events, so spans
// and metrics agree with the journal.
package telemetry

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

const (
	envEndpoint       = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envHeaders        = "OTEL_EXPORTER_OTLP_HEADERS"
	envProtocol       = "OTEL_EXPORTER_OTLP_PROTOCOL"
	envServiceName    = "OTEL_SERVICE_NAME"
	envResource       = "OTEL_RESOURCE_ATTRIBUTES"
	envDisabled       = "OTEL_SDK_DISABLED"
	envMetricInterval = "OTEL_METRIC_EXPORT_INTERVAL"
	envMetricsExport  = "OTEL_METRICS_EXPORTER"
	envTracesExport   = "OTEL_TRACES_EXPORTER"
	envPromPort       = "OTEL_EXPORTER_PROMETHEUS_PORT"
	envPromHost       = "OTEL_EXPORTER_PROMETHEUS_HOST"
	envPromToken      = "OTEL_PROMETHEUS_TOKEN"
	envTraceparent    = "TRACEPARENT"
	envTracestate     = "TRACESTATE"
)

const (
	// exportTimeout bounds one OTLP request and the flush on exit.
	exportTimeout         = 10 * time.Second
	defaultMetricInterval = 60 * time.Second
	spanInterval          = 5 * time.Second
	// defaultPromPort is the OTel Prometheus exporter default.
	defaultPromPort = 9464
	maxPort         = 65535
	// maxPendingSpans bounds the span queue; spans past it are dropped.
	maxPendingSpans = 2048
	// maxResponseBytes is how much of a collector's reply is read and discarded.
	maxResponseBytes = 64 << 10
	spanKindInternal = 1
	statusCodeError  = 2
	temporalityCum   = 2
)

// durationBounds are the OTel default explicit histogram bounds, in seconds.
var durationBounds = []float64{0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500, 10000}

// Telemetry is one process's exporter. ChildTrace is safe for concurrent use;
// Consume runs on one goroutine, and Close after it returns. Start publishes
// its lifecycle fields (now, warn, runStart, stop, stopCtx, cancel, server)
// under mu before spawning the loop or the scrape server, so the loop, the
// server handlers, and Close read them under the same lock rather than
// racing the writes that spawn them.
type Telemetry struct {
	tracesURL, metricsURL string
	headers               map[string]string
	interval              time.Duration
	resource              []kv
	scope                 map[string]string
	client                *http.Client
	promAddr              string // loopback scrape address, empty when off
	promToken             string // optional bearer token for the scrape route; empty is unauthenticated (loopback only)
	server                *http.Server

	traceID    string
	runSpanID  string
	runID      string // journal run id, set once before Consume via SetRunID
	parentID   string // inbound TRACEPARENT span, empty for a new trace
	traceState string

	now      func() time.Time
	warn     func(string)
	runStart time.Time
	stop     chan struct{}
	stopCtx  context.Context
	cancel   context.CancelFunc
	loopDone sync.WaitGroup
	// warnDone tracks the one detached queue-full warning goroutine
	// queue may spawn: Close waits on it, so no warn call outlives Close
	// (a late call races a caller that has already moved on, and in
	// main it publishes to a closed bus).
	warnDone sync.WaitGroup
	closed   sync.Once
	closeErr error
	// started claims the one Start: a second Start would spawn a second
	// loop goroutine and Prometheus listener while overwriting stop,
	// so Close's close(stop) reaches only the newest loop and the
	// first leaks for the life of the process.
	started bool

	open map[openKey]*openReview // touched by Consume only

	mu    sync.Mutex
	spans []span
	// queued tells the loop the span queue is no longer empty.
	queued  chan struct{}
	dropped bool
	// failingSpans and failingMetrics each track one export signal's
	// failure streak: a shared flag let a succeeding signal clear the
	// other's streak, so a dead collector re-warned every interval and a
	// healthy signal going down behind a failing one stayed silent.
	failingSpans   bool
	failingMetrics bool
	tokens         map[point]int64
	reviews        map[point]int64
	durations      map[point]*histogram
	// lastSpan names the most recent finished span per series point, so a
	// reviews counter point carries an exemplar to its trace even when no
	// duration was measured for that attempt.
	lastSpan map[point]exemplar
	inFlight int64
}

type reviewKey struct {
	dir, review, agent string
	loop               int
}

type openKey struct {
	base    reviewKey
	spanID  string
	attempt int
	hasSpan bool
}

type openReview struct {
	start            time.Time
	spanID           string
	agent            string
	review           string
	labelsSet        bool
	tokens, thinking int
}

// point names one metric series: agent, review, and the token type or status,
// empty for a duration.
type point struct{ agent, review, label string }

type histogram struct {
	count   int64
	sum     float64
	buckets []int64
	// exemplar is the most recent timed sample on this series, kept so a
	// scrape or push can name the trace that produced it. One per series:
	// exemplars are a pivot hint, not a sample store.
	exemplar exemplar
}

type exemplar struct {
	traceID, spanID string
	value           float64
	at              time.Time
}

// snapshotSeries clones the series under mu so an export or scrape builds
// and formats after the lock drops. Buckets are cloned with their copies:
// endReview mutates them in place.
func (t *Telemetry) snapshotSeries() (tokens, reviews map[point]int64, durations map[point]histogram, lastSpan map[point]exemplar, inFlight int64) {
	t.mu.Lock()
	tokens, reviews = maps.Clone(t.tokens), maps.Clone(t.reviews)
	lastSpan = maps.Clone(t.lastSpan)
	durations = make(map[point]histogram, len(t.durations))
	for p, h := range t.durations {
		durations[p] = histogram{count: h.count, sum: h.sum, buckets: slices.Clone(h.buckets), exemplar: h.exemplar}
	}
	inFlight = t.inFlight
	t.mu.Unlock()
	return tokens, reviews, durations, lastSpan, inFlight
}

// FromEnv reads the OTel environment once. It returns nil when everything is
// off: OTEL_SDK_DISABLED=true, or no loopback endpoint and nothing to push. Misconfiguration is an error naming the
// variable, never a header value.
//
// OTEL_SDK_DISABLED follows the OTel spec's boolean parsing: only "true"
// (any case) disables. Any other non-empty value that is not a recognised
// false (false/0/no/off) is a startup error rather than a silent no-op:
// an operator who typed 1 or yes meant to turn telemetry off, and pushing
// spans anyway — or serving /metrics on loopback — is the opposite of
// what was asked. Empty and whitespace defer to the rest of the config,
// as for every other variable here.
func FromEnv(version string) (*Telemetry, error) {
	if disabled, err := sdkDisabled(); err != nil {
		return nil, err
	} else if disabled {
		return nil, nil
	}
	// Only settings that would change this export are refused. The logs
	// variables are for the agents, which inherit every OTEL_* variable.
	// An empty (or whitespace-only) value states nothing and is treated
	// as unset, as for every other variable here: a template copied from
	// .env.example leaves such names present-but-empty, and refusing
	// presence alone made the template itself a startup error.
	//
	// The signal-specific knobs are refused for the same reason: a
	// collector deployment that sets, say, OTEL_TRACES_SAMPLER or
	// OTEL_BSP_SCHEDULE_DELAY means to change the span export gauntlet
	// makes, and counting the fixed defaults instead would take spans on
	// a schedule the operator never asked for, with nothing said. The
	// logs family keeps its exemption, as above: gauntlet exports no
	// logs, so OTEL_LOGS_* and OTEL_EXPORTER_OTLP_LOGS_* change nothing
	// of its own and reach the agents, which may read them for their own
	// telemetry. OTEL_PROPAGATORS likewise only names how a traceparent
	// is read, and every OTEL_* variable in any case reaches the agents
	// unchanged, so a refusal here must never name a variable an agent
	// may legitimately be handed for its own export.
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if strings.TrimSpace(value) == "" {
			continue
		}
		if strings.HasPrefix(name, "OTEL_EXPORTER_OTLP_") && !strings.HasPrefix(name, "OTEL_EXPORTER_OTLP_LOGS_") &&
			name != envEndpoint && name != envHeaders && name != envProtocol {
			return nil, fmt.Errorf("%s is not supported; gauntlet reads %s, %s, and %s", name, envEndpoint, envHeaders, envProtocol)
		}
		if unsupportedSignalVar(name) {
			return nil, fmt.Errorf("%s is not supported; gauntlet does not read it and would export with its fixed defaults instead", name)
		}
	}
	// The metrics endpoint listens on 127.0.0.1 only, so the one value
	// that agrees with that bind is accepted; any other non-empty value
	// still asks for a different bind and is refused. Empty is unset.
	if h := strings.TrimSpace(os.Getenv(envPromHost)); h != "" && h != "127.0.0.1" {
		return nil, fmt.Errorf("%s is not supported: the metrics endpoint listens on 127.0.0.1 only", envPromHost)
	}
	metrics, err := exporters(envMetricsExport, "otlp", "prometheus", "none")
	if err != nil {
		return nil, err
	}
	traces, err := exporters(envTracesExport, "otlp", "none")
	if err != nil {
		return nil, err
	}
	// Unset is the default: metrics on loopback, and both pushed when an
	// endpoint is set.
	serve := metrics == nil || metrics["prometheus"]
	pushMetrics, pushTraces := metrics == nil || metrics["otlp"], traces == nil || traces["otlp"]
	port := defaultPromPort
	if s := strings.TrimSpace(os.Getenv(envPromPort)); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxPort {
			return nil, fmt.Errorf("%s=%q: want a port from 1 to %d", envPromPort, s, maxPort)
		}
		port = n
	}
	if p := strings.TrimSpace(os.Getenv(envProtocol)); p != "" && p != "http/json" {
		return nil, fmt.Errorf("%s=%q: only http/json is supported", envProtocol, p)
	}
	headers, err := keyValues(os.Getenv(envHeaders))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envHeaders, err)
	}
	if err := validHeaderKeyValues(headers); err != nil {
		return nil, fmt.Errorf("%s: %w", envHeaders, err)
	}
	attrs, err := keyValues(os.Getenv(envResource))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envResource, err)
	}
	interval := defaultMetricInterval
	if s := strings.TrimSpace(os.Getenv(envMetricInterval)); s != "" {
		ms, err := strconv.Atoi(s)
		// Reject a value whose millisecond-to-nanosecond scaling would
		// overflow time.Duration: the wrap turns a huge positive interval
		// into a non-positive one, and NewTicker panics on it in Start.
		if err != nil || ms <= 0 || int64(ms) > math.MaxInt64/int64(time.Millisecond) {
			return nil, fmt.Errorf("%s=%q: want a positive number of milliseconds", envMetricInterval, s)
		}
		interval = time.Duration(ms) * time.Millisecond
	}
	base := strings.TrimSpace(os.Getenv(envEndpoint))
	if !serve && (base == "" || !pushMetrics && !pushTraces) {
		return nil, nil
	}
	var tracesURL, metricsURL, promAddr string
	if serve {
		promAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	}
	if base != "" {
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("%s: want an http or https URL", envEndpoint)
		}
		// The endpoint is a base URL: gauntlet appends /v1/traces and
		// /v1/metrics to it. A query, fragment, or userinfo would ride
		// along verbatim ("…?x=1/v1/traces", a password in every URL an
		// export failure names) and a path already ending in /v1/traces
		// or /v1/metrics would double. Refuse all of it at startup; a
		// collector behind a path prefix keeps that prefix, since only
		// the two signal suffixes are refused.
		if u.User != nil {
			return nil, fmt.Errorf("%s: userinfo is not allowed; put credentials in %s", envEndpoint, envHeaders)
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return nil, fmt.Errorf("%s: query and fragment are not allowed in a base URL", envEndpoint)
		}
		if p := strings.TrimSuffix(u.Path, "/"); p == "/v1/traces" || p == "/v1/metrics" {
			return nil, fmt.Errorf("%s: name the base URL, without the %s suffix; gauntlet appends it", envEndpoint, p)
		}
		// Headers usually carry a bearer token: plain http only to a local collector.
		if len(headers) > 0 && u.Scheme == "http" && !loopback(u.Hostname()) {
			return nil, fmt.Errorf("%s is set, so %s must be https or a loopback host", envHeaders, envEndpoint)
		}
		base = strings.TrimSuffix(base, "/")
		if pushTraces {
			tracesURL = base + "/v1/traces"
		}
		if pushMetrics {
			metricsURL = base + "/v1/metrics"
		}
	}

	attrs["service.name"] = cmp.Or(strings.TrimSpace(os.Getenv(envServiceName)), attrs["service.name"], "gauntlet")
	attrs["service.version"] = version
	t := &Telemetry{
		tracesURL: tracesURL, metricsURL: metricsURL, promAddr: promAddr, promToken: strings.TrimSpace(os.Getenv(envPromToken)),
		headers: headers, interval: interval,
		scope:   map[string]string{"name": "gauntlet", "version": version},
		client:  &http.Client{Timeout: exportTimeout, CheckRedirect: refuseRedirect},
		traceID: newID(16), runSpanID: newID(8),
		open:   map[openKey]*openReview{},
		tokens: map[point]int64{}, reviews: map[point]int64{}, durations: map[point]*histogram{},
		lastSpan: map[point]exemplar{},
		queued:   make(chan struct{}, 1),
	}
	for _, k := range slices.Sorted(maps.Keys(attrs)) {
		// Resource attributes leave the machine on the OTLP push and the
		// loopback scrape, like the agent and review labels: an operator
		// may mint one from their home path or address (user.home=
		// $HOME/…, contact=alice@…), and the copy verbatim put the
		// account name in every exported span and target_info series.
		t.resource = append(t.resource, str(k, agentLabel(attrs[k])))
	}
	if trace, parent, ok := parseTraceparent(os.Getenv(envTraceparent)); ok {
		t.traceID, t.parentID, t.traceState = trace, parent, strings.TrimSpace(os.Getenv(envTracestate))
	}
	return t, nil
}

// unsupportedSignalVar reports whether name is a standard OTel variable
// that would change the traces or metrics export FromEnv makes, but that
// this package does not read. Refusing it at startup, like the
// OTEL_EXPORTER_OTLP_* family above, keeps a value carried in from a
// collector deployment from silently doing nothing while spans or metrics
// go out on the fixed defaults.
//
// The variables read here (endpoint, headers, protocol, exporters,
// interval, service name, resource attributes, the Prometheus host and
// port) are named in docs/CLI.md's environment table and never match, and
// the logs family (OTEL_LOGS_EXPORTER, OTEL_BLRP_*, OTEL_EXPORTER_OTLP_LOGS_*)
// is exempt because gauntlet exports no logs and agents inherit every
// OTEL_* variable for their own telemetry. OTEL_PROPAGATORS is exempt for
// the same reason: it names how context is read, not how this export
// behaves, and an agent handed it for its own propagation must not be
// refused on the operator's behalf.
func unsupportedSignalVar(name string) bool {
	switch {
	case strings.HasPrefix(name, "OTEL_BSP_"), // span batch processor tuning
		strings.HasPrefix(name, "OTEL_EXPORTER_PROMETHEUS_") && name != envPromHost && name != envPromPort && name != envPromToken,
		name == "OTEL_TRACES_SAMPLER", name == "OTEL_TRACES_SAMPLER_ARG",
		name == "OTEL_METRICS_EXPORT_INTERVAL", // plural: the read name is OTEL_METRIC_EXPORT_INTERVAL (singular)
		strings.HasPrefix(name, "OTEL_EXPORTER_OTLP_METRICS_"),
		strings.HasPrefix(name, "OTEL_EXPORTER_OTLP_TRACES_"),
		strings.HasPrefix(name, "OTEL_SPAN_"),
		name == "OTEL_METRIC_TEMPORALITY_PREFERENCE",
		name == "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE",
		name == "OTEL_EXPORTER_OTLP_METRICS_DEFAULT_HISTOGRAM_BOUNDARIES":
		return true
	}
	return false
}

// sdkDisabled reads OTEL_SDK_DISABLED. Only "true" (any case, trimmed)
// disables, per the OTel spec; "false"/"0"/"no"/"off" name the enabled
// answer explicitly. Any other non-empty value is refused (see FromEnv).
func sdkDisabled() (bool, error) {
	v := strings.TrimSpace(os.Getenv(envDisabled))
	if v == "" {
		return false, nil
	}
	switch {
	case strings.EqualFold(v, "true"):
		return true, nil
	case strings.EqualFold(v, "false"), v == "0",
		strings.EqualFold(v, "no"), strings.EqualFold(v, "off"):
		return false, nil
	}
	return false, fmt.Errorf("%s=%q: want true or false", envDisabled, v)
}

// exporters reads a comma-separated OTEL_*_EXPORTER list. It returns nil when
// the variable is unset (or holds only commas and spaces, which state no
// exporter and defer to the default), and refuses a value outside allowed
// or none beside another exporter.
func exporters(name string, allowed ...string) (map[string]bool, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return nil, nil
	}
	set := map[string]bool{}
	for e := range strings.SplitSeq(v, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if !slices.Contains(allowed, e) {
			return nil, fmt.Errorf("%s=%q: want a comma-separated list of %s", name, v, strings.Join(allowed, ", "))
		}
		set[e] = true
	}
	if len(set) == 0 {
		return nil, nil
	}
	if set["none"] && len(set) > 1 {
		return nil, fmt.Errorf("%s=%q: none cannot be combined with an exporter", name, v)
	}
	return set, nil
}

// loopback reports whether host is localhost, 127.0.0.0/8, or ::1.
func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

// keyValues parses a comma-separated key=value list with percent-encoded
// values. Errors never quote a value: header values are credentials.
func keyValues(s string) (map[string]string, error) {
	out := map[string]string{}
	for i, item := range strings.Split(s, ",") {
		if strings.TrimSpace(item) == "" {
			continue
		}
		k, v, ok := strings.Cut(item, "=")
		k = strings.TrimSpace(k)
		val, err := url.PathUnescape(strings.TrimSpace(v))
		if !ok || k == "" || err != nil {
			return nil, fmt.Errorf("entry %d is not a key=value pair with a percent-encoded value", i+1)
		}
		out[k] = val
	}
	return out, nil
}

// validHeaderKeyValues reports whether every key is a valid HTTP header
// name and every value carries no control byte. OTEL_EXPORTER_OTLP_HEADERS
// reaches net/http Header.Set verbatim: an invalid name is silently
// dropped on the wire (the credential never arrives, with no error), and
// a CR/LF in a decoded value is stripped by the transport into a folded
// header instead of reaching the collector. Refusing both at startup
// keeps a misconfigured credential from failing open silently. The key
// is named in the error, never the value: values are credentials.
// Resource attributes share the parser but are never headers, so they
// are not held to this rule.
func validHeaderKeyValues(headers map[string]string) error {
	for k, v := range headers {
		if !validHeaderName(k) {
			return fmt.Errorf("invalid header name %q: want token characters only", k)
		}
		if strings.ContainsAny(v, "\r\n") || strings.ContainsRune(v, 0) {
			return fmt.Errorf("header %q: value holds a control character; percent-encode or remove it", k)
		}
	}
	return nil
}

// validHeaderName reports whether s is an RFC 9110 token: the field-name
// grammar net/http accepts on the wire.
func validHeaderName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte(tokenSpecials, c) >= 0:
		default:
			return false
		}
	}
	return true
}

// tokenSpecials is the non-alphanumeric half of the RFC 9110 token
// grammar in validHeaderName.
const tokenSpecials = "!#$%&'*+-.^_`|~"

// parseTraceparent validates a W3C traceparent and returns its trace and
// parent span ids. Anything invalid is ignored, as the spec requires.
func parseTraceparent(s string) (trace, parent string, ok bool) {
	s = strings.TrimSpace(s)
	f := strings.Split(s, "-")
	if len(f) < 4 || len(f[0]) != 2 || f[0] == "ff" || !isLowerHex(f[0]) ||
		(f[0] == "00" && len(f) != 4) || len(f[1]) != 32 || len(f[2]) != 16 || len(f[3]) != 2 {
		return "", "", false
	}
	if !isLowerHex(f[1]) || !isLowerHex(f[2]) || !isLowerHex(f[3]) ||
		isAllZero(f[1]) || isAllZero(f[2]) {
		return "", "", false
	}
	return f[1], f[2], true
}

// isAllZero reports whether s is non-empty and every byte is '0'.
func isAllZero(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			return false
		}
	}
	return len(s) > 0
}

// isLowerHex reports whether s is non-empty and every byte is a lowercase
// hex digit. Traceparent requires lowercase (W3C); git OIDs accept upper
// case, so gitx's isHex is a different predicate under a similar name.
func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// newID returns n random bytes as lowercase hex.
func newID(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}

// Start opens the run span, starts the export loop, and serves the scrape
// endpoint. now is the run clock events are stamped with; warn reports export
// failures, never headers. A port already taken (another run on this machine)
// is one warning, and the run goes on without the endpoint.
func (t *Telemetry) Start(now func() time.Time, warn func(string)) {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return
	}
	t.started = true
	stopCtx, cancel := context.WithCancel(context.Background())
	stop := make(chan struct{})
	t.now, t.warn, t.runStart = now, warn, now()
	t.stop, t.stopCtx, t.cancel = stop, stopCtx, cancel
	t.mu.Unlock()
	if t.tracesURL != "" || t.metricsURL != "" {
		t.loopDone.Go(func() { t.loop(stop, stopCtx) })
	}
	if t.promAddr == "" {
		return
	}
	ln, err := net.Listen("tcp", t.promAddr)
	if err != nil {
		warn(fmt.Sprintf("telemetry: no metrics endpoint: %v", err))
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", t.serveMetricsHostFenced)
	// ReadTimeout/WriteTimeout bound a scrape that never finishes sending
	// or reading the exposition: ReadHeaderTimeout alone leaves a client
	// holding the connection (and the handler goroutine) open indefinitely
	// after its headers. The exposition is one in-memory string, so both
	// bounds are the export timeout the OTLP client already uses.
	server := &http.Server{Handler: mux, ReadHeaderTimeout: exportTimeout, ReadTimeout: exportTimeout, WriteTimeout: exportTimeout, IdleTimeout: exportTimeout}
	t.mu.Lock()
	t.server = server
	t.mu.Unlock()
	t.loopDone.Go(func() {
		// ErrServerClosed after Close is the expected stop. Any other
		// failure ends the endpoint the operator configured, so it is
		// warned the way a failed Listen is, rather than read as a clean stop.
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && warn != nil {
			warn(fmt.Sprintf("telemetry: metrics endpoint stopped: %v", err))
		}
	})
}

// Tracing reports whether spans are exported, so agents get a TRACEPARENT.
func (t *Telemetry) Tracing() bool { return t.tracesURL != "" }

// SetRunID names the journal run this exporter belongs to, so spans and
// metrics carry the correlation id an operator pivots on: journal line to
// trace to metric point. Set before Consume's first event (the composition
// root mints the id before Start); empty leaves the attribute absent, as
// every other optional span field does. Safe to call once; a second call
// rewrites the resource attribute rather than appending a duplicate.
func (t *Telemetry) SetRunID(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	// resource is read by the export loop and scrape handler without mu,
	// so this must run before Start, when no reader exists yet: the
	// composition root mints the run id before it starts telemetry.
	t.runID = id
	kv := str("gauntlet.run_id", id)
	for i := range t.resource {
		if t.resource[i].Key == "gauntlet.run_id" {
			t.resource[i] = kv
			return
		}
	}
	t.resource = append(t.resource, kv)
}

// ChildTrace names a new span in the run's trace and returns its id and the
// TRACEPARENT and TRACESTATE entries that make it an agent's parent. It is
// runner.Config.TraceChild.
func (t *Telemetry) ChildTrace() (string, []string) {
	id := newID(8)
	return id, []string{
		envTraceparent + "=00-" + t.traceID + "-" + id + "-01",
		envTracestate + "=" + t.traceState,
	}
}

// Consume turns review events into spans and metric points until events
// closes. It does no I/O, so it never holds up the bus.
//
// A retry reuses dir/review/agent/loop, so pairing by those alone closed
// attempt 1 with attempt 2's outcome and dropped the real failure from the
// trace. The end event now carries its own SpanID (publishReviewEnd copies
// it from Result), and start keys on it when present, so each attempt
// closes under the span the agent was handed. Journal replay has no SpanID
// (it is not journaled), so those pair on attempt, which the journal does
// carry; usage ticks carry both live (watchUsage stamps the attempt's own
// pair) and attempt on replay, so they pair on the same keys, falling back
// to whichever open attempt for the base key is most recent only when a
// tick carries neither.
func (t *Telemetry) Consume(events <-chan runner.Event) {
	for ev := range events {
		base := reviewKey{ev.Dir, ev.Review, ev.Agent, ev.Loop}
		switch ev.Kind {
		case runner.EvReviewStart:
			k := openKey{base: base, spanID: ev.SpanID, attempt: ev.Attempt, hasSpan: ev.SpanID != ""}
			if _, dup := t.open[k]; dup {
				// A second start for a key already open is a replayed
				// attempt sharing the first's identity: overwriting the
				// entry would strand the first span (its end decrements
				// once for two increments) and leak inFlight forever, so
				// the gauge reads 1 with nothing running. Keep the first
				// entry, whose start and token baseline the end pairs with.
				continue
			}
			t.migrateUsageBase(base)
			t.open[k] = newOpenReview(ev.Time, ev.SpanID, ev)
			t.adjustInFlight(1)
		case runner.EvUsage:
			if o := t.findOpen(base, ev); o != nil {
				t.addTokens(o, ev)
			}
		case runner.EvReviewEnd:
			_, o, found := t.takeOpen(base, ev)
			if !found {
				spanID := ev.SpanID
				if spanID == "" {
					spanID = newID(8)
				}
				o = newOpenReview(ev.Time, spanID, ev)
			} else {
				if ev.SpanID != "" {
					o.spanID = ev.SpanID
				}
				t.adjustInFlight(-1)
			}
			t.endReview(o, ev)
		case runner.EvMerge, runner.EvPullRequest, runner.EvCommit:
			t.downstream(ev)
		case runner.EvLoopEnd:
			// A loop's reviews have all ended by its loop_end; any open
			// entry left for that loop is an attempt whose end never
			// arrived (a panic unwinding past publishReviewEnd, a
			// cancelled launch). Drop it and settle inFlight, or one
			// orphan pins the gauge and the map entry for the life of
			// the process, accumulating one per orphaned attempt.
			var dropped int64
			for k := range t.open {
				if k.base.loop == ev.Loop {
					delete(t.open, k)
					dropped++
				}
			}
			t.dropInFlight(dropped)
		case runner.EvRunEnd:
			// The run is over: nothing remains in flight, whatever end
			// events were lost on the way. Clear the registry so a
			// reused Telemetry (web server, hot reload) starts clean.
			dropped := int64(len(t.open))
			clear(t.open)
			t.dropInFlight(dropped)
		}
	}
}

func newOpenReview(start time.Time, spanID string, ev runner.Event) *openReview {
	return &openReview{
		start:     start,
		spanID:    spanID,
		agent:     agentLabel(ev.Agent),
		review:    reviewName(ev.Review),
		labelsSet: true,
	}
}

func ensureOpenLabels(o *openReview, ev runner.Event) {
	if !o.labelsSet {
		o.agent = agentLabel(ev.Agent)
		o.review = reviewName(ev.Review)
		o.labelsSet = true
	}
}

func (t *Telemetry) adjustInFlight(delta int64) {
	t.mu.Lock()
	t.inFlight = saturatingAdd64(t.inFlight, delta)
	t.mu.Unlock()
}

func (t *Telemetry) dropInFlight(dropped int64) {
	if dropped > 0 {
		t.mu.Lock()
		t.inFlight = max(t.inFlight-dropped, 0)
		t.mu.Unlock()
	}
}

func (t *Telemetry) setLastSpanLocked(p point, ex exemplar) {
	if t.lastSpan == nil {
		t.lastSpan = map[point]exemplar{}
	}
	t.lastSpan[p] = ex
}

// migrateUsageBase drops the no-span/no-attempt usage fallback entry left
// by an earlier start for the same base, so a live span-keyed start does
// not double-count inFlight beside it.
func (t *Telemetry) migrateUsageBase(base reviewKey) {
	for k := range t.open {
		if k.base == base && !k.hasSpan && k.attempt == 0 {
			delete(t.open, k)
		}
	}
}

func (t *Telemetry) lookupOpen(base reviewKey, ev runner.Event) (openKey, *openReview, bool) {
	if ev.SpanID != "" {
		k := openKey{base: base, spanID: ev.SpanID, attempt: ev.Attempt, hasSpan: true}
		if o, ok := t.open[k]; ok {
			return k, o, true
		}
		if ev.Attempt != 0 {
			k = openKey{base: base, spanID: ev.SpanID, hasSpan: true}
			if o, ok := t.open[k]; ok {
				return k, o, true
			}
		}
	}
	if ev.Attempt != 0 {
		k := openKey{base: base, attempt: ev.Attempt}
		if o, ok := t.open[k]; ok {
			return k, o, true
		}
	}
	// Fall back to the most recent open for the base.
	var bestKey openKey
	var best *openReview
	for k, o := range t.open {
		if k.base != base {
			continue
		}
		if best == nil || o.start.After(best.start) {
			best, bestKey = o, k
		}
	}
	return bestKey, best, best != nil
}

func (t *Telemetry) findOpen(base reviewKey, ev runner.Event) *openReview {
	_, o, _ := t.lookupOpen(base, ev)
	return o
}

func (t *Telemetry) takeOpen(base reviewKey, ev runner.Event) (openKey, *openReview, bool) {
	k, o, ok := t.lookupOpen(base, ev)
	if ok {
		delete(t.open, k)
	}
	return k, o, ok
}

// downstream emits one span for a post-review step the journal records but
// the trace otherwise never sees: a merge that conflicts or fails, a PR
// that could not open, a commit step that failed. Each is instantaneous on
// the bus (no start event), so the span is a point at the event time: it
// answers "which dependency failed after the agent succeeded" without
// inventing a duration the event does not carry. Success steps emit no
// span: the review span already proves agent success, and a span per
// routine merge would bury the failures that matter. A failure therefore
// also increments the reviews counter under its own status is not done (the
// attempt already counted there); downstream failures get their own point
// so the failure is visible to alerting, keyed by the step.
func (t *Telemetry) downstream(ev runner.Event) {
	if !ev.Status.Failed() {
		return
	}
	step := map[runner.Kind]string{
		runner.EvMerge:       "merge",
		runner.EvPullRequest: "pull_request",
		runner.EvCommit:      "commit",
	}[ev.Kind]
	attrs := []kv{
		str("gen_ai.operation.name", step),
		str("gauntlet.review", reviewName(ev.Review)),
		str("gauntlet.status", string(ev.Status)),
		str("gauntlet.step", step),
	}
	if ev.Agent != "" {
		attrs = append(attrs, str("gen_ai.agent.name", agentLabel(ev.Agent)))
	}
	if ev.Branch != "" {
		attrs = append(attrs, str("gauntlet.branch", agentLabel(ev.Branch)))
	}
	if ev.Loop != 0 {
		attrs = append(attrs, num("gauntlet.loop", int64(ev.Loop)))
	}
	if t.runID != "" {
		attrs = append(attrs, str("gauntlet.run_id", t.runID))
	}
	s := span{
		TraceID: t.traceID, SpanID: newID(8), ParentSpanID: t.runSpanID, TraceState: t.traceState,
		Name: step + " " + reviewName(ev.Review), Kind: spanKindInternal,
		Start: nanos(ev.Time), End: nanos(ev.Time), Attributes: attrs,
		Status: &spanStatus{Code: statusCodeError, Message: spanErrorMessage(ev.Text)},
	}
	p := point{agentLabel(ev.Agent), reviewName(ev.Review), step + ":" + string(ev.Status)}
	t.mu.Lock()
	t.setLastSpanLocked(p, exemplar{traceID: t.traceID, spanID: s.SpanID, value: 1, at: ev.Time})
	t.reviews[p] = saturatingAdd64(t.reviews[p], 1)
	t.queue(s)
	t.mu.Unlock()
}

// addTokens adds what a cumulative usage reading grew by since the last one.
// The subtraction is widened to int64 first: ev.Tokens comes from the bus
// and, on replay, from a journal a corrupt or planted file can carry, so
// it can hold any int. Subtracting in int would wrap (2e9 - MinInt) before
// the widening cast ever saw it. A delta past int64 range (MinInt to
// MaxInt on 64-bit) saturates instead of wrapping negative, and the
// cumulative map points saturate too: a monotonic counter must never
// read negative or go backwards.

// agentLabel is the agent string this exporter may name. The label is
// tool:model@effort, and a model or tool name can carry a home path or an
// address (a custom agent name, a model id pinned to a gateway): the
// journal shortens those before disk, and the OTLP push and the scrape are
// the copies that leave the machine, so the same shortening happens here,
// once, before any series or span keys on the value.
func agentLabel(label string) string {
	return normalize.RedactEmails(normalize.RedactHome(label))
}

// reviewName is the review stem this exporter may name, shortened the
// same way as agentLabel: a stem is a file name in the reviewed tree,
// and nothing in discovery keeps an address-shaped stem out, so one
// named alice@myhost-review.md would otherwise carry the address into
// every OTLP span and scrape series.
func reviewName(name string) string {
	return normalize.RedactEmails(normalize.RedactHome(name))
}

// spanErrorMessage bounds a failed review's detail for a span status: one
// line, sanitized and home/email-shortened as agentLabel is, clipped so a
// long agent tail cannot bloat every exported span. Empty when nothing
// usable survives.
func spanErrorMessage(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	text = strings.TrimSpace(normalize.Sanitize(text))
	if text == "" {
		return ""
	}
	return normalize.Clip(agentLabel(text), 200)
}

func (t *Telemetry) addTokens(o *openReview, ev runner.Event) {
	// Unchanged readings are the repeated-tick case: usageWatch only
	// republishes on growth, but a review-end replays the last reading, and
	// EvUsage can repeat. Nothing moved, so skip the lock entirely instead
	// of taking it to compare two ints; both fields are read here without
	// it, which is safe because Consume owns o (single goroutine).
	if ev.Tokens <= o.tokens && ev.Thinking <= o.thinking {
		return
	}
	ensureOpenLabels(o, ev)
	t.mu.Lock()
	defer t.mu.Unlock()
	// Register the growing attempt's span under each token point it feeds:
	// endReview registers under the status point, so a token series keyed
	// by type would never find its exemplar in lastSpan by its own key.
	record := func(label string, cur *int, next int) {
		if next <= *cur {
			return
		}
		p := point{o.agent, o.review, label}
		t.tokens[p] = saturatingAdd64(t.tokens[p], saturatingDelta64(next, *cur))
		*cur = next
		if o.spanID != "" {
			t.setLastSpanLocked(p, exemplar{traceID: t.traceID, spanID: o.spanID, value: float64(next), at: ev.Time})
		}
	}
	record("output", &o.tokens, ev.Tokens)
	record("thinking", &o.thinking, ev.Thinking)
}

// saturatingDelta64 is hi-lo (hi>lo) as int64, held at MaxInt64 past range:
// on 64-bit int, MaxInt-MinInt wraps int64 to -1. The bound is hi >
// MaxInt64+lo: hi=0, lo=MinInt64 gives a true delta of 2^63, past range,
// yet hi itself is not positive, so gating on hi > 0 missed it.
func saturatingDelta64(hi, lo int) int64 {
	if int64(lo) < 0 && int64(hi) > math.MaxInt64+int64(lo) {
		return math.MaxInt64
	}
	return int64(hi) - int64(lo)
}

func saturatingAdd64(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func (t *Telemetry) endReview(o *openReview, ev runner.Event) {
	ensureOpenLabels(o, ev)
	t.addTokens(o, ev)
	attrs := []kv{
		str("gen_ai.operation.name", "invoke_agent"),
		str("gen_ai.agent.name", o.agent),
		str("gauntlet.review", o.review),
		num("gauntlet.attempt", int64(ev.Attempt)),
		num("gauntlet.loop", int64(ev.Loop)),
		str("gauntlet.status", string(ev.Status)),
	}
	if t.runID != "" {
		attrs = append(attrs, str("gauntlet.run_id", t.runID))
	}
	// Zero is no measurement: missing stays absent.
	if ev.Tokens > 0 {
		attrs = append(attrs, num("gen_ai.usage.output_tokens", int64(ev.Tokens)))
	}
	if ev.Thinking > 0 {
		attrs = append(attrs, num("gauntlet.usage.thinking_tokens", int64(ev.Thinking)))
	}
	// A failed span must say which dependency failed, not only that it
	// failed: the exit code and the detail the journal already carries
	// (publishReviewEnd copies Result.Detail into Text) ride along,
	// shortened the same way agentLabel shortens a label before it leaves
	// the machine. Status alone left an operator holding a red span with
	// no reason in the trace, forced back to the journal to learn why.
	if ev.ExitCode != nil {
		attrs = append(attrs, num("gauntlet.exit_code", int64(*ev.ExitCode)))
	}
	s := span{
		TraceID: t.traceID, SpanID: o.spanID, ParentSpanID: t.runSpanID, TraceState: t.traceState,
		Name: "invoke_agent " + o.agent, Kind: spanKindInternal,
		Start: nanos(o.start), End: nanos(ev.Time), Attributes: attrs,
	}
	if ev.Status.Failed() {
		s.Status = &spanStatus{Code: statusCodeError, Message: spanErrorMessage(ev.Text)}
	}
	p := point{o.agent, o.review, string(ev.Status)}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.queue(s)
	t.reviews[p] = saturatingAdd64(t.reviews[p], 1)
	// Kept before the measurableElapsed guard: an untimed attempt still
	// counts in reviews above, and its span is the pivot an operator needs.
	t.setLastSpanLocked(p, exemplar{traceID: t.traceID, spanID: s.SpanID, value: 1, at: ev.Time})
	// Zero is no measurement (an unlaunched review, a folded summary with
	// no timed sample): recording it would land a false 0s sample in the
	// le="0" bucket and drag every percentile this series feeds toward
	// zero, so a regression in real durations reads as unchanged. The
	// attempt still counts in t.reviews above; only the duration series
	// skips it, so its count stays the timed-review count. Non-finite
	// values are no measurement on the same terms: ev.Elapsed <= 0 is
	// false for NaN, and recording one would poison the sum (NaN, or
	// +Inf in the overflow bucket) for every later scrape.
	// A sub-nanosecond elapsed is no measurement on the same terms: it is
	// below the resolution every producer rounds to (a time.Duration),
	// and humanize.Seconds refuses it as missing because it truncates to
	// a zero duration a reader would take for measured. Recording it
	// here would land it in the le="0" bucket this guard exists to keep
	// empty, dragging percentiles toward zero for a review that did
	// measured work too fast to resolve. The bus already maps a
	// below-resolution round-trip to missing; this is the same refusal
	// at the histogram, for an event that reaches a Telemetry which is
	// not that bus's subscriber.
	// measurableElapsed spells the same refusal for a float64-seconds
	// value: non-positive, non-finite, or below one nanosecond (the
	// +0.5 round landing under 1.5, matching humanize.Seconds) records
	// no sample.
	if !measurableElapsed(ev.Elapsed) {
		return
	}
	p.label = ""
	h := t.durations[p]
	if h == nil {
		h = &histogram{buckets: make([]int64, len(durationBounds)+1)}
		t.durations[p] = h
	}
	h.count = saturatingAdd64(h.count, 1)
	// Saturate the sum at MaxFloat64: each sample may pass
	// measurableElapsed (just under the MaxInt64-ns ceiling, ~9.2e9s)
	// yet ~2e299 of them sum past MaxFloat64 to +Inf, which the
	// journal JSON cannot marshal and a percentile reader reads as
	// infinite. Count and buckets keep counting; the sum holds at the
	// largest finite float instead of going non-finite.
	if h.sum <= math.MaxFloat64-ev.Elapsed {
		h.sum += ev.Elapsed
	} else {
		h.sum = math.MaxFloat64
	}
	i, _ := slices.BinarySearch(durationBounds, ev.Elapsed)
	h.buckets[i] = saturatingAdd64(h.buckets[i], 1)
	h.exemplar = exemplar{traceID: t.traceID, spanID: s.SpanID, value: ev.Elapsed, at: ev.Time}
}

// measurableElapsed reports whether a float64-seconds elapsed is a
// measurement the duration histogram may record: positive, finite, at
// least one nanosecond after the +0.5 round humanize.Seconds applies
// before converting, and below the same ceiling that reader refuses
// (float64(MaxInt64)/1e9 seconds). A value under the floor rounds to a
// zero duration every other reader treats as missing, so recording it
// would put a sample in the le="0" bucket for work no reader can
// distinguish from an unmeasured attempt. A value at or past the
// ceiling is corrupt (a journaled or replayed event no time.Duration
// producer emits): every reader refuses it as missing, while recording
// it here would land it in the +Inf bucket and poison the histogram
// sum (two near-MaxFloat64 samples sum to +Inf for every later scrape),
// so a percentile verdict over this series would read corruption as an
// infinitely slow review. The import graph forbids the non-test files
// here reaching humanize for the one predicate, so the floor and ceiling
// are spelled here and pinned against humanize.Seconds in the tests.
func measurableElapsed(s float64) bool {
	return s > 0 && !math.IsNaN(s) && !math.IsInf(s, 0) && s < float64(math.MaxInt64)/float64(time.Second) &&
		s*float64(time.Second)+0.5 >= 1.5
}

// queue adds a finished span when spans are exported, dropping it when the
// queue is full. Callers hold t.mu.
func (t *Telemetry) queue(s span) {
	if !t.Tracing() {
		return
	}
	if len(t.spans) >= maxPendingSpans {
		if !t.dropped {
			t.dropped = true
			// Capture warn under the lock: t.warn is written by Start
			// before any queue call, but a bare read here in a fresh
			// goroutine would race that write if Start is still
			// running when Consume starts. The goroutine itself is
			// tracked in warnDone so Close can join it.
			warn := t.warn
			if warn != nil {
				msg := fmt.Sprintf("telemetry: span queue full (%d), dropping spans", maxPendingSpans)
				t.warnDone.Go(func() { warn(msg) })
			}
		}
		return
	}
	t.spans = append(t.spans, s)
	if len(t.spans) == 1 {
		select {
		case t.queued <- struct{}{}:
		default: // the loop has not taken the last one yet, or has stopped
		}
	}
}

// loop exports metrics every interval and spans spanInterval after the first
// one queues. A signal with no destination arms no timer, and an idle run
// wakes for nothing: a span tick with an empty queue would also end a failure
// streak no export had ended.
func (t *Telemetry) loop(stop <-chan struct{}, stopCtx context.Context) {
	var metrics, flush <-chan time.Time
	if t.metricsURL != "" {
		tick := time.NewTicker(t.interval)
		defer tick.Stop()
		metrics = tick.C
	}
	for {
		select {
		case <-stop:
			return
		case <-t.queued:
			flush = time.After(spanInterval)
		case <-flush:
			flush = nil
			t.report(true, t.exportSpans(stopCtx))
		case <-metrics:
			t.report(false, t.exportMetrics(stopCtx))
		}
	}
}

// report warns on the first failure of a signal's streak, so a dead
// collector costs one line rather than one per interval. Spans and
// metrics carry separate streaks (spans=true names the span signal): one
// shared flag let a succeeding signal clear the other's streak, so a
// failing collector re-warned each interval, and a second signal failing
// behind the first was never named.
func (t *Telemetry) report(spans bool, err error) {
	t.mu.Lock()
	failing := &t.failingMetrics
	if spans {
		failing = &t.failingSpans
	}
	first := err != nil && !*failing
	*failing = err != nil
	// Capture warn under the lock, as queue does: Start writes t.warn
	// without it, so a bare read here races that write (and a report
	// before Start would call a nil function).
	warn := t.warn
	t.mu.Unlock()
	if first && warn != nil {
		kind := "metrics"
		if spans {
			kind = "spans"
		}
		warn("telemetry " + kind + " export failed: " + err.Error())
	}
}

// runFailed reports whether any counted review failed: the reviews
// counter's point labels are statuses (or a downstream step:status), so
// the root span can close error when the run exit would be nonzero
// without a second bookkeeping map. A point with zero count is no
// outcome; ok/skipped/interrupted affirms the run is intact.
func (t *Telemetry) runFailed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for p, n := range t.reviews {
		if n <= 0 {
			continue
		}
		status := p.label
		if _, after, ok := strings.Cut(status, ":"); ok {
			status = after
		}
		if runner.Status(status).Failed() {
			return true
		}
	}
	return false
}

// runSpan builds the root span for [start, end], error when the run
// failed: a root that always closed unset showed green over failing
// children, so an operator filtering traces by error missed the run.
func (t *Telemetry) runSpan(start, end time.Time) span {
	s := span{
		TraceID: t.traceID, SpanID: t.runSpanID, ParentSpanID: t.parentID, TraceState: t.traceState,
		Name: "gauntlet run", Kind: spanKindInternal, Start: nanos(start), End: nanos(end),
	}
	if t.runID != "" {
		s.Attributes = []kv{str("gauntlet.run_id", t.runID)}
	}
	if t.runFailed() {
		s.Status = &spanStatus{Code: statusCodeError, Message: "reviews failed"}
	}
	return s
}

// Close ends the run span and flushes what is pending, bounded by
// exportTimeout. Call it after Consume has returned; later calls return the
// first result. Closing before Start is a no-op flush of nothing: there is
// no loop to stop and no run span was opened.
func (t *Telemetry) Close() error {
	t.closed.Do(func() {
		t.mu.Lock()
		stop, cancel := t.stop, t.cancel
		server, runStart, now := t.server, t.runStart, t.now
		t.mu.Unlock()
		if stop == nil {
			return
		}
		ctx, cancelCtx := context.WithTimeout(context.Background(), exportTimeout)
		defer cancelCtx()
		stopLoop := context.AfterFunc(ctx, cancel)
		defer stopLoop()
		close(stop)
		var serveErr error
		if server != nil {
			serveErr = server.Close()
		}
		t.loopDone.Wait()
		run := t.runSpan(runStart, now())
		t.mu.Lock()
		t.queue(run)
		t.mu.Unlock()
		// Join the queue-full warning (and any re-report the flush
		// below makes through report) before returning: after Close,
		// no warn call may still be in flight.
		t.warnDone.Wait()
		t.closeErr = errors.Join(serveErr, t.exportSpans(ctx), t.exportMetrics(ctx))
		cancel()
	})
	return t.closeErr
}

type otlpTracesRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []kv `json:"attributes"`
}

type otlpScopeSpans struct {
	Scope map[string]string `json:"scope"`
	Spans []span            `json:"spans"`
}

type otlpMetricsRequest struct {
	ResourceMetrics []otlpResourceMetrics `json:"resourceMetrics"`
}

type otlpResourceMetrics struct {
	Resource     otlpResource       `json:"resource"`
	ScopeMetrics []otlpScopeMetrics `json:"scopeMetrics"`
}

type otlpScopeMetrics struct {
	Scope   map[string]string `json:"scope"`
	Metrics []otlpMetric      `json:"metrics"`
}

type otlpMetric struct {
	Name      string         `json:"name"`
	Unit      string         `json:"unit"`
	Sum       *otlpSum       `json:"sum,omitempty"`
	Histogram *otlpHistogram `json:"histogram,omitempty"`
}

type otlpSum struct {
	AggregationTemporality int               `json:"aggregationTemporality"`
	IsMonotonic            bool              `json:"isMonotonic"`
	DataPoints             []otlpNumberPoint `json:"dataPoints"`
}

type otlpNumberPoint struct {
	Attributes        []kv           `json:"attributes,omitempty"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	TimeUnixNano      string         `json:"timeUnixNano"`
	AsInt             string         `json:"asInt"`
	Exemplars         []otlpExemplar `json:"exemplars,omitempty"`
}

type otlpHistogram struct {
	AggregationTemporality int                  `json:"aggregationTemporality"`
	DataPoints             []otlpHistogramPoint `json:"dataPoints"`
}

type otlpHistogramPoint struct {
	Attributes        []kv           `json:"attributes"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	TimeUnixNano      string         `json:"timeUnixNano"`
	Count             string         `json:"count"`
	Sum               float64        `json:"sum"`
	BucketCounts      []string       `json:"bucketCounts"`
	ExplicitBounds    []float64      `json:"explicitBounds"`
	Exemplars         []otlpExemplar `json:"exemplars,omitempty"`
}

type otlpExemplar struct {
	FilteredAttributes []kv    `json:"filteredAttributes"`
	Value              float64 `json:"value"`
	TimeUnixNano       string  `json:"timeUnixNano"`
	SpanID             string  `json:"spanId"`
	TraceID            string  `json:"traceId"`
}

func (t *Telemetry) exportSpans(ctx context.Context) error {
	t.mu.Lock()
	batch := t.spans
	t.spans = nil
	t.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	return t.post(ctx, t.tracesURL, otlpTracesRequest{
		ResourceSpans: []otlpResourceSpans{{
			Resource:   otlpResource{Attributes: t.resource},
			ScopeSpans: []otlpScopeSpans{{Scope: t.scope, Spans: batch}},
		}},
	})
}

func (t *Telemetry) exportMetrics(ctx context.Context) error {
	if t.metricsURL == "" {
		return nil
	}
	t.mu.Lock()
	runStart, nowFn := t.runStart, t.now
	t.mu.Unlock()
	if nowFn == nil {
		nowFn = time.Now
	}
	start, now := nanos(runStart), nanos(nowFn())
	attrs := func(p point, label string) []kv {
		out := []kv{str("gen_ai.agent.name", p.agent), str("gauntlet.review", p.review)}
		if label != "" {
			out = append(out, str(label, p.label))
		}
		return out
	}
	tokens, reviews, durations, lastSpan, inFlight := t.snapshotSeries()
	// Exemplars link a metric point to the trace that produced it, so an
	// operator pivots from a latency or error spike to the span. They are
	// only meaningful when spans are exported: a metrics-only push with
	// traces off would name spans no backend holds.
	withExemplars := t.Tracing()
	otlpExemplars := func(ex exemplar) []otlpExemplar {
		if !withExemplars || ex.traceID == "" {
			return nil
		}
		return []otlpExemplar{{
			FilteredAttributes: []kv{},
			Value:              ex.value,
			TimeUnixNano:       nanos(ex.at),
			SpanID:             ex.spanID,
			TraceID:            ex.traceID,
		}}
	}
	sum := func(name, unit, label string, values map[point]int64) otlpMetric {
		// Pre-sized to the series count: the growth copies amortized
		// nothing at export scale and reallocated log2(n) times per
		// interval for a count known before the loop.
		pts := make([]otlpNumberPoint, 0, len(values))
		for _, p := range sortedPoints(values) {
			pt := otlpNumberPoint{
				Attributes:        attrs(p, label),
				StartTimeUnixNano: start,
				TimeUnixNano:      now,
				AsInt:             strconv.FormatInt(max(values[p], 0), 10),
				Exemplars:         otlpExemplars(lastSpan[p]),
			}
			pts = append(pts, pt)
		}
		return otlpMetric{
			Name: name,
			Unit: unit,
			Sum: &otlpSum{
				AggregationTemporality: temporalityCum,
				IsMonotonic:            true,
				DataPoints:             pts,
			},
		}
	}
	// A metric with no series yet is left out rather than sent empty; the
	// in-flight gauge always has its one series.
	// The duration histogram may legitimately be empty (every attempt
	// unmeasured) while reviews were counted: sending it with no data
	// points would read as a series of zero samples.
	//
	// Built, sorted, and formatted after snapshotSeries drops the lock:
	// Consume's endReview takes the same lock per finished review, and
	// holding it across the sorts and allocations below charged every
	// export interval's build to the event path.
	metrics := []otlpMetric{{
		Name: "gauntlet.reviews.in_flight",
		Unit: "{review}",
		Sum: &otlpSum{
			AggregationTemporality: temporalityCum,
			IsMonotonic:            false,
			DataPoints: []otlpNumberPoint{{
				StartTimeUnixNano: start,
				TimeUnixNano:      now,
				AsInt:             strconv.FormatInt(inFlight, 10),
			}},
		},
	}}
	if len(tokens) > 0 {
		metrics = append(metrics, sum("gauntlet.tokens", "{token}", "gauntlet.token.type", tokens))
	}
	if len(reviews) > 0 {
		metrics = append(metrics, sum("gauntlet.reviews", "{review}", "gauntlet.status", reviews))
		if len(durations) > 0 {
			hist := make([]otlpHistogramPoint, 0, len(durations))
			for _, p := range sortedPoints(durations) {
				h := durations[p]
				buckets := make([]string, len(h.buckets))
				for i, n := range h.buckets {
					buckets[i] = strconv.FormatInt(n, 10)
				}
				hist = append(hist, otlpHistogramPoint{
					Attributes:        attrs(p, ""),
					StartTimeUnixNano: start,
					TimeUnixNano:      now,
					Count:             strconv.FormatInt(h.count, 10),
					Sum:               h.sum,
					BucketCounts:      buckets,
					ExplicitBounds:    durationBounds,
					Exemplars:         otlpExemplars(h.exemplar),
				})
			}
			metrics = append(metrics, otlpMetric{
				Name: "gauntlet.review.duration",
				Unit: "s",
				Histogram: &otlpHistogram{
					AggregationTemporality: temporalityCum,
					DataPoints:             hist,
				},
			})
		}
	}
	return t.post(ctx, t.metricsURL, otlpMetricsRequest{
		ResourceMetrics: []otlpResourceMetrics{{
			Resource:     otlpResource{Attributes: t.resource},
			ScopeMetrics: []otlpScopeMetrics{{Scope: t.scope, Metrics: metrics}},
		}},
	})
}

// post sends one OTLP/JSON request. The error names the URL and status,
// never a header.
func (t *Telemetry) post(ctx context.Context, url string, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return err // net/http strips any URL password from this error
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("POST %s: %s", req.URL.Redacted(), resp.Status)
	}
	return err
}

// refuseRedirect stops an OTLP export from following a redirect: the
// redirect target is chosen by whoever answered the configured endpoint,
// and following it would carry the configured headers -- usually a bearer
// token -- to a host the operator never named. A collector that wants a
// redirect can name the final URL as the endpoint instead.
func refuseRedirect(req *http.Request, via []*http.Request) error {
	return fmt.Errorf("redirect to %s refused", req.URL.Redacted())
}

type kv struct {
	Key   string  `json:"key"`
	Value kvValue `json:"value"`
}

// kvValue encodes an OTLP/JSON AnyValue without allocating a map per attribute.
type kvValue struct {
	StringValue string
	IntValue    string
	isInt       bool
}

func (v kvValue) MarshalJSON() ([]byte, error) {
	if v.isInt {
		b := make([]byte, 0, len(`{"intValue":""}`)+len(v.IntValue))
		b = append(b, `{"intValue":"`...)
		b = append(b, v.IntValue...)
		b = append(b, `"}`...)
		return b, nil
	}
	return json.Marshal(struct {
		StringValue string `json:"stringValue"`
	}{v.StringValue})
}

func str(k, v string) kv { return kv{Key: k, Value: kvValue{StringValue: v}} }

// num encodes an int64 as OTLP/JSON does: a decimal string.
func num(k string, v int64) kv {
	return kv{Key: k, Value: kvValue{IntValue: strconv.FormatInt(v, 10), isInt: true}}
}

type span struct {
	TraceID      string      `json:"traceId"`
	SpanID       string      `json:"spanId"`
	ParentSpanID string      `json:"parentSpanId,omitempty"`
	TraceState   string      `json:"traceState,omitempty"`
	Name         string      `json:"name"`
	Kind         int         `json:"kind"`
	Start        string      `json:"startTimeUnixNano"`
	End          string      `json:"endTimeUnixNano"`
	Attributes   []kv        `json:"attributes,omitempty"`
	Status       *spanStatus `json:"status,omitempty"`
}

type spanStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

// nanos is t in Unix nanoseconds as OTLP/JSON spells it, without
// UnixNano's 1678-2262 wrap: outside int64 range the product is
// built in big arithmetic from the Unix seconds and the in-second
// remainder (both always in range). Inside, FormatInt(UnixNano)
// is exact (1 alloc vs the big path's several).
func nanos(t time.Time) string {
	sec := t.Unix()
	// sec*1e9+nanosecond (nanosecond in [0,1e9)) fits int64 for
	// sec in [-9223372036, 9223372035]; sec == 9223372036 only for
	// remainders <= 854775807, so it takes the big path too. The
	// bound covers every real run timestamp.
	if sec >= -9223372036 && sec < 9223372036 {
		return strconv.FormatInt(t.UnixNano(), 10)
	}
	v := new(big.Int).SetInt64(sec)
	v.Mul(v, big.NewInt(1_000_000_000))
	v.Add(v, big.NewInt(int64(t.Nanosecond())))
	return v.String()
}

// sortedPoints orders series so an export is deterministic.
func sortedPoints[V any](m map[point]V) []point {
	return slices.SortedFunc(maps.Keys(m), func(a, b point) int {
		return cmp.Or(cmp.Compare(a.agent, b.agent), cmp.Compare(a.review, b.review), cmp.Compare(a.label, b.label))
	})
}
