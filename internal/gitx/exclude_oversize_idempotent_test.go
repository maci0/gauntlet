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

// Re-running over an oversize exclude must converge: the second call must
// not append a second copy of entries the first call already wrote. The
// capped read cannot see past maxExcludeBytes, so an oversize file's tail
// is where the entries land; treating the unread tail as "missing" on
// every run appended the pair again each time, growing the file without
// bound.
func TestExcludeOwnArtifactsConvergesOnOversizeFile(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	exclude := filepath.Join(r.Dir, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("# filler\n", maxExcludeBytes/8) // over the cap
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
			t.Fatalf("%q written %d times, want 1 on re-run over an oversize exclude", entry, n)
		}
	}
	appended := "\n# gauntlet's own scratch: per-review worktrees and the run lock\n/" + worktreeRoot + "/\n/" + LockName + "\n"
	if len(body) != len(pad)+len(appended) {
		t.Fatalf("exclude grew to %d bytes, want one append of %d", len(body), len(pad))
	}
}
