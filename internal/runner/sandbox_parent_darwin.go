// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build darwin

package runner

// sandboxParentIsSelf reports whether the parent process executable is this
// process's executable. Darwin has no /proc, and the sysctl route to the
// parent executable (KERN_PROCARGS2) is not exposed by the x/sys/unix
// version this module pins, so the check answers false rather than
// guessing a mib the kernel would reject. On darwin the re-exec path is
// never the confinement mechanism (Seatbelt via sandbox-exec is, see
// sandbox_darwin.go, which execs the launcher directly and never enters
// this init), so a false here refuses only a hand-built marker invocation,
// which is the intent.
func sandboxParentIsSelf() bool { return false }
