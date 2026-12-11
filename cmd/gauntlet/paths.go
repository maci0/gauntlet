// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
)

// fileID is the (device, inode) identity os.SameFile compares, keyed so
// dedup in resolveDirs is a map lookup instead of a scan over every
// accepted dir per candidate.
type fileID struct {
	dev uint64
	ino uint64
}

// fileIDOf extracts the identity from a Stat result. ok is false when the
// platform carries no syscall.Stat_t, where the caller falls back to
// os.SameFile.
func fileIDOf(fi os.FileInfo) (fileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{dev: uint64(st.Dev), ino: st.Ino}, true
}

// resolveDirs expands and validates the target directories.
//
// A pattern is expanded here as well as by the shell, so a quoted --dirs
// '~/src/*' works. Non-directories among a pattern's matches are skipped
// (a glob over a source tree hits files too), but a literal path that is not
// a directory is a usage error: the user named something specific.
func resolveDirs(opts *options) ([]string, error) {
	// Name the flag the user actually passed: a bad --dir value must not be
	// reported as a --dirs problem.
	label := "--dir"
	list := opts.dirs
	if len(list) == 0 {
		list = []string{opts.dir}
	} else {
		label = "--dirs"
	}
	out := make([]string, 0, len(list))
	// seenReal and seenIDs parallel out: each accepted dir's RealPath and
	// (device, inode) identity, computed once when it is accepted.
	// Recomputing them per candidate re-ran EvalSymlinks (a stat per path
	// component) and a Stat for every preceding dir on every new dir, so a
	// glob matching N trees cost O(N^2) symlink walks; scanning the
	// accepted dirs per candidate for a SameFile match was O(N^2) besides.
	seenReal := map[string]struct{}{}
	seenIDs := map[fileID]struct{}{}
	// fallback holds accepted FileInfos whose Sys() carried no Stat_t, for
	// the os.SameFile scans those entries still need; seenInfo holds every
	// accepted FileInfo for a candidate that itself carries no Stat_t.
	// Both are empty on Linux/macOS, where Stat always yields one.
	var fallback, seenInfo []os.FileInfo
	for _, entry := range list {
		expanded, err := gauntlethome.ExpandPath(entry)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		if expanded == "" {
			return nil, fmt.Errorf("%s is empty", label)
		}
		matches := []string{expanded}
		globbed := isGlob(expanded)
		if globbed {
			found, err := filepath.Glob(expanded)
			if err != nil {
				return nil, fmt.Errorf("%s: bad pattern %q: %w", label, entry, err)
			}
			if len(found) == 0 {
				return nil, fmt.Errorf("%s: %q matched nothing", label, entry)
			}
			matches = found
		}
		added := 0
		for _, m := range matches {
			abs, err := filepath.Abs(m)
			if err != nil {
				return nil, err
			}
			fi, err := os.Stat(abs)
			if err != nil {
				if globbed {
					continue
				}
				if errors.Is(err, os.ErrNotExist) {
					// The syscall text ("stat …: no such file or
					// directory") names the operation, not the mistake.
					return nil, fmt.Errorf("%s: %s: no such directory", label, abs)
				}
				return nil, fmt.Errorf("%s: %s: %w", label, abs, err)
			}
			if !fi.IsDir() {
				if globbed {
					continue
				}
				return nil, fmt.Errorf("%s: not a directory: %s", label, abs)
			}
			added++
			// Deduplicate by identity as well as by resolved text. Two
			// spellings of one tree (NFC and NFD, a macOS checkout and a
			// shell) resolve to two strings each: RealPath (Abs plus
			// EvalSymlinks) keeps the handed-in spelling on Linux, and on
			// macOS names the same entry under either form. SameFile
			// (device and inode), from the stat above, merges them when
			// the filesystem does and keeps two Linux directories that
			// differ only by normalization form apart.
			dup := false
			id, hasID := fileIDOf(fi)
			if hasID {
				_, dup = seenIDs[id]
			}
			// The inode check first: it answers most duplicates (the same
			// tree named twice, or through a symlink) from the stat above,
			// so the EvalSymlinks walk RealPath pays is owed only for a
			// candidate no accepted dir already matches by identity.
			var realAbs string
			if !dup {
				realAbs = gitx.RealPath(abs)
				_, dup = seenReal[realAbs]
			}
			if !dup && !hasID {
				for _, prev := range seenInfo {
					if os.SameFile(fi, prev) {
						dup = true
						break
					}
				}
			}
			if !dup && hasID {
				for _, prev := range fallback {
					if os.SameFile(fi, prev) {
						dup = true
						break
					}
				}
			}
			if dup {
				continue // one tree twice would just block on its own lock
			}
			out = append(out, abs)
			seenReal[realAbs] = struct{}{}
			if hasID {
				seenIDs[id] = struct{}{}
				seenInfo = append(seenInfo, fi)
			} else {
				fallback = append(fallback, fi)
				seenInfo = append(seenInfo, fi)
			}
		}
		if globbed && added == 0 {
			return nil, fmt.Errorf("%s: %q matched no directories", label, entry)
		}
	}
	return out, nil
}

// isGlob reports whether a path needs expansion. filepath.Match's
// metacharacters are the ones that matter here.
func isGlob(p string) bool { return strings.ContainsAny(p, "*?[") }
