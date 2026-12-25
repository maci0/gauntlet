// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/gauntlethome"
)

// releaseTarget is the install fixture the apply tests share: a release
// carrying payload with its correct checksum, and a target holding old.
func releaseTarget(t *testing.T, payload []byte) (rel *Release, target string, old []byte) {
	t.Helper()
	h := sha256.Sum256(payload)
	_, rel = releaseServer(t, payload, hex.EncodeToString(h[:]))
	target = filepath.Join(t.TempDir(), "gauntlet")
	old = []byte("#!/bin/sh\necho old\n")
	if err := os.WriteFile(target, old, 0o755); err != nil {
		t.Fatal(err)
	}
	return rel, target, old
}

// releaseServer serves one asset and a checksums.txt, optionally lying about
// the hash.
func releaseServer(t *testing.T, payload []byte, sum string) (*httptest.Server, *Release) {
	t.Helper()
	name := assetName("9.9.9")
	mux := http.NewServeMux()
	mux.HandleFunc("/asset", func(w http.ResponseWriter, r *http.Request) { w.Write(payload) })
	mux.HandleFunc("/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(sum + "  " + name + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	rel := &Release{TagName: "v9.9.9"}
	body := `{"tag_name":"v9.9.9","assets":[
		{"name":"` + name + `","browser_download_url":"` + srv.URL + `/asset"},
		{"name":"checksums.txt","browser_download_url":"` + srv.URL + `/checksums.txt"}]}`
	if err := json.Unmarshal([]byte(body), rel); err != nil {
		t.Fatal(err)
	}
	return srv, rel
}

func TestApplyRejectsChecksumMismatch(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	_, rel := releaseServer(t, payload, strings.Repeat("0", 64))

	target := filepath.Join(t.TempDir(), "gauntlet")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := applyTo(context.Background(), rel, target)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch, got %v", err)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "old binary" {
		t.Fatal("a failed verification must leave the existing binary untouched")
	}
	// And no partial download is left lying around.
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".gauntlet-update-*"))
	if len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
}

func TestApplyRefusesReleaseWithoutChecksums(t *testing.T) {
	rel := &Release{TagName: "v9.9.9"}
	rel.Assets = append(rel.Assets, struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}{Name: assetName("9.9.9"), URL: "http://127.0.0.1:1/asset"})

	if _, err := Apply(context.Background(), rel); err == nil ||
		!strings.Contains(err.Error(), "checksums.txt") {
		t.Fatalf("unverifiable release must be refused, got %v", err)
	}
}

func TestApplyRefusesReleaseWithoutPlatformAsset(t *testing.T) {
	rel := &Release{TagName: "v9.9.9"}
	rel.Assets = append(rel.Assets, struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}{Name: "checksums.txt", URL: "http://127.0.0.1:1/checksums.txt"})

	target := filepath.Join(t.TempDir(), "gauntlet")
	if _, err := applyTo(context.Background(), rel, target); err == nil ||
		!strings.Contains(err.Error(), "has no asset") {
		t.Fatalf("release without platform asset must be refused, got %v", err)
	}
}

func TestApplyRefusesMissingChecksumEntry(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	mux := http.NewServeMux()
	mux.HandleFunc("/asset", func(w http.ResponseWriter, r *http.Request) { w.Write(payload) })
	mux.HandleFunc("/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("a", 64) + "  some_other_asset\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	name := assetName("9.9.9")
	rel := &Release{TagName: "v9.9.9"}
	rel.Assets = append(rel.Assets,
		struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		}{Name: name, URL: srv.URL + "/asset"},
		struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		}{Name: "checksums.txt", URL: srv.URL + "/checksums.txt"},
	)

	target := filepath.Join(t.TempDir(), "gauntlet")
	if _, err := applyTo(context.Background(), rel, target); err == nil ||
		!strings.Contains(err.Error(), "checksums.txt has no entry for "+name) {
		t.Fatalf("missing checksum entry must be refused, got %v", err)
	}
}

func TestApplyReplacesTargetOnMatch(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	h := sha256.Sum256(payload)
	_, rel := releaseServer(t, payload, hex.EncodeToString(h[:]))

	target := filepath.Join(t.TempDir(), "gauntlet")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := applyTo(context.Background(), rel, target)
	if err != nil {
		t.Fatal(err)
	}
	if got != target {
		t.Fatalf("replaced %q, want %q", got, target)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(payload) {
		t.Fatalf("binary not replaced: %q", body)
	}
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("replacement is not executable: %v", fi.Mode())
	}
	// No temp files survive a successful install.
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".gauntlet-update-*"))
	if len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
}

// The rename that installs a release is the one step an update cannot undo,
// so the binary it replaces is kept beside it, with its SHA-256: a rollback
// verifies the copy against that digest, then renames it back over the new
// one.
func TestApplyKeepsTheReplacedBinaryForRollback(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	rel, target, old := releaseTarget(t, payload)

	if _, err := applyTo(context.Background(), rel, target); err != nil {
		t.Fatal(err)
	}
	prev := target + PreviousSuffix
	kept, err := os.ReadFile(prev)
	if err != nil {
		t.Fatalf("the replaced binary was not kept: %v", err)
	}
	if string(kept) != string(old) {
		t.Fatalf("kept %q, want the binary that was replaced", kept)
	}
	fi, err := os.Stat(prev)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("the kept binary is not executable: %v", fi.Mode())
	}
	// The documented rollback renames the copy back, so putting it back
	// must restore the old binary byte for byte.
	if err := os.Rename(prev, target); err != nil {
		t.Fatal(err)
	}
	back, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(back) != string(old) {
		t.Fatalf("rollback restored %q, want the previous binary", back)
	}
}

