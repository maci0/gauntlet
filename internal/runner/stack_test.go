// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"golang.org/x/text/unicode/norm"
)

func stackRepo(t *testing.T) (repo, remote string) {
	t.Helper()
	repo = testRepo(t)
	remote = filepath.Join(t.TempDir(), "remote.git")
	if out, err := exec.Command("git", "init", "--bare", "-q", remote).CombinedOutput(); err != nil {
		t.Fatalf("init bare remote: %v: %s", err, out)
	}
	gitOut(t, repo, "remote", "add", "origin", remote)
	gitOut(t, repo, "push", "-u", "origin", "main")
	return repo, remote
}

func fakeGH(t *testing.T) (logPath, statePath string) {
	t.Helper()
	dir := t.TempDir()
	logPath, statePath = filepath.Join(dir, "gh.log"), filepath.Join(dir, "prs")
	if err := os.WriteFile(statePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	body := `
printf '%s\n' "$*" >> "$GAUNTLET_GH_LOG"
case "$1 $2" in
  "auth status")
    if [ "${GAUNTLET_GH_FAIL_AUTH:-}" = 1 ]; then echo logged-out >&2; exit 1; fi
    exit 0 ;;
  "repo view") printf '{"nameWithOwner":"owner/repo"}\n'; exit 0 ;;
  "pr list")
    head="" base=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --head) head="$2"; shift 2 ;;
        --base) base="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    # Real gh documents that --head does not support OWNER:BRANCH, and
    # matches nothing when given it. Refusing it here is what keeps a
    # cross-fork run from silently failing to find its own PRs.
    case "$head" in
      *:*) echo 'the "<owner>:<branch>" syntax is not supported for --head' >&2; exit 1 ;;
    esac
    found="" owner=""
    while IFS='|' read -r h b u o; do
      if [ "$h" = "$head" ] && [ "$b" = "$base" ]; then found="$u"; owner="$o"; fi
    done < "$GAUNTLET_GH_STATE"
    if [ -n "$found" ]; then
      printf '[{"url":"%s","headRefName":"%s","baseRefName":"%s","headRepositoryOwner":{"login":"%s"}}]\n' \
        "$found" "$head" "$base" "$owner"
    else
      printf '[]\n'
    fi
    exit 0 ;;
  "pr create")
    head="" base=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --head) head="$2"; shift 2 ;;
        --base) base="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    if [ "${GAUNTLET_GH_FAIL_CREATE:-}" = 1 ]; then echo refused >&2; exit 1; fi
    # A create that prints a URL and records nothing: the lookup that follows
    # has to notice the pull request does not exist.
    if [ "${GAUNTLET_GH_LIE_CREATE:-}" = 1 ]; then
      printf 'https://github.com/owner/repo/pull/1\n'
      exit 0
    fi
    # The create prints a URL and then makes the local branch unreadable, so
    # the tip read after a failed lookup has a real failure to answer.
    if [ "${GAUNTLET_GH_BREAK_TIP:-}" = 1 ]; then
      printf 'https://github.com/owner/repo/pull/1\n'
      ref=$(git rev-parse --git-path "refs/heads/${head##*:}") || exit 0
      printf 'not-a-sha\n' > "$ref"
      exit 0
    fi
    # gh pr create does accept OWNER:BRANCH; the PR records the bare branch
    # name and the owner of the repository the head lives in.
    owner="owner"
    case "$head" in
      *:*) owner="${head%%:*}" ;;
    esac
    head="${head##*:}"
    url="https://github.com/owner/repo/pull/$(($(wc -l < "$GAUNTLET_GH_STATE") + 1))"
    printf '%s|%s|%s|%s\n' "$head" "$base" "$url" "$owner" >> "$GAUNTLET_GH_STATE"
    printf '%s\n' "$url"
    exit 0 ;;
esac
echo "unexpected gh invocation: $*" >&2
exit 2`
	fakeAgent(t, dir, "gh", body)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GAUNTLET_GH_LOG", logPath)
	t.Setenv("GAUNTLET_GH_STATE", statePath)
	return logPath, statePath
}

func stackConfig(t *testing.T, repo string, reviews []string, body string) Config {
	t.Helper()
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", body)
	cfg := baseConfig(t, repo, set, reviews, bin)
	cfg.StackedPRs = true
	cfg.PRBase = "main"
	cfg.PushRemote = "origin"
	cfg.PRRepo = "owner/repo"
	cfg.PRHost = "github.com"
	return cfg
}

func TestStackedPRsBuildLinearRemoteGraphWithoutTouchingCheckout(t *testing.T) {
	repo, _ := stackRepo(t)
	logPath, statePath := fakeGH(t)
	base := gitOut(t, repo, "rev-parse", "main")
	b1 := gitx.StackLoopFinalBranch(1, 0, "first-review", "fix: add first layer")
	b2 := gitx.StackLoopFinalBranch(1, 1, "second-review", "fix: add second layer")
	// A tag carrying a stack branch's exact name must not shadow the branch:
	// bare-ref resolution prefers tags, which would re-parent the stack.
	gitOut(t, repo, "tag", b1)
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
case "$*" in
  *first-review*) printf 'first\n' > first.txt; echo 'SUBJECT: fix: add first layer' ;;
  *second-review*) printf 'second\n' > second.txt; echo 'SUBJECT: fix: add second layer' ;;
esac
echo 'RESULT: changed=1'`)

	r, events := runRecorded(t, cfg)
	if got := r.Stats().Counts(); got.OK != 2 || got.Failures() != 0 {
		t.Fatalf("counts: %+v", got)
	}
	if got := gitOut(t, repo, "rev-parse", "main"); got != base {
		t.Fatalf("original branch moved: %s != %s", got, base)
	}
	for _, name := range []string{"first.txt", "second.txt"} {
		if _, err := os.Stat(filepath.Join(repo, name)); !os.IsNotExist(err) {
			t.Fatalf("%s reached the original checkout", name)
		}
	}
	if got := gitOut(t, repo, "rev-parse", b2+"^"); got != gitOut(t, repo, "rev-parse", "refs/heads/"+b1) {
		t.Fatalf("second layer parent = %s, want first layer", got)
	}
	if got := gitOut(t, repo, "diff", "--name-only", "refs/heads/"+b1+"..refs/heads/"+b2); got != "second.txt" {
		t.Fatalf("second PR incremental diff = %q", got)
	}
	for _, branch := range []string{b1, b2} {
		gitOut(t, repo, "show-ref", "--verify", "refs/remotes/origin/"+branch)
	}
	state, _ := os.ReadFile(statePath)
	wantState := b1 + "|main|https://github.com/owner/repo/pull/1|owner\n" +
		b2 + "|" + b1 + "|https://github.com/owner/repo/pull/2|owner\n"
	if string(state) != wantState {
		t.Fatalf("PR stack:\n%s\nwant:\n%s", state, wantState)
	}
	if countKind(events, EvPullRequest) != 2 {
		t.Fatalf("pull request events = %d", countKind(events, EvPullRequest))
	}
	var published []Event
	for _, ev := range events {
		if ev.Kind == EvPullRequest {
			published = append(published, ev)
		}
	}
	// The URLs are the same two the state file above pins, one per layer: a
	// "non-empty" check would pass if every event reported the same PR.
	if published[0].Branch != b1 || published[0].Base != "main" ||
		published[0].URL != "https://github.com/owner/repo/pull/1" ||
		published[1].Branch != b2 || published[1].Base != b1 ||
		published[1].URL != "https://github.com/owner/repo/pull/2" {
		t.Fatalf("pull request event fields: %+v", published)
	}
	// One file per layer, so the counts are exact rather than merely present.
	if published[0].Ins == nil || *published[0].Ins != 1 ||
		published[0].Del == nil || *published[0].Del != 0 {
		t.Fatalf("pull request event line counts: %+v", published[0])
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Fatalf("stack worktree survived:\n%s", list)
	}
	logBody, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logBody), "pr create") {
		t.Fatal("gh never created the PRs")
	}
	headBranch, headTip := r.StackHead()
	b2Tip := gitOut(t, repo, "rev-parse", "refs/heads/"+b2)
	if headBranch != b2 || headTip != b2Tip {
		t.Fatalf("r.StackHead() = %q, %q; want %q, %q", headBranch, headTip, b2, b2Tip)
	}
	if got := r.StackPublished(); got != 2 {
		t.Fatalf("r.StackPublished() = %d, want 2", got)
	}
}

func TestStackedPRsCollapseNoChangeLayer(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	base := gitOut(t, repo, "rev-parse", "main")
	cfg := stackConfig(t, repo, []string{"first-review", "empty-review", "third-review"}, `
