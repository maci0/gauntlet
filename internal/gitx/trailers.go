// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
)

// aiTrailer reports whether one commit message line is AI attribution, which
// agents add at git commit despite the commit prompt's ban. A Co-Authored-By
// line counts only when it names Cursor or has the noreply address Claude Code
// and Codex sign with, so a person's stays. Generated-by and Made-with count by
// key alone.
func aiTrailer(line string) bool {
	line = strings.ToLower(line)
	key, value, ok := strings.Cut(line, ":")
	switch strings.TrimSpace(key) {
	case "co-authored-by":
		return strings.Contains(value, "cursor") || strings.Contains(value, "<noreply@")
	case "generated-by", "made-with":
		return ok
	}
	return strings.Contains(line, "cursoragent") || strings.Contains(line, "🤖 generated with")
}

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
