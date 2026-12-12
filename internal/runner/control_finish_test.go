// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestRunEndClosesControlsAndJournal(t *testing.T) {
	bus := NewBus()
	events := bus.Subscribe(64)
	defer bus.Close()
	r := &Runner{bus: bus}
	if err := r.Control(ControlCommand{Action: "max-reviews", Value: "2"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var callers sync.WaitGroup
	start := make(chan struct{})
	for range 16 {
		callers.Go(func() {
			<-start
			if err := r.Control(ControlCommand{Action: "max-reviews", Value: "2"}); err != nil &&
				!errors.Is(err, errControlsFinished) {
				t.Error(err)
			}
		})
	}
	callers.Go(func() {
		<-start
		r.Run(ctx)
	})
	close(start)

	deadline := time.After(5 * time.Second)
	var end bool
	for !end {
		select {
		case event := <-events:
			end = event.Kind == EvRunEnd
		case <-deadline:
			t.Fatal("missing run-end event")
		}
	}
	if !r.ControlsFinished() {
		t.Error("run-end event arrived before controls closed")
	}
	for _, command := range []ControlCommand{
		{Action: "max-reviews", Value: "3"},
		{Action: "agent-add", Value: "claude"},
		{Action: "timeout", Value: "1m"},
		{Action: "jobs", Value: "2"},
		{Action: "reset"},
	} {
		if err := r.Control(command); !errors.Is(err, errControlsFinished) {
			t.Errorf("control %q after run end: %v", command.Action, err)
		}
	}
	if _, err := r.ExportControls(); !errors.Is(err, errControlsFinished) {
		t.Errorf("export after run end: %v", err)
	}
	callers.Wait()
	bus.Close()
	for event := range events {
		t.Errorf("late event after run end: %+v", event)
	}
	_, _, handoff := r.ControlHandoff(false)
	if handoff.MaxReviews == nil || *handoff.MaxReviews != 2 {
		t.Fatalf("a late control changed completed state: %+v", handoff)
	}
}

func TestRunEndWaitsForControlProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	bus := NewBus()
	events := bus.Subscribe(16)
	defer bus.Close()
	progress, release := make(chan struct{}), make(chan struct{})
	var r *Runner
	r = &Runner{bus: bus, cfg: Config{OnProgress: func() {
		r.ControlHandoff(false)
		close(progress)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}}
	applied := make(chan error, 1)
	go func() { applied <- r.Control(ControlCommand{Action: "max-reviews", Value: "2"}) }()
	select {
	case <-progress:
	case <-ctx.Done():
		t.Fatal("control did not reach its progress callback")
	}

	stopped, stop := context.WithCancel(ctx)
	stop()
	done := make(chan struct{})
	go func() {
		r.Run(stopped)
		close(done)
	}()

	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for !r.ControlsFinished() {
		select {
		case <-poll.C:
		case <-ctx.Done():
			t.Fatal("run did not close admission while waiting for progress")
		}
	}
	select {
	case <-done:
		t.Error("runner returned before the admitted control's progress callback")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("runner did not finish after progress completed")
	}
	if err := <-applied; err != nil {
		t.Fatal(err)
	}
	bus.Close()
	var last Event
	for last = range events {
	}
	if last.Kind != EvRunEnd {
		t.Fatalf("last event = %s, want run-end", last.Kind)
	}
}