case "$*" in
  *first-review*) echo first > first.txt; echo 'RESULT: changed=1' ;;
  *empty-review*) echo 'RESULT: no-changes' ;;
  *third-review*) echo third > third.txt; echo 'RESULT: changed=1' ;;
esac`)

	runQuiet(t, cfg)
	// Neither fixture prints a SUBJECT, so the topic comes from the generated
	// fallback subject; the no-change layer never commits, so the only name it
	// ever had is the provisional one.
	b1 := gitx.StackLoopFinalBranch(1, 0, "first-review", "chore: add first.txt")
	empty := gitx.StackLoopProvisionalBranch(base, 1, 1, "empty-review")
	b3 := gitx.StackLoopFinalBranch(1, 2, "third-review", "chore: add third.txt")
	if got := gitOut(t, repo, "rev-parse", b3+"^"); got != gitOut(t, repo, "rev-parse", b1) {
		t.Fatalf("third layer did not collapse onto first: %s", got)
	}
	cmd := exec.Command("git", "show-ref", "--verify", "refs/heads/"+empty)
	cmd.Dir = repo
	if err := cmd.Run(); err == nil {
		t.Fatal("no-change branch survived")
	}
	state, _ := os.ReadFile(statePath)
	if strings.Contains(string(state), empty) || !strings.Contains(string(state), b3+"|"+b1+"|") {
		t.Fatalf("no-change layer leaked into PR stack:\n%s", state)
	}
}

func TestStackedPRsRetryStartsFromCleanLayer(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	marker := filepath.Join(t.TempDir(), "attempts")
	cfg := stackConfig(t, repo, []string{"retry-review"}, `
if [ ! -e "`+marker+`" ]; then
  touch "`+marker+`"
  echo partial > partial.txt
  exit 7
fi
if [ -e partial.txt ]; then exit 9; fi
echo clean > clean.txt
echo 'RESULT: changed=1'`)
	cfg.Retries = 1
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
		t.Fatalf("retry result: %+v", got)
	}
	branch := gitx.StackLoopFinalBranch(1, 0, "retry-review", "chore: add clean.txt")
	if files := gitOut(t, repo, "diff", "--name-only", "main.."+branch); files != "clean.txt" {
		t.Fatalf("failed attempt leaked into commit: %q", files)
	}
}

func TestStackedPRsPublicationFailureContinuesAndKeepsWorktree(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	t.Setenv("GAUNTLET_GH_FAIL_CREATE", "1")
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo first > change.txt ;;
  *second-review*) echo second > change.txt ;;
esac
echo 'RESULT: changed=1'`)

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 2 || got.OK != 0 {
		t.Fatalf("publication failure counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("later review did not run after publication failed: %q", started)
	}
	base := gitOut(t, repo, "rev-parse", "main")
	b1 := gitx.StackLoopFinalBranch(1, 0, "first-review", "chore: add change.txt")
	b2 := gitx.StackLoopFinalBranch(1, 1, "second-review", "chore: update change.txt")
	gitOut(t, repo, "show-ref", "--verify", "refs/heads/"+b1)
	gitOut(t, repo, "show-ref", "--verify", "refs/heads/"+b2)
	if got := gitOut(t, repo, "rev-parse", b1+"^"); got != base {
		t.Fatalf("first layer parent = %s, want main %s", got, base)
	}
	if got := gitOut(t, repo, "rev-parse", b2+"^"); got != gitOut(t, repo, "rev-parse", b1) {
		t.Fatalf("second layer did not stack on the unconfirmed first layer: parent %s", got)
	}
	if got := gitOut(t, repo, "rev-parse", "main"); got != base {
		t.Fatal("publication failure moved the original branch")
	}
	state, _ := os.ReadFile(statePath)
	if strings.TrimSpace(string(state)) != "" {
		t.Fatalf("a refused create recorded a pull request:\n%s", state)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed after a pull request was not created:\n%s", list)
	}
}

func TestStackedPRsUnreadableTipAfterPushStopsThePass(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	t.Setenv("GAUNTLET_GH_BREAK_TIP", "1")
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo first > committed.txt; echo 'SUBJECT: fix: add the first layer' ;;
  *second-review*) echo second > committed.txt; echo 'SUBJECT: fix: add the second layer' ;;
esac
echo 'RESULT: changed=1'`)

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 1 || got.OK != 0 {
		t.Fatalf("counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 1 {
		t.Fatalf("later review ran after the pushed tip could not be read: %q", started)
	}
	state, _ := os.ReadFile(statePath)
	if strings.TrimSpace(string(state)) != "" {
		t.Fatalf("a pull request was recorded:\n%s", state)
	}
	branch := gitx.StackLoopFinalBranch(1, 0, "first-review", "fix: add the first layer")
	if remote := gitOut(t, repo, "ls-remote", "origin", "refs/heads/"+branch); !strings.Contains(remote, "refs/heads/"+branch) {
		t.Fatalf("pushed layer is not on the remote: %q", remote)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed while its tip could not be read:\n%s", list)
	}
}

func TestStackedPRsDiscardFailureStopsAndKeepsWorktree(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrap := t.TempDir()
	flag := filepath.Join(t.TempDir(), "fail-detach")
	script := "#!/bin/sh\nif [ -f \"$GAUNTLET_FAIL_DETACH\" ]; then\n  for arg in \"$@\"; do\n    if [ \"$arg\" = \"--detach\" ]; then echo detach refused >&2; exit 1; fi\n  done\nfi\nexec " + gitBin + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(wrap, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAUNTLET_FAIL_DETACH", flag)
	t.Setenv("PATH", wrap+string(os.PathListSeparator)+os.Getenv("PATH"))
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review", "third-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo published > published.txt; echo 'SUBJECT: fix: add the published layer' ;;
  *second-review*) touch "$GAUNTLET_FAIL_DETACH"; echo 'PATH: missing.go: claimed a change' ;;
  *third-review*) echo ran > should-not.txt ;;
esac
echo 'RESULT: changed=1'`)

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Fail != 1 {
		t.Fatalf("counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("reviews after a failed discard: %q", started)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed after discard failed:\n%s", list)
	}
}

func TestStackedPRsUnconfirmedPullRequestKeepsTheCommit(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	t.Setenv("GAUNTLET_GH_LIE_CREATE", "1")
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo first > committed.txt; echo 'SUBJECT: fix: add the first layer' ;;
  *second-review*) echo second > committed.txt; echo 'SUBJECT: fix: add the second layer' ;;
