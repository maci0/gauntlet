// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func plantCommit(t *testing.T, dir, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "work.txt"),
		[]byte("edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "add", "-A")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	cmd = exec.Command("git", "commit", "-qm", msg)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
}

// A Cursor-style commit must lose the injected trailers while keeping its
// subject, body, and author.
func TestStripAITrailersRewritesHEAD(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	before, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	plantCommit(t, r.Dir, "fix: guard the nil map write\n\nCo-Authored-By: Cursor <cursoragent@cursor.com>\nGenerated-by: Cursor")
	bodies := func() string {
		return gitOut(t, r.Dir, "log", "-1", "--format=%B")
	}
	if !strings.Contains(bodies(), "cursoragent") {
		t.Fatal("fixture carries no AI trailer, so this proves nothing")
	}
	changed, err := r.StripAITrailers(ctx, before)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("AI trailers present but nothing was stripped")
	}
	body := bodies()
	for _, banned := range []string{"cursoragent", "Co-Authored-By", "Generated-by"} {
		if strings.Contains(body, banned) {
			t.Fatalf("%q survived the strip:\n%s", banned, body)
		}
	}
	if !strings.Contains(body, "fix: guard the nil map write") {
		t.Fatalf("subject lost during the strip:\n%s", body)
	}
	if got := gitOut(t, r.Dir, "log", "-1", "--format=%an <%ae>"); got != "test <test@example.invalid>" {
		t.Fatalf("author changed to %q", got)
	}
}

// Clean commits must not move: amending without need rewrites the SHA for
// nothing and breaks the no-op contract the runner relies on.
// The amend rewrites the message alone: staged and unstaged edits stay as they
// are, and a merge keeps its parents.
func TestStripAITrailersAmendsOnlyTheMessage(t *testing.T) {
	r := newRepo(t)
	start := gitOut(t, r.Dir, "rev-parse", "HEAD")
	gitIn(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "second parent")
	second := gitOut(t, r.Dir, "rev-parse", "HEAD")
	gitIn(t, r.Dir, "reset", "-q", "--hard", start)
	gitIn(t, r.Dir, "merge", "-q", "--no-ff", "-m", "fix: x\n\nGenerated-by: Cursor", second)
	tree := gitOut(t, r.Dir, "rev-parse", "HEAD^{tree}")
	for name, body := range map[string]string{"main.go": "package staged\n", "new.go": "package fresh\n"} {
		if err := os.WriteFile(filepath.Join(r.Dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, r.Dir, "add", name)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "main.go"), []byte("package unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status := gitOut(t, r.Dir, "status", "--porcelain")

	if stripped, err := r.StripAITrailers(context.Background(), start); err != nil || !stripped {
		t.Fatalf("StripAITrailers = %v, %v, want a rewrite", stripped, err)
	}

	if got := gitOut(t, r.Dir, "log", "-1", "--format=%B"); got != "fix: x" {
		t.Errorf("message = %q, want the trailer gone", got)
	}
	if got := gitOut(t, r.Dir, "rev-parse", "HEAD^{tree}"); got != tree {
		t.Errorf("the commit's tree changed from %s to %s", tree, got)
	}
	if got := gitOut(t, r.Dir, "log", "-1", "--format=%P"); got != start+" "+second {
		t.Errorf("parents = %q, want %s %s", got, start, second)
	}
	if got := gitOut(t, r.Dir, "status", "--porcelain"); got != status {
		t.Errorf("status = %q, want the edits as they were: %q", got, status)
	}
}

func TestStripAITrailersLeavesCleanCommitsAlone(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	before, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	plantCommit(t, r.Dir, "fix: guard the nil map write\n\nSigned-off-by: test <test@example.invalid>")
	tip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	changed, err := r.StripAITrailers(ctx, before)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("clean commit was rewritten")
	}
	after, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if after != tip {
		t.Fatal("clean commit moved")
	}
}

// A commit that HEAD was moved to is somebody's own, whatever its message says.
// One made since is this step's, also when HEAD was reset in place afterwards.
func TestStripAITrailersAmendsOnlyACommitMadeSince(t *testing.T) {
	commit := []string{"commit", "-q", "--allow-empty", "-m", "fix: x\n\nGenerated-by: Cursor"}
	toTheirs := []string{"switch", "-q", "theirs"}
	for name, tc := range map[string]struct {
		moves    [][]string
		noReflog bool
		strip    bool
	}{
		"switch":                     {moves: [][]string{toTheirs}},
		"reset":                      {moves: [][]string{{"reset", "-q", "--hard", "theirs"}}},
		"fast-forward":               {moves: [][]string{{"merge", "-q", "--ff-only", "theirs"}}},
		"commit":                     {moves: [][]string{commit}, strip: true},
		"commit, then reset":         {moves: [][]string{commit, {"reset", "-q"}}, strip: true},
		"commit on another branch":   {moves: [][]string{toTheirs, commit}, strip: true},
		"commit that keeps no trace": {moves: [][]string{commit}, noReflog: true, strip: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			gitIn(t, r.Dir, "switch", "-q", "-c", "theirs")
			gitIn(t, r.Dir, commit...)
			gitIn(t, r.Dir, "switch", "-q", "-")
			if tc.noReflog {
				gitIn(t, r.Dir, "config", "core.logAllRefUpdates", "false")
				if err := os.RemoveAll(filepath.Join(r.Dir, ".git", "logs")); err != nil {
					t.Fatal(err)
				}
			}
			before := gitOut(t, r.Dir, "rev-parse", "HEAD")
			for _, args := range tc.moves {
				gitIn(t, r.Dir, args...)
			}
			tip := gitOut(t, r.Dir, "rev-parse", "HEAD")

			stripped, err := r.StripAITrailers(t.Context(), before)
			if err != nil || stripped != tc.strip {
				t.Fatalf("StripAITrailers = %v, %v, want %v", stripped, err, tc.strip)
			}
			if moved := gitOut(t, r.Dir, "rev-parse", "HEAD") != tip; moved != tc.strip {
				t.Errorf("HEAD moved = %v, want %v", moved, tc.strip)
			}
		})
	}
}

