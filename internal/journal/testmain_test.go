// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain points TMPDIR at its own resolved path before any test runs.
//
// Tests here put GAUNTLET_HOME under t.TempDir(), and the mkdir-all-private
// helper behind the state root refuses a path reached through a component
// that is not a real directory, which is what keeps a planted runs/ symlink
// from deciding where the journal writes. macOS's system TMPDIR is /var/folders/..., and /var is a
// link to private/var, so the scratch tree is refused with
// "/var is not a real directory" and the whole package fails on a correct
// setup. Resolving the path once keeps the refusal above under test and makes
// plain `go test` agree with `make test`, whose TMPDIR already is a real path.
// CONTRIBUTING states the rule.
func TestMain(m *testing.M) {
	if dir, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		os.Setenv("TMPDIR", dir)
	}
	os.Exit(m.Run())
}
