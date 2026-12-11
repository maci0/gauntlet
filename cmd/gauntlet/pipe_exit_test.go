// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/report"
)

// A write failure after the incomplete-listing note must be the one the
// JSON envelope names: the envelope is the last stderr line, and naming the
// shortfall there while the line above it reports the broken pipe sends a
// consumer to the wrong failure.
func TestRunsJSONEnvelopeNamesTheWriteFailureNotTheShortfall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	id := "20260102T150405Z-1"
	j, err := journal.Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(journal.Summary{Start: at, End: at.Add(time.Minute), Dirs: []string{"/tmp/proj"}}); err != nil {
		t.Fatal(err)
	}
	cutJournalTail(t, id)

	resetExit()
	exitState.json = true
	code, diagnostic := captureStderrFor(t, func() int {
		return cmdRunsAt(&failWriter{remaining: 0}, report.Palette{}, 10, 0, nil, "", true)
	})
	if code != exitFail {
		t.Fatalf("exit %d, want %d", code, exitFail)
	}
	note := diagnostic
	if !strings.Contains(note, "run listing is incomplete") ||
		!strings.Contains(note, "cannot write the run listing: "+io.ErrClosedPipe.Error()) {
		t.Fatalf("both prose failures belong on stderr, got %q", note)
	}
	_, extra := captureStderrFor(t, func() int {
		writeExitEnvelope(code)
		return code
	})
	note += extra
	last := note[strings.LastIndex(strings.TrimSpace(note), "\n")+1:]
	var env struct {
		Error struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(last), &env); err != nil {
		t.Fatalf("envelope is not one JSON object: %v\n%s", err, note)
	}
	if env.Error.Kind != "failed" || !strings.HasPrefix(env.Error.Message, "cannot write the run listing:") {
		t.Fatalf("envelope names %q, want the write failure", env.Error.Message)
	}
}

// show, resume, and schema peel their one word before Parse. A word typed
// before --help or --version is a positional like any other command's
// leftover, so it gets the same help-topic and stray-argument rules the
// non-peeling commands get. Without it `show RUN --help` printed the
// screen over a request no other command accepts.
func TestPeeledWordHonorsHelpAndVersionRules(t *testing.T) {
	for _, argv := range [][]string{
		{"show", "20260102T150405Z-1", "--help"},
		{"show", "20260102T150405Z-1", "--version"},
		{"show", "20260102T150405Z-1", "-V"},
		{"resume", "20260102T150405Z-1", "--help"},
		{"resume", "20260102T150405Z-1", "--version"},
		{"show", "--help", "20260102T150405Z-1"},
		{"schema", "bogus", "--help"},
		{"schema", "doctor", "--version"},
	} {
		if _, err := parseFlags(argv); err == nil {
			t.Errorf("%v: want a usage error, got success", argv)
		} else if err == errHelp {
			t.Errorf("%v: want a usage error, got the help screen", argv)
		}
	}
	// A second bare word is a stray argument everywhere, including under
	// --help and --version, which win over the other leftovers.
	for _, argv := range [][]string{
		{"show", "20260102T150405Z-1", "more"},
		{"show", "20260102T150405Z-1", "more", "--help"},
		{"show", "20260102T150405Z-1", "more", "--version"},
		{"resume", "20260102T150405Z-1", "more"},
		{"schema", "doctor", "more"},
	} {
		if _, err := parseFlags(argv); err == nil {
			t.Errorf("%v: want a usage error, got success", argv)
		}
	}
	// The peeling itself is unchanged: the word before the flags is still
	// the id, and a bare help or version request still answers.
	for _, argv := range [][]string{
		{"show", "--help"},
		{"show", "--version"},
		{"schema", "doctor", "--help"},
		{"schema", "doctor"},
		{"show", "20260102T150405Z-1"},
	} {
		o, err := parseFlags(argv)
		// Exact expectations per argv, not "success or help": a regression
		// that turned --help into a plain success (or a bare id into errHelp)
		// passed the permissive check while printing the wrong screen.
		switch strings.Join(argv, " ") {
		case "show --help", "schema doctor --help":
			if err != errHelp {
				t.Errorf("%v: want the help screen (errHelp), got %v", argv, err)
			}
		case "show --version", "schema doctor", "show 20260102T150405Z-1":
			if err != nil {
				t.Errorf("%v: want success, got %v", argv, err)
			}
		}
		if o != nil && o.command == "show" && o.showRun != "" && o.showRun != "20260102T150405Z-1" {
			t.Errorf("%v: showRun %q", argv, o.showRun)
		}
	}
}
