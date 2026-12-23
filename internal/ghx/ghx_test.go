// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ghx

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/runx"
)

func TestParseRemote(t *testing.T) {
	for _, c := range []struct {
		raw, repo, host string
	}{
		{"https://github.com/owner/project.git", "owner/project", "github.com"},
		{"https://user:pass@github.com/owner/project.git", "owner/project", "github.com"},
		{"git@github.com:owner/project.git", "owner/project", "github.com"},
		{"ssh://git@git.example.com/owner/project.git", "owner/project", "git.example.com"},
		// A trailing slash is the spelling a browser address bar hands over,
		// and git stores a remote URL exactly as it was typed. It used to
		// leave an empty last path segment, so the OWNER/REPO check counted
		// two slashes and a stacked run refused the remote outright.
		{"https://github.com/owner/project", "owner/project", "github.com"},
		{"https://github.com/owner/project/", "owner/project", "github.com"},
		{"https://github.com/owner/project.git/", "owner/project", "github.com"},
		{"git@github.com:owner/project/", "owner/project", "github.com"},
		{"git@github.com:/owner/project.git", "owner/project", "github.com"},
		{"ssh://git@ssh.github.com:443/owner/project.git", "owner/project", "github.com"},
	} {
		repo, host, err := ParseRemote(c.raw)
		if err != nil || repo != c.repo || host != c.host {
			t.Errorf("ParseRemote(%q) = %q, %q, %v", c.raw, repo, host, err)
		}
	}
	for _, raw := range []string{"", "/tmp/repo.git", "https://github.com/only-owner",
		"https://github.com/only-owner/", "https://github.com/owner/group/project",
		// One slash is not OWNER/REPO when either side is empty. `.git` as the
		// repo name strips to a trailing slash; a double slash leaves a
		// leading one. Both used to pass the count==1 check.
		"https://github.com/owner/.git", "https://github.com//repo",
		// url.Parse percent-decodes the path, so a name carrying an encoded
		// control, space, or separator arrives here decoded: `%0A` becomes a
		// newline inside the repo name the selector hands to gh, and `%20` a
		// space. A GitHub owner or repo name holds neither, and the ssh form
		// below carries the same bytes raw.
		"https://github.com/owner/project%0Aevil", "https://github.com/owner%20x/project",
		"https://github.com/owner/project%3Fq", "https://github.com/owner/project%23frag",
		"https://github.com/owner/pro ject", "git@github.com:owner/pro%2Fject",
		// The error that names the repository goes to a terminal.
		"git@github.com:owner/pro\x1b[2Kject", "git@github.com:own\u202eer/project",
		// "." and ".." are path segments, not names: the selector handed to
		// gh would resolve them against the host root rather than naming a
		// repository under it.
		"https://github.com/../project", "https://github.com/owner/..",
		"https://github.com/./project", "https://github.com/owner/."} {
		if _, _, err := ParseRemote(raw); err == nil {
			t.Errorf("ParseRemote(%q) accepted a non-GitHub repository", raw)
		}
	}
}

// A remote URL can plant a host that looks like a gh option, and Preflight
// hands the selector to `gh repo view` as a bare positional. url.Parse accepts
// a leading-dash host, so the shape check has to refuse one.
func TestParseRemoteRejectsOptionShapedHost(t *testing.T) {
	for _, raw := range []string{
		"https://--repo/owner/project",
		"https://-R/owner/project",
		"git@--json:owner/project",
		"ssh://git@--web/owner/project.git",
	} {
		repo, host, err := ParseRemote(raw)
		if err == nil {
			t.Errorf("ParseRemote(%q) = %q, %q, nil; want a leading-dash host refused", raw, repo, host)
		}
	}
}

