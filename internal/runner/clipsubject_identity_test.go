// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"path/filepath"
	"testing"

	"github.com/maci0/gauntlet/internal/gitx"
)

// A subject becomes a commit message, a PR title, and a merge message, the
// copies that leave the machine, so identity an agent echoed, a generated
// subject named from an address-shaped file, and a title read back out of
// history all shorten at clipSubject, the one choke point every source
// passes through, the way cleanReportedLine shortens the persisted notes.
func TestClipSubjectShortensIdentity(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)
	if got, want := clipSubject("fix: alice@myhost touched "+home+"/src/gauntlet/main.go"), "fix: [redacted] touched ~/src/gauntlet/main.go"; got != want {
		t.Fatalf("clipSubject = %q, want %q", got, want)
	}
	if got, want := commitSubject("fix: alice@myhost touched "+home+"/src/gauntlet/main.go", gitx.Changes{}), "fix: [redacted] touched ~/src/gauntlet/main.go"; got != want {
		t.Fatalf("commitSubject = %q, want %q", got, want)
	}
	if got, want := subjectFromChanges(gitx.Changes{Tracked: []string{"alice@myhost.go"}}), "chore: update [redacted]"; got != want {
		t.Fatalf("subjectFromChanges = %q, want %q", got, want)
	}
	// Idempotent: an already-shortened subject does not change.
	if once, twice := clipSubject("fix: alice@myhost touched "+home+"/x.go"), clipSubject(clipSubject("fix: alice@myhost touched "+home+"/x.go")); once != twice {
		t.Fatalf("clipSubject is not idempotent: %q then %q", once, twice)
	}
}
