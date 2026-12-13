// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"strings"
	"testing"
)

// reclaimEmptyBranch reads the branch's tip to tell "does not exist" from
// "exists at another commit". A cancelled read is neither, and returning nil
// for it sends the caller into a worktree add that fails on the branch it
// never read, with the add blamed instead of the read.
func TestReclaimEmptyBranchReportsACancelledRead(t *testing.T) {
	r := newRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := r.reclaimEmptyBranch(ctx, "no-such-branch", "HEAD")
	if err == nil {
		t.Fatal("reclaimEmptyBranch over a cancelled context succeeded; want the read failure named")
	}
	if !strings.Contains(err.Error(), "no-such-branch") {
		t.Fatalf("reclaimEmptyBranch error %q does not name the branch", err)
	}

	// The ordinary absent branch still reclaims to nothing.
	if err := r.reclaimEmptyBranch(context.Background(), "no-such-branch", "HEAD"); err != nil {
		t.Fatalf("reclaimEmptyBranch for an absent branch = %v, want nil", err)
	}
}