func TestParseRemoteErrorRedactsUserinfo(t *testing.T) {
	cases := []string{
		"https://alice:s3cret@github.com/owner/group/project",
		"https://alice:s3cret@",
		"https://alice:s3cret@github.com/only-owner",
	}
	for _, raw := range cases {
		_, _, err := ParseRemote(raw)
		if err == nil {
			t.Errorf("ParseRemote(%q) accepted", raw)
			continue
		}
		msg := err.Error()
		if strings.Contains(msg, "s3cret") || strings.Contains(msg, "alice:") ||
			strings.Contains(msg, "alice@") {
			t.Errorf("ParseRemote(%q) error leaked userinfo: %q", raw, msg)
		}
	}
}

// FuzzParseRemote drives the Git remote URL parser with arbitrary strings
// from a reviewed repository's config. The result is passed to gh as --repo
// and --hostname, so whatever is accepted must be exactly one non-empty owner
// and one non-empty name on a non-empty host, and parsing must be
// deterministic.
func FuzzParseRemote(f *testing.F) {
	seeds := []string{
		"https://github.com/owner/project.git",
		"git@github.com:owner/project.git",
		"ssh://git@git.example.com/owner/project.git",
		"https://github.com/owner/project",
		"https://github.com/owner/project/",
		"https://github.com/owner/project.git/",
		"git@github.com:owner/project/",
		"https://user:pass@github.com/owner/project.git",
		"https://github.com:443/owner/project",
		"https://github.com/owner/project.git?x=1",
		"https://github.com/owner/project.git#frag",
		"https://github.com/owner/.git",
		"https://github.com//repo",
		"https://github.com/only-owner",
		"https://github.com/owner/group/project",
		"git@github.com:owner/project",
		"git@github.com/owner/project.git",
		"ssh://git@github.com/owner/project.git/",
		"file:///tmp/repo.git",
		"ext::sh -c evil",
		"/tmp/repo.git",
		"",
		"   ",
		"git@",
		"https://github.com/owner/project.git.git",
		"https://[::1]/owner/project.git",
		"git@github.com:owner/project.git/",
		"HTTPS://GITHUB.COM/Owner/Project.GIT",
		"https://github.com/ow ner/repo",
		"javascript:alert(1)",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		repo, host, err := ParseRemote(raw)
		repo2, host2, err2 := ParseRemote(raw)
		if (err == nil) != (err2 == nil) || repo != repo2 || host != host2 {
			t.Fatalf("ParseRemote(%q) is not deterministic: (%q, %q, %v) vs (%q, %q, %v)",
				raw, repo, host, err, repo2, host2, err2)
		}
		if strings.TrimSpace(raw) == "" {
			if err == nil {
				t.Fatalf("empty remote was accepted as %q %q", repo, host)
			}
			return
		}
		if err != nil {
			if repo != "" || host != "" {
				t.Fatalf("rejected remote still returned %q %q", repo, host)
			}
			return
		}
		if host == "" {
			t.Fatalf("accepted %q with an empty host", raw)
		}
		owner, name, ok := strings.Cut(repo, "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			t.Fatalf("accepted %q as repo %q, which is not OWNER/REPO", raw, repo)
		}
	})
}

