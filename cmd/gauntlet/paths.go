// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
)

// resolveDirs expands and validates the target directories.
//
// A pattern is expanded here as well as by the shell, so a quoted --dirs
// '~/src/*' works, and one that matches nothing is taken literally if it
// exists. An absolute path to a directory is never expanded. Non-directories
// among a pattern's matches are skipped (a glob over a source tree hits files
// too), but a literal path that is not a directory is a usage error: the user
// named something specific.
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
	var accepted []os.FileInfo
	for _, entry := range list {
		expanded, literal := entry, literalDir(entry)
		if !literal {
			var err error
			if expanded, err = gauntlethome.ExpandPath(entry); err != nil {
				return nil, fmt.Errorf("%s: %w", label, err)
			}
			if expanded == "" {
				return nil, fmt.Errorf("%s is empty", label)
			}
		}
		matches := []string{expanded}
		globbed := !literal && isGlob(expanded)
		if globbed {
			found, err := filepath.Glob(expanded)
			_, exists := os.Lstat(expanded)
			switch {
			case len(found) > 0:
				matches = found
			case exists == nil:
				globbed = false // the name itself holds the characters, as [slug] does
			case err != nil:
				return nil, fmt.Errorf("%s: bad pattern %q: %w", label, entry, err)
			default:
				return nil, fmt.Errorf("%s: %q matched nothing", label, entry)
			}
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
					return nil, fmt.Errorf("%s %s: no such directory", label, abs)
				}
				return nil, fmt.Errorf("%s %s: %w", label, abs, err)
			}
			if !fi.IsDir() {
				if globbed {
					continue
				}
				return nil, fmt.Errorf("%s %s: not a directory", label, abs)
			}
			added++
			// Deduplicate by identity (device and inode), not by text: two
			// spellings of one tree (a symlink, or NFC and NFD on macOS) are
			// one tree, and two Linux directories that differ only by
			// normalization form are two.
			if slices.ContainsFunc(accepted, func(prev os.FileInfo) bool { return os.SameFile(fi, prev) }) {
				continue // one tree twice would just block on its own lock
			}
			out = append(out, abs)
			accepted = append(accepted, fi)
		}
		if globbed && added == 0 {
			return nil, fmt.Errorf("%s: %q matched no directories", label, entry)
		}
	}
	return out, nil
}

// refuseSharedCheckout is an error when two of dirs are in one git checkout.
// Each directory gets agents of its own, and those two would share a working
// tree: a failed review's retry resets all of it, and a commit step commits
// all of it.
func refuseSharedCheckout(dirs []string) error {
	if len(dirs) < 2 {
		return nil
	}
	first := make(map[string]string, len(dirs))
	for _, dir := range dirs {
		root := gitx.CheckoutRoot(dir)
		if root == "" {
			continue
		}
		if other, taken := first[root]; taken {
			return fmt.Errorf("--dirs: %s and %s are in one checkout, %s, where their agents would undo "+
				"each other's work: pass --dir %s, and --paths to review only part of it", other, dir, root, root)
		}
		first[root] = dir
	}
	return nil
}

// isGlob reports whether a path needs expansion. filepath.Match's
// metacharacters are the ones that matter here.
func isGlob(p string) bool { return strings.ContainsAny(p, "*?[") }

// literalDir reports whether dir is the absolute path of a directory, which is
// taken as written: its name can hold what would expand, match, or be trimmed.
func literalDir(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}
