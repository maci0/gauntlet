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
	"slices"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/safefile"
)

// Snapshot is HEAD, the index, a merge in progress, and the worktree (including
// untracked files, excluding ignored) at one moment. Restore puts the tree back
// to this state, which is what makes an in-place retry start from the same
// files the first attempt saw without discarding the user's own uncommitted
// work.
type Snapshot struct {
	head     string
	branch   string // "" for a detached HEAD
	fullTree string
	// fullIndex lists fullTree, with the times of the files it was read from.
	fullIndex *stateFile
	state     map[string]*stateFile // by the names in stateFiles
}

// stateFiles are the files of the git directory a snapshot holds as they are:
// the index, since no tree records its flags or a conflict, and what a merge, a
// cherry-pick, or a revert waiting for its commit leaves beside it.
var stateFiles = []string{
	"index", "AUTO_MERGE", "CHERRY_PICK_HEAD", "MERGE_HEAD", "MERGE_MODE", "MERGE_MSG", "MERGE_RR",
	"REVERT_HEAD", "SQUASH_MSG",
}

// stateFile is one such file, or nil where there is none.
type stateFile struct {
	body []byte
	mode fs.FileMode
	// mod stays with an index: git reads a file as new as the index instead of
	// trusting the times recorded for it.
	mod time.Time
}

