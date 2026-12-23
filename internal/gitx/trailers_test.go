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

// attributionLines holds what the agent CLIs write into a commit message or a
// pull request, by where each line was read.
var attributionLines = []string{
	// The CLI's own documentation, source, or binary.
	"Co-Authored-By: Claude Opus 5.5 (1M context) <noreply@anthropic.com>",
	"Claude-Session: https://claude.ai/code/session_01AbCdEf",
	"🤖 Generated with [Claude Code](https://claude.com/claude-code)",
	"Co-authored-by: Codex <noreply@openai.com>",
	"Generated with [Codex](https://openai.com/codex/).",
	"Generated with Codex.",
	"Co-authored-by: Qwen-Coder <qwen-coder@alibabacloud.com>",
	"Generated with Qwen Code (3-shotted by Qwen-Coder)",
	"Assisted-by: Crush:claude-sonnet-5",
	"Co-Authored-By: Crush <crush@charm.land>",
	"💘 Generated with Crush",
	"Co-Authored-By: opencode <noreply@opencode.ai>",
	"🤖 Generated with [opencode](https://opencode.ai)",
	"Co-authored-by: aider (gpt-5) <aider@aider.chat>",
	"Co-authored-by: aider (gpt-5) <noreply@aider.chat>",
	"Amp-Thread-ID: https://ampcode.com/threads/T-286b278a-3886-486d-9fea-41b949f6de19",
	"Co-authored-by: Droid",
	"Co-authored-by: openhands <openhands@all-hands.dev>",
	// Public commits and the tools' forums.
	"Co-authored-by: Cursor <cursoragent@cursor.com>",
	"Made-with: Cursor",
	"Made with [Cursor](https://cursor.com)",
	"Co-authored-by: Grok Build <cursoragent@cursor.com>",
	"Made with Grok Build",
	"Co-Authored-By: Grok 4.7 <noreply@x.ai>",
	"Co-authored-by: Copilot <223556219+Copilot@users.noreply.github.com>",
	"Co-authored-by: Copilot <copilot@github.com>",
	"Co-Authored-By: Gemini <noreply@google.com>",
	"Co-Authored-By: Gemini <176961590+gemini-code-assist[bot]@users.noreply.github.com>",
	"Co-Authored-By: Kimi Code <noreply@moonshot.cn>",
	"Co-Authored-By: ZCode <noreply@zcode.ai>",
	"Co-authored-by: Amp <amp@ampcode.com>",
	"Co-authored-by: factory-droid[bot] <138933559+factory-droid[bot]@users.noreply.github.com>",
	"Co-Authored-By: Devin AI <158243242+devin-ai-integration[bot]@users.noreply.github.com>",
	"Co-Authored-By: Oz <oz-agent@warp.dev>",
	// Forms no one tool owns.
	"  co-authored-by: cursoragent",
	"Generated-by: Cursor",
	"🤖 Generated with [Claude](https://claude.ai)",
}

// Each attribution line goes, and the lines around it stay.
func TestStripAITrailersKnowsEveryAgent(t *testing.T) {
	for _, line := range attributionLines {
		msg := "fix: guard the nil map write\n\nThe map is nil before the first load.\n\n" + line + "\nSigned-off-by: Jane <jane@example.com>\n"
		if got := stripAITrailers(msg); got != strings.Replace(msg, line+"\n", "", 1) {
			t.Errorf("stripped %q to:\n%s", line, got)
		}
	}
}

// People share their names with tools, a body may be about one, and a line may
// credit a tool that writes no prose.
func TestStripAITrailersKeepsPeopleAndProse(t *testing.T) {
	for _, line := range []string{
		"Co-Authored-By: Human <human@example.com>",
		"Co-authored-by: Claude <claude@example.com>",
		"Co-authored-by: Claude",
		"Co-authored-by: Devin Booker <devin@example.com>",
		"Co-authored-by: Amp Fiddler <12345+amp@users.noreply.github.com>",
		"Co-authored-by: Oz Bar Shalom <oz@example.com>",
		"Co-authored-by: Kimi Raikkonen <kimi@example.com>",
		"Co-authored-by: Jane Cursor <jane@precursor.example>",
		"Co-authored-by: Jane <jane@example.com>, Claude <noreply@anthropic.com>",
		"Co-authored-by: dependabot[bot] <49699333+dependabot[bot]@users.noreply.github.com>",
		"Assisted-by: Jane Doe <jane@example.com>",
		"Assisted-by: Jane: she found the race",
		"Assisted-by: https://example.com/jane",
		"Reviewed-by: Claude <claude@example.com>",
		"Mail from cursoragent@cursor.com is no longer taken for a person's.",
		"The fixtures were generated with Claude Code and fail on arm64.",
		"Generated with Codex goldens, so a new model needs a new run.",
		"Generated with protoc 34.1.",
		"Made with care.",
		"Drop the Co-authored-by: Codex <noreply@openai.com> line from the template",
	} {
		msg := "fix: guard the nil map write\n\n" + line + "\n"
		if got := stripAITrailers(msg); got != msg {
			t.Errorf("%q was stripped, leaving %q", line, got)
		}
	}
}

// FuzzStripAITrailers tests that stripping AI attribution lines from commit
// messages is deterministic, idempotent, never panics on arbitrary input,
// never turns a non-empty message empty, and never leaves an AI trailer or
// a trailing blank line in a cleaned message, and always keeps a person beside
// one. (A cleaned message does drop those trailing blank lines, and CRLF is
// normalized to LF.)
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
	for _, line := range attributionLines {
		f.Add("subject\n\n" + line + "\n")
	}
	f.Fuzz(func(t *testing.T, msg string) {
		got := stripAITrailers(msg)
		const person = "Co-authored-by: Claude <claude@example.com>"
		if with := stripAITrailers(msg + "\n" + person); !strings.HasSuffix(strings.TrimSuffix(with, "\n"), person) {
			t.Fatalf("stripAITrailers lost the person after %q: %q", msg, with)
		}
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
