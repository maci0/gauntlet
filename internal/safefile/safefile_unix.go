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

// LastByte is the last byte of the regular file at path, false when there is
// none: the file is empty, cannot be read, or is one Open refuses. A listing
// asks it of every journal, so it goes without an os.File.
func LastByte(path string) (byte, bool) {
	fd, err := -1, error(syscall.EINTR)
	for err == syscall.EINTR {
		fd, err = syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	}
	if err != nil {
		return 0, false
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Size == 0 {
		return 0, false
	}
	var last [1]byte
	n, err := 0, error(syscall.EINTR)
	for err == syscall.EINTR {
		n, err = syscall.Pread(fd, last[:], st.Size-1)
	}
	return last[0], n == 1
}
