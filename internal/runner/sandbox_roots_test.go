// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/gitx"
)

func TestSandboxRootsIncludeOMPState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	roots, err := sandboxRoots(procOpts{Dir: t.TempDir(), Tool: "omp"})
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(home, ".omp", "agent"))
	if err != nil || !slices.Contains(roots, want) {
		t.Fatalf("OMP state root %q, err %v, roots %q", want, err, roots)
	}
}

// An agent that clears its own state directory must not cost the run every
// later launch: a sandbox root that is missing refuses the launch.
func TestSandboxPreparesAStateDirRemovedBetweenLaunches(t *testing.T) {
	if _, ok, err := SandboxSupport(); !ok {
		t.Skipf("no filesystem sandbox on this host: %v", err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := filepath.Join(home, ".copilot")
	o := procOpts{Dir: t.TempDir(), Tool: "copilot"}
	for range 2 {
		if _, err := sandboxCommand(exec.Command("/bin/sh"), o); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(state); err != nil {
			t.Fatalf("the launch did not prepare the state directory: %v", err)
		}
	}
}

func TestSandboxRootsIncludeCopilotState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	roots, err := sandboxRoots(procOpts{Dir: t.TempDir(), Tool: "copilot"})
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(home, ".copilot"))
	if err != nil || !slices.Contains(roots, want) {
		t.Fatalf("Copilot state root %q, err %v, roots %q", want, err, roots)
	}
}

func TestSandboxRootsIncludePiFamilyState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for tool, state := range map[string]string{
		"pi":          filepath.Join(home, ".pi", "agent"),
		"prime-agent": filepath.Join(home, ".prime", "agent"),
		"feynman":     filepath.Join(home, ".feynman"),
	} {
		roots, err := sandboxRoots(procOpts{Dir: t.TempDir(), Tool: tool})
		if err != nil {
			t.Fatal(err)
		}
		want, err := filepath.EvalSymlinks(state)
		if err != nil || !slices.Contains(roots, want) {
			t.Fatalf("%s state root %q, err %v, roots %q", tool, want, err, roots)
		}
	}
}

func TestSandboxRootsIncludeZcodeState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	roots, err := sandboxRoots(procOpts{Dir: t.TempDir(), Tool: "zcode"})
	if err != nil {
		t.Fatal(err)
	}
	// zcode keeps its session store, its settings, and its login under one
	// directory; a run that cannot write there cannot start a turn.
	want, err := filepath.EvalSymlinks(filepath.Join(home, ".zcode"))
	if err != nil || !slices.Contains(roots, want) {
		t.Fatalf("zcode state root %q, err %v, roots %q", want, err, roots)
	}
}

func TestSandboxRootsIncludeOpenCodeXDGState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	configBase := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configBase)
	for _, key := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(key, t.TempDir())
	}
	roots, err := sandboxRoots(procOpts{Dir: t.TempDir(), Tool: "opencode"})
	if err != nil {
		t.Fatal(err)
	}
	config, err := filepath.EvalSymlinks(filepath.Join(configBase, "opencode"))
	if err != nil || slices.Contains(roots, config) {
		t.Fatalf("config directory %q, err %v, roots %q", config, err, roots)
	}
	for _, key := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		base, err := filepath.EvalSymlinks(os.Getenv(key))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(roots, filepath.Join(base, "opencode")) || slices.Contains(roots, base) {
			t.Errorf("%s: roots %q should grant only the opencode subdirectory", key, roots)
		}
	}
}

// A relative config base is ignored, as for the other XDG bases: the
// spec says to, and honouring it created the prepared directory inside the
// reviewed tree. The HOME fallback is prepared instead.
func TestSandboxRootsIgnoreRelativeConfig(t *testing.T) {
	for _, tc := range []struct {
		name, env, value string
	}{
		{"XDG_CONFIG_HOME", "XDG_CONFIG_HOME", "relative-config"},
		{"OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG_DIR", "custom-config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("OPENCODE_CONFIG_DIR", "")
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv(tc.env, tc.value)
			dir := t.TempDir()
			if _, err := sandboxRoots(procOpts{Dir: dir, Tool: "opencode"}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, tc.value)); !os.IsNotExist(err) {
				t.Fatalf("relative %s created a directory in the reviewed tree: %v", tc.name, err)
			}
			if _, err := os.Stat(filepath.Join(home, ".config", "opencode")); err != nil {
				t.Fatalf("HOME config fallback was not prepared: %v", err)
			}
		})
	}
}

func TestSandboxPreparesOpenCodeConfigOverride(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	override := t.TempDir()
	t.Setenv("OPENCODE_CONFIG_DIR", override)
	dir := t.TempDir()
	roots, err := sandboxRoots(procOpts{Dir: dir, Tool: "opencode"})
	if err != nil {
		t.Fatal(err)
	}
	config, err := filepath.EvalSymlinks(override)
	if err != nil || slices.Contains(roots, config) {
		t.Fatalf("config directory %q, err %v, roots %q", config, err, roots)
	}
}

