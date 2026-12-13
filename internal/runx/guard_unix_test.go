// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package runx

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestGuard(t *testing.T) {
	ctx := context.Background()
	cmd := exec.CommandContext(ctx, "sleep", "5")
	wait := 250 * time.Millisecond
	Guard(cmd, wait)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatal("Guard must set Setpgid = true")
	}
	if cmd.WaitDelay != wait {
		t.Fatalf("WaitDelay = %v, want %v", cmd.WaitDelay, wait)
	}
	if cmd.Cancel == nil {
		t.Fatal("Guard must set Cancel func")
	}
	if err := cmd.Cancel(); err != nil {
		t.Fatalf("Cancel before start = %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Cancel(); err != nil {
		t.Fatalf("Cancel running process = %v", err)
	}
	_ = cmd.Wait()

	// A zero or negative PID must not reach syscall.Kill: the group id is
	// negated before the call, so -0 and --1 name the caller's own process
	// group and would kill this test binary. The only way to see that is to
	// leave a real child running and check it afterwards, since Cancel
	// returns nil either way.
	victim := exec.Command("sleep", "30")
	victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = victim.Process.Kill()
		_ = victim.Wait()
	})

	for _, pid := range []int{0, -1} {
		dummy := exec.Command("sleep", "5")
		Guard(dummy, wait)
		dummy.Process = &os.Process{Pid: pid}
		if err := dummy.Cancel(); err != nil {
			t.Fatalf("Cancel with pid %d = %v", pid, err)
		}
		if err := victim.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("Cancel with pid %d signalled the caller's process group: %v", pid, err)
		}
	}
}
