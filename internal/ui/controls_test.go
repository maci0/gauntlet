// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

func controlTestRead(read func() runner.ControlSnapshot) func(string) ControlState {
	return func(string) ControlState { return ControlState{ControlSnapshot: read()} }
}

func controlPress(m *model, key string) tea.Cmd {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	for _, special := range []tea.KeyType{
		tea.KeyEnter, tea.KeyEsc, tea.KeyTab, tea.KeyShiftTab, tea.KeyCtrlC, tea.KeyBackspace,
		tea.KeyDown, tea.KeyUp, tea.KeyPgDown, tea.KeyPgUp, tea.KeyHome, tea.KeyEnd, tea.KeyCtrlU,
	} {
		if key == special.String() {
			msg = tea.KeyMsg{Type: special}
			break
		}
	}
	_, cmd := m.Update(msg)
	return cmd
}

func controlApply(t *testing.T, m *model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a dashboard command")
	}
	m.Update(cmd())
}

func controlMenu(t *testing.T, m *model, action string) tea.Cmd {
	t.Helper()
	controlPress(m, "enter")
	for _, choice := range m.controls.menu {
		if choice.Action == action {
			return controlPress(m, "enter")
		}
		controlPress(m, "down")
	}
	t.Fatalf("missing %q in the action menu", action)
	return nil
}