func TestClientPreflightFindAndCreate(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "args")
	script := `#!/bin/sh
printf '<%s>\n' "$@" >> "$GH_TEST_LOG"
case "$1 $2" in
  "auth status") exit 0 ;;
  "repo view") echo '{"nameWithOwner":"owner/repo"}'; exit 0 ;;
  "pr list") echo '[{"url":"https://github.com/owner/repo/pull/7","headRefName":"child","baseRefName":"base"}]'; exit 0 ;;
  "pr create") echo 'https://github.com/owner/repo/pull/8'; exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GH_TEST_LOG", logPath)
	c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}
	if err := c.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Find(context.Background(), "child", "base"); err != nil || got != "https://github.com/owner/repo/pull/7" {
		t.Fatalf("Find = %q, %v", got, err)
	}
	marker := filepath.Join(dir, "must-not-exist")
	title := "fix: literal $(touch " + marker + ")"
	if got, err := c.Create(context.Background(), "child", "base", title, "body"); err != nil || got != "https://github.com/owner/repo/pull/8" {
		t.Fatalf("Create = %q, %v", got, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("PR title was evaluated by a shell")
	}
}

func TestClientReportsAuthenticationFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho logged-out >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	err := (Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}).Preflight(context.Background())
	if err == nil {
		t.Fatal("logged-out gh passed preflight")
	}
}

func TestClientRejectsForeignOrNonHTTPSPRURL(t *testing.T) {
	c := Client{Host: "github.com"}
	for _, raw := range []string{"http://github.com/owner/repo/pull/1", "https://evil.example/pr/1", "\x1b]52;bad"} {
		if _, err := c.validateURL(raw); err == nil {
			t.Errorf("accepted PR URL %q", raw)
		}
	}
}

// A fork workflow pushes heads into another account. Both PR discovery and
// creation must qualify the head as OWNER:BRANCH, or GitHub looks for the
// branch in the base repository and never finds it.
func TestClientQualifiesCrossForkHead(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "args")
	// gh accepts OWNER:BRANCH for `pr create --head` and documents that
	// `pr list --head` does not support it, answering nothing when given it.
	// This fake enforces both, so sending the qualified form to the filter
	// fails the test instead of silently finding no PR.
	script := `#!/bin/sh
printf '<%s>\n' "$@" >> "$GH_TEST_LOG"
case "$1 $2" in
  "pr list")
    for a in "$@"; do
      case "$a" in *:*) echo 'owner:branch not supported for --head' >&2; exit 1 ;; esac
    done
    printf '[{"url":"https://github.com/owner/repo/pull/7","headRefName":"child","baseRefName":"base","headRepositoryOwner":{"login":"%s"}}]\n' "$GH_TEST_HEAD_OWNER"
    exit 0 ;;
  "pr create") echo 'https://github.com/owner/repo/pull/9'; exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GH_TEST_LOG", logPath)
	t.Setenv("GH_TEST_HEAD_OWNER", "fork")
	c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com", HeadOwner: "fork"}

	got, err := c.Find(context.Background(), "child", "base")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://github.com/owner/repo/pull/7" {
		t.Fatalf("cross-fork Find = %q, want the fork's own PR", got)
	}
	if _, err := c.Create(context.Background(), "child", "base", "t", "b"); err != nil {
		t.Fatal(err)
	}
	logBody, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBody), "<pr>\n<list>") ||
		!strings.Contains(string(logBody), "<--head>\n<child>") {
		t.Fatalf("the head filter must be the bare branch name:\n%s", logBody)
	}
	if !strings.Contains(string(logBody), "<--head>\n<fork:child>") {
		t.Fatalf("pr create must qualify the head with the push owner:\n%s", logBody)
	}

	// Another fork carrying the same branch name against the same base is a
	// different pull request; reusing it would publish into someone else's.
	t.Setenv("GH_TEST_HEAD_OWNER", "stranger")
	if got, err := c.Find(context.Background(), "child", "base"); err != nil || got != "" {
		t.Fatalf("Find matched a foreign fork's PR: %q, %v", got, err)
	}
}

// A same-repo run filters by a bare branch name too, and stack branch names
// are derived from a public base commit. A PR opened from a stranger's fork
// under such a name must not be taken for the run's own layer.
func TestClientIgnoresForeignHeadWithoutAFork(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1 $2" in
  "pr list")
    printf '[{"url":"https://github.com/owner/repo/pull/3","headRefName":"child","baseRefName":"base","headRepositoryOwner":{"login":"%s"}}]\n' "$GH_TEST_HEAD_OWNER"
    exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com"} // pushes to the base repo

	t.Setenv("GH_TEST_HEAD_OWNER", "stranger")
	if got, err := c.Find(context.Background(), "child", "base"); err != nil || got != "" {
		t.Fatalf("Find adopted a stranger's fork PR: %q, %v", got, err)
	}
	t.Setenv("GH_TEST_HEAD_OWNER", "owner")
	if got, err := c.Find(context.Background(), "child", "base"); err != nil ||
		got != "https://github.com/owner/repo/pull/3" {
		t.Fatalf("Find missed the run's own PR: %q, %v", got, err)
	}
	// A deleted head repository reports no owner; the branch checks that
	// follow decide, so Find must not filter it out here.
	t.Setenv("GH_TEST_HEAD_OWNER", "")
	if got, err := c.Find(context.Background(), "child", "base"); err != nil ||
		got != "https://github.com/owner/repo/pull/3" {
		t.Fatalf("Find dropped an owner-less candidate: %q, %v", got, err)
	}
}

