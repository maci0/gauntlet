// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package safefile is the one open a file whose path a repository's contents
// can plant goes through: a project prompt, a run journal, the operator's
// agents.json, a shared exclude, a conflicted path, and the git index a
// snapshot copies. Every refusal names the path it refused, because the
// alternative is an errno that leaves an operator with "bad file descriptor"
// and nothing to act on.
//
// OpenRead and Append live in safefile_unix.go (POSIX O_NOFOLLOW) and
// safefile_windows.go (refuses: no O_NOFOLLOW there), so a GOOS=windows
// build resolves and fails closed instead of following a planted symlink.
package safefile

import "errors"

// ErrNotRegular is a descriptor stat says is not a regular file, which a
// no-follow open still admits when the target itself is a FIFO or a device.
var ErrNotRegular = errors.New("not a regular file")