esac
echo 'RESULT: changed=1'`)

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 2 || got.OK != 0 {
		t.Fatalf("counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("later review did not run after the pull request was missing: %q", started)
	}
	state, _ := os.ReadFile(statePath)
	if strings.TrimSpace(string(state)) != "" {
		t.Fatalf("a pull request was recorded:\n%s", state)
	}
	base := gitOut(t, repo, "rev-parse", "main")
	branch := gitx.StackLoopFinalBranch(1, 0, "first-review", "fix: add the first layer")
	next := gitx.StackLoopFinalBranch(1, 1, "second-review", "fix: add the second layer")
	gitOut(t, repo, "show-ref", "--verify", "refs/heads/"+branch)
	gitOut(t, repo, "show-ref", "--verify", "refs/heads/"+next)
	if got := gitOut(t, repo, "rev-parse", branch+"^"); got != base {
		t.Fatalf("layer parent = %s, want main %s", got, base)
	}
	if got := gitOut(t, repo, "rev-parse", next+"^"); got != gitOut(t, repo, "rev-parse", branch) {
		t.Fatalf("second layer did not stack on the unconfirmed first layer: parent %s", got)
	}
	if files := gitOut(t, repo, "diff", "--name-only", "main.."+branch); files != "committed.txt" {
		t.Fatalf("unconfirmed layer lost its commit: %q", files)
	}
	if _, found, err := r.repo.RemoteBranchTip(context.Background(), "origin", branch); err != nil || !found {
		t.Fatalf("unconfirmed layer was not pushed: found=%v err=%v", found, err)
	}
	if _, found, err := r.repo.RemoteBranchTip(context.Background(), "origin", next); err != nil || !found {
		t.Fatalf("later layer was not pushed: found=%v err=%v", found, err)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed while its pull request does not exist:\n%s", list)
	}
}

func TestStackedPRsNoChangeKeepsWorktree(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	dirty := filepath.Join(repo, "dirty.go")
	if err := os.WriteFile(dirty, []byte("package dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := stackConfig(t, repo, []string{"empty-review"}, `echo 'RESULT: no-changes'`)
	cfg.AllowDirtyStack = true

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
		t.Fatalf("counts: %+v", got)
	}
	body, err := os.ReadFile(dirty)
	if err != nil || string(body) != "package dirty\n" {
		t.Fatalf("pre-existing dirt = %q, %v", body, err)
	}
	state, _ := os.ReadFile(statePath)
	if strings.TrimSpace(string(state)) != "" {
		t.Fatalf("a no-change layer opened a pull request:\n%s", state)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed when nothing was pushed:\n%s", list)
	}
}

func TestStackedPRsOutsideWriteFailsAndKeepsWorktree(t *testing.T) {
	repo, _ := stackRepo(t)
	sub := filepath.Join(repo, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "keep.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "pkg")
	gitOut(t, repo, "commit", "-qm", "add pkg")
	gitOut(t, repo, "push", "origin", "main")
	dirty := filepath.Join(sub, "dirty.go")
	if err := os.WriteFile(dirty, []byte("package pkg\nfunc dirty() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, statePath := fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
printf 'more\n' >> "`+dirty+`"
echo 'PATH: dirty.go: append a line'
echo 'SUBJECT: fix: touch the launch tree'
echo 'RESULT: changed=1'`)
	cfg.Dir = sub
	cfg.AllowDirtyStack = true

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 2 || got.OK != 0 {
		t.Fatalf("counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("later review did not run after an outside write: %q", started)
	}
	body, err := os.ReadFile(dirty)
	if err != nil || !strings.Contains(string(body), "more") {
		t.Fatalf("launch checkout lost the outside edit: %q, %v", body, err)
	}
	state, _ := os.ReadFile(statePath)
	if strings.TrimSpace(string(state)) != "" {
		t.Fatalf("an outside write opened a pull request:\n%s", state)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed after an outside write:\n%s", list)
	}
}

func TestStackedPRsReportedEditsWithNothingCommittedFail(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
echo 'PATH: missing.go: claimed a change'
echo 'RESULT: changed=1'`)

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 2 || got.OK != 0 {
		t.Fatalf("counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("later review did not run after a report with no commit: %q", started)
	}
	state, _ := os.ReadFile(statePath)
	if strings.TrimSpace(string(state)) != "" {
		t.Fatalf("a report with no commit opened a pull request:\n%s", state)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed when nothing was committed:\n%s", list)
	}
}

func TestStackedPRsOutsideWriteKeepsTheUnpushedCommit(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	leaked := filepath.Join(repo, "leaked.go")
	cfg := stackConfig(t, repo, []string{"first-review"}, `
echo committed > committed.txt
printf 'package leaked\n' > "`+leaked+`"
echo 'PATH: committed.txt: add the layer file'
echo 'PATH: leaked.go: wrote the launch checkout'
echo 'SUBJECT: fix: add a layer and leak one'
echo 'RESULT: changed=1'`)

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 1 || got.OK != 0 {
		t.Fatalf("counts: %+v", got)
	}
	body, err := os.ReadFile(leaked)
	if err != nil || string(body) != "package leaked\n" {
		t.Fatalf("launch checkout lost the outside edit: %q, %v", body, err)
	}
	kept := gitx.LaneBranch("test-l1-01-kept", "first-review")
	if files := gitOut(t, repo, "diff", "--name-only", "main.."+kept); files != "committed.txt" {
		t.Fatalf("unpushed layer = %q, want committed.txt", files)
	}
	if pushed := gitOut(t, repo, "ls-remote", "--heads", "origin", "review/*", "gauntlet/*"); pushed != "" {
		t.Fatalf("outside write was pushed: %s", pushed)
	}
	state, _ := os.ReadFile(statePath)
	if strings.TrimSpace(string(state)) != "" {
		t.Fatalf("outside write opened a pull request:\n%s", state)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed with an unpushed commit:\n%s", list)
	}

	// The failed layer is not a finished one: the next run reviews again.
	cfg = stackConfig(t, repo, []string{"first-review"}, "echo again > again.txt\necho 'RESULT: changed=1'")
	cfg.RunID, cfg.AllowDirtyStack = "next", true
	runQuiet(t, cfg)
	if files := gitOut(t, repo, "diff", "--name-only", "main..."+gitOut(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/review/")); files != "again.txt" {
		t.Fatalf("the next run published %q, want its own again.txt", files)
	}
}

func TestStackedPRsRepeatedRunReusesPRsWithoutAgents(t *testing.T) {
	repo, _ := stackRepo(t)
	logPath, _ := fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo first > first.txt ;;
  *second-review*) echo second > second.txt ;;
esac
echo 'RESULT: changed=1'`)

	runQuiet(t, cfg)
	runQuiet(t, cfg)
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("repeated run launched agents again: %q", started)
	}
	logBody, _ := os.ReadFile(logPath)
	if strings.Count(string(logBody), "pr create") != 2 {
		t.Fatalf("repeated run duplicated PRs:\n%s", logBody)
	}
}

// Only the exact position, pass and review name of a layer match its prefix:
// a longer number is another position, not one that wraps onto this.
func TestStackPrefixOfMatchesOneLayer(t *testing.T) {
	first := gitx.StackLoopPrefix(1, 0, "x-review")
	second := gitx.StackLoopPrefix(2, 6, "x-review")
	for _, tc := range []struct {
		name, prefix string
		want         bool
	}{
		{"review/01-x-review", first, true},
		{"review/01-x-review-fix-topic", first, true},
		{"review/01-x-reviewer", first, false},
		{"review/01-xy-review", first, false},
		{"review/1-x-review", first, false},
		{"review/02-x-review", first, false},
		{"review/02-01-x-review", first, false},
		{"other/01-x-review", first, false},
		{"review/4294967297-x-review", first, false},
		{"review/99999999999999999999-x-review", first, false},
		{"review/02-07-x-review", second, true},
		{"review/07-x-review", second, false},
		{"review/02-4294967303-x-review", second, false},
	} {
		if got := stackPrefixOf(tc.name, tc.prefix); got != tc.want {
			t.Errorf("stackPrefixOf(%q, %q) = %v, want %v", tc.name, tc.prefix, got, tc.want)
		}
	}
}

// A review name may open with a number of its own. Its layer is still found
// under its schedule position, or the repeated run would launch the agent
// again over work that is already published.
func TestStackedPRsRecoverAReviewNamedAfterANumber(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"2-factor-review"}, `
echo x >> "`+marker+`"
echo first > first.txt
echo 'SUBJECT: fix: require a second factor'
echo 'RESULT: changed=1'`)

	runQuiet(t, cfg)
	if r := runQuiet(t, cfg); r.Stats().Counts().OK != 1 {
		t.Fatalf("repeated run: %+v, want the published layer reused", r.Stats().Counts())
	}
	started, _ := os.ReadFile(marker)
	if got := strings.Count(string(started), "x"); got != 1 {
		t.Fatalf("the agent ran %d times, want once", got)
	}
}

