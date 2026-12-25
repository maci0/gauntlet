// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gitx runs git safely against a possibly hostile repository and
// measures how much a review changed the working tree.
package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maci0/gauntlet/internal/runx"
)

// RealPath returns p as an absolute path with existing symlinks resolved.
func RealPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

var gitBin = runx.Tool{Name: "git"}

// Available reports whether git itself was found. Found is not the whole
// question: the calls that take a ref or path the reviewed repository supplied
// separate it from the options with `--end-of-options` (git 2.24), and
// branches are created with `git switch` (2.23), so git older than 2.24
// answers "unknown option" where a broken repository would have answered
// something else. README states that floor.
func Available() bool { return gitBin.Path() != "" }

// errGitUnavailable is what every entry point returns when git is missing, so
// a caller can tell "no git" from "git refused" with errors.Is.
var errGitUnavailable = errors.New("git is not available")

// ErrNotRepository is what a call against a directory git does not manage
// reports, so a caller can tell "this tree has no branch" from "git broke
// here" with errors.Is. The two look identical from the outside (no branch
// name, no merge targets, nothing staged), and a caller that renders them
// alike tells an operator their repository is clean when nothing was read.
var ErrNotRepository = errors.New("not a git repository")

// IsNotRepository reports whether err says the tree is not one git manages,
// rather than that the query failed on one it does.
func IsNotRepository(err error) bool { return errors.Is(err, ErrNotRepository) }

// classifyNotRepo maps git's "fatal: not a git repository" onto
// ErrNotRepository, so the answer travels with the tree it describes instead of
// living only in the message. git says it with exit status 128, which it also
// uses for a repository whose HEAD cannot be read, so the status alone cannot
// separate them and git's own wording is the only signal there is.
//
// The wording is matched against the error's message rather than
// ExitError.Stderr, because execGitEnv folds stderr into the message after
// redacting it (status.go's exitsWith unwraps to the *exec.ExitError for the
// same reason), which leaves the exit error's own capture empty. A caller that
// treats an unreadable HEAD alike is no worse off than before; the case this
// exists for is a git that failed some other way, which keeps its own error.
func classifyNotRepo(err error) error {
	if err == nil {
		return nil
	}
	ee, ok := errors.AsType[*exec.ExitError](err)
	if !ok || ee.ExitCode() != 128 {
		return err
	}
	if strings.Contains(err.Error(), "not a git repository") {
		return fmt.Errorf("%w: %w", ErrNotRepository, err)
	}
	return err
}

// Repo is a working tree git commands run against.
type Repo struct {
	Dir string

	// ceiling is set for a scratch checkout: the directory above which git
	// must not look for the repository of one that has lost its .git, since
	// the first it would find is the user's.
	ceiling string

	// wtMu serializes worktree bookkeeping. Git validates every registered
	// worktree while adding or removing one, so two of those running at once
	// can trip over each other's half-deleted metadata:
	//
	//	fatal: failed to read .git/worktrees/<other>/commondir
	//
	// The operations take milliseconds, and getting one wrong strands a
	// branch or a checkout in the reviewed repo.
	wtMu sync.Mutex

	// baseMu guards the baseline and the flag that retires the probe. The
	// flag is set only by a probe that read a commit, so a probe that failed
	// (git not on PATH yet, a rev-parse that did not answer) is retried by
	// the next caller instead of pinning the handle to "no measurement" for
	// the life of the run.
	baseMu   sync.Mutex
	baseSet  bool
	baseline string

	mu       sync.Mutex
	lastAt   time.Time
	lastVal  Stats
	haveLast bool
	// lastOwn is the own-artifact set lastVal was measured under. The
	// debounced value is a function of that set as much as of the tree, so the
	// cache is only answered to a caller holding the same one: serving it to a
	// caller with a different set would report the previous set's artifacts as
	// the tree's lines. The set is one log file and one lock file per
	// directory, so comparing it is cheaper than a git walk and far cheaper
	// than a wrong number.
	lastOwn map[string]bool

	// lineCounts caches untracked-file line counts across samples, guarded by
	// mu. Sampling repeats for the life of a loop, and re-reading every
	// untracked file each time turns one dashboard number into a background
	// disk scan that grows as reviews add files. An entry is trusted only
	// while size and mtime still match, so an edited file recomputes. Files
	// that vanish or leave the untracked set are dropped so the cap is the
	// live working set. The table stops admitting new keys at
	// lineCountCacheMax rather than dropping that set.
	lineCounts   map[string]lineCount
	lineCountGen uint64

	// own is what every git call here runs under (config.go), unless shared
	// takes its place.
	own    guard
	shared *guard

	// safeMu guards guards, one for each directory SubRepo was asked for, and
	// swept, when leftover snapshot indexes were last removed from this one.
	safeMu sync.Mutex
	guards map[string]*guard
	swept  time.Time

	// Now is the clock Sample debounces its cache against and stamps it
	// with, and the clock commit-creating verbs stamp their author and
	// committer dates from (commitDateEnv). nil means time.Now for the
	// debounce and no date pin for git, so an unclocked handle keeps the
	// wall-clock dates git would have chosen. The debounce decides whether
	// a sample is a fresh walk or a cached value, so a run whose only
	// injected clock is wall time attributes lines to whichever review
	// happened to cross the interval; the date pin is the same seam for
	// commit SHAs, which hash both dates and so differ on every replay
	// under the wall clock. One handle per run, set once by the owner.
	Now func() time.Time
}

