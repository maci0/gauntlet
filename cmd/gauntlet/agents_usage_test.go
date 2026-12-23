// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Transcript roots are read only by a build with transcript reading; under
// notoktop an operator definition naming roots is refused outright.

//go:build !notoktop

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/toktop/agentusage"
)

// A definitions file configures a custom agent's transcript location
// (usage.roots). ResolvedRoots expands ~ and $VAR through ExpandPath before
// the transcript reader sees a root, because that reader expands neither
// $VAR nor anything else (it expands a leading ~ itself and substitutes
// {dir}). A root naming an unset variable is refused at startup, like every
// other operator path, rather than resolving to an empty segment that names
// a directory belonging to nobody.
func TestAgentsFileUsageRootExpandsEnvironmentVariables(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_TEST_ROOT", home)
	t.Setenv("GAUNTLET_HOME", home)
	// The registry is process-wide, so a definition left in it is seen by
	// every later test in this binary, under whatever environment it runs
	// with.
	t.Cleanup(func() { agent.Unregister("rootagent") })
	def := `{"rootagent":{"argv":["rootagent","-p","{prompt}"],` +
		`"usage":{"roots":["$GAUNTLET_TEST_ROOT/sessions"]}}}`
	if err := os.WriteFile(filepath.Join(home, "agents.json"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := parseFlags([]string{"doctor"}); err != nil {
		t.Fatalf("a definitions file whose usage.roots names a set variable was refused: %v", err)
	}
}

// The refusal has to arrive while parsing rather than from the transcript walk
// minutes into a run: a root that resolved to an empty segment would otherwise
// be reported as a directory that does not exist, which names the wrong thing.
func TestAgentsFileUsageRootWithUnsetVariableIsRefusedAtStartup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_TEST_ROOT", "")
	t.Setenv("GAUNTLET_HOME", home)
	// A refused file registers nothing, but a registration left by any
	// earlier run of this test's sibling under the same name would be
	// validated here instead, so clear it as it does.
	t.Cleanup(func() { agent.Unregister("rootagent") })
	def := `{"rootagent":{"argv":["rootagent","-p","{prompt}"],` +
		`"usage":{"roots":["$GAUNTLET_TEST_ROOT/sessions"]}}}`
	if err := os.WriteFile(filepath.Join(home, "agents.json"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := parseFlags([]string{"doctor"})
	if err == nil {
		t.Fatal("a definitions file whose usage.roots names an unset variable started a run")
	}
	if !strings.Contains(err.Error(), "GAUNTLET_TEST_ROOT") {
		t.Errorf("error %q does not name the variable it refused", err)
	}
}

// The transcript reader is process-wide too: a later run that defines the agent
// without a usage block was counted from the file's roots.
func TestAgentCmdDropsTheFilesTranscriptRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	t.Cleanup(func() {
		agent.Unregister("rootagent")
		agent.SetOverrides(nil)
		agentusage.UnregisterSpec("rootagent")
	})
	def := `{"rootagent":{"argv":["rootagent","{prompt}"],"usage":{"roots":["/rootagent/sessions"]}}}`
	if err := os.WriteFile(filepath.Join(home, "agents.json"), []byte(def), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		argv []string
		read bool
	}{
		{[]string{"doctor"}, true},
		{[]string{"doctor", "--agent-cmd", "rootagent=other {prompt}"}, false},
		{[]string{"doctor"}, true},
	} {
		if _, err := parseFlags(step.argv); err != nil {
			t.Fatal(err)
		}
		if got := agentusage.Supported("rootagent"); got != step.read {
			t.Errorf("%q: transcripts read = %v, want %v", step.argv, got, step.read)
		}
	}
}
