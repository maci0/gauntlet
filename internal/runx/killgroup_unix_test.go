// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package runx

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestKillGroup(t *testing.T) {
	KillGroup(nil, syscall.SIGKILL)
	KillGroup(&exec.Cmd{}, syscall.SIGKILL)
	KillGroup(&exec.Cmd{Process: &os.Process{Pid: 0}}, syscall.SIGKILL)
	KillGroup(&exec.Cmd{Process: &os.Process{Pid: -1}}, syscall.SIGKILL)

	// Same contract as the Cancel case above, observed the only way it can
	// be: a live child in its own group must survive a call that names a
	// caller-scoped pid.
	victim := exec.Command("sleep", "30")
	victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = victim.Process.Kill()
		_ = victim.Wait()
	}()
	for _, pid := range []int{0, -1} {
		KillGroup(&exec.Cmd{Process: &os.Process{Pid: pid}}, syscall.SIGKILL)
		if err := victim.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("KillGroup with pid %d signalled the caller's process group: %v", pid, err)
		}
	}

	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	KillGroup(cmd, syscall.SIGKILL)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected killed process to return exit error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("process was not terminated by KillGroup")
	}
}
