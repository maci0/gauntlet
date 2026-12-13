// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"strings"
	"testing"
)

// Acquire under a read-only directory cannot create its lock file, and the
// refusal names the path: that is the boundary shape the restrict failure
// takes as well (nil lock, named error), so a caller need not tell them apart.
func TestAcquireRefusesAnUncreatableLock(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root creates files under a read-only directory")
	}
	ro := t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(ro, 0o700)
	lock, err := Acquire(LockPath(ro))
	if lock != nil {
		lock.Release()
		t.Fatal("Acquire under a read-only directory returned a lock")
	}
	if err == nil {
		t.Fatal("Acquire under a read-only directory succeeded; want a named refusal")
	}
	if !strings.Contains(err.Error(), LockPath(ro)) {
		t.Fatalf("Acquire error %q does not name the lock path", err)
	}
}
