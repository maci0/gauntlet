// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package safefile is the one open a file whose path a repository's contents
// can plant goes through: a project prompt, a run journal, the operator's
// agents.json, a shared exclude, a conflicted path, and the git index a
// snapshot copies. Every refusal names the path it refused, because the
// alternative is an errno that leaves an operator with "bad file descriptor"
// and nothing to act on.
//
// Open lives in safefile_unix.go (POSIX O_NOFOLLOW) and safefile_windows.go
// (refuses: no O_NOFOLLOW there), so a GOOS=windows build resolves and fails
// closed instead of following a planted symlink.
package safefile

import (
	"errors"
	"os"
	"syscall"
)

// ErrNotRegular is a descriptor stat says is not a regular file, which a
// no-follow open still admits when the target itself is a FIFO or a device.
var ErrNotRegular = errors.New("not a regular file")

// OpenRead is Open for reading.
func OpenRead(path string) (*os.File, os.FileInfo, error) {
	return Open(path, os.O_RDONLY, 0)
}

// Append is Open for appending. The file is created at perm if it does not
// exist.
func Append(path string, perm os.FileMode) (*os.File, os.FileInfo, error) {
	return Open(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, perm)
}

// SyncDir flushes a directory entry change (a file created, or a rename that
// replaced one) to stable storage. A synced file is only half of that:
// without the directory sync the rename itself is lost to a power cut, so
// the state the caller just made durable is not there after a reboot.
//
// A kernel that refuses to sync a directory at all reports EINVAL or ENOTSUP;
// there is no entry to flush there and the file contents are already synced,
// so those two are not failures. Every other error is reported.
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = f.Sync()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		return nil
	}
	return err
}
