// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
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
		product = `claude code|codex|cursor(?: ?agent)?|grok build|gemini cli|qwen code|kimi code|crush|opencode|zcode|github copilot|aider|droid`
	)
	return regexp.MustCompile(`(?i)^\s*(?:` +
		`(?:co-authored|assisted)-by\s*:[^<]*<(?:` + address + `)>` +
		`|assisted-by\s*:\s*[^\s:@<>]+:[^\s/@<>][^@<>]*` + // AGENT:MODEL, as the Linux kernel asks for
		`|(?:generated-by|made-with|claude-session|amp-thread-id)\s*:.*` +
		`|(?:(?:co-authored|assisted)-by\s*:|[^\pL\pN]*(?:generated|made)\s+(?:with|by)\s)\s*\[?(?:` + product + `)\]?(?:\s*\([^()]*\))*\.?` +
		`|🤖\W*generated\s+(?:with|by)\s.*` +
		`)\s*$`)
})

// aiTrailer reports whether one commit message line is AI attribution, which
// the CLIs add despite the commit prompt's ban.
func aiTrailer(line string) bool { return aiTrailerRe().MatchString(line) }

// stripAITrailers drops AI attribution lines, preserving everything else
// including Signed-off-by. It returns the message unchanged when no AI
// trailer is present, and never returns an empty message: a commit whose
// whole body is trailers keeps its original text rather than becoming
// an empty commit.
func stripAITrailers(msg string) string {
	// SplitSeq walks the lines without materializing the slice ReplaceAll
	// would build a copy for: the common case (no trailer) returns msg
	// untouched, so the only allocation then is the keep slice the strip
	// itself needs. Lines are read with any trailing '\r' folded away,
	// the same normalization ReplaceAll applied.
	// The kept lines must be materialised for the trailing-blank trim and
	// the join below, so collect them in the same pass.
	var keep []string
	dropped := false
	lastKept := false
	for l := range strings.SplitSeq(msg, "\n") {
		l = strings.TrimSuffix(l, "\r")
		if aiTrailer(l) {
			dropped = true
			lastKept = false
			continue
		}
		keep = append(keep, l)
		lastKept = true
	}
	if !dropped {
		return msg
	}
	// ReplaceAll only folds a '\r' that precedes a '\n'; the final line has
	// no '\n' after it, so a trailing '\r' there survives verbatim. Restore
	// the one TrimSuffix above took from a kept final line.
	if lastKept && strings.HasSuffix(msg, "\r") {
		keep[len(keep)-1] += "\r"
	}
	for len(keep) > 0 && strings.TrimSpace(keep[len(keep)-1]) == "" {
		keep = keep[:len(keep)-1]
	}
	if len(keep) == 0 {
		return msg
	}
	return strings.Join(keep, "\n") + "\n"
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
	// One conversion: the second string(out) copied the whole message
	// again only to compare against the cleaned text.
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
