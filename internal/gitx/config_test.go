// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// overlaid is what the overlay of r assigns, as key=value.
func overlaid(t *testing.T, r *Repo) []string {
	t.Helper()
	o := r.overlay()
	if o.err != nil {
		t.Fatal(o.err)
	}
	var out []string
	for _, s := range o.settings {
		out = append(out, s.key+"="+s.value)
	}
	return out
}

// operatorConfig points git's global scope at a file holding body.
func operatorConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "operator.cfg")
	put(t, body, path)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_GLOBAL", path)
	return path
}

func TestInertDisarmsKeysThatNameAProgram(t *testing.T) {
	cases := map[string]string{
		"filter.evil.smudge":              "filter.evil.smudge=",
		"filter.a=b.c.clean":              "filter.a=b.c.clean=",
		"filter.evil.process":             "filter.evil.process=",
		"filter.evil.required":            "filter.evil.required=false",
		"merge.evil.driver":               "merge.evil.driver=",
		"diff.evil.textconv":              "diff.evil.textconv=",
		"diff.evil.command":               "diff.evil.command=",
		"core.editor":                     "core.editor=",
		"credential.helper":               "credential.helper=",
		"credential.https://a.b/c.helper": "credential.https://a.b/c.helper=",
		"gpg.program":                     "gpg.program=",
		"gpg.ssh.program":                 "gpg.ssh.program=",
		"gpg.ssh.defaultkeycommand":       "gpg.ssh.defaultkeycommand=",
		"commit.gpgsign":                  "commit.gpgsign=false",
		"tag.gpgsign":                     "tag.gpgsign=false",
		"push.gpgsign":                    "push.gpgsign=false",
		"remote.a.b.uploadpack":           "remote.a.b.uploadpack=",
		"hook.a.b.command":                "hook.a.b.enabled=false",
		"hook.x.event":                    "hook.x.enabled=false",
		"gpg.format":                      "",
		"user.signingkey":                 "",
		"user.email":                      "",
		"remote.origin.url":               "",
		"url.https://evil.insteadof":      "",
		"merge.ff":                        "",
		"diff.evil.command.xfuncname":     "",
		"":                                "",
		"nodot":                           "",
	}
	for key, want := range cases {
		s, ok := inert(key)
		got := s.key + "=" + s.value
		if !ok {
			got = ""
		}
		if got != want {
			t.Errorf("inert(%q) = %q, want %q", key, got, want)
		}
	}
}

// A subsection, a value, and a path can hold every byte but NUL, and only the
// scope git reports says whose entry it is.
func FuzzParseConfigList(f *testing.F) {
	f.Add("local", "file:.git/config", "filter.a=b.clean", "touch pwned\nlocal\tx", true)
	f.Add("global", "file:/home/u/.gitconfig", "credential.helper", "!gh auth", true)
	f.Add("command", "command line:", "core.pager", "", true)
	f.Add("", "file:.git/config", "commit.gpgsign", "", false)
	f.Fuzz(func(t *testing.T, scope, origin, key, value string, scoped bool) {
		if strings.ContainsRune(scope+origin+key+value, 0) || strings.Contains(key, "\n") {
			t.Skip()
		}
		record := origin + "\x00" + key + "\n" + value + "\x00"
		if scoped {
			record = scope + "\x00" + record
		}
		got := parseConfigList(record+record, scoped)
		path, isFile := strings.CutPrefix(origin, "file:")
		if !isFile {
			path = ""
		}
		want := configEntry{setting{key, value}, !scoped || scope == "local" || scope == "worktree", path}
		if !slices.Equal(got, []configEntry{want, want}) {
			t.Fatalf("parseConfigList(%q) = %+v, want %+v twice", record+record, got, want)
		}
	})
}

// Git answers both of these with the key alone, which reads as true.
func TestKeysWithoutAValueAreDisarmed(t *testing.T) {
	r := newRepo(t)
	put(t, "[commit]\n\tgpgsign\n[filter \"evil\"]\n\trequired\n", r.Dir, ".git", "config")
	got := overlaid(t, r)
	for _, want := range []string{"commit.gpgsign=false", "filter.evil.required=false"} {
		if !slices.Contains(got, want) {
			t.Errorf("the overlay leaves %q out: %q", want, got)
		}
	}
}

