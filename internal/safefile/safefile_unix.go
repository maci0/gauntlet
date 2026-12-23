// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package safefile

import (
	"os"
	"syscall"
)

// Open is os.OpenFile refusing a symlink at the last component and a
// non-regular file in its place. It returns the stat of what it opened: the
// file can be swapped between a caller's own check and the read, which is how
// out-of-tree content would reach a permission-bypassed agent.
//
// O_NONBLOCK is only to survive the open of a planted FIFO, which otherwise
// blocks until its other end is opened, for a planted node never. It is
// cleared once the descriptor is known to be regular, so no caller sees
// EAGAIN.
//
// Hardlinks are not refused: a package manager legitimately hardlinks a prompt
// from its cache, and two worktrees can share one exclude.
func Open(path string, flag int, perm os.FileMode) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm.Perm())
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = &os.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	if err == nil {
		err = os.NewSyscallError("setnonblock", syscall.SetNonblock(int(f.Fd()), false))
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}