// A create that fails after GitHub accepted it (timeout, "already exists")
// must return the existing PR rather than error, or a stacked retry opens a
// second PR or stops a layer that is already published.
func TestCreateReusesExistingPRWhenCreateFails(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1 $2" in
  "pr create") echo 'a pull request already exists' >&2; exit 1 ;;
  "pr list")
    echo '[{"url":"https://github.com/owner/repo/pull/7","headRefName":"child","baseRefName":"base","headRepositoryOwner":{"login":"owner"}}]'
    exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}
	got, err := c.Create(context.Background(), "child", "base", "t", "b")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://github.com/owner/repo/pull/7" {
		t.Fatalf("Create = %q, want the existing PR", got)
	}
}

// gh prints the URL then dies: the process fails, stdout still names the PR.
func TestCreateKeepsURLWhenProcessFailsAfterPrintingIt(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1 $2" in
  "pr create") echo 'https://github.com/owner/repo/pull/8'; exit 1 ;;
  "pr list") echo '[]'; exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}
	got, err := c.Create(context.Background(), "child", "base", "t", "b")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://github.com/owner/repo/pull/8" {
		t.Fatalf("Create = %q, want the URL gh printed before failing", got)
	}
}

func TestCreateStillFailsWhenNoPRExists(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1 $2" in
  "pr create") echo denied >&2; exit 1 ;;
  "pr list") echo '[]'; exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}
	if _, err := c.Create(context.Background(), "child", "base", "t", "b"); err == nil {
		t.Fatal("Create succeeded with no PR and a failed gh")
	}
}

// A gh that exits 0 without printing a URL (or prints a non-URL line) must
// not be read as success: createdURL accepts only a valid PR URL, Find finds
// nothing, and the tail must error rather than return the junk or an empty
// string as a URL. A regression there publishes an empty/invalid URL as the
// layer's PR and the run reports success with nothing opened.
func TestCreateRejectsExitZeroNonURLAndEmptyOutput(t *testing.T) {
	cases := []struct{ name, createOut string }{
		{"non-URL line", "created something\n"},
		{"foreign URL", "https://evil.example/owner/repo/pull/9\n"},
		{"empty stdout", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body := "created something"
			if tc.name == "foreign URL" {
				body = "https://evil.example/owner/repo/pull/9"
			}
			script := "#!/bin/sh\ncase \"$1 $2\" in\n"
			if tc.createOut != "" {
				script += "  \"pr create\") echo '" + body + "'; exit 0 ;;\n"
			} else {
				script += "  \"pr create\") exit 0 ;;\n"
			}
			script += "  \"pr list\") echo '[]'; exit 0 ;;\nesac\nexit 2\n"
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}
			url, err := c.Create(context.Background(), "child", "base", "t", "b")
			if err == nil {
				t.Fatalf("Create(%s) = %q, nil; want error: a non-URL/empty stdout is not a created PR", tc.name, url)
			}
			if url != "" {
				t.Fatalf("Create(%s) returned URL %q alongside error %v", tc.name, url, err)
			}
		})
	}
}

