// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// An agent that resolved a conflict or committed had no event of its own, so
// both dashboards showed it idle for as long as that took.
func TestAStepSaysWhatItsAgentDoes(t *testing.T) {
	for want, set := range map[string]func(*Config){
		"conflict": func(cfg *Config) { cfg.Jobs, cfg.ResolveConflicts = 2, true },
		"commit":   func(cfg *Config) { cfg.Commit = true },
	} {
		t.Run(want, func(t *testing.T) {
			reviews := []string{"a-review", "b-review"}
			if want == "commit" {
				reviews = reviews[:1]
			}
			prompts, _ := promptSet(t, reviews...)
			const spent = `; echo '{"type":"result","subtype":"success","usage":{"output_tokens":410,"output_tokens_details":{"thinking_tokens":90}}}' `
			cfg := baseConfig(t, testRepo(t), prompts, reviews, fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*) echo 'package main' > main.go; echo 'working on it'; echo 'RESOLVE: done'`+spent+`;;
*"commit assistant"*) echo 'working on it'; git add -A; git commit -qm 'chore: step'`+spent+`;;
*a-review*) echo 'package a' > main.go; echo 'RESULT: changed=1' ;;
*) echo 'package b' > main.go; echo 'RESULT: changed=1' ;;
esac`))
			cfg.Stream = true
			set(&cfg)

			_, events := runRecorded(t, cfg)

			var order []Kind
			var steps []Event
			var landed Event
			for _, ev := range events {
				switch {
				case ev.Kind == EvStepStart, ev.Kind == EvStepEnd:
					order = append(order, ev.Kind)
					ev.Kind, ev.Time = "", time.Time{}
					steps = append(steps, ev)
				case ev.Kind == EvOutput && ev.Text == "working on it":
					order = append(order, ev.Kind)
				case ev.Kind == EvMerge, ev.Kind == EvCommit: // the last to land is the one that conflicted
					landed = ev
				}
			}
			if !slices.Equal(order, []Kind{EvStepStart, EvOutput, EvStepEnd}) {
				t.Fatalf("events = %v, want the agent's output between one start and one end:\n%s", order, logText(events))
			}
			step := Event{Text: want, Dir: cfg.Dir, Agent: "claude", Review: landed.Review, Loop: landed.Loop, Lane: landed.Lane}
			end := step
			end.Tokens, end.Thinking = 410, 90
			if !reflect.DeepEqual(steps, []Event{step, end}) {
				t.Fatalf("steps = %+v, want %+v and %+v", steps, step, end)
			}
			if want == "conflict" && step.Lane == 0 {
				t.Fatal("a conflict step names no worker")
			}
		})
	}
}
