// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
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
