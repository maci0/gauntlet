// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux && !darwin

package gitx

import (
	"os"
	"time"
)

// inodeOf knows no inode on a platform no release targets.
func inodeOf(os.FileInfo) (uint64, time.Time) { return 0, time.Time{} }
