// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain points the state root at an empty directory for the whole package.
//
// Every parseFlags call reaches configureAgents, which reads agents.json from
// the state root, and the root is the XDG state directory unless GAUNTLET_HOME
// says otherwise. Left alone that is the operator's own, so what the suite asserts
// depends on what the machine happens to carry: a definition written for real
// work is loaded into the tests, and the second parseFlags in the process then
// fails to register it again and reports the clash. A run of the suite on a
// workstation with a real agents.json is not the same run as CI's.
//
// A fresh directory holds no definitions, which is the state a new install is
// in. Tests that want definitions in the root set GAUNTLET_HOME themselves,
// and t.Setenv restores the value this sets when they are done.
//
// XDG_STATE_HOME is cleared for the same reason: a test that empties
// GAUNTLET_HOME and points HOME at a scratch directory would otherwise still
// resolve the operator's own state directory and write to it.
//
// TMPDIR is replaced by its own resolved path first. Every journal here goes
// through the private mkdir chain, which refuses a state root reached through a
// component that is not a real directory, and macOS's system TMPDIR is
// /var/folders/..., reached through the /var link to private/var: the scratch
// root would be refused as "/var is not a real directory" and dozens of tests
// would fail on a correct setup. Resolved once, plain `go test` agrees with
// `make test`, whose TMPDIR already is a real path; t.TempDir() reads TMPDIR,
// so this is what every test below picks up. CONTRIBUTING states the rule.
//
// OTEL_SDK_DISABLED keeps every review run here off the machine's metrics
// port, 127.0.0.1:9464 by default, which an operator's own run may hold;
// internal/telemetry tests the endpoint on a free port.
func TestMain(m *testing.M) {
	if base, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		os.Setenv("TMPDIR", base)
	}
	dir, err := os.MkdirTemp("", "gauntlet-state")
	if err != nil {
		panic("gauntlet: cannot create a temporary state root: " + err.Error())
	}
	os.Setenv("GAUNTLET_HOME", dir)
	os.Unsetenv("XDG_STATE_HOME")
	os.Setenv("OTEL_SDK_DISABLED", "true")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// buildSchema reads the process-wide schema FlagSet (sync.OnceValues) and
// the cached summary field docs from every goroutine; each builder must
// return the sequential document byte for byte. A shared slice sorted or
// edited in place would show up here as one worker's copy differing. The
// Items deep copy is pinned the same way: an edit through one build's
// Items must not reach the next build's, or concurrent builders race on
// the cached element's fields.
func TestConcurrentSchemaBuildsMatchSequential(t *testing.T) {
	want, err := json.Marshal(buildSchema())
	if err != nil {
		t.Fatal(err)
	}
	const workers = 8
	got := make([][]byte, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			got[i], errs[i] = json.Marshal(buildSchema())
		})
	}
	wg.Wait()
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if !bytes.Equal(got[i], want) {
			t.Fatalf("worker %d schema differs from the sequential build", i)
		}
	}
	// An edit through one copy's Items must not corrupt the cache a later
	// build reads: the slice copy alone leaves Items aliasing the cached
	// element. Concurrent writers to Items here would also race under
	// -race if the copy stayed shallow.
	fields := summaryFieldDocs()
	for i := range fields {
		if fields[i].Items != nil {
			fields[i].Items.Type = "corrupted"
			break
		}
	}
	for _, f := range summaryFieldDocs() {
		if f.Items != nil && f.Items.Type == "corrupted" {
			t.Fatalf("cached %s Items corrupted through a copy", f.Name)
		}
	}
}

// Schema arg types follow the flag value kind, not DefValue spelling:
// durations keep unit spelling as strings the flag's own parser
// accepts (humanize spells a default "30m00s"; parseDuration takes one
// unit, so the schema spells it "30m"), counts stay integers, and
// flags with no default (--seed, --usage-limit) stay bare strings.
func TestSchemaArgTypesMatchFlagKinds(t *testing.T) {
	doc := buildSchema()
	want := map[string]struct {
		typ string
		def any
	}{
		"--timeout":         {"string", "30m"},
		"--runtime":         {"string", "0s"},
		"--suggest-timeout": {"string", "30m"},
		"--usage-limit":     {"string", nil},
		"--seed":            {"string", nil},
		"--jobs":            {"integer", 1},
		"--token-budget":    {"integer", 0},
	}
	seen := map[string]bool{}
	check := func(args []schemaArg) {
		for _, a := range args {
			w, ok := want[a.Name]
			if !ok {
				continue
			}
			seen[a.Name] = true
			if a.Type != w.typ {
				t.Errorf("%s type = %q, want %q", a.Name, a.Type, w.typ)
			}
			if !a.Default.set && w.def != nil {
				t.Errorf("%s default unset, want %#v", a.Name, w.def)
			} else if w.def == nil && a.Default.set {
				t.Errorf("%s default = %#v, want none", a.Name, a.Default.v)
			} else if w.def != nil {
				wantJSON, _ := json.Marshal(w.def)
				gotJSON, _ := json.Marshal(a.Default.v)
				if !bytes.Equal(gotJSON, wantJSON) {
					t.Errorf("%s default = %#v, want %#v", a.Name, a.Default.v, w.def)
				}
			}
		}
	}
	check(doc.GlobalArgs)
	for _, c := range doc.Commands {
		check(c.Args)
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("schema is missing %s", name)
		}
	}
	// Every published duration default must parse back through the
	// flag's own parser: "30m00s" and "1h05m" are humanize spellings
	// parseDuration refuses (one unit only), so a consumer handing the
	// schema default to the flag would get a parse error.
	for _, name := range []string{"--timeout", "--runtime", "--suggest-timeout"} {
		for _, c := range doc.Commands {
			for _, a := range c.Args {
				if a.Name == name {
					if s, ok := a.Default.v.(string); !ok {
						t.Errorf("%s default is %T %v, want a duration string", name, a.Default.v, a.Default.v)
					} else if _, err := parseDuration(s); err != nil {
						t.Errorf("%s published default %q does not parse: %v", name, s, err)
					}
				}
			}
		}
	}
}

