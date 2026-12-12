// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"strings"
	"testing"
)

// FuzzParseTraceparent drives the W3C traceparent validator with
// arbitrary environment strings. The value crosses a trust boundary:
// GAUNTLET_TRACEPARENT comes from the operator's environment, but the
// caller may forward a header received from an untrusted service, and
// an accepted trace/parent id is carried into every span this process
// exports. A validator that accepts a malformed id (uppercase hex,
// all-zero id, wrong field width, version ff, extra fields under
// version 00) would continue a trace the sender never validly started.
//
// The oracle below is written independently from the W3C grammar
// (version-trace-parent-flags, lowercase hex, version 00 forbids extra
// fields, ff forbidden, zero ids forbidden), not by calling the code
// under test, so a fault in the scan cannot agree with itself.
func FuzzParseTraceparent(f *testing.F) {
	seeds := []string{
		inbound,
		"",
		"   ",
		"00-" + inboundTrace + "-" + inboundParent + "-01",
		"cc-" + inboundTrace + "-" + inboundParent + "-01-future",
		"00-" + inboundTrace + "-" + inboundParent + "-01-extra",
		"ff-" + inboundTrace + "-" + inboundParent + "-01",
		"00-" + strings.ToUpper(inboundTrace) + "-" + inboundParent + "-01",
		"00-00000000000000000000000000000000-" + inboundParent + "-01",
		"00-" + inboundTrace + "-0000000000000000-01",
		"00-" + inboundTrace + "-" + inboundParent,
		" 00-" + inboundTrace + "-" + inboundParent + "-01 ",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		trace, parent, ok := parseTraceparent(s)

		// Determinism.
		trace2, parent2, ok2 := parseTraceparent(s)
		if trace != trace2 || parent != parent2 || ok != ok2 {
			t.Fatalf("parseTraceparent(%q) is not deterministic: (%q,%q,%v) vs (%q,%q,%v)",
				s, trace, parent, ok, trace2, parent2, ok2)
		}

		wantTrace, wantParent, wantOK := traceparentOracle(s)
		if ok != wantOK {
			t.Fatalf("parseTraceparent(%q) ok=%v, want oracle %v", s, ok, wantOK)
		}
		if !ok {
			if trace != "" || parent != "" {
				t.Fatalf("parseTraceparent(%q) rejected but returned (%q,%q)", s, trace, parent)
			}
			return
		}
		if trace != wantTrace || parent != wantParent {
			t.Fatalf("parseTraceparent(%q) = (%q,%q), want oracle (%q,%q)", s, trace, parent, wantTrace, wantParent)
		}
		// Accepted ids are exactly the lowercase-hex fields, never zero.
		if len(trace) != 32 || len(parent) != 16 {
			t.Fatalf("parseTraceparent(%q) accepted ids of wrong width: trace %d, parent %d", s, len(trace), len(parent))
		}
		if !isLowerHex(trace) || !isLowerHex(parent) || isAllZero(trace) || isAllZero(parent) {
			t.Fatalf("parseTraceparent(%q) accepted invalid ids (%q,%q)", s, trace, parent)
		}
	})
}

// traceparentOracle is an independent W3C traceparent parser: trim
// space, split on '-', require 2-char lowercase-hex version (ff
// forbidden; 00 requires exactly 4 fields), 32-char lowercase-hex
// trace-id and 16-char lowercase-hex parent-id (both non-zero), and a
// 2-char lowercase-hex flags field. Later versions may carry extra
// fields.
func traceparentOracle(s string) (string, string, bool) {
	s = strings.TrimSpace(s)
	f := strings.Split(s, "-")
	if len(f) < 4 {
		return "", "", false
	}
	lowerHex := func(x string) bool {
		if x == "" {
			return false
		}
		for i := 0; i < len(x); i++ {
			c := x[i]
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
		return true
	}
	version := f[0]
	if len(version) != 2 || !lowerHex(version) || version == "ff" {
		return "", "", false
	}
	if version == "00" && len(f) != 4 {
		return "", "", false
	}
	if len(f[1]) != 32 || len(f[2]) != 16 || len(f[3]) != 2 {
		return "", "", false
	}
	if !lowerHex(f[1]) || !lowerHex(f[2]) || !lowerHex(f[3]) {
		return "", "", false
	}
	if strings.Trim(f[1], "0") == "" || strings.Trim(f[2], "0") == "" {
		return "", "", false
	}
	return f[1], f[2], true
}
