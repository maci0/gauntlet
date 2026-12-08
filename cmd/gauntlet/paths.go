// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
)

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
			// Deduplicate by identity, not by resolved text: EvalSymlinks
			// preserves the spelling it was handed, so one tree named in
			// NFC and NFD (a macOS checkout and a shell) resolves to two
			// strings and would run twice, blocking on its own lock. The
			// stat above already followed symlinks, so SameFile (device
			// and inode) decides: it merges the two spellings exactly
			// when the filesystem does, and keeps two Linux directories
			// that differ only by normalization form apart.
			dup := false
			realAbs := gitx.RealPath(abs)
			for _, prev := range out {
				if realAbs == gitx.RealPath(prev) {
					dup = true
					break
				}
				if pfi, err := os.Stat(prev); err == nil && os.SameFile(fi, pfi) {
					dup = true
					break
				}
			}
			if dup {
				continue // one tree twice would just block on its own lock
			}
			out = append(out, abs)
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
