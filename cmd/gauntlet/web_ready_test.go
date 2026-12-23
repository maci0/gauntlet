// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// The web ready line is the contract a script waits for, so a dead stdout
// must fail the command the way every other command reports an unwritable
// stdout, not serve invisibly forever on a port nobody was told about.
func TestWebReadyLineWriteFailureExits(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts *options
	}{
		{name: "json", opts: &options{command: "web", output: "json", json: true, webPort: 0, webHost: "127.0.0.1", webNoOpen: true}},
		{name: "text", opts: &options{command: "web", webPort: 0, webHost: "127.0.0.1", webNoOpen: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetExit()
			if tc.opts.wantsJSON() {
				setExitJSON()
			}
			code, diagnostic := captureStderrFor(t, func() int {
				return cmdWeb(context.Background(), &failWriter{remaining: 0}, tc.opts)
			})
			if code != exitFail {
				t.Fatalf("exit %d, want %d (diagnostic %q)", code, exitFail, diagnostic)
			}
			if !strings.Contains(diagnostic, "cannot write the web ready line:") {
				t.Fatalf("diagnostic %q does not name the write failure", diagnostic)
			}
		})
	}
}

// A run the page starts must not take the JSON error object of the server with
// it, nor name the server's exit after its own failure.
func TestARunInsideKeepsTheServersExitRecord(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	resetExit()
	t.Cleanup(resetExit)
	setExitJSON()
	var code int
	var msg string
	_, errs := captureStderrFor(t, func() int {
		code, msg = runInside([]string{"--once", "--dir", filepath.Join(t.TempDir(), "gone")})
		return 0
	})
	if code != exitUsage || !strings.Contains(msg, "no such directory") {
		t.Fatalf("runInside = %d, %q, want a usage error naming the directory", code, msg)
	}
	if strings.Contains(errs, `{"error"`) {
		t.Errorf("the run wrote the server's error object: %q", errs)
	}
	_, errs = captureStderrFor(t, func() int {
		code := failLast("web server: gone")
		writeExitEnvelope(code)
		return code
	})
	if !strings.Contains(errs, `"message":"web server: gone"`) {
		t.Errorf("the server's own failure has no error object: %q", errs)
	}
}
