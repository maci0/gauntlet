// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"time"
)

// ListFilesAtMost returns the repository's files, relative to its root and in
// git's own idea of what belongs: tracked files plus untracked ones that are
// not ignored. It is what a tree scan should walk, since the repo already
// declares which directories are build output and which are dependencies.
// The listing stops after n paths: a scan that will only look at the first
// hundred thousand files must not keep the rest of a million-file listing
// alive as substrings of one giant string. n <= 0 lists all of them.
func (r *Repo) ListFilesAtMost(ctx context.Context, n int) ([]string, error) {
	return r.listFiles(ctx, n)
}

// ListFilesMatching is ListFilesAtMost restricted to a git pathspec (a glob
// matched against the basename when it contains no slash). Prompt discovery
// asks for "*-review.md" so a large tree is not walked just to find a handful
// of files. An empty glob lists everything.
func (r *Repo) ListFilesMatching(ctx context.Context, glob string) ([]string, error) {
	if glob == "" {
		return r.listFiles(ctx, 0)
	}
	return r.listFiles(ctx, 0, glob)
}

func (r *Repo) listFiles(ctx context.Context, limit int, pathspec ...string) ([]string, error) {
	if r == nil || !Available() {
		return nil, errGitUnavailable
	}
	args := make([]string, 0, 6+len(pathspec))
	args = append(args, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if len(pathspec) > 0 {
		args = append(args, "--")
		args = append(args, pathspec...)
	}
	out, err := r.run(ctx, gitSlow, args...)
	if err != nil {
		return nil, err
	}
	if limit > 0 {
		return splitNULAtMost(out, limit), nil
	}
	return splitNUL(out), nil
}

// ChangedSince returns the files touched by commits at or after cutoff. It
// says which parts of a tree are alive: a directory nobody has edited in a
// quarter is not where the next review should look.
//
// The window is an instant the caller computed, not a relative phrase. git
// resolves "--since=90 days ago" against its own wall clock, so two callers
// an hour apart, or one caller replayed a seeded run on a later day, get
// different churn over the same tree. The cutoff is therefore a parameter:
// Repo.Now debounces the sample cache and is unset on a churn handle, so
// reading it here would silently give a wall-clock cutoff and lose the
// replay the caller asked for. It is carried in UTC so the result does not
// shift with the machine's zone.
//
// At most changedSinceMax paths come back, the same bound ListFilesAtMost
// takes from its caller: the suggester folds each returned path into a
// per-extension count, so keeping past the first hundred thousand records
// buys a count no rule can tell from the capped one, while a decade of
// commits on a busy tree otherwise stays alive as substrings of one 32 MiB
// string (gitOutputMax) for the scan's duration. The commit count is capped
// too (--max-count=changedSinceMax): without it git streams the entire
// window into that bound and the read fails outright instead of returning
// the prefix the caller would have kept. It returns nil, without running
// git, when the receiver is nil or git is unavailable.
const changedSinceMax = 100_000

// ChangedSince returns the files touched by commits at or after cutoff.
func (r *Repo) ChangedSince(ctx context.Context, cutoff time.Time) ([]string, error) {
	if r == nil || !Available() {
		return nil, errGitUnavailable
	}
	// Git commit timestamps carry whole seconds and git truncates a
	// fractional --since to the second (verified against git: since
	// ...00.500Z still matches the ...00 commit). Formatting the cutoff
	// as RFC3339 therefore asked about the second containing it, so a
	// commit in that second but before a fractional cutoff was reported
	// as at or after it. Ceiling the cutoff to the next whole second
	// keeps the documented boundary: a commit at or after the instant
	// is in, one before it is out, at the resolution git can express.
	cutoff = cutoff.UTC()
	if ns := cutoff.Nanosecond(); ns > 0 {
		cutoff = cutoff.Truncate(time.Second).Add(time.Second)
	}
	since := cutoff.Format(time.RFC3339)
	out, err := r.run(ctx, gitSlow, "log", "--since="+since,
		"--max-count="+strconv.Itoa(changedSinceMax), "--name-only",
		"--no-renames", "--pretty=format:", "-z")
	if err != nil {
		return nil, err
	}
	return splitNULAtMost(out, changedSinceMax), nil
}

// splitNUL splits git's -z output, dropping the empty records its formats
// leave between entries (`git log --pretty=format:` writes one at every
// commit boundary).
//
// A record is taken exactly as git wrote it. -z exists so a path survives
// byte for byte, and git carries a leading or trailing space in a file name
// like any other character: trimming here would turn " notes.md" into
// "notes.md", which names nothing on disk. A stacked PR body would then list
// a file the commit did not touch, and the suggester's tree listing would key
// its file signals on a name the tree does not have.
func splitNUL(out []byte) []string {
	// One backing string for every record: the listing is already in memory,
	// and substrings of it beat a copy per path. Count the NULs so the slice
	// is sized once; git -z usually terminates the last record, but a missing
	// terminator still fits in +1.
	paths := make([]string, 0, bytes.Count(out, nulByte)+1)
	text := string(out)
	for len(text) > 0 {
		i := strings.IndexByte(text, 0)
		if i < 0 {
			paths = append(paths, text)
			break
		}
		if i > 0 {
			paths = append(paths, text[:i])
		}
		text = text[i+1:]
	}
	return paths
}

// splitNULAtMost copies at most n records out of git's -z output. Unlike
// splitNUL it does not alias the input, so the caller can drop the rest of a
// huge listing without the kept paths pinning it.
func splitNULAtMost(out []byte, n int) []string {
	if n <= 0 {
		return nil
	}
	// Size the slice from the input, not from n alone: every record is at
	// least one byte plus its NUL terminator, so a cap of n huge (a caller
	// passing a bound past what this output can hold) would otherwise ask
	// the allocator for n string slots and panic out of range before any
	// record is read. len(out)/2+1 bounds the records this output can
	// contain, and min keeps the allocation to that bound.
	paths := make([]string, 0, min(n, len(out)/2+1))
	start := 0
	for start < len(out) {
		rel := bytes.IndexByte(out[start:], 0)
		end := len(out)
		if rel >= 0 {
			end = start + rel
		}
		if end > start {
			paths = append(paths, string(out[start:end]))
			if len(paths) == n {
				return paths
			}
		}
		if rel < 0 {
			break
		}
		start = end + 1
	}
	return paths
}
