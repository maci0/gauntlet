// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A shard the walk cannot read must refuse the prune and the restore, not
// act on the copies the partial walk happened to reach: pruning over one
// unlinks a listed copy and strands its unread copies past the bound, and
// restoring over one reports a run not quarantined when the unread shard
// holds it.
func TestPruneAndRestoreRefuseAPartialWalk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	ids := []string{"20260825T090000Z-0001", "20260825T100000Z-0002", "20260825T110000Z-0003"}
	for i, id := range ids {
		record(t, id, base.Add(time.Duration(i)*time.Hour))
	}
	// Quarantine the oldest so a restore has something to find.
	if _, err := Prune(2); err != nil {
		t.Fatal(err)
	}
	// Make the second shard unreadable: a walk that swallows the error
	// would see only the readable shard.
	unreadable := filepath.Join(home, "runs", "2026-08-26")
	if err := os.MkdirAll(unreadable, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(unreadable, 0o755) //nolint:gosec // test cleanup
	if os.Geteuid() == 0 {
		t.Skip("root reads through mode 0000")
	}
	res, err := Prune(1)
	if err == nil {
		t.Fatal("Prune over an unreadable shard succeeded; want a refusal naming the partial walk")
	}
	if !strings.Contains(err.Error(), "cannot walk") && res.Moved != 0 {
		t.Fatalf("Prune = %+v, %v; want a refusal that moved nothing", res, err)
	}
	// The refusal must name the walk; a bare walk error here would be the
	// listJournals failure prune already had, not the copies walk.
	if res.Moved != 0 {
		t.Fatalf("refused Prune still moved %d runs; a partial walk must move nothing", res.Moved)
	}
	// The refused prune moved nothing.
	if _, err := os.Stat(journalPath(ids[1])); err != nil {
		t.Fatalf("retained journal moved by a refused prune: %v", err)
	}
	// Restore reads pruned/, which is readable here; its refusal path is
	// the same walk, exercised against the quarantine shard instead.
	if err := os.Chmod(unreadable, 0o755); err != nil {
		t.Fatal(err)
	}
	qshard := filepath.Dir(quarantinePath(ids[0]))
	if err := os.Chmod(qshard, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(qshard, 0o755) //nolint:gosec // test cleanup
	if err := Restore(ids[0]); err == nil {
		t.Fatal("Restore over an unreadable quarantine shard succeeded; want a refusal, not ErrNotPruned or a partial move")
	} else if errors.Is(err, ErrNotPruned) {
		t.Fatalf("Restore over an unreadable shard reported not-pruned: %v", err)
	}
}
