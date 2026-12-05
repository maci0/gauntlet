// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain points TMPDIR at its own resolved path before any test runs.
//
// The state and handoff files move through the same private mkdir chain as the
// journal, and macOS's system TMPDIR is /var/folders/..., reached through the
// /var link to private/var, so a t.TempDir() there is refused as
// "/var is not a real directory" and the package fails on a correct setup.
// Resolving the path makes plain `go test` agree with `make test`, whose TMPDIR
// already is a real path. CONTRIBUTING states the rule.
func TestMain(m *testing.M) {
	if dir, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		os.Setenv("TMPDIR", dir)
	}
	os.Exit(m.Run())
}
