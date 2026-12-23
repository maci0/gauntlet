// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestChecksumFor(t *testing.T) {
	sum := strings.Repeat("a", 64)
	listing := "  \n" +
		"deadbeef  short-hash-line\n" +
		sum + "  gauntlet_1.2.3_linux_amd64\n" +
		strings.Repeat("b", 64) + " *dist/gauntlet_1.2.3_darwin_arm64\n"

	got, ok := checksumFor(listing, "gauntlet_1.2.3_linux_amd64")
	if !ok || got != sum {
		t.Fatalf("got %q %v", got, ok)
	}
	// Binary-mode asterisk and a directory prefix must still match.
	if got, ok := checksumFor(listing, "gauntlet_1.2.3_darwin_arm64"); !ok || got != strings.Repeat("b", 64) {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok := checksumFor(listing, "gauntlet_1.2.3_windows_amd64"); ok {
		t.Fatal("missing entry reported as found")
	}
	if _, ok := checksumFor("deadbeef  short-hash-line", "short-hash-line"); ok {
		t.Fatal("a short hash must not be accepted")
	}
	// A 64-byte field that is not hex is not a digest. Accepting it on length
	// alone would let ToLower return it mangled (multibyte runes can grow
	// when folded), so Apply would fail closed against an invented value
	// instead of reporting the missing entry.
	// Regression: FuzzChecksumFor/ffc9bf6d6a299570.
	bogus := "0000\xff" + strings.Repeat("0", 62)
	if _, ok := checksumFor(bogus+"  gauntlet_9.9.9_darwin_arm64", "gauntlet_9.9.9_darwin_arm64"); ok {
		t.Fatal("a non-hex field must read as no entry")
	}
}

// FuzzChecksumFor drives the checksums.txt parser with arbitrary remote
// content. This listing crosses a trust boundary: it comes from the release
// server and decides which digest the downloaded binary must match. The
// contract pinned here is what applyTo relies on: whatever checksumFor
// accepts is exactly 64 bytes, lowercased hex, from an entry whose file
// basename names the requested asset, so a fabricated hash or one attributed
// to a different file can never be chosen.
func FuzzChecksumFor(f *testing.F) {
	sum := strings.Repeat("a", 64)
	f.Add(sum+"  gauntlet_1.2.3_linux_amd64\n", "gauntlet_1.2.3_linux_amd64")
	f.Add("deadbeef  short-hash-line\n"+sum+"  dist/x\n", "x")
	f.Add("", "anything")
	f.Add(strings.Repeat("c", 64)+"  *bin/gauntlet_9.9.9_darwin_arm64\r\n", "gauntlet_9.9.9_darwin_arm64")
	f.Add(strings.ToUpper(sum)+"  upper\n", "upper")
	f.Add("   \n\t\n"+sum+"  gauntlet_1_linux_386", "nope")

	f.Fuzz(func(t *testing.T, listing, name string) {
		got, ok := checksumFor(listing, name)
		if again, okAgain := checksumFor(listing, name); ok != okAgain || again != got {
			t.Fatalf("checksumFor(%q, %q) is not deterministic", listing, name)
		}
		if !ok {
			return
		}
		if len(got) != 64 {
			t.Fatalf("accepted a %d-character hash for %q: %q", len(got), name, got)
		}
		if strings.ToLower(got) != got {
			t.Fatalf("returned a non-lowercase hash: %q", got)
		}
		found := false
		for line := range strings.SplitSeq(listing, "\n") {
			fields := strings.Fields(line)
			if len(fields) != 2 {
				continue
			}
			file := strings.TrimPrefix(fields[1], "*")
			if filepath.Base(file) == name && strings.EqualFold(fields[0], got) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("accepted %q for %q but no such entry exists in %q", got, name, listing)
		}
	})
}

func TestParseRepo(t *testing.T) {
	got, err := ParseRepo("")
	if err != nil || got != DefaultRepo {
		t.Fatalf("empty = %q %v, want DefaultRepo %q", got, err, DefaultRepo)
	}
	got, err = ParseRepo("  maci0/gauntlet  ")
	if err != nil || got != "maci0/gauntlet" {
		t.Fatalf("trimmed = %q %v", got, err)
	}
	got, err = ParseRepo("org/.github")
	if err != nil || got != "org/.github" {
		t.Fatalf(".github repo = %q %v", got, err)
	}
	for _, bad := range []string{
		"maci0",
		"maci0/gauntlet/extra",
		"https://github.com/maci0/gauntlet",
		"git@github.com:maci0/gauntlet.git",
		"maci0/gauntlet?foo",
		"maci0/..",
		"../gauntlet",
		"maci0/gauntlet repo",
	} {
		if _, err := ParseRepo(bad); err == nil {
			t.Errorf("ParseRepo(%q) accepted", bad)
		}
	}
}

