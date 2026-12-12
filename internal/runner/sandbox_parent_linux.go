// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"path/filepath"
	"strconv"
)

// sandboxParentIsSelf reports whether the parent process executable is this
// process's executable: /proc/<ppid>/exe equals /proc/self/exe. Both links
// are kernel-maintained, so a renamed or symlinked invocation still compares
// equal by resolved target, while a direct invoke by a shell or an agent —
// whose executable is some other program — never does. A parent that has
// exited (ppid 1, or an unreadable link) answers false.
func sandboxParentIsSelf() bool {
	self, err := os.Readlink("/proc/self/exe")
	if err != nil || self == "" {
		return false
	}
	parent, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(os.Getppid()), "exe"))
	if err != nil || parent == "" {
		return false
	}
	return parent == self
}
