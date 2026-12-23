// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/safefile"
)

// Snapshot is HEAD, the index, and the worktree (including untracked files,
// excluding ignored) at one moment. Restore puts the tree back to this state,
// which is what makes an in-place retry start from the same files the first
// attempt saw without discarding the user's own uncommitted work.
type Snapshot struct {
	head      string
	branch    string // "" for a detached HEAD
	indexTree string
	fullTree  string
}

// Valid reports whether Restore can apply s.
func (s Snapshot) Valid() bool {
	return isHex(s.fullTree) && isHex(s.indexTree) && isHex(s.head)
}

// Snapshot records the current checkout so Restore can put it back.
// The worktree tree uses a private index, so the real index and files
// are not touched; tree objects sit in the object store until gc.
func (r *Repo) Snapshot(ctx context.Context) (Snapshot, error) {
	if r == nil || !Available() {
		return Snapshot{}, errGitUnavailable
	}
	headOut, err := r.run(ctx, gitQuick, "rev-parse", "HEAD", "--symbolic-full-name", "HEAD")
	if err != nil {
		return Snapshot{}, fmt.Errorf("cannot read HEAD: %w", err)
	}
	head, ref, _ := strings.Cut(trimLineEnd(string(headOut)), "\n")
	branch, onBranch := strings.CutPrefix(ref, "refs/heads/")
	if !onBranch {
		branch = ""
	}
	if !isHex(head) {
		// No error but not a commit either, so there is no err to wrap:
		// naming what came back is the only thing a reader can act on.
		return Snapshot{}, fmt.Errorf("cannot read HEAD: %q is not a commit", head)
	}
	indexOut, err := r.run(ctx, gitQuick, "write-tree")
	if err != nil {
		return Snapshot{}, fmt.Errorf("cannot snapshot the index: %w", err)
	}
	indexTree := strings.TrimSpace(string(indexOut))
	if !isHex(indexTree) {
		return Snapshot{}, errors.New("git write-tree returned no tree")
	}
	fullTree, err := r.worktreeTree(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{head: head, branch: branch, indexTree: indexTree, fullTree: fullTree}, nil
}

// Restore resets HEAD and its branch, the index, and the worktree to s. Calling it
// again with the same snapshot repeats those steps and converges on
// the same tree: the retry path restores before every attempt.
//
// Files the attempt created that were not in the snapshot are removed, over the
// whole tree wherever the run started; files the snapshot's ignore rules cover
// stay, matching ResetToBase. So does a new repository: it may be a clone the
// user made meanwhile, and hold commits that are nowhere else.
//
// The snapshot's objects are verified before the first destructive step, not
// after: a snapshot's trees are unreferenced, so a gc that pruned them leaves
// nothing to restore from, and the checkout throws away the working state
// those objects are the only copy of. Reporting it first leaves the tree as
// the attempt left it, which is the state the caller has to fall back on.
func (r *Repo) Restore(ctx context.Context, s Snapshot) error {
	if r == nil || !Available() {
		return errGitUnavailable
	}
	if !s.Valid() {
		return errors.New("invalid snapshot")
	}
	if err := r.verifySnapshot(ctx, s); err != nil {
		return err
	}
	r.Invalidate()
	if err := r.forceCheckout(ctx, s.branch, s.head); err != nil {
		return err
	}
	if _, err := r.run(ctx, gitNormal, "read-tree", "-u", "--reset", s.fullTree); err != nil {
		return fmt.Errorf("git read-tree: %w", err)
	}
	if err := r.cleanUntracked(ctx, "-fd"); err != nil {
		return err
	}
	if _, err := r.run(ctx, gitNormal, "read-tree", s.indexTree); err != nil {
		return fmt.Errorf("git read-tree (index): %w", err)
	}
	return nil
}

// verifySnapshot reports whether the object store still holds everything the
// snapshot names. A snapshot records trees no ref points at, so they survive
// only until a prune drops what is unreachable: gc.expire now, a repack, or a
// repository whose own gc settings are aggressive. The caller holds no lock
// and the check is three quick lookups, which is the price of not finding out
// halfway through a restore.
func (r *Repo) verifySnapshot(ctx context.Context, s Snapshot) error {
	// One process for all three. A store that cannot be searched is not
	// evidence that an object is gone, so a failure of git's own is an error
	// of its own.
	objects := []struct{ sha, kind string }{
		{s.head, "commit"},
		{s.indexTree, "tree"},
		{s.fullTree, "tree"},
	}
	var stdin strings.Builder
	for _, o := range objects {
		stdin.WriteString(o.sha + "\n")
	}
	out, err := r.runIn(ctx, strings.NewReader(stdin.String()), gitQuick, "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return fmt.Errorf("cannot read snapshot objects: %w", err)
	}
	// One answer line per input, in order: the type, or "<sha> missing".
	answers := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(answers) != len(objects) {
		return fmt.Errorf("cannot read snapshot objects: git cat-file answered %d of %d lookups", len(answers), len(objects))
	}
	for i, o := range objects {
		if answers[i] != o.kind {
			return fmt.Errorf("snapshot %s %s is no longer in the object store", o.kind, o.sha)
		}
	}
	return nil
}

// worktreeTree is snapshotTree without scratch removal.
func (r *Repo) worktreeTree(ctx context.Context) (string, error) {
	return r.snapshotTree(ctx, false)
}

// LaunchTree is that tree with this run's scratch removed. A stack
// checkout lives under .gauntlet inside the launch directory when the
// run started from a subdirectory; a commit there would change this
// id. The outside-write check compares two readings: scratch moving
// must not count, a file anywhere else must.
func (r *Repo) LaunchTree(ctx context.Context) (string, error) {
	return r.snapshotTree(ctx, true)
}

// snapshotTree writes a tree of the current worktree, including untracked
// files and excluding ignored ones, without changing the real index.
// dropScratch removes .gauntlet and .gauntlet.lock from the private index
// before the tree is written.
func (r *Repo) snapshotTree(ctx context.Context, dropScratch bool) (string, error) {
	at, err := r.place()
	if err != nil {
		return "", err
	}
	gitDir := at.gitDir
	// The reviewed repository picks gitDir: `.git` can be a symlink or a
	// gitfile whose path lands elsewhere, and `.git/info` can be planted
	// outright. Every write below lands in it, so it is proven to be a real
	// directory first, the same rule ExcludeOwnArtifacts applies to the
	// exclude file.
	if !realDir(gitDir) {
		return "", fmt.Errorf("git directory %s is not a real directory", gitDir)
	}
	r.sweepStaleSnapshots(gitDir)
	tmp, err := os.CreateTemp(gitDir, "gauntlet-snap-")
	if err != nil {
		return "", fmt.Errorf("cannot create a snapshot index: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	// The real index is copied through the descriptor CreateTemp already
	// holds, and read through O_NOFOLLOW. Reopening tmpName by name after a
	// close would throw the O_EXCL away and follow a symlink swapped into
	// the name, and a planted `.git/index` link would be read out of tree.
	src, _, openErr := safefile.OpenRead(filepath.Join(gitDir, "index"))
	if openErr == nil {
		_, err = io.Copy(tmp, src)
		err = errors.Join(err, src.Close())
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", err
	}
	if errors.Is(openErr, fs.ErrNotExist) {
		// An empty file is not a valid index; git add creates one.
		if err := os.Remove(tmpName); err != nil {
			return "", err
		}
	} else if openErr != nil {
		return "", openErr
	}
	if _, err := r.runIndex(ctx, tmpName, gitNormal, "add", "-A"); err != nil {
		return "", fmt.Errorf("cannot snapshot the worktree: %w", err)
	}
	if dropScratch {
		// One rm for both paths: --ignore-unmatch covers whichever of the
		// two scratch names is absent, so a single process does the work
		// two did on every LaunchTree call (twice per stacked review).
		if _, err := r.runIndex(ctx, tmpName, gitNormal,
			"rm", "-r", "--cached", "--ignore-unmatch", "--", ".gauntlet", ":/"+LockName); err != nil {
			return "", fmt.Errorf("cannot ignore scratch in the launch checkout: %w", err)
		}
	}
	out, err := r.runIndex(ctx, tmpName, gitQuick, "write-tree")
	if err != nil {
		return "", fmt.Errorf("cannot snapshot the worktree: %w", err)
	}
	tree := strings.TrimSpace(string(out))
	if !isHex(tree) {
		return "", errors.New("git write-tree returned no tree")
	}
	return tree, nil
}

func (r *Repo) runIndex(ctx context.Context, index string, timeout time.Duration, args ...string) ([]byte, error) {
	return r.runEnv(ctx, nil, []string{"GIT_INDEX_FILE=" + index}, timeout, args...)
}

// staleSnapshotAge is how old a leftover snapshot index must be before the
// next snapshot sweeps it. The window that creates one closes when the process
// does, so anything older belongs to a write that never finished; the age
// keeps a concurrent run's in-flight index safe, the same rule
// gauntlethome.StaleTempAge follows.
const staleSnapshotAge = time.Hour

// sweepStaleSnapshots removes the gauntlet-snap-* index files a killed process
// left in gitDir. A handle takes a snapshot per review, so it lists the
// directory once per staleSnapshotAge of the repo clock, which is what a run
// under a pinned clock sweeps by too.
func (r *Repo) sweepStaleSnapshots(gitDir string) {
	now := r.now()
	r.safeMu.Lock()
	due := r.swept.IsZero() || !now.Before(r.swept.Add(staleSnapshotAge))
	if due {
		r.swept = now
	}
	r.safeMu.Unlock()
	if !due {
		return
	}
	entries, err := os.ReadDir(gitDir)
	if err != nil {
		return
	}
	cutoff := now.Add(-staleSnapshotAge)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "gauntlet-snap-") {
			continue
		}
		// The stat, not the directory entry type, decides what a leftover is.
		// A readdir reporting no type hands back ModeIrregular, which reads as
		// "not a regular file" and would leave every snapshot behind on a
		// repository on a mount that reports it. The lstat Go already needs
		// for the mtime answers it, and it keeps a symlink planted under the
		// prefix out of the sweep.
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(gitDir, name))
	}
}