// FuzzParseRepo processes repository identifiers passed via CLI or configuration
// for self-update checks. The result is used directly in GitHub API URLs, so it
// must never panic, must enforce the strict OWNER/REPO format, reject path traversal
// or URL schemes, and be deterministic.
func FuzzParseRepo(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		DefaultRepo,
		"maci0/gauntlet",
		"org/.github",
		"owner/repo",
		"owner-name/repo_name.1",
		"maci0",
		"maci0/gauntlet/extra",
		"https://github.com/maci0/gauntlet",
		"git@github.com:maci0/gauntlet.git",
		"maci0/gauntlet?foo=bar",
		"maci0/gauntlet#frag",
		"maci0/..",
		"../gauntlet",
		"maci0/.",
		"./gauntlet",
		"maci0/gauntlet repo",
		"maci0/\x00gauntlet",
		"maci0/gauntlet\r\nInjected-Header: evil",
		strings.Repeat("a", 105) + "/repo",
		"owner/" + strings.Repeat("b", 105),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got, err := ParseRepo(raw)
		if again, errAgain := ParseRepo(raw); got != again || (err == nil) != (errAgain == nil) {
			t.Fatalf("ParseRepo(%q) is not deterministic", raw)
		}
		if err != nil {
			if got != "" {
				t.Fatalf("ParseRepo(%q) returned repo %q on error: %v", raw, got, err)
			}
			return
		}
		if strings.TrimSpace(raw) == "" {
			if got != DefaultRepo {
				t.Fatalf("ParseRepo(%q) = %q, want DefaultRepo %q", raw, got, DefaultRepo)
			}
			return
		}
		owner, repo, ok := strings.Cut(got, "/")
		if !ok || owner == "" || repo == "" {
			t.Fatalf("ParseRepo(%q) returned %q without valid owner/repo cut", raw, got)
		}
		if !githubPart(owner) || !githubPart(repo) {
			t.Fatalf("ParseRepo(%q) = %q, but owner or repo failed githubPart", raw, got)
		}
		if owner == "." || owner == ".." || repo == "." || repo == ".." {
			t.Fatalf("ParseRepo(%q) accepted traversal segment in %q", raw, got)
		}
		if strings.Contains(got, "://") || strings.Contains(got, "@") {
			t.Fatalf("ParseRepo(%q) = %q contains URL scheme or userinfo", raw, got)
		}
	})
}

func TestGitHubTokenPrefersGHToken(t *testing.T) {
	t.Setenv(envGitHubToken, "from-github")
	t.Setenv(envGHToken, "from-gh")
	if got := githubToken(); got != "from-gh" {
		t.Fatalf("GH_TOKEN should win, got %q", got)
	}
	t.Setenv(envGHToken, "")
	if got := githubToken(); got != "from-github" {
		t.Fatalf("GITHUB_TOKEN fallback = %q", got)
	}
	t.Setenv(envGitHubToken, "  ")
	if got := githubToken(); got != "" {
		t.Fatalf("whitespace-only token = %q, want empty", got)
	}
}

