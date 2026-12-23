// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	// aiProduct is what nothing but the product is called.
	aiProduct = `claude code|codex|cursor(?:[ -]?agent)?|grok build|gemini cli|qwen code|kimi code|crush|opencode|zcode|github copilot|aider|droid`
	// aiName adds the names a person or a part of the change can have too.
	aiName = aiProduct + `|claude|gemini|qwen|grok|kimi|copilot|chatgpt|deepseek`
)

// aiTrailerRe matches a whole line that credits an AI tool, in the words the
// tools themselves write into a commit message or a pull request. A co-author
// is known by address: people are called Claude, Devin, and Amp too, so a name
// alone counts only when it is a product's and no address follows.
var aiTrailerRe = sync.OnceValue(func() *regexp.Regexp {
	const (
		address = `noreply@(?:anthropic\.com|openai\.com|google\.com|moonshot\.(?:ai|cn)|opencode\.ai|x\.ai|z\.ai|zcode\.ai|aider\.chat)` +
			`|cursoragent@cursor\.com|qwen-coder@alibabacloud\.com|crush@charm\.land|copilot@github\.com` +
			`|amp@ampcode\.com|aider@aider\.chat|oz-agent@warp\.dev|openhands@all-hands\.dev` +
			`|(?:\d+\+)?(?:copilot|(?:factory-droid|devin-ai-integration|gemini-code-assist)\[bot\])@users\.noreply\.github\.com`
	)
	return regexp.MustCompile(`(?i)^\s*(?:` +
		`(?:co-authored|assisted)-by\s*:[^<]*<(?:` + address + `)>` +
		`|assisted-by\s*:\s*[^\s:@<>]+:[^\s/@<>][^@<>]*` + // AGENT:MODEL, as the Linux kernel asks for
		`|(?:generated-by|made-with|claude-session|amp-thread-id)\s*:.*` +
		`|(?:(?:co-authored|assisted)-by\s*:|[^\pL\pN]*(?:generated|made)\s+(?:with|by)\s)\s*\[?(?:` + aiProduct + `)\]?(?:\s*\([^()]*\))*\.?` +
		`|🤖\W*generated\s+(?:with|by)\s.*` +
		`)\s*$`)
})

// aiTrailer reports whether one commit message line is AI attribution, which
// the CLIs add despite the commit prompt's ban.
func aiTrailer(line string) bool { return aiTrailerRe().MatchString(line) }

// aiCreditRe matches the credit an agent writes into a subject of its own: a
// trailer, the robot emoji, a verb of making followed by a tool or a model, or
// a tool the subject ends in after "with" or "by".
var aiCreditRe = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[\s(])(?:(?:co-authored|assisted|generated)-by|made-with)\s*:|cursoragent|🤖` +
		`|\b(?:generated|written|created|made|authored|assisted|implemented|powered|reviewed)\s+(?:with|by|using)\s+\W{0,2}(?:(?:an?|the)\s+)?(?:` + aiName +
		`|openai|anthropic|gpt|opus|sonnet|haiku|ai|llm|amp|devin|agy|clanker|dsh|microagent|feynman|omp|pi|prime-agent)\b` +
		`|\b(?:with|by)\s+(?:` + aiName + `)[\s.)\]]*$`)
})

// CreditsAI reports whether a commit subject credits an AI tool or model for
// the change. One that only names a tool describes it: "fix: cap the gemini
// token limit" is no credit, nor is "fix: read files written by older releases".
func CreditsAI(subject string) bool { return aiCreditRe().MatchString(subject) }

// stripAITrailers drops AI attribution lines, preserving everything else
// including Signed-off-by. It returns the message unchanged when no AI
// trailer is present, and never returns an empty message: a commit whose
// whole body is trailers keeps its original text rather than becoming
// an empty commit.
func stripAITrailers(msg string) string {
	lines := strings.Split(strings.ReplaceAll(msg, "\r\n", "\n"), "\n")
	had := len(lines)
	lines = slices.DeleteFunc(lines, aiTrailer)
	if len(lines) == had {
		return msg
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return msg
	}
	return strings.Join(lines, "\n") + "\n"
}

// StripAITrailers removes AI attribution trailers from HEAD's message,
// amending in place. Only a commit made after HEAD was at since is this
// step's to amend: one that HEAD was moved to belongs to another branch or to
// the remote. --amend without --reset-author keeps the original author;
// --no-verify matches CommitAll; --only leaves what is staged out of the
// amended commit, and staged; --allow-empty takes a commit that holds no change.
func (r *Repo) StripAITrailers(ctx context.Context, since string) (bool, error) {
	head, err := r.Tip(ctx, "HEAD")
	if err != nil {
		if !r.HasBaseline() {
			return false, nil
		}
		return false, err
	}
	if head == since {
		return false, nil
	}
	out, err := r.run(ctx, gitQuick, "log", "-1", "--format=%B", "HEAD", "--")
	if err != nil {
		return false, fmt.Errorf("git log: %w", err)
	}
	msg := string(out)
	cleaned := stripAITrailers(msg)
	if cleaned == msg {
		return false, nil
	}
	if made, err := r.madeSince(ctx, head, since); err != nil || !made {
		return false, err
	}
	if _, err := r.runIn(ctx, bytes.NewReader([]byte(cleaned)), gitNormal,
		"commit", "--amend", "--only", "--allow-empty", "--no-verify", "--quiet", "-F", "-"); err != nil {
		return false, fmt.Errorf("git commit --amend: %w", err)
	}
	return true, nil
}

// madeSince reports whether head, HEAD's commit, was created after HEAD was at
// since, rather than being where a switch, reset or fast-forward put HEAD. A
// repository that keeps no reflog cannot tell, which reads as created.
func (r *Repo) madeSince(ctx context.Context, head, since string) (bool, error) {
	out, err := r.run(ctx, gitQuick, "log", "-g", "-n", "100", "--format=%H %gs", "HEAD", "--")
	if err != nil {
		return false, fmt.Errorf("git log -g: %w", err)
	}
	for line := range strings.Lines(string(out)) {
		commit, reason, _ := strings.Cut(strings.TrimSpace(line), " ")
		if commit == since {
			return false, nil
		}
		if commit == head && !strings.HasPrefix(reason, "checkout: ") &&
			!strings.HasPrefix(reason, "reset: ") && !strings.HasSuffix(reason, ": Fast-forward") {
			return true, nil
		}
	}
	return len(out) == 0, nil
}
