// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package selfupdate replaces the running binary with a newer release and
// hands control to it without losing the run in progress.
//
// Two mechanisms live here and compose:
//
//   - Update: fetch the release asset for this GOOS/GOARCH, verify its
//     SHA-256 against the release's checksums.txt, and rename it over the
//     current executable. Nothing is executed before it is verified.
//   - Watch: notice that the executable on disk changed (by this updater, by
//     `make install`, or by a fresh `go build`) and let the caller re-exec at
//     a safe point.
package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/runx"
	"github.com/maci0/gauntlet/internal/safefile"
)

// DefaultRepo is the GitHub repository releases are fetched from when
// --update-repo is omitted.
const DefaultRepo = "maci0/gauntlet"

// assetAttempts is how many times a release asset request is made before the
// update gives up, and assetRetryBase the first wait between them. Three covers
// the ordinary cases (a dial that raced a wake, a connection cut before it
// answered) without turning a real outage into a long stall: the client
// timeout already bounds each attempt.
const (
	assetAttempts  = 3
	assetRetryBase = 1 * time.Second
)

// validGitHubIdent reports whether s is a non-empty GitHub owner, repo, or
// release tag: ASCII letters, digits, and . _ -, not "." or "..", and within
// maxLen when maxLen > 0.
func validGitHubIdent(s string, maxLen int) bool {
	if s == "" || s == "." || s == ".." || (maxLen > 0 && len(s) > maxLen) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func githubPart(s string) bool { return validGitHubIdent(s, 100) }

// ParseRepo accepts a GitHub owner/repo path, the form --update-repo takes.
// Empty means DefaultRepo. A URL, a path with extra segments, or a name
// outside GitHub's charset is refused here so Check never concatenates it
// into the API path.
func ParseRepo(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultRepo, nil
	}
	if strings.Contains(s, "://") || strings.Contains(s, "@") {
		return "", fmt.Errorf("want owner/repo, not a URL (%q)", s)
	}
	owner, repo, ok := strings.Cut(s, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", fmt.Errorf("want owner/repo, got %q", s)
	}
	if !githubPart(owner) || !githubPart(repo) {
		return "", fmt.Errorf("invalid GitHub repository %q: owner and repo are letters, digits, and . _ -", s)
	}
	return owner + "/" + repo, nil
}

const (
	envGHToken     = "GH_TOKEN"
	envGitHubToken = "GITHUB_TOKEN"
)

// githubToken is the optional bearer token for api.github.com. GH_TOKEN wins
// when both are set, matching GitHub CLI; either one is sent only to GitHub.
func githubToken() string {
	for _, name := range []string{envGHToken, envGitHubToken} {
		if tok := strings.TrimSpace(os.Getenv(name)); tok != "" {
			return tok
		}
	}
	return ""
}

func setGitHubAuth(req *http.Request) {
	if req.URL.Scheme == "https" &&
		(req.URL.Hostname() == "api.github.com" || req.URL.Hostname() == "github.com") {
		if tok := githubToken(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	} else {
		req.Header.Del("Authorization")
	}
}

// maxAssetBytes bounds a download. A release binary that large is a mistake or
// an attack, and either way should not fill the disk.
const maxAssetBytes = 256 << 20

// Release is the subset of a GitHub release that matters here.
type Release struct {
	TagName string  `json:"tag_name"`
	HTMLURL string  `json:"html_url"`
	Assets  []Asset `json:"assets"`
}

// Asset is one file attached to a release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// Version is the release version without a leading "v".
func (r *Release) Version() string {
	if r == nil {
		return ""
	}
	return strings.TrimPrefix(r.TagName, "v")
}

// assetName is the binary this platform needs from a release. It must match
// the asset name the Makefile's dist target writes, or self-update finds
// nothing.
func assetName(version string) string {
	return fmt.Sprintf("gauntlet_%s_%s_%s", version, runtime.GOOS, runtime.GOARCH)
}

// client is an atomic so tests can swap the transport while a request is in
// flight on another goroutine; a plain var races that read against the swap.
var client atomic.Pointer[http.Client]

func init() {
	client.Store(&http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if err := validateAssetURL(req.URL.String()); err != nil {
				return fmt.Errorf("redirect: %w", err)
			}
			setGitHubAuth(req)
			return nil
		},
	})
}

