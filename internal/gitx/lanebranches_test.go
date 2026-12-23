// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"slices"
	"testing"
)

// The two branch listings answer different questions and must not be swapped.
// Branches is a merge-target list, so it hides both of the tool's own
// namespaces. LaneBranches is the opposite: it names the lane branches a merge
// refused to land, because those commits exist nowhere else: the journal
// records the branch name and nothing about what is on it. Listing the wrong
// set here either hides work the operator has to recover by hand or sends
// somebody to bundle up a stack the remote already holds.
func TestLaneBranchesNamesOnlyUnlandedLaneWork(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	// A run that kept two lanes after a merge that did not land.
	gitIn(t, r.Dir, "branch", LaneBranch("20260929T164112Z-3930d-l1-lane0-03", "security"))
	gitIn(t, r.Dir, "branch", LaneBranch("20260929T164112Z-3930d-l1-lane1-07", "performance"))
	// A stacked layer is published as a pull request, so the remote holds it
	// and it is not work a bundle has to carry.
	gitIn(t, r.Dir, "branch", StackBranchPrefix+"01-a-review")
	// The operator's own branches are not review output at all.
	gitIn(t, r.Dir, "branch", "feature/keep-me")

	got, err := r.LaneBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		LaneBranch("20260929T164112Z-3930d-l1-lane0-03", "security"),
		LaneBranch("20260929T164112Z-3930d-l1-lane1-07", "performance"),
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("LaneBranches = %q, want exactly the lane branches %q", got, want)
	}

	// A repository whose reviews all landed holds no lane branch, so the list
	// is empty rather than nil-with-an-error: doctor reports on the machine
	// and a clean repository has nothing to say.
	gitIn(t, r.Dir, "branch", "-D", LaneBranch("20260929T164112Z-3930d-l1-lane0-03", "security"))
	gitIn(t, r.Dir, "branch", "-D", LaneBranch("20260929T164112Z-3930d-l1-lane1-07", "performance"))
	if got, err := r.LaneBranches(ctx); err != nil || len(got) != 0 {
		t.Fatalf("LaneBranches after every lane landed = %q, %v, want none", got, err)
	}

	// A stack layer alone is still not unlanded work.
	gitIn(t, r.Dir, "branch", LaneBranch("20260929T164112Z-3930d-l1-lane0-03", "security"))
	gitIn(t, r.Dir, "branch", StackBranchPrefix+"02-b-review")
	got, err = r.LaneBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != LaneBranch("20260929T164112Z-3930d-l1-lane0-03", "security") {
		t.Fatalf("LaneBranches = %q, want only the lane branch", got)
	}

	// A parked --jobs-target landing is unlanded work too, under its full
	// ref name: while the target branch stays checked out, landed commits
	// sit only there, so a heads-only bundle loses them while the branch
	// pointer reads as the pre-run tip.
	gitIn(t, r.Dir, "update-ref", JobsTargetRef("main"), "HEAD")
	gitIn(t, r.Dir, "update-ref", JobsTargetRef("release/1.2"), "HEAD")
	got, err = r.LaneBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !slices.Contains(got, JobsTargetRef("main")) || !slices.Contains(got, JobsTargetRef("release/1.2")) {
		t.Fatalf("LaneBranches = %q, want the lane branch and both parked landings", got)
	}
}

// Git shortens the name of a branch that shares it with a tag to "heads/NAME",
// which names no branch, and reads NAME itself as the tag.
func TestATagWithABranchsNameHidesNoBranch(t *testing.T) {
	ctx := context.Background()
	r := landingRepo(t)
	lane := LaneBranch("20260929T164112Z-3930d-l1-lane0-03", "security")
	stacked := StackBranchPrefix + "01-a-review"
	gitIn(t, r.Dir, "branch", "-m", "review", "change")
	for _, branch := range []string{lane, stacked, "into"} {
		gitIn(t, r.Dir, "branch", branch)
	}
	for _, branch := range []string{lane, stacked, "main", "change", "into"} {
		gitIn(t, r.Dir, "tag", branch, "refs/heads/main~2")
	}
	if got, err := r.Branches(ctx); err != nil || !slices.Equal(got, []string{"change", "clash", "into", "main", "theirs"}) {
		t.Errorf("Branches = %q, %v", got, err)
	}
	if got, err := r.LaneBranches(ctx); err != nil || !slices.Equal(got, []string{lane}) {
		t.Errorf("LaneBranches = %q, %v, want %q", got, err, lane)
	}
	if got, err := r.LocalBranchesWithPrefix(ctx, StackBranchPrefix+"01"); err != nil || !slices.Equal(got, []string{stacked}) {
		t.Errorf("LocalBranchesWithPrefix = %q, %v, want %q", got, err, stacked)
	}
	if n, err := r.DeleteMergedBranchesMatching(ctx, LaneBranchPrefix+"*"); err != nil || n != 1 {
		t.Errorf("DeleteMergedBranchesMatching = %d, %v, want 1", n, err)
	}
	if mr := r.MergeInto(ctx, "into", "change", "land"); !mr.Merged {
		t.Fatalf("MergeInto = %+v", mr)
	}
	wantFiles(t, r, "refs/heads/into", "ours.txt", "review.txt")
}

// A directory that is not a repository names no branches: there is no ref
// store to list. Doctor prints that failure beside the rest of its report
// rather than reading it as "nothing unlanded", which is the claim the
// listing exists to support.
func TestLaneBranchesIsQuietWithoutARepository(t *testing.T) {
	if got, err := Open(t.TempDir()).LaneBranches(context.Background()); err == nil || got != nil {
		t.Fatalf("LaneBranches outside a repository = %q, %v, want nil and the failure", got, err)
	}
	if got, err := (*Repo)(nil).LaneBranches(context.Background()); err != nil || got != nil {
		t.Fatalf("LaneBranches on a nil repo = %q, %v, want nil and no error", got, err)
	}
}
