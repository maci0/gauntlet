// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// promContentType is the Prometheus text exposition format, version 0.0.4.
const promContentType = "text/plain; version=0.0.4; charset=utf-8"

// labelValue escapes a label value as the exposition format requires.
var labelValue = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// durationBoundLabels is the exposition spelling of each duration bound, in
// durationBounds order. The bounds are constants, so a scrape formats each
// once here instead of once per series; the spellings are the same float
// formatting exposition used, moved verbatim.
var durationBoundLabels = func() []string {
	labels := make([]string, len(durationBounds))
	for i, bound := range durationBounds {
		labels[i] = strconv.FormatFloat(bound, 'g', -1, 64)
	}
	return labels
}()

// serveMetricsHostFenced refuses a scrape whose Host does not name this
// listener, the same DNS-rebinding fence the web UI applies: the bind is
// loopback, so any browser page that rebinds its name to 127.0.0.1 reaches
// the socket, and a Host naming the listener is what a same-machine
// scraper sends. A missing port is accepted only on port 80.
func (t *Telemetry) serveMetricsHostFenced(w http.ResponseWriter, r *http.Request) {
	if !loopbackAuthority(r.Host, t.promAddr) {
		http.Error(w, "host not allowed", http.StatusForbidden)
		return
	}
	// Only GET/HEAD scrape: a POST to /metrics is a 405 naming GET, HEAD,
	// as every sibling read route answers, never the exposition under
	// the wrong verb. The mux pattern already refuses other verbs; this
	// guard keeps the fence (host, then auth) ahead of the method answer,
	// as the web shell does.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if t.promToken != "" && !promTokenAuthorized(r, t.promToken) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="gauntlet metrics"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	t.serveMetrics(w, r)
}

// promTokenAuthorized reports whether r carries the configured scrape
// bearer token. Constant-time, and an empty presented token never matches:
// two empties compare equal under ConstantTimeCompare, which would turn
// a tokenless scrape into authorization on a tokenless endpoint.
func promTokenAuthorized(r *http.Request, token string) bool {
	if token == "" {
		return false
	}
	after, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || after == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(after), []byte(token)) == 1
}

// loopbackAuthority reports whether authority names listenAddr (host:port):
// the port must match and the host must be loopback (localhost or a
// loopback IP), which is every spelling a loopback bind accepts.
func loopbackAuthority(authority, listenAddr string) bool {
	_, listenPort, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return false
	}
	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		if listenPort != "80" {
			return false
		}
		host, port = strings.Trim(authority, "[]"), "80"
	}
	if port != listenPort {
		return false
	}
	return strings.EqualFold(host, "localhost") || loopback(host)
}

// serveMetrics writes the instruments in the text exposition format, under
// the names a collector derives from the OTLP push: dots become underscores,
// counters gain _total, and the duration gains its unit.
func (t *Telemetry) serveMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", promContentType)
	// Metrics change under every scrape, so no cache may reuse one:
	// no-store, as every API answer carries. HEAD is GET without a body.
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(t.exposition())))
		return
	}
	_, _ = io.WriteString(w, t.exposition()) // a scraper that hung up has nothing to tell
}

