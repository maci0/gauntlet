// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestWriterKeepsThenDiscards(t *testing.T) {
	w := &Writer{Limit: 8}
	n, err := w.Write([]byte("hello world"))
	if err != nil || n != 11 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if !w.Capped() || w.String() != "hello wo" {
		t.Fatalf("got %q hit=%v", w.String(), w.Capped())
	}
	n, err = w.Write([]byte("more"))
	if err != nil || n != 4 || w.String() != "hello wo" {
		t.Fatalf("discarded write: %d %v %q", n, err, w.String())
	}
}

// Concurrent Write with Bytes/String reads is the interleaving exec's
// copying goroutine allows; before the mutex this raced on the buffer.
// The cap is crossed under the same concurrency, so a direct Hit read
// (the pre-Capped spelling) would race the Write that sets it: every
// read here goes through Capped/String/Bytes, which take mu.
func TestWriterConcurrentWriteAndRead(t *testing.T) {
	w := &Writer{Limit: 1 << 20}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 500 {
				if _, err := w.Write([]byte("hello\n")); err != nil {
					t.Error(err)
					return
				}
				_ = w.String()
				_ = w.Bytes()
				_ = w.Capped()
			}
		})
	}
	wg.Wait()
	if w.Capped() {
		t.Fatal("Hit set under the limit")
	}
	if got := len(w.Bytes()); got != 4*500*len("hello\n") {
		t.Fatalf("len = %d, want %d", got, 4*500*len("hello\n"))
	}

	// Over the cap concurrently: writers keep setting Hit while readers
	// poll Capped. Under -race a direct Hit read here would report the
	// race the Capped spelling exists to avoid.
	w = &Writer{Limit: 16}
	for range 4 {
		wg.Go(func() {
			for range 500 {
				_, _ = w.Write([]byte("hello world, over the cap\n"))
				_ = w.Capped()
				_ = w.String()
			}
		})
	}
	wg.Wait()
	if !w.Capped() || w.String() != "hello world, ove" {
		t.Fatalf("over-cap concurrent writes: capped=%v got=%q", w.Capped(), w.String())
	}
}

func TestRedactUserinfo(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"fatal: not a git repository", "fatal: not a git repository"},
		{"https://github.com/owner/repo.git", "https://github.com/owner/repo.git"},
		{"git@github.com:owner/repo.git", "git@github.com:owner/repo.git"},
		{
			"fatal: unable to access 'https://alice:it's-secret@example.test/repo.git/': 403",
			"fatal: unable to access 'https://example.test/repo.git/': 403",
		},
		{
			"https://alice:secret@part@example.test",
			"https://example.test",
		},
		{
			"https://example.test/path/alice@example.test",
			"https://example.test/path/alice@example.test",
		},
		{
			"https://example.test?email=alice@example.test",
			"https://example.test?email=alice@example.test",
		},
		{
			"https://example.test#alice@example.test",
			"https://example.test#alice@example.test",
		},
		{
			"https://alice:s3cret@github.com/owner/repo.git",
			"https://github.com/owner/repo.git",
		},
		{
			"HTTPS://ALICE:S3CRET@github.com/owner/repo.git",
			"HTTPS://github.com/owner/repo.git",
		},
		{
			"https://alice@github.com/owner/repo.git",
			"https://github.com/owner/repo.git",
		},
		{
			"ssh://alice@github.com/owner/repo.git",
			"ssh://github.com/owner/repo.git",
		},
		{
			"fatal: unable to access 'https://alice:s3cret@github.com/owner/repo.git/': 403",
			"fatal: unable to access 'https://github.com/owner/repo.git/': 403",
		},
		{
			"https://alice:s3cret@github.com/owner/repo.git and https://bob:other@example.test/x.git",
			"https://github.com/owner/repo.git and https://example.test/x.git",
		},
	}
	for _, c := range cases {
		if got := RedactUserinfo(c.in); got != c.want {
			t.Errorf("RedactUserinfo(%q) = %q, want %q", c.in, got, c.want)
		}
		if got := RedactUserinfo(c.want); got != c.want {
			t.Errorf("RedactUserinfo is not idempotent on %q: got %q", c.want, got)
		}
	}
}