func TestValidateURLRejectsUserinfo(t *testing.T) {
	c := Client{Repo: "owner/repo", Host: "github.com"}
	for _, bad := range []string{
		"https://user:pass@github.com/owner/repo/pull/1",
		"https://user@github.com/owner/repo/pull/1",
		"http://github.com/owner/repo/pull/1",
		"https://evil.com/owner/repo/pull/1",
	} {
		if _, err := c.validateURL(bad); err == nil {
			t.Errorf("validateURL(%q) should have failed", bad)
		}
	}
	if _, err := c.validateURL("https://github.com/owner/repo/pull/1"); err != nil {
		t.Errorf("validateURL valid PR URL failed: %v", err)
	}
}

// Create's tail errors twice over when Find itself fails: with an exit-0
// empty create the message must name the recovery-find failure, so an
// operator can tell a gh outage from a gh that simply printed nothing.
func TestCreateNamesRecoveryFindFailureOnEmptyOutput(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1 $2\" in\n  \"pr create\") exit 0 ;;\n  \"pr list\") echo 'list blew up' >&2; exit 1 ;;\nesac\nexit 2\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	c := Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}
	_, err := c.Create(context.Background(), "child", "base", "t", "b")
	if err == nil || !strings.Contains(err.Error(), "recovery find") {
		t.Fatalf("Create err = %v, want it to name the recovery-find failure", err)
	}
}

// The selector for a GHES host is host-qualified so gh addresses the right
// forge; dropping the host prefix would make gh resolve against github.com.
// Every other test uses github.com, where the two forms coincide.
func TestSelectorQualifiesEnterpriseHost(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '<%s>\\n' \"$@\" >> \"$GH_TEST_LOG\"\ncase \"$1 $2\" in\n  \"pr list\") echo '[{\"url\":\"https://git.example.com/owner/repo/pull/5\",\"headRefName\":\"child\",\"baseRefName\":\"base\",\"headRepositoryOwner\":{\"login\":\"owner\"}}]'; exit 0 ;;\n  \"pr create\") echo 'https://git.example.com/owner/repo/pull/6'; exit 0 ;;\nesac\nexit 2\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GH_TEST_LOG", logPath)
	c := Client{Dir: dir, Repo: "owner/repo", Host: "git.example.com"}
	if got, err := c.Find(context.Background(), "child", "base"); err != nil || got != "https://git.example.com/owner/repo/pull/5" {
		t.Fatalf("enterprise Find = %q, %v", got, err)
	}
	if got, err := c.Create(context.Background(), "child", "base", "t", "b"); err != nil || got != "https://git.example.com/owner/repo/pull/6" {
		t.Fatalf("enterprise Create = %q, %v", got, err)
	}
	logBody, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBody), "<--repo>\n<git.example.com/owner/repo>") {
		t.Fatalf("enterprise selector not host-qualified:\n%s", logBody)
	}
	if strings.Contains(string(logBody), "<--repo>\n<owner/repo>") {
		t.Fatalf("enterprise run used the bare repo selector:\n%s", logBody)
	}
}