func (t *Telemetry) exposition() string {
	// Formatted after snapshotSeries drops the lock, as exportMetrics
	// does: a scrape otherwise holds the lock Consume takes per review
	// for the whole exposition build.
	tokens, reviews, durations, lastSpan, inFlight := t.snapshotSeries()

	var b strings.Builder
	b.Grow(512 + len(tokens)*160 + len(reviews)*160 + len(durations)*(len(durationBounds)+3)*120)
	family := func(name, kind, help string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
	}
	series := func(p point, label string) string {
		s := `gen_ai_agent_name="` + labelValue.Replace(p.agent) + `",gauntlet_review="` + labelValue.Replace(p.review) + `"`
		if label != "" {
			s += "," + label + `="` + labelValue.Replace(p.label) + `"`
		}
		return s
	}
	float := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

	family("target_info", "gauge", "Target metadata")
	var info []string
	// The scrape is readable by any local process on the loopback port, so
	// it carries only the identity labels a scraper needs: operator-set
	// resource attributes (which stay on the OTLP push to the operator's
	// own collector) are not repeated here. The run id stays, as the pivot
	// between a scrape and the journal.
	for _, a := range t.resource {
		if a.Key != "service.name" && a.Key != "service.version" && a.Key != "gauntlet.run_id" {
			continue
		}
		info = append(info, labelName(a.Key)+`="`+labelValue.Replace(a.Value.StringValue)+`"`)
	}
	fmt.Fprintf(&b, "target_info{%s} 1\n", strings.Join(info, ","))

	// Exemplars link a series to its trace when spans are exported; a
	// metrics-only run names no span its backend holds, so none is emitted.
	withExemplars := t.Tracing()
	promExemplar := func(ex exemplar, value string) string {
		if !withExemplars || ex.traceID == "" {
			return ""
		}
		return " # {" + `trace_id="` + ex.traceID + `",span_id="` + ex.spanID + `"} ` + value
	}
	if len(tokens) > 0 {
		family("gauntlet_tokens_total", "counter", "Tokens agents reported; thinking is part of output.")
		for _, p := range sortedPoints(tokens) {
			v := strconv.FormatInt(max(tokens[p], 0), 10)
			fmt.Fprintf(&b, "gauntlet_tokens_total{%s} %s%s\n", series(p, "gauntlet_token_type"), v, promExemplar(lastSpan[p], v))
		}
	}
	if len(reviews) > 0 {
		family("gauntlet_reviews_total", "counter", "Review attempts finished, by status.")
		for _, p := range sortedPoints(reviews) {
			v := strconv.FormatInt(max(reviews[p], 0), 10)
			fmt.Fprintf(&b, "gauntlet_reviews_total{%s} %s%s\n", series(p, "gauntlet_status"), v, promExemplar(lastSpan[p], v))
		}
		// An attempt with no measured elapsed (0) creates no duration
		// series: a le="0" sample would drag percentiles toward zero and
		// read as a fast review that never ran. With no timed sample at
		// all the family is omitted, as the tokens family is when absent.
		if len(durations) > 0 {
			family("gauntlet_review_duration_seconds", "histogram", "Review attempt wall time.")
		}
		for _, p := range sortedPoints(durations) {
			h, s := durations[p], series(p, "")
			var cum int64
			for i := range durationBounds {
				cum = saturatingAdd64(cum, h.buckets[i])
				fmt.Fprintf(&b, "gauntlet_review_duration_seconds_bucket{%s,le=\"%s\"} %d\n", s, durationBoundLabels[i], cum)
			}
			fmt.Fprintf(&b, "gauntlet_review_duration_seconds_bucket{%s,le=\"+Inf\"} %d%s\n", s, h.count, promExemplar(h.exemplar, strconv.FormatInt(h.count, 10)))
			fmt.Fprintf(&b, "gauntlet_review_duration_seconds_sum{%s} %s\n", s, float(h.sum))
			fmt.Fprintf(&b, "gauntlet_review_duration_seconds_count{%s} %d\n", s, h.count)
		}
	}
	family("gauntlet_reviews_in_flight", "gauge", "Review attempts running now.")
	fmt.Fprintf(&b, "gauntlet_reviews_in_flight %d\n", inFlight)
	return b.String()
}

// labelName maps an attribute key to a Prometheus label name as the OTel
// translation does: every character outside [a-zA-Z0-9_] becomes _, and a
// leading digit gains a key_ prefix.
func labelName(key string) string {
	name := strings.Map(func(r rune) rune {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, key)
	if name != "" && name[0] >= '0' && name[0] <= '9' {
		name = "key_" + name
	}
	return name
}