func TestFirstLineStripsUserinfo(t *testing.T) {
	in := "https://alice:s3cret@github.com/owner/repo.git\nmore\n"
	if got := FirstLine(in); got != "https://github.com/owner/repo.git" {
		t.Fatalf("FirstLine = %q", got)
	}
}

func TestRedactSecrets(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"fatal: not a git repository", "fatal: not a git repository"},
		{
			"Error: invalid request: Incorrect API key provided: sk-ant-api03-AbCdEf0123456789",
			"Error: invalid request: Incorrect API key provided: " + Redacted,
		},
		{
			"ANTHROPIC_API_KEY=sk-ant-api03-AbCdEf0123456789",
			"ANTHROPIC_API_KEY=" + Redacted,
		},
		{
			`{"client_secret": "abcd1234efgh5678"}`,
			`{"client_secret": "` + Redacted + `"}`,
		},
		{"gh auth login --with-token <<< ghp_0123456789abcdefABCDEF", "gh auth login --with-token <<< " + Redacted},
		{"github_pat_11ABCDEFG0abcdefghijkl_0123456789abcdefghijklmnopqrstuvwxyz0123456789", Redacted},
		{"AKIAIOSFODNN7EXAMPLE", Redacted},
		// Too short to be a credential, or named by a flag rather than a
		// secret-bearing variable: redacting these would cost the note its
		// meaning and leak nothing.
		{"--token-budget=1000000", "--token-budget=1000000"},
		{"--max-tokens=4096", "--max-tokens=4096"},
		{"GITHUB_TOKEN=<redacted>", "GITHUB_TOKEN=" + Redacted},
		{"token=x", "token=x"},
		// A key passed the way a command line passes one: as the value after
		// the flag, which the assignment rule above cannot see because there
		// is no "=" to key off.
		{"myagent --api-key A1b2C3d4E5f6G7h8 -p x", "myagent --api-key " + Redacted + " -p x"},
		// --bearer-token and --bot-token match secretFlagRe, but neither
		// name carries a trigram the other flag names carry, so the
		// prefilter needs its own for each or the value never reaches it.
		{"myagent --bearer-token A1b2C3d4E5f6G7h8 -p x", "myagent --bearer-token " + Redacted + " -p x"},
		{"myagent --bot-token A1b2C3d4E5f6G7h8", "myagent --bot-token " + Redacted},
		{"gh auth login --password hunter2secret", "gh auth login --password " + Redacted},
		// The flag names that carry a credential are enumerated, and these are
		// the ones that must not swallow a value which is none: a bare header
		// word, a count, and a name that is not on the list.
		{"curl -H 'authorization: A1b2C3d4E5f6G7h8'", "curl -H 'authorization: A1b2C3d4E5f6G7h8'"},
		{"--token-budget 1000000", "--token-budget 1000000"},
		{"--max-tokens 4096", "--max-tokens 4096"},
		{"--password short", "--password short"},
		// The credential in an Authorization header. Its value is whatever the
		// issuer minted, so no prefix recognizes it, and the scheme sits
		// between the name and the value, which is what the assignment rule
		// keys off. This is the line a rejected request is reported with, and
		// it outlives the run in the journal.
		{
			"curl: (22) 401: request failed: Authorization: Bearer 8f3a9c1d7e5b2a4f6c8d0e1b",
			"curl: (22) 401: request failed: Authorization: Bearer " + Redacted,
		},
		{
			"Authorization: Basic YWxhZGRpbjpvcGVuc2VzYW1l",
			"Authorization: Basic " + Redacted,
		},
		{
			"proxy-authorization: Bearer tok_0123456789abcdef",
			"proxy-authorization: Bearer " + Redacted,
		},
		// The grammar requires the scheme, so none of these carries a
		// credential and each reads as it was written: a status line naming
		// the field, a challenge naming only its scheme, a scheme with no
		// value behind it, and a filename that ends in the field's name.
		{"authorization: required", "authorization: required"},
		{"Authorization: Negotiate", "Authorization: Negotiate"},
		{"Authorization: Bearer", "Authorization: Bearer"},
		{"Authorization: Bearer short", "Authorization: Bearer short"},
		{"retry: authorization is missing", "retry: authorization is missing"},
		{"see docs/AUTHORIZATION.md", "see docs/AUTHORIZATION.md"},
		// The userinfo of a URL authenticates whoever wrote the line, and this
		// function is handed a persisted argv, which is not the single line
		// FirstLine has already cleaned.
		{"https://alice:hunter2secret@example.com/repo.git", "https://example.com/repo.git"},
		{"https://example.com/repo.git", "https://example.com/repo.git"},
		// Go's (?i) folds K (U+212A) to k and ſ (U+017F) to s, so these match
		// the ASCII patterns above. The prefilter must trip on them, or the
		// line is returned with its credential standing.
		{"TO\u212aEN=abcdefgh12345678", "TO\u212aEN=" + Redacted},
		{"PA\u017fSWORD=abcdefgh12345678", "PA\u017fSWORD=" + Redacted},
	}
	for _, c := range cases {
		if got := RedactSecrets(c.in); got != c.want {
			t.Errorf("RedactSecrets(%q) = %q, want %q", c.in, got, c.want)
		}
		if got := RedactSecrets(c.want); got != c.want {
			t.Errorf("RedactSecrets is not idempotent on %q: got %q", c.want, got)
		}
	}
}

