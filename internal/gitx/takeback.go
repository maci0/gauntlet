// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
)

// mergeStart is the oldest time a file can have that a merge started now
// writes. The kernel stamps files from a clock that lags by up to a tick.
func mergeStart() time.Time { return time.Now().Add(-10 * time.Millisecond) }

// takeBack undoes what a merge of ref wrote before git failed over a file: a
// full disk, a lock, or a directory it may not write to. Git leaves that part in
// the checkout, and in the index when it got that far, so the next commit would
// take it for the user's.
//
// A merge git refused wrote nothing, and what is in its way is the user's. So a
// file is taken back only when it is no older than start and holds what git was
// writing, whole or cut off. The error names the rest.
func (r *Repo) takeBack(ctx context.Context, ref string, start time.Time) error {
	ctx = context.WithoutCancel(ctx)
	at, err := r.place()
	if err != nil {
		return err
	}
	tree, changes, err := r.mergeChanges(ctx, ref)
	if err != nil {
		return fmt.Errorf("part of it may be left in the checkout: %w", err)
	}
	if staged, err := r.stagedAll(ctx, tree, changes); err != nil {
		return fmt.Errorf("part of it may be left in the checkout: %w", err)
	} else if staged {
		// The files are all written too. What else the user staged stays.
		if _, err := r.run(ctx, gitSlow, "read-tree", "-m", "-u", tree, "HEAD"); err != nil {
			return fmt.Errorf("it is left in the checkout, staged: %w", err)
		}
		return nil
	}
	root, err := os.OpenRoot(at.top)
	if err != nil {
		return err
	}
	defer root.Close()

	var left []string
	var restore strings.Builder
	// The added files go first: one can be where a directory was, or its
	// directory where a file was.
	for _, added := range []bool{true, false} {
		for _, c := range changes {
			if c.added != added || c.submodule {
				continue
			}
			fi, err := root.Lstat(c.path)
			switch {
			case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
				if !added && changedSince(root, path.Dir(c.path), start) {
					restore.WriteString(c.path + "\x00")
				}
			case err != nil:
				left = append(left, c.path)
			case c.blob == "" || fi.IsDir() || fi.ModTime().Before(start):
			default:
				wrote, err := r.wrote(ctx, root, c, fi)
				switch {
				case err == nil && !wrote:
				case err == nil && !added:
					restore.WriteString(c.path + "\x00")
				case err != nil || root.Remove(c.path) != nil:
					left = append(left, c.path)
				default:
					// Git keeps no empty directory either.
					for dir := path.Dir(c.path); dir != "." && root.Remove(dir) == nil; dir = path.Dir(dir) {
					}
				}
			}
		}
	}
	if restore.Len() > 0 {
		if _, err := r.subRepo(at.top).runIn(ctx, strings.NewReader(restore.String()), gitNormal,
			"checkout-index", "--force", "-z", "--stdin"); err != nil {
			return fmt.Errorf("part of it is left in the checkout: %w", err)
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("part of it is left in the checkout: %s", nameList(left))
	}
	return nil
}

// mergeChange is one path a merge writes or deletes.
type mergeChange struct {
	path      string // from the top of the checkout
	old, blob string // what is there and what it writes, "" for nothing
	added     bool
	submodule bool
}

// mergeChanges is the tree a merge of ref makes and what that changes in HEAD's.
// Git before 2.38 can tell only for a fast-forward.
func (r *Repo) mergeChanges(ctx context.Context, ref string) (tree string, changes []mergeChange, err error) {
	tree = ref
	if _, err := r.run(ctx, gitQuick, "merge-base", "--is-ancestor", "--", "HEAD", ref); exitsWith(err, 1) {
		out, err := r.run(ctx, gitSlow, "merge-tree", "--write-tree", "--no-messages", "HEAD", ref)
		if exitsWith(err, 129) {
			return "", nil, errors.New("git before 2.38 cannot tell")
		}
		if err != nil {
			return "", nil, err
		}
		tree = strings.TrimSpace(string(out))
	} else if err != nil {
		return "", nil, err
	}
	out, err := r.run(ctx, gitNormal, "diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-abbrev",
		"--end-of-options", "HEAD", tree, "--")
	if err != nil {
		return "", nil, err
	}
	// ":<old mode> <new mode> <old id> <new id> <status>", then the path.
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(fields[i])
		if len(meta) != 5 {
			return "", nil, fmt.Errorf("unexpected git diff-tree output %q", fields[i])
		}
		c := mergeChange{path: fields[i+1], old: meta[2], blob: meta[3], added: meta[4] == "A",
			submodule: meta[0] == ":160000" || meta[1] == "160000"}
		switch meta[4] {
		case "A":
			c.old = ""
		case "D":
			c.blob = ""
		}
		changes = append(changes, c)
	}
	return tree, changes, nil
}

// stagedAll reports whether the index holds every one of the changes that lead to
// tree. Git replaces the index as a whole, once all files are written.
func (r *Repo) stagedAll(ctx context.Context, tree string, changes []mergeChange) (bool, error) {
	out, err := r.run(ctx, gitNormal, "diff-index", "--cached", "--name-only", "-z", "--no-renames",
		"--ignore-submodules=none", "--end-of-options", tree, "--")
	if err != nil {
		return false, err
	}
	differs := splitNUL(out)
	return len(changes) > 0 && !slices.ContainsFunc(changes, func(c mergeChange) bool {
		return slices.Contains(differs, c.path)
	}), nil
}

// changedSince reports whether an entry of dir, or of the nearest directory
// above it that is left, was added or removed since start.
func changedSince(root *os.Root, dir string, start time.Time) bool {
	for {
		if fi, err := root.Stat(dir); err == nil {
			return !fi.ModTime().Before(start)
		}
		if dir == "." {
			return false
		}
		dir = path.Dir(dir)
	}
}

// wrote reports whether the entry holds what the merge puts there, whole or cut
// off. It is false for what was there before, and an error for anything else.
func (r *Repo) wrote(ctx context.Context, root *os.Root, c mergeChange, fi fs.FileInfo) (bool, error) {
	link := fi.Mode()&fs.ModeSymlink != 0
	if !link && !fi.Mode().IsRegular() {
		return false, errors.New("not a file")
	}
	var blobs [2][]byte
	for i, id := range []string{c.old, c.blob} {
		if id == "" {
			continue
		}
		var err error
		if blobs[i], err = r.run(ctx, gitNormal, "cat-file", "blob", id); err != nil {
			return false, err
		}
	}
	old, blob := blobs[0], blobs[1]
	var got []byte
	if link {
		target, err := root.Readlink(c.path)
		if err != nil {
			return false, err
		}
		got = []byte(target)
	} else {
		f, err := root.OpenFile(c.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return false, err
		}
		defer f.Close()
		if got, err = io.ReadAll(io.LimitReader(f, int64(max(len(old), len(blob)))+1)); err != nil {
			return false, err
		}
	}
	switch {
	case bytes.Equal(got, blob), !link && bytes.HasPrefix(blob, got):
		return true, nil
	case c.old != "" && bytes.Equal(got, old):
		return false, nil
	}
	return false, errors.New("it holds something else")
}
