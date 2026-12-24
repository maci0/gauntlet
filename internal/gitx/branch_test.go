// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMergeTwiceIsIdempotent(t *testing.T) {
	for _, tc := range []struct {
		name, tipRef string
		merge        func(r *Repo, ctx context.Context, branch string) MergeResult
	}{
		{"Merge", "HEAD", func(r *Repo, ctx context.Context, branch string) MergeResult {
			return r.Merge(ctx, branch, "Merge sec-review from gauntlet run run")
		}},
		{"MergeInto", "refs/heads/main-line", func(r *Repo, ctx context.Context, branch string) MergeResult {
			return r.MergeInto(ctx, "main-line", branch, "Merge sec-review from gauntlet run run")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo(t)
			ctx := context.Background()
			base, err := r.Tip(ctx, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "MergeInto" {
				gitIn(t, r.Dir, "branch", "main-line", base)
			}
			wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()
			if !commitFix(t, ctx, wt) {
				t.Fatal("CommitAll reported no change; the merge below would be a no-op against an unmoved branch")
			}
			if mr := tc.merge(r, ctx, wt.Branch); !mr.Merged {
				t.Fatalf("first merge failed: %+v", mr)
			}
			afterFirst := gitOut(t, r.Dir, "rev-parse", tc.tipRef)
			commits := gitOut(t, r.Dir, "rev-list", "--count", base+".."+tc.tipRef)
			if mr := tc.merge(r, ctx, wt.Branch); !mr.Merged {
				t.Fatalf("merging an already-landed branch must succeed as a no-op, got: %+v", mr)
			}
			if got := gitOut(t, r.Dir, "rev-parse", tc.tipRef); got != afterFirst {
				t.Fatalf("a repeated merge moved %s: %s != %s", tc.tipRef, got, afterFirst)
			}
			if got := gitOut(t, r.Dir, "rev-list", "--count", base+".."+tc.tipRef); got != commits {
				t.Fatalf("a repeated merge changed the history length: %s != %s", got, commits)
			}
		})
	}
}

// Git refuses --squash beside --no-ff, which two settings can ask for.
func TestSquashUnderAConfiguredMergeCommit(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "merge.ff", "false")
	gitIn(t, r.Dir, "config", "branch.main.mergeoptions", "--no-ff")
	gitIn(t, r.Dir, "switch", "-qc", "review")
	put(t, "x\n", r.Dir, "new.txt")
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "work")
	gitIn(t, r.Dir, "switch", "-q", "main")
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "lane-0", "run-l1", base)
	if err != nil {
		t.Fatal(err)
	}
	if conflicts, err := wt.SquashIn(ctx, "review"); err != nil || len(conflicts) > 0 {
		t.Errorf("SquashIn = %q, %v", conflicts, err)
	}
	if got := r.Merge(ctx, "review", "test: land"); !got.Merged {
		t.Errorf("Merge = %+v", got)
	}
}

// A branch that only moves a submodule set to be ignored lands like any other.
// Read as a branch with nothing in it, its change stayed staged for whatever
// was committed next.
func TestMergeLandsAnIgnoredSubmodule(t *testing.T) {
	r := newRepo(t)
	submoduleOf(t, r.Dir)
	// A commit the submodule is not at: made in the same second, the first one
	// of each repository has the same id.
	moved := gitOut(t, r.Dir, "rev-parse", "HEAD")
	gitIn(t, r.Dir, "config", "-f", ".gitmodules", "submodule.sub.ignore", "all")
	gitIn(t, r.Dir, "commit", "-qam", "ignore sub")
	gitIn(t, r.Dir, "switch", "-qc", "review")
	gitIn(t, r.Dir, "update-index", "--cacheinfo", "160000,"+moved+",sub")
	gitIn(t, r.Dir, "commit", "-qm", "move sub")
	gitIn(t, r.Dir, "switch", "-q", "main")
	if got := r.Merge(context.Background(), "review", "test: land"); !got.Merged {
		t.Fatalf("Merge = %+v", got)
	}
	if got := gitOut(t, r.Dir, "log", "-1", "--format=%s"); got != "test: land" {
		t.Errorf("HEAD is %q, want the landed review", got)
	}
	if got := gitOut(t, r.Dir, "rev-parse", "HEAD:sub"); got != moved {
		t.Errorf("HEAD holds sub at %s, want %s", got, moved)
	}
}

