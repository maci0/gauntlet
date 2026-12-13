// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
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

func (r *Runner) startSettingTicks(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	wake := r.settings.wakeChan()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil && !r.soft.Load() && !r.finish.Load() && !r.budgetStop.Load() {
			if r.budgetExhausted() == "" {
				r.settingTick(r.workerJobs())
			}
			if !r.settings.needsPolling() {
				select {
				case <-ctx.Done():
					return
				case <-wake:
				}
				continue
			}
			// Poll on the run bus's timer, not a real ticker: timedActions
			// decides jobs expiry from r.now() (the bus clock), so a
			// real 250ms ticker would fire the decision on host speed while
			// the clock it reads is frozen or stepped in a replay. Bus.timer
			// is the same seam launch timeouts use; under a pinned clock the
			// tick waits for simulated time, under wall time it is a timer.
			// The resume-at half reads the wall clock instead: its instant
			// is a wall schedule, so only the poll cadence follows the bus.
			tick, stop := r.bus.timer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				stop()
				return
			case <-wake:
			case <-tick:
			}
			stop()
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
