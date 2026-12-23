// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
//
// GIT_CONFIG_GLOBAL keeps the operator's git configuration out: commit signing
// alone would ask their key agent about every commit a fixture makes.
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
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// buildSchema reads the process-wide schema FlagSet (sync.OnceValue) from
// every goroutine; each builder must return the sequential document byte for
// byte.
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
}

// Schema arg types follow the flag value kind, not DefValue spelling:
// durations keep unit spelling as strings the flag's own parser
// accepts (humanize spells a default "30m00s"; parseDuration takes one
// unit, so the schema spells it "30m"), counts stay integers, and
// flags with no default (--seed, --usage-limit) stay bare strings. A switch
// always has one, whichever command it belongs to.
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
		"--once":            {"boolean", false},
		"--stream":          {"boolean", true},
		"--json":            {"boolean", false},
		"--check":           {"boolean", false},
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
			if a.Default == nil && w.def != nil {
				t.Errorf("%s default unset, want %#v", a.Name, w.def)
			} else if w.def == nil && a.Default != nil {
				t.Errorf("%s default = %#v, want none", a.Name, a.Default)
			} else if w.def != nil {
				wantJSON, _ := json.Marshal(w.def)
				gotJSON, _ := json.Marshal(a.Default)
				if !bytes.Equal(gotJSON, wantJSON) {
					t.Errorf("%s default = %#v, want %#v", a.Name, a.Default, w.def)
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
	// flag's own parser.
	for _, name := range []string{"--timeout", "--runtime", "--suggest-timeout"} {
		for _, c := range doc.Commands {
			for _, a := range c.Args {
				if a.Name == name {
					if s, ok := a.Default.(string); !ok {
						t.Errorf("%s default is %T %v, want a duration string", name, a.Default, a.Default)
					} else if _, err := parseDuration(s); err != nil {
						t.Errorf("%s published default %q does not parse: %v", name, s, err)
					}
				}
			}
		}
	}
}

// durationSpelling must round-trip every spelling humanize.Duration
// produces through parseDuration at whole-second precision.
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
