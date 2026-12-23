// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// journalPath is where runID's journal is, or where Open would file it.
func journalPath(runID string) string {
	if p, ok, err := locateRun(runID); err == nil && ok {
		return p
	}
	return filepath.Join(runsDir(), shardFromRunID(runID), runID+".jsonl")
}

// quarantine moves one journal into pruned/ the way a prune's batch does.
func quarantine(runID, path string) error {
	q := newQuarantiner()
	if err := q.move(runID, path); err != nil {
		return err
	}
	return q.sync()
}

// journalIdle asks probeJournal its question and releases the answer.
func journalIdle(path string) (bool, error) {
	f, idle, err := probeJournal(path)
	if f != nil {
		err = errors.Join(err, f.Close())
	}
	return idle, err
}

// limitDescriptors lowers this process's soft descriptor limit until the test
// ends. A test that needs descriptors to run out must lower it first: the
// default limit equals the hard one under the Go runtime, and a test binary
// that opens that many files can take every descriptor the system has.
func limitDescriptors(t *testing.T, n uint64) {
	t.Helper()
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &was); err != nil {
		t.Fatal(err)
	}
	low := was
	low.Cur = min(was.Cur, n)
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &low); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &was); err != nil {
			t.Error(err)
		}
	})
}

// exhaustDescriptors leaves this process no free descriptor until the test
// ends, so its next open fails with EMFILE.
func exhaustDescriptors(t *testing.T) {
	t.Helper()
	limitDescriptors(t, 256)
	for {
		f, err := os.Open(os.DevNull)
		if errors.Is(err, syscall.EMFILE) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
	}
}
