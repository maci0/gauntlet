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
	"path/filepath"
	"strings"
	"sync"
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
// Files the attempt created that were not in the snapshot are removed
// (`git clean -fd`); ignored files stay, matching ResetToBase.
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
	if _, err := r.run(ctx, gitNormal, "clean", "-fd"); err != nil {
		return fmt.Errorf("git clean -fd: %w", err)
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
	// One batched lookup for all three objects, not one subprocess per
	// object: Restore runs before every retry attempt, and each rev-parse
	// pays full git startup. cat-file --batch-check answers one line per
	// input line, in order, with the object's type or "missing", and the
	// kind check below is the ^{kind} peel rev-parse used to do. A git
	// failure of its own surfaces as a run error rather than a short
	// answer, since a store that cannot be searched is not evidence an
	// object is gone.
	objects := []struct{ sha, kind string }{
		{s.head, "commit"},
		{s.indexTree, "tree"},
		{s.fullTree, "tree"},
	}
	var stdin strings.Builder
	for _, o := range objects {
		if !isHex(o.sha) {
			return fmt.Errorf("snapshot %s %s is no longer in the object store", o.kind, o.sha)
		}
		stdin.WriteString(o.sha)
		stdin.WriteByte('\n')
	}
	out, err := r.runIn(ctx, strings.NewReader(stdin.String()), gitQuick, "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return fmt.Errorf("cannot read snapshot objects: %w", err)
	}
	// One answer line per input, in order: the bare type for a hit, and
	// "<sha> missing" for a miss (the format is ignored on a miss), so a
	// miss is told by its suffix, not by counting fields. Walk the bytes
	// directly: TrimSpace+Split built a string and a slice per Restore.
	n, bad := 0, -1
	eachLine(out, func(line []byte) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			return
		}
		if n < len(objects) && string(line) != objects[n].kind && bad < 0 {
			bad = n
		}
		n++
	})
	if n != len(objects) {
		return fmt.Errorf("cannot read snapshot objects: git cat-file answered %d of %d lookups", n, len(objects))
	}
	if bad >= 0 {
		o := objects[bad]
		return fmt.Errorf("snapshot %s %s is no longer in the object store", o.kind, o.sha)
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
	gitDir, err := r.gitDir(ctx)
	if err != nil {
		return "", err
	}
	// The reviewed repository picks gitDir: `.git` can be a symlink or a
	// gitfile whose path lands elsewhere, and `.git/info` can be planted
	// outright. Every write below lands in it, so it is proven to be a real
	// directory first, the same rule ExcludeOwnArtifacts applies to the
	// exclude file.
	if !realDir(gitDir) {
		return "", fmt.Errorf("git directory %s is not a real directory", gitDir)
	}
	sweepStaleSnapshots(gitDir, r.now())
	tmp, err := os.CreateTemp(gitDir, "gauntlet-snap-")
	if err != nil {
		return "", fmt.Errorf("cannot create a snapshot index: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	// One snapshot is taken per review of an in-place run, and the descriptor
	// outlives the unlink above on any exit that skips its close, so a run over
	// a tree whose index cannot be opened spends one file descriptor per
	// review until the process ends. The guard releases whatever the explicit
	// closes below have not, and is a no-op once one of them has, so their own
	// results are still what those branches report.
	closed := false
	closeTmp := func() error {
		if closed {
			return nil
		}
		closed = true
		return tmp.Close()
	}
	defer func() { _ = closeTmp() }()
	// The real index is copied through the descriptor CreateTemp already
	// holds, and read through O_NOFOLLOW. Reopening tmpName by name after a
	// close would throw the O_EXCL away and follow a symlink swapped into
	// the name, and a planted `.git/index` link would be read out of tree.
	if src, _, err := safefile.OpenRead(filepath.Join(gitDir, "index")); err == nil {
		_, err = io.Copy(tmp, src)
		if cerr := src.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
		if err := closeTmp(); err != nil {
			return "", err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	} else {
		if err := closeTmp(); err != nil {
			return "", err
		}
		// An empty file is not a valid index; git add will create one.
		if err := os.Remove(tmpName); err != nil {
			return "", err
		}
	}
	if _, err := r.runIndex(ctx, tmpName, gitNormal, "add", "-A"); err != nil {
		return "", fmt.Errorf("cannot snapshot the worktree: %w", err)
	}
	if dropScratch {
		// One rm for both paths: --ignore-unmatch covers whichever of the
		// two scratch names is absent, so a single process does the work
		// two did on every LaunchTree call (twice per stacked review).
		if _, err := r.runIndex(ctx, tmpName, gitNormal,
			"rm", "-r", "--cached", "--ignore-unmatch", "--", ".gauntlet", ".gauntlet.lock"); err != nil {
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

// gitDirMemo caches each checkout's git directory by its absolute Dir: a
// snapshot pays one rev-parse per review (LaunchTree twice per stacked
// review), and the answer cannot move while Dir stands — a replaced .git
// still resolves through the same joined path, which snapshotTree's realDir
// check re-proves on every call. Failures are not cached, so a checkout
// whose gitdir appears mid-run is seen by the next call. The map holds one
// entry per repository a process snapshots, keyed like sweepStaleDone.
var (
	gitDirMu   sync.Mutex
	gitDirMemo map[string]string
)

// gitDirMemoMax bounds gitDirMemo and sweepStaleDone: a long-lived
// process (the web server) addressing many trees would otherwise grow
// both one entry per tree for its life. Past the cap the memo drops
// whole, the acpProbes rule; losing a git-dir only costs one rev-parse.
const gitDirMemoMax = 256

func (r *Repo) gitDir(ctx context.Context) (string, error) {
	key := r.Dir
	if abs, err := filepath.Abs(key); err == nil {
		key = abs
	}
	gitDirMu.Lock()
	dir, ok := gitDirMemo[key]
	gitDirMu.Unlock()
	if ok {
		return dir, nil
	}
	out, err := r.run(ctx, gitQuick, "rev-parse", "--git-dir")
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(string(out))
	if dir == "" {
		return "", errors.New("git rev-parse --git-dir returned nothing")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(r.Dir, dir)
	}
	gitDirMu.Lock()
	putBoundedMap(&gitDirMemo, key, dir)
	gitDirMu.Unlock()
	return dir, nil
}

func putBoundedMap[V any](m *map[string]V, key string, val V) {
	if *m == nil {
		*m = map[string]V{}
	}
	if _, dup := (*m)[key]; !dup && len(*m) >= gitDirMemoMax {
		clear(*m)
	}
	(*m)[key] = val
}

func (r *Repo) runIndex(ctx context.Context, index string, timeout time.Duration, args ...string) ([]byte, error) {
	return r.execGitEnv(ctx, nil, []string{"GIT_INDEX_FILE=" + index}, timeout, r.argv(args)...)
}

// staleSnapshotAge is how old a leftover snapshot index must be before the
// next snapshot sweeps it. The window that creates one closes when the process
// does, so anything older belongs to a write that never finished; the age
// keeps a concurrent run's in-flight index safe, the same rule
// gauntlethome.StaleTempAge follows.
const staleSnapshotAge = time.Hour

// sweepStaleSnapshots removes leftover gauntlet-snap-* index files from gitDir
// that were left behind by a killed or crashed process. now is the repo clock:
// the sweep runs only where a snapshot is taken, which is the in-place path,
// so a run under a pinned clock leaves the same git directory a live run does.
func sweepStaleSnapshots(gitDir string, now time.Time) {
	// The sweep is cheap insurance against a killed process, not work a
	// snapshot needs: a full listing of the git directory on every
	// per-review snapshot charged each review for the last crash's cleanup.
	// A process-wide instant bounds it to once per process; a crash leaves
	// no process behind, so the next process sweeps again. The clock is the
	// repo's, so a run under a pinned clock still sweeps once per process.
	if !sweepStaleSnapshotsOnce(gitDir, now) {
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

// sweepStaleDone records, per git directory, the instant its stale
// snapshot indexes were last swept, process-wide. Keyed by directory
// so a second repository in the same process still gets its first
// sweep; the map holds one entry per repository a process snapshots,
// which for this CLI is a handful.
var (
	sweepStaleDoneMu sync.Mutex
	sweepStaleDone   map[string]time.Time
)

// sweepStaleInterval spaces sweeps a process performs per repository:
// often enough that a leftover never outlives a run by much, rare
// enough that a snapshot does not pay a directory listing for it.
const sweepStaleInterval = staleSnapshotAge

func sweepStaleSnapshotsOnce(gitDir string, now time.Time) bool {
	sweepStaleDoneMu.Lock()
	defer sweepStaleDoneMu.Unlock()
	if last, ok := sweepStaleDone[gitDir]; ok && now.Before(last.Add(sweepStaleInterval)) {
		return false
	}
	putBoundedMap(&sweepStaleDone, gitDir, now)
	return true
}