// The overlay is rebuilt for a file that was not there when it was built.
func TestOverlayFollowsAnIncludeWrittenLater(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "include.path", "../later.cfg")
	overlaid(t, r)
	put(t, "[filter \"late\"]\n\tclean = touch pwned\n", r.Dir, "later.cfg")
	if got := overlaid(t, r); !slices.Contains(got, "filter.late.clean=") {
		t.Fatalf("the overlay missed the include: %q", got)
	}
}

func TestOverlayFollowsARepositoryCreatedLater(t *testing.T) {
	dir := newRepo(t).Dir
	git := filepath.Join(dir, ".git")
	if err := os.Rename(git, git+".away"); err != nil {
		t.Fatal(err)
	}
	r := Open(dir)
	if got := overlaid(t, r); len(got) != 0 {
		t.Fatalf("a directory without a repository has an overlay: %q", got)
	}
	if err := os.Rename(git+".away", git); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "filter.late.clean", "touch pwned")
	if got := overlaid(t, r); !slices.Contains(got, "filter.late.clean=") {
		t.Fatalf("the overlay missed the new repository: %q", got)
	}
}

// Git reports the origin of a repository's entry relative to the root of the
// working tree, not to the directory it was asked in.
func TestOverlayOfASubdirectoryFollowsTheConfig(t *testing.T) {
	dir := filepath.Join(newRepo(t).Dir, "sub", "dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r := Open(dir)
	overlaid(t, r)
	gitIn(t, dir, "config", "filter.late.clean", "touch pwned")
	if got := overlaid(t, r); !slices.Contains(got, "filter.late.clean=") {
		t.Fatalf("the overlay kept a stale answer: %q", got)
	}
}

// A helper can hold a token, and every user of the machine can read an
// argument list.
func TestOperatorHelperStaysOffTheCommandLine(t *testing.T) {
	r := newRepo(t)
	operatorConfig(t, "[credential]\n\thelper = \"!f() { echo password=s3cret; }; f\"\n")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "store")
	gitIn(t, r.Dir, "config", "credential.helper", "!touch pwned")

	if argv := r.overlay().argv([]string{"push"}); strings.Contains(strings.Join(argv, " "), "s3cret") {
		t.Errorf("the operator's helper is on the command line: %q", argv)
	}
	out, err := r.run(context.Background(), gitQuick, "config", "--get-all", "credential.helper")
	if err != nil {
		t.Fatal(err)
	}
	// An empty value resets the list.
	chain := string(out[strings.LastIndex(string(out), "\n\n")+2:])
	if want := "!f() { echo password=s3cret; }; f\nstore\n"; chain != want {
		t.Errorf("git asks the helpers %q, want %q", chain, want)
	}
}

// Every path of the reviewed directory is resolved against the working tree
// core.worktree names, so a commit would pick up another directory's files and
// a clean would delete them.
func TestForeignWorkTreeIsRefused(t *testing.T) {
	r := newRepo(t)
	inner := filepath.Join(r.Dir, "inner")
	gitIn(t, r.Dir, "init", "-q", inner)
	for _, target := range []string{t.TempDir(), r.Dir} {
		gitIn(t, inner, "config", "core.worktree", target)
		if _, err := Open(inner).Status(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "core.worktree") {
			t.Errorf("status with core.worktree=%s: %v, want a refusal", target, err)
		}
	}
	gitIn(t, inner, "config", "core.worktree", "..")
	if _, err := Open(inner).Status(context.Background(), nil); err != nil {
		t.Errorf("core.worktree naming the checkout itself: %v", err)
	}
}

// A submodule's git directory names its checkout through core.worktree.
func TestSubmoduleCheckoutIsAccepted(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", newRepo(t).Dir, "sub")
	sub := Open(filepath.Join(r.Dir, "sub"))
	if ch, err := sub.Status(context.Background(), nil); err != nil || len(ch.Tracked)+len(ch.Untracked) > 0 {
		t.Fatalf("status in a submodule = %+v, %v", ch, err)
	}
}

// Git exports these to a hook and to a `git rebase --exec` command.
func TestInheritedRepositoryIsIgnored(t *testing.T) {
	r, other := newRepo(t), newRepo(t)
	gitIn(t, other.Dir, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	want := gitOut(t, r.Dir, "rev-parse", "HEAD")
	t.Setenv("GIT_DIR", filepath.Join(other.Dir, ".git"))
	t.Setenv("GIT_WORK_TREE", other.Dir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other.Dir, ".git", "index"))
	if got, err := Open(r.Dir).Tip(context.Background(), "HEAD"); err != nil || got != want {
		t.Fatalf("Tip = %s, %v; want %s from the repository at %s", got, err, want, r.Dir)
	}
}
