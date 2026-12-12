// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// FuzzDecodeWebState drives decodeWebState, the strict body decoder behind
// every stateful web route (argv preview, dry-run, launch). The body is
// untrusted: any holder of the loopback token, and any page that reaches
// the loopback server, controls every byte, and a decoded state becomes
// argv a run executes. The hazard is not a panic in encoding/json -- it is
// a body decoded loosely into a state the form never sent: a type error
// swallowed into an all-zero value would launch the default directory
// with unlimited loops, and a second JSON value silently ignored would
// let one body carry two states. So the oracle is the strictness the
// handler promises, checked against a reference decode built on the
// standard library alone: whatever the reference accepts as exactly one
// strict webState value, decodeWebState must accept with the same value;
// whatever it refuses, decodeWebState must refuse. The handler's HTTP
// result is checked too: a refusal is a 400 on the wire, never a 200
// carrying an empty state.
func FuzzDecodeWebState(f *testing.F) {
	seeds := []string{
		`{"dir":"/repo","jobs":2}`,
		`{"state":{"dir":"/repo","jobs":2,"selectedReviews":["sec-review"]}}`,
		`{"state":{"dir":"/repo"},"dir":"/other"}`,
		`{"seed":12345}`,
		`{"seed":"18446744073709551615"}`,
		`{"seed":"0x1f"}`,
		`{"seed":1.5}`,
		`{"seed":-1}`,
		`{"seed":18446744073709551616}`,
		`{"jobs":1.5}`,
		`{"jobs":"2"}`,
		`{"jobs":null}`,
		`{"unknownField":1}`,
		`{"state":{"unknownField":1}}`,
		`{"state":null}`,
		`{"state":"nope"}`,
		`{"state":{"dir":"/repo"}} {"dir":"/other"}`,
		`{"dir":"/repo"} trailing`,
		`{"dir":"/repo"}{"dir":"/other"}`,
		``,
		`{`,
		`null`,
		`[]`,
		`"string"`,
		`123`,
		"\x00\x01\x02",
		"\xff\xfe invalid utf8",
		`{"dir":"` + strings.Repeat("a", 4096) + `"}`,
		strings.Repeat(`{"a":`, 200) + strings.Repeat("}", 200),
		`{"usageLimit":1e999}`,
		`{"usageLimit":-1.5}`,
		`{"retries":2147483648}`,
		`{"selectedAgents":[{"tool":"claude","model":"m@x","effort":"high"}]}`,
		`{"selectedAgents":"claude"}`,
		`{"stream":false}`,
		`{"stream":null}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		// Reference acceptance: exactly one JSON value, strict fields,
		// in either the flat or the {"state": ...} wrapper shape. This
		// mirrors decodeWebState's probe without borrowing its code, so
		// a drift in either is visible as a disagreement.
		want, wantOK := referenceWebState(body)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/argv", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		got, ok := decodeWebState(rec, req)
		if ok != wantOK {
			t.Fatalf("decodeWebState(%q) ok=%v, reference ok=%v (status %d)", body, ok, wantOK, rec.Code)
		}
		if !ok {
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("decodeWebState(%q) refused with status %d, want 400", body, rec.Code)
			}
			if !reflect.DeepEqual(got, webState{}) {
				t.Fatalf("decodeWebState(%q) refused but returned %+v, want zero state", body, got)
			}
			return
		}
		if rec.Code != http.StatusOK {
			// decodeWebState writes nothing on success; httptest's
			// recorder defaults to 200 only once a write happens, so a
			// non-200 here means an error write raced the decode.
			t.Fatalf("decodeWebState(%q) accepted with status %d, want no error write", body, rec.Code)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("decodeWebState(%q) = %+v, reference = %+v", body, got, want)
		}
		// Round trip: a state the decoder accepted re-encodes and
		// re-decodes to itself. A field the custom seed parser or a
		// probe branch dropped on the way in would vanish here.
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("accepted state does not re-encode: %v", err)
		}
		var again webState
		if err := decodeWebStrict(encoded, &again); err != nil {
			t.Fatalf("accepted state %s does not re-decode: %v", encoded, err)
		}
		if !reflect.DeepEqual(again, got) {
			t.Fatalf("state %s round-tripped to %+v, want %+v", encoded, again, got)
		}
		// No numeric field may be non-finite: buildWebArgv formats
		// UsageLimit with FormatFloat, and Inf/NaN would spell an
		// argv the flag parser then has to refuse (or worse, accept).
		if math.IsInf(got.UsageLimit, 0) || math.IsNaN(got.UsageLimit) {
			t.Fatalf("accepted state carries non-finite usageLimit %v for %q", got.UsageLimit, body)
		}
	})
}

// referenceWebState is the independent oracle for FuzzDecodeWebState: the
// acceptance decodeWebState documents, rebuilt from the standard library
// so the fuzzer compares two implementations of the same contract.
func referenceWebState(body []byte) (webState, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(body, &probe); err != nil {
		return webState{}, false
	}
	one := func(v any) bool {
		d := json.NewDecoder(bytes.NewReader(body))
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			return false
		}
		var extra json.RawMessage
		return errorsIsEOF(d.Decode(&extra))
	}
	if _, wrapped := probe["state"]; wrapped {
		var cw struct {
			State webState `json:"state"`
		}
		if !one(&cw) {
			return webState{}, false
		}
		return cw.State, true
	}
	var st webState
	if !one(&st) {
		return st, oneOK(&st)
	}
	return st, true
}

func oneOK(st *webState) bool { return false }

func errorsIsEOF(err error) bool { return err == io.EOF }
