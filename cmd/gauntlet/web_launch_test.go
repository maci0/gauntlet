// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// launchWebRun starts a run of dir from the page, with claudeScript as its one
// agent, and returns the server and a function that waits for the run's exit
// code.
func launchWebRun(t *testing.T, dir, claudeScript string, change func(*webState)) (base, token string, exited func() int) {
	t.Helper()
	freshWebRun(t)
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "claude"), claudeScript)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	base, token, srv := startWebTestServer(t, dir)
	st := webState{Dir: dir, Once: true, Jobs: 1, SelectedAgents: []webAgentSel{{Tool: "claude"}}}
	change(&st)
	body, err := json.Marshal(map[string]any{"state": st})
	if err != nil {
		t.Fatal(err)
	}
	if status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs", token, body); status != http.StatusAccepted {
		t.Fatalf("launch = %d %s, want 202", status, env.Msg)
	}
	return base, token, func() int {
		t.Helper()
		waitFor(t, "the run's end", func() bool {
			srv.mu.Lock()
			defer srv.mu.Unlock()
			return !srv.running
		})
		return *webRun.lastCode
	}
}

// An agent that suggests reviews can take minutes, and the page's Stop was
// refused until it had answered.
func TestWebStopReachesARunThatIsStillChoosingReviews(t *testing.T) {
	dir, _ := gitRepo(t, "package main\n")
	started := filepath.Join(t.TempDir(), "started")
	base, token, exited := launchWebRun(t, dir, "#!/bin/sh\n: > '"+started+"'\nexec sleep 30",
		func(st *webState) { st.SuggestOn, st.SuggestAgent = true, "claude" })
	waitFor(t, "the suggester's start", func() bool {
		_, err := os.Stat(started)
		return err == nil
	})
	if status, env, _ := webDo(t, http.MethodPost, base+"/api/v1/runs/current/stop", token, []byte("{}")); status != http.StatusOK {
		t.Errorf("stop = %d %s, want 200", status, env.Msg)
	}
	if code := exited(); code != exitInterrupted {
		t.Errorf("exit code %d, want %d", code, exitInterrupted)
	}
}

// The page knew only the exit code; the reason went to the server's terminal.
func TestWebRunThatCannotStartSaysWhy(t *testing.T) {
	dir, _ := gitRepo(t, "package main\n")
	lock, err := runner.Acquire(runner.LockPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	base, token, exited := launchWebRun(t, dir, "#!/bin/sh\nexit 1", func(*webState) {})
	if code := exited(); code != exitLocked {
		t.Fatalf("exit code %d, want %d", code, exitLocked)
	}
	_, env, _ := webDo(t, http.MethodGet, base+"/api/v1/runs/current", token, nil)
	var current struct{ LastError string }
	if err := json.Unmarshal(env.Data, &current); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(current.LastError, "already running here") {
		t.Errorf("the page is told %q, want that another run holds the directory", current.LastError)
	}
}