func TestControlsActionKeys(t *testing.T) {
	for _, tc := range []struct {
		name, tab string
		keys      []string
		want      runner.ControlCommand
	}{
		{"disable", "1", []string{" "}, runner.ControlCommand{Action: "review-disable", Target: "review"}},
		{"weight", "1", []string{"+"}, runner.ControlCommand{Action: "review-weight", Target: "review", Value: "4"}},
		{"split", "1", []string{"s", "2", "enter"}, runner.ControlCommand{Action: "review-split", Target: "review", Value: "2"}},
		{"resume", "2", []string{"p"}, runner.ControlCommand{Action: "agent-resume", Target: "agent"}},
		{"limit", "2", []string{"l", "9", "enter"}, runner.ControlCommand{Action: "agent-limit", Target: "agent", Value: "9"}},
		{"add", "2", []string{"a", "agent:model", "enter"}, runner.ControlCommand{Action: "agent-add", Value: "agent:model"}},
		{"jobs", "3", []string{"-"}, runner.ControlCommand{Action: "jobs", Value: "3"}},
		{"drain", "3", []string{"d"}, runner.ControlCommand{Action: "worker-drain", Target: "2"}},
		{"global pause", "4", []string{"p"}, runner.ControlCommand{Action: "pause"}},
		{"boolean", "4", []string{"end", " "}, runner.ControlCommand{Action: "memory-pressure", Target: "memory-pressure", Value: "true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []runner.ControlCommand
			m := newModel(Config{
				Controls: controlTestRead(func() runner.ControlSnapshot {
					return runner.ControlSnapshot{
						Reviews:  []runner.ControlRow{{ID: "review", Weight: 3, State: "enabled"}},
						Agents:   []runner.ControlRow{{ID: "agent", State: "paused"}},
						Workers:  []runner.ControlRow{{ID: "2", State: "busy"}},
						Settings: []runner.ControlRow{{ID: "jobs", State: "4"}, {ID: "memory-pressure", State: "false"}},
					}
				}),
				Control: func(_ string, c runner.ControlCommand) error { got = append(got, c); return nil },
			})
			controlApply(t, m, controlPress(m, "c"))
			controlPress(m, tc.tab)
			var cmd tea.Cmd
			for _, key := range tc.keys {
				cmd = controlPress(m, key)
			}
			if len(got) != 0 {
				t.Fatal("mutation ran synchronously in Update")
			}
			controlApply(t, m, cmd)
			if !slices.Equal(got, []runner.ControlCommand{tc.want}) {
				t.Fatalf("dispatched %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestControlsContextAndFeedback(t *testing.T) {
	var got []runner.ControlCommand
	m := newModel(Config{
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{
				Reviews:  []runner.ControlRow{{ID: "review"}},
				Agents:   []runner.ControlRow{{ID: "agent"}},
				Settings: []runner.ControlRow{{ID: "jobs-for", State: "0"}},
				History:  []string{"prior change\x1b[31m"},
			}
		}),
		Control: func(_ string, c runner.ControlCommand) error {
			got = append(got, c)
			if c.Action == "reset" {
				return errors.New("cannot reset\x1b[31m\u202e")
			}
			return nil
		},
	})
	m.Update(tea.WindowSizeMsg{Width: 42, Height: 10})
	controlApply(t, m, controlPress(m, "c"))
	controlMenu(t, m, "review-pause")
	controlPress(m, "15m")
	controlApply(t, m, controlPress(m, "enter"))

	controlApply(t, m, controlMenu(t, m, "review-skip"))
	controlPress(m, "2")
	if label := controlActionLabel("agent-retry"); label != "clear cooldown" {
		t.Fatalf("agent-retry label = %q", label)
	}
	controlApply(t, m, controlMenu(t, m, "agent-retry"))
	controlMenu(t, m, "agent-fallback")
	controlPress(m, "review")
	if cmd := controlPress(m, "enter"); cmd != nil {
		t.Fatal("route submitted before editing the agent IDs")
	}
	controlPress(m, ", backup")
	controlApply(t, m, controlPress(m, "enter"))

	controlPress(m, "4")
	controlMenu(t, m, "jobs-for")
	controlPress(m, "ctrl+u")
	controlPress(m, "3@15m")
	controlApply(t, m, controlPress(m, "enter"))
	controlMenu(t, m, "save-preset")
	controlPress(m, "quiet-nights")
	controlApply(t, m, controlPress(m, "enter"))
	controlApply(t, m, controlMenu(t, m, "copy-command"))
	// Reset asks first now: the menu press arms the confirmation, and
	// the enter that follows it is the one that dispatches.
	if cmd := controlMenu(t, m, "reset"); cmd != nil {
		t.Fatal("reset dispatched without confirmation")
	}
	pending := controlPress(m, "enter")
	m.Update(eventMsg(runner.Event{Kind: runner.EvOutput, Text: "still collecting"}))
	if len(m.feed) != 1 || !m.controls.pending || len(got) != 7 {
		t.Fatalf("pending command blocked output or ran synchronously: %+v", got)
	}
	controlApply(t, m, pending)
	want := []runner.ControlCommand{
		{Action: "review-pause", Target: "review", Value: "15m"},
		{Action: "review-skip", Target: "review"},
		{Action: "agent-retry", Target: "agent"},
		{Action: "agent-fallback", Target: "review", Value: "agent, backup"},
		{Action: "jobs-for", Target: "jobs-for", Value: "3@15m"},
		{Action: "save-preset", Value: "quiet-nights"},
		{Action: "copy-command"},
		{Action: "reset"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("dispatched %+v, want %+v", got, want)
	}
	// Exclude only the dashboard cursor styling from the escape check.
	view := strings.NewReplacer(renderPalette(paletteInfo, "> "), "", renderPalette(paletteInfo, "cursor"), "").Replace(m.View())
	if !strings.Contains(view, "Error: cannot reset") || strings.ContainsAny(view, "\x1b\u202e") {
		t.Fatalf("missing sanitized error: %q", view)
	}
	controlPress(m, "H")
	if view := m.View(); !strings.Contains(view, "prior change") || strings.Contains(view, "\x1b") {
		t.Fatalf("missing sanitized history: %q", view)
	}
}

func TestControlsSearchNavigationAndNarrowLayout(t *testing.T) {
	m := newModel(Config{Controls: controlTestRead(func() runner.ControlSnapshot {
		var snap runner.ControlSnapshot
		for i := range 20 {
			snap.Reviews = append(snap.Reviews, runner.ControlRow{ID: fmt.Sprintf("review-%d", i)})
		}
		snap.Reviews[19].Label = "Café Review\x1b[31m\u202e"
		snap.Reviews[19].Detail = "Detailed status\nAnother line"
		return snap
	}), Control: func(string, runner.ControlCommand) error { return nil }})
	m.Update(tea.WindowSizeMsg{Width: 24, Height: 5})
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "shift+tab")
	if m.controls.tab != controlSettings {
		t.Fatal("backtab did not wrap to settings")
	}
	controlPress(m, "tab")
	controlPress(m, "pgdown")
	if m.controls.cursor != 1 {
		t.Fatalf("paging did not move one visible row: %d", m.controls.cursor)
	}
	controlPress(m, "end")
	if m.controls.selected().ID != "review-19" {
		t.Fatal("end did not select the last review")
	}
	controlPress(m, "/")
	controlPress(m, "cfrv")
	controlPress(m, "enter")
	if rows := m.controls.rows(); len(rows) != 1 || rows[0].ID != "review-19" {
		t.Fatalf("fuzzy search returned %+v", rows)
	}
	controlPress(m, "i")
	if view := m.View(); strings.ContainsAny(view, "\x1b\u202e") || !strings.Contains(view, "Café Review") {
		t.Fatalf("missing sanitized details: %q", view)
	}
	controlPress(m, "esc")
	controlPress(m, "esc")
	controlPress(m, "end")
	controlMenu(t, m, "review-paths")
	controlPress(m, "wide path 世界 with a visible tail")
	for w := 1; w <= 24; w++ {
		for h := 1; h <= 6; h++ {
			m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			lines := strings.Split(m.View(), "\n")
			if len(lines) > h {
				t.Fatalf("%dx%d drew %d rows", w, h, len(lines))
			}
			for _, line := range lines {
				if cellWidth(line) > w {
					t.Fatalf("%dx%d overflowed with %q", w, h, line)
				}
			}
		}
	}
	controlPress(m, "esc")
	controlPress(m, "esc")
	controlPress(m, "?")
	controlPress(m, "esc")
	controlPress(m, "esc")
	if m.controls.open || m.quitArmed || m.paused {
		t.Fatal("Esc changed dashboard state while leaving controls")
	}
}

func TestControlsFeedLaneAndGlobalKeys(t *testing.T) {
	finished := false
	m := newModel(Config{
		OnFinish: func() { finished = true },
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{Workers: []runner.ControlRow{{ID: "2", Label: "Worker 2"}}}
		}),
	})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 26})
	m.Update(eventMsg(runner.Event{Kind: runner.EvOutput, Lane: 1, Agent: "same", Text: "lane one"}))
	m.Update(eventMsg(runner.Event{Kind: runner.EvOutput, Lane: 2, Agent: "same", Text: "lane two signal", LineKind: normalize.Error}))
	m.Update(eventMsg(runner.Event{Kind: runner.EvOutput, Lane: 2, Agent: "same", Text: "lane two plain"}))
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "3")
	controlPress(m, "f")
	if m.controls.open || m.feedLane != 2 || m.feedViewLen() != 2 {
		t.Fatalf("worker did not filter the feed: %s", m.View())
	}
	controlPress(m, "f")
	if feed := m.visibleFeed(); len(feed) != 1 || feed[0].text != "lane two signal" {
		t.Fatalf("lane filter lost signal filtering: %v", feed)
	}
	controlPress(m, "esc")
	controlPress(m, "f")
	if m.feedLane != 0 || m.feedViewLen() != 3 {
		t.Fatal("clearing both filters did not restore feed history")
	}
	controlPress(m, " ")
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "q")
	if !m.quitArmed || m.controls.open || !m.paused {
		t.Fatal("q lost the dashboard quit confirmation or changed the feed pause")
	}
	controlPress(m, "esc")
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "ctrl+c")
	if !finished || m.controls.open {
		t.Fatal("Ctrl+C did not reach the dashboard finish handler")
	}
}