func TestStackedPRsResumePublishesCommittedBranchWithoutRerunningAgent(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review"}, `
echo x >> "`+marker+`"
echo first > first.txt
echo 'SUBJECT: fix: publish recovered layer'
echo 'RESULT: changed=1'`)
	t.Setenv("GAUNTLET_GH_FAIL_CREATE", "1")
	runQuiet(t, cfg)
	t.Setenv("GAUNTLET_GH_FAIL_CREATE", "")
	for _, want := range []string{"Opened PR for first-review", "Reused PR for first-review"} {
		_, events := runRecorded(t, cfg)
		if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Kind == EvLog && strings.HasPrefix(ev.Text, want) }) {
			t.Errorf("no %q in the log", want)
		}
	}

	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 1 {
		t.Fatalf("resume reran the committed review: %q", started)
	}
	state, _ := os.ReadFile(statePath)
	if strings.Count(string(state), "https://github.com/owner/repo/pull/") != 1 {
		t.Fatalf("resume did not publish exactly one PR:\n%s", state)
	}
}

func TestStackedPRsCancellationKeepsWorktreeAndPublishesNothing(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"slow-review"}, `
echo partial > partial.txt
sleep 10`)
	cfg.Timeout = 30 * time.Second
	bus := NewBus()
	drain(bus)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	onFirstEvent(bus, EvReviewStart, cancel)
	r.Run(ctx)
	bus.Close()
	// Nothing was pushed, so the checkout stays. The unpublished branch is
	// still discarded: a cancel is not a commit, and the next attempt has to
	// be able to take the name.
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("canceled stack worktree was removed:\n%s", list)
	}
	base := gitOut(t, repo, "rev-parse", "main")
	// The review never committed, so the only name the layer ever had is the
	// provisional one; nothing under the prefix may have reached the remote.
	branch := gitx.StackLoopProvisionalBranch(base, 1, 0, "slow-review")
	if _, found, err := r.repo.RemoteBranchTip(context.Background(), "origin", branch); err != nil || found {
		t.Fatalf("canceled layer was published: found=%v err=%v", found, err)
	}
	remotes, err := r.repo.RemoteBranchesWithPrefix(context.Background(), "origin",
		gitx.StackLoopPrefix(1, 0, "slow-review"))
	if err != nil || len(remotes) != 0 {
		t.Fatalf("canceled layer left remote branches: %v err=%v", remotes, err)
	}
}

func TestStackedPRsFailedReviewIsDiscardedBeforeNextLayer(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	cfg := stackConfig(t, repo, []string{"bad-review", "good-review"}, `
case "$*" in
  *bad-review*) echo partial > partial.txt; exit 7 ;;
  *good-review*)
    if [ -e partial.txt ]; then exit 9; fi
    echo good > good.txt
    echo 'RESULT: changed=1' ;;
esac`)
	cfg.Retries = 0

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 1 || got.OK != 1 {
		t.Fatalf("results after failed layer: %+v", got)
	}
	base := gitOut(t, repo, "rev-parse", "main")
	bad := gitx.StackLoopProvisionalBranch(base, 1, 0, "bad-review")
	good := gitx.StackLoopFinalBranch(1, 1, "good-review", "chore: add good.txt")
	cmd := exec.Command("git", "show-ref", "--verify", "refs/heads/"+bad)
	cmd.Dir = repo
	if cmd.Run() == nil {
		t.Fatal("failed review branch survived")
	}
	if got := gitOut(t, repo, "rev-parse", good+"^"); got != base {
		t.Fatalf("good review based on %s, want main %s", got, base)
	}
	state, _ := os.ReadFile(statePath)
	if strings.Contains(string(state), bad) || !strings.Contains(string(state), good+"|main|") {
		t.Fatalf("failed review entered stack:\n%s", state)
	}
}

// runUntilFirstPR runs cfg and stops the pass once the first pull request is
// published, which is the state a hot reload takes over from.
func runUntilFirstPR(t *testing.T, cfg Config) *Runner {
	t.Helper()
	bus := NewBus()
	events := bus.Subscribe(0)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		stopped := false
		for ev := range events {
			if !stopped && ev.Kind == EvPullRequest {
				stopped = true
				r.RequestStop()
			}
		}
	}()
	go func() { r.Run(context.Background()); close(done) }()
	<-done
	bus.Close()
	return r
}

func TestStackedPRsHotReloadRecoversPublishedPrefix(t *testing.T) {
	repo, _ := stackRepo(t)
	logPath, _ := fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo first > first.txt ;;
  *second-review*) echo second > second.txt ;;
esac
echo 'RESULT: changed=1'`)

	r := runUntilFirstPR(t, cfg)
	if got := r.pendingQueue(); len(got) != 1 || got[0] != "second-review" {
		t.Fatalf("handoff queue = %v", got)
	}

	cfg.ResumeQueue = r.pendingQueue()
	_, resumeEvents := runRecorded(t, cfg)
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("reload reran the completed prefix: %q", started)
	}
	logBody, _ := os.ReadFile(logPath)
	if strings.Count(string(logBody), "pr create") != 2 {
		t.Fatalf("reload duplicated or missed a PR:\n%s", logBody)
	}
	for _, ev := range resumeEvents {
		if ev.Kind == EvPullRequest && ev.Review == "first-review" {
			t.Fatal("resumed run published EvPullRequest for already-completed prefix layer")
		}
	}
}

// A resumed pass first looks up the layers its predecessor published. When that
// fails, the reviews still to run stay queued for whoever resumes next.
func TestStackedPRsFailedPrefixLookupKeepsTheQueue(t *testing.T) {
	repo, remote := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `echo 'RESULT: no-changes'`)
	cfg.ResumeQueue = []string{"second-review"}
	bus := NewBus()
	drain(bus)
	defer bus.Close()
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(remote); err != nil {
		t.Fatal(err)
	}

	r.Run(t.Context())

	if got := r.Stats().Counts(); got.Fail != 1 || got.OK != 0 {
		t.Fatalf("counts = %+v, want the failed lookup recorded", got)
	}
	if got := r.pendingQueue(); !slices.Equal(got, []string{"second-review"}) {
		t.Fatalf("queue = %v, want the review that never ran", got)
	}
}