// now is the repo clock: the injected Now, or wall time. Nil-safe so a zero
// Repo can still be asked.
func (r *Repo) now() time.Time {
	if r != nil && r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// lineCount is one cached count and the stat it was measured against. mtime
// equality is the whole validation, so on a filesystem with coarse timestamps
// a same-size rewrite inside one tick can show stale counts for a sample;
// the numbers feed display only, which make(1) long ago decided this
// tradeoff is good enough for.
type lineCount struct {
	size    int64
	modTime time.Time
	lines   int
	gen     uint64
}

// lineCountCacheMax bounds the table. A var so tests can shrink it;
// production always sees 4096. Sample reads it under r.mu from lanes, so
// tests write it through setLineCountCacheMax: a plain write racing a
// lane's read is a data race.
var lineCountCacheMax atomic.Int64

func init() { lineCountCacheMax.Store(4096) }

func getLineCountCacheMax() int { return int(lineCountCacheMax.Load()) }

func setLineCountCacheMax(n int) { lineCountCacheMax.Store(int64(n)) }

// configStamp identifies one reading of a file the overlay was built from. An
// agent can write as many bytes as before and set the modification time back,
// but not the time the inode changed. A rewrite within one tick of the
// filesystem's clock still reads as unchanged.
type configStamp struct {
	inode             uint64
	size              int64
	modified, changed time.Time
}

// stampConfig reads the identity of a file, or of the one a link leads to, as
// git reads it. One that is not there stamps as the zero value.
func stampConfig(path string) configStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return configStamp{}
	}
	inode, changed := inodeOf(fi)
	return configStamp{inode, fi.Size(), fi.ModTime(), changed}
}

// Open prepares a repo handle. The baseline commit used for line stats is
// resolved on first use, so callers that only run read-only git (status,
// list, check-ignore, the file-signal scan) do not pay for a rev-parse.
// Outside a repository (or without git) every stat call reports "unknown"
// and the runner silently omits line counts.
func Open(dir string) *Repo {
	return &Repo{Dir: dir}
}

// HasBaseline reports whether line stats are measurable here.
func (r *Repo) HasBaseline() bool {
	if r == nil {
		return false
	}
	r.ensureBaseline()
	r.baseMu.Lock()
	defer r.baseMu.Unlock()
	return r.baseline != ""
}

// ensureBaseline records HEAD once, and only once it has been read. Every
// caller that compares a commit against the baseline needs it; ListFilesAtMost
// and ListFilesMatching, Status, and CheckIgnore share the handle and must not
// each spawn a git process for a commit they never compare against.
//
// The memo is keyed on having read a commit, not on having asked. A probe
// that failed describes a moment: git missing from PATH, a worktree whose
// HEAD is not written yet, a rev-parse that lost a race with a checkout.
// Retiring the handle on that answer would report "not measurable" for the
// rest of the run, and the dashboard shows n/a for a number the tree has had
// all along, so a failure is retried and only a sha retires the probe.
func (r *Repo) ensureBaseline() {
	r.baseMu.Lock()
	defer r.baseMu.Unlock()
	if r.baseSet {
		return
	}
	if !Available() {
		return
	}
	out, err := r.run(context.Background(), gitQuick, "rev-parse", "HEAD")
	if err != nil {
		return
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return
	}
	r.baseline, r.baseSet = sha, true
}

// baselineSHA returns the commit line stats are measured against, "" when the
// probe has not read one.
func (r *Repo) baselineSHA() string {
	r.baseMu.Lock()
	defer r.baseMu.Unlock()
	return r.baseline
}

// SubRepo returns a handle on dir, a worktree or subdirectory of the same
// repository, that inherits this one's clock.
func (r *Repo) SubRepo(dir string) *Repo {
	return r.subRepo(dir)
}

func (r *Repo) subRepo(dir string) *Repo {
	sub := &Repo{Dir: dir}
	if r != nil {
		// The run clock travels with the handle: a commit landed from a
		// scratch checkout must stamp the same instant the parent would,
		// or a merge-back SHAs differently from the run that replayed it.
		sub.Now = r.Now
		sub.shared = r.guardOf(dir)
		if root := r.worktreeRootDir(); filepath.Dir(dir) == root {
			sub.ceiling = root
		}
	}
	return sub
}

// InGitDir reports whether the directory is a bare repository or the .git of a
// checkout, or lies in one.
func (r *Repo) InGitDir() bool {
	has := func(dir, name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	for dir := RealPath(r.Dir); ; dir = filepath.Dir(dir) {
		switch {
		case has(dir, ".git"):
			return false
		case has(dir, "HEAD") && has(dir, "objects") && has(dir, "refs"):
			return true
		case dir == filepath.Dir(dir):
			return false
		}
	}
}

// CheckoutRoot is the root of the git checkout that holds dir, or "" outside
// one: the nearest directory with a repository in .git, or with the .git file
// of a linked worktree or a submodule.
func CheckoutRoot(dir string) string {
	dir = RealPath(dir)
	for {
		dotGit := filepath.Join(dir, ".git")
		if fi, err := os.Stat(dotGit); err == nil {
			if !fi.IsDir() {
				return dir
			}
			if _, err := os.Lstat(filepath.Join(dotGit, "HEAD")); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
