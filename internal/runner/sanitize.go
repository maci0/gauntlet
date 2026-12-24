// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
)

// pathListLimit is how many paths a one-line message names before it counts
// the rest instead.
const pathListLimit = 3

// safePaths renders worktree paths for an error or log line. They come from
// git status against a possibly hostile tree: a file name may carry escape,
// control, or bidi characters, which git's -z output leaves raw, so anything
// headed for a message that is not sanitized downstream (a returned error the
// caller prints raw) is stripped here. Matching and own-artifact comparison
// still see the exact paths; only display text passes through this.
func safePaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = normalize.Sanitize(p)
	}
	return out
}

// safePathList lists at most limit paths (cleaned) and counts the rest from
// len(paths). It prints what humanize.ListOf on fully cleaned paths would,
// without sanitizing all of them: a tree with thousands of untracked files
// would otherwise sanitize every one to render the first three.
func safePathList(paths []string, limit int) string {
	limit = max(limit, 1)
	shown := paths[:min(len(paths), limit)]
	return humanize.ListOf(safePaths(shown), limit, len(paths))
}