// Check queries the latest release. Callers keep it off the run's startup
// path (the auto-updater waits autoUpdateDelay before its first check), so a
// version check never stands between the user and the first review.
func Check(ctx context.Context, repo string) (*Release, error) {
	repo, err := ParseRepo(repo)
	if err != nil {
		return nil, err
	}
	url := "https://api.github.com/repos/" + repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	setGitHubAuth(req)
	resp, err := client.Load().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		apiErr := responseError(resp, url)
		rel, err := checkViaRedirect(ctx, repo)
		if err != nil {
			return nil, fmt.Errorf("%w; github.com fallback: %w", apiErr, err)
		}
		return rel, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp, url)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode %s: %w", url, err)
	}
	if rel.TagName == "" {
		return nil, errors.New("release has no tag")
	}
	return &rel, nil
}

// checkViaRedirect reads the latest tag from the github.com release redirect,
// which the REST API's per-address rate limit (60 an hour unauthenticated)
// does not cover, and names the two assets Apply fetches and verifies by
// their release download URLs.
func checkViaRedirect(ctx context.Context, repo string) (*Release, error) {
	latest := "https://github.com/" + repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, latest, nil)
	if err != nil {
		return nil, err
	}
	setGitHubAuth(req)
	c := *client.Load()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", latest, err)
	}
	resp.Body.Close()
	loc, err := resp.Location()
	if err != nil || resp.StatusCode/100 != 3 {
		return nil, fmt.Errorf("%s answered %s without a release redirect", latest, resp.Status)
	}
	tag, ok := strings.CutPrefix(loc.EscapedPath(), "/"+repo+"/releases/tag/")
	if loc.Scheme != "https" || loc.Host != "github.com" || !ok || !validGitHubIdent(tag, 0) {
		return nil, fmt.Errorf("%s redirected to %q, not a release tag of %s", latest, loc.Redacted(), repo)
	}
	base := "https://github.com/" + repo + "/releases/download/" + tag + "/"
	rel := &Release{TagName: tag, HTMLURL: "https://github.com/" + repo + "/releases/tag/" + tag}
	for _, name := range []string{assetName(rel.Version()), "checksums.txt"} {
		rel.Assets = append(rel.Assets, Asset{Name: name, URL: base + name})
	}
	return rel, nil
}

// NewerThan reports whether the release is a different version from current.
// Comparison is deliberately exact rather than semver-aware: releases are the
// source of truth, and a "downgrade" published on purpose should be applied.
func (r *Release) NewerThan(current string) bool {
	return r != nil && r.Version() != "" && r.Version() != strings.TrimPrefix(current, "v")
}

// Apply downloads, verifies, and installs the release over the running
// executable. It returns the path that was replaced.
//
// The new binary is written next to the current one (same filesystem, so the
// rename is atomic) and only renamed after its checksum matches. A failed
// verification leaves the running binary untouched. The binary being replaced
// is kept beside it under PreviousSuffix, with its SHA-256 beside that. A
// rollback verifies the copy against that digest (VerifyPrevious) before
// renaming it back.
//
// Installing a release that is already on disk is a no-op rather than a second
// install: the rollback copy is the only state an update changes besides the
// binary, and reinstalling would overwrite it with the release just installed,
// leaving nothing to roll back to.
func Apply(ctx context.Context, rel *Release) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return "", err
	}
	return applyTo(ctx, rel, self)
}