// TestControlsSpaceOnBlockedAgent enables, not disables: a poolAgent in
// "zero weight", "budget exhausted", or "failure threshold" is already
// unroutable, and agent-enable (which clears mode) is how the operator
// recovers it, sending disable would leave it blocked with no keyboard
// path back. Runnable states (enabled, paused, at capacity, cooldown)
// keep sending disable.
func TestControlsSpaceOnBlockedAgent(t *testing.T) {
	for _, tc := range []struct{ state, want string }{
		{"zero weight", "enable"},
		{"budget exhausted", "enable"},
		{"failure threshold", "enable"},
		{"at capacity", "disable"},
		{"cooldown", "disable"},
		{"enabled", "disable"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			var got []runner.ControlCommand
			m := newModel(Config{
				Controls: controlTestRead(func() runner.ControlSnapshot {
					return runner.ControlSnapshot{
						Agents: []runner.ControlRow{{ID: "agent", State: tc.state, Weight: 1}},
					}
				}),
				Control: func(_ string, c runner.ControlCommand) error { got = append(got, c); return nil },
			})
			controlApply(t, m, controlPress(m, "c"))
			controlPress(m, "2")
			controlApply(t, m, controlPress(m, " "))
			want := runner.ControlCommand{Action: "agent-" + tc.want, Target: "agent"}
			if !slices.Equal(got, []runner.ControlCommand{want}) {
				t.Fatalf("space on %q dispatched %+v, want %+v", tc.state, got, want)
			}
		})
	}
}

func TestControlsSnapshotCannotRevertAnAppliedChange(t *testing.T) {
	jobs := 2
	m := newModel(Config{
		Jobs: jobs,
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{
				Reviews: []runner.ControlRow{{ID: "review", Weight: jobs}},
			}
		}),
		Control: func(_ string, c runner.ControlCommand) error {
			if c.Action != "jobs" {
				return fmt.Errorf("unexpected command: %+v", c)
			}
			// Before lane creation there are no worker rows to echo the count.
			jobs++
			if c.Value != fmt.Sprint(jobs) {
				return fmt.Errorf("jobs = %s, expected %d", c.Value, jobs)
			}
			return nil
		},
	})
	controlApply(t, m, controlPress(m, "c"))
	stale := m.refreshControls()()
	controlPress(m, "3")
	controlApply(t, m, controlPress(m, "+"))
	m.Update(stale)
	if got := m.controls.snapshot.Reviews[0].Weight; got != 3 {
		t.Fatalf("a late refresh reverted an applied change: %d", got)
	}
	controlApply(t, m, controlPress(m, "+"))
	if got := m.controls.snapshot.Reviews[0].Weight; got != 4 || m.controls.feedback != "jobs applied" {
		t.Fatalf("jobs could not be adjusted twice before lanes started: %d, %s", got, m.controls.feedback)
	}
}

const controlTestProject = "example-project-review"

