// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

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
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("no sh to stand in as the forging caller: %v", err)
	}
	// Keep the shell as parent even when it optimizes a final command into exec.
	inner := append([]string{shell, "-c", `"$@"; status=$?; exit "$status"`, "sh"}, full...)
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
