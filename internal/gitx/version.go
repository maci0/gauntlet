// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os/exec"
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

// minVersion is MinVersion as the numbers BelowFloor compares.
var minVersion = mustParseVersion(MinVersion)

// versionMaxBytes bounds what `git --version` may print. The line is one
// version and, on macOS, a distribution suffix.
const versionMaxBytes = 256

// The version line is memoized per resolved binary: a version string does
// not change while one binary stays on PATH, and doctor's text and JSON
// reports each fork `git --version` to learn it. Keying the memo on the
// binary the PATH memo resolved keeps PATH changes honest the same way
// gitPath's does. An empty answer is not memoized: git present but unreadable
// now may read next call, and caching its failure would pin that first miss
// for the run.
var (
	versionMu   sync.Mutex
	versionFor  string
	versionLine string
)

// Version returns the first line of `git --version` for the git on PATH, as
// git printed it ("git version 2.43.0"), or "" when git is missing, not
// executable, or printed nothing. The same PATH memo gitPath keeps applies, so
// this and a run's first git call name the same binary.
func Version(ctx context.Context) string {
	git := gitPath()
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
	if !ok {
		return false, false
	}
	if major != minVersion[0] {
		return major < minVersion[0], true
	}
	return minor < minVersion[1], true
}

// parseVersion reads the first dotted number pair in a `git --version` line,
// so a distribution suffix ("git version 2.39.3 (Apple Git-146)", "git
// version 2.43.0.windows.1") does not decide the comparison. A digit scan
// replaces the regexp it used to run: FindStringSubmatch allocated the match
// slice and both captures per call, on a line already capped at
// versionMaxBytes. A component that overflows int is unread, as Atoi's error
// made it.
func parseVersion(line string) (major, minor int, ok bool) {
	for i := 0; i+1 < len(line); i++ {
		if line[i] < '0' || line[i] > '9' {
			continue
		}
		j := i
		for j < len(line) && line[j] >= '0' && line[j] <= '9' {
			j++
		}
		if j >= len(line) || line[j] != '.' {
			i = j - 1
			continue
		}
		k := j + 1
		if k >= len(line) || line[k] < '0' || line[k] > '9' {
			i = j
			continue
		}
		e := k
		for e < len(line) && line[e] >= '0' && line[e] <= '9' {
			e++
		}
		var majorOK, minorOK bool
		if major, majorOK = atoiDigits(line[i:j]); !majorOK {
			return 0, 0, false
		}
		if minor, minorOK = atoiDigits(line[k:e]); !minorOK {
			return 0, 0, false
		}
		return major, minor, true
	}
	return 0, 0, false
}

// atoiDigits converts a non-empty all-digit slice, refusing a value past
// MaxInt the way strconv.Atoi's range error does.
func atoiDigits(s string) (int, bool) {
	n := 0
	for i := 0; i < len(s); i++ {
		d := int(s[i] - '0')
		if n > (int(^uint(0)>>1)-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

// mustParseVersion reads the floor constant, so a malformed one fails at
// package load rather than as every call answering "old git".
func mustParseVersion(s string) [2]int {
	major, minor, ok := parseVersion(s)
	if !ok {
		panic("gitx: MinVersion is not a version: " + s)
	}
	return [2]int{major, minor}
}
