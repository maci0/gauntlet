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
			{ID: "claude:sonnet", Label: "claude:opus", State: "at capacity", Weight: 1},
			{ID: "codex", Label: "codex", State: "disabled"},
		},
		Settings: []runner.ControlRow{
			{ID: "jobs", Limit: 3},
			{ID: "max-loops", Limit: 4},
			{ID: "timeout", State: "1m30s"},
			{ID: "time-budget", State: "2m0s"},
			{ID: "retries", State: "2"},
			{ID: "token-budget", State: "1000"},
		},
	}
	bin := map[string]string{"claude": os.Args[0]}
	startup := []string{"review", "-j2", "-rall", "-x", "doc", "-a", "claude:sonnet", "-1", "--suggest", "-y", "--commit", "--split", "test=2", "--timeout=30m"}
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
	if err := preset.validate(); err != nil {
		t.Fatalf("effective preset cannot be reused: %v", err)
	}
	snapshot.Agents[1].State, snapshot.Agents[1].Weight = "enabled", 2
	bin["codex"] = os.Args[0]
	if _, err := effectiveDashboardPreset(d, startup, bin, snapshot, false); err == nil || !strings.Contains(err.Error(), "unequal agent weights") {
		t.Fatalf("export of unequal agent weights returned %v", err)
	}
	snapshot.Agents[1].Weight = 1
	snapshot.Agents[1].Limit = 2
	if _, err := effectiveDashboardPreset(d, startup, bin, snapshot, false); err == nil || !strings.Contains(err.Error(), "per-agent limits") {
		t.Fatalf("export of a per-agent limit returned %v", err)
	}
	snapshot.Agents[1].State = "disabled"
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
	preset := dashboardPreset{Cwd: dir, Argv: []string{"--reviews=sec-review", "--dir=" + dir, "--agents=claude"}}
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

func TestDashboardPresetLoadAndConfirm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	preset := dashboardPreset{Cwd: dir, Argv: []string{
		"--dir=" + dir, "--reviews=sec-review,sec-review", "--agents=claude", "--once", "--tui",
	}}
	if err := preset.save("security"); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := runUnattended(t, []string{"review", "--preset", "security", "--dry-run"}); code != exitOK || !strings.Contains(out, "sec-review") {
		t.Fatalf("preset dry run exited %d, stdout %q, stderr %q", code, out, stderr)
	}
	if code, _, stderr := runUnattended(t, []string{"--preset=security", "--tui=false"}); code != exitUsage || !strings.Contains(stderr, "requires --yes") {
		t.Fatalf("unconfirmed preset exited %d, stderr %q", code, stderr)
	}
	o, err := parseFlags([]string{"--preset=security", "--tui=false", "--yes"})
	if err != nil || !o.yes || o.tui || !slices.Equal(o.resolvedDirs, []string{dir}) ||
		o.reviews != "sec-review,sec-review" || slices.Contains(o.presetArgv, "--preset=security") {
		t.Fatalf("confirmed preset options: %+v, error %v", o, err)
	}
}

func TestDashboardPresetRejectsUntrustedData(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GAUNTLET_HOME", dir)
	preset := dashboardPreset{Cwd: dir, Argv: []string{
		"--dir=" + dir, "--reviews=sec-review", "--agents=claude",
	}}
	if err := preset.save("test"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "presets", "test.json")
	for _, arg := range []string{
		"--yes", "--yolo", "--no-sandbox", "--bin=claude=/usr/bin/env", "--agent-cmd=claude=sh",
		"--usage-cmd=sh", "--append=opaque", "--push", "--stacked-prs", "--preset=test", "review",
		"--dir=$HOME", "--agents=all", "--agents=custom", "--reviews=suggest",
	} {
		t.Run(arg, func(t *testing.T) {
			injected := preset
			injected.Argv = append(slices.Clone(preset.Argv), arg)
			data, err := json.Marshal(injected)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadDashboardPreset("test"); err == nil {
				t.Fatal("loaded an unsupported argument")
			}
		})
	}
	if err := os.WriteFile(path, []byte(`{"cwd":"/","argv":[],"code":"echo injected"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDashboardPreset("test"); err == nil {
		t.Fatal("loaded an unknown JSON field")
	}
	if err := preset.save("test"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o664); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDashboardPreset("test"); err == nil {
		t.Fatal("loaded a shared file")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(dir, "presets", "link.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDashboardPreset("link"); err == nil {
		t.Fatal("loaded through a symlink")
	}
}
