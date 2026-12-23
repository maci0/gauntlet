// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
)

func TestSandboxConfinesAgentAndChildren(t *testing.T) {
	base := t.TempDir()
	// Make's scratch directory is outside /tmp. Give the sandbox a narrower
	// TMPDIR so the sibling below really is outside every writable root.
	if strings.HasPrefix(base, "/tmp/") || strings.HasPrefix(base, "/private/tmp/") {
		t.Fatal("sandbox test needs make's disk-backed scratch directory outside /tmp: a skipped gate reads as a passed confinement check")
	}
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	extra := filepath.Join(base, "extra")
	for _, dir := range []string{work, outside, extra} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMPDIR", work)
	home := filepath.Join(base, "home")
	for _, name := range []string{".codex", ".claude"} {
		if err := os.MkdirAll(filepath.Join(home, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	for _, name := range []string{"truncate", "delete", "rename"} {
		if err := os.WriteFile(filepath.Join(outside, name), []byte("unchanged"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(work, "escape")); err != nil {
		t.Fatal(err)
	}
	script := `set -eu
printf allowed > inside
cat "$1/truncate" > read-copy
sh -c 'printf denied > "$1/new"' sh "$1" && exit 10
sh -c 'printf denied > "$1/truncate"' sh "$1" && exit 11
rm "$1/delete" && exit 12
mv "$1/rename" moved && exit 13
printf denied > escape/new && exit 14
printf granted > "$2/granted"
printf state > "$HOME/.codex/state"
printf denied > "$HOME/.claude/state" && exit 15
printf denied > "$HOME/global" && exit 16
printf finished
`
	bin := fakeAgent(t, work, "agent", script)
	var out strings.Builder
	res := runProc(context.Background(), procOpts{
		Argv: []string{"./" + filepath.Base(bin), outside, extra}, Dir: work, Timeout: 30 * time.Second,
		Tool: "codex", SandboxWrite: []string{extra}, Raw: true,
		Sink: func(l normalize.Line) { out.WriteString(l.Text) },
	})
	if res.Err != nil || res.ExitCode != 0 || !strings.Contains(out.String(), "finished") {
		t.Fatalf("sandbox launch: %+v\n%s", res, out.String())
	}
	for _, name := range []string{"truncate", "delete", "rename"} {
		got, err := os.ReadFile(filepath.Join(outside, name))
		if err != nil || string(got) != "unchanged" {
			t.Fatalf("outside %s changed: %q, %v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
		t.Fatalf("outside creation: %v", err)
	}
	for path, want := range map[string]string{filepath.Join(work, "inside"): "allowed", filepath.Join(work, "read-copy"): "unchanged", filepath.Join(extra, "granted"): "granted", filepath.Join(home, ".codex", "state"): "state"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("allowed %s: %q, %v", path, got, err)
		}
	}
	// Disabling confinement is explicit; it is independent of --yolo.
	res = runProc(context.Background(), procOpts{Argv: []string{"sh", "-c", `printf opted-out > "$1/new"`, "sh", outside}, Dir: work, NoSandbox: true})
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("opt-out: %+v", res)
	}
	// The scheduler itself was never restricted by the child's policy.
	if err := os.WriteFile(filepath.Join(outside, "parent"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxRejectsInvalidRootBeforeStartingAgent(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	for _, root := range []string{filepath.Join(dir, "missing"), filepath.Join(dir, "file")} {
		if filepath.Base(root) == "file" {
			if err := os.WriteFile(root, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		res := runProc(context.Background(), procOpts{Argv: []string{"sh", "-c", `touch "$1"`, "sh", marker}, Dir: dir, SandboxWrite: []string{root}})
		if res.Err == nil {
			t.Fatalf("invalid root %s launched agent: %+v", root, res)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("agent started: %v", err)
	}
}

func TestSeatbeltProfileEscapesPaths(t *testing.T) {
	profile, err := seatbeltProfile([]string{`/root/"quoted\path`})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(profile, `(subpath "/root/\"quoted\\path")`) || !strings.Contains(profile, "(deny file-write*)") {
		t.Fatalf("unsafe profile: %s", profile)
	}
	if _, err := seatbeltProfile([]string{"/root/\n(allow default)"}); err == nil {
		t.Fatal("control character accepted")
	}
}

// TestOpenCodeACPThoughtOnlyWithTotalKeepsTotal pins the unit choice in the
// ACP final-usage accounting: with no outputTokens but a totalTokens,
// reasoning tokens must not be synthesized into Output, where Reported()
// would prefer them over the provider's own total and bill 7 instead of 147.
func TestOpenCodeACPThoughtOnlyWithTotalKeepsTotal(t *testing.T) {
	bin := fakeAgent(t, t.TempDir(), "opencode", `
read -r init
printf '%s\n' '{"id":1,"result":{"protocolVersion":1}}'
read -r session
printf '%s\n' '{"id":2,"result":{"sessionId":"s"}}'
read -r prompt
printf '%s\n' '{"id":5,"result":{"stopReason":"end_turn","usage":{"thoughtTokens":7,"totalTokens":147}}}'
`)
	prompt := "review"
	r := runProc(context.Background(), procOpts{Tool: "opencode", Argv: []string{bin}, Dir: t.TempDir(), NoSandbox: true, ACPPrompt: &prompt, Timeout: 5 * time.Second})
	if r.StreamErr != nil || r.Usage.Output != -1 || r.Usage.Total != 147 || r.Usage.Reported() != 147 {
		t.Fatalf("thought-only usage with total = %+v (reported %d), stream error %v; want the provider total", r.Usage, r.Usage.Reported(), r.StreamErr)
	}
}

func TestSandboxCommitInLinkedWorktree(t *testing.T) {
	dir := testRepo(t)
	repo := &gitx.Repo{Dir: dir}
	ctx := context.Background()
	wt, err := repo.AddWorktree(ctx, "sandbox", "test", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Remove(ctx)
	t.Setenv("TMPDIR", wt.Dir)
	res := runProc(ctx, procOpts{Argv: []string{"sh", "-c", "printf changed > main.go && git add main.go && git -c commit.gpgsign=false commit -qm changed"}, Dir: wt.Dir, Timeout: 30 * time.Second})
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("linked worktree commit: %+v", res)
	}
}

// TestPutBackHandsEveryJobOnce pins the runLane put-back: an item taken,
// then returned when the finish flag tripped between the take and the
// run, must be in the queue exactly once (at the head of its lane's
// share), in running not at all, and still takeable in its scheduled
// slot. The concurrent drains take and settle directly and never reach
// this path, so a put-back that left the item in running as well, or
// queued it behind its lane's later items, passed them while Unfinished
// counted the job twice or handed a successor a reordered batch.
func TestPutBackHandsEveryJobOnce(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review", "ae-review", "af-review", "ag-review"}
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.cfg = Config{Jobs: 2, Reviews: reviews, MaxLoops: 1}

	// Open loop 1 through a real take, as runLane does.
	first, ok := r.nextFor(context.Background(), 0)
	if !ok {
		t.Fatal("lane 0 took nothing from an opened loop")
	}
	r.pendingMu.Lock()
	queuedBefore := append([]laneItem(nil), r.roll.queue...)
	r.pendingMu.Unlock()
	lane0Before := make([]laneItem, 0)
	for _, q := range queuedBefore {
		if q.lane == 0 {
			lane0Before = append(lane0Before, q)
		}
	}
	if len(lane0Before) == 0 {
		t.Fatal("no lane-0 item queued behind the taken one; the head-of-share order is untestable")
	}

	r.putBack(first)

	r.pendingMu.Lock()
	queued := append([]laneItem(nil), r.roll.queue...)
	running := append([]laneItem(nil), r.roll.running...)
	r.pendingMu.Unlock()
	if slices.Contains(running, first) {
		t.Fatalf("put-back job %+v is still in running", first)
	}
	if n := 0; func() int {
		for _, q := range queued {
			if q == first {
				n++
			}
		}
		return n
	}() != 1 {
		t.Fatalf("put-back job %+v is not in the queue exactly once: %v", first, queued)
	}
	lane0After := make([]laneItem, 0)
	for _, q := range queued {
		if q.lane == 0 {
			lane0After = append(lane0After, q)
		}
	}
	wantLane0 := append([]laneItem{first}, lane0Before...)
	if !slices.Equal(lane0After, wantLane0) {
		t.Fatalf("lane 0 queued after put-back = %v, want taken item first then %v", lane0After, lane0Before)
	}
	// Cross-lane order untouched: lane 1's items keep queue order.
	var lane1Before, lane1After []laneItem
	for _, q := range queuedBefore {
		if q.lane == 1 {
			lane1Before = append(lane1Before, q)
		}
	}
	for _, q := range queued {
		if q.lane == 1 {
			lane1After = append(lane1After, q)
		}
	}
	if !slices.Equal(lane1After, lane1Before) {
		t.Fatalf("lane 1 order moved: %v, want %v", lane1After, lane1Before)
	}

	// Takeable where scheduled: lane 0's next take is the put-back item.
	again, ok := r.nextFor(context.Background(), 0)
	if !ok {
		t.Fatal("lane 0 took nothing after the put-back")
	}
	if again != first {
		t.Fatalf("lane 0 retook %+v, want the put-back %+v", again, first)
	}
	// Settle it, then drain lane 0 fully: every lane-0 job once.
	r.settle(again, Result{Review: again.review, Status: StatusOK})
	settled := map[laneItem]int{again: 1}
	for {
		q, ok := r.nextFor(context.Background(), 0)
		if !ok {
			break
		}
		settled[q]++
		r.settle(q, Result{Review: q.review, Status: StatusOK})
	}
	for _, want := range wantLane0 {
		if n := settled[want]; n != 1 {
			t.Fatalf("job %+v handed out %d times after put-back, want once", want, n)
		}
	}
	if len(r.unfinished()) != len(lane1Before) {
		t.Fatalf("Unfinished = %v, want lane 1's %d queued jobs only", r.unfinished(), len(lane1Before))
	}
}

// TestSplitScopeOutOfRangePartIsEmptyNotAnotherCopysScope pins the guard
// at splitScope's head: a part outside 1..parts has no scope of its own,
// so it reads empty (the caller skips it unscoped) rather than indexing
// another copy's shard and overlapping its work. The in-range parts are
// pinned against the one-thread cut beside it. A wt that cannot be
// listed proves the guard runs before any listing: an out-of-range part
// must not even try to cut.
func TestSplitScopeOutOfRangePartIsEmptyNotAnotherCopysScope(t *testing.T) {
	repo := testRepo(t)
	for _, d := range []string{"qalpha", "qbravo"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"f0.go", "f1.go"} {
			if err := os.WriteFile(filepath.Join(repo, d, name), []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "tree")
	bad := &gitx.Worktree{Dir: filepath.Join(repo, "no-such-dir")}
	for _, q := range []laneItem{
		{review: "sec-review", loop: 1, part: 0, parts: 3},
		{review: "sec-review", loop: 1, part: -1, parts: 3},
		{review: "sec-review", loop: 1, part: 4, parts: 3},
		{review: "sec-review", loop: 1, part: 1, parts: 0},
		{review: "sec-review", loop: 1, part: 1, parts: -2},
	} {
		scope, err := (&Runner{bus: NewBus(), st: &Stats{}}).splitScope(t.Context(), bad, q, 0)
		if err != nil || scope != nil {
			t.Errorf("part %d/%d: scope %v, err %v, want empty scope and no listing attempt", q.part, q.parts, scope, err)
		}
	}
	// In range, each part's scope is exactly the one-thread cut's shard
	// for that part, byte for byte: a band starting one part late would
	// hand part 1 another copy's files and this comparison catches it.
	var listing []string
	for line := range strings.SplitSeq(gitOut(t, repo, "ls-files"), "\n") {
		if line != "" {
			listing = append(listing, line)
		}
	}
	want, _ := splitShards(listing, 2)
	wt := &gitx.Worktree{Dir: repo}
	r := &Runner{bus: NewBus(), st: &Stats{}}
	for part := 1; part <= 2; part++ {
		got, err := r.splitScope(t.Context(), wt, laneItem{review: "sec-review", loop: 1, part: part, parts: 2}, 0)
		if err != nil {
			t.Fatalf("part %d: %v", part, err)
		}
		if !slices.Equal(got, want[part-1]) {
			t.Errorf("part %d scope %v, want one-thread shard %v", part, got, want[part-1])
		}
	}
	// A part past a cut made for fewer copies (the tail-empty case) also
	// reads empty, even though it is within its own 1..parts.
	r2 := &Runner{bus: NewBus(), st: &Stats{}, splits: map[splitKey]*splitCut{
		{"sec-review", 1}: landedCut([]string{"a.go"}, []string{"b.go"}),
	}}
	scope, err := r2.splitScope(t.Context(), wt, laneItem{review: "sec-review", loop: 1, part: 3, parts: 3}, 0)
	if err != nil || scope != nil {
		t.Errorf("part past the cut: scope %v, err %v, want empty", scope, err)
	}
}

// A loop line total holds at the parser bound rather than wrapping negative:
// gitx.parseCount admits up to 1<<40 lines per review, so two such reviews
// in one loop saturate like Stats.fold totals instead of publishing a
// negative count on the loop-end event.
func TestSettleLineTotalsSaturate(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	q := laneItem{review: "a-review", loop: 1}
	other := laneItem{review: "b-review", loop: 1, idx: 1}
	// Both items are running, as nextFor leaves them: settle retires the
	// running entry, so a repeat settle of one item folds nothing.
	r.roll = &rolling{
		running: []laneItem{q, other},
		open:    map[int]*openLoop{1: {left: 2}},
		wake:    make(chan struct{}),
	}
	res := Result{Review: "a-review", Status: StatusOK, HaveLines: true, Ins: 1 << 40, Del: 1 << 40}
	r.settle(q, res)
	r.settle(other, res)
	ol := r.roll.open[1]
	want := plausibleTotalValue
	if ol.ins != want || ol.del != want {
		t.Fatalf("loop line totals = %d/%d, want saturated %d/%d", ol.ins, ol.del, want, want)
	}
}