// An unchanged HEAD must stay untouched: stripping old history is not this
// step's job.
func TestStripAITrailersSkipsUnmovedHEAD(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	head, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	changed, err := r.StripAITrailers(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("unmoved HEAD was rewritten")
	}
}

// Every agent's own credit goes, and every person's stays, whatever address
// they commit from.
func TestStripAITrailersKnowsAnAgentFromAPerson(t *testing.T) {
	const subject = "fix: guard the nil map write\n"
	for _, line := range []string{
		"Co-Authored-By: Claude Opus 5 <noreply@anthropic.com>",
		"Co-authored-by: Codex <noreply@openai.com>",
		"Co-authored-by: Cursor <cursoragent@cursor.com>",
		"🤖 Generated with [Claude Code](https://claude.com/claude-code)",
		"Made-with: Cursor",
	} {
		if got := stripAITrailers(subject + "\n" + line + "\n"); got != subject {
			t.Errorf("%q survived: %q", line, got)
		}
	}
	for _, line := range []string{
		"Co-authored-by: Claude Monet <claude@example.com>",
		"Co-authored-by: Ada <12+ada@users.noreply.github.com>",
		"Signed-off-by: Ada <noreply@example.com>",
		"The page is generated with a template.",
	} {
		if msg := subject + "\n" + line + "\n"; stripAITrailers(msg) != msg {
			t.Errorf("%q was taken for an agent's credit", line)
		}
	}
}

// FuzzStripAITrailers tests that stripping AI attribution lines from commit
// messages is deterministic, idempotent, never panics on arbitrary input,
// never turns a non-empty message empty, and never leaves an AI trailer or
// a trailing blank line in a cleaned message. (A cleaned message does drop
// those trailing blank lines, and CRLF is normalized to LF.)
func FuzzStripAITrailers(f *testing.F) {
	seeds := []string{
		"fix: guard the nil map write\n\nCo-Authored-By: Cursor <cursoragent@cursor.com>\nGenerated-by: Cursor\n",
		"fix: guard the nil map write\n\nSigned-off-by: test <test@example.invalid>\n",
		"Co-Authored-By: Cursor <cursoragent@cursor.com>\nGenerated-by: Cursor",
		"fix: something\r\n\r\nMade-with: Cursor\r\n",
		"feat: test\n\n  co-authored-by: cursoragent\n",
		"subject\n\nbody\n\nCo-Authored-By: Human <human@example.com>\n",
		"",
		"\n",
		"\r\n",
		"   \n\n  \n",
		"only a subject line",
		"subject\n\nCo-Authored-By: Cursor <cursoragent@cursor.com>\n\n\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, msg string) {
		got := stripAITrailers(msg)
		if again := stripAITrailers(msg); again != got {
			t.Fatalf("stripAITrailers(%q) is not deterministic: %q vs %q", msg, got, again)
		}
		if second := stripAITrailers(got); second != got {
			t.Fatalf("stripAITrailers is not idempotent on %q:\nfirst:  %q\nsecond: %q", msg, got, second)
		}
		if strings.TrimSpace(msg) != "" && strings.TrimSpace(got) == "" {
			t.Fatalf("non-empty message %q became empty: %q", msg, got)
		}
		if got != msg {
			if !strings.HasSuffix(got, "\n") {
				t.Fatalf("cleaned message missing trailing newline: %q", got)
			}
			lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
			for _, l := range lines {
				if aiTrailer(l) {
					t.Fatalf("AI trailer %q survived in stripped message:\n%s", l, got)
				}
			}
			if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
				t.Fatalf("trailing blank line in cleaned message: %q", got)
			}
		}
	})
}
