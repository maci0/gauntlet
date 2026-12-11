// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestShortSHAIsBounded(t *testing.T) {
	if got := ShortSHA("abc"); got != "abc" {
		t.Fatalf("ShortSHA(abc) = %q, want abc", got)
	}
	if got := ShortSHA(""); got != "" {
		t.Fatalf("ShortSHA empty = %q, want empty", got)
	}
	if got := ShortSHA("1234567890123456"); got != "123456789012" {
		t.Fatalf("ShortSHA long = %q, want 12-char prefix", got)
	}
}

// TestCommitMergeTwiceIsIdempotent: MergeIn + CommitMerge, then CommitMerge
// again (a retry of mergeUpstream after the first commit landed but the
// response was lost). The second call must be a no-op success, not a
// "nothing to commit" failure that re-reports a landed merge as failed.
func TestCommitMergeTwiceIsIdempotent(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	// Divergent branch to merge in.
	other, err := r.AddWorktree(ctx, "upstream-src", "src", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Remove(context.WithoutCancel(ctx)) }()
	if err := os.WriteFile(filepath.Join(other.Dir, "other.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := other.CommitAll(ctx, "other change"); err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "upstream", "run-push", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()
	if paths, err := wt.MergeIn(ctx, other.Branch); err != nil || len(paths) > 0 {
		t.Fatalf("MergeIn = %v paths, %v", paths, err)
	}
	if err := wt.CommitMerge(ctx, "Merge upstream changes"); err != nil {
		t.Fatalf("first CommitMerge: %v", err)
	}
	afterFirst := gitOut(t, wt.Dir, "rev-parse", "HEAD")
	if got := gitOut(t, wt.Dir, "rev-list", "--parents", "-1", "HEAD"); got == "" {
		t.Fatal("empty parents")
	}
	// Second execution: no merge in progress, nothing staged.
	if err := wt.CommitMerge(ctx, "Merge upstream changes"); err != nil {
		t.Fatalf("second CommitMerge must be a no-op success, got: %v", err)
	}
	if got := gitOut(t, wt.Dir, "rev-parse", "HEAD"); got != afterFirst {
		t.Fatalf("second CommitMerge moved HEAD: %s != %s", got, afterFirst)
	}
}
