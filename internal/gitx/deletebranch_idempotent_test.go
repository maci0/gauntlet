// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os/exec"
	"testing"
)

// Deleting a branch twice converges: the second call finds the state the
// first produced (no such branch) and succeeds, matching RenameBranchTwice.
// A retry or a re-read at every DeleteBranch call site (lane advance,
// stack discard, sweep) must not report a stranded branch over work
// already done, while a branch git refuses to delete for another reason
// (checked out in a worktree) still reports.
func TestDeleteBranchTwiceConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	branch := "gauntlet/run-test"
	cmd := exec.Command("git", "branch", branch)
	cmd.Dir = r.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	if err := r.DeleteBranch(ctx, branch); err != nil {
		t.Fatalf("first delete: %v", err)
	}
	if err := r.DeleteBranch(ctx, branch); err != nil {
		t.Fatalf("second delete (retry): %v", err)
	}
	if _, err := r.Tip(ctx, "refs/heads/"+branch); err == nil {
		t.Fatalf("branch %s survived its deletes", branch)
	}
}

func TestDeleteCheckedOutBranchStillFails(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	wt, err := r.AddWorktree(ctx, "lane", "test-tag", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Remove(ctx)
	if err := r.DeleteBranch(ctx, wt.Branch); err == nil {
		t.Fatal("deleting a checked-out branch must report, not converge")
	}
}