func TestGitHubAuthStaysOnGitHubHTTPS(t *testing.T) {
	t.Setenv(envGHToken, "secret")
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://api.github.com/repos/owner/repo", true},
		{"https://github.com/owner/repo/releases/download/v1/asset", true},
		{"http://github.com/owner/repo", false},
		{"https://github.com.evil.example/asset", false},
		{"https://evil.example/asset", false},
	} {
		req, err := http.NewRequest(http.MethodGet, tc.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		setGitHubAuth(req)
		if got := req.Header.Get("Authorization") != ""; got != tc.want {
			t.Errorf("auth for %s = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestAssetName(t *testing.T) {
	// The name is the contract with the Makefile dist target: a mismatch
	// means every installed binary fails to find its replacement.
	got := assetName("1.2.3")
	want := "gauntlet_1.2.3_" + runtime.GOOS + "_" + runtime.GOARCH
	if got != want {
		t.Fatalf("assetName = %q, want %q", got, want)
	}
}

func TestNewerThan(t *testing.T) {
	rel := &Release{TagName: "v1.2.3"}
	if got := rel.Version(); got != "1.2.3" {
		t.Fatalf("rel.Version() = %q, want %q", got, "1.2.3")
	}
	if got := (&Release{TagName: "1.2.3"}).Version(); got != "1.2.3" {
		t.Fatalf("Version() without v = %q, want %q", got, "1.2.3")
	}
	if got := (&Release{}).Version(); got != "" {
		t.Fatalf("empty Release.Version() = %q, want empty", got)
	}
	if !rel.NewerThan("1.0.0") {
		t.Fatal("a different version should be installable")
	}
	if rel.NewerThan("v1.2.3") {
		t.Fatal("the same version must not reinstall")
	}
	if rel.NewerThan("1.2.3") {
		t.Fatal("the same version without a v prefix must not reinstall")
	}
	// Comparison is exact, not semver: a published "downgrade" is still applied.
	if !rel.NewerThan("2.0.0") {
		t.Fatal("a lower tag than current must still be installable")
	}
	if (&Release{}).NewerThan("1.0.0") {
		t.Fatal("a release with no tag is not newer than anything")
	}
}

func TestCheckRejectsMalformedRepo(t *testing.T) {
	ctx := context.Background()
	for _, repo := range []string{
		"maci0/gauntlet/extra",
		"maci0/gauntlet/../../../etc",
		"https://evil.example/repo",
		"maci0/gauntlet\nX: y",
		"maci0",
		"/maci0/gauntlet",
		"maci0/gauntlet?",
	} {
		if _, err := Check(ctx, repo); err == nil {
			t.Errorf("Check(%q) accepted a malformed repository", repo)
		}
	}
}

// stubTransport answers a Check request without network. Check builds its
// URL against api.github.com, and the global client is the only seam a test
// can swap, so a stub Transport is how the happy path is pinned: the request
// Check sends is captured here, and no request leaves the process.
type stubTransport struct {
	status  int
	body    string
	gotReq  *http.Request
	handler func(*http.Request)
}

func (s *stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.gotReq = req.Clone(req.Context())
	if s.handler != nil {
		s.handler(req)
	}
	status := s.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(s.body)),
		Request:    req,
	}, nil
}

// stubCheckClient swaps the global client for one that answers with the canned
// status and body, returning the transport so the request Check sent can be
// asserted on.
func stubCheckClient(t *testing.T, status int, body string) *stubTransport {
	t.Helper()
	tr := &stubTransport{status: status, body: body}
	old := client.Load()
	client.Store(&http.Client{Transport: tr})
	t.Cleanup(func() { client.Store(old) })
	return tr
}

func TestCheckReturnsTheLatestRelease(t *testing.T) {
	t.Setenv(envGHToken, "test-token")
	tr := stubCheckClient(t, http.StatusOK, `{"tag_name":"v1.2.3","html_url":"https://github.com/o/r/releases/tag/v1.2.3","assets":[{"name":"gauntlet_1.2.3_linux_amd64","browser_download_url":"https://github.com/o/r/releases/download/v1.2.3/gauntlet"}]}`)

	rel, err := Check(context.Background(), "o/r")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if rel.TagName != "v1.2.3" || rel.Version() != "1.2.3" {
		t.Fatalf("Check returned tag %q (version %q), want v1.2.3", rel.TagName, rel.Version())
	}
	if len(rel.Assets) != 1 || rel.Assets[0].Name != "gauntlet_1.2.3_linux_amd64" {
		t.Fatalf("Check lost the assets: %+v", rel.Assets)
	}
	// What Check sends is part of the contract: the Accept header the API
	// needs and the bearer token for a private or rate-limited repo.
	if tr.gotReq == nil {
		t.Fatal("Check made no request")
	}
	if got := tr.gotReq.URL.String(); got != "https://api.github.com/repos/o/r/releases/latest" {
		t.Fatalf("Check requested %q, want the latest-release endpoint", got)
	}
	if got := tr.gotReq.Header.Get("Accept"); got != "application/vnd.github+json" {
		t.Fatalf("Accept = %q, want application/vnd.github+json", got)
	}
	if got := tr.gotReq.Header.Get("Authorization"); got != "Bearer test-token" {
		t.Fatalf("Authorization = %q, want the GH_TOKEN bearer", got)
	}
}

func TestCheckRejectsANonOKStatus(t *testing.T) {
	stubCheckClient(t, http.StatusNotFound, `{"message":"Not Found"}`)
	_, err := Check(context.Background(), "o/r")
	if err == nil || !strings.Contains(err.Error(), "Not Found") {
		t.Fatalf("a 404 with a GitHub message must surface it, got: %v", err)
	}
}

func TestCheckRejectsMalformedJSON(t *testing.T) {
	stubCheckClient(t, http.StatusOK, `{not json`)
	_, err := Check(context.Background(), "o/r")
	if err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("malformed release JSON must fail the decode, got: %v", err)
	}
}

