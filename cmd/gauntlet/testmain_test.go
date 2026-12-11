// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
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
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// buildSchema reads the process-wide schema FlagSet (sync.OnceValues) and
// the cached summary field docs from every goroutine; each builder must
// return the sequential document byte for byte. A shared slice sorted or
// edited in place would show up here as one worker's copy differing.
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