// Installing the same release twice is the same run twice: a user runs the
// command again, the auto-updater ticks twice, a reloaded process checks
// again. The second install has nothing to replace, and doing it anyway
// overwrites the rollback copy with the release just installed, so the
// documented way back is gone.
func TestApplyTwiceLeavesTheRollbackCopyAlone(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	rel, target, old := releaseTarget(t, payload)

	if _, err := applyTo(context.Background(), rel, target); err != nil {
		t.Fatal(err)
	}
	got, err := applyTo(context.Background(), rel, target)
	if err != nil {
		t.Fatalf("second install: %v", err)
	}
	if got != target {
		t.Fatalf("second install replaced %q, want %q", got, target)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(payload) {
		t.Fatalf("second install left %q, want the release", body)
	}
	kept, err := os.ReadFile(target + PreviousSuffix)
	if err != nil {
		t.Fatalf("the second install dropped the rollback copy: %v", err)
	}
	if string(kept) != string(old) {
		t.Fatalf("rollback copy is now %q, want the binary the first install replaced", kept)
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".gauntlet-update-*"))
	if len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
}

// The window between the rollback copy and the rename is the one a kill can
// land in that leaves a state no run produced: the copy is on disk and the
// binary it was copied from is still in place. A rerun over that state has to
// converge on the release, and the copy has to end up holding the binary the
// install replaced, not a second copy of itself.
func TestApplyConvergesAfterAKillBetweenTheCopyAndTheRename(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	rel, target, old := releaseTarget(t, payload)
	// The state a run killed between keepPrevious and os.Rename leaves.
	if err := os.WriteFile(target+PreviousSuffix, old, 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := applyTo(context.Background(), rel, target)
	if err != nil {
		t.Fatalf("install over an interrupted one: %v", err)
	}
	if got != target {
		t.Fatalf("installed %q, want %q", got, target)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(payload) {
		t.Fatalf("left %q, want the release", body)
	}
	kept, err := os.ReadFile(target + PreviousSuffix)
	if err != nil {
		t.Fatalf("the rollback copy is gone: %v", err)
	}
	if string(kept) != string(old) {
		t.Fatalf("rollback copy is %q, want the binary the install replaced", kept)
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".gauntlet-update-*"))
	if len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
}

// A release that never verified replaced nothing, so there is nothing to roll
// back to and the copy is not made.
func TestApplyLeavesNoRollbackCopyAfterAFailedVerification(t *testing.T) {
	payload := []byte("#!/bin/sh\necho new\n")
	_, rel := releaseServer(t, payload, strings.Repeat("0", 64))

	target := filepath.Join(t.TempDir(), "gauntlet")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := applyTo(context.Background(), rel, target); err == nil {
		t.Fatal("want a checksum mismatch")
	}
	if _, err := os.Stat(target + PreviousSuffix); !os.IsNotExist(err) {
		t.Fatalf("a failed verification must not leave %s (stat err=%v)", PreviousSuffix, err)
	}
}

// An update killed mid-download (SIGKILL, OOM, power cut) skips every defer
// and leaves its partial download beside the binary. The next update sweeps
// what is old enough to be certainly abandoned and touches nothing else.
func TestSweepStaleTempsRemovesOnlyAbandonedDownloads(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("partial"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := write(".gauntlet-update-old")
	fresh := write(".gauntlet-update-new")
	other := write("gauntlet")
	// The age is expressed in StaleTempAge and the sweep reads a clock handed
	// to it, so the verdict cannot move when the constant moves or when the
	// walk to the temp dir takes longer than the margin over that age leaves.
	clock := time.Now()
	past := clock.Add(-2 * gauntlethome.StaleTempAge)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}

	gauntlethome.SweepStaleTemps(dir, ".gauntlet-update-", gauntlethome.StaleTempAge, func() time.Time { return clock })

	for _, p := range []string{fresh, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s must survive the sweep: %v", filepath.Base(p), err)
		}
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the abandoned download should be gone (stat err=%v)", err)
	}
}

// The rollback in docs/CLI.md installs <binary>.previous by name, so it has to
// refuse a copy that is not the one an update kept: one changed since, or one
// with no digest beside it. The commands run here are the ones on that page.
func TestDocumentedRollbackChecksTheCopy(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "..", "docs", "CLI.md"))
	if err != nil {
		t.Fatal(err)
	}
	const fence = "```"
	_, rest, found := strings.Cut(string(page), fence+"sh\nbinary_path=")
	recipe, _, closed := strings.Cut(rest, fence)
	if !found || !closed {
		t.Fatal("docs/CLI.md has no rollback commands")
	}
	for name, c := range map[string]struct {
		tamper func(target string) error
		want   string
	}{
		"kept copy": {func(string) error { return nil }, "old binary"},
		"changed copy": {func(target string) error {
			return os.WriteFile(target+PreviousSuffix, []byte("planted binary"), 0o755)
		}, "new binary"},
		"no digest": {func(target string) error { return os.Remove(target + PreviousDigestSuffix) }, "new binary"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "gauntlet")
			if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			sum, err := fileSum(target)
			if err != nil {
				t.Fatal(err)
			}
			if err := keepPrevious(target, sum); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("new binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := c.tamper(target); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", "binary_path="+recipe)
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if restored := c.want == "old binary"; (err == nil) != restored {
				t.Errorf("the rollback ended with %v\n%s", err, out)
			}
			got, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("the installed binary is %q, want %q", got, c.want)
			}
		})
	}
}