// TestRedactSecretsFastPathMatchesScalarReference pins the hints-gated
// dispatch to running every pass unconditionally: a prefilter miss that
// skips a pass the regexes would match leaks the credential, so both
// forms must agree byte-for-byte, including near-boundary and joined
// cases an earlier pass rewrite can create for a later pass.
func TestRedactSecretsFastPathMatchesScalarReference(t *testing.T) {
	refRedact := func(s string) string {
		s = userinfoRe.ReplaceAllString(s, "$1")
		s = replaceSubmatch(s, secretFlagRe)
		s = replaceAssign(s)
		s = replaceSubmatch(s, secretAuthRe)
		return secretPrefixRe.ReplaceAllString(s, Redacted)
	}
	for _, in := range []string{
		"toke=12345678",
		"token=x password=y",
		"see docs/AUTHORIZATION.md",
		"Authorization: Bearer",
		"Authorization: Bearer short",
		"https://u:p@h/x",
		"https://example.com/repo.git",
		"hunter2secret@example.com",
		"API_KEY=1234567",
		"API_KEY=12345678",
		"--token 1234567",
		"--token 12345678",
		"git@github.com:owner/repo.git",
		"xoxb-1234567890abcdef",
		"glpat-1234567890abcdef",
		"AKIAIOSFODNN7EXAMPLE",
		"ghp_0123456789abcdef",
		"sk-1234567890abcdef",
		"toke=12345678 password=abcdefghij",
		"--password hunter2secret",
		"proxy-authorization: Bearer tok_0123456789abcdef",
		"Authorization: Basic YWxhZGRpbjpvcGVuc2VzYW1l",
		// A non-ASCII byte before a URL arms the gated passes but
		// proves nothing about a scheme later in the line: returning
		// there with url unset skipped the userinfo pass and left
		// the credential standing.
		"héllo https://alice:hunter2secret@example.com/repo.git",
		"é https://alice:hunter2secret@example.com/repo.git",
		"TO\u212aEN=abcd1234efgh https://u:p@h/x",
		"https://alice:hunter2secret@example.com/repo.git héllo",
	} {
		if got, want := RedactSecrets(in), refRedact(in); got != want {
			t.Errorf("RedactSecrets(%q)=%q, scalar reference %q", in, got, want)
		}
	}
}

func TestFirstLineRedactsCredentialsAndStopsAtTheNewline(t *testing.T) {
	in := "authentication failed: ANTHROPIC_API_KEY=sk-ant-api03-AbCdEf0123456789\nmore\n"
	want := "authentication failed: ANTHROPIC_API_KEY=" + Redacted
	if got := FirstLine(in); got != want {
		t.Fatalf("FirstLine = %q, want %q", got, want)
	}
}

