// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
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
	t.serveMetrics(w, r)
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
func (t *Telemetry) serveMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", promContentType)
	_, _ = io.WriteString(w, t.exposition()) // a scraper that hung up has nothing to tell
}

func (t *Telemetry) exposition() string {
	var b strings.Builder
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
	for _, a := range t.resource {
		info = append(info, labelName(a.Key)+`="`+labelValue.Replace(a.Value["stringValue"])+`"`)
	}
	fmt.Fprintf(&b, "target_info{%s} 1\n", strings.Join(info, ","))

	// Clone the series under the lock and format after it drops, as
	// exportMetrics does: a scrape otherwise holds the lock Consume takes
	// per review for the whole exposition build.
	t.mu.Lock()
	tokens, reviews := maps.Clone(t.tokens), maps.Clone(t.reviews)
	durations := make(map[point]histogram, len(t.durations))
	for p, h := range t.durations {
		durations[p] = histogram{count: h.count, sum: h.sum, buckets: slices.Clone(h.buckets)}
	}
	inFlight := t.inFlight
	t.mu.Unlock()
	if len(tokens) > 0 {
		family("gauntlet_tokens_total", "counter", "Tokens agents reported; thinking is part of output.")
		for _, p := range sortedPoints(tokens) {
			fmt.Fprintf(&b, "gauntlet_tokens_total{%s} %d\n", series(p, "gauntlet_token_type"), max(tokens[p], 0))
		}
	}
	if len(reviews) > 0 {
		family("gauntlet_reviews_total", "counter", "Review attempts finished, by status.")
		for _, p := range sortedPoints(reviews) {
			fmt.Fprintf(&b, "gauntlet_reviews_total{%s} %d\n", series(p, "gauntlet_status"), max(reviews[p], 0))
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
			fmt.Fprintf(&b, "gauntlet_review_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", s, h.count)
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