func TestStackedPRsDirtyCheckoutNeedsConsentAndUsesRemoteBase(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	remoteBase := gitOut(t, repo, "rev-parse", "refs/remotes/origin/main")
	if err := os.WriteFile(filepath.Join(repo, "local-only.txt"), []byte("committed locally\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "local-only.txt")
	gitOut(t, repo, "commit", "-qm", "local only")
	localTip := gitOut(t, repo, "rev-parse", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("dirty tracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("dirty untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := stackConfig(t, repo, []string{"sec-review"},
		`printf 'reviewed\n' > reviewed.txt; echo 'RESULT: changed=1'`)
	bus := NewBus()
	drain(bus)
	_, err := New(context.Background(), cfg, bus)
	bus.Close()
	dirty, ok := errors.AsType[*StackDirtyError](err)
	if !ok {
		t.Fatalf("dirty stack preflight = %v, want StackDirtyError", err)
	}
	if dirty.Remote != "origin" || dirty.Base != "main" ||
		!strings.Contains(dirty.Error(), "main.go") || !strings.Contains(dirty.Error(), "untracked.txt") {
		t.Fatalf("dirty stack detail = %+v (%v)", dirty, dirty)
	}
	var nilDirty *StackDirtyError
	if nilDirty.PathList() != "" {
		t.Fatalf("nil.PathList() = %q, want empty", nilDirty.PathList())
	}
	if nilDirty.Error() != "stacked PR confirmation required" {
		t.Fatalf("nil.Error() = %q, want default message", nilDirty.Error())
	}

	cfg.AllowDirtyStack = true
	r, _ := runRecorded(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
		t.Fatalf("counts: %+v", got)
	}
	if got := gitOut(t, repo, "rev-parse", "main"); got != localTip {
		t.Fatalf("original branch moved: %s != %s", got, localTip)
	}
	for path, want := range map[string]string{
		"main.go": "dirty tracked\n", "untracked.txt": "dirty untracked\n",
	} {
		body, readErr := os.ReadFile(filepath.Join(repo, path))
		if readErr != nil || string(body) != want {
			t.Fatalf("original %s = %q, %v", path, body, readErr)
		}
	}
	if _, statErr := os.Stat(filepath.Join(repo, "reviewed.txt")); !os.IsNotExist(statErr) {
		t.Fatal("review output reached the original checkout")
	}
	branch := gitx.StackLoopFinalBranch(1, 0, "sec-review", "chore: add reviewed.txt")
	if got := gitOut(t, repo, "rev-parse", "refs/heads/"+branch+"^"); got != remoteBase {
		t.Fatalf("stack parent = %s, want fetched remote base %s", got, remoteBase)
	}
	if out, cmdErr := exec.Command("git", "-C", repo, "cat-file", "-e",
		"refs/heads/"+branch+":local-only.txt").CombinedOutput(); cmdErr == nil {
		t.Fatalf("local-only commit leaked into remote-based stack: %s", out)
	}
}

func TestStackedPRsPreflightChecksGitHubAuthenticationBeforeAgent(t *testing.T) {
	t.Run("gh authentication before agent", func(t *testing.T) {
		repo, _ := stackRepo(t)
		fakeGH(t)
		t.Setenv("GAUNTLET_GH_FAIL_AUTH", "1")
		marker := filepath.Join(t.TempDir(), "agent-ran")
		cfg := stackConfig(t, repo, []string{"sec-review"}, `touch "`+marker+`"`)
		bus := NewBus()
		drain(bus)
		if _, err := New(context.Background(), cfg, bus); err == nil || !strings.Contains(err.Error(), "not authenticated") {
			t.Fatalf("logged-out stack preflight = %v", err)
		}
		bus.Close()
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("agent started before gh authentication passed")
		}
	})
}

// A hot reload hands its successor the exact base commit the run was pinned
// to. If the remote base advances in the reload window, the successor must
// keep building the same stack from the pinned commit, not start a new one
// named after the moved tip.
func TestStackedPRsReloadKeepsPinnedBaseWhenRemoteAdvances(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo first > first.txt ;;
  *second-review*) echo second > second.txt ;;
esac
echo 'RESULT: changed=1'`)
	pinned := gitOut(t, repo, "rev-parse", "main")

	r := runUntilFirstPR(t, cfg)

	// The remote base advances while no gauntlet is running, without moving
	// the local checkout: a new commit object pushed straight to the remote.
	tree := gitOut(t, repo, "rev-parse", "main^{tree}")
	advanced := gitOut(t, repo, "commit-tree", "-p", "main", "-m", "advance", tree)
	gitOut(t, repo, "push", "-q", "origin", advanced+":refs/heads/main")

	cfg.ResumeQueue = r.pendingQueue()
	cfg.ResumeStackTip = pinned
	runQuiet(t, cfg)

	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("resume reran or skipped reviews: %q", started)
	}
	b1 := gitx.StackLoopFinalBranch(1, 0, "first-review", "chore: add first.txt")
	b2 := gitx.StackLoopFinalBranch(1, 1, "second-review", "chore: add second.txt")
	if got := gitOut(t, repo, "rev-parse", b2+"^"); got != gitOut(t, repo, "rev-parse", "refs/heads/"+b1) {
		t.Fatalf("resumed layer parent = %s, want the pinned stack's first layer", got)
	}
	// Had the resume followed the advanced base, its second layer would hang
	// off the advanced commit rather than the pinned stack's first layer (the
	// parent check above), and its worktree would have opened under the
	// advanced base's provisional name.
	moved := gitx.StackLoopProvisionalBranch(advanced, 1, 1, "second-review")
	cmd := exec.Command("git", "show-ref", "--verify", "refs/heads/"+moved)
	cmd.Dir = repo
	if cmd.Run() == nil {
		t.Fatal("resume followed the advanced remote base into a new stack")
	}
}

// A hard-killed process leaves a registered stack worktree and possibly a
// branch behind. The next run reuses or removes only that gauntlet-owned
// state; a user's own worktree and branch survive untouched.
func TestStackedPRsRecoverStaleWorktreeWithoutTouchingUnrelatedState(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	userWt := filepath.Join(t.TempDir(), "user-wt")
	gitOut(t, repo, "worktree", "add", "-q", "-b", "user-branch", userWt, "main")
	staleDir := filepath.Join(repo, ".gauntlet", "worktrees", "stack-test")
	gitOut(t, repo, "worktree", "add", "-q", "--detach", staleDir, "main")

	cfg := stackConfig(t, repo, []string{"sec-review"},
		`echo fixed > fixed.txt; echo 'RESULT: changed=1'`)
	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
		t.Fatalf("counts after stale recovery: %+v", got)
	}
	gitOut(t, repo, "show-ref", "--verify", "refs/heads/user-branch")
	list := gitOut(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(list, userWt) {
		t.Fatalf("unrelated worktree was removed:\n%s", list)
	}
	if strings.Contains(list, staleDir) {
		t.Fatalf("stale gauntlet worktree survived the run:\n%s", list)
	}
}

// A rejected push records the layer, keeps the commit and the checkout, and
// the next review still runs from the last base that did push.
func TestStackedPRsPushFailureContinuesAndKeepsWorktree(t *testing.T) {
	repo, remote := stackRepo(t)
	_, statePath := fakeGH(t)
	if err := os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"),
		[]byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) echo first > changed.txt ;;
  *second-review*) echo second > changed.txt ;;
esac
echo 'RESULT: changed=1'`)

	r, events := runRecorded(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 2 || got.OK != 0 || outcomes(events) != got {
		t.Fatalf("push failure counts: %+v, and from the events %+v", got, outcomes(events))
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("later review did not run after the push failed: %q", started)
	}
	base := gitOut(t, repo, "rev-parse", "main")
	b1 := gitx.StackLoopFinalBranch(1, 0, "first-review", "chore: add changed.txt")
	b2 := gitx.StackLoopFinalBranch(1, 1, "second-review", "chore: add changed.txt")
	gitOut(t, repo, "show-ref", "--verify", "refs/heads/"+b1)
	gitOut(t, repo, "show-ref", "--verify", "refs/heads/"+b2)
	if got := gitOut(t, repo, "rev-parse", b1+"^"); got != base {
		t.Fatalf("rejected layer parent = %s, want main %s", got, base)
	}
	if got := gitOut(t, repo, "rev-parse", b2+"^"); got != base {
		t.Fatalf("later layer stacked on the unpushed commit: parent %s", got)
	}
	for _, branch := range []string{b1, b2} {
		if _, found, err := r.repo.RemoteBranchTip(context.Background(), "origin", branch); err != nil || found {
			t.Fatalf("rejected push left a remote branch %s: found=%v err=%v", branch, found, err)
		}
	}
	state, _ := os.ReadFile(statePath)
	if strings.Contains(string(state), b1) || strings.Contains(string(state), b2) {
		t.Fatalf("unpushed branch got a PR:\n%s", state)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed after a rejected push:\n%s", list)
	}
}

// A later pass reuses the checkout a rejected push left behind. Deleting it
// to cut a fresh one is the loss the keep is there to prevent.
func TestStackedPRsPushFailureKeepsTheCheckoutForTheNextPass(t *testing.T) {
	repo, remote := stackRepo(t)
	fakeGH(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("kept.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", ".gitignore")
	gitOut(t, repo, "commit", "-qm", "ignore the scratch marker")
	gitOut(t, repo, "push", "-q", "origin", "main")
	if err := os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"),
		[]byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review"}, `
echo x >> "`+marker+`"
if [ -f kept.txt ]; then echo survived >> "`+marker+`"; fi
echo changed > changed.txt
echo kept > kept.txt
echo 'RESULT: changed=1'`)
	cfg.MaxLoops = 2

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 2 || got.OK != 0 {
		t.Fatalf("push failure counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 || strings.Count(string(started), "survived") != 1 {
		t.Fatalf("next pass did not reuse the kept checkout:\n%s", started)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 2 {
		t.Fatalf("worktree removed after a rejected push:\n%s", list)
	}
}

// breakCommits demands signing in the operator's global config (untouched by
// local-repo blanking) with a signer that does not exist, so every commit fails.
func breakCommits(t *testing.T) {
	t.Helper()
	globalCfg := filepath.Join(t.TempDir(), "global.gitconfig")
	if err := os.WriteFile(globalCfg, []byte("[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = "+filepath.Join(t.TempDir(), "no-such-gpg")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalCfg)
}

// checkSetAside requires each of the results to name a directory that still
// holds the edit its review could not commit, and is no checkout.
func checkSetAside(t *testing.T, results []Result) {
	t.Helper()
	for _, res := range results {
		_, dir, _ := strings.Cut(res.Detail, "what it left stays in ")
		dir, _, _ = strings.Cut(dir, " until ")
		if data, err := os.ReadFile(filepath.Join(dir, "changed.txt")); err != nil || string(data) != "changed "+res.Review+"\n" {
			t.Errorf("%s left %q (%v): %s", res.Review, data, err, res.Detail)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
			t.Errorf("%s still leads to a git directory: %v", dir, err)
		}
	}
}

func TestLaneCommitFailureKeepsTheEdits(t *testing.T) {
	repo := testRepo(t)
	breakCommits(t)
	// A branch may have the last name, and a directory not behind a run tag.
	reviews := []string{"a-review", "b-review", strings.Repeat("c", 220) + "-review"}
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", `
test ! -e changed.txt || exit 7
for name in `+strings.Join(reviews, " ")+`; do case "$*" in *$name*) echo changed $name > changed.txt ;; esac; done
echo 'RESULT: changed=1'`)
	cfg := baseConfig(t, repo, set, reviews, bin)
	cfg.Jobs = 2
	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 3 {
		t.Fatalf("counts: %+v", got)
	}
	checkSetAside(t, r.Stats().Results())
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Errorf("a checkout is still registered:\n%s", list)
	}
	if left := gitOut(t, repo, "for-each-ref", "refs/heads/gauntlet"); left != "" {
		t.Errorf("branches left: %s", left)
	}
	if err := gitx.Open(repo).SweepWorktreeRoot(t.Context()); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gauntlet")); !os.IsNotExist(err) {
		t.Errorf("the next run's sweep left something: %v", err)
	}
}

// A failed commit is recorded, its edits set aside, and the next review still
// runs. Nothing half-made is left in the worktree or on the remote.
func TestStackedPRsCommitFailureContinues(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	breakCommits(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
test ! -e changed.txt || exit 7
for name in first-review second-review; do case "$*" in *$name*) echo changed $name > changed.txt ;; esac; done
echo 'RESULT: changed=1'`)

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.Fail != 2 || got.OK != 0 {
		t.Fatalf("commit failure counts: %+v", got)
	}
	checkSetAside(t, r.Stats().Results())
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 2 {
		t.Fatalf("later review did not run after the commit failed: %q", started)
	}
	state, _ := os.ReadFile(statePath)
	if strings.Contains(string(state), "pull") {
		t.Fatalf("failed commit produced a PR:\n%s", state)
	}
	if got := gitOut(t, repo, "rev-parse", "main"); got != gitOut(t, repo, "rev-parse", "origin/main") {
		t.Fatal("commit failure moved a branch")
	}
}

// A remote with distinct fetch and push URLs is a fork workflow: the base
// repository comes from where fetches read, the PR head owner from where
// pushes land, and the PR is created with the OWNER:BRANCH qualified head.
func TestStackedPRsSeparateFetchAndPushURLsCrossForkHead(t *testing.T) {
	repo := testRepo(t)
	upstream := filepath.Join(t.TempDir(), "upstream.git")
	fork := filepath.Join(t.TempDir(), "fork.git")
	for _, bare := range []string{upstream, fork} {
		if out, err := exec.Command("git", "init", "--bare", "-q", bare).CombinedOutput(); err != nil {
			t.Fatalf("init bare: %v: %s", err, out)
		}
	}
	gitOut(t, repo, "remote", "add", "origin", "https://github.com/upstream/proj.git")
	gitOut(t, repo, "config", "remote.origin.pushurl", "https://github.com/fork/proj.git")
	// insteadOf redirects transport to the local bares; the configured URLs
	// stay what PrepareStack reads and infers the repositories from.
	gitOut(t, repo, "config", "url."+upstream+".insteadOf", "https://github.com/upstream/proj.git")
	gitOut(t, repo, "config", "url."+fork+".insteadOf", "https://github.com/fork/proj.git")
	gitOut(t, repo, "push", "-q", upstream, "main")
	logPath, statePath := fakeGH(t)

	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"sec-review"},
		`echo x >> "`+marker+`"
echo fixed > fixed.txt; echo 'RESULT: changed=1'`)
	cfg.PRRepo, cfg.PRHost = "", "" // force inference from the remote URLs

	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
		t.Fatalf("cross-fork counts: %+v", got)
	}
	base := gitOut(t, repo, "rev-parse", "main")
	branch := gitx.StackLoopFinalBranch(1, 0, "sec-review", "chore: add fixed.txt")
	if out, err := exec.Command("git", "-C", fork, "rev-parse", "refs/heads/"+branch).CombinedOutput(); err != nil {
		t.Fatalf("stack branch missing from the push destination: %v: %s", err, out)
	}
	if err := exec.Command("git", "-C", upstream, "rev-parse", "--verify", "refs/heads/"+branch).Run(); err == nil {
		t.Fatal("stack branch leaked into the fetch-side repository")
	}
	logBody, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logBody), "repo view upstream/proj") {
		t.Fatalf("base repository was not inferred from the fetch URL:\n%s", logBody)
	}
	if !strings.Contains(string(logBody), "--head fork:"+branch) {
		t.Fatalf("PR head was not qualified with the push owner:\n%s", logBody)
	}

	// Recovery must read stack branches from the push side, where they were
	// actually published: with the local branch gone, a rerun fetches the
	// layer back from the fork and reuses its PR without launching the agent.
	gitOut(t, repo, "branch", "-D", branch)
	runQuiet(t, cfg)
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 1 {
		t.Fatalf("fork-side recovery reran the agent: %q", started)
	}
	if got := gitOut(t, repo, "rev-parse", "refs/heads/"+branch+"^"); got != base {
		t.Fatalf("recovered branch parent = %s, want base %s", got, base)
	}
	state, _ := os.ReadFile(statePath)
	if strings.Count(string(state), "https://") != 1 {
		t.Fatalf("fork-side recovery duplicated the PR:\n%s", state)
	}
}

