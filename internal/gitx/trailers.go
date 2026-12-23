// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

// aiTrailer reports whether one commit message line is AI attribution.
// Cursor injects these at git commit despite the commit prompt ban:
// "Co-Authored-By: Cursor <cursoragent@cursor.com>", "Generated-by: Cursor",
// "Made-with: Cursor". The Co-Authored-By key alone does not count: the
// value must name Cursor, so a human co-author survives. Generated-by
// and Made-with count by key alone.
func aiTrailer(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	// Case-insensitive scans without a lowercased copy: a commit message is
	// short, but ToLower allocated one copy per line per call.
	if containsFold(t, "cursoragent") {
		return true
	}
	key, value, ok := strings.Cut(t, ":")
	if !ok {
		return false
	}
	switch {
	case equalFoldTrim(key, "co-authored-by"):
		// A human co-author carries the same key: only a value naming
		// Cursor is attribution this sweep may strip.
		return containsFold(value, "cursor")
	case equalFoldTrim(key, "generated-by"), equalFoldTrim(key, "made-with"):
		return true
	}
	return false
}

// containsFold reports whether s holds sub under ASCII case folding. The
// trailers this matches are ASCII words; a non-ASCII rune simply never
// matches those bytes. ToLower folded most such runes the same way, with
// one exception: U+0130 lowers to "i" plus a combining dot, so a key
// spelled "made-wİth" compared equal after ToLower and is kept verbatim
// here, the safe direction for a sweep that must not strip a human line.
func containsFold(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	// Cheap test first: only positions whose first byte folds to sub's
	// first byte can start a match, so the inner fold runs only there.
	first := foldByte(sub[0])
	for i := 0; i+len(sub) <= len(s); i++ {
		if foldByte(s[i]) != first {
			continue
		}
		j := 1
		for j < len(sub) && foldByte(s[i+j]) == foldByte(sub[j]) {
			j++
		}
		if j == len(sub) {
			return true
		}
	}
	return false
}

func equalFoldTrim(s, want string) bool {
	return strings.EqualFold(strings.TrimSpace(s), want)
}

func foldByte(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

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
