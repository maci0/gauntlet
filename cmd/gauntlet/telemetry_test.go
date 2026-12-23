// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/telemetry"
)

// The runner warns while an agent without a session transcript runs, so only
// the outcome it gives for the attempt may take the review out of the gauge.
func TestReviewsInFlightFollowTheRunnersAttempts(t *testing.T) {
	repo, scripts := t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	bin := filepath.Join(scripts, "agent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ -e \"$0.ran\" ] || { : > \"$0.ran\"; exit 1; }\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scripts, "a-review.md"), []byte("Your goal is to test.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _, err := prompt.Discover(t.Context(), scripts, scripts)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := agent.ParseAgentCmds([]string{"one=" + bin + " {prompt}", "two=" + bin + " {prompt}"})
	if err != nil {
		t.Fatal(err)
	}
	agent.SetOverrides(defs)
	t.Cleanup(func() { agent.SetOverrides(nil) })

	bus := runner.NewBus()
	events := bus.Subscribe(256)
	r, err := runner.New(t.Context(), runner.Config{
		Dir: repo, Set: set, Reviews: []string{"a-review"}, Agents: []agent.Spec{{Tool: "one"}, {Tool: "two"}},
		Bin: map[string]string{"one": bin, "two": bin}, Timeout: time.Minute, Jobs: 1, MaxLoops: 1, RunID: "test",
	}, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(t.Context())
	bus.Close()

	free, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_ = free.Close()
	t.Setenv("OTEL_SDK_DISABLED", "false")
	t.Setenv("OTEL_METRICS_EXPORTER", "prometheus")
	t.Setenv("OTEL_EXPORTER_PROMETHEUS_PORT", strconv.Itoa(free.Addr().(*net.TCPAddr).Port))
	tel, err := telemetry.FromEnv("test")
	if err != nil {
		t.Fatal(err)
	}
	tel.Start(time.Now, func(msg string) { t.Error(msg) })
	defer tel.Close()
	client := http.Client{Timeout: 10 * time.Second}
	inFlight := func() string {
		resp, err := client.Get("http://" + addr + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		_, after, _ := strings.Cut(string(body), "\ngauntlet_reviews_in_flight ")
		n, _, _ := strings.Cut(after, "\n")
		return n
	}
	// A build without transcripts warns once a run, others once an agent.
	var got, warned []string
	for ev := range events {
		one := make(chan runner.Event, 1)
		one <- ev
		close(one)
		tel.Consume(one)
		if ev.Review != "" {
			what, _, _ := strings.Cut(ev.Text, " ")
			if what == "Warning:" {
				warned = append(warned, inFlight())
				continue
			}
			got = append(got, fmt.Sprint(ev.Kind, " ", what, " ", inFlight()))
		}
	}
	want := []string{
		"log Running 0", "review_start  1", "log FAILED: 0", "log Retrying 0",
		"log Running 0", "review_start  1", "log Done: 1", "review_end  0",
	}
	if !slices.Equal(got, want) {
		t.Errorf("reviews in flight after each event:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(warned) == 0 || slices.ContainsFunc(warned, func(n string) bool { return n != "1" }) {
		t.Errorf("reviews in flight after each warning = %q, want 1 every time", warned)
	}
}
