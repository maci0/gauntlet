// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strconv"
	"strings"
	"testing"
)

// buildWebArgv clamps --jobs to the advertised CPU count as a boundary a
// direct API caller cannot bypass (its own comment). The flag parser
// refuses --jobs above maxJobs (64), and availableCPUs caps the
// advertised count at maxJobs in production, but the argv builder itself
// must not emit a count the parser refuses when the CPU ceiling it is
// handed is larger (or unset, 0): the preview would show a command
// Launch then rejects with the parser's error instead of the clamped run.
func TestBuildWebArgvClampsJobsToMaxJobs(t *testing.T) {
	for _, cpus := range []int{0, 128, 1000} {
		ctx := webFixture()
		ctx.CPUs = cpus
		st := webBaseState()
		st.Jobs = 1000
		argv, blocked := buildWebArgv(st, ctx)
		if blocked != "" {
			t.Fatalf("CPUs=%d blocked = %q, want none after clamp", cpus, blocked)
		}
		for i, a := range argv {
			if a == "-j" || a == "--jobs" {
				if i+1 >= len(argv) {
					t.Fatalf("CPUs=%d argv %q: -j with no value", cpus, argv)
				}
				n, err := strconv.Atoi(argv[i+1])
				if err != nil {
					t.Fatalf("CPUs=%d argv %q: -j %q not a number", cpus, argv, argv[i+1])
				}
				if n > maxJobs {
					t.Fatalf("CPUs=%d argv %q: -j %d exceeds the parser ceiling %d", cpus, strings.Join(argv, " "), n, maxJobs)
				}
				if n != maxJobs {
					t.Fatalf("CPUs=%d argv %q: -j %d, want clamped to %d", cpus, strings.Join(argv, " "), n, maxJobs)
				}
			}
		}
	}
}
