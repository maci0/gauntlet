// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"cmp"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

// TestWriteShots writes the renderer's own ANSI output for the README
// screenshots, so the pictures in the README are what the program draws
// rather than a drawing of it. scripts/shots.sh turns them into PNGs; nothing
// runs here unless SHOT_DIR asks for it.
func TestWriteShots(t *testing.T) {
	dir := os.Getenv("SHOT_DIR")
	if dir == "" {
		t.Skip("not a shot run")
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("SHOT_DIR %q is not a directory: a shot run that writes neither frame still passes and the script rasterizes stale frames", dir)
	}
	// The picture should carry the palette the theme actually specifies, not
	// the 16 colors a pipe negotiates down to.
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)

	if err := os.WriteFile(dir+"/dashboard.ansi", []byte(newDashboardShot(t).View()), 0o644); err != nil {
		t.Fatal(err)
	}

	rev := func(n, d string) PickReview { return PickReview{Name: n, Desc: d} }
	p := newPicker(PickConfig{
		Dir: "/home/dev/src/acme/project", Version: "1.20.0",
		Groups: []PickGroup{
			{Name: "quick", Reviews: []PickReview{
				rev("sec-review", "injection, secrets, and unsafe defaults"),
				rev("code-review", "correctness bugs and unclear code"),
				rev("test-review", "coverage of the paths that matter"),
			}},
			{Name: "standard", Reviews: []PickReview{
				rev("arch-review", "boundaries, layering, and coupling"),
				{Name: "doc-review", Desc: "docs that drifted from the code", Project: true},
			}},
			{Name: "security", Reviews: []PickReview{rev("deps-review", "vulnerable and unused dependencies")}},
			{Name: "frontend", Reviews: []PickReview{rev("ux-review", "flows a person has to follow")}},
		},
		Agents:      []string{"claude", "codex:gpt-5", "gemini", "crush", "opencode"},
		FastSuggest: "gauntlet",
		Branch:      "work", Merge: []string{"main"},
		CPUs: 16,
	})
	p.w, p.h, p.ready = 104, 28, true
	p.open[0] = true
	p.selected["sec-review"], p.selected["code-review"] = true, true
	p.agents[0], p.agents[3] = true, true
	p.concurrency().n = 4
	p.optByFlag("--push").on = true
	p.cursor[paneReviews] = 2
	if err := os.WriteFile(dir+"/launcher.ansi", []byte(p.View()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// shotLine is one line of agent output, printed gap after the line before it.
type shotLine struct {
	gap  time.Duration
	kind normalize.Kind
	text string
}

// shotOutput is what each agent prints, from the top again until its review
// ends: a look around, a burst from a command, a thought, an edit.
var shotOutput = map[string][]shotLine{
	"claude": {
		{900 * time.Millisecond, normalize.Thinking, "the loader parses, caches, and retries, so a cache change touches all three"},
		{700 * time.Millisecond, normalize.Tool, "Grep(Loader)"},
		{190 * time.Millisecond, normalize.Plain, "internal/store/loader.go:41: func (l *Loader) Load(key string) (Item, error) {"},
		{20 * time.Millisecond, normalize.Plain, "internal/store/loader.go:88: func (l *Loader) retry(n int) error {"},
		{20 * time.Millisecond, normalize.Plain, "internal/store/cache.go:17: func newLoader(c *Cache) *Loader {"},
		{90 * time.Millisecond, normalize.Plain, "internal/http/server.go:63: loader: store.NewLoader(cache),"},
		{800 * time.Millisecond, normalize.Tool, "Read(internal/store/loader.go)"},
		{600 * time.Millisecond, normalize.Plain, "Load reaches into the cache's map, so the lock is taken in two packages"},
		{700 * time.Millisecond, normalize.Tool, "Edit(internal/store/loader.go)"},
		{210 * time.Millisecond, normalize.DiffDel, "- if item, ok := l.cache.items[key]; ok {"},
		{10 * time.Millisecond, normalize.DiffAdd, "+ if item, ok := l.cache.Get(key); ok {"},
		{400 * time.Millisecond, normalize.Tool, "Bash(go vet ./internal/store)"},
	},
	"codex:gpt-5": {
		{500 * time.Millisecond, normalize.Tool, "exec go test ./internal/store"},
		{700 * time.Millisecond, normalize.Plain, "=== RUN   TestLoaderRetries"},
		{20 * time.Millisecond, normalize.Error, "loader_test.go:58: got 2 attempts, want 3"},
		{10 * time.Millisecond, normalize.Error, "--- FAIL: TestLoaderRetries (0.02s)"},
		{800 * time.Millisecond, normalize.Thinking, "the fake clock stops before the third wait"},
		{600 * time.Millisecond, normalize.Tool, "apply_patch internal/store/loader_test.go"},
		{200 * time.Millisecond, normalize.DiffDel, "- clock.Advance(time.Second)"},
		{10 * time.Millisecond, normalize.DiffAdd, "+ clock.Advance(3 * time.Second)"},
		{500 * time.Millisecond, normalize.Tool, "exec go test ./..."},
		{800 * time.Millisecond, normalize.Plain, "ok  acme/project/cmd/server      0.412s"},
		{130 * time.Millisecond, normalize.Plain, "ok  acme/project/internal/http   0.388s"},
		{60 * time.Millisecond, normalize.Plain, "ok  acme/project/internal/queue  0.107s"},
		{170 * time.Millisecond, normalize.Plain, "ok  acme/project/internal/store  0.214s"},
	},
}

// shotEvents is what a --jobs 2 run sends up to its frame, in order. A worker
// holds one review at a time, and the merge follows the review's end.
func shotEvents(base time.Time, frame time.Duration) []runner.Event {
	events := []runner.Event{{Kind: runner.EvLoopStart, Loop: 1, Time: base}}
	for _, job := range []struct {
		lane          int
		review, agent string
		from, to      time.Duration // to is zero for a review still running at the frame
		ins, del      int
		merge         runner.Status
	}{
		{1, "sec-review", "claude", 0, 232 * time.Second, 34, 12, runner.StatusOK},
		{2, "code-review", "codex:gpt-5", 0, 318 * time.Second, 58, 21, runner.StatusConflict},
		{1, "doc-review", "claude", 235 * time.Second, 400 * time.Second, 19, 27, runner.StatusOK},
		{2, "deps-review", "codex:gpt-5", 324 * time.Second, 482 * time.Second, 6, 41, runner.StatusOK},
		{1, "arch-review", "claude", 404 * time.Second, 0, 0, 0, ""},
		{2, "test-review", "codex:gpt-5", 486 * time.Second, 0, 0, 0, ""},
	} {
		send := func(at time.Duration, ev runner.Event) {
			ev.Loop, ev.Lane, ev.Review, ev.Time = 1, job.lane, job.review, base.Add(at)
			events = append(events, ev)
		}
		end := cmp.Or(job.to, frame)
		send(job.from, runner.Event{Kind: runner.EvReviewStart, Agent: job.agent, Attempt: 1, PromptSHA: "ab"})
		lines := shotOutput[job.agent]
		for at, i := job.from+lines[0].gap, 0; at < end; i++ {
			l := lines[i%len(lines)]
			send(at, runner.Event{Kind: runner.EvOutput, Agent: job.agent, Text: l.text, LineKind: l.kind, Repeat: 1})
			at += lines[(i+1)%len(lines)].gap
		}
		tokens := 0
		for at := job.from + 5*time.Second; at < end; at += 5 * time.Second {
			tokens += 240 + int(at/time.Second)%7*30
			send(at, runner.Event{Kind: runner.EvUsage, Agent: job.agent, Tokens: tokens, Thinking: tokens / 12})
		}
		if job.to == 0 {
			continue
		}
		send(end, runner.Event{Kind: runner.EvReviewEnd, Agent: job.agent, Attempt: 1, PromptSHA: "ab", Status: runner.StatusOK,
			Elapsed: (job.to - job.from).Seconds(), Tokens: tokens, Thinking: tokens / 12, Ins: &job.ins, Del: &job.del})
		merge := runner.Event{Kind: runner.EvMerge, Branch: "review/" + job.review, Status: job.merge}
		if job.merge != runner.StatusOK {
			merge.Agent = job.agent
		}
		send(end+time.Second, merge)
	}
	slices.SortStableFunc(events, func(a, b runner.Event) int { return a.Time.Compare(b.Time) })
	return events
}

// newDashboardShot is the dashboard eleven minutes into a run, fed as a run
// feeds it: each event as it falls due, and every tick between them.
func newDashboardShot(t *testing.T) *model {
	t.Helper()
	cfg := demoConfig()
	cfg.Version = "1.20.0"
	cfg.Dirs = []string{"/home/dev/src/acme/project"}
	cfg.Reviews = []string{"sec-review", "code-review", "doc-review", "perf-review",
		"test-review", "arch-review", "deps-review", "ux-review"}
	agents, err := agent.ParseSpecs(strings.Join(cfg.Agents, ","))
	if err != nil {
		t.Fatal(err)
	}
	const shotFrame = 686800 * time.Millisecond
	frameTime := cfg.Started.Add(shotFrame)
	bus := runner.NewBus()
	bus.SetClock(func() time.Time { return frameTime })
	t.Cleanup(bus.Close)
	dir := t.TempDir()
	set, _, err := prompt.Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := runner.New(t.Context(), runner.Config{
		Dir: dir, Set: set,
		Reviews: cfg.Reviews, Agents: agents, Timeout: cfg.Timeout, Runtime: cfg.Budget,
	}, bus)
	if err != nil {
		t.Fatal(err)
	}
	// Set the worker target without starting any agent or creating worktrees.
	if err := r.Control(runner.ControlCommand{Action: "jobs", Value: strconv.Itoa(cfg.Jobs)}); err != nil {
		t.Fatal(err)
	}
	now := cfg.Started
	cfg.Now = func() time.Time { return now }
	cfg.Controls = controlTestRead(r.Controls)
	cfg.Control = func(_ string, cmd runner.ControlCommand) error { return r.Control(cmd) }
	cfg.OnRerun = func() {}
	m := newModel(cfg)
	m.w, m.h, m.ready = 104, 30, true
	for events := shotEvents(now, shotFrame); !now.After(frameTime); now = now.Add(tickEvery) {
		for len(events) > 0 && !events[0].Time.After(now) {
			m.Update(eventMsg(events[0]))
			events = events[1:]
		}
		m.Update(tickMsg(now))
	}
	// The first tick asked for the controls; this is the answer.
	m.Update(controlSnapshotMsg{m.controlDir(), cfg.Controls(m.controlDir()), m.controls.revision})
	return m
}

// TestDashboardShotShowsARunAtWork holds the README picture to a run that could
// be: whatever the grid says is running is on an agent's row, with a clock, and
// the chart and the rates have something measured to show.
func TestDashboardShotShowsARunAtWork(t *testing.T) {
	m := newDashboardShot(t)
	view := stripANSI(m.View())
	for name, r := range m.reviews {
		if on := m.runningOn(name); (r.status == statusRunning) != (on != "") || on != "" && on != r.agentLbl {
			t.Errorf("the grid says %s is %s on %q, the agents panel has it on %q", name, r.status, r.agentLbl, on)
		}
	}
	for _, want := range []string{`claude +arch +▰+▱+ 4m42s .*\d/s`, `codex:gpt-5 +test +▰+▱+ 3m20s .*\d/s`,
		`pass 3 +fail 0 +timeout 0 +conflict 1`, `◆ [1-9]`} {
		if !regexp.MustCompile(want).MatchString(view) {
			t.Errorf("the dashboard shot does not show %s", want)
		}
	}
	if lit := m.activity[len(m.activity)-100:]; slices.Max(lit) <= 0 {
		t.Error("the activity chart is empty")
	}
	if t.Failed() {
		t.Log("\n" + view)
	}
}

func TestDashboardShotLiveControls(t *testing.T) {
	m := newDashboardShot(t)
	if footer := lastLine(stripANSI(m.View())); !strings.Contains(footer, "c:controls") {
		t.Fatalf("dashboard footer omits live controls: %q", footer)
	}

	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "/")
	controlPress(m, "perf-review")
	controlPress(m, "enter")
	if view := stripANSI(m.View()); !strings.Contains(view, "[1 Reviews]") ||
		!strings.Contains(view, "> perf-review  enabled") {
		t.Fatalf("controls did not render the matching review from the runner snapshot:\n%s", view)
	}
	controlMenu(t, m, "review-pause")
	controlApply(t, m, controlPress(m, "enter"))
	if view := stripANSI(m.View()); !strings.Contains(view, "> perf-review  paused") {
		t.Fatalf("controls did not render the updated runner snapshot:\n%s", view)
	}
}
