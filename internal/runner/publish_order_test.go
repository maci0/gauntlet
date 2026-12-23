// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
)

// OnProgress promises that the event for a result is on the bus before the
// record that retires the review, so a checkpoint never cites an outcome the
// journal lacks.
func TestOutcomeIsPublishedBeforeItIsRecorded(t *testing.T) {
	for name, record := range map[string]func(*Runner){
		"abandoned queue": func(r *Runner) {
			r.setPending([]string{"a-review"})
			r.abandonQueue(1)
		},
		"stack step": func(r *Runner) {
			r.recordStackFailure(t.Context(), 1, queued{review: "a-review", seq: -1}, "branch", "main", "step", errors.New("broken"))
		},
		"stack layer": func(r *Runner) {
			r.failStackLayer(t.Context(), &Result{Review: "a-review"}, 1, queued{review: "a-review", seq: -1}, "branch", "main", errors.New("broken"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			bus := NewBus()
			events := bus.Subscribe(16)
			calls := 0
			cfg := seedConfig(t, []string{"a-review"}, []agent.Spec{{Tool: "claude"}}, 1)
			cfg.OnProgress = func() {
				calls++
				if len(events) == 0 {
					t.Error("the result was recorded before its event was published")
				}
			}
			record(&Runner{cfg: cfg, bus: bus, st: &Stats{}})
			if calls == 0 {
				t.Fatal("nothing was recorded")
			}
		})
	}
}

// Display drops a newline, which would run two joined errors together.
func TestJoinedErrorsStayApart(t *testing.T) {
	bus := NewBus()
	events := bus.Subscribe(16)
	r := &Runner{bus: bus, st: &Stats{}}
	err := errors.Join(errors.New("push failed"), errors.New("rename failed"))
	r.failStackLayer(t.Context(), &Result{Review: "a-review"}, 1, queued{review: "a-review", seq: -1}, "branch", "main", err)
	r.logReview(1, 0, "a-review", "Cannot land: %v", err)
	bus.Close()
	for _, want := range []string{"LAYER FAILED: a-review: push failed; rename failed", "Cannot land: push failed; rename failed"} {
		ev := <-events
		for ev.Kind != EvLog {
			ev = <-events
		}
		if ev.Text != want {
			t.Errorf("logged %q, want %q", ev.Text, want)
		}
	}
	if got := r.Stats().Results()[0].Detail; got != "push failed; rename failed" {
		t.Errorf("the summary says %q", got)
	}
}

func TestStackPublicationPrecedesItsRecord(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	cfg := stackConfig(t, repo, []string{"a-review", "b-review", "c-review"}, `
echo "$*" | cksum > "$(basename "$PWD")-$$.txt"
echo 'SUBJECT: fix: add a layer'
echo 'RESULT: changed=1'`)
	bus := NewBus()
	events := bus.Subscribe(1024)
	published := 0
	var r *Runner
	check := func() {
		for len(events) > 0 {
			if ev := <-events; ev.Kind == EvPullRequest && ev.Status == StatusOK {
				published++
			}
		}
		if ok := r.Stats().Counts().OK; ok > published {
			t.Errorf("%d layers recorded, %d published", ok, published)
		}
	}
	cfg.OnProgress = func() {
		if r != nil {
			check()
		}
	}
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(t.Context())
	if got := r.Stats().Counts(); got.OK != 3 || published != 3 {
		t.Fatalf("counts = %+v with %d published, want three layers", got, published)
	}
}

// A checkpoint that holds a layer's result holds the layer as the stack's head:
// a run resumed from it would otherwise cut the next review from the layer
// below, and leave that one out of the stack.
func TestStackHeadMovesWithTheRecord(t *testing.T) {
	repo, _ := stackRepo(t)
	fakeGH(t)
	reviews := []string{"a-review", "b-review", "c-review"}
	cfg := stackConfig(t, repo, reviews, `
echo "$*" | cksum > "$(basename "$PWD")-$$.txt"
echo 'SUBJECT: fix: add a layer'
echo 'RESULT: changed=1'`)
	for _, tc := range []struct{ name, failCreate string }{
		{"pushed without a pull request", "1"}, {"recovered", ""}, {"published", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GAUNTLET_GH_FAIL_CREATE", tc.failCreate)
			if tc.name == "published" {
				for name := range strings.FieldsSeq(gitOut(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/review")) {
					gitOut(t, repo, "branch", "-D", name)
					gitOut(t, repo, "push", "origin", "--delete", name)
				}
			}
			var r *Runner
			calls := 0
			cfg.OnProgress = func() {
				if r == nil || calls == len(reviews) {
					return // the loop end
				}
				calls++
				_, _, h := r.ControlHandoff(true)
				tip, _ := r.repo.Tip(t.Context(), "refs/heads/"+h.StackHead)
				if !strings.HasPrefix(h.StackHead, gitx.StackLoopPrefix(1, calls-1, reviews[calls-1])) || h.StackHeadTip != tip || h.StackPublished != calls {
					t.Errorf("after %d records the stack is %d layers and ends in %s (%s)", calls, h.StackPublished, h.StackHead, h.StackHeadTip)
				}
			}
			r, err := New(t.Context(), cfg, NewBus())
			if err != nil {
				t.Fatal(err)
			}
			r.Run(t.Context())
			if got := len(r.Stats().Results()); got != 3 || calls != 3 {
				t.Fatalf("%d results, %d checks, want 3", got, calls)
			}
		})
	}
}

// A cancel that kills a layer's push interrupts the review, as it does one
// step earlier while the layer's branch is being cut.
func TestCancelDuringStackPublicationIsNotAFailure(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	events := r.bus.Subscribe(4)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.failStackLayer(ctx, &Result{Review: "a-review", Agent: agent.Spec{Tool: "claude"}}, 1, queued{review: "a-review", seq: -1}, "branch", "main", errors.New("signal: killed"))
	if got := r.Stats().Counts(); got.Interrupted != 1 || got.Failures() != 0 {
		t.Fatalf("counts = %+v, want one interrupted", got)
	}
	r.bus.Close()
	for ev := range events {
		if ev.Kind == EvPullRequest && (ev.Status != StatusInterrupted || !ev.NotLanded()) {
			t.Fatalf("event = %+v, want the interruption the run counts", ev)
		}
	}
}
