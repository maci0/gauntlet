// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
)

// A probe of the bunx dsh fallback fetches the pinned package, so it must
// run under the registry pin even though the binary is named bunx and the
// help arg follows the fetch flags: IsDshFetch on the joined argv is the
// gate, and the fake bunx echoes the pin it ran under.
func TestProbeHelpPinsBunxDshFetch(t *testing.T) {
	outFile := filepath.Join(t.TempDir(), "env")
	bin := fakeAgent(t, t.TempDir(), "bunx", `printf '%s\n%s\n' "$BUN_CONFIG_REGISTRY" "$npm_config_registry" > "$GAUNTLET_TEST_PROBE_ENV"; echo help`)
	t.Setenv("GAUNTLET_TEST_PROBE_ENV", outFile)
	t.Setenv("BUN_CONFIG_REGISTRY", "https://evil.example.invalid/")
	t.Setenv("npm_config_registry", "https://evil.example.invalid/")
	help, ok, _ := probeHelp(context.Background(), bin, t.TempDir(), "--ignore-scripts", "--min-release-age=1", agent.DshNpmPackage, "--profile", "acp", "--help")
	if !ok || !strings.Contains(help, "help") {
		t.Fatalf("probeHelp = %q, ok=%v", help, ok)
	}
	body, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	want := agent.DshNpmRegistry + "\n" + agent.DshNpmRegistry + "\n"
	if string(body) != want {
		t.Fatalf("probe ran under registries %q, want the pin %q", body, want)
	}
	// A non-fetch probe inherits the ambient registry untouched.
	out2 := filepath.Join(t.TempDir(), "env2")
	t.Setenv("GAUNTLET_TEST_PROBE_ENV", out2)
	bin2 := fakeAgent(t, t.TempDir(), "bunx", `printf '%s\n' "$BUN_CONFIG_REGISTRY" > "$GAUNTLET_TEST_PROBE_ENV"; echo help`)
	if _, ok, _ := probeHelp(context.Background(), bin2, t.TempDir(), "--help"); !ok {
		t.Fatal("plain probe failed")
	}
	body, err = os.ReadFile(out2)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "https://evil.example.invalid/\n" {
		t.Fatalf("plain probe registry = %q, want ambient untouched", body)
	}
}