func controlTestRunner(t *testing.T) *runner.Runner {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, controlTestProject+".md"), []byte("Check the project.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set, _, err := prompt.Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	bus := runner.NewBus()
	bus.SetClock(func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
	t.Cleanup(bus.Close)
	r, err := runner.New(t.Context(), runner.Config{
		Dir: dir, Set: set,
		Agents:  []agent.Spec{{Tool: "claude"}},
		Reviews: []string{"code-review", controlTestProject},
	}, bus)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestControlsApplyReviewSetsToRunner(t *testing.T) {
	r := controlTestRunner(t)
	m := newModel(Config{Controls: controlTestRead(r.Controls), Control: func(_ string, cmd runner.ControlCommand) error { return r.Control(cmd) }})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "g")
	if view := m.View(); !strings.Contains(view, "Review sets") {
		t.Fatalf("missing review sets view: %q", view)
	}
	find := func(set string) {
		t.Helper()
		if m.controls.query != "" {
			controlPress(m, "esc")
		}
		controlPress(m, "/")
		controlPress(m, set)
		controlPress(m, "enter")
		controlPress(m, "home")
		if row := m.controls.selected(); row.ID != set {
			t.Fatalf("selected %q, want review set %q", row.ID, set)
		}
	}
	check := func(projectState, bundledState string) runner.ControlRow {
		t.Helper()
		if strings.HasPrefix(m.controls.feedback, "Error:") {
			t.Fatal(m.controls.feedback)
		}
		var local, bundled runner.ControlRow
		for _, row := range r.Controls().Reviews {
			switch row.ID {
			case controlTestProject:
				local = row
			case "code-review":
				bundled = row
			}
		}
		if local.State != projectState || bundled.State != bundledState {
			t.Fatalf("project review %q, bundled review %q; want %q and %q",
				local.State, bundled.State, projectState, bundledState)
		}
		return local
	}
	find("all")
	controlApply(t, m, controlMenu(t, m, "group-disable"))
	check("disabled", "disabled")
	controlApply(t, m, controlMenu(t, m, "group-enable"))
	check("enabled", "enabled")

	find("project")
	controlMenu(t, m, "group-pause")
	controlPress(m, "15m")
	controlApply(t, m, controlPress(m, "enter"))
	if row := check("paused", "enabled"); !strings.Contains(row.Detail, "00:15:00Z") {
		t.Fatalf("timed group pause lost its deadline: %+v", row)
	}
	controlApply(t, m, controlMenu(t, m, "group-resume"))
	check("enabled", "enabled")

	find("quick")
	controlPress(m, "p")
	controlApply(t, m, controlPress(m, "enter"))
	check("enabled", "paused")
	controlPress(m, "esc")
	controlPress(m, "esc")
	if !m.controls.open || m.controls.reviewSets {
		t.Fatal("Esc did not return from sets to individual reviews")
	}
}

// An empty control tab or a search miss still has a way onward on screen.
func TestControlsEmptyStatesNameTheWayOut(t *testing.T) {
	m := newModel(Config{
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{}
		}),
		Control: func(_ string, _ runner.ControlCommand) error { return nil },
	})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	controlApply(t, m, controlPress(m, "c"))
	if got := stripANSI(m.View()); !strings.Contains(got, "No rows yet (tab or 1-4 switches tab)") {
		t.Fatalf("an empty control tab gives no next action: %s", got)
	}
	controlPress(m, "/")
	controlPress(m, "z")
	if got := stripANSI(m.renderControls()); !strings.Contains(got, "No matches (esc clears search)") {
		t.Fatalf("a search miss gives no next action: %s", got)
	}
}

// The controls cursor names itself on its own row, as the launcher's does: a
// bare ">" is a shape a screen reader must guess at (SC 1.3.3). It moves no
// column of the row, at any width that holds the row.
func TestControlsCursorNamesItself(t *testing.T) {
	m := newModel(Config{
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{Reviews: []runner.ControlRow{
				{ID: "scheduled-a", Label: "scheduled-a"}, {ID: "scheduled-b", Label: "scheduled-b"}}}
		}),
		Control: func(_ string, _ runner.ControlCommand) error { return nil },
	})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	controlApply(t, m, controlPress(m, "c"))
	for _, w := range []int{30, 80, 200} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 16})
		for _, key := range []string{"home", "end"} {
			controlPress(m, key)
			marked := 0
			for ln := range strings.SplitSeq(stripANSI(m.renderControls()), "\n") {
				if !strings.Contains(ln, "scheduled-") {
					continue
				}
				if strings.Index(ln, "scheduled-") != 2 {
					t.Errorf("%d columns: the cursor moved the row: %q", w, ln)
				}
				if strings.HasPrefix(ln, "> ") {
					marked++
					if !strings.HasSuffix(ln, " cursor") {
						t.Errorf("%d columns: the cursor does not name itself: %q", w, ln)
					}
				}
			}
			if marked != 1 {
				t.Errorf("%d columns: %d rows carry the cursor", w, marked)
			}
		}
	}
}