// A hard cancel has no successor, so reviews the stack never reached are
// recorded as interrupted rather than dropped from the stats, the summary,
// and the journal, which is the rule the sequential and parallel loops
// already follow.
func TestStackedPRsHardCancelRecordsStrandedReviews(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"slow-review", "never-review", "also-never-review"}, `
echo partial > partial.txt
sleep 10`)
	cfg.Timeout = 30 * time.Second
	bus := NewBus()
	drain(bus)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	onFirstEvent(bus, EvReviewStart, cancel)
	r.Run(ctx)
	bus.Close()

	counts := r.Stats().Counts()
	if counts.Total() != 3 {
		t.Fatalf("counts = %+v, want all three reviews accounted for", counts)
	}
	if counts.Interrupted != 3 {
		t.Fatalf("interrupted = %d, want the canceled review and both it stranded",
			counts.Interrupted)
	}
	if counts.NotStarted != 2 {
		t.Fatalf("not started = %d, want the two the cancel stranded", counts.NotStarted)
	}
	if got := r.pendingQueue(); len(got) != 0 {
		t.Fatalf("queue left behind with no successor to take it: %v", got)
	}
}

// A cancel kills the git and gh commands that build a layer, so the setup step
// reports its own failure. That review was interrupted, not failed: counting it
// as a failure inflates the failure count on a Ctrl-C and publishes a
// pull_request failure for a layer nobody attempted.
func TestStackSetupFailureAfterCancelCountsAsInterrupted(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"a-review"}, `echo "RESULT: no-changes"`)
	bus := NewBus()
	sub := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(sub, done)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	r.recordStackFailure(canceled, 1, queued{review: "a-review", seq: -1}, "branch", "main",
		"create stack branch", errors.New("signal: killed"))
	bus.Close()

	if got := r.Stats().Counts(); got.Interrupted != 1 || got.NotStarted != 1 || got.Failures() != 0 {
		t.Fatalf("counts = %+v, want the canceled setup recorded as interrupted before it started", got)
	}
	if n := countKind(<-done, EvPullRequest); n != 0 {
		t.Fatalf("published %d pull_request events for a layer nobody attempted", n)
	}
}

// A cancel between a layer's commit and its push is not an edit of the launch
// checkout: the commit has to stay where a later run looks for it.
func TestCancelBeforeThePushKeepsALayerRecoverable(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"a-review"}, "exit 1")
	bus := NewBus()
	drain(bus)
	defer bus.Close()
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := gitOut(t, repo, "rev-parse", "main")
	branch := gitx.StackLoopProvisionalBranch(base, 1, 0, "a-review")
	wt, err := r.openStackWorktree(ctx, branch, base)
	if err != nil {
		t.Fatal(err)
	}
	before, err := r.repo.LaunchTree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Dir, "fixed.txt"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cancel()
	res := Result{Review: "a-review", Status: StatusOK, Subject: "fix: the layer"}
	r.publishStackLayer(ctx, 1, 0, queued{review: "a-review", seq: -1}, branch, wt, &res,
		"main", base, 1, before, &stackProbe{})

	if res.Status != StatusInterrupted {
		t.Fatalf("status = %s (%s), want interrupted", res.Status, res.Detail)
	}
	if got := gitOut(t, repo, "log", "-1", "--format=%s", "refs/heads/"+branch); got != "fix: the layer" {
		t.Fatalf("%s holds %q, want the layer's commit", branch, got)
	}
}