func TestCheckRejectsAReleaseWithNoTag(t *testing.T) {
	stubCheckClient(t, http.StatusOK, `{"tag_name":"","assets":[]}`)
	_, err := Check(context.Background(), "o/r")
	if err == nil || !strings.Contains(err.Error(), "no tag") {
		t.Fatalf("a tagless release must be refused, got: %v", err)
	}
}

func TestValidateAssetURL(t *testing.T) {
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"https://github.com/maci0/gauntlet/releases/download/v1/asset", true},
		{"https://api.github.com/repos/maci0/gauntlet/releases/assets/1", true},
		{"https://objects.githubusercontent.com/github-production-release-asset-2e65be/1", true},
		{"https://release-assets.githubusercontent.com/github-production-release-asset/1", true},
		{"http://127.0.0.1:8080/asset", true},
		{"http://localhost:8080/asset", true},
		// DNS names are case-insensitive and a trailing root dot names the
		// same host; both spellings meet the allowlist in folded form. A
		// double dot and a look-alike suffix do not.
		{"https://GITHUB.COM/asset", true},
		{"https://github.com./asset", true},
		{"https://Api.GitHub.Com/asset", true},
		{"http://LOCALHOST:8080/asset", true},
		{"https://github.com../asset", false},
		{"https://github.com.evil.example.com/asset", false},
		{"https://evil.example.com/asset", false},
		{"http://github.com/asset", false},
		{"ftp://github.com/asset", false},
		{"javascript:alert(1)", false},
		{"", false},
	} {
		err := validateAssetURL(tc.url)
		if (err == nil) != tc.ok {
			t.Errorf("validateAssetURL(%q) err=%v, want ok=%v", tc.url, err, tc.ok)
		}
	}
}

// FuzzValidateAssetURL verifies that only authorized GitHub release hosts over HTTPS
// (or loopback in tests) are accepted, and that no URL manipulation, userinfo, or
// scheme bypass can cause validateAssetURL to accept an untrusted endpoint.
func FuzzValidateAssetURL(f *testing.F) {
	seeds := []string{
		"https://github.com/maci0/gauntlet/releases/download/v1/asset",
		"https://api.github.com/repos/maci0/gauntlet/releases/assets/1",
		"https://objects.githubusercontent.com/github-production-release-asset-2e65be/1",
		"https://release-assets.githubusercontent.com/github-production-release-asset/1",
		"http://127.0.0.1:8080/asset",
		"http://localhost:8080/asset",
		"http://[::1]:8080/asset",
		"https://evil.example.com/asset",
		"http://github.com/asset",
		"ftp://github.com/asset",
		"javascript:alert(1)",
		"",
		"   ",
		"https://github.com@evil.example.com/asset",
		"https://github.com.evil.example.com/asset",
		"https://evil.example.com:443#github.com",
		"https://github.com:443/asset",
		"http://localhost/asset",
		"http://127.0.0.1/asset",
		"https://user:pass@github.com/asset",
		"https://127.0.0.1:8080/asset",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		err := validateAssetURL(raw)
		if again := validateAssetURL(raw); (err == nil) != (again == nil) {
			t.Fatalf("validateAssetURL(%q) is not deterministic: %v vs %v", raw, err, again)
		}
		if err != nil {
			return
		}

		u, parseErr := url.ParseRequestURI(raw)
		if parseErr != nil {
			t.Fatalf("validateAssetURL(%q) accepted unparseable URL: %v", raw, parseErr)
		}

		host := u.Hostname()
		switch u.Scheme {
		case "https":
			if !isAllowedHost(host) {
				t.Fatalf("validateAssetURL(%q) accepted disallowed HTTPS host %q", raw, host)
			}
		case "http":
			if !isLoopback(host) {
				t.Fatalf("validateAssetURL(%q) accepted disallowed HTTP host %q", raw, host)
			}
		default:
			t.Fatalf("validateAssetURL(%q) accepted disallowed scheme %q", raw, u.Scheme)
		}
	})
}

