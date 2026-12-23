// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

func movingScreen(t *testing.T) {
	t.Helper()
	for _, env := range motionEnvs {
		t.Setenv(env, "")
	}
	motionStillOverride.Store(false)
	t.Cleanup(func() { motionStillOverride.Store(false) })
}

func pacedDemo() *paced {
	p := newPaced(newModel(demoConfig()))
	p.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return p
}

func outputEvent(text string) eventMsg {
	return eventMsg(runner.Event{Kind: runner.EvOutput, Agent: "claude", Review: "sec-review",
		Text: text, LineKind: normalize.Plain})
}

// A burst of agent output between two ticks costs one frame, not one per line,
// and the tick that follows shows every line of it.
func TestEventsAreDrawnByTheNextTick(t *testing.T) {
	movingScreen(t)
	p := pacedDemo()
	before := p.View()
	for i := range 5 {
		if _, cmd := p.Update(outputEvent("burst line " + strconv.Itoa(i))); cmd != nil {
			t.Fatal("an event armed a redraw of its own while the tick is due within a tenth of a second")
		}
	}
	if p.View() != before {
		t.Fatal("an event redrew the frame before the tick")
	}
	p.Update(tickMsg(p.now.Add(tickEvery)))
	if got := stripANSI(p.View()); !strings.Contains(got, "burst line 0") || !strings.Contains(got, "burst line 4") {
		t.Fatalf("the tick did not draw the burst:\n%s", got)
	}
}

// A key answers at once, with whatever arrived before it.
func TestAKeyDrawsWithoutWaitingForTheTick(t *testing.T) {
	movingScreen(t)
	p := pacedDemo()
	p.Update(outputEvent("line before the key"))
	p.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	if got := stripANSI(p.View()); !strings.Contains(got, "line before the key") || !strings.Contains(got, "paused") {
		t.Fatalf("the key did not redraw the frame:\n%s", got)
	}
}

// The still screen ticks twice a minute and a finished run not at all, so an
// event there arms its own redraw, one for a whole burst.
func TestEventsArmARedrawWhereNoTickIsDue(t *testing.T) {
	for name, arrange := range map[string]func(*testing.T, *paced){
		"still":    func(t *testing.T, _ *paced) { t.Setenv(envNoAnimation, "1") },
		"finished": func(_ *testing.T, p *paced) { p.Update(doneMsg{}) },
	} {
		t.Run(name, func(t *testing.T) {
			movingScreen(t)
			p := pacedDemo()
			arrange(t, p)
			_, cmd := p.Update(outputEvent("late line"))
			if cmd == nil {
				t.Fatal("the event armed no redraw: its line would not show")
			}
			if _, second := p.Update(outputEvent("later line")); second != nil {
				t.Fatal("a second event armed a second redraw")
			}
			msg := cmd()
			if _, ok := msg.(frameMsg); !ok {
				t.Fatalf("the redraw arrives as %T, want frameMsg", msg)
			}
			p.Update(msg)
			if got := stripANSI(p.View()); !strings.Contains(got, "later line") {
				t.Fatalf("the armed redraw did not draw the lines:\n%s", got)
			}
			if _, next := p.Update(outputEvent("next burst")); next == nil {
				t.Fatal("the event after the redraw armed nothing")
			}
		})
	}
}

// m on a still screen sets it moving now, not when the still screen's half
// minute is over, and the tick it overtakes does not start a second loop.
func TestMotionResumesAtOnce(t *testing.T) {
	for _, controls := range []bool{false, true} {
		t.Run(fmt.Sprintf("controls open %t", controls), func(t *testing.T) {
			movingScreen(t)
			cfg := demoConfig()
			cfg.Controls = controlTestRead(func() runner.ControlSnapshot { return runner.ControlSnapshot{} })
			m := newModel(cfg)
			m.w, m.h, m.ready = 120, 40, true
			if controls {
				controlApply(t, m, controlPress(m, "c"))
			}
			key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")}
			m.Update(key)
			overtaken := m.tickOff
			_, cmd := m.Update(key)
			if m.controls.open != controls {
				t.Fatalf("controls open = %t, want %t", m.controls.open, controls)
			}
			if cmd == nil {
				t.Fatal("m resumed the motion without arming a tick")
			}
			if overtaken == nil || !overtaken.Load() {
				t.Fatal("the still screen's tick is still armed beside the new one")
			}
			if msg, ok := cmd().(tickMsg); !ok {
				t.Fatalf("the armed command sent %T, want a tick", msg)
			}
		})
	}
}

// The still screen's ticks are half a minute apart, so a review that starts
// between two of them is timed from its own arrival.
func TestStillScreenStampsAReviewWhenItStarts(t *testing.T) {
	movingScreen(t)
	t.Setenv(envNoAnimation, "1")
	cfg := demoConfig()
	clock := cfg.Started
	cfg.Now = func() time.Time { return clock }
	m := newModel(cfg)
	clock = clock.Add(20 * time.Second)
	m.Update(eventMsg(runner.Event{Kind: runner.EvReviewStart, Agent: "claude", Review: "sec-review"}))
	if got := m.lane("claude").start; !got.Equal(clock) {
		t.Fatalf("review start = %v, want its arrival %v", got, clock)
	}
}
