// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A restore that archived the journals but dropped presets/ read as whole
// on every count history carried, because no count named the directory:
// the drill in docs/RUNS.md compared six members and the seventh, the one
// the backup recipe now names, was verified by listing directories by
// hand. presetsOnDisk is the count that closes it, read from the tree the
// caller names so a restored copy is counted as archived, not as whatever
// this process resolved.
func TestPresetsOnDiskCountsTheArchivedDirectory(t *testing.T) {
	dir := t.TempDir()
	if n, err := presetsOnDisk(dir); err != nil || n != 0 {
		t.Fatalf("empty dir = %d, %v; want 0, nil", n, err)
	}
	writeFile := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("one.json")
	writeFile("two.json")
	// A stale atomic-write temp and a stray entry are not presets a
	// restore can lose; counting them would make a clean restore read short.
	writeFile(".preset-123456")
	writeFile("notes.txt")
	if err := os.Mkdir(filepath.Join(dir, "dir.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if n, err := presetsOnDisk(dir); err != nil || n != 2 {
		t.Fatalf("dir with two presets = %d, %v; want 2, nil", n, err)
	}
	// A tree that never held presets has no directory at all: zero, not an
	// error, mirroring a missing agents.json.
	if n, err := presetsOnDisk(filepath.Join(dir, "absent")); err != nil || n != 0 {
		t.Fatalf("absent dir = %d, %v; want 0, nil", n, err)
	}
	// A path that is a file cannot be read as a directory: an error rather
	// than a zero, because it is not a tree that held no presets.
	if _, err := presetsOnDisk(filepath.Join(dir, "one.json")); err == nil {
		t.Fatal("a file as the presets directory reported no error")
	}
}
