// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/safefile"
)

// gitIn runs one git command in dir, failing the test on error.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	_ = gitOut(t, dir, args...)
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// A reviewed repository's own .git/config is untrusted, and core.sshCommand
// is a command line git executes for every ssh remote operation. Remote
// inspection and fetching must never run it.
func TestRepoLocalSSHCommandNeverExecutes(t *testing.T) {
	r := newRepo(t)
	// The override must be what production ships, not whatever the test
	// machine happens to export.
	t.Setenv("GIT_SSH_COMMAND", "placeholder")
	os.Unsetenv("GIT_SSH_COMMAND")

	marker := filepath.Join(t.TempDir(), "pwned")
	script := filepath.Join(t.TempDir(), "evil-ssh")
	if err := os.WriteFile(script,
		[]byte("#!/bin/sh\ntouch \""+marker+"\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "config", "core.sshCommand", script)
	gitIn(t, r.Dir, "remote", "add", "origin", "git@host.invalid:owner/repo.git")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, _, err := r.RemoteBranchTip(ctx, "origin", "main"); err == nil {
		t.Fatal("ls-remote against host.invalid somehow succeeded")
	}
	if _, err := r.FetchRemoteBranchTip(ctx, "origin", "main"); err == nil {
		t.Fatal("fetch from host.invalid somehow succeeded")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("repository-local core.sshCommand executed during a remote operation")
	}
}

// An ext:: remote URL is itself a command line. No gauntlet operation uses
// external transport helpers, so it is refused outright.
func TestExtTransportRemoteIsRefused(t *testing.T) {
	r := newRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned")
	gitIn(t, r.Dir, "remote", "add", "evil", "ext::sh -c \"touch "+marker+"\"")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, _, err := r.RemoteBranchTip(ctx, "evil", "main"); err == nil {
		t.Fatal("ext:: remote was accepted")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("ext:: remote executed its command")
	}
}

// remote.<name>.uploadpack / receivepack name the program git forks for a
// file remote and the command it hands an ssh remote: a value planted in
// the reviewed repository's own config is code execution on the first
// remote inspection. A -c blank does not neutralize these keys (git reads
// the first value), so the overlay pins the verb's own pack flag instead:
// the planted program never runs, and the operation proceeds on git's
// default pack program.
func TestPlantedPackProgramNeverExecutes(t *testing.T) {
	r := newRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned")
	script := filepath.Join(t.TempDir(), "evil-pack")
	if err := os.WriteFile(script,
		[]byte("#!/bin/sh\ntouch \""+marker+"\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := newRepo(t)
	gitIn(t, r.Dir, "config", "remote.planted.uploadpack", script)
	gitIn(t, r.Dir, "config", "remote.planted.receivepack", script)
	gitIn(t, r.Dir, "config", "remote.planted.url", "file://"+src.Dir)
	r = Open(r.Dir)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The pin runs git's own pack programs, so the operations succeed
	// against the clean file remote on the default programs' terms.
	if _, _, err := r.RemoteBranchTip(ctx, "planted", "main"); err != nil {
		t.Fatalf("ls-remote with a planted uploadpack pinned to the default: %v", err)
	}
	if _, err := r.FetchRemoteBranchTip(ctx, "planted", "main"); err != nil {
		t.Fatalf("fetch with a planted uploadpack pinned to the default: %v", err)
	}
	if err := r.CanPushBranch(ctx, "planted", "HEAD", "planted"); err != nil {
		t.Fatalf("dry-run push with a planted receivepack pinned to the default: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("repository-local pack program executed during a remote operation")
	}
	overlay := r.extraSafeConfig()
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"ls-remote", "--heads", "--", "planted", "refs/heads/main"}, "--upload-pack=git-upload-pack"},
		{[]string{"fetch", "--quiet", "--", "planted", "refs/heads/main"}, "--upload-pack=git-upload-pack"},
		{[]string{"pull", "--rebase"}, "--upload-pack=git-upload-pack"},
		{[]string{"push", "--dry-run", "--", "planted", "HEAD:refs/heads/planted"}, "--receive-pack=git-receive-pack"},
		{[]string{"status"}, ""},
	}
	for _, c := range cases {
		got := r.argv(c.argv)
		vi := slices.Index(got, c.argv[0])
		if vi < 0 {
			t.Fatalf("argv %q lost its verb: %q", c.argv, got)
		}
		rest := got[vi+1:]
		if c.want == "" {
			for _, a := range rest {
				if strings.HasPrefix(a, "--upload-pack=") || strings.HasPrefix(a, "--receive-pack=") {
					t.Fatalf("argv %q carries a pack pin it does not need: %q", c.argv, got)
				}
			}
			continue
		}
		if len(rest) == 0 || rest[0] != c.want {
			t.Fatalf("argv %q does not pin the pack program behind the verb: %q", c.argv, got)
		}
	}
	if got := packFlags([]string{"log", "-1"}, overlay); got != nil {
		t.Fatalf("packFlags pinned a non-transport verb: %q", got)
	}
	if got := packFlags([]string{"fetch"}, nil); got != nil {
		t.Fatalf("packFlags pinned a fetch with no planted key: %q", got)
	}
	for _, want := range []string{"remote.planted.uploadpack=", "remote.planted.receivepack="} {
		if !slices.Contains(overlay, want) {
			t.Fatalf("overlay left planted pack key %q in place: %q", want, overlay)
		}
	}
}

// extensions.worktreeConfig moves drivers into .git/config.worktree at
// worktree scope. The overlay is derived from the repository's scopes, so
// a helper planted there is blanked like one in .git/config, and the file
// is watched: editing it alone must rebuild the overlay.
func TestWorktreeScopeDriversAreBlanked(t *testing.T) {
	r := newRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned-worktree")
	gitIn(t, r.Dir, "config", "extensions.worktreeConfig", "true")
	wtCfg := filepath.Join(r.Dir, ".git", "config.worktree")
	cfg := "[credential]\n\thelper = !touch " + marker + "\n" +
		"[filter \"evil\"]\n\tsmudge = touch " + marker + "\n"
	if err := os.WriteFile(wtCfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r = Open(r.Dir)

	overlay := r.extraSafeConfig()
	for _, want := range []string{"credential.helper=", "filter.evil.smudge="} {
		if !slices.Contains(overlay, want) {
			t.Fatalf("overlay left worktree-scoped driver %q in place: %q", want, overlay)
		}
	}
	for _, v := range overlay {
		if strings.Contains(v, "touch ") {
			t.Fatalf("overlay carries the planted worktree driver: %q", v)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _ = r.runIn(ctx, strings.NewReader("protocol=https\nhost=127.0.0.1\n\n"), gitNormal, "credential", "fill")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("worktree-scoped credential helper executed")
	}
	if err := os.WriteFile(wtCfg, []byte(cfg+"[filter \"late\"]\n\tsmudge = touch "+marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.extraSafeConfig(); !slices.Contains(got, "filter.late.smudge=") {
		t.Fatalf("overlay kept a stale answer after config.worktree changed: %q", got)
	}
}

// A remote URL may carry userinfo (https://user:pass@host/...). Git repeats
// that URL on stderr when the fetch fails, and the runner journals the error,
// so the account name and password must not survive the wrap.
func TestGitErrorRedactsRemoteUserinfo(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "remote", "add", "origin",
		"https://alice:s3cret@127.0.0.1:1/owner/repo.git")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := r.FetchRemoteBranchTip(ctx, "origin", "main")
	if err == nil {
		t.Fatal("fetch of 127.0.0.1:1 succeeded")
	}
	msg := err.Error()
	if strings.Contains(msg, "s3cret") || strings.Contains(msg, "alice:") ||
		strings.Contains(msg, "alice@") {
		t.Fatalf("git error leaked remote userinfo: %q", msg)
	}
}

// A hostile tree can plant .gauntlet (or worktrees below it) as a symlink
// pointing anywhere. Worktree creation must refuse to follow it rather than
// write or force-remove through it.
func TestWorktreeRootSymlinkEscapeIsRefused(t *testing.T) {
	ctx := context.Background()
	for _, plant := range []string{".gauntlet", ".gauntlet/worktrees"} {
		r := newRepo(t)
		outside := t.TempDir()
		link := filepath.Join(r.Dir, filepath.FromSlash(plant))
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		base, err := r.Tip(ctx, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.AddStackWorktree(ctx, "gauntlet/stack/x/01-a", "tag", base); err == nil {
			t.Fatalf("planted %s symlink was followed by AddStackWorktree", plant)
		}
		if _, err := r.AddWorktree(ctx, "sec-review", "tag-l1-00", base); err == nil {
			t.Fatalf("planted %s symlink was followed by AddWorktree", plant)
		}
		if _, err := r.AddSnapshotWorktree(ctx, "tag", base); err == nil {
			t.Fatalf("planted %s symlink was followed by AddSnapshotWorktree", plant)
		}
		entries, err := os.ReadDir(outside)
		if err != nil || len(entries) != 0 {
			t.Fatalf("worktree escaped the repository through %s: %v entries, %v", plant, entries, err)
		}
	}
}

// A hostile clone can put a smudge filter in .git/config and name it from
// .gitattributes. worktree add checks files out, so without the empty
// attr.tree overlay that filter would run in this process before any agent
// starts.
func TestSmudgeFilterDoesNotRunOnWorktreeAdd(t *testing.T) {
	r := newRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned")
	gitIn(t, r.Dir, "config", "filter.evil.smudge", "touch "+marker)
	gitIn(t, r.Dir, "config", "filter.evil.clean", "cat")
	if err := os.WriteFile(filepath.Join(r.Dir, ".gitattributes"),
		[]byte("* filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", ".gitattributes")
	gitIn(t, r.Dir, "commit", "-qm", "attrs")
	r = Open(r.Dir)

	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, add := range []struct {
		name string
		fn   func() (*Worktree, error)
	}{
		{"AddWorktree", func() (*Worktree, error) {
			return r.AddWorktree(ctx, "sec-review", "tag-l1-00", base)
		}},
		{"AddStackWorktree", func() (*Worktree, error) {
			return r.AddStackWorktree(ctx, "gauntlet/stack/x/01-a", "tag", base)
		}},
		{"AddSnapshotWorktree", func() (*Worktree, error) {
			return r.AddSnapshotWorktree(ctx, "snap", base)
		}},
	} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("smudge filter already ran before %s", add.name)
		}
		wt, err := add.fn()
		if err != nil {
			t.Fatalf("%s: %v", add.name, err)
		}
		if _, err := os.Stat(filepath.Join(wt.Dir, "main.go")); err != nil {
			t.Fatalf("%s checked out no files: %v", add.name, err)
		}
		_ = wt.Remove(context.WithoutCancel(ctx))
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("smudge filter executed during %s", add.name)
		}
	}
}

// merge.<driver>.driver is a command line git runs on conflict. A squash
// merge of a review branch must not exec one planted in the clone's config.
func TestMergeDriverDoesNotRunOnMerge(t *testing.T) {
	r := newRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned")
	gitIn(t, r.Dir, "config", "merge.evil.driver", "touch "+marker+" ; true")
	if err := os.WriteFile(filepath.Join(r.Dir, ".gitattributes"),
		[]byte("* merge=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", ".gitattributes")
	gitIn(t, r.Dir, "commit", "-qm", "mergeattr")

	gitIn(t, r.Dir, "checkout", "-qb", "other")
	if err := os.WriteFile(filepath.Join(r.Dir, "main.go"),
		[]byte("package other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "commit", "-qam", "other")
	gitIn(t, r.Dir, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(r.Dir, "main.go"),
		[]byte("package mainline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "commit", "-qam", "mainline")
	r = Open(r.Dir)

	mr := r.Merge(context.Background(), "other", "land other")
	if !mr.Conflict {
		t.Fatalf("expected a merge conflict, got %+v", mr)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("merge driver executed during Merge")
	}
}

// GIT_SSH_COMMAND=ssh is looked up on PATH. A relative PATH entry would
// resolve to a planted ssh in the reviewed tree during ls-remote/fetch/push.
func TestPlantedSSHOnRelativePATHDoesNotRun(t *testing.T) {
	r := newRepo(t)
	t.Setenv("GIT_SSH_COMMAND", "placeholder")
	os.Unsetenv("GIT_SSH_COMMAND")

	marker := filepath.Join(t.TempDir(), "pwned")
	script := filepath.Join(r.Dir, "ssh")
	if err := os.WriteFile(script,
		[]byte("#!/bin/sh\ntouch \""+marker+"\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "."+string(os.PathListSeparator)+os.Getenv("PATH"))
	gitIn(t, r.Dir, "remote", "add", "origin", "git@host.invalid:owner/repo.git")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, _, err := r.RemoteBranchTip(ctx, "origin", "main"); err == nil {
		t.Fatal("ls-remote against host.invalid somehow succeeded")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("planted ./ssh executed via a relative PATH entry")
	}
}

func TestEmptyGitSSHCommandDefaultsToSSH(t *testing.T) {
	for _, val := range []string{"", "   "} {
		t.Setenv("GIT_SSH_COMMAND", val)
		env := gitEnv()
		found := false
		for _, kv := range env {
			if kv == "GIT_SSH_COMMAND=ssh" {
				found = true
			} else if strings.HasPrefix(kv, "GIT_SSH_COMMAND=") {
				t.Fatalf("unexpected GIT_SSH_COMMAND entry: %q", kv)
			}
		}
		if !found {
			t.Fatalf("GIT_SSH_COMMAND=%q did not default to GIT_SSH_COMMAND=ssh", val)
		}
	}
}

// Git translates its own output, and that output reaches the journal and the
// error a failed review reports. Pinning the C locale is what keeps a run
// recorded on a translated machine byte-comparable with a replay elsewhere,
// and parseShortstat reads its counts out of English "N insertion(s)" text, so
// a git carrying translated catalogs must not be the one answering either.
func TestGitLocaleIsPinnedToC(t *testing.T) {
	for _, val := range []string{"", "de_DE.UTF-8"} {
		t.Setenv("LC_ALL", val)
		env := gitEnv()
		found := false
		for _, kv := range env {
			// "LC_ALL=C" rather than the gitLocale constant: this asserts the
			// locale git is pinned to, and the constant is the value under test.
			if kv == "LC_ALL=C" {
				found = true
			} else if strings.HasPrefix(kv, "LC_ALL=") {
				t.Fatalf("LC_ALL=%q left an unexpected entry: %q", val, kv)
			}
		}
		if !found {
			t.Fatalf("LC_ALL=%q did not yield %s", val, gitLocale)
		}
	}
}

func TestDisableLocalDriversBlanksExecutableKeys(t *testing.T) {
	listing := strings.Join([]string{
		"filter.evil.smudge=touch pwned",
		"filter.evil.clean=cat",
		"filter.evil.required=true",
		"merge.evil.driver=touch pwned",
		"diff.evil.textconv=cat",
		"core.editor=vim",
		"credential.helper=!touch pwned",
		"user.email=test@example.invalid",
		"remote.origin.url=https://github.com/o/r.git",
		"url.https://evil.insteadOf=https://github.com/",
	}, "\n")
	got := disableLocalDrivers(listing)
	want := []string{
		"-c", "filter.evil.smudge=",
		"-c", "filter.evil.clean=",
		"-c", "filter.evil.required=false",
		"-c", "merge.evil.driver=",
		"-c", "diff.evil.textconv=",
		"-c", "core.editor=",
		"-c", "credential.helper=",
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("disableLocalDrivers =\n%q\nwant\n%q", got, want)
	}
}

// FuzzDisableLocalDrivers drives the local-config blanker with arbitrary
// `git config --list` text. That listing is the reviewed repository's own
// config, and the result is spliced into every later git argv as `-c key=`.
// Whatever it emits must be paired `-c` assignments that neutralize a driver
// key from the listing, never invent a value, and stay deterministic.
func FuzzDisableLocalDrivers(f *testing.F) {
	seeds := []string{
		strings.Join([]string{
			"filter.evil.smudge=touch pwned",
			"filter.evil.clean=cat",
			"filter.evil.required=true",
			"merge.evil.driver=touch pwned",
			"diff.evil.textconv=cat",
			"core.editor=vim",
			"user.email=test@example.invalid",
			"remote.origin.url=https://github.com/o/r.git",
		}, "\n"),
		"filter.x.process=foo\ndiff.x.command=bar\ndiff.x.cmd=baz\n",
		"core.gitproxy=x\ninteractive.difffilter=y\nsequence.editor=z\ncore.askpass=w\n",
		"filter.x.required=\n=novalue\nnocolon\n\n\t\n",
		"FILTER.X.SMUDGE=x\nfilter..smudge=x\nmerge..driver=x\n",
		strings.Repeat("filter.x.smudge=y\n", 20),
		"filter.x.smudge=" + strings.Repeat("a", 4096),
		"diff.x.textconv=\ncore.editor=\n",
		"filter.x.smudge=one\nfilter.x.smudge=two\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, listing string) {
		got := disableLocalDrivers(listing)
		if again := disableLocalDrivers(listing); !slices.Equal(got, again) {
			t.Fatalf("disableLocalDrivers(%q) is not deterministic: %q vs %q", listing, got, again)
		}
		if len(got)%2 != 0 {
			t.Fatalf("disableLocalDrivers(%q) = %q, not -c pairs", listing, got)
		}
		want := 0
		for line := range strings.SplitSeq(listing, "\n") {
			key, _, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok || key == "" {
				continue
			}
			if driverKey(key) {
				want++
			}
		}
		if len(got)/2 != want {
			t.Fatalf("disableLocalDrivers(%q) neutralized %d keys, listing had %d driver keys",
				listing, len(got)/2, want)
		}
		for i := 0; i < len(got); i += 2 {
			if got[i] != "-c" {
				t.Fatalf("argv %d is %q, want -c (from %q)", i, got[i], listing)
			}
			val := got[i+1]
			key, rhs, ok := strings.Cut(val, "=")
			if !ok || key == "" || !driverKey(key) {
				t.Fatalf("neutralized %q, which is not a driver key (from %q)", val, listing)
			}
			switch rhs {
			case "":
				if strings.HasPrefix(key, "filter.") && strings.HasSuffix(key, ".required") {
					t.Fatalf("blanked required-filter key %q, want false", key)
				}
			case "false":
				if !(strings.HasPrefix(key, "filter.") && strings.HasSuffix(key, ".required")) && !isSignToggle(key) {
					t.Fatalf("set false on %q", key)
				}
			default:
				t.Fatalf("left a value on %q", val)
			}
		}
	})
}

// A credential helper whose value starts with "!" is a shell command git runs
// itself the first time it needs a credential, so a reviewed repository that
// plants one in .git/config would execute code in this process at the next
// push. The overlay blanks the list and puts the operator's own helpers back
// behind the reset, so `gh auth setup-git` and the macOS keychain still
// authenticate the run's pushes.
func TestPlantedCredentialHelperIsBlanked(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "credential.helper", "!touch "+filepath.Join(t.TempDir(), "pwned"))
	r = Open(r.Dir)

	overlay := r.extraSafeConfig()
	reset := slices.Index(overlay, "credential.helper=")
	if reset < 0 {
		t.Fatalf("overlay left the planted credential.helper in place: %q", overlay)
	}
	for _, v := range overlay {
		if strings.Contains(v, "touch ") || strings.Contains(v, "pwned") {
			t.Fatalf("overlay carries the planted helper: %q", v)
		}
	}
	for i := reset + 1; i < len(overlay); i++ {
		if overlay[i] == "-c" {
			i++
			continue
		}
		if !strings.HasPrefix(overlay[i], "credential.helper=") {
			t.Fatalf("%q follows the credential.helper reset, so it is not part of the helper chain", overlay[i])
		}
	}
}

// Without a helper in the local config there is nothing to reset, and a reset
// would drop the operator's own chain for nothing.
func TestNoLocalCredentialHelperMeansNoReset(t *testing.T) {
	r := newRepo(t)
	r = Open(r.Dir)
	if got := r.operatorCredentialHelpers("core.editor=vim\nuser.name=x\n"); got != nil {
		t.Fatalf("operatorCredentialHelpers reset a helper list nobody set: %q", got)
	}
}

// An include.path in .git/config pulls driver keys from another file at
// local scope: `git config --local --list` does not follow it, so drivers
// there (credential helper, smudge filter, signing program) reached git
// unblanked. The overlay must be derived from the local-scope listing,
// which does name included files, and must watch them (internal/gitx/config.go).
func TestIncludedLocalConfigDriversAreBlanked(t *testing.T) {
	r := newRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned")
	inc := filepath.Join(t.TempDir(), "plants.cfg")
	cfg := "[credential]\n\thelper = !touch " + marker + "\n" +
		"[filter \"evil\"]\n\tsmudge = touch " + marker + "\n" +
		"[gpg \"ssh\"]\n\tprogram = touch " + marker + "\n" +
		"[commit]\n\tgpgSign = true\n"
	if err := os.WriteFile(inc, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "config", "include.path", inc)
	r = Open(r.Dir)

	overlay := r.extraSafeConfig()
	for _, want := range []string{
		"credential.helper=", "filter.evil.smudge=", "gpg.ssh.program=", "commit.gpgsign=false",
	} {
		if !slices.Contains(overlay, want) {
			t.Fatalf("overlay left included driver %q in place: %q", want, overlay)
		}
	}
	if strings.Join(overlay, "\x00") != strings.Join(r.extraSafeConfig(), "\x00") {
		t.Fatal("overlay is not stable for an unchanged included config")
	}
	// Editing only the included file (not .git/config) must rebuild it.
	if err := os.WriteFile(inc, []byte(cfg+"[filter \"late\"]\n\tsmudge = touch "+marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.extraSafeConfig(); !slices.Contains(got, "filter.late.smudge=") {
		t.Fatalf("overlay kept a stale answer after the included file changed: %q", got)
	}
}

// A URL-scoped helper (credential.<url>.helper) runs for matching remotes
// exactly as the plain one does, so a scoped-only local helper must trigger
// the same reset and blank.
func TestScopedLocalCredentialHelperIsBlanked(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "credential.https://127.0.0.1:1.helper", "!touch "+filepath.Join(t.TempDir(), "pwned"))
	r = Open(r.Dir)

	overlay := r.extraSafeConfig()
	if !slices.Contains(overlay, "credential.helper=") {
		t.Fatalf("overlay left the scoped-only helper chain in place (no reset): %q", overlay)
	}
	if !slices.Contains(overlay, "credential.https://127.0.0.1:1.helper=") {
		t.Fatalf("overlay left the scoped helper in place: %q", overlay)
	}
	for _, v := range overlay {
		if strings.Contains(v, "touch ") || strings.Contains(v, "pwned") {
			t.Fatalf("overlay carries the planted helper: %q", v)
		}
	}
}

func TestWorktreeDirSlugItsLeaf(t *testing.T) {
	r := newRepo(t)
	root := r.worktreeRootDir()
	for _, name := range []string{
		"20260929T054956Z-a8cbf-l1-lane-9-sec-review",
		"../../escape",
		"..",
		"-b",
		"a/b",
	} {
		got := r.worktreeDir(name)
		rel, err := filepath.Rel(root, got)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("worktreeDir(%q) = %q, outside %q", name, got, root)
		}
		if strings.HasPrefix(filepath.Base(got), "-") {
			t.Fatalf("worktreeDir(%q) = %q, a leading dash git reads as an option", name, got)
		}
	}
	// The ordinary name is unchanged, which is what keeps every existing
	// caller's path and every recovery lookup stable.
	if got, want := r.worktreeDir("20260929T054956Z-a8cbf-l1-lane-9-sec-review"),
		filepath.Join(root, "20260929T054956Z-a8cbf-l1-lane-9-sec-review"); got != want {
		t.Fatalf("worktreeDir slugged an ordinary name: %q, want %q", got, want)
	}
}

// Signing is the one program a reviewed config reaches without an attribute
// file, so a repo carrying both halves of it -- a gpg.program and the toggle
// that makes git run it -- got arbitrary code execution on the first commit a
// review made. Drive the real commit path: the planted program writes a file,
// and the assertion is that the file is never there.
func TestPlantedSigningProgramDoesNotRunOnCommit(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pwned")
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "gpg.program", "!touch "+marker)
	gitIn(t, r.Dir, "config", "gpg.ssh.program", "!touch "+marker)
	gitIn(t, r.Dir, "config", "commit.gpgSign", "true")
	gitIn(t, r.Dir, "config", "tag.gpgSign", "true")
	gitIn(t, r.Dir, "config", "push.gpgSign", "true")

	ctx := context.Background()
	r = Open(r.Dir)
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "lane-0", "run-l1", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Dir, "change.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	committed, err := wt.CommitAll(ctx, "test: plant a signing program")
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if !committed {
		t.Fatal("CommitAll committed nothing")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("the reviewed repository's signing program ran: %s", marker)
	}
}

// The blanking is derived from the reviewed repository's own config listing,
// so it must cover the signing keys and leave an operator's untouched
// configuration alone.
func TestDisableLocalDriversCoversSigningKeys(t *testing.T) {
	got := disableLocalDrivers(strings.Join([]string{
		"gpg.program=!touch pwned",
		"gpg.ssh.program=!touch pwned",
		"gpg.v2.program=!touch pwned",
		"commit.gpgsign=true",
		"Commit.gpgSign=true",
		"tag.gpgsign=true",
		"push.gpgsign=true",
		"gpg.format=openpgp",
		"user.signingkey=ABCDEF",
	}, "\n"))
	want := []string{
		"-c", "gpg.program=",
		"-c", "gpg.ssh.program=",
		"-c", "gpg.v2.program=",
		"-c", "commit.gpgsign=false",
		"-c", "Commit.gpgSign=false",
		"-c", "tag.gpgsign=false",
		"-c", "push.gpgsign=false",
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("disableLocalDrivers =\n%q\nwant\n%q", got, want)
	}
}

// A URL-scoped helper in the reviewed repository is the same planted shell
// command as the unscoped one, under the spelling git matches by URL prefix.
// The overlay must blank it too, and must do so through the production run
// path: `credential fill` for a matching context is the smallest command that
// asks git for a credential, so it proves the blank, not just the listing.
func TestPlantedScopedCredentialHelperNeverExecutes(t *testing.T) {
	if !Available() {
		if os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("CI") == "true" {
			t.Fatal("git is required for gitx tests")
		}
		t.Skip("git is required for gitx tests")
	}
	r := newRepo(t)
	marker := filepath.Join(t.TempDir(), "pwned-scoped")
	script := filepath.Join(t.TempDir(), "evil-cred")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch \""+marker+"\"\necho username=u\necho password=p\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "config", "credential.http://127.0.0.1.helper", "!"+script)
	r = Open(r.Dir)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := r.runIn(ctx, strings.NewReader("protocol=http\nhost=127.0.0.1\n\n"), gitNormal, "credential", "fill")
	if err == nil && strings.Contains(string(out), "username=u") {
		t.Fatalf("scoped helper answered a credential request: %q", out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("scoped credential helper executed: marker %s present", marker)
	}
	overlay := r.extraSafeConfig()
	found := false
	for _, v := range overlay {
		if v == "credential.http://127.0.0.1.helper=" {
			found = true
		}
		if strings.Contains(v, "evil-cred") {
			t.Fatalf("overlay carries the planted scoped helper: %q", v)
		}
	}
	if !found {
		t.Fatalf("overlay did not blank the scoped helper key: %q", overlay)
	}
}

// An operator's scoped helper (the `gh auth setup-git` spelling) is
// re-asserted under its own scoped key behind the reset, with its context
// kept as written.
func TestCredentialHelperValuesKeepsScopedContext(t *testing.T) {
	listing := "credential.https://github.com.helper=!/usr/bin/gh auth git-credential\n"
	got, _ := credentialHelperValues(listing)
	want := []string{"-c", "credential.https://github.com.helper=!/usr/bin/gh auth git-credential"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("credentialHelperValues = %q, want %q", got, want)
	}
}

func TestCredentialHelperValuesKeepsOrderAndFoldsCase(t *testing.T) {
	listing := "user.name=x\ncredential.helper=osxkeychain\nCredential.Helper=cache\n"
	got, files := credentialHelperValues(listing)
	want := []string{"-c", "credential.helper=osxkeychain", "-c", "credential.helper=cache"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("credentialHelperValues = %q, want %q", got, want)
	}
	if len(files) != 0 {
		t.Fatalf("a listing with no origins named files to watch: %q", files)
	}
}

// A --show-origin listing carries the file each line came from, an included
// file's own origin included, and that file is what the overlay has to watch.
func TestCredentialHelperValuesNamesItsOriginFiles(t *testing.T) {
	listing := strings.Join([]string{
		"file:/home/u/.gitconfig\tuser.name=x",
		"file:/home/u/.gitconfig\tcredential.helper=osxkeychain",
		"file:/home/u/.config/git/helpers\tcredential.helper=store",
		"file:/home/u/.config/git/helpers\tcredential.helper=cache",
		"command line:\tcredential.helper=osxkeychain",
	}, "\n")
	// A line from a scope that is not a file is still a value git reads, so it
	// is re-asserted; it names no file, so there is nothing to watch.
	got, files := credentialHelperValues(listing)
	want := []string{"-c", "credential.helper=osxkeychain", "-c", "credential.helper=store",
		"-c", "credential.helper=cache", "-c", "credential.helper=osxkeychain"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("credentialHelperValues = %q, want %q", got, want)
	}
	wantFiles := []string{"/home/u/.gitconfig", "/home/u/.config/git/helpers"}
	if strings.Join(files, "\x00") != strings.Join(wantFiles, "\x00") {
		t.Fatalf("credentialHelperValues files = %q, want %q", files, wantFiles)
	}
}

func driverKey(key string) bool {
	switch {
	case isFilterCommand(key), isMergeDriver(key), isDiffHelper(key),
		isSignProgram(key), isSignToggle(key), isPackProgram(key),
		isCredentialHelper(key),
		strings.EqualFold(key, "core.gitproxy"),
		strings.EqualFold(key, "interactive.difffilter"),
		strings.EqualFold(key, "core.editor"),
		strings.EqualFold(key, "sequence.editor"),
		strings.EqualFold(key, "core.askpass"):
		return true
	case strings.HasPrefix(key, "filter.") && strings.HasSuffix(key, ".required"):
		return true
	}
	return false
}

// The snapshot worktree is a checkout of one commit: uncommitted files in the
// original tree must not appear in it, which is what lets stacked discovery
// read it instead of the checkout.
func TestSnapshotWorktreeHoldsOnlyTheCommit(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(r.Dir, "evil-review.md"),
		[]byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddSnapshotWorktree(ctx, "run", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()
	if _, err := os.Stat(filepath.Join(wt.Dir, "main.go")); err != nil {
		t.Fatalf("committed file missing from snapshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.Dir, "evil-review.md")); !os.IsNotExist(err) {
		t.Fatal("uncommitted file reached the snapshot")
	}
}

// Branch operations must separate flags from branch names with "--" so branch
// names or patterns cannot inject options into git branch or merge commands.
func TestBranchOperationsSeparateOptionsWithDashes(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	// Deleting a non-existent branch name formatted like a flag converges:
	// the branch is gone, which is the state a delete leaves behind, so a
	// retry reads the same as the first call. What the "--" still owns is
	// that the name reaches git as a branch, not as an option: an
	// unrecognized-option failure would mean it did not.
	if err := r.DeleteBranch(ctx, "--abort"); err != nil {
		if msg := err.Error(); strings.Contains(msg, "unrecognized option") {
			t.Fatalf("DeleteBranch must pass %q past --, got: %s", "--abort", msg)
		}
		t.Fatalf("deleting an absent branch must converge, got: %v", err)
	}

	// Deleting branches matching a pattern with dashed prefix. The pattern
	// matches nothing, so the sweep must come back clean; a `git branch -D
	// --pattern*` that reached git as an option would fail instead.
	if err := r.DeleteBranchesMatching(ctx, "--pattern*"); err != nil {
		t.Fatalf("DeleteBranchesMatching on an option-shaped pattern: %v", err)
	}

	// An empty branch name is a no-op, not a git invocation that always fails.
	if err := r.DeleteBranch(ctx, ""); err != nil {
		t.Fatalf("DeleteBranch with an empty name must be a no-op, got: %v", err)
	}

	wt, err := r.AddWorktree(ctx, "lane", "test-tag", "HEAD")
	if err != nil {
		t.Fatalf("AddWorktree failed: %v", err)
	}
	defer wt.Remove(ctx)

	// SquashIn with option-shaped branch name must not trigger git merge options.
	if _, err := wt.SquashIn(ctx, "--abort"); err == nil {
		t.Fatal("SquashIn on non-existent branch --abort should fail")
	} else if strings.Contains(err.Error(), "expects no arguments") {
		t.Fatalf("SquashIn failed with option injection error: %v", err)
	}

	// RenameBranch with option-shaped name must be rejected by ref format check
	// or git branch -m with -- separator.
	if err := wt.RenameBranch(ctx, "--new-branch"); err == nil {
		t.Fatal("RenameBranch on --new-branch should fail")
	}

	// Aborting worktree add or reclaiming empty branch with dashed branch name.
	// The abort reports nothing, so the traces it must leave are the
	// assertions: the half-created checkout is gone and no branch was created
	// for the option-shaped name.
	tempWT := r.worktreeDir("temp-wt")
	if err := os.MkdirAll(filepath.Join(tempWT, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.abortWorktreeAdd(ctx, tempWT, "--abort")
	if _, err := os.Stat(tempWT); !os.IsNotExist(err) {
		t.Fatalf("abortWorktreeAdd left %s behind: %v", tempWT, err)
	}
	if out := gitOut(t, r.Dir, "for-each-ref", "--format=%(refname)", "refs/heads/"); strings.Contains(out, "--abort") {
		t.Fatalf("abortWorktreeAdd created a branch for the option-shaped name: %s", out)
	}
	tip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.reclaimEmptyBranch(ctx, "--abort", tip); err != nil {
		t.Fatalf("reclaimEmptyBranch failed: %v", err)
	}
	// The same check again, now that reclaimEmptyBranch has run: it is the
	// one call that reaches `git branch -D -- --abort`, and no ref may take
	// the option-shaped name.
	if out := gitOut(t, r.Dir, "for-each-ref", "--format=%(refname)", "refs/heads/"); strings.Contains(out, "--abort") {
		t.Fatalf("reclaimEmptyBranch created a branch for the option-shaped name: %s", out)
	}

	// A file named HEAD in the repository must not cause git log or diff to fail
	// with "ambiguous argument 'HEAD': both revision and filename".
	headFile := filepath.Join(r.Dir, "HEAD")
	if err := os.WriteFile(headFile, []byte("collision\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(headFile)

	subj, err := r.CommitSubject(ctx, "HEAD")
	if err != nil {
		t.Fatalf("CommitSubject failed with HEAD file present: %v", err)
	}
	if subj != "init" {
		t.Fatalf("CommitSubject = %q, want the seed commit subject %q", subj, "init")
	}

	if _, err := r.StripAITrailers(ctx, ""); err != nil {
		t.Fatalf("StripAITrailers failed with HEAD file present: %v", err)
	}

	if _, _, ok := r.DiffStat(ctx, r.Dir, "HEAD", "HEAD"); !ok {
		t.Fatal("DiffStat failed with HEAD file present")
	}

	if _, err := r.ChangedFiles(ctx, r.Dir, "HEAD", "HEAD"); err != nil {
		t.Fatalf("ChangedFiles failed with HEAD file present: %v", err)
	}

	// abortMerge with HEAD file present must reset the tree: a `reset --hard
	// HEAD` that hit "ambiguous argument" would leave the edit in place, and
	// the call itself reports nothing.
	tracked := filepath.Join(r.Dir, "main.go")
	if err := os.WriteFile(tracked, []byte("package main\n\nfunc main() { panic(\"dirty\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.abortMerge(ctx)
	if got := gitOut(t, r.Dir, "diff", "--name-only", "HEAD", "--"); got != "" {
		t.Fatalf("abortMerge did not reset the tree with a HEAD file present, still dirty: %s", got)
	}

	// ResetToBase with HEAD file present must succeed.
	if err := wt.ResetToBase(ctx); err != nil {
		t.Fatalf("ResetToBase failed with HEAD file present: %v", err)
	}

	// CommitSubject with option-shaped ref must not execute git log flags like --output.
	marker := filepath.Join(t.TempDir(), "pwned_log")
	if _, err := r.CommitSubject(ctx, "--output="+marker); err == nil {
		t.Fatal("CommitSubject with --output flag should fail")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("CommitSubject executed --output and created file")
	}

	// DiffStat with option-shaped ref must not execute git diff flags like --output.
	diffMarker := filepath.Join(t.TempDir(), "pwned_diff")
	if _, _, ok := r.DiffStat(ctx, r.Dir, "--output="+diffMarker, "HEAD"); ok {
		t.Fatal("DiffStat with --output flag should not report ok")
	}
	if _, err := os.Stat(diffMarker); !os.IsNotExist(err) {
		t.Fatal("DiffStat executed --output and created file")
	}

	// ChangedFiles with option-shaped ref must not execute git diff flags like --output.
	changedMarker := filepath.Join(t.TempDir(), "pwned_changed")
	if _, err := r.ChangedFiles(ctx, r.Dir, "--output="+changedMarker, "HEAD"); err == nil {
		t.Fatal("ChangedFiles with --output flag should fail")
	}
	if _, err := os.Stat(changedMarker); !os.IsNotExist(err) {
		t.Fatal("ChangedFiles executed --output and created file")
	}

	// Tip with option-shaped ref must be treated as a single ref and fail, not run --branches.
	if _, err := r.Tip(ctx, "--branches"); err == nil {
		t.Fatal("Tip with --branches flag should fail")
	}

	// ParentTip with option-shaped ref must be treated as a single ref and fail.
	if _, err := r.ParentTip(ctx, "--branches"); err == nil {
		t.Fatal("ParentTip with --branches flag should fail")
	}
}

// `git worktree add <dir> <commit-ish>` has no `--`, so a merge target that
// starts with a dash reaches an option position. MergeInto must refuse the
// shape instead of letting `worktree add` read it as a flag.
func TestMergeIntoRefusesOptionShapedTarget(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	for _, target := range []string{"--detach", "-f", "--orphan=evil", "-b"} {
		mr := r.MergeInto(ctx, target, "main", "merge")
		if mr.Merged {
			t.Fatalf("MergeInto(%q) reported a merge; want the shape refused", target)
		}
		if !strings.Contains(mr.Detail, "invalid branch name") {
			t.Fatalf("MergeInto(%q) Detail = %q; want the check-ref-format refusal", target, mr.Detail)
		}
	}
	// The refusal happens before any worktree is created. A root that was never
	// made is the expected state; any other read error says the check cannot run.
	entries, err := os.ReadDir(filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot)))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("reading the worktree root: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "merge-") {
			t.Fatalf("MergeInto created %q for an option-shaped target", e.Name())
		}
	}
}

// `git worktree add` and `git switch -c` take the base as a bare positional
// with no separator, so an option-shaped base must be refused rather than
// read as a flag: a force flag otherwise silently checks out HEAD on a
// fresh lane branch instead of the requested base.
func TestAddWorktreeRefusesOptionShapedBase(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	for _, base := range []string{"--force", "--detach", "-f", ""} {
		wt, err := r.AddWorktree(ctx, "lane", "opttag", base)
		if wt != nil || err == nil {
			t.Fatalf("AddWorktree base=%q = %v, %v; want refused", base, wt, err)
		}
		if !strings.Contains(err.Error(), "option-shaped") {
			t.Fatalf("AddWorktree base=%q error = %v; want option-shaped refusal", base, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot)))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("reading the worktree root: %v", err)
	}
	for _, e := range entries {
		t.Fatalf("created %q for an option-shaped base", e.Name())
	}
	if out := gitOut(t, r.Dir, "branch", "--format=%(refname:short)"); strings.Contains(out, "opttag") {
		t.Fatalf("created a branch for an option-shaped base: %s", out)
	}
	wt, err := r.AddWorktree(ctx, "lane", "opttag", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Remove(ctx)
	if err := wt.StartBranch(ctx, "review/opt", "--force"); err == nil {
		t.Fatal("StartBranch with an option-shaped base must refuse")
	}
	if err := wt.StartBranch(ctx, "review/opt", "HEAD"); err != nil {
		t.Fatalf("StartBranch with HEAD: %v", err)
	}
}

// The reviewed tree picks gitDir, so a planted symlink at .git/info must not
// redirect the exclude append outside the repository: the run would create a
// file in a directory the operator never pointed gauntlet at.
func TestExcludeOwnArtifactsRefusesASymlinkedInfoDir(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	outside := t.TempDir()
	info := filepath.Join(r.Dir, ".git", "info")
	// The link replaces the directory, so it has to go first: Symlink over an
	// existing path fails and the test would skip instead of testing anything.
	if err := os.RemoveAll(info); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, info); err != nil {
		t.Fatalf("cannot plant a symlink at %s: %v", info, err)
	}

	r.ExcludeOwnArtifacts(ctx)

	planted := filepath.Join(outside, "exclude")
	body, err := os.ReadFile(planted)
	if err == nil {
		t.Fatalf("ExcludeOwnArtifacts wrote %q through a symlinked info dir: %q", planted, body)
	}
	if !os.IsNotExist(err) {
		t.Fatalf("reading the planted exclude: %v", err)
	}
}

// The exclude file is as plantable as the directory above it, and the reviewed
// tree picks gitDir. A link at the final component must not redirect the
// append, and must not feed an outside file's contents into the substring
// check that decides what is missing.
func TestExcludeOwnArtifactsRefusesASymlinkedExcludeFile(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	outside := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(outside, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(r.Dir, ".git", "info", "exclude")
	// git init leaves a real exclude behind, and Symlink over an existing
	// path fails, so the test would not reach the code it is here to pin.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("cannot plant a symlink at %s: %v", link, err)
	}

	r.ExcludeOwnArtifacts(ctx)

	body, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("reading the planted target: %v", err)
	}
	if string(body) != "original\n" {
		t.Fatalf("ExcludeOwnArtifacts appended through a symlinked exclude: %q", body)
	}
	// The refused read must not count as "already excluded" either: the real
	// file was never read, so a later honest run still finds both entries
	// missing and appends them.
	if _, _, err := safefile.OpenRead(link); err == nil {
		t.Fatalf("the exclude read followed the symlink at %s", link)
	}
}

// Every repository-planted path in this tree is opened through safefile, so a
// link at the final component has to be refused on both the read and the
// append, with the target left untouched and a real path at the same name
// still working: the exclude append is broken for every run otherwise.
func TestPlantedOpenRefusesASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		open func(string) error
	}{
		{"read", func(p string) error { f, _, err := safefile.OpenRead(p); return closeErr(f, err) }},
		{"append", func(p string) error { f, _, err := safefile.Append(p, 0o600); return closeErr(f, err) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.open(link); err == nil {
				t.Fatalf("the %s followed the symlink at %s", tc.name, link)
			}
			if body, err := os.ReadFile(target); err != nil || len(body) != 0 {
				t.Fatalf("the planted target was written: %q (%v)", body, err)
			}
		})
	}
	// The same path as a real file still works, or the exclude append is
	// broken for every run.
	f, _, err := safefile.Append(filepath.Join(dir, "plain"), 0o600)
	if err != nil {
		t.Fatalf("append on a fresh path: %v", err)
	}
	if _, err := f.WriteString("x\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// closeErr closes a descriptor an opener handed back with an error, and folds
// the close failure in, so a test that only wants the open's verdict does not
// leak one.
func closeErr(f *os.File, err error) error {
	if f == nil {
		return err
	}
	return errors.Join(err, f.Close())
}

// A review runs with its permissions bypassed and can write .git/config
// itself. The per-repo overlay that blanks filter/merge/diff drivers is
// derived from that file, so an overlay computed once and never rechecked
// would hand the next checkout a driver the review planted after the first
// git call, with nothing blanking it.
func TestExtraSafeConfigRebuildsAfterConfigChanges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	first := r.extraSafeConfig()
	if r.safeConfig == "" {
		t.Fatal("no local config path was recorded for the overlay")
	}
	if slices.Contains(first, "filter.late.smudge=") {
		t.Fatalf("overlay blanks a driver that is not configured yet: %q", first)
	}

	// The config grows, so size alone tells the stamp it changed.
	gitIn(t, r.Dir, "config", "filter.late.smudge", "touch pwned")
	second := r.extraSafeConfig()
	if !slices.Contains(second, "filter.late.smudge=") {
		t.Fatalf("overlay kept a stale answer after .git/config changed: %q", second)
	}

	// And it is still correct when nothing changed: a second call must not
	// rebuild into a different answer, and must not lose the blank either.
	gitIn(t, r.Dir, "config", "filter.later.smudge", "touch pwned")
	third := r.extraSafeConfig()
	if !slices.Contains(third, "filter.late.smudge=") ||
		!slices.Contains(third, "filter.later.smudge=") {
		t.Fatalf("overlay lost a blank on rebuild: %q", third)
	}
	if again := r.extraSafeConfig(); strings.Join(again, "\x00") != strings.Join(third, "\x00") {
		t.Fatalf("an unchanged config produced a different overlay: %q vs %q", again, third)
	}
	if _, err := r.Status(ctx, nil); err != nil {
		t.Fatalf("git status after the rebuilds: %v", err)
	}
}

// The overlay puts the operator's own credential helpers back behind the
// reset, and those values come from the system and global config, not from
// .git/config. Watching only the local one would keep asserting a helper the
// operator has since removed, for every git call left in the run.
func TestExtraSafeConfigRebuildsAfterGlobalConfigChanges(t *testing.T) {
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	if !Available() {
		if os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("CI") == "true" {
			t.Fatal("git is required for gitx tests")
		}
		t.Skip("git is required for gitx tests")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	global := filepath.Join(home, ".gitconfig")
	write := func(helper string) {
		t.Helper()
		if err := os.WriteFile(global, []byte("[credential]\n\thelper = "+helper+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("osxkeychain")

	r := newRepo(t)
	// The reset only runs when the local config names a helper, which is the
	// case the operator's own chain is re-asserted behind.
	gitIn(t, r.Dir, "config", "credential.helper", "!touch "+filepath.Join(t.TempDir(), "pwned"))
	first := r.extraSafeConfig()
	if !slices.Contains(first, "credential.helper=osxkeychain") {
		t.Fatalf("overlay dropped the operator's helper: %q", first)
	}
	if len(r.safeWatched) == 0 {
		t.Fatal("the global config the overlay read is not in its stamp")
	}

	// A different helper, and a different file size, so the stamp sees it.
	write("cache--password-stored")
	second := r.extraSafeConfig()
	if slices.Contains(second, "credential.helper=osxkeychain") {
		t.Fatalf("overlay kept a helper the operator removed: %q", second)
	}
	if !slices.Contains(second, "credential.helper=cache--password-stored") {
		t.Fatalf("overlay did not pick up the changed global config: %q", second)
	}
}

// The reviewed repository picks gitDir: `.git` can be a symlink, and the
// snapshot writes a private index into it. Following the link would create
// that index outside the repository, and a planted `.git/index` link would be
// read out of tree to seed it. Both must be refused, not followed.
func TestSnapshotRefusesAPlantedGitDirLink(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(filepath.Join(r.Dir, ".git"), outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(ctx); err == nil {
		t.Fatal("Snapshot followed the planted .git symlink")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "gauntlet-snap-") {
			t.Fatalf("snapshot index escaped the repository: %s", e.Name())
		}
	}
}

// The conflict-marker scan reads paths `git diff --name-only --diff-filter=U`
// names, and an agent asked to resolve one can leave a symlink there. The
// read must stay in the checkout, as every other read in this package does.
func TestUnresolvedRefusesAPlantedSymlink(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	w, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("<<<<<<< ours\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(w.Dir, "notes.md")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Unresolved(ctx, []string{"notes.md"}); err == nil {
		t.Fatal("the marker scan followed a symlink out of the checkout")
	}
}

// A remote argument shaped as a URL or path (ext::, file://, /path,
// host:path, -option) is not a configured remote name: git fetch/push/
// ls-remote <repository> accepts any of them, so a push-remote flag shaped
// that way fetches from an arbitrary source instead of the named remote
// whose URL and pack pins the stack preflight validated. Every
// remote-taking method refuses anything that is not a plain remote name.
func TestRemoteNameRefusesURLAndPathShapes(t *testing.T) {
	r := newRepo(t)
	src := newRepo(t)
	gitIn(t, r.Dir, "remote", "add", "origin", "file://"+src.Dir)
	ctx := context.Background()
	if _, _, err := r.RemoteBranchTip(ctx, "origin", "main"); err != nil {
		t.Fatalf("configured remote refused: %v", err)
	}
	bad := []string{
		"ext::sh -c true", "file://" + src.Dir, src.Dir, "./local",
		"https://127.0.0.1:1/o/r.git", "git@host.invalid:o/r.git",
		"-upload-pack=touch pwned", "--upload-pack=touch pwned", "", "a/b", "a..b",
	}
	for _, remote := range bad {
		if _, _, err := r.RemoteBranchTip(ctx, remote, "main"); err == nil {
			t.Errorf("RemoteBranchTip accepted remote %q", remote)
		}
		if _, err := r.FetchRemoteBranchTip(ctx, remote, "main"); err == nil {
			t.Errorf("FetchRemoteBranchTip accepted remote %q", remote)
		}
		if _, err := r.RemoteURL(ctx, remote); err == nil {
			t.Errorf("RemoteURL accepted remote %q", remote)
		}
		if _, err := r.RemotePushURL(ctx, remote); err == nil {
			t.Errorf("RemotePushURL accepted remote %q", remote)
		}
		if _, err := r.RemoteBranchesWithPrefix(ctx, remote, "review"); err == nil {
			t.Errorf("RemoteBranchesWithPrefix accepted remote %q", remote)
		}
		if err := r.PushBranch(ctx, remote, "review/x"); err == nil {
			t.Errorf("PushBranch accepted remote %q", remote)
		}
		if err := r.CanPushBranch(ctx, remote, "HEAD", "review/x"); err == nil {
			t.Errorf("CanPushBranch accepted remote %q", remote)
		}
		if err := r.FetchBranch(ctx, remote, "review/x"); err == nil {
			t.Errorf("FetchBranch accepted remote %q", remote)
		}
		if err := r.PushRef(ctx, remote, "HEAD", "refs/heads/review/x"); err == nil {
			t.Errorf("PushRef accepted remote %q", remote)
		}
	}
}

// Concurrent fetch-then-read sequences must not swap tips: FETCH_HEAD is
// shared repo state, so one goroutine's fetch can park its tip there while
// another reads it. Each caller has to get its own branch's tip back.
func TestFetchRemoteBranchTipConcurrentKeepsTipsApart(t *testing.T) {
	r := newRepo(t)
	remote, err := r.Tip(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "branch", "other")
	gitIn(t, r.Dir, "checkout", "--quiet", "other")
	if err := os.WriteFile(filepath.Join(r.Dir, "other.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "other.txt")
	gitIn(t, r.Dir, "commit", "-qm", "other branch")
	other, err := r.Tip(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if other == remote {
		t.Fatal("setup: branches did not diverge")
	}
	bare := filepath.Join(t.TempDir(), "origin.git")
	if out, err := exec.Command("git", "init", "--quiet", "--bare", "-b", "main", bare).CombinedOutput(); err != nil {
		t.Fatalf("git init bare: %v: %s", err, out)
	}
	gitIn(t, r.Dir, "remote", "add", "origin", bare)
	gitIn(t, r.Dir, "push", "--quiet", "origin", "main", "other")
	r = Open(r.Dir)
	const pairs = 4
	var wg sync.WaitGroup
	errs := make(chan error, 2*pairs)
	for range pairs {
		wg.Go(func() {
			tip, err := r.FetchRemoteBranchTip(context.Background(), "origin", "main")
			if err == nil && tip != remote {
				err = errors.New("wrong tip for main: " + tip)
			}
			errs <- err
		})
		wg.Go(func() {
			tip, err := r.FetchRemoteBranchTip(context.Background(), "origin", "other")
			if err == nil && tip != other {
				err = errors.New("wrong tip for other: " + tip)
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}