func TestClientRedirectValidation(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/malicious", http.StatusFound)
	}))
	defer ts.Close()

	_, err := fetch(context.Background(), ts.URL, 1024)
	if err == nil || !strings.Contains(err.Error(), "untrusted asset host") {
		t.Fatalf("redirect to untrusted host should be refused, got: %v", err)
	}
}

func TestFetchRejectsOversizedResponse(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("12345678901234567890"))
	}))
	defer ts.Close()

	_, err := fetch(context.Background(), ts.URL, 10)
	if err == nil || !strings.Contains(err.Error(), "exceeds 10 bytes") {
		t.Fatalf("fetch should reject oversized response, got: %v", err)
	}
}

func TestFetchIncludesErrorMessageOnFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
	}))
	defer ts.Close()

	_, err := fetch(context.Background(), ts.URL, 1024)
	if err == nil || !strings.Contains(err.Error(), "API rate limit exceeded") {
		t.Fatalf("fetch should include remote error message, got: %v", err)
	}
}

func TestGetAssetRetriesATransientFailure(t *testing.T) {
	var hits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			// A connection killed before the response headers is the shape a
			// second attempt can clear; a refused status is not.
			hijackAndDrop(w)
			return
		}
		_, _ = w.Write([]byte("asset"))
	}))
	defer ts.Close()

	old := client.Load()
	client.Store(&http.Client{Timeout: 5 * time.Second})
	t.Cleanup(func() { client.Store(old) })

	data, err := fetch(context.Background(), ts.URL, 1024)
	if err != nil {
		t.Fatalf("fetch should recover from a dropped connection, got: %v", err)
	}
	if string(data) != "asset" {
		t.Fatalf("fetch returned %q, want %q", data, "asset")
	}
	if hits.Load() != 2 {
		t.Fatalf("server saw %d requests, want 2 (one retry)", hits.Load())
	}
}

func TestGetAssetDoesNotRetryARefusedStatus(t *testing.T) {
	var hits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	if _, err := fetch(context.Background(), ts.URL, 1024); err == nil {
		t.Fatal("fetch should fail on 404")
	}
	if hits.Load() != 1 {
		t.Fatalf("server saw %d requests, want 1 (404 is not transient)", hits.Load())
	}
}

// A redirect the URL check refuses is a decision this process made, and it
// arrives wrapped in the same *url.Error a dropped connection does.
func TestGetAssetDoesNotRetryARefusedRedirect(t *testing.T) {
	var hits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "https://evil.example.com/malicious", http.StatusFound)
	}))
	defer ts.Close()

	_, err := fetch(context.Background(), ts.URL, 1024)
	if err == nil || !strings.Contains(err.Error(), "untrusted asset host") {
		t.Fatalf("redirect to untrusted host should be refused, got: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("server saw %d requests, want 1 (a refused redirect is not transient)", hits.Load())
	}
}

func TestGetAssetStopsRetryingWhenTheContextEnds(t *testing.T) {
	var hits atomic.Int64
	// The cancel waits for the first request rather than a fixed delay, so
	// the retry loop is provably entered before it is cut: a sleep long
	// enough on a slow machine cancels before the first attempt, and the
	// test then passes without having exercised a single retry.
	seen := make(chan struct{})
	var once sync.Once
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		once.Do(func() { close(seen) })
		hijackAndDrop(w)
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-seen:
		case <-time.After(10 * time.Second):
		}
		cancel()
	}()
	_, err := fetch(ctx, ts.URL, 1024)
	<-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled once the caller gives up, got: %v", err)
	}
	if hits.Load() > assetAttempts {
		t.Fatalf("server saw %d requests, want at most %d", hits.Load(), assetAttempts)
	}
}

func TestDownloadNamesTheAssetItCouldNotFinish(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("half"))
		// Closing without the promised bytes ends the body early.
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer ts.Close()

	var buf bytes.Buffer
	_, err := download(context.Background(), ts.URL, maxAssetBytes, &buf)
	if err == nil {
		t.Fatal("download should fail on a truncated body")
	}
	if !strings.Contains(err.Error(), ts.URL) {
		t.Fatalf("error should name the asset, got: %v", err)
	}
	if !strings.Contains(err.Error(), "4 bytes") {
		t.Fatalf("error should report how far the transfer got, got: %v", err)
	}
}

