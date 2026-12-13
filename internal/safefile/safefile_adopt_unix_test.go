// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package safefile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adoptRegular owns the descriptor it is handed: on either refusal it
// closes that descriptor, so a refused open cannot leak one per prompt
// load. A pipe read end is the live descriptor stat refuses as not
// regular (the FIFO refusal through the public opens); a closed
// descriptor is the stat failure no real path reaches on its own, since a
// file deleted between open and stat still stats fine through its
// descriptor. Both are handed over directly: the contract under test is
// ownership, not the syscall.
func TestAdoptRegularRefusesAndClosesTheDescriptor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gone")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fd := int(f.Fd())
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, _, err := adoptRegular(fd, path)
	if got != nil {
		t.Fatal("adoptRegular handed back a file for a descriptor stat refused")
	}
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("stat failure = %v, want it to name %s", err, path)
	}
	// A live descriptor stat refuses as not regular must be closed by
	// adoptRegular, not left for the caller: that is the leak a refused
	// FIFO open would repeat per prompt load. The pipe read end is the
	// live descriptor; a second wrapper over it answers only while the
	// descriptor is still open.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	pipePath := filepath.Join(dir, "pipe")
	got, _, err = adoptRegular(int(r.Fd()), pipePath)
	if got != nil {
		t.Fatal("adoptRegular handed back a pipe as a regular file")
	}
	if !errors.Is(err, ErrNotRegular) || !strings.Contains(err.Error(), pipePath) {
		t.Fatalf("pipe refusal = %v, want ErrNotRegular naming %s", err, pipePath)
	}
	if _, serr := r.Stat(); serr == nil {
		t.Fatal("adoptRegular left the refused pipe descriptor open")
	}
}
