// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"testing"
	"time"
)

// TestCommitAllPinsDatesToRepoClock is the DST pin for the commit path: two
// identical contents committed under the same frozen Repo.Now must produce
// the same SHA. Without GIT_AUTHOR_DATE/GIT_COMMITTER_DATE from that clock
// (and propagation of it to worktree sub-repos), git stamps each commit with
// the wall clock and a seeded replay mints a different SHA for every run,
// so no committed output can ever replay byte-for-byte.
func TestCommitAllPinsDatesToRepoClock(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r.Now = func() time.Time { return now }
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-det-pin-1", base)
	if err != nil {
		t.Fatal(err)
	}
	if !commitFix(t, ctx, wt) {
		t.Fatal("CommitAll reported no change")
	}
	sha1, err := r.Tip(ctx, wt.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if err := wt.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	wt2, err := r.AddWorktree(ctx, "sec-review", "run-det-pin-2", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt2.Remove(context.WithoutCancel(ctx)) }()
	if !commitFix(t, ctx, wt2) {
		t.Fatal("second CommitAll reported no change")
	}
	sha2, err := r.Tip(ctx, wt2.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if sha1 != sha2 {
		t.Fatalf("identical content under one frozen clock minted different SHAs: %s vs %s (commit dates are still wall-clock)", sha1, sha2)
	}
	// The committer date itself is the frozen instant, not merely equal by
	// collision: read it back through git's own format.
	out, err := r.run(ctx, gitQuick, "log", "-1", "--format=%ct", sha1, "--")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != "1767323045\n" {
		t.Fatalf("committer ts = %q, want frozen %d", got, now.Unix())
	}
}
