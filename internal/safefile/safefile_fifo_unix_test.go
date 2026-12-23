// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package safefile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A FIFO at the path is refused rather than blocking the caller forever: a run
// that hangs on a committed node is a run that never reports. The refusal
// closes what it opened.
func TestRefusesAFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		// A missing FIFO node is a machine that cannot run this refusal,
		// and a skip reads as a pass in a green suite: say which gate is
		// skipped so the absence is visible, as the LoadState FIFO test
		// in internal/selfupdate does.
		t.Fatalf("cannot create a FIFO here: %v (a skipped gate reads as a passed FIFO refusal)", err)
	}
	for _, tc := range []struct {
		name string
		open func(string) error
	}{
		{"OpenRead", func(p string) error { f, _, err := OpenRead(p); return closeErr(f, err) }},
		{"Append", func(p string) error { f, _, err := Append(p, 0o600); return closeErr(f, err) }},
		{"both ways", func(p string) error { f, _, err := Open(p, syscall.O_RDWR, 0); return closeErr(f, err) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() { done <- tc.open(fifo) }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatalf("%s opened the FIFO at %s", tc.name, fifo)
				}
				if !strings.Contains(err.Error(), fifo) {
					t.Fatalf("%s refused without naming the path: %v", tc.name, err)
				}
				// A writer that would not wait is turned away only while
				// nobody has the FIFO open for reading.
				fd, err := syscall.Open(fifo, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
				if err == nil {
					syscall.Close(fd)
					t.Fatalf("%s left the refused FIFO open", tc.name)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("%s blocked on the FIFO at %s", tc.name, fifo)
			}
		})
	}
}

// The last byte is read of a regular file only, and nothing else is waited for.
func TestLastByte(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	for name, text := range map[string]string{"whole": "a\nb\n", "cut": "a\nb", "empty": ""} {
		if err := os.WriteFile(at(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(
		os.Symlink(at("whole"), at("link")),
		syscall.Mkfifo(at("fifo"), 0o600),
	); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		last byte
		ok   bool
	}{
		{"whole", '\n', true},
		{"cut", 'b', true},
		{"empty", 0, false},
		{"missing", 0, false},
		{"link", 0, false},
		{"fifo", 0, false},
		{".", 0, false},
	} {
		if last, ok := LastByte(at(tc.name)); last != tc.last || ok != tc.ok {
			t.Errorf("%s: %q, %v, want %q, %v", tc.name, last, ok, tc.last, tc.ok)
		}
	}
}
