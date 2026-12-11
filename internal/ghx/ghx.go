// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ghx creates and discovers GitHub pull requests through the gh CLI.
package ghx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/runx"
)

const commandTimeout = 2 * time.Minute

// Client is a GitHub repository reached through gh.
type Client struct {
	Dir  string
	Repo string // OWNER/REPO of the base repository (the fetch destination)
	Host string
	// HeadOwner is the account the head branches actually land in, inferred
	// from the remote's push URL. Empty means the base repository itself;
	// set, it qualifies every PR head as OWNER:BRANCH, which is how GitHub
	// addresses a cross-fork head.
	HeadOwner string
}

// head qualifies a branch the way the GitHub API expects it: bare within the
// base repository, OWNER:BRANCH when the pushes go to a fork.
func (c Client) head(branch string) string {
	if c.HeadOwner == "" {
		return branch
	}
	return c.HeadOwner + ":" + branch
}

// ParseRemote turns a GitHub HTTPS or SSH remote into the repository and
// hostname gh expects. Remotes without an OWNER/REPO shape (local paths,
// nested forge paths) are rejected here; a well-formed URL on a non-GitHub
// host parses but then fails Preflight's gh authentication check. Either way
// the repository is always passed to gh explicitly, never inferred from cwd.
func ParseRemote(raw string) (repo, host string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("empty remote URL")
	}
	// Errors quote the remote so the operator can see what was refused;
	// userinfo is stripped first so a stored https://user:pass@host/... does
	// not land in the terminal or the run journal.
	shown := runx.RedactUserinfo(raw)
	if after, ok := strings.CutPrefix(raw, "git@"); ok {
		left, path, ok := strings.Cut(after, ":")
		if !ok {
			return "", "", fmt.Errorf("unsupported Git remote URL %q", shown)
		}
		host, repo = left, path
	} else {
		u, parseErr := url.Parse(raw)
		if parseErr != nil || u.Hostname() == "" {
			return "", "", fmt.Errorf("unsupported Git remote URL %q", shown)
		}
		host, repo = u.Hostname(), strings.TrimPrefix(u.Path, "/")
	}
	// A trailing slash is a legal spelling of the same remote -- it is what a
	// browser address bar copies -- and it reaches remote.<name>.url exactly
	// as it was typed, since RemoteURL deliberately reports the raw value.
	// Cut it before .git so both orders parse: left in place it makes an
	// empty last path segment, the OWNER/REPO shape check counts two slashes,
	// and a stacked run refuses a remote every other git command accepts.
	repo = strings.TrimSuffix(strings.TrimSuffix(repo, "/"), ".git")
	owner, name, ok := strings.Cut(repo, "/")
	// Count==1 is not enough: `owner/` and `/repo` each have one slash and
	// are not a GitHub repository. Both sides have to be a name.
	if host == "" || !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("remote %q is not a GitHub OWNER/REPO URL", shown)
	}
	// One call site, `gh repo view <selector>`, passes the selector as a bare
	// positional, and a remote URL can plant an option-shaped host: url.Parse
	// accepts `https://--flag/owner/repo`, and selector() hands `--flag/owner/repo`
	// to that position. A GitHub host has no leading dash and neither does a
	// repository name, so reject one here instead of chasing it downstream.
	if strings.HasPrefix(host, "-") || strings.HasPrefix(repo, "-") {
		return "", "", fmt.Errorf("remote %q is not a GitHub OWNER/REPO URL", shown)
	}
	// url.Parse percent-decodes the path and host, so an encoded control or
	// separator arrives here decoded (`%0A` a newline, `%20` a space), and
	// the ssh form carries those bytes raw. The selector hands host and repo
	// to gh as one argv element, so a decoded newline rides into its output
	// and log lines; a GitHub owner or repo name holds none of these, and
	// "." / ".." name the host root's segments, not a repository under it.
	if !validRemotePart(host) || !validRemotePart(owner) || !validRemotePart(name) ||
		owner == "." || owner == ".." || name == "." || name == ".." {
		return "", "", fmt.Errorf("remote %q is not a GitHub OWNER/REPO URL", shown)
	}
	return repo, host, nil
}

