// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOpenCodeV2MemoizedPerBinary pins the help-probe memo: one subprocess
// per binary version, a replaced binary probed afresh, and a failed probe
// never cached.
func TestOpenCodeV2MemoizedPerBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	counter := filepath.Join(dir, "count")
	probes := func() int {
		body, err := os.ReadFile(counter)
		if err != nil {
			return 0
		}
		return strings.Count(string(body), "x\n")
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(bin, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("#!/bin/sh\necho x >> " + counter + "\necho 'provider/model#variant'\n")
	for range 2 {
		got, err := openCodeV2(context.Background(), bin, dir)
		if err != nil || !got {
			t.Fatalf("v2=%v, err=%v", got, err)
		}
	}
	if n := probes(); n != 1 {
		t.Fatalf("two probes of one binary ran the help subprocess %d times, want 1", n)
	}
	// A replaced binary is a different key even inside one process: the
	// larger script changes the size the memo keys on, so the legacy
	// spelling is probed afresh rather than answered from the old file.
	write("#!/bin/sh\n# a longer script, so the size differs\necho x >> " + counter + "\necho --variant\n")
	got, err := openCodeV2(context.Background(), bin, dir)
	if err != nil || got {
		t.Fatalf("replaced binary: v2=%v, err=%v", got, err)
	}
	if n := probes(); n != 2 {
		t.Fatalf("probes after replacement = %d, want 2", n)
	}
	// A failed probe is evidence about a moment: it is not cached, so the
	// next call probes again and a binary that works then is answered.
	write("#!/bin/sh\n# even longer, a failing script now\necho x >> " + counter + "\nexit 1\n")
	for range 2 {
		if _, err := openCodeV2(context.Background(), bin, dir); err == nil {
			t.Fatal("failing help probe accepted")
		}
	}
	if n := probes(); n != 4 {
		t.Fatalf("failed probes = %d total, want 4 (failures never cached)", n)
	}
}

// A same-size replacement stamped outside UnixNano's range must not key on
// the wrapped int64 another stamp shares: the memo keys on the time itself.
func TestOpenCodeV2KeyDistinguishesOutOfRangeMtimes(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	body := "#!/bin/sh\necho 'provider/model#variant'\n"
	stamp := func(when time.Time) {
		t.Helper()
		if err := os.WriteFile(bin, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(bin, when, when); err != nil {
			t.Fatal(err)
		}
	}
	stamped := func(when time.Time) time.Time {
		stamp(when)
		fi, err := os.Stat(bin)
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime()
	}
	before := stamped(time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC))
	after := stamped(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC))
	if before.Equal(after) {
		t.Skipf("filesystem clamped both stamps to %v", before)
	}
	keyBefore := opencodeV2Key{path: bin, size: int64(len(body)), mtime: before}
	keyAfter := opencodeV2Key{path: bin, size: int64(len(body)), mtime: after}
	if keyBefore == keyAfter {
		t.Fatalf("out-of-range mtimes %v and %v share a memo key", before, after)
	}
	gotKey, ok := openCodeV2Key(bin)
	if !ok || gotKey != keyAfter {
		t.Fatalf("openCodeV2Key = %+v, %v; want the %v stamp", gotKey, ok, after)
	}
}
