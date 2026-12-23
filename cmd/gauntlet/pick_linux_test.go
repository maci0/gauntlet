// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// openTerminal returns the terminal side of a new pseudo-terminal, for a
// command that refuses to run without one.
func openTerminal(t *testing.T) *os.File {
	t.Helper()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	t.Cleanup(func() { ptmx.Close() })
	var unlock, n uint32
	for _, call := range []struct {
		req uintptr
		arg *uint32
	}{{syscall.TIOCSPTLCK, &unlock}, {syscall.TIOCGPTN, &n}} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), call.req, uintptr(unsafe.Pointer(call.arg))); errno != 0 {
			t.Fatal(errno)
		}
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	return tty
}

// Ctrl-C while the launcher still reads the repository is an interruption, not
// a repository that cannot be read.
func TestPickInterruptedWhileReadingTheRepositoryExits130(t *testing.T) {
	dir, _ := gitRepo(t, "package main\n")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, started := t.TempDir(), filepath.Join(t.TempDir(), "started")
	writeScript(t, filepath.Join(bin, "git"), `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = status ]; then
    : > '`+started+`'
    exec sleep 30
  fi
done
exec '`+git+`' "$@"
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GAUNTLET_TUI", "")

	tty := openTerminal(t)
	realIn, realOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = tty, tty
	defer func() { os.Stdin, os.Stdout = realIn, realOut }()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	exited := make(chan int, 1)
	go func() { exited <- cmdPick(ctx, io.Discard, &options{resolvedDirs: []string{dir}}) }()
	waitFor(t, "git status to start", func() bool {
		_, err := os.Stat(started)
		return err == nil
	})
	cancel()
	if code := <-exited; code != exitInterrupted {
		t.Errorf("exit code %d, want %d", code, exitInterrupted)
	}
}
