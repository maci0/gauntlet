// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"crypto/subtle"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// promContentType is the Prometheus text exposition format, version 0.0.4.
// It has no exemplars: a parser reads one as a malformed timestamp and drops
// the whole scrape, so they are written only in openMetricsContentType.
const (
	promContentType        = "text/plain; version=0.0.4; charset=utf-8"
	openMetricsType        = "application/openmetrics-text"
	openMetricsContentType = openMetricsType + "; version=1.0.0; charset=utf-8"
)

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
	after, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token != "" && ok && after != "" && subtle.ConstantTimeCompare([]byte(after), []byte(token)) == 1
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
	return port == listenPort && loopback(host)
}

// serveMetrics writes the instruments in the text exposition format, under
// the names a collector derives from the OTLP push: dots become underscores,
// counters gain _total, and the duration gains its unit. A scraper that
// accepts OpenMetrics gets it once spans are exported, for the exemplars.
func (t *Telemetry) serveMetrics(w http.ResponseWriter, r *http.Request) {
	openMetrics := t.Tracing() && strings.Contains(r.Header.Get("Accept"), openMetricsType)
	contentType := promContentType
	if openMetrics {
		contentType = openMetricsContentType
	}
	w.Header().Set("Content-Type", contentType)
	// Metrics change under every scrape, so no cache may reuse one:
	// no-store, as every API answer carries. HEAD is GET without a body.
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(t.exposition(openMetrics))))
		return
	}
	_, _ = io.WriteString(w, t.exposition(openMetrics)) // a scraper that hung up has nothing to tell
}

func writeEscapedLabel(b *strings.Builder, s string) {
	start := 0
	for i := 0; i < len(s); i++ {
		var esc string
		switch s[i] {
		case '\\':
			esc = `\\`
		case '"':
			esc = `\"`
		case '\n':
			esc = `\n`
		default:
			continue
		}
		if start < i {
			b.WriteString(s[start:i])
		}
		b.WriteString(esc)
		start = i + 1
	}
	if start < len(s) {
		b.WriteString(s[start:])
	}
}

// exposition renders every instrument. OpenMetrics differs from the text
// format in three ways here: a counter family is named without _total, samples
// may carry exemplars, and the document ends in # EOF.
func (t *Telemetry) exposition(openMetrics bool) string {
	// Formatted after snapshotSeries drops the lock, as exportMetrics
	// does: a scrape otherwise holds the lock Consume takes per review
	// for the whole exposition build.
	tokens, reviews, durations, lastSpan, inFlight := t.snapshotSeries()

	var b strings.Builder
	b.Grow(512 + len(tokens)*160 + len(reviews)*160 + len(durations)*(len(durationBounds)+3)*120)
	var numBuf [64]byte

	writeInt := func(v int64) {
		b.Write(strconv.AppendInt(numBuf[:0], v, 10))
	}
	writeFloat := func(v float64) {
		b.Write(strconv.AppendFloat(numBuf[:0], v, 'g', -1, 64))
	}
	family := func(name, kind, help string) {
		if openMetrics && kind == "counter" {
			name = strings.TrimSuffix(name, "_total")
		}
		b.WriteString("# HELP ")
		b.WriteString(name)
		b.WriteByte(' ')
		b.WriteString(help)
		b.WriteString("\n# TYPE ")
		b.WriteString(name)
		b.WriteByte(' ')
		b.WriteString(kind)
		b.WriteByte('\n')
	}
	writeSeries := func(p point, label string) {
		b.WriteString(`gen_ai_agent_name="`)
		writeEscapedLabel(&b, p.agent)
		b.WriteString(`",gauntlet_review="`)
		writeEscapedLabel(&b, p.review)
		b.WriteByte('"')
		if label != "" {
			b.WriteByte(',')
			b.WriteString(label)
			b.WriteString(`="`)
			writeEscapedLabel(&b, p.label)
			b.WriteByte('"')
		}
	}

	family("target_info", "gauge", "Target metadata")
	b.WriteString("target_info{")
	// The scrape is readable by any local process on the loopback port, so
	// it carries only the identity labels a scraper needs: operator-set
	// resource attributes (which stay on the OTLP push to the operator's
	// own collector) are not repeated here. The run id stays, as the pivot
	// between a scrape and the journal.
	firstInfo := true
	for _, a := range t.resource {
		if a.Key != "service.name" && a.Key != "service.version" && a.Key != "gauntlet.run_id" {
			continue
		}
		if !firstInfo {
			b.WriteByte(',')
		}
		firstInfo = false
		b.WriteString(labelName(a.Key))
		b.WriteString(`="`)
		writeEscapedLabel(&b, a.Value.StringValue)
		b.WriteByte('"')
	}
	b.WriteString("} 1\n")

	writeExemplar := func(ex exemplar) {
		if !openMetrics || ex.traceID == "" {
			return
		}
		b.WriteString(` # {trace_id="`)
		b.WriteString(ex.traceID)
		b.WriteString(`",span_id="`)
		b.WriteString(ex.spanID)
		b.WriteString(`"} `)
		writeFloat(ex.value)
	}
	writeCounter := func(name, help, label string, values map[point]int64) {
		family(name, "counter", help)
		for _, p := range sortedPoints(values) {
			b.WriteString(name)
			b.WriteByte('{')
			writeSeries(p, label)
			b.WriteString("} ")
			writeInt(max(values[p], 0))
			writeExemplar(lastSpan[p])
			b.WriteByte('\n')
		}
	}
	if len(tokens) > 0 {
		writeCounter("gauntlet_tokens_total", "Tokens agents reported; thinking is part of output.", "gauntlet_token_type", tokens)
	}
	if len(reviews) > 0 {
		writeCounter("gauntlet_reviews_total", "Review attempts finished, by status.", "gauntlet_status", reviews)
		// An attempt with no measured elapsed (0) creates no duration
		// series: a le="0" sample would drag percentiles toward zero and
		// read as a fast review that never ran. With no timed sample at
		// all the family is omitted, as the tokens family is when absent.
		if len(durations) > 0 {
			family("gauntlet_review_duration_seconds", "histogram", "Review attempt wall time.")
		}
		for _, p := range sortedPoints(durations) {
			h := durations[p]
			var cum int64
			for i := range durationBounds {
				cum = saturatingAdd64(cum, h.buckets[i])
				b.WriteString("gauntlet_review_duration_seconds_bucket{")
				writeSeries(p, "")
				b.WriteString(`,le="`)
				b.WriteString(durationBoundLabels[i])
				b.WriteString(`"} `)
				writeInt(cum)
				b.WriteByte('\n')
			}
			b.WriteString("gauntlet_review_duration_seconds_bucket{")
			writeSeries(p, "")
			b.WriteString(`,le="+Inf"} `)
			writeInt(h.count)
			writeExemplar(h.exemplar)
			b.WriteString("\ngauntlet_review_duration_seconds_sum{")
			writeSeries(p, "")
			b.WriteString("} ")
			writeFloat(h.sum)
			b.WriteString("\ngauntlet_review_duration_seconds_count{")
			writeSeries(p, "")
			b.WriteString("} ")
			writeInt(h.count)
			b.WriteByte('\n')
		}
	}
	family("gauntlet_reviews_in_flight", "gauge", "Review attempts running now.")
	b.WriteString("gauntlet_reviews_in_flight ")
	writeInt(inFlight)
	b.WriteByte('\n')
	if openMetrics {
		b.WriteString("# EOF\n")
	}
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
