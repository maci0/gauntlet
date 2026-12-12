// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

func TestDashboardEffectivePreset(t *testing.T) {
	dir := t.TempDir()
	const added = "local-review"
	if err := os.WriteFile(filepath.Join(dir, added+".md"), []byte("# Local review\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog, _, err := prompt.Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	d := &dirRun{dir: dir, set: catalog, reviews: []string{"sec-review", "doc-review", "sec-review"}}
	snapshot := runner.ControlSnapshot{
		Reviews: []runner.ControlRow{
			{ID: "doc-review", State: "enabled", Weight: 1},
			{ID: "sec-review", State: "enabled", Weight: 2, Split: 2},
			{ID: added, State: "enabled", Weight: 1},
			{ID: "test-review", State: "disabled", Weight: 1},
		},
		Agents: []runner.ControlRow{
			{ID: "claude:sonnet", Label: "claude:opus", State: "at capacity"},
			{ID: "codex", Label: "codex", State: "disabled"},
		},
		Settings: []runner.ControlRow{
			{ID: "jobs", State: "3"},
			{ID: "max-loops", Limit: 4},
			{ID: "timeout", State: "1m30s"},
			{ID: "time-budget", State: "2m0s"},
			{ID: "retries", State: "2"},
			{ID: "token-budget", State: "1000"},
		},
	}
	bin := map[string]string{"claude": os.Args[0]}
	startup := []string{"review", "-j2", "-rall", "-x", "doc", "-a", "claude:sonnet", "-1", "--suggest", "--commit", "--split", "test=2", "--timeout=30m"}
	preset, err := effectiveDashboardPreset(d, startup, bin, snapshot, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--commit", "--agents=claude:opus", "--dir=" + dir, "--jobs=3", "--max-loops=4", "--retries=2",
		"--reviews=sec-review,doc-review,sec-review," + added, "--runtime=120s",
		"--split=sec-review=2", "--timeout=90s", "--token-budget=1000",
	}
	if !slices.Equal(preset.Argv, want) {
		t.Fatalf("argv = %q, want %q", preset.Argv, want)
	}
	if _, err := effectiveDashboardPreset(d, append(slices.Clone(startup), "--append", "opaque"), bin, snapshot, true); err == nil {
		t.Fatal("saved a preset with a free-form instruction")
	}
	if _, err := effectiveDashboardPreset(d, startup, map[string]string{"claude": filepath.Join(dir, "missing")}, snapshot, false); err == nil {
		t.Fatal("exported an unavailable executable override")
	}
	if _, err := effectiveDashboardPreset(d, append(slices.Clone(startup), "--log=https://user:secret@example.test/log"), bin, snapshot, false); err == nil {
		t.Fatal("copied a command containing URL credentials")
	}
	snapshot.Reviews[0].ID = "undiscovered-review"
	if _, err := effectiveDashboardPreset(d, startup, bin, snapshot, false); err == nil {
		t.Fatal("exported an undiscovered review")
	}
}

func TestDashboardPresetSave(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GAUNTLET_HOME", dir)
	preset := dashboardPreset{Cwd: dir, Argv: []string{"--reviews=sec-review"}}
	if err := preset.save("../outside"); err == nil {
		t.Fatal("saved a preset with a traversal name")
	}
	if err := preset.save("security"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "presets", "security.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var saved dashboardPreset
	if err := json.Unmarshal(data, &saved); err != nil || saved.Cwd != dir || !slices.Equal(saved.Argv, preset.Argv) {
		t.Fatalf("saved %s, decode error %v", data, err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("preset mode = %v", info.Mode().Perm())
	}
}

func TestDashboardCopyCommandQuotesShellArguments(t *testing.T) {
	preset := dashboardPreset{Cwd: t.TempDir(), Argv: []string{"--append=it's literal: $(exit 8) \"*; $HOME\""}}
	var out bytes.Buffer
	if err := preset.copyTo(&out); err != nil {
		t.Fatal(err)
	}
	payload, ok := strings.CutPrefix(out.String(), "\x1b]52;c;")
	payload, terminated := strings.CutSuffix(payload, "\x1b\\")
	if !ok || !terminated {
		t.Fatalf("clipboard sequence = %q", out.String())
	}
	command, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "gauntlet() { printf '%s' \"$1\"; }; "+string(command))
	got, err := cmd.Output()
	if err != nil || string(got) != preset.Argv[0] {
		t.Fatalf("copied command yielded %q, err %v", got, err)
	}
}

func TestDashboardControlsRejectAmbiguousDirectory(t *testing.T) {
	controls := dashboardControls{runs: []*dirRun{{dir: "first"}, {dir: "second"}}}
	if err := controls.apply(runner.ControlCommand{Action: "reset"}); err == nil || !strings.Contains(err.Error(), "single directory") {
		t.Fatalf("reset with multiple directories: %v", err)
	}
	snapshot := controls.snapshot()
	if len(snapshot.Reviews) != 0 || len(snapshot.Settings) != 1 || snapshot.Settings[0].State != "unavailable" {
		t.Fatalf("misleading multi-directory controls: %+v", snapshot)
	}
}