func TestAvailable(t *testing.T) {
	dir := t.TempDir()
	ghBin := filepath.Join(dir, "gh")
	if err := os.WriteFile(ghBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)
	if !Available() {
		t.Fatal("Available() = false with mock gh in PATH")
	}

	// Containment: relative or empty PATH components must not pick up a planted
	// executable in cwd. An empty PATH is not the same claim: it falls back to
	// the fixed absolute prefixes, so gh resolves on a box that launchd or
	// systemd started, and the question is which file it resolved to.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	plantedDir := t.TempDir()
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	if err := os.Chdir(plantedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("gh", []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	planted := filepath.Join(plantedDir, "gh")
	for _, path := range []string{"", ":/nonexistent", ".", dir + string(os.PathListSeparator) + "."} {
		t.Setenv("PATH", path)
		got := runx.LookPath("gh")
		if got == planted {
			t.Fatalf("PATH %q resolved the planted gh in cwd", path)
		}
		// Empty/relative PATH falls back to the absolute system prefixes,
		// so whatever resolves must be absolute and outside the planted
		// cwd. A relative result here would let cwd shadow the real gh on
		// a launchd/systemd box the same way the runx git test guards.
		if path == "" && got != "" {
			if !filepath.IsAbs(got) || filepath.Base(got) != "gh" {
				t.Fatalf("PATH %q resolved %q, want an absolute .../gh in a system prefix", path, got)
			}
			if strings.HasPrefix(got, plantedDir+string(os.PathSeparator)) {
				t.Fatalf("PATH %q resolved inside the planted cwd %q: %q", path, plantedDir, got)
			}
		}
		// Any resolution from a relative/empty PATH must be absolute: a
		// relative "gh" would pass the planted equality above yet still
		// resolve through cwd at exec time.
		if got != "" && !filepath.IsAbs(got) {
			t.Fatalf("PATH %q resolved relative %q, want absolute or empty", path, got)
		}
	}
}

// FuzzMatchPull covers the decode of `gh pr list --json` and the choice of a
// candidate from it. The bytes come from a subprocess the operator installed,
// and the URL that comes back decides whether a stacked run republishes its
// layer or opens a second pull request against it, so a mis-decode is a
// duplicate-pr bug, not a parse error.
func FuzzMatchPull(f *testing.F) {
	seeds := []string{
		`[{"url":"https://github.com/o/r/pull/1","headRefName":"h","baseRefName":"b","headRepositoryOwner":{"login":"o"}}]`,
		`[{"url":"https://github.com/o/r/pull/1","headRefName":"h","baseRefName":"b","headRepositoryOwner":{"login":"other"}}]`,
		`[{"url":"http://evil.example/pull/1","headRefName":"h","baseRefName":"b"}]`,
		`[{"url":"https://evil.example/o/r/pull/1","headRefName":"h","baseRefName":"b"}]`,
		`[{"url":"","headRefName":"h","baseRefName":"b"}]`,
		`[{"url":"https://github.com/o/r/pull/1","headRefName":"hX","baseRefName":"b"}]`,
		`[{"url":7,"headRefName":[]}]`,
		`null`, `{}`, `[]`, ``, `not json`,
		`[{"url":"https://github.com/o/r/pull/1","headRefName":"h","baseRefName":"b"},` +
			`{"url":"https://github.com/o/r/pull/2","headRefName":"h","baseRefName":"b"}]`,
		strings.Repeat(`{"url":"https://github.com/o/r/pull/1","headRefName":"h","baseRefName":"b"},`, 50) + `{}]`,
	}
	for _, s := range seeds {
		f.Add([]byte(s), "h", "b")
	}
	f.Add([]byte(`[{"url":"https://github.com/o/r/pull/1","headRefName":"H","baseRefName":"B"}]`), "H", "B")
	f.Add([]byte(`[{"url":"https://github.com/o/r/pull/1","headRefName":"h","baseRefName":"b","headRepositoryOwner":{"login":"O"}}]`), "h", "b")
	f.Fuzz(func(t *testing.T, out []byte, head, base string) {
		c := Client{Repo: "o/r"}
		got, err := c.matchPull(out, head, base)

		// A URL this client would publish must be one gh actually printed,
		// for the requested head and base, from a head this client's pushes
		// reach. Decoded independently, as generic JSON, so a wrong field
		// mapping in pull cannot agree with itself.
		var rows []map[string]any
		decodable := json.Unmarshal(out, &rows) == nil
		if got != "" {
			if err != nil {
				t.Fatalf("returned %q with error %v", got, err)
			}
			if u, uerr := c.validateURL(got); uerr != nil || u != got {
				t.Fatalf("returned an unusable URL %q: %v", got, uerr)
			}
			if !decodable {
				t.Fatalf("returned %q from output that does not decode", got)
			}
			eligible := false
			for _, row := range rows {
				if jsonString(row, "url") != got {
					continue
				}
				owner, _ := jsonField(row, "headRepositoryOwner").(map[string]any)
				login, _ := jsonField(owner, "login").(string)
				if jsonString(row, "headRefName") == head && jsonString(row, "baseRefName") == base &&
					(login == "" || strings.EqualFold(login, "o")) {
					eligible = true
				}
			}
			if !eligible {
				t.Fatalf("returned %q, which no eligible candidate carried (head %q base %q)", got, head, base)
			}
		}
		if err != nil && got != "" {
			t.Fatalf("returned %q with error %v", got, err)
		}
		// A match the caller will act on is stable: the same listing must
		// not name a different pull request on a retry.
		if again, aerr := c.matchPull(out, head, base); again != got || (aerr == nil) != (err == nil) {
			t.Fatalf("matchPull is not deterministic: %q/%v then %q/%v", got, err, again, aerr)
		}
	})
}

// jsonField reads a key the way encoding/json matches one: case-insensitively.
// The oracle in FuzzMatchPull decodes with map[string]any and must agree with
// the typed decode on which key a field came from.
func jsonField(row map[string]any, key string) any {
	if row == nil {
		return nil
	}
	if v, ok := row[key]; ok {
		return v
	}
	for k, v := range row {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return nil
}

func jsonString(row map[string]any, key string) string {
	s, _ := jsonField(row, key).(string)
	return s
}

// Preflight forks a helper goroutine per leg (auth status, repo view) and
// joins both before reporting. Both legs must run and their errors must
// reach the caller: auth failing, repo view failing, and both
// succeeding. The fake gh takes its verdicts from the environment, so each
// leg fails on its own subcommand. Each leg also appends to a witness
// file, and the both-fail case pins error precedence (auth is reported
// first): a join that drops the slower leg, or swaps the reported leg
// when the legs finish out of order, fails here rather than passing on
// "some error". The legs are concurrent subprocesses, so only the
// witness set and the reported error are pinned, never their order.
func TestClientPreflightRunsBothLegs(t *testing.T) {
	script := "#!/bin/sh\n" +
		"case \"$1 $2\" in\n" +
		"  \"auth status\") echo auth >> \"$WITNESS\"; exit ${FAKE_AUTH:-0} ;;\n" +
		"  \"repo view\") echo view >> \"$WITNESS\"; exit ${FAKE_VIEW:-0} ;;\n" +
		"esac\nexit 2\n"
	cases := []struct {
		name       string
		auth, view string
		wantErr    bool
		wantPrefix string // reported leg when both fail: auth first
	}{
		{"both succeed", "0", "0", false, ""},
		{"auth fails", "1", "0", true, "gh is not authenticated"},
		{"repo view fails", "0", "1", true, "cannot access GitHub repository"},
		{"both fail", "1", "1", true, "gh is not authenticated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			witness := filepath.Join(dir, "witness")
			t.Setenv("PATH", dir)
			t.Setenv("FAKE_AUTH", tc.auth)
			t.Setenv("FAKE_VIEW", tc.view)
			t.Setenv("WITNESS", witness)
			err := (Client{Dir: dir, Repo: "owner/repo", Host: "github.com"}).Preflight(context.Background())
			if tc.wantErr && err == nil {
				t.Fatalf("Preflight passed with auth=%s view=%s, want an error", tc.auth, tc.view)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Preflight with both legs passing: %v", err)
			}
			if tc.wantPrefix != "" && !strings.HasPrefix(err.Error(), tc.wantPrefix) {
				t.Fatalf("Preflight error = %q, want prefix %q", err, tc.wantPrefix)
			}
			// Both legs ran exactly once, whatever order they finished
			// in: a short-circuited join that reports the first failure
			// without waiting for the second leg leaves one line short.
			ran, _ := os.ReadFile(witness)
			if got := strings.Count(string(ran), "auth\n"); got != 1 {
				t.Fatalf("auth leg ran %d times, want 1 (witness %q)", got, ran)
			}
			if got := strings.Count(string(ran), "view\n"); got != 1 {
				t.Fatalf("repo-view leg ran %d times, want 1 (witness %q)", got, ran)
			}
		})
	}
}
