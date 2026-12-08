// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/maci0/gauntlet/internal/gitx"
)

// remoteHoldsHEAD is the lost-response check pushAfterCommit's yolo recovery
// asks before rebasing: a remote tip already at HEAD means the push landed
// and only its response was lost, so rebasing would replay commits the
// remote holds and the trailer strip would amend HEAD away from them. A
// remote behind HEAD, or moved past it, is the ordinary rejection the
// recovery exists for.
func TestPushLandedReadsTheRemoteTipAgainstHEAD(t *testing.T) {
	origin, cloneDir := pushFixture(t)
	repo := gitx.Open(cloneDir)
	ctx := context.Background()
	if err := repo.Push(ctx); err != nil {
		t.Fatalf("seeding the remote: %v", err)
	}
	if landed, err := remoteHoldsHEAD(ctx, repo); err != nil || !landed {
		t.Fatalf("a tip the remote already holds: landed=%v err=%v, want true, nil", landed, err)
	}

	if err := os.WriteFile(filepath.Join(cloneDir, "local.go"), []byte("package local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, cloneDir, "add", "-A")
	runGit(t, cloneDir, "commit", "-qm", "local work")
	if landed, err := remoteHoldsHEAD(ctx, repo); err != nil || landed {
		t.Fatalf("a commit the remote does not hold: landed=%v err=%v, want false, nil", landed, err)
	}

	if err := os.WriteFile(filepath.Join(origin, "upstream.go"), []byte("package upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "add", "-A")
	runGit(t, origin, "commit", "-qm", "upstream moved")
	if landed, err := remoteHoldsHEAD(ctx, repo); err != nil || landed {
		t.Fatalf("a remote that moved past HEAD: landed=%v err=%v, want false, nil", landed, err)
	}
}
