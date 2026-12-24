// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// Run again starts the last run's argv, whatever the form or the review list
// would build today, behind the refusals Start has. The ledger answers for a
// launch, as in TestWebLaunchIdempotencyKeyReplaysTheLaunch, so none happens.
func TestWebRelaunchStartsTheLastCommand(t *testing.T) {
	webTestAgent(t)
	freshWebRun(t)
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	base, token, srv := startWebTestServer(t, dir)
	again := func(key string, argv ...string) (int, string) {
		t.Helper()
		body, _ := json.Marshal(map[string][]string{"argv": argv})
		req := httptest.NewRequest(http.MethodPost, base+"/api/v1/runs/current/again", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		srv.routes().ServeHTTP(w, req)
		var env webTestEnvelope
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return w.Code, env.Msg
	}
	if status, msg := again("again"); status != http.StatusConflict {
		t.Fatalf("with no run to repeat = %d %q, want 409", status, msg)
	}

	// The review is not one this repository has now, so the form no longer
	// builds this command.
	argv := []string{"-C", dir, "-r", "gone", "-j", "2", "--once", "--hot-reload=false"}
	webRun.start(argv, runner.NewPauseGate(), time.Now())
	webRun.finish(0, "", time.Now())
	srv.mu.Lock()
	srv.launched = webState{Dir: dir, Once: true, Jobs: 2}
	srv.launches.record("again", fingerprintArgv(argv), http.StatusAccepted, []byte(`{"msg":"replayed"}`))
	srv.mu.Unlock()
	if status, msg := again("again", argv...); status != http.StatusAccepted || msg != "replayed" {
		t.Fatalf("the last run's command = %d %q, want its launch", status, msg)
	}
	if status, msg := again("again", "-C", dir, "--once"); status != http.StatusConflict || !strings.Contains(msg, "last run") {
		t.Fatalf("another command = %d %q, want 409", status, msg)
	}

	if err := os.WriteFile(filepath.Join(dir, "edited.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "edited.txt")
	if status, msg := again("again", argv...); msg != "replayed" {
		t.Fatalf("a retry after the run left the tree edited = %d %q, want its launch", status, msg)
	}
	if status, msg := again("new", argv...); status != http.StatusBadRequest || !strings.Contains(msg, "clean tree") {
		t.Fatalf("two workers on an edited tree = %d %q, want Start's refusal", status, msg)
	}
}