// withInstallLock holds an exclusive flock on a sibling lock file for fn, so
// two updaters -- goroutines of one process, or two processes sharing one
// install directory -- cannot interleave the check-then-copy-then-rename
// sequence in applyTo: without it, a second installer can copy the first's
// freshly renamed binary into the rollback copy, leaving no way back.
func withInstallLock(self string, fn func() error) (err error) {
	lockPath := self + ".update.lock"
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("cannot lock install of %s: %w", self, err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("cannot lock install of %s: %w", self, err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// applyTo is Apply with an explicit target, so the install path can be tested
// without replacing the test binary.
func applyTo(ctx context.Context, rel *Release, self string) (string, error) {
	want := assetName(rel.Version())
	var assetURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case want:
			assetURL = a.URL
		case "checksums.txt":
			sumsURL = a.URL
		}
	}
	if assetURL == "" {
		return "", fmt.Errorf("release %s has no asset %s", rel.TagName, want)
	}
	if sumsURL == "" {
		return "", fmt.Errorf("release %s has no checksums.txt; refusing to install unverified binary", rel.TagName)
	}

	sums, err := fetch(ctx, sumsURL, 1<<20)
	if err != nil {
		return "", fmt.Errorf("cannot fetch checksums: %w", err)
	}
	expect, ok := checksumFor(string(sums), want)
	if !ok {
		return "", fmt.Errorf("checksums.txt has no entry for %s", want)
	}

	dir := filepath.Dir(self)
	// The download runs unlocked: the bytes are staged in a private temp
	// file, so concurrent installers cannot corrupt each other's staging.
	// Only the check against the installed binary, the rollback copy, and
	// the two renames need the lock, because that read-modify-write is what
	// two installers used to interleave into a rollback copy of the new
	// binary. NewTempFile sweeps first: a kill, an OOM, or a power cut
	// skips every defer, so without it each interrupted download leaves up
	// to maxAssetBytes beside the binary.
	tmp, err := gauntlethome.NewTempFile(dir, ".gauntlet-update-", nil)
	if err != nil {
		return "", fmt.Errorf("cannot write next to %s: %w", self, err)
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName) // no-op once the rename succeeded
	}()

	sum, err := download(ctx, assetURL, maxAssetBytes, tmp)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(sum), []byte(expect)) != 1 {
		return "", fmt.Errorf("checksum mismatch for %s: got %s, want %s", want, sum, expect)
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	err = withInstallLock(self, func() error {
		installed, err := fileSum(self)
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(installed), []byte(sum)) == 1 {
			return nil
		}
		if err := os.Chmod(tmpName, 0o755); err != nil {
			return err
		}
		if err := keepPrevious(self); err != nil {
			return err
		}
		if err := os.Rename(tmpName, self); err != nil {
			return fmt.Errorf("cannot replace %s: %w", self, err)
		}
		// The install is not finished until the directory records the rename.
		// The new binary's bytes are synced and the rollback copy's name is
		// recorded before this point, so a power cut between the rename and the
		// record leaves the replaced binary in place, under a name an update has
		// already reported replacing. The binary itself is in place either way,
		// so the message names it rather than reading as an update that did not
		// happen.
		if err := safefile.SyncDir(dir); err != nil {
			return fmt.Errorf("%s is installed, but the rename cannot be recorded: %w", self, err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return self, nil
}

// PreviousSuffix names the copy of the binary an update replaced, beside it in
// the same directory. Renaming the new binary over the old one is the point of
// an update, and it is also the one step here that cannot be undone, so the
// replaced binary is kept: a rollback verifies it against the digest in
// PreviousDigestSuffix, then renames it back, without a build or a download.
const PreviousSuffix = ".previous"

// keepPrevious copies self to self+PreviousSuffix, atomically, before the
// rename that would destroy it.
//
// A copy that cannot be written aborts the update rather than proceeding: an
// install with no way back is a worse outcome than an install that did not
// happen, and the copy is cheap next to the download that precedes it.
func keepPrevious(self string) error {
	prev := self + PreviousSuffix
	fi, err := os.Stat(self)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", self, err)
	}
	in, err := os.Open(self)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", self, err)
	}
	defer in.Close()
	dir := filepath.Dir(self)
	var digest string
	if err := gauntlethome.WriteStreamAtomic(dir, ".gauntlet-update-", prev, fi.Mode().Perm(), func(w io.Writer) error {
		var cerr error
		digest, _, cerr = hashCopy(w, in)
		return cerr
	}); err != nil {
		return fmt.Errorf("cannot keep %s for rollback: %w", prev, err)
	}
	// The digest is what makes the copy verifiable at rollback time, so it
	// is written through the same atomic path and recorded the same way;
	// a copy whose digest could not be recorded is still kept, but
	// VerifyPrevious refuses it, which is the safe direction.
	if err := gauntlethome.WriteStreamAtomic(dir, "."+filepath.Base(self)+PreviousDigestSuffix+"-", self+PreviousDigestSuffix, 0o644, func(w io.Writer) error {
		_, err := io.WriteString(w, digest+"\n")
		return err
	}); err != nil {
		return fmt.Errorf("cannot record the rollback digest for %s: %w", prev, err)
	}
	return nil
}

// PreviousDigestSuffix names the SHA-256 keepPrevious records beside the
// rollback copy: the hex digest of the previous binary's bytes, one line.
const PreviousDigestSuffix = ".previous.sha256"

// VerifyPrevious checks the rollback copy at self+PreviousSuffix against
// the digest keepPrevious recorded for it, so a documented rollback
// installs the binary the update replaced and not whatever a writer of
// the install directory left at that name since. A copy with no recorded
// digest, or whose bytes no longer match it, is refused.
//
// The check runs under the install lock: an Apply in flight swaps the copy
// and its digest as two renames inside that lock, so reading them unlocked
// can pair the new copy with the old digest (a false refusal) or the old
// copy with a digest written for a different copy (a false pass once a
// writer plants bytes hashing to the recorded digest). Holding the same
// lock keepPrevious renames under makes the pair one consistent snapshot.
func VerifyPrevious(self string) error {
	return withInstallLock(self, func() error { return verifyPreviousLocked(self) })
}

func verifyPreviousLocked(self string) error {
	prev := self + PreviousSuffix
	// Bounded like every other whole-file read: the digest is one hex line,
	// so a planted oversized file cannot size the allocation here.
	digestFile, err := os.Open(self + PreviousDigestSuffix)
	if err != nil {
		return fmt.Errorf("cannot verify rollback copy %s: %w", prev, err)
	}
	want, err := io.ReadAll(io.LimitReader(digestFile, 256))
	_ = digestFile.Close()
	if err != nil {
		return fmt.Errorf("cannot verify rollback copy %s: %w", prev, err)
	}
	expect := strings.TrimSpace(string(want))
	if !isHexDigest(expect) {
		return fmt.Errorf("recorded rollback digest for %s is malformed", prev)
	}
	got, err := fileSum(prev)
	if err != nil {
		return fmt.Errorf("cannot verify rollback copy %s: %w", prev, err)
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(strings.ToLower(expect))) != 1 {
		return fmt.Errorf("rollback copy %s does not match its recorded digest", prev)
	}
	return nil
}

// validateAssetURL ensures the URL points to an authorized GitHub release
// host over HTTPS (or loopback in tests), preventing cleartext transfers or
// downloading assets from untrusted third-party hosts.
func validateAssetURL(raw string) error {
	u, err := url.ParseRequestURI(raw)
	if err != nil {
		return fmt.Errorf("invalid asset URL %q: %w", raw, err)
	}
	host := u.Hostname()
	if u.Scheme == "https" {
		if isAllowedHost(host) {
			return nil
		}
		return fmt.Errorf("untrusted asset host %q in %s (want github.com)", host, raw)
	}
	if u.Scheme == "http" && isLoopback(host) {
		return nil
	}
	return fmt.Errorf("untrusted asset URL %s: require https", raw)
}

// foldHost is the comparison form of an asset host: DNS names are
// case-insensitive identities, and a trailing root dot names the same
// host ("github.com." is "github.com"), so both spellings must meet the
// allowlist in the same form the dialer resolves. Folding is ASCII-only
// case folding plus the one trailing dot: a non-ASCII host is refused by
// the exact-match allowlist either way (callers present the punycode
// form), and folding it could equate names the resolver keeps apart.
func foldHost(host string) string {
	host = strings.TrimSuffix(host, ".")
	b := []byte(host)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func isAllowedHost(host string) bool {
	switch foldHost(host) {
	case "github.com", "api.github.com", "objects.githubusercontent.com",
		"release-assets.githubusercontent.com":
		return true
	}
	return isLoopback(host)
}

func isLoopback(host string) bool {
	if foldHost(host) == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// getAsset opens url for reading, retrying a connection that fails for a
// transient reason. The retry covers the request up to the response headers
// only: a body already partly written into a caller's file is never resumed,
// because re-reading a fresh body would append a second copy of the asset
// rather than replace the first.
func getAsset(ctx context.Context, url string) (*http.Response, error) {
	if err := validateAssetURL(url); err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		resp, err := getAssetOnce(ctx, url)
		if err == nil || !transient(err) || attempt == assetAttempts-1 {
			return resp, err
		}
		if !runx.SleepCtx(ctx, assetBackoff(attempt)) {
			return nil, ctx.Err()
		}
	}
}

func getAssetOnce(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	setGitHubAuth(req)
	resp, err := client.Load().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		err := responseError(resp, url)
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// transient reports whether err is a network failure worth trying again. A
// refused status, a rejected URL, and a cancelled context are answers the
// server or the operator already gave, so repeating the request cannot change
// them. Only the transport-level failures that a second attempt can clear
// qualify: a dial or handshake that timed out, or a connection cut before it
// answered.
func transient(err error) bool {
	// The dialer's own timeout matches context.DeadlineExceeded, as does the
	// client timeout that bounds a whole attempt. Only the dial is retried:
	// the other already waited minutes. A caller whose own deadline ended the
	// dial stops at the wait before the next attempt.
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" && op.Timeout() {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		return true
	}
	// A peer that goes away before answering reads as a bare io.EOF when the
	// connection was closed cleanly and as ErrUnexpectedEOF when it was cut.
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE)
}

// assetBackoff is the wait before the next asset attempt: doubling from
// assetRetryBase, with up to half of it random so several installs retrying
// after the same outage do not come back together.
func assetBackoff(attempt int) time.Duration {
	half := (assetRetryBase << attempt) / 2
	return half + rand.N(half+1)
}

func responseError(resp *http.Response, url string) error {
	var ghErr struct {
		Message string `json:"message"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&ghErr) == nil && ghErr.Message != "" {
		return fmt.Errorf("github returned %s for %s: %s", resp.Status, url, ghErr.Message)
	}
	return fmt.Errorf("github returned %s for %s", resp.Status, url)
}

// fetch returns the asset at url, refusing one over limit bytes.
func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	var b bytes.Buffer
	_, err := download(ctx, url, limit, &b)
	return b.Bytes(), err
}

// download streams url into w, refusing an asset over limit bytes, and returns
// the hex SHA-256 of what was written.
func download(ctx context.Context, url string, limit int64, w io.Writer) (string, error) {
	resp, err := getAsset(ctx, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	sum, n, err := hashCopy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", fmt.Errorf("downloading %s after %d bytes: %w", url, n, err)
	}
	if n > limit {
		return "", fmt.Errorf("%s exceeds %d bytes", url, limit)
	}
	return sum, nil
}

// hashCopy copies src to dst and returns the hex SHA-256 and the length of
// what it copied.
func hashCopy(dst io.Writer, src io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), src)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// fileSum is the hex SHA-256 of the bytes already installed at path, so a
// repeated install of the same release can be recognized and skipped.
func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	defer f.Close()
	sum, _, err := hashCopy(io.Discard, f)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	return sum, nil
}

// checksumFor finds one file's expected hash in a `sha256sum` style listing
// ("<hex>  <name>", with an optional binary-mode asterisk). Only entries
// whose hash is 64 hex digits count: anything else is not a digest, and a
// mangled or misattributed entry must read as "no entry" rather than as an
// expectation the downloaded bytes can never meet.
func checksumFor(listing, name string) (string, bool) {
	for line := range strings.SplitSeq(listing, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && filepath.Base(strings.TrimPrefix(f[1], "*")) == name && isHexDigest(f[0]) {
			return strings.ToLower(f[0]), true
		}
	}
	return "", false
}

// isHexDigest reports whether s is a SHA-256 digest exactly as sha256sum
// writes it: 64 hex digits, nothing else. The length check is on bytes before
// any case folding: ToLower can grow a multibyte rune, so folding first could
// turn a 64-byte non-digest into something of some other length entirely.
func isHexDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}