func TestCleanPATH(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{":/usr/bin::./bin:bin:/usr/local/bin:", "/usr/bin:/usr/local/bin"},
		{"/bin", "/bin"},
		{"relative/path:.:", ""},
	}
	for _, c := range cases {
		if got := CleanPATH(c.in); got != c.want {
			t.Errorf("CleanPATH(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWriterUnlimited(t *testing.T) {
	w := &Writer{Limit: 0}
	n, err := w.Write([]byte("hello world"))
	if err != nil || n != 11 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if w.Capped() || w.String() != "hello world" {
		t.Fatalf("unlimited write: hit=%v, got=%q", w.Capped(), w.String())
	}
	n, err = w.Write([]byte(" more"))
	if err != nil || n != 5 || w.String() != "hello world more" {
		t.Fatalf("second write: %d %v %q", n, err, w.String())
	}
}

func TestGuard(t *testing.T) {
	ctx := context.Background()
	cmd := exec.CommandContext(ctx, "sleep", "5")
	wait := 250 * time.Millisecond
	Guard(cmd, wait)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatal("Guard must set Setpgid = true")
	}
	if cmd.WaitDelay != wait {
		t.Fatalf("WaitDelay = %v, want %v", cmd.WaitDelay, wait)
	}
	if cmd.Cancel == nil {
		t.Fatal("Guard must set Cancel func")
	}
	if err := cmd.Cancel(); err != nil {
		t.Fatalf("Cancel before start = %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Cancel(); err != nil {
		t.Fatalf("Cancel running process = %v", err)
	}
	_ = cmd.Wait()

	// A zero or negative PID must not reach syscall.Kill: the group id is
	// negated before the call, so -0 and --1 name the caller's own process
	// group and would kill this test binary. The only way to see that is to
	// leave a real child running and check it afterwards, since Cancel
	// returns nil either way.
	victim := exec.Command("sleep", "30")
	victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = victim.Process.Kill()
		_ = victim.Wait()
	})

	for _, pid := range []int{0, -1} {
		dummy := exec.Command("sleep", "5")
		Guard(dummy, wait)
		dummy.Process = &os.Process{Pid: pid}
		if err := dummy.Cancel(); err != nil {
			t.Fatalf("Cancel with pid %d = %v", pid, err)
		}
		if err := victim.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("Cancel with pid %d signalled the caller's process group: %v", pid, err)
		}
	}
}

func TestBound(t *testing.T) {
	ctx := context.Background()
	cmd := exec.CommandContext(ctx, "sh", "-c", "printf '1234567890extra'; printf 'abcdefghijextra' >&2")
	out, errOut := Bound(cmd, 10, time.Second)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if !out.Capped() || out.String() != "1234567890" {
		t.Fatalf("out: hit=%v got=%q", out.Capped(), out.String())
	}
	if !errOut.Capped() || errOut.String() != "abcdefghij" {
		t.Fatalf("errOut: hit=%v got=%q", errOut.Capped(), errOut.String())
	}
}

func TestAbsPATH(t *testing.T) {
	t.Setenv("PATH", ":/usr/bin::./local:/bin:")
	got := AbsPATH()
	want := "/usr/bin:/bin"
	if got != want {
		t.Fatalf("AbsPATH = %q, want %q", got, want)
	}
}

func TestAbsPATHFallsBackWhenUnset(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")

	got := AbsPATH()
	if !strings.HasPrefix(got, bin+string(os.PathListSeparator)) {
		t.Fatalf("AbsPATH with an empty PATH = %q, want it to lead with the $HOME fallback %q", got, bin)
	}
	// The fallback is a PATH like any other, so it holds only real absolute
	// directories: a relative or empty segment would resolve in the tree a
	// review chdirs into.
	for _, dir := range filepath.SplitList(got) {
		if dir == "" || !filepath.IsAbs(dir) {
			t.Fatalf("fallback carries the non-absolute segment %q", dir)
		}
	}
}