// What a run that ended or is finishing no longer takes is not offered.
func TestReadOnlyControlsOfferNoActions(t *testing.T) {
	m := newModel(Config{
		Controls: controlTestRead(func() runner.ControlSnapshot { return runner.ControlSnapshot{} }),
		Control:  func(_ string, _ runner.ControlCommand) error { return nil },
	})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	controlApply(t, m, controlPress(m, "c"))
	if got := m.renderControls(); !strings.Contains(got, "Enter actions") {
		t.Fatalf("a live run offers no actions:\n%s", got)
	}
	m.Update(finishingMsg{})
	if got := m.renderControls(); !strings.Contains(got, "Read-only") || strings.Contains(got, "Enter actions") {
		t.Fatalf("read-only controls offer actions:\n%s", got)
	}
	controlPress(m, "4")
	controlPress(m, "enter")
	if got := m.renderControls(); m.controls.menu != nil || !strings.Contains(got, "Controls are read-only") {
		t.Fatalf("enter opened a menu whose every action is refused:\n%s", got)
	}
}

// The attempt timeout and the time budget can change while the run is on
// screen. The title and the footer kept the limits the run was started with,
// and a meter is drawn against the limit its own attempt got.
func TestLiveLimitsReachTheScreen(t *testing.T) {
	timeouts := map[string]string{"/src/a": "30m0s", "/src/b": "30m0s"}
	cfg := demoConfig()
	cfg.Dirs, cfg.Agents = []string{"/src/a", "/src/b"}, []string{"claude"}
	cfg.Timeout, cfg.Budget = 30*time.Minute, 0
	cfg.Controls = func(dir string) ControlState {
		return ControlState{ControlSnapshot: runner.ControlSnapshot{Settings: []runner.ControlRow{
			{ID: "timeout", State: timeouts[dir]}, {ID: "time-budget", State: "1h0m0s"}}}}
	}
	m := newModel(cfg)
	m.w, m.h, m.ready = 160, 40, true
	m.now = m.cfg.Started
	apply := func(dir, timeout string) {
		timeouts[dir] = timeout
		controlApply(t, m, m.refreshControlDir(dir))
	}
	row := func(dir string) string {
		for l := range strings.SplitSeq(stripANSI(m.View()), "\n") {
			if strings.Contains(l, "claude @"+dir) {
				return l
			}
		}
		return ""
	}
	apply("/src/a", "30m0s")
	apply("/src/b", "30m0s")
	m.apply(runner.Event{Kind: runner.EvReviewStart, Dir: "/src/a", Agent: "claude", Review: "sec-review"})
	apply("/src/a", "10m0s")
	if view := stripANSI(m.View()); strings.Contains(view, "timeout 30m") || strings.Contains(view, "timeout 10m") {
		t.Errorf("one timeout stands for directories that have two:\n%s", view)
	}
	apply("/src/b", "10m0s")
	m.apply(runner.Event{Kind: runner.EvReviewStart, Dir: "/src/b", Agent: "claude", Review: "sec-review"})
	m.now = m.now.Add(10 * time.Minute)
	view := stripANSI(m.View())
	for _, want := range []string{"timeout 10m00s", "budget 17%"} {
		if !strings.Contains(view, want) {
			t.Errorf("the screen does not show %q:\n%s", want, view)
		}
	}
	if a, b := row("a"), row("b"); strings.Count(a, "▰") != 4 || strings.Contains(b, "▱") {
		t.Errorf("a third of 30m and all of 10m are drawn as\n%s\n%s", a, b)
	}
}

// Two checkouts of one name are told apart by the fewest path elements that do.
func TestDirectoriesOfOneNameAreToldApart(t *testing.T) {
	cfg := demoConfig()
	cfg.Dirs = []string{"/src/left/api", "/src/right/api", "/old/left/api", "/src/web", "/api"}
	cfg.Agents = []string{"claude"}
	m := newModel(cfg)
	m.w, m.h, m.ready = 120, 40, true
	view := stripANSI(m.View())
	for _, want := range []string{"src/left/api", "right/api", "old/left/api", "web", "/api"} {
		if !strings.Contains(view, "│ claude @"+want+" ") {
			t.Errorf("no row for claude @%s:\n%s", want, view)
		}
	}
	m.apply(runner.Event{Kind: runner.EvReviewStart, Dir: "/src/right/api", Agent: "claude", Review: "sec-review"})
	if len(m.lanes) != len(cfg.Dirs) || m.lane("claude @right/api").review != "sec-review" {
		t.Fatalf("a start opened a row of its own: %v", m.laneOrd)
	}
}

