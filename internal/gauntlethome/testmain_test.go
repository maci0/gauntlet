// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gauntlethome

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain points TMPDIR at its own resolved path before any test runs.
//
// The chain refusal below is tested from a t.TempDir(), and macOS's system
// TMPDIR is /var/folders/..., reached through the /var link to private/var, so
// every scratch root is refused as "/var is not a real directory" and the
// package fails for a reason no test here is about. Resolving the path keeps
// the planted-component cases under test and makes plain `go test` agree with
// `make test`, whose TMPDIR already is a real path. CONTRIBUTING states the
// rule.
func TestMain(m *testing.M) {
	if dir, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		os.Setenv("TMPDIR", dir)
	}
	os.Exit(m.Run())
}