// What a commit message is encoded in is the repository's to configure for its
// own commits. One written here is UTF-8, and has to say so.
func TestCommitMessagesAreUTF8(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "i18n.commitEncoding", "ISO-8859-1")
	gitIn(t, r.Dir, "config", "i18n.logOutputEncoding", "ISO-8859-1")
	subject := func(dir string) string {
		return gitOut(t, dir, "-c", "i18n.logOutputEncoding=UTF-8", "log", "-1", "--format=%s")
	}
	const want = "fix: caf\u00e9"
	wt, err := r.AddWorktree(ctx, "lane-0", "run-l1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	put(t, "x\n", wt.Dir, "new.txt")
	if ok, err := wt.CommitAll(ctx, want); err != nil || !ok {
		t.Fatalf("CommitAll = %v, %v", ok, err)
	}
	if got := subject(wt.Dir); got != want {
		t.Errorf("the commit reads %q, want %q", got, want)
	}
	put(t, "y\n", r.Dir, "main.go")
	gitIn(t, r.Dir, "-c", "i18n.commitEncoding=UTF-8", "commit", "-qa", "-m", want+"\n\nMade-with: Cursor")
	if got, err := r.CommitSubject(ctx, "HEAD"); err != nil || got != want {
		t.Errorf("CommitSubject = %q, %v, want %q", got, err, want)
	}
	if ok, err := r.StripAITrailers(ctx, ""); err != nil || !ok {
		t.Fatalf("StripAITrailers = %v, %v", ok, err)
	}
	if got := subject(r.Dir); got != want {
		t.Errorf("the amended commit reads %q, want %q", got, want)
	}
}

func TestMergeConflictDetailNamesTheConflict(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "branch", "main-line", base)

	write := func(name, body string) *Worktree {
		t.Helper()
		wt, err := r.AddWorktree(ctx, name, name, base)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = wt.Remove(context.WithoutCancel(ctx)) })
		if err := os.WriteFile(filepath.Join(wt.Dir, "main.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := wt.CommitAll(ctx, "change"); err != nil {
			t.Fatal(err)
		}
		return wt
	}
	first := write("a-review", "package main\n\nfunc main() { a() }\n")
	second := write("b-review", "package main\n\nfunc main() { b() }\n")

	if mr := r.Merge(ctx, first.Branch, "land a"); !mr.Merged {
		t.Fatalf("first merge failed: %+v", mr)
	}
	got := r.Merge(ctx, second.Branch, "land b")
	if !got.Conflict || got.Merged {
		t.Fatalf("second merge = %+v, want a conflict", got)
	}
	if got.Detail == "" || strings.Contains(got.Detail, "\n") {
		t.Fatalf("Merge Detail = %q, want one line", got.Detail)
	}
	if !strings.HasPrefix(got.Detail, "CONFLICT") {
		t.Fatalf("Merge Detail = %q, want the CONFLICT line, not git's Auto-merging prefix", got.Detail)
	}

	if mr := r.MergeInto(ctx, "main-line", first.Branch, "land a"); !mr.Merged {
		t.Fatalf("first merge into main-line failed: %+v", mr)
	}
	into := r.MergeInto(ctx, "main-line", second.Branch, "land b")
	if !into.Conflict || into.Merged {
		t.Fatalf("MergeInto = %+v, want a conflict", into)
	}
	if into.Detail == "" || strings.Contains(into.Detail, "\n") {
		t.Fatalf("MergeInto Detail = %q, want one line", into.Detail)
	}
	if !strings.HasPrefix(into.Detail, "CONFLICT") {
		t.Fatalf("MergeInto Detail = %q, want the CONFLICT line", into.Detail)
	}
}

