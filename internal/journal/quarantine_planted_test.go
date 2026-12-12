// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A planted non-regular file at the quarantine destination must refuse the
// move without dropping the source: a symlink/FIFO/dir there is not this
// run's journal, and treating it as a duplicate would lose the only real
// copy while the planted node stays. Prune-level coverage exists for a
// symlink (prune_open_copy_test.go) but asserts only that Prune fails, not
// that quarantine() names the destination; a FIFO and a directory take the
// same IsRegular branch and must refuse identically. Direct quarantine()
// calls pin each variant, the error text, and source/target preservation.
func TestQuarantineRefusesANonRegularDestination(t *testing.T) {
	for _, plant := range []string{"symlink", "fifo", "directory"} {
		t.Run(plant, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
			const id = "20260825T090000Z-0001"
			record(t, id, base)
			src := journalPath(id)
			dst := quarantinePath(id)
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				t.Fatal(err)
			}
			var target string
			switch plant {
			case "symlink":
				target = filepath.Join(Home(), "victim.txt")
				if err := os.WriteFile(target, []byte("victim"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, dst); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := syscall.Mkfifo(dst, 0o600); err != nil {
					t.Skipf("cannot make a fifo: %v", err)
				}
			case "directory":
				if err := os.Mkdir(dst, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			err := quarantine(id, src)
			if err == nil {
				t.Fatalf("quarantine succeeded onto a planted %s at %s; the source would be dropped as a duplicate of a non-journal", plant, dst)
			}
			if !strings.Contains(err.Error(), "is not a regular file") || !strings.Contains(err.Error(), dst) {
				t.Errorf("quarantine onto a planted %s: error %q, want it to name %s as not a regular file", plant, err, dst)
			}
			if _, serr := os.Stat(src); serr != nil {
				t.Errorf("source dropped though destination is a planted %s: %v", plant, serr)
			}
			if target != "" {
				b, rerr := os.ReadFile(target)
				if rerr != nil || string(b) != "victim" {
					t.Errorf("symlink target clobbered: %q err=%v", b, rerr)
				}
			}
		})
	}
}