func readStateFile(path string) (*stateFile, error) {
	f, fi, err := safefile.OpenRead(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(f)
	return &stateFile{body, fi.Mode().Perm(), fi.ModTime()}, errors.Join(err, f.Close())
}

// fill makes the new file f a copy of s and closes it.
func (s *stateFile) fill(f *os.File) error {
	_, err := f.Write(s.body)
	return errors.Join(err, f.Chmod(s.mode), f.Close(), os.Chtimes(f.Name(), s.mod, s.mod))
}

// putBack writes s to path the way git does, through its lock file.
func (s *stateFile) putBack(path string) error {
	if s == nil {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	f, err := os.OpenFile(path+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, s.mode)
	if err != nil {
		return err
	}
	if err = s.fill(f); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Valid reports whether Restore can apply s.
func (s Snapshot) Valid() bool {
	return isHex(s.fullTree) && isHex(s.head)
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
	gitDir, err := r.stateDir()
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{head: head, branch: branch, state: map[string]*stateFile{}}
	for _, name := range stateFiles {
		if s.state[name], err = readStateFile(filepath.Join(gitDir, name)); err != nil {
			return Snapshot{}, err
		}
	}
	s.fullTree, s.fullIndex, err = r.snapshotTree(ctx, gitDir, s.state["index"], false)
	if err != nil {
		return Snapshot{}, err
	}
	return s, nil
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
// Only what differs from the snapshot is written, and by the snapshot's index:
// by the attempt's, an ignored file of the user's that it committed would go.
//
// The snapshot's objects are verified before the first destructive step, not
// after: a snapshot's tree is unreferenced, so a gc that pruned it leaves
// nothing to restore from, and the checkout throws away the working state
// those objects are the only copy of. Reporting it first leaves the tree as
// the attempt left it, which is the state the caller has to fall back on.
func (r *Repo) Restore(ctx context.Context, s Snapshot) (err error) {
	if r == nil || !Available() {
		return errGitUnavailable
	}
	if !s.Valid() {
		return errors.New("invalid snapshot")
	}
	if err := r.verifySnapshot(ctx, s); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w; git restore --source=%s :/ writes the files", err, s.fullTree)
		}
	}()
	gitDir, err := r.stateDir()
	if err != nil {
		return err
	}
	r.Invalidate()
	index, err := privateIndex(gitDir, s.fullIndex)
	if err != nil {
		return err
	}
	defer os.Remove(index)
	checkOut := func() error {
		_, err := r.runIndex(ctx, index, gitNormal, "read-tree", "-u", "--reset", "--no-sparse-checkout", s.fullTree)
		if err != nil {
			return fmt.Errorf("git read-tree: %w", err)
		}
		return nil
	}
	if err := checkOut(); err != nil {
		return err
	}
	if err := r.cleanUntracked(ctx, index, "-fd"); err != nil {
		return err
	}
	// Files the attempt moved pass for unchanged behind a link in their place,
	// until that is gone.
	if err := checkOut(); err != nil {
		return err
	}
	// Not git checkout, which ends a merge in progress.
	ref := "HEAD"
	if s.branch != "" {
		ref = "refs/heads/" + s.branch
		if _, err := r.run(ctx, gitNormal, "symbolic-ref", "HEAD", ref); err != nil {
			return fmt.Errorf("git symbolic-ref: %w", err)
		}
	}
	if err := r.updateRef(ctx, "cannot restore", ref, ref, s.head); err != nil {
		return err
	}
	for _, name := range stateFiles {
		err = errors.Join(err, s.state[name].putBack(filepath.Join(gitDir, name)))
	}
	return err
}

// verifySnapshot reports whether the object store still holds everything the
// snapshot names. A snapshot records a tree no ref points at, so it survives
// only until a prune drops what is unreachable: gc.expire now, a repack, or a
// repository whose own gc settings are aggressive. The caller holds no lock
// and the check is two quick lookups, which is the price of not finding out
// halfway through a restore.
func (r *Repo) verifySnapshot(ctx context.Context, s Snapshot) error {
	// One process for both. A store that cannot be searched is not
	// evidence that an object is gone, so a failure of git's own is an error
	// of its own.
	objects := []struct{ sha, kind string }{
		{s.head, "commit"},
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

// stateDir is the git directory of the checkout. The reviewed repository picks
// it: `.git` can be a symlink or a gitfile whose path lands elsewhere, and a
// snapshot writes into it, so it is proven to be a real directory first, the
// same rule ExcludeOwnArtifacts applies to the exclude file.
func (r *Repo) stateDir() (string, error) {
	at, err := r.place()
	if err == nil && !realDir(at.gitDir) {
		err = fmt.Errorf("git directory %s is not a real directory", at.gitDir)
	}
	return at.gitDir, err
}

// LaunchTree is the tree of the current worktree with this run's scratch
// removed. A stack checkout lives under .gauntlet inside the launch directory
// when the run started from a subdirectory; a commit there would change this
// id. The outside-write check compares two readings: scratch moving
// must not count, a file anywhere else must.
func (r *Repo) LaunchTree(ctx context.Context) (string, error) {
	gitDir, err := r.stateDir()
	if err != nil {
		return "", err
	}
	index, err := readStateFile(filepath.Join(gitDir, "index"))
	if err != nil {
		return "", err
	}
	tree, _, err := r.snapshotTree(ctx, gitDir, index, true)
	return tree, err
}

// privateIndex writes a copy of index into gitDir under a name of its own.
func privateIndex(gitDir string, index *stateFile) (string, error) {
	tmp, err := os.CreateTemp(gitDir, "gauntlet-snap-")
	if err != nil {
		return "", fmt.Errorf("cannot create a snapshot index: %w", err)
	}
	if index == nil {
		// An empty file is not a valid index; git add creates one.
		return tmp.Name(), errors.Join(tmp.Close(), os.Remove(tmp.Name()))
	}
	if err := index.fill(tmp); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("cannot write a snapshot index: %w", err)
	}
	return tmp.Name(), nil
}

// snapshotTree writes a tree of the current worktree, including untracked
// files and excluding ignored ones, without changing the real index, and
// returns the index it wrote it from. launch leaves out .gauntlet,
// .gauntlet.lock, and what git cannot add, an unreadable file or a repository
// without a commit: Restore would delete such a file as the attempt's.
func (r *Repo) snapshotTree(ctx context.Context, gitDir string, index *stateFile, launch bool) (string, *stateFile, error) {
	r.sweepStaleSnapshots(gitDir)
	tmp, err := privateIndex(gitDir, index)
	if err != nil {
		return "", nil, err
	}
	defer os.Remove(tmp)
	if err := r.unhide(ctx, tmp); err != nil {
		return "", nil, err
	}
	var how []string
	if launch {
		how = append(how, "--ignore-errors")
	}
	if err := r.stageAll(ctx, tmp, how...); err != nil && !(launch && exitsWith(err, 1)) {
		return "", nil, fmt.Errorf("cannot snapshot the worktree: %w", err)
	}
	if launch {
		// One rm for both paths: --ignore-unmatch covers whichever of the
		// two scratch names is absent, so a single process does the work
		// two did on every LaunchTree call (twice per stacked review).
		if _, err := r.runIndex(ctx, tmp, gitNormal,
			"rm", "-r", "--cached", "--ignore-unmatch", "--", ".gauntlet", ":/"+LockName); err != nil {
			return "", nil, fmt.Errorf("cannot ignore scratch in the launch checkout: %w", err)
		}
	}
	out, err := r.runIndex(ctx, tmp, gitQuick, "write-tree")
	if err != nil {
		return "", nil, fmt.Errorf("cannot snapshot the worktree: %w", err)
	}
	tree := strings.TrimSpace(string(out))
	if !isHex(tree) {
		return "", nil, errors.New("git write-tree returned no tree")
	}
	full, err := readStateFile(tmp)
	return tree, full, err
}

// unhide clears the flags that have git take a file for unchanged (assume-
// unchanged) or for absent (skip-worktree) without looking at it.
func (r *Repo) unhide(ctx context.Context, index string) error {
	var hidden strings.Builder
	env := []string{"GIT_INDEX_FILE=" + index}
	list := records{do: func(record []byte) {
		if tag, path, _ := strings.Cut(string(record), " "); tag == "h" || tag == "S" || tag == "s" {
			hidden.WriteString(path + "\x00")
		}
	}}
	o := r.overlay()
	if o.err != nil {
		return o.err
	}
	if _, err := r.execGitEnv(ctx, nil, &list, append(slices.Clip(o.env), env...), gitNormal, o.argv([]string{"ls-files", "-v", "-z", "--", ":/"})...); err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	if hidden.Len() == 0 {
		return nil
	}
	for _, flag := range []string{"--no-assume-unchanged", "--no-skip-worktree"} {
		if _, err := r.runEnv(ctx, strings.NewReader(hidden.String()), env, gitNormal,
			"update-index", flag, "-z", "--stdin"); err != nil {
			return fmt.Errorf("git update-index: %w", err)
		}
	}
	return nil
}

// runIndex is run with another index than the checkout's own, or that for "".
func (r *Repo) runIndex(ctx context.Context, index string, timeout time.Duration, args ...string) ([]byte, error) {
	var env []string
	if index != "" {
		env = []string{"GIT_INDEX_FILE=" + index}
	}
	return r.runEnv(ctx, nil, env, timeout, args...)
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
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(gitDir, name))
	}
}
