// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"syscall"

	"github.com/maci0/gauntlet/internal/runx"
)

// MinVersion is the oldest git this package can talk to. The calls that take
// a ref or path the reviewed repository supplied separate it from the
// options with `--end-of-options` (git 2.24), and branches are created with
// `git switch` (2.23), so an older git answers "unknown option" where a broken
// repository would have answered something else. README states the floor,
// and BelowFloor is how `gauntlet doctor` checks the machine against it.
const MinVersion = "2.24"

// versionMaxBytes bounds what `git --version` may print. The line is one
// version and, on macOS, a distribution suffix.
const versionMaxBytes = 256

// The version line is memoized per resolved binary: a version string does
// not change while one binary stays on PATH, and doctor's text and JSON
// reports each fork `git --version` to learn it. Keying the memo on the
// binary keeps it right when PATH changes. An empty answer is not memoized: git present but unreadable
// now may read next call, and caching its failure would pin that first miss
// for the run.
var (
	versionMu   sync.Mutex
	versionFor  string
	versionLine string
)

// Version returns the first line of `git --version` for the git on PATH, as
// git printed it ("git version 2.43.0"), or "" when git is missing, not
// executable, or printed nothing. A run's git calls use the same binary.
func Version(ctx context.Context) string {
	git := gitBin.Path()
	if git == "" {
		return ""
	}
	versionMu.Lock()
	if versionLine != "" && versionFor == git {
		line := versionLine
		versionMu.Unlock()
		return line
	}
	versionMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, gitQuick)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, "--version")
	cmd.Env = runx.AbsPATHEnv()
	cmd.Stdin = nil
	out, _ := runx.Bound(cmd, versionMaxBytes, runx.WaitGrace)
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	if err := runx.Outcome(ctx, cmd.Run()); err != nil && out.String() == "" {
		return ""
	}
	line := runx.FirstLine(out.String())
	if line != "" {
		versionMu.Lock()
		versionFor, versionLine = git, line
		versionMu.Unlock()
	}
	return line
}

// BelowFloor reports whether a `git --version` line names a git older than the
// minimum, and whether the line carried a version at all. An unreadable
// version is not a pass: a caller that cannot read it has no ground to claim
// the machine meets the floor, and says so in its own words.
func BelowFloor(line string) (below, known bool) {
	major, minor, ok := parseVersion(line)
	minMajor, minMinor, _ := parseVersion(MinVersion)
	return ok && (major < minMajor || major == minMajor && minor < minMinor), ok
}

// parseVersion reads the first dotted number pair in a `git --version` line,
// so a distribution suffix ("git version 2.39.3 (Apple Git-146)", "git
// version 2.43.0.windows.1") does not decide the comparison.
func parseVersion(line string) (major, minor int, ok bool) {
	pair := regexp.MustCompile(`([0-9]+)\.([0-9]+)`).FindStringSubmatch(line)
	if pair == nil {
		return 0, 0, false
	}
	major, majorErr := strconv.Atoi(pair[1])
	minor, minorErr := strconv.Atoi(pair[2])
	return major, minor, majorErr == nil && minorErr == nil
}