func TestMergeAbortsEvenWhenContextCancelled(t *testing.T) {
	r := newRepo(t)
	base, err := r.Tip(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(context.Background(), "conflicted", "run-1", base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wt.Remove(context.WithoutCancel(context.Background())) })
	if err := os.WriteFile(filepath.Join(wt.Dir, "file.txt"), []byte("from branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.CommitAll(context.Background(), "branch commit"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "file.txt"), []byte("from main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "file.txt")
	gitIn(t, r.Dir, "commit", "-m", "main commit")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mr := r.Merge(ctx, wt.Branch, "try merge")
	if mr.Merged {
		t.Fatalf("canceled merge reported Merged: %+v", mr)
	}
	if _, err := r.run(context.Background(), gitNormal, "diff", "--cached", "--quiet"); err != nil {
		t.Fatalf("staged changes left behind after canceled merge: %v", err)
	}
	if _, err := r.run(context.Background(), gitNormal, "diff", "--quiet"); err != nil {
		t.Fatalf("unstaged changes left behind after canceled merge: %v", err)
	}
}

// A merge lands a review's lines in the tree Sample measures, so the sample
// cached before it describes a tree that is gone. The clock is frozen so the
// debounce alone would keep serving it, which is how the next review would
// come to own the merged review's lines.
func TestMergeDropsTheCachedSample(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	r.Now = func() time.Time { return now }

	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	before, ok := r.Sample(ctx, nil)
	if !ok {
		t.Fatal("sample failed")
	}

	wt, err := r.AddWorktree(ctx, "lines-review", "run-merge-cache", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()
	if !commitFix(t, ctx, wt) {
		t.Fatal("CommitAll reported no change; the merge below would be a no-op against an unmoved branch")
	}
	if mr := r.Merge(ctx, wt.Branch, "Merge sec-review from run"); !mr.Merged {
		t.Fatalf("merge failed: %+v", mr)
	}

	after, ok := r.Sample(ctx, nil)
	if !ok {
		t.Fatal("sample failed after the merge")
	}
	if after.Ins <= before.Ins {
		t.Fatalf("the sample after a merge must measure the merged tree, got %+v want > %+v",
			after, before)
	}
}

func TestValidateBranchName(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	valid := []string{"main", "feature/layer", "patch-1", "review-fix"}
	for _, name := range valid {
		if err := r.ValidateBranchName(ctx, name); err != nil {
			t.Errorf("ValidateBranchName(%q) = %v, want nil", name, err)
		}
	}

	invalid := []string{
		"-starts-with-dash",
		"head..tail",
		"bad~name",
		"bad^name",
		"bad:name",
		"bad?name",
		"bad*name",
		"bad[name",
		"bad@{name",
		"bad\\name",
		"",
		" ",
		"bad name",
	}
	for _, name := range invalid {
		if err := r.ValidateBranchName(ctx, name); err == nil {
			t.Errorf("ValidateBranchName(%q) accepted invalid branch name", name)
		}
	}
}

func TestCommitSubject(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	subject := "fix: test commit subject publication"
	if err := os.WriteFile(filepath.Join(r.Dir, "file.txt"), []byte("data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "file.txt")
	gitIn(t, r.Dir, "commit", "-m", subject)

	got, err := r.CommitSubject(ctx, "HEAD")
	if err != nil {
		t.Fatalf("CommitSubject failed: %v", err)
	}
	if got != subject {
		t.Fatalf("CommitSubject = %q, want %q", got, subject)
	}

	if _, err := r.CommitSubject(ctx, "nonexistent-ref"); err == nil {
		t.Fatal("CommitSubject on nonexistent ref should return error")
	}
}

func TestParentTip(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	firstTip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(r.Dir, "file2.txt"), []byte("second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "file2.txt")
	gitIn(t, r.Dir, "commit", "-m", "second commit")

	parent, err := r.ParentTip(ctx, "HEAD")
	if err != nil {
		t.Fatalf("ParentTip failed: %v", err)
	}
	if parent != firstTip {
		t.Fatalf("ParentTip = %q, want %q", parent, firstTip)
	}

	if _, err := r.ParentTip(ctx, firstTip); err == nil {
		t.Fatal("ParentTip on initial commit should return error")
	}
}

func TestPullRebaseAbortsOnConflict(t *testing.T) {
	origin := newRepo(t)
	cloneDir := t.TempDir()
	gitOut(t, cloneDir, "clone", origin.Dir, ".")
	gitIn(t, cloneDir, "config", "user.email", "test@example.invalid")
	gitIn(t, cloneDir, "config", "user.name", "test")
	r := Open(cloneDir)
	ctx := context.Background()

	// Advance origin with a change to main.go
	if err := os.WriteFile(filepath.Join(origin.Dir, "main.go"), []byte("package main\n\n// origin change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, origin.Dir, "commit", "-am", "origin edit")

	// Create a conflicting change in clone
	if err := os.WriteFile(filepath.Join(cloneDir, "main.go"), []byte("package main\n\n// clone change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, cloneDir, "commit", "-am", "clone edit")

	err := r.PullRebase(ctx)
	if err == nil {
		t.Fatal("PullRebase on conflicting branches should return error")
	}

	// Verify no rebase is left in progress
	out, statusErr := r.run(ctx, gitQuick, "status")
	if statusErr != nil {
		t.Fatalf("git status failed after rebase abort: %v", statusErr)
	}
	if strings.Contains(string(out), "rebase in progress") {
		t.Fatalf("repository left in rebase state after PullRebase error:\n%s", out)
	}
}

// The user can be at work in the checkout a landing is pushed from: a rebase
// that is theirs is not aborted, nor are their edits stashed.
func TestPullRebaseLeavesTheUsersWork(t *testing.T) {
	for name, work := range map[string]string{
		"an open rebase": "echo 2 > g; git commit -qam two; GIT_SEQUENCE_EDITOR='sed -i.bak 1s/pick/edit/' git rebase -q -i HEAD~1 2>&1; echo mine > g",
		"an edit":        "git config rebase.autoStash true; echo mine > main.go",
		"a hidden edit":  "echo ours > main.go; git commit -qam two; git update-index --assume-unchanged conf; echo mine > conf",
	} {
		t.Run(name, func(t *testing.T) {
			origin := newRepo(t)
			shIn(t, origin.Dir, "echo 1 > conf; git add conf; git commit -qm conf")
			dir := t.TempDir()
			shIn(t, dir, "git clone -q '"+origin.Dir+"' .; git config user.email t@example.invalid; git config user.name t; echo 1 > g; git add g; git commit -qm one")
			shIn(t, origin.Dir, "echo theirs > main.go; git commit -qam theirs")
			shIn(t, dir, work)
			const state = "git status --porcelain; git rev-parse HEAD; git rev-parse --abbrev-ref HEAD; git stash list; cat conf g main.go"
			before := shIn(t, dir, state)
			if err := Open(dir).PullRebase(t.Context()); err == nil {
				t.Error("PullRebase went through")
			}
			if after := shIn(t, dir, state); after != before {
				t.Errorf("the checkout was\n%s\nand is\n%s", before, after)
			}
		})
	}
}

// A branch name carrying a refspec colon or a leading dash must never reach
// push/fetch: joined into a refspec it would retarget it.
func TestPushFetchRejectInvalidBranchNames(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	for _, bad := range []string{"a:b", "-x", "a..b", "bad name"} {
		if err := r.PushBranch(ctx, "origin", bad); err == nil {
			t.Errorf("PushBranch(%q) accepted", bad)
		}
		if err := r.CanPushBranch(ctx, "origin", "HEAD", bad); err == nil {
			t.Errorf("CanPushBranch(%q) accepted", bad)
		}
		if err := r.FetchBranch(ctx, "origin", bad); err == nil {
			t.Errorf("FetchBranch(%q) accepted", bad)
		}
		if _, _, err := r.RemoteBranchTip(ctx, "origin", bad); err == nil {
			t.Errorf("RemoteBranchTip(%q) accepted", bad)
		}
	}
}

// A refspec side carrying ':' or a leading '+' would name a second ref
// or force the update, whatever branch the caller asked to publish:
// CanPushBranch joins source into "source:refs/heads/<branch>" and
// PushRef joins both sides, so each side is refused before git parses it.
func TestPushRefspecSidesRejectInjection(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	for _, badSource := range []string{"HEAD:refs/heads/main", "+HEAD", "-HEAD", "", "bad name", "a*b", `a\b`} {
		if err := r.CanPushBranch(ctx, "origin", badSource, "review/01-sec"); err == nil {
			t.Errorf("CanPushBranch source %q accepted", badSource)
		}
		if err := r.PushRef(ctx, "origin", badSource, "refs/heads/review/x"); err == nil {
			t.Errorf("PushRef source %q accepted", badSource)
		}
	}
	for _, badTarget := range []string{"refs/heads/main:refs/heads/other", "+refs/heads/x", "review/x", "refs/heads/a..b", "refs/heads/-x", ""} {
		if err := r.PushRef(ctx, "origin", "HEAD", badTarget); err == nil {
			t.Errorf("PushRef target %q accepted", badTarget)
		}
	}
}

func TestPushBranchCanPushBranchAndFetchBranch(t *testing.T) {
	origin := newRepo(t)
	cloneDir := t.TempDir()
	gitOut(t, cloneDir, "clone", origin.Dir, ".")
	gitIn(t, cloneDir, "config", "user.email", "test@example.invalid")
	gitIn(t, cloneDir, "config", "user.name", "test")
	r := Open(cloneDir)
	ctx := context.Background()

	baseTip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	// CanPushBranch succeeds for valid commit to new branch
	if err := r.CanPushBranch(ctx, "origin", baseTip, "review/01-sec"); err != nil {
		t.Fatalf("CanPushBranch failed: %v", err)
	}
	// CanPushBranch fails for nonexistent commit
	if err := r.CanPushBranch(ctx, "origin", "nonexistent-source-ref", "review/01-sec"); err == nil {
		t.Fatal("CanPushBranch on nonexistent commit should return error")
	}
	// CanPushBranch fails for invalid remote
	if err := r.CanPushBranch(ctx, "bad-remote", baseTip, "review/01-sec"); err == nil {
		t.Fatal("CanPushBranch with invalid remote should return error")
	}

	// Create and push branch, and nothing beside it: a tag not published yet
	// is the user's to publish.
	gitIn(t, cloneDir, "branch", "review/01-sec", baseTip)
	gitIn(t, cloneDir, "tag", "-a", "-m", "next", "v2.0.0")
	gitIn(t, cloneDir, "config", "push.followTags", "true")
	if err := r.PushBranch(ctx, "origin", "review/01-sec"); err != nil {
		t.Fatalf("PushBranch failed: %v", err)
	}
	if tags := gitOut(t, origin.Dir, "tag"); tags != "" {
		t.Errorf("PushBranch published the tags %q", tags)
	}

	// Verify remote has the branch
	remoteTip, found, err := r.RemoteBranchTip(ctx, "origin", "review/01-sec")
	if err != nil || !found || remoteTip != baseTip {
		t.Fatalf("RemoteBranchTip = %q, %v, %v; want %q, true, nil", remoteTip, found, err, baseTip)
	}

	// Fetch branch into a second clone that does not have it yet
	secondClone := t.TempDir()
	gitOut(t, secondClone, "clone", origin.Dir, ".")
	r2 := Open(secondClone)
	if err := r2.FetchBranch(ctx, "origin", "review/01-sec"); err != nil {
		t.Fatalf("FetchBranch failed: %v", err)
	}
	fetchedTip, err := r2.Tip(ctx, "refs/heads/review/01-sec")
	if err != nil || fetchedTip != baseTip {
		t.Fatalf("Tip after FetchBranch = %q, %v; want %q", fetchedTip, err, baseTip)
	}
}

func TestPush(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	origin := newRepo(t)
	gitIn(t, origin.Dir, "config", "receive.denyCurrentBranch", "ignore")
	cloneDir := t.TempDir()
	gitOut(t, cloneDir, "clone", origin.Dir, ".")
	gitIn(t, cloneDir, "config", "user.email", "test@example.invalid")
	gitIn(t, cloneDir, "config", "user.name", "test")
	r := Open(cloneDir)
	ctx := context.Background()

	// Commit a change in the clone
	if err := os.WriteFile(filepath.Join(cloneDir, "pushed.txt"), []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, cloneDir, "add", "pushed.txt")
	gitIn(t, cloneDir, "commit", "-m", "push test commit")

	localTip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	if err := r.Push(ctx); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	originTip := gitOut(t, origin.Dir, "rev-parse", "HEAD")
	if originTip != localTip {
		t.Fatalf("origin tip = %s, want %s after Push", originTip, localTip)
	}

	// Push with no upstream or unpushed branch without upstream fails
	gitIn(t, cloneDir, "checkout", "-b", "no-upstream")
	if err := r.Push(ctx); err == nil {
		t.Fatal("Push on branch without upstream should return error")
	}
}

// A nested repository is listed by git as one "dir/" entry. It is skipped,
// not read as a file: reading it failed every sample of a tree holding one.
func TestSampleSkipsANestedRepository(t *testing.T) {
	r := newRepo(t)
	nested := filepath.Join(r.Dir, "vendor", "lib")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, nested, "init", "-q")
	if err := os.WriteFile(filepath.Join(r.Dir, "new.txt"), []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, ok := r.Sample(context.Background(), nil)
	if !ok || st.Ins != 2 {
		t.Fatalf("Sample = %+v, %v; want the two untracked lines and the nested repo skipped", st, ok)
	}
}

// The push variants read the push URL, not the fetch URL: a fork workflow
// pushes stack branches to the fork while the base comes from upstream, so
// reading the fetch side would miss the published layer, fetch a branch
// that is not there, or report a tip upstream never held. Both bares are
// local, so ls-remote and fetch need no network.
func TestPushURLReadsAndFetchBranch(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	baseTip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "branch", "review/01-sec", baseTip)
	forkDir := t.TempDir()
	gitOut(t, t.TempDir(), "init", "--bare", "-q", forkDir)
	gitIn(t, r.Dir, "push", "-q", forkDir, "review/01-sec")
	gitIn(t, r.Dir, "config", "remote.origin.url", filepath.Join(t.TempDir(), "upstream.git"))
	gitIn(t, r.Dir, "config", "remote.origin.pushurl", forkDir)
	gitIn(t, r.Dir, "config", "remote.fork.url", forkDir)
	got, found, err := r.RemoteBranchTip(ctx, "fork", "review/01-sec")
	if err != nil || !found || got != baseTip {
		t.Fatalf("RemoteBranchTip = %q, %v, %v; want %q, true, nil", got, found, err, baseTip)
	}
	if _, found, err := r.RemoteBranchTip(ctx, "fork", "review/99-missing"); err != nil || found {
		t.Fatalf("RemoteBranchTip(missing) found=%v err=%v, want false, nil", found, err)
	}
	// Git lists a branch named after another's whole ref with it, and first
	// when that name sorts first.
	gitIn(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "later")
	gitIn(t, r.Dir, "push", "-q", forkDir, baseTip+":refs/heads/zeta", "HEAD:refs/heads/refs/heads/zeta")
	if got, found, err := r.RemoteBranchTip(ctx, "fork", "zeta"); err != nil || !found || got != baseTip {
		t.Fatalf("RemoteBranchTip(zeta) = %q, %v, %v; want %q, true, nil", got, found, err, baseTip)
	}
	if _, _, err := r.RemoteBranchTip(ctx, "evil/x", "review/01-sec"); err == nil {
		t.Fatal("RemoteBranchTip accepted a remote shaped like a path")
	}
	// ls-remote patterns are globs: "review/01" selects review/01-sec the
	// way the stack's own prefix does, and "review/" alone matches nothing.
	tips, err := r.RemotePushBranchesWithPrefix(ctx, "origin", "review/01")
	if err != nil {
		t.Fatalf("RemotePushBranchesWithPrefix: %v", err)
	}
	if len(tips) != 1 || tips["review/01-sec"] != baseTip {
		t.Fatalf("RemotePushBranchesWithPrefix = %v, want review/01-sec at %q", tips, baseTip)
	}
	if _, err := r.RemotePushBranchesWithPrefix(ctx, "evil/x", "review/01"); err == nil {
		t.Fatal("RemotePushBranchesWithPrefix accepted a remote shaped like a path")
	}
	cloneDir := t.TempDir()
	gitOut(t, cloneDir, "clone", "-q", "--no-local", forkDir, ".")
	r2 := Open(cloneDir)
	// The clone holds the branch only as a remote-tracking ref; drop it so
	// FetchPushBranch is what restores the local branch.
	gitIn(t, cloneDir, "update-ref", "-d", "refs/remotes/origin/review/01-sec")
	if err := r2.FetchPushBranch(ctx, "origin", "review/01-sec"); err != nil {
		t.Fatalf("FetchPushBranch failed: %v", err)
	}
	if got, err := r2.Tip(ctx, "refs/heads/review/01-sec"); err != nil || got != baseTip {
		t.Fatalf("Tip after FetchPushBranch = %q, %v; want %q", got, err, baseTip)
	}
	if err := r2.FetchPushBranch(ctx, "evil/x", "review/01-sec"); err == nil {
		t.Fatal("FetchPushBranch accepted a remote shaped like a path")
	}
}

// FastForward moves the checked-out branch only forward: a divergent tip
// must refuse rather than drop a local commit, and a descendant must land
// exactly.
func TestFastForwardMovesOnlyForward(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "checkout", "-q", "-b", "ahead")
	if err := os.WriteFile(filepath.Join(r.Dir, "ahead.txt"), []byte("ahead\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "ahead")
	ahead, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "checkout", "-q", "main")
	if err := r.FastForward(ctx, ahead); err != nil {
		t.Fatalf("FastForward to a descendant: %v", err)
	}
	if got, err := r.Tip(ctx, "HEAD"); err != nil || got != ahead {
		t.Fatalf("HEAD after FastForward = %q, %v; want %q", got, err, ahead)
	}
	// A divergent tip (the base commit's sibling would need a second root;
	// use an ancestor rewritten by a local-only commit) must refuse.
	gitIn(t, r.Dir, "checkout", "-q", "-b", "divergent", base)
	if err := os.WriteFile(filepath.Join(r.Dir, "div.txt"), []byte("div\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "divergent")
	divTip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "checkout", "-q", "main")
	before, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.FastForward(ctx, divTip); err == nil {
		t.Fatal("FastForward accepted a divergent tip")
	}
	if got, err := r.Tip(ctx, "HEAD"); err != nil || got != before {
		t.Fatalf("a refused FastForward moved HEAD: %q != %q (%v)", got, before, err)
	}
}

// BranchUpstream names the configured upstream remote and destination ref,
// and refuses a branch with none rather than inventing one push would use.
func TestBranchUpstreamNamesTheConfiguredRemote(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitOut(t, t.TempDir(), "init", "--bare", "-q", bare)
	gitIn(t, r.Dir, "remote", "add", "origin", bare)
	gitIn(t, r.Dir, "push", "-q", "-u", "origin", "main")
	remote, ref, err := r.BranchUpstream(ctx, "main")
	if err != nil {
		t.Fatalf("BranchUpstream(main): %v", err)
	}
	if remote != "origin" || ref != "refs/heads/main" {
		t.Fatalf("BranchUpstream(main) = %q, %q; want origin, refs/heads/main", remote, ref)
	}
	gitIn(t, r.Dir, "checkout", "-q", "-b", "local-only")
	if _, _, err := r.BranchUpstream(ctx, "local-only"); err == nil {
		t.Fatal("BranchUpstream(local-only) succeeded without an upstream")
	}
}

// A run can start in one worktree and land on the branch another is on. Moving
// that branch would show what landed as staged for removal over there.
func TestJobsTargetWaitsWhileAnotherWorktreeIsOnIt(t *testing.T) {
	home := newRepo(t)
	ctx := t.Context()
	base := gitOut(t, home.Dir, "rev-parse", "HEAD")
	dir := filepath.Join(t.TempDir(), "feature")
	gitIn(t, home.Dir, "worktree", "add", "-q", "-b", "feature", dir)
	r := Open(dir)
	w, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Remove(context.WithoutCancel(ctx)) }()
	if err := os.WriteFile(filepath.Join(w.Dir, "landed.txt"), []byte("landed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.CommitAll(ctx, "review"); err != nil {
		t.Fatal(err)
	}

	if mr := r.MergePinned(ctx, "main", w.Branch, "land"); !mr.Merged || mr.Detail != "" {
		t.Fatalf("MergePinned = %+v, want a landing", mr)
	}
	if err := r.AttachJobsTarget(ctx, "main"); err != nil {
		t.Fatal(err)
	}

	if head, status := gitOut(t, home.Dir, "rev-parse", "HEAD"), gitOut(t, home.Dir, "status", "--porcelain"); head != base || status != "" {
		t.Errorf("the checkout on main has HEAD %s and status %q, want %s and nothing changed", head, status, base)
	}
	landed := gitOut(t, home.Dir, "rev-parse", JobsTargetRef("main"))
	gitIn(t, home.Dir, "cat-file", "-e", landed+":landed.txt")

	gitIn(t, home.Dir, "switch", "-q", "--detach")
	if err := r.AttachJobsTarget(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, home.Dir, "rev-parse", "main"); got != landed {
		t.Errorf("main = %s once no checkout is on it, want the landing %s", got, landed)
	}
}

// Git puts a branch back when a rebase of it is aborted. What landed on it
// meanwhile was on no other branch.
func TestJobsTargetWaitsOutARebaseOfIt(t *testing.T) {
	for _, backend := range []string{"merge", "apply"} {
		t.Run(backend, func(t *testing.T) {
			r := newRepo(t)
			dir := filepath.Join(t.TempDir(), "rebasing")
			shIn(t, r.Dir, "git worktree add -q -b target '"+dir+"'; echo ours > main.go; git commit -qam ours")
			shIn(t, dir, "echo theirs > main.go; git commit -qam theirs; ! git rebase -q --"+backend+" main 2>&1")
			shIn(t, r.Dir, "git switch -qc review target; echo x > landed.txt; git add -A; git commit -qm review; git switch -q main")

			if mr := r.MergePinned(t.Context(), "target", "review", "land"); !mr.Merged {
				t.Fatalf("MergePinned = %+v", mr)
			}
			shIn(t, dir, "git rebase --abort")
			if err := r.AttachJobsTarget(t.Context(), "target"); err != nil {
				t.Fatal(err)
			}
			if at, err := r.CheckedOutAt(t.Context(), "target"); err != nil || at != RealPath(dir) {
				t.Errorf("target is checked out at %q, %v; want %s", at, err, dir)
			}
			gitIn(t, r.Dir, "cat-file", "-e", JobsTargetRef("target")+":landed.txt")
		})
	}
}

func TestAttachJobsTargetRefusesToLoseTheParkedTip(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	parkedRef := JobsTargetRef("main")
	hasParked := func() bool {
		_, err := r.Tip(ctx, parkedRef)
		return err == nil
	}
	parkedTip := func() string {
		tip, err := r.Tip(ctx, parkedRef)
		if err != nil {
			t.Fatalf("side ref %s: %v", parkedRef, err)
		}
		return tip
	}
	branchTip := func() string {
		tip, err := r.Tip(ctx, "refs/heads/main")
		if err != nil {
			t.Fatalf("main: %v", err)
		}
		return tip
	}
	gitIn(t, r.Dir, "checkout", "-q", "-b", "side")
	if err := os.WriteFile(filepath.Join(r.Dir, "side.txt"), []byte("side\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "side work")
	sideTip := gitOut(t, r.Dir, "rev-parse", "HEAD")
	gitIn(t, r.Dir, "checkout", "-q", "main")
	gitIn(t, r.Dir, "checkout", "-q", "-b", "landing")
	if err := os.WriteFile(filepath.Join(r.Dir, "landed.txt"), []byte("landed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "landed work")
	landedTip := gitOut(t, r.Dir, "rev-parse", "HEAD")
	gitIn(t, r.Dir, "checkout", "-q", "main")
	gitIn(t, r.Dir, "update-ref", parkedRef, landedTip)
	gitIn(t, r.Dir, "update-ref", "-d", parkedRef)
	if err := r.AttachJobsTarget(ctx, "main"); err != nil {
		t.Fatalf("AttachJobsTarget with no parked tip: %v", err)
	}
	if branchTip() != base {
		t.Fatalf("a no-op attach moved main to %s, want base %s", branchTip(), base)
	}
	gitIn(t, r.Dir, "update-ref", parkedRef, landedTip)
	if err := r.AttachJobsTarget(ctx, "main"); err != nil {
		t.Fatalf("AttachJobsTarget while on main: %v", err)
	}
	if branchTip() != base {
		t.Fatalf("attach while checked out on main moved it to %s, want base %s", branchTip(), base)
	}
	if !hasParked() || parkedTip() != landedTip {
		t.Fatalf("attach while on main lost the parked tip: %s", parkedRef)
	}
	gitIn(t, r.Dir, "update-ref", "refs/heads/main", sideTip)
	gitIn(t, r.Dir, "checkout", "-q", "side")
	if err := r.AttachJobsTarget(ctx, "main"); err == nil {
		t.Fatal("AttachJobsTarget fast-forwarded over a divergent main")
	}
	if branchTip() != sideTip {
		t.Fatalf("a refused attach moved main to %s, want %s", branchTip(), sideTip)
	}
	if !hasParked() || parkedTip() != landedTip {
		t.Fatalf("a refused attach dropped the parked tip %s; its commits are now unreachable", parkedRef)
	}
	gitIn(t, r.Dir, "update-ref", "refs/heads/main", base)
	if err := r.AttachJobsTarget(ctx, "main"); err != nil {
		t.Fatalf("AttachJobsTarget after switching away: %v", err)
	}
	if branchTip() != landedTip {
		t.Fatalf("attach moved main to %s, want the parked tip %s", branchTip(), landedTip)
	}
	if hasParked() {
		t.Fatal("a successful attach left the side ref behind")
	}
}
