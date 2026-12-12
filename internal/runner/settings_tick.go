// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import "strconv"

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
	resume, next := s.timedActions(r.now(), jobs, low, known)
	if resume {
		if err := r.Control(ControlCommand{Action: "resume"}); err != nil {
			r.log("Scheduled resume: %v", err)
		}
	}
	if next != jobs {
		if err := r.Control(ControlCommand{Action: "jobs", Value: strconv.Itoa(next)}); err != nil {
			r.log("Temporary jobs limit: %v", err)
			return
		}
		s.mu.Lock()
		s.lastJobs = next
		if next == s.baseJobs {
			s.lastJobs = 0
		}
		s.mu.Unlock()
	}
}