func TestLookPathFindsGitWithoutPATH(t *testing.T) {
	// git is what every run needs first, and with no PATH to search it was
	// the one executable the empty-PATH fallback did not reach: a box that
	// launchd or systemd started found its agent CLI and then failed with
	// "git is not available".
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("PATH", "")
	got := LookPath("git")
	if got == "" {
		t.Fatal("LookPath(git) with an empty PATH = \"\", want the system prefix to be searched")
	}
	// Non-empty is not enough: the fallback must resolve to this git
	// (absolute, executable, named git), not to something planted in the
	// working tree. A relative or CWD-relative result would pass the
	// empty check above and still break every git launch after a chdir.
	if filepath.Base(got) != "git" || !filepath.IsAbs(got) {
		t.Fatalf("LookPath(git) with an empty PATH = %q, want an absolute .../git in a system prefix", got)
	}
	// The temp dir is a CWD a planted ./git could shadow; the result must
	// not live under it.
	if wd, err := os.Getwd(); err == nil && wd != "" && strings.HasPrefix(got, wd+string(os.PathSeparator)) {
		t.Fatalf("LookPath(git) resolved inside the working tree %q: %q", wd, got)
	}
}

// A PATH that cleans to nothing searches nothing, whatever it held: a
// wrapper that exports only a relative entry (or empty segments) hands the
// process the same no-PATH box launchd does, and the fallback is what finds
// git and the agents there. Gating it on the raw string being empty left
// that box with an empty search path and every launch failing.
func TestAbsPATHFallsBackWhenNothingUsable(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for _, raw := range []string{"", ":", "./local:bin", "::"} {
		t.Setenv("PATH", raw)
		got := AbsPATH()
		if !strings.HasPrefix(got, bin+string(os.PathListSeparator)) {
			t.Errorf("AbsPATH with PATH=%q = %q, want it to lead with the $HOME fallback %q", raw, got, bin)
		}
		for _, dir := range filepath.SplitList(got) {
			if dir == "" || !filepath.IsAbs(dir) {
				t.Errorf("AbsPATH with PATH=%q carries the non-absolute segment %q", raw, dir)
			}
		}
	}
	// A PATH with one usable entry keeps the operator's entries and gains
	// nothing: the fallback is for having nowhere to search, not a prefix
	// every lookup pays for.
	t.Setenv("PATH", "./local:/usr/bin")
	if got := AbsPATH(); got != "/usr/bin" {
		t.Errorf("AbsPATH with a usable entry = %q, want only that entry", got)
	}
}

func TestAbsPATHEnv(t *testing.T) {
	t.Setenv("PATH", ":/usr/bin::./local:/bin:")
	env := AbsPATHEnv()
	var got string
	found := false
	for _, kv := range env {
		if after, ok := strings.CutPrefix(kv, "PATH="); ok {
			got = after
			found = true
			break
		}
	}
	if !found {
		t.Fatal("PATH not found in AbsPATHEnv output")
	}
	want := "/usr/bin:/bin"
	if got != want {
		t.Fatalf("PATH in AbsPATHEnv = %q, want %q", got, want)
	}
}

// A pin spelled behind an ambient entry of the same key pins nothing: the
// child inherits duplicates verbatim and getenv returns the first, so the
// overlay has to drop the ambient entry for the pin to be the value read.
func TestOverlayEnvReplacesAmbientEntries(t *testing.T) {
	t.Setenv("GAUNTLET_OVERLAY_PROBE", "ambient")
	env := OverlayEnv([]string{"GAUNTLET_OVERLAY_PROBE=pinned", "GAUNTLET_OVERLAY_NEW=only"})
	values := func(key string) []string {
		var out []string
		for _, kv := range env {
			if after, ok := strings.CutPrefix(kv, key+"="); ok {
				out = append(out, after)
			}
		}
		return out
	}
	if got := values("GAUNTLET_OVERLAY_PROBE"); !slices.Equal(got, []string{"pinned"}) {
		t.Fatalf("GAUNTLET_OVERLAY_PROBE entries = %q, want exactly [%s]", got, "pinned")
	}
	if got := values("GAUNTLET_OVERLAY_NEW"); !slices.Equal(got, []string{"only"}) {
		t.Fatalf("GAUNTLET_OVERLAY_NEW entries = %q, want exactly [%s]", got, "only")
	}
	if env := OverlayEnv(nil); len(env) == 0 {
		t.Fatal("OverlayEnv(nil) returned an empty environment")
	}
	// A repeated key in the pin set drops the ambient entry once and the
	// pins ride verbatim (the child's first match wins, which is the
	// first pin); the overlay's drop test is a set, so the duplicate pin
	// must not resurrect the ambient value between them.
	overlay := OverlayOn([]string{"A=ambient", "B=keep"}, []string{"A=one", "A=two"})
	if !slices.Equal(overlay, []string{"B=keep", "A=one", "A=two"}) {
		t.Fatalf("OverlayOn with a repeated key = %q, want the ambient entry dropped and both pins appended", overlay)
	}
	// The empty-extra path must not hand env itself back: callers filter
	// the result in place (EnvIn), so an alias would let one caller's
	// rewrite corrupt a slice another lane still holds.
	base := []string{"A=1", "B=2"}
	clone := OverlayOn(base, nil)
	clone[0] = "A=corrupted"
	if base[0] != "A=1" {
		t.Fatalf("OverlayOn(env, nil) aliases env: base = %v", base)
	}
}

