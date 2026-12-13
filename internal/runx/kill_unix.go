// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package runx

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// KillGroup signals the whole process group, falling back to the process itself
// when the group is already gone. It returns the last failure so a caller that
// reports a clean timeout can tell the difference between a child that died
// from one nothing managed to signal; a subtree that outlived its kill is not
// something the caller learns from the exit status.
func KillGroup(cmd *exec.Cmd, sig syscall.Signal) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, sig); err == nil {
		return nil
	}
	return cmd.Process.Signal(sig)
}

// Guard puts cmd in its own process group, kills the group on Cancel, and
// bounds how long Wait may sit on output pipes a grandchild still holds.
//
// A cancel that could not signal anything is reported to Wait rather than
// swallowed: the caller is about to name a timeout, and a tree that survived
// the kill is the one case where that name would be wrong. A process that
// exited between the deadline and the signal is not a failure, so
// os.ErrProcessDone stays nil.
func Guard(cmd *exec.Cmd, wait time.Duration) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := KillGroup(cmd, syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = wait
}
