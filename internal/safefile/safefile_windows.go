// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package safefile

import (
	"errors"
	"os"
)

// ErrUnsupportedPlatform is returned on windows, where there is no
// O_NOFOLLOW open to carry the refusal into the syscall. Failing closed
// (rather than following a planted symlink or blocking on a FIFO) is the
// same rule internal/runner/sandbox_other.go keeps: a missing branch must
// never become an unguarded launch or read. Release platforms are linux
// and darwin (PLATFORMS in the Makefile); this file exists so a
// GOOS=windows build resolves and names the reason.
var ErrUnsupportedPlatform = errors.New("safefile: O_NOFOLLOW open unavailable on windows (release platforms are linux and darwin)")

func OpenRead(path string) (*os.File, os.FileInfo, error) {
	return nil, nil, &os.PathError{Op: "open", Path: path, Err: ErrUnsupportedPlatform}
}

func Append(path string, perm os.FileMode) (*os.File, os.FileInfo, error) {
	return nil, nil, &os.PathError{Op: "open", Path: path, Err: ErrUnsupportedPlatform}
}