func TestEnvInNamesTheChildDirectory(t *testing.T) {
	const stale = "/somewhere/else"
	t.Setenv("PWD", stale)
	dir := t.TempDir()
	var named []string
	for _, kv := range EnvIn(dir) {
		if pwd, ok := strings.CutPrefix(kv, "PWD="); ok {
			named = append(named, pwd)
		}
	}
	if !slices.Equal(named, []string{dir}) {
		t.Fatalf("PWD entries = %q, want exactly [%s]", named, dir)
	}
	var kept []string
	for _, kv := range EnvIn("") {
		if pwd, ok := strings.CutPrefix(kv, "PWD="); ok {
			kept = append(kept, pwd)
		}
	}
	if !slices.Equal(kept, []string{stale}) {
		t.Fatalf("EnvIn(\"\") PWD entries = %q, want the inherited %s", kept, stale)
	}
}

func TestLookPath(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "mytool")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := LookPath("mytool"); got != bin {
		t.Fatalf("LookPath(mytool) = %q, want %q", got, bin)
	}
	if got := LookPath(bin); got != bin {
		t.Fatalf("LookPath(%q) = %q, want %q", bin, got, bin)
	}
	if got := LookPath("nonexistent"); got != "" {
		t.Fatalf("LookPath(nonexistent) = %q, want empty", got)
	}

	// A bare "./name" has to reach the relative branch: filepath.Join
	// cleans it to "name", which is the plain PATH lookup asserted above and
	// would leave the absolute-path conversion untested.
	relBin := "./mytool"
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWd) }()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	if got := LookPath(relBin); got != bin {
		t.Fatalf("LookPath(%q) = %q, want absolute %q", relBin, got, bin)
	}
}