// validRemotePart reports whether s can appear in a remote's host, owner, or
// repo name: no control or space byte, and none of the bytes that change how
// a URL or a selector reads them. A literal `%` is refused too: the https
// form percent-decodes before this check, so a surviving `%` came from the
// ssh form spelling an encoded byte, which is not a name GitHub mints.
func validRemotePart(s string) bool {
	if s == "" {
		return false
	}
	return !strings.ContainsAny(s, " \t\r\n\x00%/?#\\")
}

// ghPath resolves gh once per PATH. Preflight walks PATH for Available and
// again inside each of its two concurrent runs, and every Find/Create walks
// it again; each walk splits PATH and stats every entry until the hit. The
// memo is keyed by the PATH it was built from, the way gitx's gitPath is: a
// cache that outlives its input answers for a machine that no longer exists.
var (
	ghMu       sync.Mutex
	ghPathSeen string
	ghPathFor  string
	ghPathOnce bool
)

func ghPath() string {
	path := runx.AbsPATH()
	ghMu.Lock()
	defer ghMu.Unlock()
	if ghPathOnce && ghPathSeen == path {
		return ghPathFor
	}
	ghPathSeen, ghPathFor, ghPathOnce = path, runx.LookPathIn(path, "gh"), true
	return ghPathFor
}

// Available reports whether gh resolves from an absolute PATH entry. An empty
// PATH component never means cwd: a reviewed repository may contain a planted
// executable named gh.
func Available() bool { return ghPath() != "" }

// Preflight proves gh is authenticated and can see the selected repository.
func (c Client) Preflight(ctx context.Context) error {
	if !Available() {
		return errors.New("stacked PRs need the gh CLI")
	}
	// Independent reads, one round trip wide: auth status and repo view
	// touch different API surfaces and neither feeds the other, so running
	// them back to back only doubles stacked-PR startup latency. Error
	// precedence is unchanged: auth is reported first.
	var authErr, repoErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, authErr = c.run(ctx, "auth", "status", "--hostname", c.host())
	}()
	go func() {
		defer wg.Done()
		_, repoErr = c.run(ctx, "repo", "view", c.selector(), "--json", "nameWithOwner")
	}()
	wg.Wait()
	if authErr != nil {
		return fmt.Errorf("gh is not authenticated for %s: %w", c.host(), authErr)
	}
	if repoErr != nil {
		return fmt.Errorf("cannot access GitHub repository %s: %w", c.Repo, repoErr)
	}
	return nil
}

type pull struct {
	URL         string `json:"url"`
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
	HeadOwner   struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
}

// Find returns the URL of an existing pull request with the exact head and
// base, including a closed one. This makes publication idempotent across a
// retry, hot reload, or repeated invocation.
//
// The head filter is the bare branch name even for a fork: `gh pr list --head`
// documents that `<owner>:<branch>` is not supported, and passing the
// qualified form matches nothing, which would make every cross-fork run
// believe its PR does not exist and try to open a second one. The owner is
// confirmed from each candidate's head repository instead.
func (c Client) Find(ctx context.Context, head, base string) (string, error) {
	out, err := c.run(ctx, "pr", "list", "--repo", c.selector(), "--state", "all",
		"--head", head, "--base", base, "--limit", "100",
		"--json", "url,headRefName,baseRefName,headRepositoryOwner")
	if err != nil {
		return "", fmt.Errorf("find PR %s -> %s: %w", head, base, err)
	}
	url, err := c.matchPull(out, head, base)
	if err != nil {
		return "", fmt.Errorf("find PR %s -> %s: %w", head, base, err)
	}
	return url, nil
}

// matchPull picks the URL of the candidate gh listed for this head and base.
// A decode failure is an error rather than no match: gh exiting zero with
// output this cannot read means the CLI is not what Find expects, and
// reporting "no pull request exists" there would have the caller open a
// second one.
func (c Client) matchPull(out []byte, head, base string) (string, error) {
	var prs []pull
	if err := json.Unmarshal(out, &prs); err != nil {
		return "", fmt.Errorf("decode gh PR list: %w", err)
	}
	// The owner check is per candidate, but its answer depends only on
	// this client, so resolve it once before the listing walk.
	owner := c.HeadOwner
	if owner == "" {
		owner, _, _ = strings.Cut(c.Repo, "/")
	}
	for _, pr := range prs {
		if pr.HeadRefName == head && pr.BaseRefName == base && pr.URL != "" &&
			ownsHead(pr, owner) {
			return c.validateURL(pr.URL)
		}
	}
	return "", nil
}