func TestControlsUseRealAgentAndSettingsValues(t *testing.T) {
	r := controlTestRunner(t)
	m := newModel(Config{Controls: controlTestRead(r.Controls), Control: func(_ string, cmd runner.ControlCommand) error { return r.Control(cmd) }})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "2")
	for _, value := range []string{"3", "0"} {
		controlMenu(t, m, "agent-failure-threshold")
		if view := m.View(); !strings.Contains(view, "0 disables") {
			t.Fatalf("missing failure threshold input instructions: %q", view)
		}
		controlPress(m, value)
		controlApply(t, m, controlPress(m, "enter"))
		row := r.Controls().Agents[0]
		if strings.Contains(row.Detail, "0/3 consecutive failures") != (value == "3") ||
			m.controls.feedback != "failure threshold applied" {
			t.Fatalf("unexpected threshold or feedback for %s: %+v, %s", value, row, m.controls.feedback)
		}
	}

	// resume-at is judged future against the real wall clock (settings.go),
	// not the runner's frozen bus clock, so its fixture must be relative
	// to time.Now: a fixed 2026-01-01 passed while the run clock was the
	// judge and is wall-past once real time passes it.
	resumeAt := time.Now().Add(time.Hour).Format(time.RFC3339)
	controlPress(m, "4")
	for _, tc := range []struct{ id, format, value, display string }{
		{"jobs-for", "N@duration", "3@15m", "3@15m0s"},
		{"resume-at", "RFC3339", resumeAt, resumeAt},
	} {
		controlPress(m, "/")
		controlPress(m, tc.id)
		controlPress(m, "enter")
		controlMenu(t, m, tc.id)
		if m.controls.value != "0" || !strings.Contains(m.View(), tc.format) {
			t.Fatalf("%s input lacks its format or off value: %q", tc.id, m.View())
		}
		controlPress(m, "ctrl+u")
		controlPress(m, tc.value)
		controlApply(t, m, controlPress(m, "enter"))
		if view := m.View(); !strings.Contains(view, tc.display) {
			t.Fatalf("%s value isn't displayed in entry format: %q", tc.id, view)
		}
		controlMenu(t, m, tc.id)
		if m.controls.value != tc.display {
			t.Fatalf("%s prefilled with %q, want %q", tc.id, m.controls.value, tc.display)
		}
		controlPress(m, "esc")
		controlPress(m, "esc")
		controlPress(m, "esc")
	}

	controlPress(m, "/")
	controlPress(m, "resume-at")
	controlPress(m, "enter")
	controlApply(t, m, controlPress(m, "p"))
	if state, _ := m.stateLabel(); !strings.Contains(state, "RUN PAUSED") || !m.controls.globalPaused() {
		t.Fatalf("global pause was lost with a different setting selected: %q", state)
	}
	controlApply(t, m, controlPress(m, "p"))
	if m.controls.globalPaused() || m.controls.feedback != "resume applied" {
		t.Fatalf("p did not resume the real runner: %s", m.controls.feedback)
	}
	controlPress(m, "H")
	if view := m.View(); !strings.Contains(view, "agent-failure-threshold claude = 0") ||
		!strings.Contains(view, "resume (") {
		t.Fatalf("history lacked actual recorded actions: %q", view)
	}
	if err := r.Control(runner.ControlCommand{Action: "pause"}); err != nil {
		t.Fatal(err)
	}
	controlApply(t, m, m.refreshControls())
	if view := m.View(); strings.Count(view, "pause (") != 2 {
		t.Fatalf("the open history did not refresh: %q", view)
	}
}

func TestDashboardRefreshesSchedulingWithControlsClosed(t *testing.T) {
	r := controlTestRunner(t)
	m := newModel(Config{Controls: controlTestRead(r.Controls), Control: func(_ string, cmd runner.ControlCommand) error { return r.Control(cmd) }, Reviews: []string{"code-review"}, Jobs: 1})
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 28})
	poll := func(at time.Time) {
		t.Helper()
		_, cmd := m.Update(tickMsg(at))
		batch, ok := cmd().(tea.BatchMsg)
		if !ok || len(batch) != 2 {
			t.Fatal("dashboard tick did not request a snapshot")
		}
		controlApply(t, m, batch[1])
	}
	poll(m.now)
	if m.controls.open || m.reviews["perf-review"] != nil {
		t.Fatal("initial snapshot painted the unscheduled catalog or opened the controls")
	}

	apply := func(command runner.ControlCommand) {
		t.Helper()
		if err := r.Control(command); err != nil {
			t.Fatal(err)
		}
	}
	m.Update(eventMsg(runner.Event{Kind: runner.EvReviewEnd, Review: "code-review", Status: runner.StatusOK}))
	apply(runner.ControlCommand{Action: "review-disable", Target: "code-review"})
	apply(runner.ControlCommand{Action: "review-enable", Target: "perf-review"})
	apply(runner.ControlCommand{Action: "jobs", Value: "3"})
	poll(m.now.Add(time.Second))

	review := m.reviews["code-review"]
	if review.gridStatus() != statusDisabled || review.status != runner.StatusOK || review.runs != 1 {
		t.Fatalf("disabling changed the completed review's outcome: %+v", review)
	}
	if grid := stripANSI(m.renderGrid(100, 4)); !strings.Contains(grid, "⊘ code") || !strings.Contains(grid, "· perf") {
		t.Fatalf("grid did not show the changed schedule: %q", grid)
	}
	if m.counts["ok"] != 1 || m.reviews["perf-review"].runs != 0 {
		t.Fatalf("refresh changed measured outcomes: counts %v, review %+v", m.counts, m.reviews["perf-review"])
	}
	if header := stripANSI(m.renderHeader()); !strings.Contains(header, "3 workers") {
		t.Fatalf("dashboard did not refresh configured worker count: %q", header)
	}

	apply(runner.ControlCommand{Action: "review-enable", Target: "code-review"})
	_, cmd := m.Update(eventMsg(runner.Event{Kind: runner.EvLog, Control: &runner.ControlChange{Action: "review-enable"}}))
	controlApply(t, m, cmd)
	if review.gridStatus() != runner.StatusOK {
		t.Fatalf("control event left stale disabled state: %+v", review)
	}
}

