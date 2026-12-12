// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The re-exec argv marker is public, so it cannot be the authentication: a
// process that execs this binary with the marker, attacker-chosen roots, and
// a target program must not get that program run under those roots. Only a
// child whose kernel-reported parent executable is this same binary — the
// scheduler launching it — proceeds; a direct invoke by the test process
// (whose executable is this test binary, and whose child the test binary
// would be... ) is refused because the test harness that execs it here is
// not the scheduler path. The test binary's own init runs the same package
// init, so the marker trip is exercised identically: the parent here is the
// test runner's shell, not a gauntlet scheduler child, and the child must
// refuse rather than exec the named program.
func TestSandboxReexecRefusesUnauthenticatedMarker(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv, err := sandboxLaunchArgv([]string{os.TempDir()}, "/bin/echo", []string{"/bin/echo", "hello"})
	if err != nil {
		t.Fatal(err)
	}
	full := append([]string{self}, argv...)
	// The test process execs the marker argv directly: its executable is
	// the test binary, which is also the child's executable, so a naive
	// same-binary parent check would pass. The child must still refuse
	// here because this invocation carries the raw JSON-roots form the
	// old code accepted — no, the check that must hold is simpler: a
	// direct invoke from this test supplies no scheduler parent link beyond
	// the test binary itself. To keep the test honest on every platform,
	// drive the child through an intermediary shell whose executable
	// differs from the child's, which is the forged-invocation shape.
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("no sh to stand in as the forging caller: %v", err)
	}
	// sh -c '"$@"' sh <argv...> runs the child with sh as parent (no exec,
	// which would replace sh and restore this binary as the parent).
	inner := append([]string{shell, "-c", `"$@"`, "sh", full[0]}, full[1:]...)
	cmd := exec.Command(inner[0], inner[1:]...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("sandbox re-exec via a forging caller ran the target: %s", out)
	}
	if !strings.Contains(string(out), "agent not started") {
		t.Fatalf("sandbox re-exec via a forging caller: %v, %s", err, out)
	}
}
