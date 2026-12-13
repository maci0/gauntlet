// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package runx

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Windows has no process groups in the POSIX sense, so there is no group to
// signal and no Setpgid to set. This branch exists so a GOOS=windows build
// resolves (docs/DESIGN.md: go.mod resolves imports for every build
// configuration) and fails closed instead of silently leaving grandchildren
// running: KillGroup signals only the direct child, and every caller that
// needs the tree gone already refuses a run on this platform at the sandbox
// check (internal/runner/sandbox_other.go), so a windows binary that reaches
// a launch has already said it cannot confine it. Guard still bounds Wait.
func KillGroup(cmd *exec.Cmd, sig syscall.Signal) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	return cmd.Process.Signal(sig)
}

func Guard(cmd *exec.Cmd, wait time.Duration) {
	cmd.Cancel = func() error {
		if err := KillGroup(cmd, syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("runx: process-group kill unavailable on windows: %w", err)
		}
		return nil
	}
	cmd.WaitDelay = wait
}