// A setup failure is recorded into the stats, and the run's summary is written
// from those stats. The journal has to carry the same outcome: `gauntlet runs`
// rebuilds a run from its events wherever the index has a hole, so a result
// with no review_end counts in one reading of the run and not in the other.
func TestStackSetupFailurePublishesTheReviewEnd(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"a-review"}, `echo "RESULT: no-changes"`)
	bus := NewBus()
	sub := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(sub, done)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}

	r.recordStackFailure(context.Background(), 1, queued{review: "a-review", seq: -1}, "branch", "main",
		"create stack branch", errors.New("git: fatal"))
	bus.Close()

	ends := <-done
	if n := countKind(ends, EvReviewEnd); n != 1 {
		t.Fatalf("published %d review_end events, want the recorded setup failure journaled", n)
	}
	for _, e := range ends {
		if e.Kind != EvReviewEnd {
			continue
		}
		if e.Review != "a-review" || e.Status != StatusFail || e.Loop != 1 {
			t.Fatalf("review_end = %+v, want the failed review named on its loop", e)
		}
	}
	if got := r.Stats().Counts(); got.Fail != 1 {
		t.Fatalf("counts = %+v, want the setup failure recorded once", got)
	}
}

// promptSetWithSummaries writes prompts that declare a `Summary:` line, which
// is what a shipped prompt carries and what a PR body quotes as its scope.
// promptSet's fixtures declare none, so they exercise only the fallback.
func promptSetWithSummaries(t *testing.T, summaries map[string]string) prompt.Set {
	t.Helper()
	dir := t.TempDir()
	for name, summary := range summaries {
		body := "Summary: " + summary + "\n\nYour goal is to test " + name + ".\n"
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := Discover(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func TestStackedPRBodyDescribesItsLayer(t *testing.T) {
	// A published PR is read by someone who did not watch the run. The body
	// has to say what area the change came from, which files it touched, and
	// that the comparison is against the layer below rather than the root.
	repo, _ := stackRepo(t)
	logPath, _ := fakeGH(t)
	reviews := []string{"first-review", "empty-review", "second-review"}
	cfg := stackConfig(t, repo, reviews, `
case "$*" in
  *first-review*)
    printf 'first\n' > first.txt
    echo 'PATH: first.txt: seed the first fixture'
    echo 'PATH: not-in-the-diff.go: a note the commit cannot vouch for'
    echo 'SUBJECT: fix: add the first layer' ;;
  *empty-review*) echo 'RESULT: no-changes' ;;
  *second-review*) printf 'second\n' > second.txt; echo 'SUBJECT: fix: add the second layer' ;;
esac
echo 'RESULT: changed=1'`)
	cfg.Set = promptSetWithSummaries(t, map[string]string{
		"first-review":  "what the first one looks at",
		"empty-review":  "nothing at all",
		"second-review": "what the second one looks at",
	})

	runQuiet(t, cfg)
	logBody, _ := os.ReadFile(logPath)
	created := strings.Split(string(logBody), "pr create")
	if len(created) != 3 {
		t.Fatalf("want 2 PR creations, log:\n%s", logBody)
	}
	first, second := created[1], created[2]

	for _, want := range []string{
		"fix: add the first layer",
		"\n\nseed the first fixture.\n",
		"Scope: what the first one looks at.",
		"- `first.txt`\n",
		"1 file changed, 1 insertion, 0 deletions.",
		"First layer of a stack, cut from `main`.",
	} {
		if !strings.Contains(first, want) {
			t.Fatalf("the first PR body is missing %q:\n%s", want, first)
		}
	}
	// A note whose path the commit never touched describes the wrong diff and
	// must not be rendered anywhere in the body.
	if strings.Contains(first, "not-in-the-diff") {
		t.Fatalf("a note for an untouched path leaked into the body:\n%s", first)
	}
	for _, want := range []string{
		"Scope: what the second one looks at.",
		"- `second.txt`\n",
		// The review that changed nothing left no branch, so the layer below
		// this one is the first review's, and this is layer 2 of 2 -- not 3,
		// which is where its position in the schedule would have put it.
		"Layer 2 of a stack",
	} {
		if !strings.Contains(second, want) {
			t.Fatalf("the second PR body is missing %q:\n%s", want, second)
		}
	}
	// Every PR's comparison holds one commit, and so must every PR's body: a
	// file list that carried the layer below would describe the wrong diff.
	if strings.Contains(second, "first.txt") {
		t.Fatalf("the second PR body claims the first layer's file:\n%s", second)
	}
}

// A branch from an older stack can sit under the same deterministic prefix --
// even under the exact final name this run would pick. Ancestry, not name,
// decides what is recovered: the stale branch is ignored and survives
// untouched, and the new layer publishes under a disambiguated name.
func TestStackedPRsRejectStaleBranchFromOlderStackByAncestry(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	base := gitOut(t, repo, "rev-parse", "main")
	tree := gitOut(t, repo, "rev-parse", "main^{tree}")
	oldBase := gitOut(t, repo, "commit-tree", tree, "-m", "an older era")
	oldLayer := gitOut(t, repo, "commit-tree", tree, "-p", oldBase, "-m", "chore: add fixed.txt")
	stale := gitx.StackLoopFinalBranch(1, 0, "sec-review", "chore: add fixed.txt")
	gitOut(t, repo, "branch", stale, oldLayer)
	gitOut(t, repo, "push", "-q", "origin", stale)

	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"sec-review"}, `
echo x >> "`+marker+`"
echo fixed > fixed.txt
echo 'RESULT: changed=1'`)
	r := runQuiet(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
		t.Fatalf("counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 1 {
		t.Fatalf("the stale branch was mistaken for a published layer: %q", started)
	}
	if got := gitOut(t, repo, "rev-parse", "refs/heads/"+stale); got != oldLayer {
		t.Fatalf("stale branch moved: %s", got)
	}
	branch := stale + "-" + base[:6]
	if got := gitOut(t, repo, "rev-parse", "refs/heads/"+branch+"^"); got != base {
		t.Fatalf("published layer parent = %s, want base %s", got, base)
	}
	state, _ := os.ReadFile(statePath)
	if !strings.Contains(string(state), branch+"|main|") {
		t.Fatalf("PR head is not the disambiguated branch:\n%s", state)
	}
}

// A killed run can stop after a layer's commit but before its rename and
// push. Recovery finds the provisional branch by prefix, verifies it by
// ancestry, finishes the rename from its own commit subject, and publishes it
// without launching the agent again.
func TestStackedPRsRecoveryFinishesRenameOfCommittedProvisionalLayer(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	base := gitOut(t, repo, "rev-parse", "main")
	provisional := gitx.StackLoopProvisionalBranch(base, 1, 0, "sec-review")
	killed, err := gitx.Open(repo).AddStackWorktree(t.Context(), provisional, "killed", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(killed.Dir, "stranded.txt"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := killed.CommitAll(t.Context(), "fix: recover the stranded layer"); err != nil || !changed {
		t.Fatalf("CommitAll = %v, %v", changed, err)
	}
	commit := gitOut(t, repo, "rev-parse", provisional)

	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"sec-review"}, `
echo x >> "`+marker+`"
echo fixed > fixed.txt
echo 'RESULT: changed=1'`)
	runQuiet(t, cfg)
	if body, _ := os.ReadFile(marker); len(body) != 0 {
		t.Fatalf("recovery reran the committed review: %q", body)
	}
	final := gitx.StackLoopFinalBranch(1, 0, "sec-review", "fix: recover the stranded layer")
	if got := gitOut(t, repo, "rev-parse", "refs/heads/"+final); got != commit {
		t.Fatalf("recovered layer = %s, want the stranded commit %s", got, commit)
	}
	if out := gitOut(t, repo, "ls-remote", "--heads", "origin", final); !strings.Contains(out, final) {
		t.Fatalf("recovered layer never reached the remote: %s", out)
	}
	cmd := exec.Command("git", "show-ref", "--verify", "refs/heads/"+provisional)
	cmd.Dir = repo
	if cmd.Run() == nil {
		t.Fatal("the provisional name survived the recovery rename")
	}
	state, _ := os.ReadFile(statePath)
	if !strings.Contains(string(state), final+"|main|") {
		t.Fatalf("PR head is not the renamed branch:\n%s", state)
	}
}

// A later --max-loops pass gets a fresh worktree cut from the previous pass's
// last published tip, so already-applied fixes are in the tree. The same
// writes then commit nothing and open no second PR.
func TestStackedPRsLaterLoopDoesNotReopenAppliedFixes(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	marker := filepath.Join(t.TempDir(), "reviews")
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
echo x >> "`+marker+`"
case "$*" in
  *first-review*) printf 'first\n' > first.txt; echo 'SUBJECT: fix: add first layer' ;;
  *second-review*) printf 'second\n' > second.txt; echo 'SUBJECT: fix: add second layer' ;;
esac
echo 'RESULT: changed=1'`)
	cfg.MaxLoops = 2

	r, _ := runRecorded(t, cfg)
	if got := r.Stats().Counts(); got.OK != 4 || got.Failures() != 0 {
		t.Fatalf("counts: %+v", got)
	}
	started, _ := os.ReadFile(marker)
	if strings.Count(string(started), "x") != 4 {
		t.Fatalf("expected both passes to run the agent, got %q", started)
	}
	b1 := gitx.StackLoopFinalBranch(1, 0, "first-review", "fix: add first layer")
	b2 := gitx.StackLoopFinalBranch(1, 1, "second-review", "fix: add second layer")
	state, _ := os.ReadFile(statePath)
	wantState := b1 + "|main|https://github.com/owner/repo/pull/1|owner\n" +
		b2 + "|" + b1 + "|https://github.com/owner/repo/pull/2|owner\n"
	if string(state) != wantState {
		t.Fatalf("PR stack:\n%s\nwant:\n%s", state, wantState)
	}
	out, err := exec.Command("git", "-C", repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/review/02-0*").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("loop 2 opened branches after a no-op: %s", out)
	}
}

// When a later pass still finds work, its first layer is a child of the
// previous pass's last published tip, not of --pr-base, and its branch name
// includes the loop number so recovery cannot confuse the two passes.
func TestStackedPRsLaterLoopStacksFromPreviousTip(t *testing.T) {
	repo, _ := stackRepo(t)
	_, statePath := fakeGH(t)
	cfg := stackConfig(t, repo, []string{"first-review", "second-review"}, `
case "$*" in
  *first-review*)
    if [ -f first.txt ]; then printf 'again\n' > first-again.txt
    else printf 'first\n' > first.txt
    fi
    echo 'SUBJECT: fix: add first layer' ;;
  *second-review*)
    if [ -f second.txt ]; then printf 'again\n' > second-again.txt
    else printf 'second\n' > second.txt
    fi
    echo 'SUBJECT: fix: add second layer' ;;
