// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// TestWebPage runs the page's script as the server sends it, against the
// server's own answers and event frames. node stands in for the browser, and
// the checks are in testdata/page_test.cjs.
func TestWebPage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node runs the page's script: %v", err)
	}
	freshWebRun(t)
	base, token, srv := startWebTestServer(t, t.TempDir())
	now := time.Now()
	srv.now = func() time.Time { return now }

	page := make(chan []byte, webEventBuffer)
	webRun.mu.Lock()
	webRun.subs[page] = struct{}{}
	webRun.mu.Unlock()
	frames := map[string][]string{}
	step := func(name string, do func()) {
		do()
		for range len(page) {
			frames[name] = append(frames[name], string(bytes.TrimSpace(bytes.TrimPrefix(<-page, []byte("data: ")))))
		}
	}
	events := func(evs ...runner.Event) func() {
		return func() {
			for _, ev := range evs {
				srv.onRunEvent(ev)
			}
		}
	}
	onLane := func(kind runner.Kind, lane int) runner.Event {
		return runner.Event{Kind: kind, Dir: "/repo", Review: "doc-review", Agent: "claude", Lane: lane, Attempt: 1}
	}
	firstEnd, lastEnd := onLane(runner.EvReviewEnd, 1), onLane(runner.EvReviewEnd, 2)
	firstEnd.Status, firstEnd.Tokens = runner.StatusOK, 10
	lastEnd.Status = runner.StatusFail
	usage, moreUsage := onLane(runner.EvUsage, 2), onLane(runner.EvUsage, 2)
	usage.Tokens, moreUsage.Tokens = 1000, 2000

	onAgent := func(ev runner.Event, agent string, attempt int) runner.Event {
		ev.Agent, ev.Attempt = agent, attempt
		return ev
	}

	step("connect", webRun.publishMeta)
	step("start", func() {
		webRun.start([]string{"--append", "don't stop", "--once"}, runner.NewPauseGate(), now)
		setWebRunControls(func() {}, func() {}, "run-1")
		events(
			runner.Event{Kind: runner.EvRunStart, Dir: "/repo", Total: 3, Agents: []string{"claude", "codex"}},
			runner.Event{Kind: runner.EvLoopStart, Loop: 1},
			onLane(runner.EvReviewStart, 1), onLane(runner.EvReviewStart, 2),
		)()
	})
	now = now.Add(5 * time.Minute)
	step("first ends", events(firstEnd))
	late := func() {
		webRun.mu.Lock()
		defer webRun.mu.Unlock()
		webRun.send(webRun.stateEvent(now), false)
		webRun.send(webRun.metaEvent(), false)
	}
	step("open late", late)
	step("finishing", func() {
		webRun.finishing = true
		webRun.publishMeta()
		webRun.finishing = false
	})
	webRun.stopping = true
	step("stopping", webRun.publishMeta)
	step("open late, stopping", late)
	webRun.stopping = false
	step("narration", events(
		runner.Event{Kind: runner.EvLog, Dir: "/repo", Lane: 1, Text: "Running doc-review with claude"},
		runner.Event{Kind: runner.EvLog, Dir: "/repo", Lane: 1, Text: "MERGE CONFLICT: doc-review kept on branch review/doc (a.go)"},
	))
	step("usage", events(usage))
	step("more usage", events(moreUsage))
	step("last ends", events(lastEnd))
	used := onLane(runner.EvUsage, 1)
	used.Tokens = 5
	step("another agent retries", events(onLane(runner.EvReviewStart, 1), used, onAgent(onLane(runner.EvReviewStart, 1), "codex", 2)))
	step("open late, retrying", late)
	step("retry passes", events(onAgent(firstEnd, "codex", 2)))
	step("finish", func() { webRun.finish(1, "", now) })
	step("restart", func() {
		webRun.start([]string{"--once", "--push"}, runner.NewPauseGate(), now)
		setWebRunControls(func() {}, func() {}, "run-2")
	})
	// Also leaves the server the page asks with no run.
	step("restart ends", func() { webRun.finish(0, "", now) })
	step("suggesting", func() {
		webRun.start([]string{"--suggest", "--once"}, runner.NewPauseGate(), now)
		setWebRunControls(func() {}, func() {}, "")
	})
	step("refused", func() { webRun.finish(exitLocked, "/repo is locked by another run", now) })
	step("open late, refused", late)
	step("stopped", func() {
		webRun.start([]string{"--once"}, runner.NewPauseGate(), now)
		cut, queued := onLane(runner.EvReviewEnd, 0), onLane(runner.EvReviewEnd, 0)
		cut.Status, cut.PromptSHA = runner.StatusInterrupted, "ab"
		queued.Status, queued.Review = runner.StatusInterrupted, "sec-review"
		events(
			runner.Event{Kind: runner.EvRunStart, Dir: "/repo", Total: 3, Agents: []string{"claude"}},
			onLane(runner.EvReviewStart, 0), cut, queued, queued,
		)()
		webRun.finish(130, "", now)
	})
	step("open late, stopped", late)
	step("unmerged", func() {
		webRun.start([]string{"--once", "--jobs=2"}, runner.NewPauseGate(), now)
		merge := onLane(runner.EvMerge, 1)
		merge.Status, merge.Branch = runner.StatusConflict, "review/doc"
		events(
			runner.Event{Kind: runner.EvRunStart, Dir: "/repo", Total: 2, Agents: []string{"claude"}},
			onLane(runner.EvReviewStart, 1), firstEnd, onLane(runner.EvReviewStart, 1), firstEnd, merge,
		)()
		webRun.finish(1, "", now)
	})
	step("open late, unmerged", late)
	conflict := runner.Event{Kind: runner.EvStepStart, Dir: "/repo", Text: "conflict", Review: "doc-review", Agent: "codex", Lane: 1}
	commit := runner.Event{Kind: runner.EvStepStart, Dir: "/repo", Text: "commit", Agent: "claude"}
	step("resolving", func() {
		webRun.start([]string{"--once", "--jobs=2"}, runner.NewPauseGate(), now)
		events(
			runner.Event{Kind: runner.EvRunStart, Dir: "/repo", Total: 2, Agents: []string{"claude", "codex"}},
			onLane(runner.EvReviewStart, 1), firstEnd, conflict,
		)()
	})
	now = now.Add(2 * time.Minute)
	step("open late, resolving", late)
	conflict.Kind, conflict.Tokens = runner.EvStepEnd, 6
	step("resolved", events(conflict))
	step("committing", events(commit))
	step("committed", events(runner.Event{Kind: runner.EvCommit, Dir: "/repo", Agent: "claude", Text: "commit", Status: runner.StatusOK}))
	step("open late, committed", func() {
		late()
		webRun.finish(0, "", now)
	})

	dir := t.TempDir()
	script, err := json.Marshal(frames)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"index.html":  webFiles()["index.html"].identity,
		"app.js":      webFiles()["app.js"].identity,
		"theme.js":    webFiles()["theme.js"].identity,
		"frames.json": script,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, filepath.Join("testdata", "page_test.cjs"), dir)
	cmd.Env = append(os.Environ(), "NODE_OPTIONS=", "LC_ALL=en_US.UTF-8", "PAGE_BASE="+base, "PAGE_TOKEN="+token)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the page's checks: %v\n%s", err, out)
	}
}
