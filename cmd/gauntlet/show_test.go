// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// showByMap is cmdShow's line for one event, by decoding it to a map and
// encoding that.
func showByMap(line []byte, asJSON bool) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	var ev map[string]any
	if dec.Decode(&ev) != nil || ev == nil {
		return "", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "", false
	}
	for name, redact := range showRedact {
		if v, ok := ev[strings.Trim(name, `"`)]; ok {
			ev[strings.Trim(name, `"`)] = redactAny(v, redact)
		}
	}
	prefix := ""
	if !asJSON {
		at, _ := ev["ts"].(string)
		kind, _ := ev["ev"].(string)
		prefix = fmt.Sprintf("%s  %-13s ", showTime(at), normalize.Sanitize(kind))
		delete(ev, "ts")
		delete(ev, "ev")
	}
	rest, err := json.Marshal(ev)
	if err != nil {
		return "", false
	}
	return prefix + normalize.Sanitize(string(rest)) + "\n", true
}

func redactAny(v any, redact func(string) string) any {
	switch v := v.(type) {
	case string:
		return redact(v)
	case []any:
		for i := range v {
			v[i] = redactAny(v[i], redact)
		}
	case map[string]any:
		for key := range v {
			v[key] = redactAny(v[key], redact)
		}
	}
	return v
}

func writeRun(tb testing.TB, data []byte) string {
	tb.Helper()
	const id = "20260826T120000Z-dead"
	dir := filepath.Join(journal.Home(), "runs", "2026-08-26")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), data, 0o600); err != nil {
		tb.Fatal(err)
	}
	return id
}

// showLines are events as the writer spells them, and as a hand or another
// version might.
var showLines = []string{
	`{"ev":"output","ts":"2026-08-26T12:00:00.123456789Z","dir":"/w","review":"sec-review","agent":"claude","loop":1,"text":"a \u003cb\u003e \"q\" \\ é \u0001 \ufffd","line_kind":"text"}`,
	`{"ev":"log","ts":"2026-08-26T12:00:00+02:00","text":"key api_key=sk-abcdefgh12345678 at https://a:b@host/ by op@example.com","control":{"action":"agent-pin","target":"op@example.com","value":"tok=1","boundary":"next","effective_loop":18446744073709551615}}`,
	`{"ev":"run_start","ts":"","agents":["claude","x --token abcdefgh1234","op@example.com",7,null],"seed":18446744073709551615,"elapsed_s":1.0000000000000001}`,
	` { "text" : "\/ \u00e9 \u2028 \ud83d\ude00 \ud800" , "b" : [ 1 , { "z" : 1 , "a" : { "d" : [ ] , "c" : null } } ] , "ev" : 3 , "ts" : false } `,
	`{"agents":"op@example.com","control":["op@example.com"],"dir":null,"text":{"text":"op@example.com"},"ev":null}`,
	`{"agents":{"a":"op@example.com"},"control":{"target":["op@example.com"],"value":null}}`,
	`{}`, `{"ev":"x"}`, `{"ts":"2026-08-26T12:00:00Z","ev":"\u001b[2Jx\u202e","\u0064ir":"op@example.com"}`,
	"{\"text\":\"\xff\u2028<&>\u202e\"}", "{\"\xff\":1}", `{"n":-0,"m":1E+2,"o":0.10}`,
	``, `null`, `[]`, `"ev"`, `{"ev":"log"`, `{"ev":"log"} {}`, `{"ev":"log",}`, `{"a":01}`,
}

func checkShow(t *testing.T, line []byte) {
	t.Helper()
	id := writeRun(t, append(line, '\n'))
	for _, asJSON := range []bool{false, true} {
		want, shown := showByMap(bytes.TrimRight(line, " \t\r\n"), asJSON)
		var got bytes.Buffer
		code := exitOK
		captureStderr(t, func() int { code = cmdShow(&got, id, asJSON); return exitUsage })
		if got.String() != want || (code == exitOK) != shown {
			t.Errorf("show (JSON %t) of %q exited %d with\n%q, want\n%q", asJSON, line, code, got.String(), want)
		}
	}
}

func TestShowRendersAnEventAsItsMap(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	for _, line := range showLines {
		checkShow(t, []byte(line))
	}
}

func FuzzShow(f *testing.F) {
	f.Setenv("GAUNTLET_HOME", f.TempDir())
	for _, line := range showLines {
		f.Add([]byte(line))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		if bytes.IndexByte(line, '\n') >= 0 {
			t.Skip("more than one event")
		}
		v := jsontext.Value(line)
		if v.IsValid(jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true)) && !v.IsValid(jsontext.AllowInvalidUTF8(true)) {
			t.Skip("a map keeps one of two members with one name")
		}
		checkShow(t, line)
	})
}

func BenchmarkShow(b *testing.B) {
	b.Setenv("GAUNTLET_HOME", b.TempDir())
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	now := time.Date(2026, 8, 26, 12, 0, 0, 123456789, time.UTC)
	const events = 10000
	for i := range events {
		ev := runner.Event{
			Kind: runner.EvOutput, Time: now, Dir: "/w", Review: "sec-review", Agent: "claude", Loop: 1, Lane: 1,
			Text: fmt.Sprintf("internal/p/file%d.go:%d: checked the bounds before the copy", i, i),
		}
		if err := enc.Encode(ev); err != nil {
			b.Fatal(err)
		}
	}
	id := writeRun(b, data.Bytes())
	b.SetBytes(int64(data.Len()))
	b.ReportAllocs()
	for b.Loop() {
		if code := cmdShow(io.Discard, id, false); code != exitOK {
			b.Fatalf("show exited %d", code)
		}
	}
}