esac
echo 'RESULT: changed=1'`)
	cfg.MaxLoops = 2

	r, _ := runRecorded(t, cfg)
	if got := r.Stats().Counts(); got.OK != 4 || got.Failures() != 0 {
		t.Fatalf("counts: %+v", got)
	}
	l1a := gitx.StackLoopFinalBranch(1, 0, "first-review", "fix: add first layer")
	l1b := gitx.StackLoopFinalBranch(1, 1, "second-review", "fix: add second layer")
	l2a := gitx.StackLoopFinalBranch(2, 0, "first-review", "fix: add first layer")
	l2b := gitx.StackLoopFinalBranch(2, 1, "second-review", "fix: add second layer")
	if got := gitOut(t, repo, "rev-parse", l2a+"^"); got != gitOut(t, repo, "rev-parse", "refs/heads/"+l1b) {
		t.Fatalf("loop 2 first parent = %s, want loop 1 last", got)
	}
	if got := gitOut(t, repo, "rev-parse", l2b+"^"); got != gitOut(t, repo, "rev-parse", "refs/heads/"+l2a) {
		t.Fatalf("loop 2 second parent = %s, want loop 2 first", got)
	}
	if got := gitOut(t, repo, "diff", "--name-only", "refs/heads/"+l1b+"..refs/heads/"+l2a); got != "first-again.txt" {
		t.Fatalf("loop 2 first incremental diff = %q", got)
	}
	if got := gitOut(t, repo, "diff", "--name-only", "refs/heads/"+l2a+"..refs/heads/"+l2b); got != "second-again.txt" {
		t.Fatalf("loop 2 second incremental diff = %q", got)
	}
	state, _ := os.ReadFile(statePath)
	wantState := l1a + "|main|https://github.com/owner/repo/pull/1|owner\n" +
		l1b + "|" + l1a + "|https://github.com/owner/repo/pull/2|owner\n" +
		l2a + "|" + l1b + "|https://github.com/owner/repo/pull/3|owner\n" +
		l2b + "|" + l2a + "|https://github.com/owner/repo/pull/4|owner\n"
	if string(state) != wantState {
		t.Fatalf("PR stack:\n%s\nwant:\n%s", state, wantState)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Fatalf("stack worktree survived:\n%s", list)
	}
}

func TestStackBodyDeduplicatesNFCAndNFDNotes(t *testing.T) {
	repo, _ := stackRepo(t)
	gitOut(t, repo, "checkout", "-b", "feature")
	f := filepath.Join(repo, "test.txt")
	if err := os.WriteFile(f, []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "test.txt")
	gitOut(t, repo, "commit", "-m", "update test")

	r := &Runner{repo: gitx.Open(repo)}
	nfcNote := "résumé update"
	nfdNote := norm.NFD.String(nfcNote)
	if nfcNote == nfdNote {
		t.Fatal("fixture not decomposed")
	}
	notes := []agent.FileNote{
		{Path: "test.txt", Note: nfcNote},
		{Path: "test.txt", Note: nfdNote},
	}
	body := r.stackBody(context.Background(), "test-review", "title", repo, "main", "feature", "main", 1, notes)
	if body.Overview != nfcNote+"." {
		t.Fatalf("Overview = %q, want %q", body.Overview, nfcNote+".")
	}
}

// A name on ext4 and APFS may hold a byte that is not valid UTF-8, and the
// two sides of the match spell it differently: git reports the raw byte while
// the agent's note arrives already repaired to U+FFFD by the parser that read
// it. The overview is built only from notes whose path the commit touched, so
// without the repair the note is dropped as if it had described a file the
// commit never touched.
func TestStackBodyMatchesANoteAgainstARawNonUTF8FileName(t *testing.T) {
	repo, _ := stackRepo(t)
	gitOut(t, repo, "checkout", "-b", "feature")
	raw := "bad\xff.txt"
	f := filepath.Join(repo, raw)
	if err := os.WriteFile(f, []byte("changed\n"), 0o644); err != nil {
		if errors.Is(err, syscall.EILSEQ) {
			t.Skipf("filesystem rejects non-UTF-8 file names: %v", err)
		}
		t.Fatalf("writing a file whose name holds a raw byte: %v", err)
	}
	gitOut(t, repo, "add", raw)
	gitOut(t, repo, "commit", "-m", "update the odd file")

	// The parser that read the agent's line hands on the repaired spelling.
	repaired := "bad�.txt"
	if got := normalize.Repair(raw); got != repaired {
		t.Fatalf("fixture is not the spelling a note arrives in: Repair(%q) = %q, want %q", raw, got, repaired)
	}
	if noteKey(raw) != noteKey(repaired) {
		t.Fatalf("noteKey(%q) = %q and noteKey(%q) = %q, want the same key", raw, noteKey(raw), repaired, noteKey(repaired))
	}

	r := &Runner{repo: gitx.Open(repo)}
	notes := []agent.FileNote{{Path: repaired, Note: "the odd name"}}
	body := r.stackBody(context.Background(), "test-review", "title", repo, "main", "feature", "main", 1, notes)
	if body.Overview != "the odd name." {
		t.Fatalf("Overview = %q, want the note for the file the commit touched", body.Overview)
	}
}

// A budget ends a stacked pass the way it ends the other modes: the queue is
// dropped, the loop is closed, and a checkout whose layers are all published
// is removed.
func TestTokenBudgetFinishesTheStackedPass(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"a-review", "b-review", "c-review"}, `
echo layer > layer.txt
echo "Total tokens: 1000"
echo 'SUBJECT: fix: add a layer'
echo 'RESULT: changed=1'`)
	cfg.TokenBudget, cfg.MaxLoops = 500, 0
	r, events := runRecorded(t, cfg)
	if n := countKind(events, EvPullRequest); n != 1 {
		t.Fatalf("published %d layers, want 1", n)
	}
	if n := countKind(events, EvLoopEnd); n != 1 {
		t.Errorf("loop_end events = %d, want 1", n)
	}
	if queue := r.pendingQueue(); len(queue) != 0 {
		t.Errorf("queue left behind: %v", queue)
	}
	if list := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Errorf("stack worktree survived:\n%s", list)
	}
}
