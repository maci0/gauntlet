// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Concurrent installs of one release must leave the same state as sequential
// ones: the new binary installed and the binary it replaced kept for
// rollback. Without the install lock, a second installer could copy the
// first's freshly renamed binary into the rollback copy, pairing the new
// binary with a rollback to itself.
func TestApplyConcurrentLeavesRollbackCopyAlone(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	h := sha256.Sum256(payload)
	_, rel := releaseServer(t, payload, hex.EncodeToString(h[:]))

	dir := t.TempDir()
	target := filepath.Join(dir, "gauntlet")
	old := []byte("#!/bin/sh\necho old\n")
	if err := os.WriteFile(target, old, 0o755); err != nil {
		t.Fatal(err)
	}

	const installers = 8
	var wg sync.WaitGroup
	errs := make(chan error, installers)
	for range installers {
		wg.Go(func() {
			_, err := applyTo(context.Background(), rel, target)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent install: %v", err)
		}
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(payload) {
		t.Fatalf("installed %q, want the release", body)
	}
	kept, err := os.ReadFile(target + PreviousSuffix)
	if err != nil {
		t.Fatalf("the rollback copy was dropped: %v", err)
	}
	if string(kept) != string(old) {
		t.Fatalf("rollback copy is %q, want the binary the install replaced", kept)
	}
	if err := VerifyPrevious(target); err != nil {
		t.Fatalf("rollback copy does not verify: %v", err)
	}
}
