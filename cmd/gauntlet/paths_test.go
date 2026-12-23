// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/prompt"
)

func TestExpandPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	got, err := gauntlethome.ExpandPath("~" + string(os.PathSeparator) + "src")
	if err != nil || got != filepath.Join(home, "src") {
		t.Errorf("~/src expanded to %q %v", got, err)
	}
	got, err = gauntlethome.ExpandPath("~")
	if err != nil || got != "~" {
		t.Errorf("a bare ~ must be left alone, got %q %v", got, err)
	}
	got, err = gauntlethome.ExpandPath("~other/src")
	if err != nil || got != "~other/src" {
		t.Errorf("another user's home is not ours to expand: %q %v", got, err)
	}

	t.Setenv("GAUNTLET_TEST_DIR", filepath.Join(home, "env"))
	got, err = gauntlethome.ExpandPath("$GAUNTLET_TEST_DIR/sub")
	if err != nil || got != filepath.Join(home, "env", "sub") {
		t.Errorf("$VAR not expanded: %q %v", got, err)
	}
	got, err = gauntlethome.ExpandPath("/plain/path")
	if err != nil || got != "/plain/path" {
		t.Errorf("plain path changed: %q %v", got, err)
	}
}

func TestIsGlob(t *testing.T) {
	for _, p := range []string{"~/src/*", "d?r", "[ab]/x"} {
		if !isGlob(p) {
			t.Errorf("%q should need expansion", p)
		}
	}
	for _, p := range []string{"~/src", "/", "a-b_c.d", ""} {
		if isGlob(p) {
			t.Errorf("%q is a literal path, not a pattern", p)
		}
	}
}

// The two resolvers of the gauntlet state root must agree wherever a home
// exists: agents.json lives under the same root as the journal. They differ
// only when HOME is unusable, and that difference is deliberate (see
// journal.Home): the journal degrades to the working directory, while agent
// definitions refuse a working-directory pickup.
func TestStateRootAgreement(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GAUNTLET_HOME", "")
	want := filepath.Join(journal.Home(), "agents.json")
	if got := agent.CustomFilePath(); got != want {
		t.Fatalf("CustomFilePath = %q, want agents.json under the journal root (%q)", got, want)
	}

	custom := filepath.Join(t.TempDir(), "state")
	t.Setenv("GAUNTLET_HOME", custom)
	if got := journal.Home(); got != custom {
		t.Fatalf("journal.Home = %q, want GAUNTLET_HOME %q", got, custom)
	}
	if got := agent.CustomFilePath(); got != filepath.Join(custom, "agents.json") {
		t.Fatalf("CustomFilePath = %q, want agents.json under GAUNTLET_HOME", got)
	}

	// A relative GAUNTLET_HOME is made absolute once, so the root cannot come
	// to depend on the directory current when some later call reads it.
	rel := "relative-state"
	t.Setenv("GAUNTLET_HOME", rel)
	wantRel, err := filepath.Abs(rel)
	if err != nil {
		t.Fatal(err)
	}
	if got := journal.Home(); got != wantRel {
		t.Fatalf("journal.Home = %q, want the absolute form %q", got, wantRel)
	}
	if got := agent.CustomFilePath(); got != filepath.Join(wantRel, "agents.json") {
		t.Fatalf("CustomFilePath = %q, want agents.json under %q", got, wantRel)
	}
	if got := gauntlethome.StateDir(); got != filepath.Join(wantRel, "state") {
		t.Fatalf("gauntlethome.StateDir = %q, want %q", got, filepath.Join(wantRel, "state"))
	}

	// A GAUNTLET_HOME left as a tilde resolves to a literal path, and a
	// literal path beside the working directory is a state root inside the
	// tree under review. It has to be refused by the startup check, which now
	// asks the resolver rather than holding its own copy of the rule, and by
	// both resolvers with it: startup refusing what a run then journals into
	// is a misconfiguration that reads as a working setup.
	for _, value := range []string{"~", "~nosuchuser/state"} {
		t.Setenv("GAUNTLET_HOME", value)
		if _, ok := gauntlethome.Dir(); ok {
			t.Errorf("GAUNTLET_HOME %q reported a usable root, so it resolves to a directory named %q beside the tree under review", value, value)
		}
		_, err := parseFlags([]string{"--list"})
		if err == nil {
			t.Errorf("GAUNTLET_HOME %q was accepted at startup, so a run would journal into a fallback directory with no warning", value)
			continue
		}
		// The message has to name the spelling that works, or it only says the
		// value was refused.
		if !strings.Contains(err.Error(), "~"+string(os.PathSeparator)) {
			t.Errorf("error for GAUNTLET_HOME %q should name the tilde-slash spelling, got %v", value, err)
		}
	}
}

