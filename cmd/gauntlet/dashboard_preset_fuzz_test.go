// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/runx"
)

// FuzzLoadDashboardPreset drives loadDashboardPreset on bytes planted at a
// preset path, and validate on the decoded value without the filesystem.
// The preset file is the saved dashboard argv replayed on the next run, so
// its decoder is an allowlist: one strict JSON value, no unknown fields, a
// literal absolute cwd, and argv naming only the flags validate admits.
// A harness that only checked for a panic would miss the hazards that
// matter here: a trailing second value smuggled past the EOF check, an
// unknown field absorbed, a credential-bearing argv validate passed, or a
// refusal that names a different reason than the bytes carry. The oracle
// is rebuilt from the documented contract: acceptance is exactly one
// strict decode plus a validate that admits no control runes, no
// credential-shaped text (RedactSecrets/RedactUserinfo are identities on
// every accepted string), a cwd safePresetText accepts, and argv passing
// the same allowlist the test rebuilds key by key.
func FuzzLoadDashboardPreset(f *testing.F) {
	abs := filepath.Join(string(filepath.Separator), "tmp")
	var seeds [][]byte
	add := func(v dashboardPreset) {
		raw, err := json.Marshal(v)
		if err != nil {
			f.Fatal(err)
		}
		seeds = append(seeds, raw)
	}
	add(dashboardPreset{Cwd: abs, Argv: []string{"--dir=" + abs, "--reviews=sec-review", "--agents=claude"}})
	add(dashboardPreset{Cwd: abs, Argv: []string{"--dir=" + abs, "--reviews=sec-review", "--agents=claude", "--once", "--tui=true"}})
	add(dashboardPreset{Cwd: abs, Argv: []string{"--append=opaque"}})
	add(dashboardPreset{Cwd: abs, Argv: []string{"--dir=" + abs, "--reviews=suggest", "--agents=claude"}})
	add(dashboardPreset{Cwd: abs, Argv: []string{"--dir=" + abs, "--reviews=sec-review", "--agents=all"}})
	add(dashboardPreset{Cwd: "$HOME", Argv: []string{"--dir=" + abs, "--reviews=sec-review", "--agents=claude"}})
	add(dashboardPreset{Cwd: "/x\x00y", Argv: []string{"--dir=" + abs, "--reviews=sec-review", "--agents=claude"}})
	for _, s := range []string{
		``,
		`null`,
		`[]`,
		`"x"`,
		`{`,
		`{"cwd":42,"argv":[]}`,
		`{"cwd":"` + abs + `","argv":[],"code":"echo"}`,
		`{"CWD":"` + abs + `","argv":[]}`,
		`{"cwd":"` + abs + `","argv":null}`,
		`{"cwd":"` + abs + `","argv":[1]}`,
		`{"cwd":"` + abs + `","argv":["--dir=` + abs + `","--reviews=sec-review","--agents=claude"]} {"cwd":"/other"}`,
		`{"cwd":"` + abs + `","argv":["--dir=` + abs + `","--reviews=sec-review","--agents=claude"]} trailing`,
		`{"cwd":"` + abs + `","argv":["--dir=` + abs + `","--reviews=sec-review","--agents=claude"]}`,
		"\xff\xfe invalid utf8",
		`{"cwd":"` + abs + `","argv":["--dir=` + abs + `","--reviews=sec-review","--agents=claude","--log=https://user:secret@example.test/log"]}`,
		`{"cwd":"` + abs + `","argv":["--dir=` + abs + `","--reviews=sec-review","--agents=claude","--token-budget=12x"]}`,
		`{"cwd":"` + abs + `","argv":["--dir=` + abs + `","--reviews=sec-review","--agents=claude","--seed=-1"]}`,
		`{"cwd":"` + abs + `","argv":["--dir=` + abs + `","--reviews=sec-review","--agents=claude,codex:opus@high"]}`,
		strings.Repeat(`{"a":`, 100) + strings.Repeat(`}`, 100),
		strings.Repeat("a", maxPresetBytes+1),
	} {
		seeds = append(seeds, []byte(s))
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		// Validate-only oracle on the reference decode: referencePreset
		// is the contract rebuilt from encoding/json alone (one strict
		// value, no unknown fields, UTF-8, size cap) plus preset inertness
		// checks. loadDashboardPreset must accept exactly when that
		// reference accepts, with the same value, and a refusal must
		// carry no half-decoded preset.
		want, wantOK := referencePreset(data)
		if wantOK {
			if err := want.validate(); err != nil {
				t.Fatalf("reference accepted %q but validate refuses: %v", data, err)
			}
		}

		dir := t.TempDir()
		t.Setenv("GAUNTLET_HOME", dir)
		presetDir := filepath.Join(dir, "presets")
		if err := os.MkdirAll(presetDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(presetDir, "fuzz.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := loadDashboardPreset("fuzz")
		if wantOK && err != nil {
			t.Fatalf("loadDashboardPreset(%q) refused: %v", data, err)
		}
		if !wantOK && err == nil {
			t.Fatalf("loadDashboardPreset(%q) accepted %+v, reference refuses", data, got)
		}
		// On a validate refusal the loader returns the decoded preset
		// beside the error; acceptance agreement is the contract.
		if wantOK && !reflect.DeepEqual(got, want) {
			t.Fatalf("loadDashboardPreset(%q) = %+v, reference = %+v", data, got, want)
		}

		// Whatever the strict decode produced (accepted or not), validate
		// on a shallow copy must be inert: determinism, and any preset it
		// admits is credential-free (safePresetText identities hold on
		// cwd and every argv element) and keyed only by the flag allowlist.
		var decoded dashboardPreset
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if derr := dec.Decode(&decoded); derr == nil {
			again := dashboardPreset{Cwd: decoded.Cwd, Argv: slices.Clone(decoded.Argv)}
			if err2, err1 := again.validate(), decoded.validate(); (err1 == nil) != (err2 == nil) {
				t.Fatalf("validate(%q) nondeterministic: %v vs %v", data, err1, err2)
			}
			if verr := decoded.validate(); verr == nil {
				assertPresetInert(t, data, decoded)
			}
			// Round trip across the persistence boundary: an admitted
			// preset marshals (within the size cap) and the strict
			// decode reads back the same value.
			if verr := decoded.validate(); verr == nil {
				raw, merr := json.Marshal(decoded)
				if merr != nil {
					t.Fatalf("admitted preset does not marshal: %v", merr)
				}
				if len(raw) > maxPresetBytes {
					t.Fatalf("admitted preset marshals past the cap: %d bytes", len(raw))
				}
				var back dashboardPreset
				bdec := json.NewDecoder(bytes.NewReader(raw))
				bdec.DisallowUnknownFields()
				if err := bdec.Decode(&back); err != nil {
					t.Fatalf("admitted preset %s does not re-decode: %v", raw, err)
				}
				var extra any
				if err := bdec.Decode(&extra); err != io.EOF {
					t.Fatalf("round-tripped preset carries a second value: %v", err)
				}
				if !reflect.DeepEqual(back, decoded) {
					t.Fatalf("preset drifted across write/read: %+v vs %+v (%q)", back, decoded, raw)
				}
			}
		}
	})
}

// FuzzValidateDashboardPreset drives dashboardPreset.validate and
// validateDashboardArgs through a (cwd, argv) pair, the layer beneath the
// strict JSON decode: a caller that already holds a decoded preset (the
// dashboard export) builds one in memory, so validate is the only gate
// argv replay passes through. Seeded argv is a join/split of a candidate
// string; the assertions are the inertness contract validate promises:
// any admitted preset is credential-free, control-free, UTF-8, carries a
// literal absolute --dir, names only built-in agents and individual
// reviews, and keeps every required flag present with the `--flag=value`
// spelling the allowlist requires for value flags.
func FuzzValidateDashboardPreset(f *testing.F) {
	abs := filepath.Join(string(filepath.Separator), "tmp")
	validArgv := []string{"--dir=" + abs, "--reviews=sec-review", "--agents=claude"}
	for _, argv := range [][]string{
		validArgv,
		{"--dir=" + abs, "--reviews=sec-review,doc-review", "--agents=claude:opus,codex", "--jobs=2", "--once"},
		{"--dir=" + abs, "--reviews=sec-review", "--agents=claude", "--append=opaque"},
		{"--dir=" + abs, "--reviews=sec-review", "--agents=claude", "--push"},
		{"--dir=" + abs, "--reviews=sec-review", "--agents=claude", "--seed=-1"},
		{"--dir=" + abs, "--reviews=sec-review", "--agents=claude", "--log=https://user:secret@example.test/log"},
		{"--dir=$HOME", "--reviews=sec-review", "--agents=claude"},
		{"--dir=" + abs, "--reviews=suggest", "--agents=claude"},
		{"--dir=" + abs, "--reviews=sec-review", "--agents=all"},
		{"--dir=" + abs, "--reviews=sec-review", "--agents=claude", "positional"},
		{},
	} {
		f.Add(abs, strings.Join(argv, "\x00"))
	}
	f.Add(abs, "--dir="+abs+"\x00--reviews=sec-review\x00--agents=claude")
	f.Add("", "")
	f.Add(abs, "\x00")
	f.Add("relative", "--dir="+abs+"\x00--reviews=sec-review\x00--agents=claude")

	f.Fuzz(func(t *testing.T, cwd, joined string) {
		var argv []string
		if joined != "" {
			argv = strings.Split(joined, "\x00")
		}
		p := dashboardPreset{Cwd: cwd, Argv: argv}
		if err := p.validate(); err != nil {
			return
		}
		assertPresetInert(t, []byte(joined), p)
		if err := validateDashboardArgs(p.Argv); err != nil {
			t.Fatalf("validate admitted %q but validateDashboardArgs refuses: %v", p.Argv, err)
		}
	})
}

// assertPresetInert checks the inertness contract every admitted preset
// carries, independent of how it was decoded: safe text everywhere,
// credential redaction is identity, an absolute cwd, and argv drawn only
// from the documented flag allowlist with required flags present.
func assertPresetInert(t *testing.T, data []byte, p dashboardPreset) {
	t.Helper()
	if !filepath.IsAbs(p.Cwd) || !safePresetText(p.Cwd) {
		t.Fatalf("admitted cwd %q is not safe absolute text for %q", p.Cwd, data)
	}
	seen := map[string]bool{}
	for _, arg := range p.Argv {
		if !utf8.ValidString(arg) || strings.ContainsFunc(arg, unicode.IsControl) {
			t.Fatalf("admitted argv %q carries control/invalid text for %q", arg, data)
		}
		if runx.RedactSecrets(arg) != arg {
			t.Fatalf("admitted argv %q survives credential redaction for %q; validate must refuse it", arg, data)
		}
		if runx.RedactUserinfo(arg) != arg {
			t.Fatalf("admitted argv %q survives userinfo redaction for %q; validate must refuse it", arg, data)
		}
		key, value, assigned := strings.Cut(arg, "=")
		switch key {
		case "--dir":
			if !assigned || !filepath.IsAbs(value) || strings.TrimSpace(value) != value ||
				strings.Contains(value, "$") || isGlob(value) {
				t.Fatalf("admitted --dir %q is not literal absolute for %q", arg, data)
			}
			seen["dir"] = true
		case "--reviews":
			if !assigned {
				t.Fatalf("admitted --reviews %q lacks =value for %q", arg, data)
			}
			for name := range strings.SplitSeq(value, ",") {
				if !strings.HasSuffix(name, "-review") {
					t.Fatalf("admitted --reviews %q names non-review %q for %q", arg, name, data)
				}
			}
			seen["reviews"] = true
		case "--agents":
			if !assigned {
				t.Fatalf("admitted --agents %q lacks =value for %q", arg, data)
			}
			seen["agents"] = true
		case "--paths", "--split", "--jobs", "--max-loops", "--max-reviews", "--timeout",
			"--runtime", "--retries", "--token-budget", "--seed":
			if !assigned {
				t.Fatalf("admitted value flag %q lacks =value for %q", arg, data)
			}
		case "--once", "--commit", "--tui", "--quiet", "--raw", "--no-color", "--stream", "--hot-reload":
		default:
			t.Fatalf("admitted argv %q carries unsupported flag for %q", arg, data)
		}
	}
	for _, req := range []string{"dir", "agents", "reviews"} {
		if !seen[req] {
			t.Fatalf("admitted preset lacks required --%s for %q: %v", req, data, p.Argv)
		}
	}
}

// referencePreset is the independent oracle for FuzzLoadDashboardPreset:
// exactly one strict dashboardPreset value within the size cap and valid
// UTF-8, admitted by validate. loadDashboardPreset must agree with it on
// acceptance and on the decoded value.
func referencePreset(data []byte) (dashboardPreset, bool) {
	if len(data) > maxPresetBytes || !utf8.Valid(data) {
		return dashboardPreset{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p dashboardPreset
	if err := dec.Decode(&p); err != nil {
		return dashboardPreset{}, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return dashboardPreset{}, false
	}
	if err := p.validate(); err != nil {
		return dashboardPreset{}, false
	}
	return p, true
}
