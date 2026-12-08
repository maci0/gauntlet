// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A speed figure (a benchmark, a timing, a profile) is only the program's
// speed in the mode a release ships. The race detector and coverage
// instrumentation change both the code compiled and the time it takes, so
// a figure taken under either cannot stand beside a release number. The
// sanctioned shapes are the short named list below: the instrumented test
// and coverage gates (which claim no speed), the shipped build itself, and
// the one bench target, which must stay plain. Any such `go test` line
// anywhere in the Makefile (comments excluded below) that carries
// -bench, -cpuprofile, or -memprofile must carry no instrumentation, or
// the gate fails naming the line.
func TestMakefileSpeedFiguresRunInShippedMode(t *testing.T) {
	text := makefileText(t)
	// Commands apart from the named list: Makefile recipes and comments
	// only, so the guard reads the same lines a reader does.
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.Contains(line, "go test") && !strings.Contains(line, "$(GO) test") && !strings.Contains(line, "`go test") {
			continue
		}
		if !strings.Contains(line, "-bench") && !strings.Contains(line, "-cpuprofile") && !strings.Contains(line, "-memprofile") {
			continue
		}
		if strings.Contains(line, "-race") || strings.Contains(line, "-cover") {
			t.Errorf("speed figure taken under instrumentation in the Makefile; benchmarks run in the shipped mode (make bench), instrumented gates claim no speed:\n%s", line)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dryRun := func(target string, args ...string) string {
		t.Helper()
		argv := append([]string{"--no-print-directory", "--dry-run", target}, args...)
		cmd := exec.CommandContext(ctx, "make", argv...)
		cmd.Dir = moduleRoot(t)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make --dry-run %s: %v\n%s", target, err, out)
		}
		return string(out)
	}

	// bench is the shipped-mode runner: no detector, no coverage, the
	// Makefile's tags, and the named package only.
	bench := dryRun("bench", "PKG=./internal/journal")
	if !strings.Contains(bench, "-bench") {
		t.Fatalf("make bench takes no benchmark:\n%s", bench)
	}
	if strings.Contains(bench, "-race") || strings.Contains(bench, "-cover") {
		t.Fatalf("make bench instruments the code it times:\n%s", bench)
	}
	if !strings.Contains(bench, "-tags sqlite") {
		t.Fatalf("make bench dropped the build tags, so it times a configuration nothing ships:\n%s", bench)
	}
	if !strings.Contains(bench, "internal/journal") {
		t.Fatalf("make bench ignored PKG:\n%s", bench)
	}
	// A one-iteration bench reports one noisy sample of process-start
	// overhead as ns/op: no warm-up, no calibration, nothing a slower
	// build can be told apart by. The testing package's calibrated count
	// is the unit; pinning -benchtime=1x would silently restore verdicts
	// that pass and fail build noise run to run.
	if strings.Contains(bench, "-benchtime=1x") {
		t.Fatalf("make bench forces one timed iteration, so its figures carry no verdict:\n%s", bench)
	}
	// A mistyped RUN pattern selects no benchmark and go test still passes;
	// bench must refuse it the way the test targets refuse a mistyped -run,
	// or a typo reads as a green benchmark run that timed nothing. The same
	// holds with RUN unset: a package holding no benchmark at all (or only
	// benchmarks this build tag drops) must not pass as a timed run.
	benchMiss := dryRun("bench", "PKG=./internal/journal", "RUN=NoSuchBenchmarkXyz123")
	if !strings.Contains(benchMiss, "no benchmark ran in") || !strings.Contains(benchMiss, "-list 'Benchmark.*'") {
		t.Fatalf("make bench must refuse a RUN pattern that selects nothing and name how to list candidates:\n%s", benchMiss)
	}
	benchEmpty := dryRun("bench", "PKG=./internal/humanize")
	if !strings.Contains(benchEmpty, "no benchmark ran in") || !strings.Contains(benchEmpty, "-list 'Benchmark.*'") {
		t.Fatalf("make bench must refuse a package with no benchmark to show, not pass with nothing timed:\n%s", benchEmpty)
	}

	// The instrumented gates keep their instrumentation; the guard above
	// forbids only speed figures under it.
	if got := dryRun("test-pkg", "PKG=./internal/humanize"); !strings.Contains(got, "-race") {
		t.Fatalf("make test-pkg lost -race, so the gate stopped checking for races:\n%s", got)
	}
}