// resolveDirs turns flags into absolute directories. A quoted glob still
// expands (the shell had its chance); glob matches skip non-directories
// individually, and a glob ending with no directories is an error. A
// literal path that is missing or a file names something specific and
// must be refused.
func TestResolveDirs(t *testing.T) {
	base := t.TempDir()
	mkdir := func(name string) string {
		t.Helper()
		p := filepath.Join(base, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	d1, d2 := mkdir("d1"), mkdir("d2")
	writeFile := func(name string) string {
		t.Helper()
		p := filepath.Join(base, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	file := writeFile("file.txt")

	t.Run("literal dir becomes absolute", func(t *testing.T) {
		got, err := resolveDirs(&options{dirs: []string{base}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0] != base {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("one tree twice runs once", func(t *testing.T) {
		got, err := resolveDirs(&options{dirs: []string{base, base}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("a duplicated tree would block on its own lock: %v", got)
		}
	})

	t.Run("symlinked tree runs once", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "tree")
		if err := os.Symlink(base, link); err != nil {
			t.Fatal(err)
		}
		got, err := resolveDirs(&options{dirs: []string{base, link}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("a symlinked duplicate would block on its own lock: %v", got)
		}
	})

	t.Run("one tree in two normalization forms runs once where the volume merges them", func(t *testing.T) {
		caf := mkdir("caf\u00e9")
		nfd := filepath.Join(base, "cafe\u0301")
		if nfd == caf {
			t.Skip("fixture spellings coincide")
		}
		// Probe the volume before judging resolveDirs: where the two
		// spellings name different directories (Linux ext4 keeps both), the
		// merge must not happen and the test says so, rather than passing
		// on the refusal alone. Where one name resolves, both spellings
		// must give one directory.
		cafInfo, cafErr := os.Stat(caf)
		nfdInfo, nfdErr := os.Stat(nfd)
		merges := cafErr == nil && nfdErr == nil && os.SameFile(cafInfo, nfdInfo)
		got, err := resolveDirs(&options{dirs: []string{caf, nfd}})
		if merges {
			if err != nil {
				t.Fatalf("resolveDirs on a volume merging the spellings: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("one tree in two spellings would block on its own lock: %v", got)
			}
			return
		}
		// The volume keeps the spellings apart (Linux) or refuses one
		// (normalization-sensitive): either way the two entries are two
		// directories or the NFD literal is refused, never one merged run.
		if err == nil {
			if len(got) != 2 {
				t.Fatalf("two distinct trees in two spellings collapsed to %v", got)
			}
			fi, statErr := os.Stat(got[0])
			if statErr != nil || !os.SameFile(fi, cafInfo) {
				t.Fatalf("first resolved directory is not the NFC tree: %v (stat %v)", got, statErr)
			}
			return
		}
		if !strings.Contains(err.Error(), nfd) {
			t.Fatalf("refusal must name the NFD spelling, got %v", err)
		}
	})

	t.Run("glob expands to directories only", func(t *testing.T) {
		got, err := resolveDirs(&options{dirs: []string{filepath.Join(base, "d*")}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0] != d1 || got[1] != d2 {
			t.Fatalf("want sorted dirs without %s, got %v", file, got)
		}
	})

	// A shell passes a pattern that matches nothing on as it was typed, so a
	// directory whose own name holds the characters arrives here as one.
	t.Run("a name that looks like a glob", func(t *testing.T) {
		odd := t.TempDir()
		for _, name := range []string{"[slug]", "[x", "s"} {
			dir := filepath.Join(odd, name)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			want := []string{dir}
			for _, opts := range []*options{{dir: dir}, {dirs: []string{dir}}} {
				if got, err := resolveDirs(opts); err != nil || !slices.Equal(got, want) {
					t.Errorf("resolveDirs(%q) = %q, %v, want %q", dir, got, err, want)
				}
			}
		}
		// With a match, the pattern still decides.
		if got, err := resolveDirs(&options{dir: filepath.Join(odd, "[slug]")}); err != nil || !slices.Equal(got, []string{filepath.Join(odd, "s")}) {
			t.Errorf("resolveDirs([slug]) beside s = %q, %v, want s", got, err)
		}
	})
	t.Run("glob matching no directory is an error", func(t *testing.T) {
		_, err := resolveDirs(&options{dirs: []string{filepath.Join(base, "zzz/*")}})
		if err == nil || !strings.Contains(err.Error(), "--dirs") {
			t.Fatalf("want a --dirs error, got %v", err)
		}
	})

	t.Run("literal missing path is an error", func(t *testing.T) {
		missing := filepath.Join(base, "absent")
		_, err := resolveDirs(&options{dirs: []string{missing}})
		if err == nil || !strings.Contains(err.Error(), missing) {
			t.Fatalf("error should name the bad path, got %v", err)
		}
	})

	t.Run("literal file is an error", func(t *testing.T) {
		_, err := resolveDirs(&options{dirs: []string{file}})
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("want a not-a-directory error, got %v", err)
		}
	})

	// The legacy singular flag reports its problems as --dir, not --dirs:
	// the message names what the user actually typed.
	t.Run("singular flag keeps its own label", func(t *testing.T) {
		_, err := resolveDirs(&options{dir: filepath.Join(base, "absent")})
		if err == nil || !strings.Contains(err.Error(), "--dir ") ||
			strings.Contains(err.Error(), "--dirs") {
			t.Fatalf("want a --dir error, got %v", err)
		}
	})

	// $UNSET used to expand to nothing, then filepath.Abs("") became cwd, so
	// --dir $TYPO reviewed the current tree instead of failing.
	t.Run("unset variable is an error, not cwd", func(t *testing.T) {
		t.Setenv("GAUNTLET_TEST_MISSING", "x")
		os.Unsetenv("GAUNTLET_TEST_MISSING")
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		got, err := resolveDirs(&options{dir: "$GAUNTLET_TEST_MISSING"})
		if err == nil {
			t.Fatalf("unset $VAR must not become a directory, got %v (cwd %s)", got, cwd)
		}
		if !strings.Contains(err.Error(), "GAUNTLET_TEST_MISSING") {
			t.Fatalf("error should name the variable, got %v", err)
		}
		if strings.Contains(err.Error(), "--dirs") {
			t.Fatalf("singular flag must keep its own label, got %v", err)
		}
	})
}

// A tree from before the root moved to the XDG state directory is moved by the
// first command that reads it, the operator is told once, and the run it holds
// is still listed. schema and version promise not to touch the state root, so
// they leave it where it is.
func TestALegacyStateTreeMovesOnFirstUse(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GAUNTLET_HOME", "")
	legacy := filepath.Join(home, ".gauntlet")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	id := journal.NewRunID(start)
	j, err := journal.Open(id, start)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(journal.Summary{Start: start, End: start}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "index.jsonl")); err != nil {
		t.Fatalf("fixture: the run was not recorded under the old root: %v", err)
	}

	for _, argv := range [][]string{{"schema"}, {"version"}} {
		if code, _, errOut := runBoth(t, argv); code != exitOK || errOut != "" {
			t.Errorf("%v: exit %d, stderr %q", argv, code, errOut)
		}
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("schema or version moved the tree: %v", err)
	}

	code, out, errOut := runBoth(t, []string{"runs", "--json"})
	if code != exitOK {
		t.Fatalf("runs --json exited %d:\n%s", code, errOut)
	}
	if !strings.Contains(errOut, "Warning: ") || !strings.Contains(errOut, "~/.gauntlet to ~/.local/state/gauntlet") {
		t.Errorf("the move was not announced with both paths:\n%s", errOut)
	}
	if !strings.Contains(out, id) {
		t.Errorf("the run recorded under the old root is not listed:\n%s", out)
	}
	if _, err := os.Lstat(legacy); !os.IsNotExist(err) {
		t.Errorf("the old root is still there: %v", err)
	}
	if _, _, errOut := runBoth(t, []string{"runs", "--json"}); strings.Contains(errOut, "Warning") {
		t.Errorf("the move was announced a second time:\n%s", errOut)
	}
}

// A set name splits each of its reviews; naming a review twice keeps the
// larger count.
func TestSplitInExpandsSets(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"sec-review", "deps-review", "doc-review"} {
		if err := os.WriteFile(filepath.Join(dir, n+".md"), []byte("Your goal is to test "+n+".\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := prompt.Discover(t.Context(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	d := &dirRun{set: set}
	got, err := splitIn(d, &options{split: map[string]int{"security": 2, "sec": 3}})
	if err != nil {
		t.Fatal(err)
	}
	if got["sec-review"] != 3 || got["deps-review"] != 2 || got["doc-review"] != 0 {
		t.Fatalf("split = %v", got)
	}
}

// Two directories of one checkout are one working tree: a failed review's
// retry resets all of it, and a commit step commits all of it, so two agents
// there undo each other's work.
func TestDirsRefusesTwoDirectoriesOfOneCheckout(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	stubClaude(t)
	repo, _ := gitRepo(t, "package main\n\nfunc main() {}\n")
	other, _ := gitRepo(t, "package main\n\nfunc main() {}\n")
	a, b := filepath.Join(repo, "a"), filepath.Join(repo, "b")
	for _, dir := range []string{a, b} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	argv := func(first, second string, more ...string) []string {
		return append([]string{"--dirs", first + "," + second, "--agents", "claude", "--reviews", "sec-review", "--once", "--no-sandbox"}, more...)
	}
	for name, args := range map[string][]string{
		"siblings":       argv(a, b),
		"nested":         argv(repo, a),
		"dry run":        argv(a, b, "--dry-run"),
		"parallel lanes": argv(a, b, "--jobs", "2"),
	} {
		t.Run("refused/"+name, func(t *testing.T) {
			code, _, stderr := runUnattended(t, args)
			if code != exitUsage || !strings.Contains(stderr, "one checkout") {
				t.Fatalf("exit code %d, want %d and the shared checkout named:\n%s", code, exitUsage, stderr)
			}
		})
	}
	plain := []string{t.TempDir(), t.TempDir()}
	for name, args := range map[string][]string{
		"two checkouts":  argv(a, other, "--dry-run"),
		"no checkout":    argv(plain[0], plain[1], "--dry-run"),
		"nothing is run": {"--dirs", a + "," + b, "--list"},
	} {
		t.Run("accepted/"+name, func(t *testing.T) {
			if code, _, stderr := runUnattended(t, args); code != exitOK {
				t.Fatalf("exit code %d, want %d:\n%s", code, exitOK, stderr)
			}
		})
	}
}
