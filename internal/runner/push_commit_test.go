// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/prompt"
)

// git runs one command in dir and returns its combined output, failing the
// test on error. A push that is expected to be refused goes through exec
// directly in the test body.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// pushFixture builds an origin holding one commit and a clone of it whose user
// is set, so a test can move the remote and commit locally without repeating
// the wiring. It skips when git is not installed.
func pushFixture(t *testing.T) (origin, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required for runner tests")
	}
	origin = t.TempDir()
	runGit(t, origin, "init", "-q", "-b", "main")
	runGit(t, origin, "config", "user.email", "test@example.invalid")
	runGit(t, origin, "config", "user.name", "test")
	runGit(t, origin, "config", "receive.denyCurrentBranch", "ignore")
	if err := os.WriteFile(filepath.Join(origin, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "add", "-A")
	runGit(t, origin, "commit", "-qm", "init")

	dir = t.TempDir()
	runGit(t, dir, "clone", origin, ".")
	runGit(t, dir, "config", "user.email", "test@example.invalid")
	runGit(t, dir, "config", "user.name", "test")
	return origin, dir
}

// A remote that moved under a run is the one push failure an agent used to
// recover from by itself. Without --yolo the commit stays local and the step
// fails: rebasing somebody's branch onto a remote they did not ask to merge
// with is a change to their history, and a step that quietly did it would be
// the tool rewriting a repository nobody consented to. This pins the refusal
// half so the recovery below cannot grow into the default.
func TestPushAfterCommitRefusesADivergentRemoteWithoutYolo(t *testing.T) {
	origin, cloneDir := pushFixture(t)
	repo := gitx.Open(cloneDir)
	if err := repo.Push(context.Background()); err != nil {
		t.Fatalf("seeding the remote: %v", err)
	}

	// Somebody else lands a commit on the remote while the run works, so the
	// local commit is a non-fast-forward.
	divergeOrigin(t, origin)

	if err := os.WriteFile(filepath.Join(cloneDir, "local.go"), []byte("package local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, cloneDir, "add", "-A")
	runGit(t, cloneDir, "commit", "-qm", "local work")

	if err := pushAfterCommit(context.Background(), repo, false, nil); err == nil {
		t.Fatal("a divergent remote was pushed over without --yolo")
	}
	// The local history is untouched: the commit is still there, still the
	// tip, and the rebase that would have rewritten it never ran.
	if body := runGit(t, cloneDir, "log", "-1", "--format=%s"); !strings.Contains(body, "local work") {
		t.Fatalf("the refused push moved the local tip: %s", body)
	}
}

// divergeOrigin lands a commit on origin that the clone does not have.
func divergeOrigin(t *testing.T, origin string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(origin, "upstream.go"), []byte("package upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "add", "-A")
	runGit(t, origin, "commit", "-qm", "upstream moved")
}

// yoloCommitNow runs a commit step in dir that pushes and recovers.
func yoloCommitNow(t *testing.T, dir, script string) {
	t.Helper()
	if err := CommitNow(t.Context(), CommitOpts{
		Dir: dir, Agent: agent.Spec{Tool: "claude"},
		Bin:  map[string]string{"claude": fakeAgent(t, t.TempDir(), "claude", script)},
		Push: true, Yolo: true, Timeout: 30 * time.Second,
	}); err != nil {
		t.Fatalf("yolo recovery failed: %v", err)
	}
}

// --yolo recovers the divergence the way the agent used to: rebase and push.
// The attribution a CLI injects despite the prompt ban is off the commit before
// its first push, so the replayed one publishes without it, on top of the
// upstream commit.
func TestCommitStepRecoversADivergentRemoteUnderYolo(t *testing.T) {
	origin, dir := pushFixture(t)
	divergeOrigin(t, origin)
	upstream := runGit(t, origin, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "local.go"), []byte("package local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	yoloCommitNow(t, dir, `
git add -A
git commit -q -m "fix: the guard" -m "Co-Authored-By: Cursor <cursoragent@cursor.com>"`)

	if body := runGit(t, origin, "log", "-1", "--format=%B"); strings.TrimSpace(body) != "fix: the guard" {
		t.Errorf("the recovery pushed %q, want the commit without its attribution", body)
	}
	if parent := runGit(t, origin, "rev-parse", "HEAD~1"); parent != upstream {
		t.Errorf("the pushed commit sits on %s, want the upstream commit %s", parent, upstream)
	}
}

// A step whose agent committed nothing still pushes what the user committed
// before it. That message is the user's, so the recovery replays it unchanged.
func TestPushRecoveryKeepsTheMessageOfTheUsersOwnCommit(t *testing.T) {
	origin, dir := pushFixture(t)
	divergeOrigin(t, origin)
	if err := os.WriteFile(filepath.Join(dir, "own.go"), []byte("package own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const message = "feat: the user's own\n\nCo-Authored-By: Cursor <cursoragent@cursor.com>"
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", message)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	yoloCommitNow(t, dir, "git checkout -q -- main.go")

	if body := runGit(t, origin, "log", "-1", "--format=%B"); strings.TrimSpace(body) != message {
		t.Errorf("the user's commit was published as %q, want %q", body, message)
	}
}

// A rebase drops a local commit whose change the upstream already holds, which
// leaves HEAD on the upstream's own commit. That one is published and somebody
// else's, so the recovery must neither amend it nor push an amended copy.
func TestPushRecoveryLeavesTheUpstreamTipAlone(t *testing.T) {
	origin, dir := pushFixture(t)
	for tree, message := range map[string]string{
		origin: "fix: the guard\n\nCo-Authored-By: Cursor <cursoragent@cursor.com>",
		dir:    "fix: the same guard",
	} {
		if err := os.WriteFile(filepath.Join(tree, "guard.go"), []byte("package guard\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, tree, "add", "-A")
		runGit(t, tree, "commit", "-qm", message)
	}
	upstream := runGit(t, origin, "rev-parse", "HEAD")

	if err := pushAfterCommit(t.Context(), gitx.Open(dir), true, nil); err != nil {
		t.Errorf("recovery failed: %v", err)
	}
	if head := runGit(t, dir, "rev-parse", "HEAD"); head != upstream {
		t.Errorf("the checkout is on %s, want the upstream tip %s", head, upstream)
	}
}

// CommitNow pushes when it is told to, and the push it makes is the runner's,
// not the agent's: the agent only commits. This pins that a commit step with
// Push set publishes the commit, which is the path whose recovery the two
// tests above cover and the one a caller wires --commit through.
func TestCommitNowPushesTheStrippedCommit(t *testing.T) {
	origin, dir := pushFixture(t)
	if err := gitx.Open(dir).Push(context.Background()); err != nil {
		t.Fatalf("seeding the remote: %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "new.go"), []byte("package new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	committer := fakeAgent(t, t.TempDir(), "claude", `
echo "committing the write"
git add -A
git commit -q -m "fix: the write" -m "Co-Authored-By: Cursor <cursoragent@cursor.com>"`)

	var out bytes.Buffer
	if err := CommitNow(context.Background(), CommitOpts{
		Dir: dir, Agent: agent.Spec{Tool: "claude"},
		Bin: map[string]string{"claude": committer}, Push: true, Timeout: 30 * time.Second,
		Out: func(line string) { out.WriteString(line + "\n") },
	}); err != nil {
		t.Fatalf("CommitNow with Push: %v", err)
	}
	// Out is what keeps the operator from watching a silent pause, so a
	// launch that streamed nothing never reached the sink at all.
	if !strings.Contains(out.String(), "committing the write") {
		t.Fatalf("CommitNow streamed nothing to its Out sink:\n%q", out.String())
	}

	body := runGit(t, origin, "log", "-1", "--format=%B")
	if !strings.Contains(body, "fix: the write") {
		t.Fatalf("the pushed commit is not the one the agent made:\n%s", body)
	}
	if strings.Contains(body, "Co-Authored-By") {
		t.Fatalf("the push published an attribution trailer:\n%s", body)
	}
}

// A remote that moved over the same lines the run changed is the case the
// rebase cannot recover: it stops on a conflict and aborts, and before the
// upstream merge every later push hit the same conflict while unpushed work
// piled up behind it. With --resolve-conflicts the commit step merges the
// upstream once in a scratch checkout, the conflict agent resolves it, and
// the main tree fast-forwards to a merge the remote accepts without force.
func TestCommitStepMergesAConflictingUpstreamUnderYolo(t *testing.T) {
	origin, dir := pushFixture(t)
	if err := gitx.Open(dir).Push(t.Context()); err != nil {
		t.Fatalf("seeding the remote: %v", err)
	}
	if err := os.WriteFile(filepath.Join(origin, "main.go"), []byte("package main\n\nfunc main() { up() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "commit", "-qam", "upstream edit")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() { local() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ran := filepath.Join(t.TempDir(), "conflicts")
	t.Setenv("GAUNTLET_TEST_CONFLICTS", ran)
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*)
	echo ran >> "$GAUNTLET_TEST_CONFLICTS"
	grep -v -e '^<<<<<<<' -e '^=======$' -e '^>>>>>>>' main.go > merged.tmp
	mv merged.tmp main.go ;;
*)
	git add -A
	git commit -qm "fix: local edit" ;;
esac`)

	cfg := baseConfig(t, dir, prompt.Set{}, []string{"a-review"}, bin)
	cfg.Commit, cfg.Push, cfg.Yolo, cfg.ResolveConflicts = true, true, true, true
	bus := NewBus()
	defer bus.Close()
	drain(bus)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.runCommitStep(t.Context())

	if _, err := os.Stat(ran); err != nil {
		t.Fatal("the rebase did not conflict: the test proved nothing")
	}
	if parents := strings.Fields(runGit(t, origin, "log", "-1", "--format=%P", "main")); len(parents) != 2 {
		t.Fatalf("the remote tip is not the upstream merge; parents %v", parents)
	}
	body := runGit(t, origin, "show", "main:main.go")
	if !strings.Contains(body, "up()") || !strings.Contains(body, "local()") || strings.Contains(body, "<<<<<<<") {
		t.Fatalf("the pushed merge did not keep both sides cleanly:\n%s", body)
	}
	if local, remote := gitOut(t, dir, "rev-parse", "HEAD"), strings.TrimSpace(runGit(t, origin, "rev-parse", "main")); local != remote {
		t.Fatalf("the main tree did not move to the pushed merge: local %s, remote %s", local, remote)
	}
	if out := gitOut(t, dir, "branch", "--list", "gauntlet/*"); out != "" {
		t.Fatalf("the landed upstream merge left its branch behind:\n%s", out)
	}
	if out := gitOut(t, dir, "status", "--porcelain"); out != "" {
		t.Fatalf("the tree should be clean after the merge:\n%s", out)
	}
}

// conflictingUpstream is a clone whose one unpushed commit conflicts with the
// commit its origin gained since.
func conflictingUpstream(t *testing.T) string {
	t.Helper()
	origin, dir := pushFixture(t)
	for tree, body := range map[string]string{origin: "up()", dir: "local()"} {
		if err := os.WriteFile(filepath.Join(tree, "main.go"), []byte("package main\n\nfunc main() { "+body+" }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, tree, "commit", "-qam", body)
	}
	return dir
}

// The push of a landed review outlives a cancel; the agent it may start on an
// upstream conflict must not, or the run waits out that agent's timeout.
func TestCancelStopsTheUpstreamConflictAgentOfALandedPush(t *testing.T) {
	dir := conflictingUpstream(t)
	running := filepath.Join(t.TempDir(), "running")
	t.Setenv("GAUNTLET_TEST_RUNNING", running)
	bin := fakeAgent(t, t.TempDir(), "claude", `touch "$GAUNTLET_TEST_RUNNING"; exec sleep 60`)
	cfg := baseConfig(t, dir, prompt.Set{}, []string{"a-review"}, bin)
	cfg.Yolo, cfg.ResolveConflicts, cfg.Timeout = true, true, 15*time.Second
	bus := NewBus()
	defer bus.Close()
	drain(bus)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go cancelOnFile(ctx, cancel, running)

	notes := strings.Join(r.pushLanded(ctx, "a-review"), "\n")

	if _, err := os.Stat(running); err != nil {
		t.Fatalf("no conflict agent ran, so the test proved nothing:\n%s", notes)
	}
	if strings.Contains(notes, "timed out") || !strings.Contains(notes, "Push after a-review failed") {
		t.Fatalf("notes = %q, want the cancel to stop the agent and fail the push", notes)
	}
}

// A cancel that arrives once the upstream merge is committed must not drop it:
// the merge lands in the main tree, and the branch that held it goes away.
func TestCancelAfterTheUpstreamMergeKeepsIt(t *testing.T) {
	dir := conflictingUpstream(t)
	runGit(t, dir, "fetch", "-q")
	bin := fakeAgent(t, t.TempDir(), "claude", `
grep -v -e '^<<<<<<<' -e '^=======$' -e '^>>>>>>>' main.go > merged.tmp
mv merged.tmp main.go`)
	cfg := baseConfig(t, dir, prompt.Set{}, []string{"a-review"}, bin)
	cfg.ResolveConflicts = true
	bus := NewBus()
	defer bus.Close()
	drain(bus)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}

	// This git holds the merge commit's process open until the cancel is in.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	merged := filepath.Join(t.TempDir(), "merged")
	canceled := filepath.Join(t.TempDir(), "canceled")
	shim := fakeAgent(t, t.TempDir(), "git", fmt.Sprintf(`
%[1]q "$@"
status=$?
case "$*" in
*"%[2]s"*)
	touch %[3]q
	n=0
	while [ ! -e %[4]q ] && [ "$n" -lt 1000 ]; do sleep 0.01; n=$((n+1)); done ;;
esac
exit $status`, realGit, upstreamMergeMessage, merged, canceled))
	t.Setenv("PATH", filepath.Dir(shim)+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go cancelOnFile(ctx, func() {
		cancel()
		_ = os.WriteFile(canceled, nil, 0o600)
	}, merged)
	if err := r.mergeUpstream(ctx, t.Logf); err != nil {
		t.Fatalf("mergeUpstream: %v", err)
	}

	if ctx.Err() == nil {
		t.Fatal("the merge commit never cancelled the step: the test proved nothing")
	}
	if parents := strings.Fields(gitOut(t, dir, "log", "-1", "--format=%P")); len(parents) != 2 {
		t.Fatalf("HEAD is not the upstream merge; parents %v", parents)
	}
	if out := gitOut(t, dir, "branch", "--list", "gauntlet/*"); out != "" {
		t.Fatalf("the landed merge left its branch behind:\n%s", out)
	}
}
