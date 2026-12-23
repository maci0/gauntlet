// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/safefile"
)

// A second copy of a stale run, opened by a still-running writer in
// another shard, must not be unlinked by Prune. the listing dedupes by id
// and picks the preferred copy; pruneLocked checks only that copy for
// idleness and unlinks every stray copy unchecked, so the run stays whole
// while any copy of it is still open.
func TestPruneKeepsARunsOpenStrayCopy(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	old, kept := "20260825T090000Z-0001", "20260825T100000Z-0002"
	record(t, old, base)
	record(t, kept, base.Add(time.Hour))

	// A stray copy of old in another shard, held open by a live writer.
	strayDir := filepath.Join(Home(), "runs", "2026-08-24")
	if err := os.MkdirAll(strayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(strayDir, old+".jsonl")
	if err := os.WriteFile(stray, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Hold it open the way Open does, without holding the listed copy:
	// Open(old) would hold the preferred shard copy and make the run
	// unmovable for the wrong reason.
	sf, err := os.OpenFile(stray, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer sf.Close()
	lockWriter(sf)
	holdStream(stray)
	defer forgetStream(stray)

	res, err := Prune(1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Moved != 0 {
		t.Fatalf("Prune(1) moved=%d err=%v, want 0 while a copy is open", res.Moved, err)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Errorf("prune unlinked the still-open stray copy: %v", err)
	}
	if _, err := os.Stat(journalPath(old)); err != nil {
		t.Errorf("listed copy gone though run kept: %v", err)
	}
}

// A planted symlink (or FIFO) at the quarantine destination must
// not make prune drop the listed journal. quarantine() sees any Lstat hit
// and unlinks the source as a duplicate.
func TestPruneRefusesAPlantedQuarantineDestination(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	old, kept := "20260825T090000Z-0001", "20260825T100000Z-0002"
	record(t, old, base)
	record(t, kept, base.Add(time.Hour))

	dst := quarantinePath(old)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(Home(), "victim.txt")
	if err := os.WriteFile(target, []byte("victim"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := Prune(1); err == nil {
		t.Error("Prune succeeded with a planted quarantine destination")
	}
	src := journalPath(old)
	if _, serr := os.Stat(src); serr != nil {
		t.Errorf("listed journal dropped though quarantine destination is a planted link: %v", serr)
	}
	b, rerr := os.ReadFile(target)
	if rerr != nil || string(b) != "victim" {
		t.Errorf("symlink target clobbered: %q err=%v", b, rerr)
	}
}

// A planted FIFO at an existing journal's path must not hang Open.
// The O_EXCL create finds the FIFO already there, so the exists path
// goes through a plain open, which blocks on a FIFO with no writer
// unless the open itself is nonblocking and refuses non-regular files.
func TestOpenRefusesAPlantedJournalFIFO(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	id := "20260825T090000Z-00aa"
	shard := filepath.Join(Home(), "runs", "2026-08-25")
	if err := os.MkdirAll(shard, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(shard, id+".jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Open(id, base)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Open succeeded on a planted FIFO")
		}
	case <-time.After(3 * time.Second):
		t.Error("Open blocked on a planted FIFO")
	}
}

// The probe prune moves under must hold its exclusive lock until after
// the move: a writer in another process taking its shared lock in the
// window between probe and move would be quarantined out from under its
// own appends. probeJournal returning a still-locked handle is that
// guarantee: a second exclusive lock on the same path must fail while
// the hold lives, and succeed once it is released.
func TestProbeJournalHoldsItsLockUntilReleased(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)
	path := journalPath("20260825T090000Z-0001")

	h, idle, err := probeJournal(path)
	if err != nil || !idle || h == nil {
		t.Fatalf("probeJournal = %v, idle=%v err=%v, want an idle hold", h, idle, err)
	}
	other, _, err := safefile.OpenRead(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		t.Error("a second exclusive lock succeeded while the probe holds its own")
		_ = syscall.Flock(int(other.Fd()), syscall.LOCK_UN)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	again, _, err := safefile.OpenRead(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if err := syscall.Flock(int(again.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("exclusive lock after release: %v", err)
	}
}
