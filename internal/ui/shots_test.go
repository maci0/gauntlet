// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/maci0/gauntlet/internal/agent"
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

func newDashboardShot(t *testing.T) *model {
	t.Helper()
	cfg := demoConfig()
	cfg.Version = "1.20.0"
	cfg.Dirs = []string{"/home/dev/src/acme/project"}
	cfg.Reviews = []string{"sec-review", "code-review", "doc-review", "perf-review",
		"test-review", "arch-review", "deps-review", "ux-review"}
	base := cfg.Started
	ins, del := 34, 12
	events := append(demoEvents(),
		runner.Event{Kind: runner.EvReviewStart, Review: "arch-review", Agent: "claude", Loop: 1, Time: base.Add(40 * time.Second)},
		runner.Event{Kind: runner.EvUsage, Review: "sec-review", Agent: "claude", Tokens: 8200, Thinking: 2400, Time: base.Add(50 * time.Second)},
		runner.Event{Kind: runner.EvOutput, Review: "arch-review", Agent: "claude", Text: "internal/runner/runner.go: the loop owns three responsibilities", Repeat: 1},
		runner.Event{Kind: runner.EvOutput, Review: "arch-review", Agent: "claude", Text: "+ func (r *Runner) schedule(loop int) []string {", Repeat: 1},
		runner.Event{Kind: runner.EvReviewEnd, Review: "deps-review", Agent: "codex:gpt-5", Loop: 1,
			Status: runner.StatusOK, Elapsed: 128, Tokens: 15400, Thinking: 3100,
			Ins: &ins, Del: &del, Time: base.Add(70 * time.Second)},
		runner.Event{Kind: runner.EvUsage, Review: "arch-review", Agent: "claude", Tokens: 3100, Thinking: 900, Time: base.Add(80 * time.Second)},
	)
	agents, err := agent.ParseSpecs(strings.Join(cfg.Agents, ","))
	if err != nil {
		t.Fatal(err)
	}
	bus := runner.NewBus()
	frameTime := base.Add(90 * time.Second)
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
	cfg.Now = bus.Clock()
	cfg.Controls = controlTestRead(r.Controls)
	cfg.Control = func(_ string, cmd runner.ControlCommand) error { return r.Control(cmd) }
	cfg.OnRerun = func() {}
	m := newModel(cfg)
	m.w, m.h, m.ready = 104, 30, true
	for _, ev := range events {
		m.apply(ev)
	}
	controlApply(t, m, m.refreshControls())
	return m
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