func TestSandboxRootsGrantThePlatformTempDir(t *testing.T) {
	// Pin HOME: the claude state root is prepared under it, and this case
	// judges the temp grant, not whether the host's HOME is writable. Every
	// sibling case that needs a state root already pins its own.
	t.Setenv("HOME", t.TempDir())
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	// A temp directory of its own, so the test discriminates on both claimed
	// platforms. On Linux os.TempDir() is /tmp anyway, and a check against it
	// would pass against the hardcoded literal it replaced; here TMPDIR is
	// asserted, which is what macOS launchd sets to a per-user directory and
	// what the /tmp literal named wrongly.
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	want, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := sandboxRoots(procOpts{Dir: base, Tool: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(roots, want) {
		t.Fatalf("sandbox roots %q do not include the platform temp dir %q", roots, want)
	}
	// And nothing wider. /tmp is shared and world-writable, and on macOS it is
	// a symlink to /private/tmp rather than a process's own temporary
	// directory: granting it alongside TMPDIR made every sandboxed agent able
	// to reach every other user's scratch files, which is what the temp grant
	// exists to prevent.
	if shared, err := filepath.EvalSymlinks("/tmp"); err == nil && shared != want {
		if slices.Contains(roots, shared) {
			t.Fatalf("sandbox roots %q grant the shared %q as well as %q", roots, shared, want)
		}
	}
	// Every granted root is resolved and is a directory: the seatbelt profile
	// and the Landlock rule both open what they are handed.
	for _, root := range roots {
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			t.Fatalf("granted root %q is not a readable directory: %v", root, err)
		}
	}
}

// A TMPDIR naming a directory that is not there costs the run that grant and
// nothing else. os.TempDir() reads the same variable, so the path is both the
// platform temp root and the explicit TMPDIR grant appended after it:
// skipping the first and refusing the second meant one missing directory took
// down every sandboxed review on a host whose TMPDIR had been cleaned up, on
// a rule the design states as skipped rather than fatal.
func TestSandboxRootsSkipAMissingTempDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", filepath.Join(base, "no-such-tmp"))
	roots, err := sandboxRoots(procOpts{Dir: base, Tool: "claude"})
	if err != nil {
		t.Fatalf("a missing TMPDIR refused the launch: %v", err)
	}
	for _, root := range roots {
		if root == filepath.Join(base, "no-such-tmp") {
			t.Fatalf("the absent temp dir was granted, roots %q", roots)
		}
	}
}

// The temp roots are the only ones dropped rather than fatal. A missing
// --sandbox-write grant still refuses, which is what the per-root
// classification exists to keep: a count of leading optional entries would
// widen into every root after the second temp root and turn a typo into an
// agent that cannot write where the operator said it could.
func TestSandboxRootsStillRejectAMissingFatalGrant(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	missing := filepath.Join(base, "missing")
	roots, err := sandboxRoots(procOpts{Dir: base, Tool: "claude",
		SandboxWrite: []string{missing}})
	if err == nil {
		t.Fatalf("a --sandbox-write path that does not exist was granted silently: roots %q", roots)
	}
	// The refusal must name the missing grant: an unrelated failure (a
	// broken HOME state dir, say) would pass a bare err!=nil check while
	// the missing grant itself was silently dropped into the roots.
	if !strings.Contains(err.Error(), missing) {
		t.Fatalf("error %q does not name the missing grant %q", err, missing)
	}
	if slices.Contains(roots, missing) {
		t.Fatalf("the missing grant %q was returned despite the error: roots %q", missing, roots)
	}
}

func TestSandboxRootsRejectAMissingGrant(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	// An explicit --sandbox-write names a path the operator expects to be
	// writable, so a missing one refuses the launch rather than being dropped:
	// the agent would otherwise fail on its first write, mid-review.
	missing := filepath.Join(base, "missing")
	roots, err := sandboxRoots(procOpts{Dir: base, Tool: "claude",
		SandboxWrite: []string{missing}})
	if err == nil {
		t.Fatalf("a --sandbox-write path that does not exist was granted silently: roots %q", roots)
	}
	if !strings.Contains(err.Error(), missing) {
		t.Fatalf("error %q does not name the missing grant %q", err, missing)
	}
	if slices.Contains(roots, missing) {
		t.Fatalf("the missing grant %q was returned despite the error: roots %q", missing, roots)
	}
}

// TestUnresolvedFindsAMarkerStraddlingAChunk pins gitx's streaming marker
// scan to the whole-file reference it stands in for: Unresolved authorizes
// a conflict-resolution commit on a clean answer, so a marker split across
// the scan's 32 KiB chunk boundary (the overlap carry's whole job) or
// completed by a previous file's tail in the reused buffer must not read
// as resolved. Lives here because conflict resolution is sandbox-adjacent
// runner surface; the scan itself is gitx.Worktree.Unresolved.
func TestUnresolvedFindsAMarkerStraddlingAChunk(t *testing.T) {
	repo := testRepo(t)
	ctx := context.Background()
	r := &gitx.Repo{Dir: repo}
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	const chunk = 32 << 10
	const marker = "<<<<<<<"
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(wt.Dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The marker starts len(marker)-1 bytes before the first chunk end, so
	// only its first byte is in chunk 1. Only a full overlap carry finds it.
	write("straddle.go", append([]byte(strings.Repeat("x", chunk-len(marker)+1)), marker...))
	// A clean file ending in the marker's first bytes, then a file opening
	// with the marker's last byte: the reused buffer's overlap must be
	// cleared per file, or the second file gains a false marker from the
	// first file's tail. The first file on its own is clean.
	write("tail.go", append([]byte(strings.Repeat("y", chunk)), marker[:len(marker)-1]...))
	write("head.go", []byte{marker[len(marker)-1]})

	left, err := wt.Unresolved(ctx, []string{"straddle.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(left, []string{"straddle.go"}) {
		t.Fatalf("Unresolved = %q, want the chunk-straddling marker reported", left)
	}
	left, err = wt.Unresolved(ctx, []string{"tail.go", "head.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("Unresolved = %q, want no cross-file false marker from the reused buffer", left)
	}
}
