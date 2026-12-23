// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// TestSettingsTickUsesBusTimer pins the determinism seam: timedActions
// decides jobs-for expiry from the run bus clock (r.now()), so the wait for
// it must be armed on the same bus timer. A real timer here fired decisions
// on host speed while the clock they read was frozen in a replay: two seeded
// runs could restore jobs at different simulated instants depending on
// machine speed. The fake After records every arm and fires only when the
// test advances simulated time.
func TestSettingsTickUsesBusTimer(t *testing.T) {
	var now atomic.Value
	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	now.Store(base)
	bus := NewBus()
	bus.SetClock(func() time.Time { return now.Load().(time.Time) })

	var mu sync.Mutex
	var pending []chan time.Time
	var armed atomic.Int64
	bus.SetAfter(func(d time.Duration) (<-chan time.Time, func()) {
		if d != time.Second {
			t.Errorf("settings tick armed %v timer, want the second jobs-for has left", d)
		}
		ch := make(chan time.Time, 1)
		mu.Lock()
		pending = append(pending, ch)
		mu.Unlock()
		armed.Add(1)
		return ch, nil
	})
	fire := func() {
		mu.Lock()
		chans := pending
		pending = nil
		mu.Unlock()
		for _, ch := range chans {
			ch <- now.Load().(time.Time)
		}
	}
	waitArmed := func(want int64) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for armed.Load() < want && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if armed.Load() < want {
			t.Fatalf("bus.After armed %d times, want >=%d: settings tick not on bus timer", armed.Load(), want)
		}
	}

	r := &Runner{cfg: Config{Jobs: 4}, bus: bus, st: NewStats(base, nil)}
	applySetting(t, r, "jobs-for", "2@1s")
	stop := r.startSettingTicks(t.Context())
	defer stop()

	// The first pass runs immediately and caps jobs, which wakes a second.
	waitArmed(2)
	fire() // a timer that beats the clock re-arms
	waitArmed(3)
	if got := r.workerJobs(); got != 2 {
		t.Fatalf("temporary jobs = %d, want 2 before simulated expiry", got)
	}

	// Advance simulated clock past jobsEnd and fire the armed tick: the
	// decision must follow simulated time, with no real wait. Once
	// jobs-for expires and jobs restores, no further timer is armed.
	now.Store(base.Add(2 * time.Second))
	before := armed.Load()
	fire()
	deadline := time.Now().Add(5 * time.Second)
	for r.workerJobs() != 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := r.workerJobs(); got != 4 {
		t.Fatalf("jobs after simulated expiry = %d, want 4", got)
	}
	if got := armed.Load(); got != before {
		t.Fatalf("bus.After armed %d times after expiry, want %d (idle should park)", got, before)
	}
}

// TestSettingsTickIdleDoesNotPoll verifies that an idle run with no timed
// actions or memory monitoring arms zero bus timers, wakes immediately when a
// timed setting is installed via Control, and stops arming timers once cleared.
func TestSettingsTickIdleDoesNotPoll(t *testing.T) {
	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	bus := NewBus()
	bus.SetClock(func() time.Time { return base })

	var armed atomic.Int64
	bus.SetAfter(func(d time.Duration) (<-chan time.Time, func()) {
		armed.Add(1)
		return make(chan time.Time, 1), nil
	})

	r := &Runner{cfg: Config{Jobs: 4}, bus: bus, st: NewStats(base, nil)}
	stop := r.startSettingTicks(t.Context())
	defer stop()

	// Give the goroutine time to settle into idle parking; zero timers armed.
	time.Sleep(20 * time.Millisecond)
	if got := armed.Load(); got != 0 {
		t.Fatalf("idle settings tick armed %d timers, want 0", got)
	}

	// Installing a timed action wakes the goroutine and arms a bus timer.
	applySetting(t, r, "jobs-for", "2@1s")
	deadline := time.Now().Add(5 * time.Second)
	for armed.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := armed.Load(); got < 1 {
		t.Fatalf("jobs-for did not wake settings tick: armed=%d", got)
	}
	if got := r.workerJobs(); got != 2 {
		t.Fatalf("temporary jobs = %d, want 2", got)
	}

	// Clearing jobs-for wakes the goroutine to restore jobs and park again.
	applySetting(t, r, "jobs-for", "0")
	deadline = time.Now().Add(5 * time.Second)
	for r.workerJobs() != 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := r.workerJobs(); got != 4 {
		t.Fatalf("restored jobs after jobs-for 0 = %d, want 4", got)
	}
}

// A timed setting costs one timer per deadline, not a poll. The wall poll is
// what still catches a clock stepped past a scheduled resume.
func TestSettingsTickSleepsUntilTheNextDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		value        func(now time.Time) string
		arms         int
	}{
		{"jobs-for", "jobs-for", func(time.Time) string { return "2@1h" }, 2},
		{"resume-at", "resume-at", func(now time.Time) string { return now.Add(time.Hour).Format(time.RFC3339) }, int(time.Hour/wallPoll) + 2},
		{"memory-pressure", "memory-pressure", func(time.Time) string { return "on" }, int(time.Hour/memoryPoll) + 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var armed atomic.Int64
				bus := NewBus()
				bus.SetAfter(func(d time.Duration) (<-chan time.Time, func()) {
					armed.Add(1)
					return realTimer(d)
				})
				r := &Runner{cfg: Config{Jobs: 4}, bus: bus, st: NewStats(time.Now(), nil)}
				applySetting(t, r, "pause", "")
				applySetting(t, r, tc.action, tc.value(time.Now()))
				stop := r.startSettingTicks(t.Context())
				defer stop()
				time.Sleep(time.Hour)
				synctest.Wait()
				if got := armed.Load(); got > int64(tc.arms) {
					t.Errorf("armed %d timers in an hour, want at most %d", got, tc.arms)
				}
				if r.live.paused == (tc.action == "resume-at") {
					t.Errorf("paused = %v after %s", r.live.paused, tc.action)
				}
			})
		})
	}
}

func TestScheduledResumeNoticesASteppedWallClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var step atomic.Int64
		r := &Runner{cfg: Config{Jobs: 4}, bus: NewBus(), st: NewStats(time.Now(), nil),
			wallClock: func() time.Time { return time.Now().Add(time.Duration(step.Load())) }}
		applySetting(t, r, "pause", "")
		applySetting(t, r, "resume-at", time.Now().Add(8*time.Hour).Format(time.RFC3339))
		stop := r.startSettingTicks(t.Context())
		defer stop()
		time.Sleep(time.Minute)
		step.Store(int64(9 * time.Hour))
		time.Sleep(wallPoll)
		synctest.Wait()
		if r.live.paused {
			t.Fatal("the run is still paused after the wall clock passed its resume")
		}
	})
}

// A reset that lands on the job count a temporary limit had applied leaves
// nothing to restore, so the controls can be exported again.
func TestTimedJobsBaselineClearsAtTheSameCount(t *testing.T) {
	s := &liveSettings{baseJobs: 2, lastJobs: 2}
	if _, next := s.timedActions(time.Now(), time.Now(), 2, false, false); next != 2 || s.lastJobs != 0 {
		t.Fatalf("next = %d with lastJobs %d, want 2 and nothing left to restore", next, s.lastJobs)
	}
}