// hijackAndDrop takes the connection out from under the client without a
// response, as a proxy dying or a network changing does.
func hijackAndDrop(w http.ResponseWriter) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		return
	}
	conn.Close()
}

func TestReleaseNilReceiver(t *testing.T) {
	var rel *Release
	if got := rel.Version(); got != "" {
		t.Fatalf("expected empty version for nil release, got %q", got)
	}
	if rel.NewerThan("v1.0.0") {
		t.Fatal("nil release should not report newer than current")
	}
}

// rtFunc answers each request with whatever the test returns for it.
type rtFunc func(*http.Request) *http.Response

func (f rtFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req), nil }

func stubResponse(req *http.Request, status int, header http.Header, body string) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

// rateLimitedAPI answers the REST endpoint with the rate-limit refusal GitHub
// sends an unauthenticated client, and github.com/o/r/releases/latest with a
// redirect to location.
func rateLimitedAPI(t *testing.T, status int, location string) *[]string {
	t.Helper()
	var seen []string
	old := client.Load()
	client.Store(&http.Client{Transport: rtFunc(func(req *http.Request) *http.Response {
		seen = append(seen, req.Method+" "+req.URL.String())
		switch req.URL.String() {
		case "https://api.github.com/repos/o/r/releases/latest":
			return stubResponse(req, status, nil, `{"message":"API rate limit exceeded for 192.0.2.1."}`)
		case "https://github.com/o/r/releases/latest":
			return stubResponse(req, http.StatusFound, http.Header{"Location": {location}}, "")
		}
		return stubResponse(req, http.StatusOK, nil, "followed past the release redirect")
	})})
	t.Cleanup(func() { client.Store(old) })
	return &seen
}

// An unauthenticated client shares 60 API requests an hour per address, so
// a rate-limited API must not stop `gauntlet update`: the tag comes from the
// github.com redirect, which that limit does not cover, and the two assets
// Apply verifies are named by their release download URLs.
func TestCheckFallsBackToTheReleaseRedirectWhenRateLimited(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		seen := rateLimitedAPI(t, status, "https://github.com/o/r/releases/tag/v1.2.3")
		rel, err := Check(context.Background(), "o/r")
		if err != nil {
			t.Fatalf("status %d: Check: %v (requests %v)", status, err, *seen)
		}
		if rel.TagName != "v1.2.3" || rel.HTMLURL != "https://github.com/o/r/releases/tag/v1.2.3" {
			t.Fatalf("status %d: release %+v, want tag v1.2.3 from the redirect", status, rel)
		}
		want := map[string]string{
			assetName("1.2.3"): "https://github.com/o/r/releases/download/v1.2.3/" + assetName("1.2.3"),
			"checksums.txt":    "https://github.com/o/r/releases/download/v1.2.3/checksums.txt",
		}
		if len(rel.Assets) != len(want) {
			t.Fatalf("status %d: assets %+v, want %v", status, rel.Assets, want)
		}
		for _, a := range rel.Assets {
			if want[a.Name] != a.URL {
				t.Fatalf("status %d: asset %s at %q, want %q", status, a.Name, a.URL, want[a.Name])
			}
		}
		if got := len(*seen); got != 2 {
			t.Fatalf("status %d: requests %v, want the API call and one unfollowed redirect", status, *seen)
		}
	}
}

// The redirect target is read off the wire, so only a tag of the same
// repository on github.com is taken; anything else fails with the API's own
// refusal kept in the message.
func TestCheckRefusesAReleaseRedirectItCannotRead(t *testing.T) {
	for _, location := range []string{
		"https://github.com/o/r/releases",
		"https://github.com/other/r/releases/tag/v1.2.3",
		"https://example.com/o/r/releases/tag/v1.2.3",
		"http://github.com/o/r/releases/tag/v1.2.3",
		"https://github.com/o/r/releases/tag/v1.2.3/../../x",
		"https://github.com/o/r/releases/tag/..",
		"https://github.com/o/r/releases/tag/",
		"",
	} {
		rateLimitedAPI(t, http.StatusForbidden, location)
		_, err := Check(context.Background(), "o/r")
		if err == nil || !strings.Contains(err.Error(), "rate limit exceeded") {
			t.Fatalf("redirect to %q: want a refusal naming the API error, got %v", location, err)
		}
	}
}