// durationSpelling must round-trip every spelling humanize.Duration
// produces through parseDuration at whole-second precision, including
// the compound spellings ("30m00s", "1h05m") the parser itself refuses.
func TestDurationSpellingRoundTripsHumanize(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{45 * time.Second, "45s"},
		{90 * time.Second, "90s"},
		{30 * time.Minute, "30m"},
		{65 * time.Minute, "65m"},
		{time.Hour, "1h"},
		{65*time.Minute + 30*time.Second, "3930s"},
		{2 * time.Hour, "2h"},
		{24 * time.Hour, "1d"},
		{48 * time.Hour, "2d"},
		{25 * time.Hour, "25h"},
	} {
		got := durationSpelling(c.d)
		if got != c.want {
			t.Errorf("durationSpelling(%s) = %q, want %q", c.d, got, c.want)
		}
		back, err := parseDuration(got)
		if err != nil {
			t.Errorf("parseDuration(%q) from %s: %v", got, c.d, err)
			continue
		}
		if back != c.d {
			t.Errorf("round trip %s -> %q -> %s, want %s", c.d, got, back, c.d)
		}
	}
	// The humanize spelling that started this: compound, refused.
	if _, err := parseDuration("30m00s"); err == nil {
		t.Error("parseDuration accepted compound 30m00s; the schema spelling is no longer needed")
	}
	if !strings.HasSuffix(durationSpelling(30*time.Minute), "m") {
		t.Error("30 minutes must spell as minutes, not seconds")
	}
	// A negative duration spells "0s" like humanize.Duration clamps it:
	// parseDuration refuses negatives, so a negative modulo spelling
	// would publish a default no consumer can pass back.
	for _, d := range []time.Duration{-90 * time.Second, -24 * time.Hour, -1500 * time.Millisecond} {
		if got := durationSpelling(d); got != "0s" {
			t.Errorf("durationSpelling(%s) = %q, want %q", d, got, "0s")
		}
	}
}

// An integer flag default past 2^53 cannot round-trip through a JSON
// consumer reading numbers as float64: 9007199254740993 reads back
// 9007199254740992. The uint case already omits such a default; the
// signed intFlag and the Func-flag fallthrough must do the same in
// both directions. Exactly -2^53 and 2^53-1 are exact in float64.
func TestFlagArgOmitsIntegerDefaultsPastFloat53(t *testing.T) {
	cases := []struct {
		def  string
		set  bool
		past bool
	}{
		{def: "9007199254740992", set: true},
		{def: "9007199254740991", set: true},
		{def: "-9007199254740992", set: true},
		{def: "9007199254740993", past: true},
		{def: "-9007199254740993", past: true},
		{def: strconv.FormatInt(math.MaxInt64, 10), past: true},
		{def: strconv.FormatInt(math.MinInt64, 10), past: true},
		{def: "42", set: true},
		{def: "-42", set: true},
	}
	for _, c := range cases {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		v, _ := strconv.Atoi(c.def)
		fs.Var(intFlag{dst: &v}, "n", "")
		got := flagArg(fs, flagDoc{Long: "n"})
		if got.Type != "integer" {
			t.Errorf("intFlag def %s: type = %q, want integer", c.def, got.Type)
		}
		if c.past && got.Default.set {
			t.Errorf("intFlag def %s: default published as %#v, want omitted (past 2^53)", c.def, got.Default.v)
		}
		if c.set && !got.Default.set {
			t.Errorf("intFlag def %s: default omitted, want published", c.def)
		}
		if c.set && got.Default.set {
			b, _ := json.Marshal(got.Default.v)
			var f float64
			if err := json.Unmarshal(b, &f); err != nil {
				t.Fatal(err)
			}
			if strconv.FormatFloat(f, 'f', 0, 64) != c.def {
				t.Errorf("intFlag def %s: float64 consumer reads %v", c.def, f)
			}
		}
		fs3 := flag.NewFlagSet("t", flag.ContinueOnError)
		fs3.Func("n", "", func(string) error { return nil })
		fs3.Lookup("n").DefValue = c.def
		got3 := flagArg(fs3, flagDoc{Long: "n"})
		if c.past && got3.Default.set {
			t.Errorf("func def %s: default published as %#v, want omitted (past 2^53)", c.def, got3.Default.v)
		}
		if c.def == "42" && c.set && !got3.Default.set {
			t.Errorf("func def %s: default omitted, want published", c.def)
		}
	}
}
