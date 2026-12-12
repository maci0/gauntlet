// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// A status that reports the run as intact is the one a review that failed,
// timed out, or conflicted must not carry. A review its agent skipped does:
// its subject is not in the tree, which is nothing the run got wrong. A
// status this build does not name (one a newer binary wrote across a hot
// reload) fails too: it does not affirm the review passed, and the journal
// index already counts it in its FAILED column ("other"), so the live exit
// code must agree. The empty status does not: it is publication metadata
// recovered without an agent, excluded from the tally, not an outcome.
func TestStatusFailed(t *testing.T) {
	for _, s := range []Status{StatusFail, StatusTimeout, StatusConflict, Status("deferred")} {
		if !s.Failed() {
			t.Errorf("%s should fail the run", s)
		}
	}
	for _, s := range []Status{StatusOK, StatusSkipped, StatusInterrupted, ""} {
		if s.Failed() {
			t.Errorf("%s should not fail the run", s)
		}
	}
}

// TestBusPublishAfterClose pins the shutdown contract: the auto-update and
// hot-reload watchers can hold an event past the end of the run, and a Publish
// landing after Close must be dropped, not panic on a closed channel.
func TestBusPublishAfterClose(t *testing.T) {
	bus := NewBus()
	ch := bus.Subscribe(4)
	bus.Close()

	bus.Publish(Event{Kind: EvLog, Text: "late"})
	if _, ok := <-ch; ok {
		t.Fatal("closed bus delivered an event")
	}
}

func TestBusCloseIdempotent(t *testing.T) {
	bus := NewBus()
	ch := bus.Subscribe(1)
	bus.Close()
	bus.Close() // second close must not re-close the channels
	if _, ok := <-ch; ok {
		t.Fatal("subscription still open after a second Close")
	}
}

// TestBusSubscribeAfterClose gives a late subscriber a closed channel so its
// consumer exits instead of blocking forever.
func TestBusSubscribeAfterClose(t *testing.T) {
	bus := NewBus()
	bus.Close()
	ch := bus.Subscribe(1)
	if _, ok := <-ch; ok {
		t.Fatal("subscription to a closed bus is not closed")
	}
}

// TestBusInjectedClock pins the stamping contract: an event published without
// a timestamp gets the bus's Now when one is injected, wall time otherwise.
// Elapsed, budget, and clock-derived seeds share this same Now; see seed_test.go.
func TestBusInjectedClock(t *testing.T) {
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	bus := NewBus()
	bus.SetClock(func() time.Time { return stamp })
	ch := bus.Subscribe(1)
	bus.Publish(Event{Kind: EvLog})
	if got := <-ch; !got.Time.Equal(stamp) {
		t.Fatalf("injected clock ignored: got %v, want %v", got.Time, stamp)
	}

	plain := NewBus()
	ch = plain.Subscribe(1)
	plain.Publish(Event{Kind: EvLog})
	if got := <-ch; got.Time.IsZero() {
		t.Fatal("nil clock left the event unstamped")
	}
}

// TestBusDropsUsageWhenFull pins the droppable contract for live usage
// ticks: they are high-volume and reconstructible from the next tick, so a
// full subscriber must not stall the scheduler the way a result event would.
func TestBusDropsUsageWhenFull(t *testing.T) {
	bus := NewBus()
	ch := bus.Subscribe(1)
	bus.Publish(Event{Kind: EvUsage, Tokens: 1})
	released := make(chan struct{})
	go func() {
		bus.Publish(Event{Kind: EvUsage, Tokens: 2})
		close(released)
	}()
	// The bound is generous on purpose: a publish that blocks is the
	// failure this test exists to catch, and 10s is a scheduling delay
	// under -race on a loaded host, not a block.
	select {
	case <-released:
	case <-time.After(10 * time.Second):
		t.Fatal("usage publish blocked on a full subscriber")
	}
	got := <-ch
	if got.Kind != EvUsage || got.Tokens != 1 {
		t.Fatalf("first usage not kept: %+v", got)
	}
	select {
	case extra := <-ch:
		t.Fatalf("dropped usage was delivered: %+v", extra)
	default:
	}
}

// TestBusConcurrentClose exercises the publish/close race under the detector:
// publishers running while Close lands must either deliver or drop, never
// send into a closed channel.
func TestBusConcurrentClose(t *testing.T) {
	bus := NewBus()
	subs := make([]<-chan Event, 4)
	for i := range subs {
		subs[i] = bus.Subscribe(64)
	}

	// Non-output events block until delivered, so consumers run alongside the
	// publishers, exactly as the journal, reporter, and TUI do during a run.
	var drained sync.WaitGroup
	for _, ch := range subs {
		drained.Go(func() {
			for range ch {
			}
		})
	}

	const publishers = 8
	var started sync.WaitGroup
	started.Add(publishers)
	var wg sync.WaitGroup
	for range publishers {
		wg.Go(func() {
			bus.Publish(Event{Kind: EvLog, Text: "start"})
			started.Done()
			for i := range 200 {
				bus.Publish(Event{Kind: EvOutput, Text: "line", Repeat: i})
				bus.Publish(Event{Kind: EvLog, Text: "log"})
			}
		})
	}
	started.Wait()
	bus.Close()
	wg.Wait()
	drained.Wait()

	// After Close, new subscriptions return an already closed channel.
	ch := bus.Subscribe(1)
	if _, ok := <-ch; ok {
		t.Fatal("bus subscription after Close is not closed")
	}
	// Publishing after Close must be dropped and never panic.
	bus.Publish(Event{Kind: EvLog, Text: "after close"})
}

// A subscriber that stops draining blocks the delivery to it, and that
// delivery must not hold the bus lock: a new subscriber still gets in, and
// Close returns once the stalled subscriber has been read from.
func TestAStalledSubscriberDoesNotLockTheBus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bus := NewBus()
		stalled := bus.Subscribe(0)
		// Close waits for the delivery in flight. Drain it first, or a failure
		// before the body reads leaves Publish parked and Close parked behind it.
		defer bus.Close()
		defer func() {
			select {
			case <-stalled:
			default:
			}
		}()

		// review_end is not droppable, so this delivery waits for the reader.
		published := make(chan struct{})
		go func() {
			bus.Publish(Event{Kind: EvReviewEnd, Review: "test"})
			close(published)
		}()

		sub := make(chan struct{})
		go func() { bus.Subscribe(1); close(sub) }()
		// Both goroutines have finished or parked on a channel in this bubble.
		// A Subscribe stuck on the bus lock is not parked on one, so Wait
		// fails the test instead of passing, and a Publish that did not block
		// has closed published.
		synctest.Wait()
		select {
		case <-sub:
		default:
			t.Fatal("Subscribe blocked behind an in-flight delivery")
		}
		select {
		case <-published:
			t.Fatal("delivery to an unread subscriber did not block")
		default:
		}

		if _, ok := <-stalled; !ok {
			t.Fatal("review_end never reached the stalled subscriber")
		}
		<-published
	})
}
