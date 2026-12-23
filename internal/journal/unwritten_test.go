// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// openedAt opens the journal of the run that started at now.
func openedAt(t *testing.T, now time.Time) *Journal {
	t.Helper()
	j, err := Open(runIDFor(now, 1), now)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// A run refused before it started recorded nothing. Its journal goes, with the
// row a listing gave it while it waited for an answer, and every other row
// stays as it was.
func TestAbandonTakesBackAnUnwrittenJournal(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	done := openedAt(t, start)
	done.Write(map[string]string{"ev": "log", "text": "x"})
	code := 0
	if err := done.Close(Summary{Args: []string{"--once"}, ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatal(err)
	}

	refused := openedAt(t, start.Add(time.Minute))
	if rows, err := Recent(10); err != nil || !slices.Equal(runIDs(rows), []string{refused.runID, done.runID}) {
		t.Fatalf("Recent = %v, %v, want both runs while the second is open", runIDs(rows), err)
	}
	if named, err := indexNamesRun(refused.runID); err != nil || !named {
		t.Fatalf("the index names the open run: %t, %v, want a row", named, err)
	}
	if err := refused.Abandon(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Lstat(refused.path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the unwritten journal is still there: %v", err)
	}
	if after, err := os.ReadFile(indexPath()); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the index is %q, %v, want %q", after, err, before)
	}
	if rows, err := Recent(10); err != nil || !slices.Equal(runIDs(rows), []string{done.runID}) {
		t.Errorf("Recent = %v, %v, want only the run that started", runIDs(rows), err)
	}
	if err := refused.Abandon(); err != nil {
		t.Errorf("a second Abandon = %v", err)
	}
}

// Abandon leaves a journal alone that holds something, lost something, was
// there before, or is in use.
func TestAbandonKeepsAJournalInUse(t *testing.T) {
	start := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	for name, use := range map[string]func(*testing.T, *Journal) *Journal{
		"an event": func(_ *testing.T, j *Journal) *Journal {
			j.Write(map[string]string{"ev": "log"})
			return j
		},
		"an event refused for its length": func(_ *testing.T, j *Journal) *Journal {
			j.Write(map[string]string{"ev": "log", "text": strings.Repeat("x", journalLineMax)})
			return j
		},
		"a second writer": func(t *testing.T, j *Journal) *Journal {
			second := openedAt(t, start)
			t.Cleanup(func() { _ = second.CloseQuiet() })
			return j
		},
		"a journal it continues": func(t *testing.T, j *Journal) *Journal {
			second := openedAt(t, start)
			j.closeFileLocked()
			return second
		},
		"another process's lock": func(t *testing.T, j *Journal) *Journal {
			f, err := os.Open(j.path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			lockWriter(f)
			return j
		},
		"an index in use": func(t *testing.T, j *Journal) *Journal {
			f, err := os.Create(indexLockPath())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
				t.Fatal(err)
			}
			return j
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			j := use(t, openedAt(t, start))
			_ = j.Abandon()
			if _, err := os.Lstat(j.path); err != nil {
				t.Errorf("the journal is gone: %v", err)
			}
		})
	}
}

// A listing that found a journal the run then took back lists the others
// without a problem to report.
func TestListingSkipsAJournalThatLeftSinceTheWalk(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	running := openedAt(t, start)
	defer running.CloseQuiet()
	refused := openedAt(t, start.Add(time.Minute))
	want, err := newestFirstN(runsDir(), 10)
	if err != nil || len(want) != 2 {
		t.Fatalf("the walk found %d journals, %v, want 2", len(want), err)
	}
	if err := refused.Abandon(); err != nil {
		t.Fatal(err)
	}
	rows, err := listRuns(want, nil)
	if err != nil || !slices.Equal(runIDs(rows), []string{running.runID}) {
		t.Fatalf("the listing = %v, %v, want only the run still going", runIDs(rows), err)
	}
	if named, err := indexNamesRun(refused.runID); err != nil || named {
		t.Errorf("the index names the refused run: %t, %v", named, err)
	}
}
