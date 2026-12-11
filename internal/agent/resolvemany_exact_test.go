// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"sync"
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
	for _, one := range [][]string{nil, {}, {names[0]}, names[:1]} {
		gotOne := ResolveMany(one)
		wantOne := map[string]string{}
		for _, n := range one {
			if bin := Resolve(n); bin != "" {
				wantOne[n] = bin
			}
		}
		if !maps.Equal(gotOne, wantOne) {
			t.Errorf("ResolveMany(%v) = %v, want %v", one, gotOne, wantOne)
		}
	}
}

// ResolveMany is called repeatedly over one process (Installed, then
// doctor, then resolveTools), so its fan-out must answer every batch
// against the same serial Resolve even with the memo warm from the
// batch before and a different batch size crossing the semaphore limit.
// A fan-out that leaked a prior batch's answers, dropped the short
// batch's tail, or ran a name twice into a flipped present/absent
// answer passes a single cold call and fails the second one here.
func TestResolveManyRepeatedBatchesMatchSerialResolve(t *testing.T) {
	dir := t.TempDir()
	names := make([]string, 0, 2*resolveProbeLimit+7)
	for i := range 2*resolveProbeLimit + 7 {
		switch i % 4 {
		case 0, 3:
			name := "mock-repeat-" + strconv.Itoa(i)
			bin := filepath.Join(dir, name)
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		case 1:
			names = append(names, "mock-repeat-missing-"+strconv.Itoa(i))
		default:
			names = append(names, "mock-repeat-"+strconv.Itoa(i-2))
		}
	}
	t.Setenv("PATH", dir)
	serial := func(batch []string) map[string]string {
		want := map[string]string{}
		for _, name := range batch {
			if bin := Resolve(name); bin != "" {
				want[name] = bin
			}
		}
		return want
	}
	batches := [][]string{names, names[:3], names}
	wants := make([]map[string]string, len(batches))
	for i, batch := range batches {
		wants[i] = serial(batch)
	}
	for i, batch := range batches {
		if got := ResolveMany(batch); !maps.Equal(got, wants[i]) {
			t.Errorf("batch %d (%d names): ResolveMany = %v, want serial %v", i, len(batch), got, wants[i])
		}
	}
	var wg sync.WaitGroup
	gots := make([]map[string]string, 2)
	for k := range gots {
		wg.Go(func() { gots[k] = ResolveMany(names) })
	}
	wg.Wait()
	want := serial(names)
	if len(want) == 0 || len(want) >= len(names) {
		t.Fatalf("premise broken: serial reference holds %d of %d names, want a mix", len(want), len(names))
	}
	for k, got := range gots {
		if !maps.Equal(got, want) {
			t.Errorf("concurrent ResolveMany %d = %v, want serial %v", k, got, want)
		}
	}
}