// ownsHead reports whether a candidate PR's head branch lives where this
// client's pushes land: the fork for a cross-fork client, the base repository
// itself otherwise. Filtering by a bare branch name returns matches from every
// fork that happens to carry it, and stack branch names are derived from a
// public base commit, so without this check anyone could open a PR from their
// own fork under a name a run is about to use and have it taken for that run's
// own layer. A candidate whose head repository is gone reports no owner and
// stays eligible: the branch checks that follow are what reject it.
func ownsHead(p pull, owner string) bool {
	if owner == "" || p.HeadOwner.Login == "" {
		return true
	}
	return strings.EqualFold(p.HeadOwner.Login, owner)
}

// Create opens a pull request and returns its URL. Every value is an argv
// element; repository text is never evaluated by a shell.
//
// Head and base are the idempotency key. A create that times out after GitHub
// accepted it, or that fails because the PR already exists, is recovered by
// Find: a retry returns the existing URL instead of opening a second PR or
// failing a layer that is already published. Stdout is returned when it is
// already a valid PR URL, which is what a kill after gh printed the URL looks
// like. That URL is not evidence the pull request exists; the caller looks
// it up again.
func (c Client) Create(ctx context.Context, head, base, title, body string) (string, error) {
	out, err := c.run(ctx, "pr", "create", "--repo", c.selector(), "--head", c.head(head),
		"--base", base, "--title", title, "--body", body)
	if url, ok := c.createdURL(out); ok {
		return url, nil
	}
	url, findErr := c.Find(ctx, head, base)
	if findErr == nil && url != "" {
		return url, nil
	}
	if err != nil {
		return "", fmt.Errorf("create PR %s -> %s: %w", head, base, err)
	}
	prURL := strings.TrimSpace(string(out))
	if prURL == "" {
		if findErr != nil {
			return "", fmt.Errorf("gh pr create returned no URL (recovery find: %w)", findErr)
		}
		return "", errors.New("gh pr create returned no URL")
	}
	return c.validateURL(prURL)
}

// createdURL reports a PR URL gh printed on stdout, even when the process
// then failed. Anything that is not a valid URL for this host is ignored so
// an error page or usage text cannot be taken for a successful create.
func (c Client) createdURL(out []byte) (string, bool) {
	raw := runx.FirstLine(strings.TrimSpace(string(out)))
	if raw == "" {
		return "", false
	}
	u, err := c.validateURL(raw)
	if err != nil {
		return "", false
	}
	return u, true
}

func (c Client) host() string {
	if c.Host == "" {
		return "github.com"
	}
	return c.Host
}

func (c Client) selector() string {
	if c.host() == "github.com" {
		return c.Repo
	}
	return c.host() + "/" + c.Repo
}

func (c Client) validateURL(raw string) (string, error) {
	u, err := url.ParseRequestURI(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Hostname(), c.host()) {
		return "", fmt.Errorf("gh returned an invalid PR URL %q for %s", runx.FirstLine(raw), c.host())
	}
	return raw, nil
}

func (c Client) run(ctx context.Context, args ...string) ([]byte, error) {
	bin := ghPath()
	if bin == "" {
		return nil, exec.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = c.Dir
	cmd.Env = runx.AbsPATHEnv()
	cmd.Stdin = nil
	// Like gitx: a child that escapes the process group must not keep Run
	// blocked on the output pipes past the kill.
	out, errOut := runx.Bound(cmd, ghOutputMax, runx.WaitGrace)
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	if err := runx.Outcome(ctx, cmd.Run()); err != nil {
		detail := strings.TrimSpace(errOut.String())
		if detail != "" {
			return out.Bytes(), fmt.Errorf("%w: %s", err, runx.FirstLine(detail))
		}
		return out.Bytes(), err
	}
	if out.Capped() || errOut.Capped() {
		return out.Bytes(), fmt.Errorf("gh output exceeded %d bytes", ghOutputMax)
	}
	return out.Bytes(), nil
}

// ghOutputMax bounds stdout and stderr of one gh command. PR JSON lives far
// below this; a hung or hostile listing must not fill RAM.
const ghOutputMax = 8 << 20
