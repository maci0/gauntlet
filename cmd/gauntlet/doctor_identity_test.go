// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The doctor JSON document is the copy an operator pastes into an issue or
// hands a dashboard, so its error fields take the same identity pass as the
// agent notes: a corrupt agents.json under the home directory names the
// account in its parse error, and the state-root problem names the root
// itself. Both shorten to "~" and drop any address, the way the journal
// shortens its own copy.
func TestDoctorJSONShortensIdentityInErrorFields(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, ".gauntlet")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GAUNTLET_HOME", state)
	if err := os.WriteFile(filepath.Join(state, "agents.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := probeDoctor(nil).document()
	if doc.AgentsJSONErr == "" {
		t.Fatal("corrupt agents.json named no error")
	}
	if strings.Contains(doc.AgentsJSONErr, home) {
		t.Fatalf("agents_json_error names the account: %q", doc.AgentsJSONErr)
	}
	if !strings.Contains(doc.AgentsJSONErr, "~/.gauntlet") {
		t.Fatalf("agents_json_error = %q, want the shortened state path", doc.AgentsJSONErr)
	}
}
