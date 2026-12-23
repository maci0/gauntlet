// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Entries at the end of a file far longer than one read are found again, so a
// second call appends nothing.
func TestExcludeOwnArtifactsConvergesOnOversizeFile(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	exclude := filepath.Join(r.Dir, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("# filler\n", 1<<17)
	if err := os.WriteFile(exclude, []byte(pad), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.ExcludeOwnArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.ExcludeOwnArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(exclude)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"/" + worktreeRoot + "/", "/" + LockName} {
		if n := strings.Count(string(body), "\n"+entry+"\n"); n != 1 {
			t.Fatalf("%q written %d times, want 1 after a second call", entry, n)
		}
	}
	appended := "# gauntlet's own scratch: per-review worktrees and the run lock\n/" + worktreeRoot + "/\n/" + LockName + "\n"
	if len(body) != len(pad)+len(appended) {
		t.Fatalf("exclude grew to %d bytes, want one append to %d", len(body), len(pad)+len(appended))
	}
}