func TestControlRowDetailsFollowTheSelectedID(t *testing.T) {
	p := controlPanel{
		tab: controlReviews, detailRowID: "original",
		snapshot: runner.ControlSnapshot{Reviews: []runner.ControlRow{{ID: "original", Detail: "waiting"}}},
	}
	p.showPage("Row details", controlDetails(p.tab, p.snapshot.Reviews[0]))
	p.pageScroll = 1
	p.setSnapshot(runner.ControlSnapshot{Reviews: []runner.ControlRow{
		{ID: "different", Detail: "other"},
		{ID: "original", Detail: "Recorded results\nok · +1 −0 lines · 2s"},
	}})
	page := strings.Join(p.pageLines, "\n")
	if !strings.Contains(page, "Recorded results\nok") || strings.Contains(page, "waiting") || p.pageScroll != 1 {
		t.Fatalf("detail page = %q, scroll = %d", page, p.pageScroll)
	}
}

func TestControlsWorkersExplainResizingBeforeLanesStart(t *testing.T) {
	r := controlTestRunner(t)
	m := newModel(Config{Jobs: 1, Controls: controlTestRead(r.Controls), Control: func(_ string, cmd runner.ControlCommand) error { return r.Control(cmd) }})
	m.Update(tea.WindowSizeMsg{Width: 75, Height: 12})
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "3")
	check := func(want ...string) {
		t.Helper()
		view := m.View()
		for _, text := range want {
			if !strings.Contains(view, text) {
				t.Fatalf("workers view lacks %q: %q", text, view)
			}
		}
	}
	check("Sequential · target 1", "Enter jobs menu", "+/- resize",
		"1 Reviews  2 Agents  [3 Workers]  4 Settings", "Tab switch")

	// A periodic snapshot keeps the known target visible while awaiting a reply.
	refresh := m.refreshControls()
	check("Sequential · target 1", "Enter jobs menu")
	controlApply(t, m, refresh)
	controlMenu(t, m, "jobs")
	controlPress(m, "3")
	controlApply(t, m, controlPress(m, "enter"))
	check("Target 3 · no worker rows", "Enter jobs menu", "+/- resize")
	if view := m.View(); strings.Contains(view, "Sequential") {
		t.Fatalf("a target waiting for lanes is shown as sequential: %q", view)
	}

	m.Update(tea.WindowSizeMsg{Width: 23, Height: 6})
	check("3 Workers | Controls", "Enter jobs menu")
	if view := m.View(); strings.Contains(view, "2 Agents") {
		t.Fatalf("narrow view tried to fit the full tab strip: %q", view)
	}
	m.done = true
	if view := m.View(); strings.Contains(view, "resize") || strings.Contains(view, "Enter jobs menu") {
		t.Fatalf("finished run advertised resizing: %q", view)
	}
}

func TestControlsReviewPriorityPreservesRunnerOrderAndSelection(t *testing.T) {
	reviews := []runner.ControlRow{
		{ID: "catalog-first", State: "unscheduled"},
		{ID: "disabled-first", State: "disabled", Weight: 3},
		{ID: "scheduled-z", State: "enabled", Weight: 2},
		{ID: "scheduled-a", State: "paused", Weight: 1},
		{ID: "busy-once", State: "unscheduled", Busy: 1},
		{ID: "catalog-last", State: "unscheduled"},
	}
	snapshot := runner.ControlSnapshot{Reviews: reviews}
	ids := func(rows []runner.ControlRow) []string {
		var names []string
		for _, row := range rows {
			names = append(names, row.ID)
		}
		return names
	}
	original := ids(reviews)
	m := newModel(Config{Controls: controlTestRead(func() runner.ControlSnapshot { return snapshot })})
	m.Update(tea.WindowSizeMsg{Width: 75, Height: 12})
	controlApply(t, m, controlPress(m, "c"))
	want := []string{"scheduled-z", "scheduled-a", "busy-once", "catalog-first", "disabled-first", "catalog-last"}
	if got := ids(m.controls.rows()); !slices.Equal(got, want) {
		t.Fatalf("panel rows = %v, want %v", got, want)
	}
	if got := ids(reviews); !slices.Equal(got, original) {
		t.Fatalf("panel reordered the runner's rows: %v", got)
	}
	if !strings.Contains(stripANSI(m.View()), "> scheduled-z") {
		t.Fatalf("first scheduled review is not initially selected: %q", m.View())
	}
	controlPress(m, "/")
	controlPress(m, "scheduled")
	controlPress(m, "enter")
	controlPress(m, "down")
	snapshot.Reviews = slices.Clone(reviews)
	snapshot.Reviews[2].State = "disabled"
	controlApply(t, m, m.refreshControls())
	if row := m.controls.selected(); row.ID != "scheduled-a" || m.controls.cursor != 0 {
		t.Fatalf("refresh lost the selected review after reordering: %+v", row)
	}
}