// A path that names a directory or a file without an execute bit is not
// runnable, and LookPath says so with an empty result rather than handing the
// caller something exec will fail on later.
func TestLookPathRejectsWhatItCannotRun(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(plain, []byte("not a program\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "bin")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{dir, sub, plain, "./notes.txt", filepath.Join(sub, "..", "notes.txt")} {
		if got := LookPath(name); got != "" {
			t.Errorf("LookPath(%q) = %q, want empty", name, got)
		}
	}
}

// A caller that memoizes an answer under the PATH it read has to look the name
// up on that PATH: LookPathIn is the only entry point that resolves against the
// string it is handed rather than against whatever the environment says now.
func TestLookPathInUsesTheGivenPATH(t *testing.T) {
	given := t.TempDir()
	other := t.TempDir()
	for _, dir := range []string{given, other} {
		bin := filepath.Join(dir, "mytool")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", other)
	want := filepath.Join(given, "mytool")
	if got := LookPathIn(given, "mytool"); got != want {
		t.Fatalf("LookPathIn(%q, mytool) = %q, want %q", given, got, want)
	}
	if got := LookPathIn(given, "nonexistent"); got != "" {
		t.Fatalf("LookPathIn over an empty directory = %q, want empty", got)
	}
	if got := LookPath("mytool"); got != filepath.Join(other, "mytool") {
		t.Fatalf("LookPath reads PATH=other: = %q, want %q", got, filepath.Join(other, "mytool"))
	}
}

func TestShQuote(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"simple", "'simple'"},
		{"has spaces", "'has spaces'"},
		{"it's working", `'it'\''s working'`},
		{"$(touch /tmp/pwn)", `'$(touch /tmp/pwn)'`},
		{"`rm -rf /`", "'`rm -rf /`'"},
		{`"double quotes"`, `'"double quotes"'`},
		{"multi'quote'test", `'multi'\''quote'\''test'`},
	}
	for _, tc := range cases {
		if got := ShQuote(tc.in); got != tc.want {
			t.Errorf("ShQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOutcomeNamesTheDeadline(t *testing.T) {
	if err := Outcome(context.Background(), nil); err != nil {
		t.Fatalf("a successful run reported %v", err)
	}
	// A child that failed on its own keeps its own error, untouched.
	own := errors.New("exit status 128")
	if got := Outcome(context.Background(), own); !errors.Is(got, own) {
		t.Fatalf("Outcome = %v, want the child's own error", got)
	}
	// A child the deadline killed must not read as a crash: "signal: killed"
	// says nothing, and the commonest cause is a hung remote.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	killed := errors.New("signal: killed")
	got := Outcome(ctx, killed)
	if !errors.Is(got, context.Canceled) {
		t.Errorf("Outcome = %v, want it to report the cancel", got)
	}
	if !errors.Is(got, killed) {
		t.Errorf("Outcome = %v, want it to keep the child's error", got)
	}
	if !strings.Contains(got.Error(), "context canceled") {
		t.Errorf("Outcome = %q, want the cancel named in the text", got)
	}
}

func TestKillGroup(t *testing.T) {
	KillGroup(nil, syscall.SIGKILL)
	KillGroup(&exec.Cmd{}, syscall.SIGKILL)
	KillGroup(&exec.Cmd{Process: &os.Process{Pid: 0}}, syscall.SIGKILL)
	KillGroup(&exec.Cmd{Process: &os.Process{Pid: -1}}, syscall.SIGKILL)

	// Same contract as the Cancel case above, observed the only way it can
	// be: a live child in its own group must survive a call that names a
	// caller-scoped pid.
	victim := exec.Command("sleep", "30")
	victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = victim.Process.Kill()
		_ = victim.Wait()
	}()
	for _, pid := range []int{0, -1} {
		KillGroup(&exec.Cmd{Process: &os.Process{Pid: pid}}, syscall.SIGKILL)
		if err := victim.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("KillGroup with pid %d signalled the caller's process group: %v", pid, err)
		}
	}

	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	KillGroup(cmd, syscall.SIGKILL)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected killed process to return exit error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("process was not terminated by KillGroup")
	}
}

// SleepCtx is the wait every backoff loop relies on: false means the caller
// must stop now, true means the full delay elapsed. Swapping the two returns
// would make a cancelled context keep retrying and a live one quit at once.
// The elapsed case cannot be checked by the return alone: a SleepCtx that
// returned true at once for any live context would pass a millisecond
// delay while dropping every backoff wait, so the live cases assert the
// wait actually happened (a lower bound only, which a loaded machine
// cannot falsely fail) beside the return.
func TestSleepCtxReportsCancelVsElapsed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if SleepCtx(ctx, time.Hour) {
		t.Fatal("SleepCtx with a cancelled context = true, want false (caller must stop)")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("SleepCtx on cancelled context blocked %v for a 1h delay", d)
	}
	if !SleepCtx(context.Background(), 0) {
		t.Fatal("SleepCtx with a live context and zero delay = false, want true")
	}
	const delay = 50 * time.Millisecond
	start = time.Now()
	if !SleepCtx(context.Background(), delay) {
		t.Fatal("SleepCtx with a live context = false, want true after the delay")
	}
	if d := time.Since(start); d < delay {
		t.Fatalf("SleepCtx returned true after %v for a %v delay, want the full wait elapsed (an immediate true drops the backoff)", d, delay)
	}
	// A delay that is already past on a live context elapses at once.
	if !SleepCtx(context.Background(), -time.Hour) {
		t.Fatal("SleepCtx with a live context and a past delay = false, want true")
	}
}
