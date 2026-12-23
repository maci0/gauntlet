// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"math"
	"strconv"
	"time"
)

// settingTick applies scheduled controls. Call from one scheduler goroutine,
// including while paused, with the current jobs limit and no runner locks held.
func (r *Runner) settingTick(jobs int) {
	s := &r.settings
	s.mu.Lock()
	memoryEnabled := s.memory
	s.mu.Unlock()

	var low, known bool
	if memoryEnabled && jobs > 0 {
		low, known = hostMemoryPressure()
	}
	resume, next := s.timedActions(r.now(), r.wallNow(), jobs, low, known)
	if next != jobs {
		if err := r.Control(ControlCommand{Action: "jobs", Value: strconv.Itoa(next)}); err != nil {
			r.log("Temporary jobs limit: %v", err)
		} else {
			s.mu.Lock()
			s.lastJobs = next
			if next == s.baseJobs {
				s.lastJobs = 0
			}
			s.mu.Unlock()
			// Checkpoint the applied cap together with its restoration state.
			r.progress()
		}
	}
	if resume {
		if err := r.Control(ControlCommand{Action: "resume"}); err != nil {
			r.log("Scheduled resume: %v", err)
		}
	}
}

const (
	// memoryPoll spaces the memory pressure readings. A reading only changes
	// how many workers take another review, so seconds are soon enough.
	memoryPoll = 5 * time.Second
	// wallPoll bounds how late a scheduled resume notices a stepped clock or
	// a suspended host: it names a wall instant, and timers count neither.
	wallPoll = 10 * time.Second
)

// tickDelay is the wait until a timed setting is next due, 0 when none is.
func (s *liveSettings) tickDelay(now, wallNow time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	delay := time.Duration(math.MaxInt64)
	if !s.resumeAt.IsZero() {
		delay = min(s.resumeAt.Sub(wallNow), wallPoll)
	}
	if s.jobsFor > 0 {
		delay = min(delay, s.jobsEnd.Sub(now))
	}
	if s.memory {
		delay = min(delay, memoryPoll)
	}
	if delay == math.MaxInt64 {
		return 0
	}
	return max(delay, time.Millisecond)
}

// startSettingTicks applies timed settings until the returned stop. It sleeps
// until the next one is due or a live control changes, on the run bus's
// timer: a temporary jobs limit expires on the bus clock, and a real timer
// would fire on host speed while a replay holds that clock still.
func (r *Runner) startSettingTicks(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	wake := r.settings.wakeChan()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil && !r.soft.Load() && !r.finish.Load() && !r.budgetStop.Load() {
			// A spent budget ends the run unless a live control raises it.
			var delay time.Duration
			if r.budgetExhausted() == "" {
				r.settingTick(r.workerJobs())
				delay = r.settings.tickDelay(r.now(), r.wallNow())
			}
			var due <-chan time.Time
			stop := func() {}
			if delay > 0 {
				due, stop = r.bus.timer(delay)
			}
			select {
			case <-ctx.Done():
			case <-wake:
			case <-due:
			}
			stop()
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