func TestControlsSwitchDirectoriesWithPendingMessages(t *testing.T) {
	dirs := []string{"/left/project", "/right/project"}
	weights := map[string]int{dirs[0]: 1, dirs[1]: 4}
	m := newModel(Config{
		Dirs: dirs, Agents: []string{"same"},
		Controls: func(dir string) ControlState {
			return ControlState{
				Reviews: []runner.ControlRow{{ID: "shared-review", Weight: weights[dir], State: "enabled"}}}
		},
		Control: func(dir string, cmd runner.ControlCommand) error {
			if cmd.Action != "review-weight" || cmd.Target != "shared-review" {
				return fmt.Errorf("unexpected command %+v", cmd)
			}
			weights[dir]++
			return nil
		},
	})
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 26})
	controlApply(t, m, controlPress(m, "c"))
	old := m.refreshControls()()
	leftAction := controlPress(m, "+")
	controlApply(t, m, controlPress(m, "]"))
	if got := m.View(); !strings.Contains(got, "[2/2] Running") || !strings.Contains(got, "/right/project") {
		t.Fatalf("ambiguous selected directory: %s", got)
	}
	rightAction := controlPress(m, "+")
	controlApply(t, m, leftAction)
	m.Update(old)
	if !m.controls.pending || m.controls.snapshot.Reviews[0].Weight != 4 ||
		weights[dirs[0]] != 2 || weights[dirs[1]] != 4 {
		t.Fatalf("left messages changed the selected right directory: %v", weights)
	}
	controlApply(t, m, rightAction)
	if m.controls.snapshot.Reviews[0].Weight != 5 || weights[dirs[1]] != 5 {
		t.Fatalf("right action did not reach right directory: %v", weights)
	}
	staleLeft := m.refreshControlDir(dirs[0])()
	m.Update(eventMsg(runner.Event{Kind: runner.EvRunEnd, Dir: dirs[0]}))
	controlPress(m, "[")
	m.Update(staleLeft)
	if got := m.View(); !strings.Contains(got, "[1/2] Finished") || !strings.Contains(got, "/left/project") {
		t.Fatalf("late snapshot cleared directory completion: %s", got)
	}
	if cmd := controlPress(m, "+"); cmd != nil || weights[dirs[0]] != 2 {
		t.Fatal("finished directory accepted an edit")
	}
	controlApply(t, m, controlPress(m, "]"))
	if cmd := controlPress(m, "+"); cmd == nil {
		t.Fatal("other directory became read-only")
	}
}

func TestControlsWorkerLaneFiltersByDirectory(t *testing.T) {
	dirs := []string{"/left/project", "/right/project"}
	m := newModel(Config{
		Dirs: dirs, Agents: []string{"same"}, Jobs: 2,
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{Workers: []runner.ControlRow{{ID: "1", Label: "Worker 1"}}}
		}),
	})
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 26})
	for _, dir := range dirs {
		m.Update(eventMsg(runner.Event{Kind: runner.EvOutput, Dir: dir, Agent: "same", Lane: 1, Text: dir}))
		m.Update(eventMsg(runner.Event{Kind: runner.EvReviewEnd, Dir: dir, Agent: "same", Lane: 1, Review: "shared-review", Status: runner.StatusOK}))
	}
	if len(m.lanes) != 2 || m.counts[string(runner.StatusOK)] != 2 {
		t.Fatal("global dashboard collapsed same-named checkouts")
	}
	m.Update(eventMsg(runner.Event{Kind: runner.EvLoopStart, Dir: dirs[0], Loop: 2}))
	m.Update(eventMsg(runner.Event{Kind: runner.EvLoopStart, Dir: dirs[1], Loop: 1}))
	if m.loop != 2 || m.reviews["shared-review"].status != runner.StatusOK {
		t.Fatal("one directory's new loop reset global outcomes")
	}
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "3")
	controlPress(m, "f")
	if feed := m.visibleFeed(); len(feed) != 1 || feed[0].dir != dirs[0] {
		t.Fatalf("left filter: %+v", feed)
	}
	controlApply(t, m, controlPress(m, "c"))
	controlApply(t, m, controlPress(m, "]"))
	if feed := m.visibleFeed(); len(feed) != 1 || feed[0].dir != dirs[0] {
		t.Fatal("switching the panel retargeted an existing feed filter")
	}
	controlPress(m, "f")
	if feed := m.visibleFeed(); len(feed) != 1 || feed[0].dir != dirs[1] {
		t.Fatalf("right filter: %+v", feed)
	}
	controlPress(m, "esc")
	if m.feedLane != 0 || m.feedViewLen() != 2 {
		t.Fatal("clearing the lane filter did not restore both directories")
	}
}
