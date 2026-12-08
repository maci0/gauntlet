// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux && !darwin

package runner

import (
	"fmt"
	"os/exec"
	"runtime"
)

// Every other GOOS takes this branch. The release targets linux and darwin
// arch pairs only (PLATFORMS in the Makefile; linux/arm64 and darwin/amd64
// are built and compared but never run on CI), so this file exists so a
// cross-compile for a platform nobody ships fails with the reason instead
// of three undefined-symbol errors naming functions that were never written
// for it. Confinement is refused rather than skipped: the sandbox path must
// never become an unconfined launch by falling through a missing branch,
// which is the same rule the linux and darwin branches keep.
func confinedCommand(cmd *exec.Cmd, roots []string, path string) (*exec.Cmd, error) {
	return nil, fmt.Errorf("filesystem sandbox is not available on %s/%s (release platforms are linux and darwin); build for a supported platform or run with --no-sandbox only for trusted runs", runtime.GOOS, runtime.GOARCH)
}

func enforceSandbox([]string) error {
	return fmt.Errorf("filesystem sandbox is not available on %s/%s", runtime.GOOS, runtime.GOARCH)
}

func sandboxSupport() (string, bool, error) {
	return "", false, fmt.Errorf("filesystem sandbox is not available on %s/%s: release platforms are linux and darwin", runtime.GOOS, runtime.GOARCH)
}
