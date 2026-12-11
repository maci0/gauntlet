// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// ResolveMany's contract is exact: its result equals the serial Resolve
// over the same names and PATH. The concurrent fan-out must not depend on
// batch size, so this probes more names than the semaphore admits, with
// duplicates, comparing every entry against the one-thread reference on a
// PATH holding both present and absent names. A skipped or duplicated
// probe, or a present/absent flip, fails here.
func TestResolveManyMatchesSerialResolve(t *testing.T) {
	dir := t.TempDir()
	present := make(map[string]string)
	names := make([]string, 0, 3*resolveProbeLimit+5)
	for i := range 3*resolveProbeLimit + 5 {
		switch i % 3 {
		case 0:
			name := "mock-many-" + strconv.Itoa(i)
			bin := filepath.Join(dir, name)
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			present[name] = bin
			names = append(names, name)
		case 1:
			names = append(names, "mock-many-missing-"+strconv.Itoa(i))
		default:
			names = append(names, "mock-many-"+strconv.Itoa(i-2))
		}
	}
	t.Setenv("PATH", dir)
	resolved := ResolveMany(names)
	if len(resolved) != len(present) {
		t.Fatalf("ResolveMany = %v names, want the %v present names", resolved, present)
	}
	for name, want := range present {
		if got := resolved[name]; got != want {
			t.Errorf("ResolveMany[%q] = %q, want %q", name, got, want)
		}
		if serial := Resolve(name); serial != want {
			t.Errorf("serial Resolve(%q) = %q, want %q", name, serial, want)
		}
	}
	for _, name := range names {
		if _, ok := present[name]; ok {
			continue
		}
		if got, ok := resolved[name]; ok {
			t.Errorf("ResolveMany[%q] = %q, want absent", name, got)
		}
		if serial := Resolve(name); serial != "" {
			t.Errorf("serial Resolve(%q) = %q, want absent", name, serial)
		}
	}
	for _, batch := range [][]string{nil, {}, {names[0]}, names[:1]} {
		got := ResolveMany(batch)
		want := map[string]string{}
		for _, name := range batch {
			if bin := Resolve(name); bin != "" {
				want[name] = bin
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("ResolveMany(%v) = %v, want %v", batch, got, want)
		}
	}
}
