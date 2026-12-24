// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/gauntlet/internal/safefile"
)

// Worktree is a private checkout: its own directory and branch, cut from a
// known commit. Concurrent reviews never share a tree, so they cannot
// overwrite each other's edits or observe each other's half-done work. In
// --jobs mode it is a persistent lane reused across reviews; stacked-PR mode
// advances one through the stack. Results reach the main tree only through
// Merge.
//
// A Worktree belongs to the one goroutine that created it, one lane each, and
// its fields carry no lock of their own: repo.wtMu serializes git's worktree
// bookkeeping, not this struct. Sharing one across goroutines is not supported.
type Worktree struct {
	Dir    string // absolute path of the checkout
	Branch string
	base   string // the commit the checkout was cut from
	repo   *Repo
	sub    *Repo
	// unmarked holds the files the last merge conflicted on without writing a
	// marker, as it left them: binary ones, and ones a side deleted.
	unmarked map[string]fs.FileInfo
	// merged is what the last merge staged by itself, as stagedEntries lists it.
	merged map[string]string
	link   []byte // what git wrote in the checkout's .git file
	gitDir string // the directory it names
	dirty  bool   // cleanAt failed, so another review's edits may be there
}

// newWorktree builds the handle and the repository that drives the checkout.
// The sub-handle is made here rather than on first use, so no field of a
// published Worktree is ever lazily initialized: that check-then-act is the
// shape a race takes when a second goroutine ever reaches the same checkout.
func newWorktree(r *Repo, dir, branch, base string) *Worktree {
	w := &Worktree{Dir: dir, Branch: branch, base: base, repo: r}
	if dir != "" {
		w.sub = r.subRepo(dir)
		w.readLink()
	}
	return w
}

// readLink records the .git file, for Repair, while git alone has written it.
func (w *Worktree) readLink() {
	w.gitDir = gitDirOf(w.Dir)
	w.link, _ = os.ReadFile(filepath.Join(w.Dir, ".git"))
}

// Repair puts back what git keeps for the checkout, once the agent that worked
// in it has ended: the .git file it removed or replaced, and what a killed git
// or an unfinished rebase, cherry-pick or bisect of its own left, which would
// refuse the commit and every branch after it.
func (w *Worktree) Repair() error {
	if w == nil || w.Dir == "" {
		return nil
	}
	// What a link here names may be the user's own repository, and everything
	// after this would work on that one.
	for _, dir := range []string{w.Dir, w.gitDir} {
		if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
			return errors.Join(fmt.Errorf("the agent replaced the directory %s", dir), os.Remove(dir))
		}
	}
	if gitDirOf(w.Dir) != w.gitDir {
		if err := tightenCheckout(w.Dir); err != nil {
			return err
		}
		link := filepath.Join(w.Dir, ".git")
		if err := removeTree(link); err != nil {
			return err
		}
		f, err := os.OpenFile(link, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = f.Write(w.link)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(w.gitDir)
	for _, e := range entries {
		if leftOpen(e.Name()) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(w.gitDir, e.Name())))
		}
	}
	return err
}

// leftOpen reports whether name, in a worktree's git directory, is a lock or
// the state of an operation the runner never starts. A merge is one it does.
func leftOpen(name string) bool {
	switch name {
	case "rebase-merge", "rebase-apply", "sequencer", "CHERRY_PICK_HEAD", "REVERT_HEAD":
		return true
	}
	return strings.HasSuffix(name, ".lock") || strings.HasPrefix(name, "BISECT_")
}

// subRepo is the handle that runs git inside the checkout. It is nil once the
// checkout is gone, which Remove reports by clearing Dir.
func (w *Worktree) subRepo() *Repo {
	if w == nil || w.Dir == "" {
		return nil
	}
	return w.sub
}

// Base returns the commit this worktree was cut from (or advanced to).
func (w *Worktree) Base() string { return w.base }

// LockName is the run lock gauntlet writes at the root of the checkout it
// reviews. It lives here so the ignore rules and the runner agree on one
// spelling.
const LockName = ".gauntlet.lock"

// worktreeRoot is where per-review checkouts live, relative to the repo.
// Keeping them inside the repo means one .git object store and no cross-device
// rename; keeping them under one directory means one line in info/exclude.
const worktreeRoot = ".gauntlet/worktrees"

// conflictMarker opens a conflict region. git writes seven characters and then
// the branch name, so the marker alone is what a search looks for.
var conflictMarker = []byte("<<<<<<<")

// ExcludeOwnArtifacts adds what a run writes into the reviewed tree, the
// per-review checkouts and the run lock, to .git/info/exclude, so neither ever
// shows up as an untracked file in the repository being reviewed. It is
// idempotent, and nothing else in a run depends on it, so a failure is
// reported and the run continues: the cost of a skipped exclude is noisier git
// status output. A short write is a failure, though, not a success: the next
// run's entry check would not match a truncated line and would append the
// same entry again on every run.
//
// Deciding what is missing and appending it is one read-modify-write, and two
// writers can reach it at once: --dirs builds a Repo per directory, two
// directories can be two checkouts of one repository sharing a single
// .git/info/exclude, and a second gauntlet on the same clone is a separate
// process entirely. Two writers that both read the file before either appends
// both decide the same entries are missing and both append them, so the
// exclusion is written twice, and every later run keeps the duplicates because
// its presence check stops at the first match. The whole check-then-act runs
// under one exclusive lock on a sibling file for that reason.
func (r *Repo) ExcludeOwnArtifacts(ctx context.Context) error {
	at, err := r.place()
	if err != nil {
		return err
	}
	path := filepath.Join(at.commonDir, "info", "exclude")
	// MkdirAll and the open both follow a symlink at any component, and the
	// reviewed tree picks gitDir: `.git` can be a symlink or a gitfile whose
	// path lands elsewhere, and `.git/info` can be planted outright. The
	// directory is re-checked before anything is written under it, and the
	// append itself carries O_NOFOLLOW so the last component cannot be the
	// link either. A hardlink is a real regular file and a legitimate way to
	// share one exclude between worktrees, so only a non-regular descriptor
	// is refused.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if !realDir(filepath.Dir(path)) {
		return fmt.Errorf("git exclude directory %s is not a real directory", filepath.Dir(path))
	}
	unlock, err := lockExclude(path)
	if err != nil {
		return err
	}
	defer unlock()
	// The exclude file is as plantable as its directory, so the read refuses a
	// link too. A missing file is the normal first run. A read that fails part
	// way is reported: the entries past the failure are unknown, and going on
	// would append them again.
	wanted := at.wantedEntries()
	var present map[string]bool
	needNewline, created := false, false
	if f, _, err := safefile.OpenRead(path); err == nil {
		present, needNewline, err = excludedIn(f, wanted)
		if err := errors.Join(err, f.Close()); err != nil {
			return fmt.Errorf("cannot read git exclude file %s: %w", path, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot read git exclude file %s: %w", path, err)
	} else {
		created = true
	}
	var missing []string
	for _, entry := range wanted {
		if !present[entry] {
			missing = append(missing, entry)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	// Whether this call created the exclude decides the directory sync
	// below: a file an earlier run left already has its entry recorded,
	// and only the create pays it.
	f, _, err := safefile.Append(path, 0o644)
	if err != nil {
		return err
	}
	prefix := ""
	if needNewline {
		prefix = "\n"
	}
	_, writeErr := fmt.Fprintf(f, "%s# gauntlet's own scratch: per-review worktrees and the run lock\n%s\n",
		prefix, strings.Join(missing, "\n"))
	// Sync before close so the entries a later run relies on survive the
	// power cut the close alone would leave in the page cache: an
	// unrecorded append reads back as a missing exclusion and the scratch
	// root shows as untracked work in the reviewed tree. The close is
	// where a full disk surfaces on an append that buffered, so every
	// failure is reported rather than the first one alone.
	if writeErr == nil {
		writeErr = f.Sync()
	}
	writeErr = errors.Join(writeErr, f.Close())
	if writeErr == nil && created {
		writeErr = safefile.SyncDir(filepath.Dir(path))
	}
	return writeErr
}

// lockExclude takes an exclusive lock on a file beside the exclude file, which
// ExcludeOwnArtifacts holds across its check and its append, and returns the
// function that releases it. The exclude file itself would be created by taking
// a lock on it.
func lockExclude(path string) (unlock func(), err error) {
	f, _, err := safefile.Open(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the git exclude lock: %w", err)
	}
	// Best effort, like the run lock: the file is 0600 when this call creates
	// it, and a lock this account does not own cannot be retightened anyway.
	_ = f.Chmod(0o600)
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock %s: %w", f.Name(), err)
	}
	return func() { f.Close() }, nil
}

// wantedEntries is the pair this run needs excluded, in append order. Patterns
// are anchored at the root of the working tree, which a run started in a
// subdirectory is below.
func (at place) wantedEntries() []string {
	return []string{"/" + excludeEscaper.Replace(at.prefix) + worktreeRoot + "/", "/" + LockName}
}

// excludeEscaper keeps a directory's name from being read as a pattern.
var excludeEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`)

// excludedIn reports which of wanted are lines of f, and whether f ends inside
// a line. As git reads the file, a line is a pattern up to its trailing spaces,
// and "#" starts a comment only at its beginning. A line longer than the
// buffer holds none of them, so an oversized file costs no more memory than a
// small one.
func excludedIn(f io.Reader, wanted []string) (present map[string]bool, open bool, err error) {
	present = make(map[string]bool, len(wanted))
	br := bufio.NewReaderSize(f, 8<<10)
	for {
		chunk, err := br.ReadSlice('\n')
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, false, err
		}
		if len(chunk) > 0 {
			ends := chunk[len(chunk)-1] == '\n'
			if !open && (ends || errors.Is(err, io.EOF)) {
				line := strings.TrimRight(strings.TrimRight(string(chunk), "\r\n"), " ")
				if slices.Contains(wanted, line) {
					present[line] = true
				}
			}
			open = !ends
		}
		if errors.Is(err, io.EOF) {
			return present, open, nil
		}
	}
}

// realDir reports whether path is an existing real directory. Lstat never
// reports a symlink as a directory, so a planted link fails the check. Callers
// use it before writing through a path whose components came out of the
// reviewed tree.
func realDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}

// ensureWorktreeRoot proves the scratch directory is the repository's own
// before anything is created or force-removed under it. A hostile tree can
// plant `.gauntlet` (or `worktrees` below it) as a symlink pointing anywhere;
// following it would create and remove checkouts outside the repository. Each
// existing component must therefore be a real directory, and the resolved root
// must stay inside the resolved repo.
// Callers hold wtMu, like every other worktree-bookkeeping step.
func (r *Repo) ensureWorktreeRoot() error {
	repoReal, err := filepath.EvalSymlinks(r.Dir)
	if err != nil {
		return err
	}
	dir := repoReal
	for part := range strings.SplitSeq(worktreeRoot, "/") {
		dir = filepath.Join(dir, part)
		fi, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue // MkdirAll creates the rest as real directories
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() { // a link is none to Lstat
			return fmt.Errorf("%s is not a real directory inside the repository; "+
				"refusing to write gauntlet worktrees through it", dir)
		}
	}
	return nil
}

// beginWorktreeAdd proves git is present, serializes worktree bookkeeping, and
// proves the scratch root, in that order, so no two runs shape the metadata at
// once. wtMu stays held afterwards: the caller unlocks it.
func (r *Repo) beginWorktreeAdd(withoutGit string) error {
	if !Available() {
		return errors.New(withoutGit)
	}
	r.wtMu.Lock()
	if err := r.ensureWorktreeRoot(); err != nil {
		r.wtMu.Unlock()
		return err
	}
	return nil
}

// worktreeRootDir is where per-review checkouts live in this repo.
func (r *Repo) worktreeRootDir() string {
	return filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot))
}

// worktreeDir is the checkout named by its leaf under worktreeRootDir.
//
// The leaf is slugged here rather than trusted from the caller, so a name
// carrying "..", a separator, or a leading dash cannot place a checkout
// outside the scratch root or hand it to git as an option. Callers pass
// fragments that are mostly slugged already (a run tag is not), so the slug
// here is the guarantee; it belongs to the one function that turns a name
// into a path, not to each caller's discipline.
//
// It is cut to what a file name holds. The run tag that tells two apart is at
// the front.
func (r *Repo) worktreeDir(name string) string {
	slug := BranchSlug(name)
	return filepath.Join(r.worktreeRootDir(), strings.ToValidUTF8(slug[:min(len(slug), 200)], ""))
}

// AddWorktree creates a checkout of base on a fresh branch. The name identifies
// the checkout (a persistent lane, or a one-shot conflict resolver); the tag
// (run id plus loop and lane) keeps concurrent and repeated runs from colliding
// on branch names.
func (r *Repo) AddWorktree(ctx context.Context, name, tag, base string) (*Worktree, error) {
	if err := r.beginWorktreeAdd("git is required for parallel reviews"); err != nil {
		return nil, err
	}
	defer r.wtMu.Unlock()

	slug := BranchSlug(name)
	branch := LaneBranch(tag, slug)
	return r.addWorktreeCheckout(ctx, r.worktreeDir(tag+"-"+slug), branch, base)
}

// AddStackWorktree creates the one checkout a stacked-PR run advances through
// its review branches. Unlike AddWorktree, the caller supplies the complete,
// deterministic branch name so a later invocation can recover the same stack.
func (r *Repo) AddStackWorktree(ctx context.Context, branch, tag, base string) (*Worktree, error) {
	if err := r.beginWorktreeAdd("git is required for stacked PRs"); err != nil {
		return nil, err
	}
	defer r.wtMu.Unlock()
	if err := r.ValidateBranchName(ctx, branch); err != nil {
		return nil, err
	}
	return r.addWorktreeCheckout(ctx, r.worktreeDir("stack-"+BranchSlug(tag)), branch, base)
}

// AdoptStackWorktree reopens the scratch checkout a stacked run left in
// place. It returns nil when that directory is not there. A directory that
// is there but is not a registered worktree is an error: the caller must
// not replace it, because replacing it deletes the checkout.
func (r *Repo) AdoptStackWorktree(ctx context.Context, tag string) (*Worktree, error) {
	if err := r.beginWorktreeAdd("git is required for stacked PRs"); err != nil {
		return nil, err
	}
	defer r.wtMu.Unlock()
	dir := r.worktreeDir("stack-" + BranchSlug(tag))
	fi, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("stack worktree %s is not a directory", dir)
	}
	out, err := r.run(ctx, gitQuick, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	if !worktreeListed(string(out), dir) {
		return nil, fmt.Errorf("stack worktree %s is not registered", dir)
	}
	w := newWorktree(r, dir, "", "")
	if at, err := r.place(); err != nil || RealPath(filepath.Dir(w.gitDir)) != RealPath(filepath.Join(at.commonDir, "worktrees")) {
		return nil, errors.Join(fmt.Errorf("stack worktree %s has lost its .git file", dir), err)
	}
	return w, nil
}

// worktreeListed reports whether porcelain names dir. Git prints the path
// after resolving symlinks, so comparing the path this process built misses a
// checkout that is the same directory.
func worktreeListed(porcelain, dir string) bool {
	want := RealPath(dir)
	for line := range strings.SplitSeq(porcelain, "\n") {
		rest, ok := strings.CutPrefix(line, "worktree ")
		if !ok {
			continue
		}
		// Git prints the resolved path, so the spelling a caller built
		// usually matches byte for byte; only a miss pays EvalSymlinks
		// per line, once per worktree in the list.
		if rest == want || RealPath(rest) == want {
			return true
		}
	}
	return false
}

// AddSnapshotWorktree cuts a read-only view of one commit, detached so no
// branch is created or moved. Stacked runs discover project prompts and
// compute suggestions from this snapshot of the fetched remote base, never
// from the user's checkout: an uncommitted or local-only *-review.md must not
// steer a run that publishes only remote-based work.
func (r *Repo) AddSnapshotWorktree(ctx context.Context, tag, base string) (*Worktree, error) {
	return r.addDetachedWorktree(ctx, "base-"+BranchSlug(tag), base)
}

func (r *Repo) addDetachedWorktree(ctx context.Context, name, base string) (*Worktree, error) {
	if err := r.beginWorktreeAdd("git is required for a detached checkout"); err != nil {
		return nil, err
	}
	defer r.wtMu.Unlock()
	// A leftover snapshot from a killed run sits at this same deterministic
	// path; it is gauntlet's own and carries nothing, so it is replaced.
	return r.addWorktreeCheckout(ctx, r.worktreeDir(name), "", base)
}

// removeWorktreeDir removes a checkout and git's record of it, whichever of the
// two is still there. Callers hold wtMu.
func (r *Repo) removeWorktreeDir(dir string) error {
	if dir == "" {
		return nil
	}
	rel, err := filepath.Rel(r.worktreeRootDir(), dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing to remove worktree path outside %s: %s", worktreeRoot, dir)
	}
	if err := removeTree(dir); err != nil {
		return fmt.Errorf("remove worktree dir: %w", err)
	}
	return r.forgetGone()
}

// forgetGone drops git's record of each checkout under the worktree root whose
// directory is gone, with the lock a cancelled "git worktree add" leaves on it.
// Records of the user's worktrees stay: one can be on a disk that is not
// mounted. "git worktree remove" and "prune" will not do: they delete what is
// behind a link among the records, and an agent that may write .git and its
// checkout alone can plant one. Callers hold wtMu.
func (r *Repo) forgetGone() error {
	at, err := r.place()
	if err != nil {
		return err
	}
	records := filepath.Join(RealPath(at.commonDir), "worktrees")
	entries, err := os.ReadDir(records)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	root := filepath.Join(RealPath(r.Dir), filepath.FromSlash(worktreeRoot))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		record := filepath.Join(records, e.Name())
		dotGit, _ := readRef(filepath.Join(record, "gitdir"))
		if !filepath.IsAbs(dotGit) { // worktree.useRelativePaths
			dotGit = filepath.Join(record, dotGit)
		}
		if dir := filepath.Dir(dotGit); filepath.Dir(dir) == root && gone(dir) {
			err = errors.Join(err, removeTree(record))
		}
	}
	_ = syscall.Rmdir(records) // refused while a record is left, and for a link
	return err
}

// removeTree is os.RemoveAll for what an agent wrote.
func removeTree(dir string) error {
	err := os.RemoveAll(dir)
	if errors.Is(err, fs.ErrPermission) {
		openDirs(dir)
		err = os.RemoveAll(dir)
	}
	return err
}

// openDirs makes every directory in dir writable to its owner, best effort.
// An agent can leave some that are not, as a Go module cache is, and nothing
// can be deleted from those.
func openDirs(dir string) {
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return
	}
	_ = os.Chmod(dir, ownerOnly)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	_ = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			_ = root.Chmod(name, ownerOnly)
		}
		return nil
	})
}

// abortWorktreeAdd drops a half-created checkout and, when named, its branch.
// A cancel or kill can land after git has registered the worktree and created
// the branch; both have to go. The caller still holds wtMu, and the context
// is kept alive so a cancelled add does not skip the cleanup.
//
// The failure is returned rather than dropped. A checkout of a possibly
// private tree that cannot be removed stays in the reviewed repository, and a
// branch that cannot be deleted stays in its ref list: the caller reports the
// add that failed, so it is the only place left to say what was left behind.
func (r *Repo) abortWorktreeAdd(ctx context.Context, dir, branch string) error {
	var errs []error
	if err := r.removeWorktreeDir(dir); err != nil {
		errs = append(errs, fmt.Errorf("cannot remove the partial checkout %s: %w", dir, err))
	}
	if branch != "" {
		if err := r.deleteBranch(context.WithoutCancel(ctx), branch); err != nil {
			errs = append(errs, fmt.Errorf("the failed checkout left a branch: %w", err))
		}
	}
	return errors.Join(errs...)
}

// ownerOnly is the mode a scratch directory this package creates under the
// reviewed repository is left at. The reviewed repository may be private, and
// a checkout of it is a second copy of that data on a machine that may have
// more than one local account: a directory left at 0755 hands every other user
// on the machine a readable copy of the whole tree. A directory created inside
// git's own layout, such as the .git/info holding the exclude file, is left
// at the mode git uses, because it holds no copy of the tree.
const ownerOnly = 0o700

// prepareWorktreeDir clears a leftover checkout at dir and creates its parent.
// Callers hold wtMu.
func (r *Repo) prepareWorktreeDir(dir string) error {
	if err := r.removeWorktreeDir(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), ownerOnly); err != nil {
		return err
	}
	// MkdirAll leaves a directory an earlier run already made at the mode it
	// was made with, so the components are narrowed rather than assumed.
	tightenWorktreeRoot(r.Dir)
	return nil
}

// tightenWorktreeRoot narrows the scratch directories under repo to their
// owner. Best effort: a component this account does not own cannot be chmod'ed,
// and best-effort is also what the run lock does with the file it finds
// already there.
func tightenWorktreeRoot(repo string) {
	root, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return
	}
	dir := root
	for part := range strings.SplitSeq(worktreeRoot, "/") {
		dir = filepath.Join(dir, part)
		_ = os.Chmod(dir, ownerOnly)
	}
}

// tightenCheckout narrows one finished checkout, which git itself created at
// its own umask. Called only after a successful add: an aborted one is removed
// again, and the umask git ran under is not this package's to decide.
//
// A chmod that fails leaves a full copy of a possibly private repository
// readable by every account on the machine, and nothing else in the run would
// say so, so the failure is returned rather than swallowed.
func tightenCheckout(dir string) error {
	if err := os.Chmod(dir, ownerOnly); err != nil {
		return fmt.Errorf("cannot restrict %s to its owner: %w", dir, err)
	}
	return nil
}

// reclaimEmptyBranch deletes branch when it still points at base, which means
// it carries no committed work. A leftover branch would fail worktree add: a
// hot reload continues the same run id while the successor's loop numbering
// restarts, so tags and their branches recur. One pointing anywhere else holds
// real output, and the same rule that keeps conflicted branches applies: fail
// rather than destroy.
func (r *Repo) reclaimEmptyBranch(ctx context.Context, branch, base string) error {
	tip, err := r.Tip(ctx, "refs/heads/"+branch)
	if err != nil {
		// A branch that does not exist is the ordinary case: nothing to
		// reclaim. Git answers it with "unknown revision" at exit 128.
		// Anything else (a timed-out or cancelled read, a broken ref
		// store, not-a-repository) is not evidence the branch is
		// absent, and a worktree add over a branch it never read would
		// fail later with words that blame the add instead of the read.
		if exitsWith(err, 128) && (strings.Contains(err.Error(), "unknown revision") || strings.Contains(err.Error(), "Needed a single revision")) {
			return nil
		}
		return fmt.Errorf("cannot tell whether branch %s exists: %w", branch, err)
	}
	if tip != base {
		return fmt.Errorf("branch %s already exists at %s, not base %s; merge or delete it first",
			branch, ShortSHA(tip), ShortSHA(base))
	}
	// A failure here is not swallowed for long: the worktree add then fails
	// on the branch that is still there, with git's own words.
	_, _ = r.run(ctx, gitNormal, "branch", "-D", "--", branch)
	return nil
}

// shortSHALen is how much of a commit id an error message shows. Enough to
// name a commit in `git log` without letting a full hash crowd out the message.
const shortSHALen = 12

// ShortSHA returns the bounded prefix of a commit id; slicing without the
// length cap panics on a short id ("abc"[:12]).
func ShortSHA(s string) string {
	return s[:min(shortSHALen, len(s))]
}

// addWorktreeCheckout creates a checkout of base at dir, detached when branch
// is empty or on a fresh branch otherwise. Callers hold wtMu and have already
// proved the worktree root.
func (r *Repo) addWorktreeCheckout(ctx context.Context, dir, branch, base string) (*Worktree, error) {
	if !commitIshUsable(base) {
		return nil, errOptionRefused(base)
	}
	if err := r.prepareWorktreeDir(dir); err != nil {
		return nil, err
	}
	args := []string{"worktree", "add", "--quiet"}
	if branch != "" {
		if err := r.reclaimEmptyBranch(ctx, branch, base); err != nil {
			return nil, err
		}
		args = append(args, "-b", branch, dir, base)
	} else {
		args = append(args, "--detach", dir, base)
	}
	if _, err := r.run(ctx, gitSlow, args...); err != nil {
		return nil, errors.Join(fmt.Errorf("git worktree add: %w", err), r.abortWorktreeAdd(ctx, dir, branch))
	}
	if err := tightenCheckout(dir); err != nil {
		return nil, errors.Join(err, r.abortWorktreeAdd(ctx, dir, branch))
	}
	return newWorktree(r, dir, branch, base), nil
}

// StartBranch advances a stack worktree onto a fresh child of base. The old
// branch remains: an open pull request still needs it locally and remotely.
//
// Calling it again with the same branch still at base checks that branch out
// rather than failing: a retry or a leftover from a killed attempt is the
// same state a first call produces. A branch that already carries commits is
// real output and is refused, matching reclaimEmptyBranch.
func (w *Worktree) StartBranch(ctx context.Context, branch, base string) error {
	if w == nil || w.repo == nil || w.Dir == "" {
		return errors.New("nil stack worktree")
	}
	w.repo.wtMu.Lock()
	defer w.repo.wtMu.Unlock()
	if err := w.repo.ValidateBranchName(ctx, branch); err != nil {
		return err
	}
	if !commitIshUsable(base) {
		return errOptionRefused(base)
	}
	if w.dirty {
		if err := w.cleanAt(ctx, "", base); err != nil {
			return err
		}
	}
	sub := w.subRepo()
	if _, err := sub.run(ctx, gitNormal, "switch", "--quiet", "-c", branch, base, "--"); err != nil {
		tip, tipErr := w.repo.Tip(ctx, "refs/heads/"+branch)
		baseTip, baseErr := w.repo.Tip(ctx, base)
		if tipErr != nil || baseErr != nil {
			return fmt.Errorf("git switch -c %s: %w", branch, err)
		}
		if tip != baseTip {
			return fmt.Errorf("branch %s already exists at %s, not base %s; merge or delete it first",
				branch, ShortSHA(tip), ShortSHA(baseTip))
		}
		if _, swErr := sub.run(ctx, gitNormal, "switch", "--quiet", "--", branch); swErr != nil {
			return fmt.Errorf("git switch %s: %w", branch, swErr)
		}
	}
	w.Branch, w.base = branch, base
	return nil
}

// KeepOn puts the checkout on branch, made at HEAD unless it is there already,
// and leaves the index and the files as they are: a merge an agent left open
// would have git refuse a switch.
func (w *Worktree) KeepOn(ctx context.Context, branch string) error {
	if w == nil || w.repo == nil || w.Dir == "" {
		return errors.New("nil worktree")
	}
	w.repo.wtMu.Lock()
	defer w.repo.wtMu.Unlock()
	if err := w.repo.ValidateBranchName(ctx, branch); err != nil {
		return err
	}
	sub := w.subRepo()
	tip, err := sub.Tip(ctx, "HEAD")
	if err != nil {
		return err
	}
	if _, err := sub.run(ctx, gitNormal, "branch", "--no-track", "--", branch, tip); err != nil {
		if there, tipErr := sub.Tip(ctx, "refs/heads/"+branch); tipErr != nil || there != tip {
			return fmt.Errorf("git branch %s: %w", branch, err)
		}
	}
	if _, err := sub.run(ctx, gitNormal, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
		return fmt.Errorf("git symbolic-ref: %w", err)
	}
	w.Branch, w.base = branch, tip
	return nil
}

// DiscardCurrent drops an unpublished layer: it detaches the clean checkout at
// its base and deletes only that empty gauntlet branch. The next review can then
// start another child without any failed or no-change branch in the stack.
//
// A branch git refuses to delete is reported rather than dropped: the caller
// continues with deeper layers either way, and a leftover branch left silent
// here is one no later cleanup names, because by then the name is gone.
func (w *Worktree) DiscardCurrent(ctx context.Context) error {
	if w == nil || w.repo == nil || w.Branch == "" || w.Dir == "" {
		return nil
	}
	branch := w.Branch
	if err := w.Advance(ctx, w.base); err != nil {
		return err
	}
	return w.repo.DeleteBranch(ctx, branch)
}

// CommitAll stages everything in the worktree and commits it. It reports
// whether there was anything to commit. Both a commit and an error is a commit
// without the paths git could not add: one unreadable file, or a repository
// without a commit, must not cost the rest of a review.
//
// Calling it again with nothing new staged commits nothing and reports false,
// so a retry of the finish step cannot split one review across two commits.
//
// The agent is forbidden to run git itself, so this is the only writer: a
// single commit per review, authored by the runner, with no AI attribution in
// the message (the same rule the commit-step prompt enforces). The branch's
// reflog records it as such for CommittedHere.
func (w *Worktree) CommitAll(ctx context.Context, message string) (bool, error) {
	if w == nil || w.repo == nil || w.Dir == "" {
		return false, errors.New("nil worktree")
	}
	sub := w.subRepo()
	addErr := sub.stageAll(ctx, "")
	if addErr != nil {
		if addErr = sub.stageAll(ctx, "", "--ignore-errors"); addErr != nil && !exitsWith(addErr, 1) {
			return false, addErr
		}
	}
	// The commit has one parent, whatever merge the agent left open.
	if err := os.Remove(filepath.Join(w.gitDir, "MERGE_HEAD")); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	staged, err := sub.stagedEntries(ctx)
	if err == nil {
		addErr = errors.Join(addErr, sub.unstageRepositories(ctx, staged), sub.submoduleWork(ctx, staged))
	}
	if err != nil || len(staged) == 0 {
		return false, errors.Join(addErr, err)
	}
	err = sub.commitIndex(ctx, message, []string{"GIT_REFLOG_ACTION=" + commitAllReason},
		"-c", "core.logAllRefUpdates=true")
	return err == nil, errors.Join(addErr, err)
}

// stageAll stages the whole checkout, with what lies beyond the patterns of a
// sparse one: git leaves that out otherwise, and fails over a new file there.
// index is that of runIndex.
func (r *Repo) stageAll(ctx context.Context, index string, extra ...string) error {
	args := append([]string{"add", "-A"}, extra...)
	_, err := r.runIndex(ctx, index, gitNormal, append(args, "--sparse")...)
	if exitsWith(err, 129) {
		// Git before 2.34 has no such option.
		_, err = r.runIndex(ctx, index, gitNormal, args...)
	}
	if err != nil {
		return fmt.Errorf("git add: %w", err)
	}
	return nil
}

// SetAside moves the files of a checkout that could not be committed to a
// directory named name beside it, and returns that. w checks out anew at its
// next Advance, and the next run's SweepWorktreeRoot removes the directory.
func (w *Worktree) SetAside(name string) (string, error) {
	w.repo.wtMu.Lock()
	defer w.repo.wtMu.Unlock()
	// The .git file would lead to the index of the checkout that comes next.
	// A repository the agent made in its place does not go, and may stay.
	_ = os.Remove(filepath.Join(w.Dir, ".git"))
	kept := w.repo.worktreeDir(name)
	return kept, os.Rename(w.Dir, kept)
}

// unstageRepositories takes the repositories inside the checkout off the index
// and staged, and names them in an error. Git stages the commit of one and none
// of its files. One that .gitmodules names is a submodule, and stays.
func (r *Repo) unstageRepositories(ctx context.Context, staged map[string]string) error {
	var found []string
	for path, entry := range staged {
		if was, is, _ := strings.Cut(entry, " "); was != ":160000" && strings.HasPrefix(is, "160000 ") {
			found = append(found, path)
		}
	}
	if len(found) == 0 {
		return nil
	}
	// It fails without a .gitmodules, or with none in there.
	out, _ := r.run(ctx, gitQuick, "config", "-z", "-f", ".gitmodules", "--get-regexp", `^submodule\..*\.path$`)
	for _, entry := range splitNUL(out) {
		_, path, _ := strings.Cut(entry, "\n")
		found = slices.DeleteFunc(found, func(p string) bool { return p == path })
	}
	if len(found) == 0 {
		return nil
	}
	if _, err := r.runIn(ctx, strings.NewReader(strings.Join(found, "\x00")+"\x00"), gitNormal,
		"update-index", "-z", "--force-remove", "--stdin"); err != nil {
		return fmt.Errorf("git update-index: %w", err)
	}
	for _, path := range found {
		delete(staged, path)
	}
	return fmt.Errorf("a commit cannot hold the files of a repository inside the checkout: %s", quotedList(found))
}

func quotedList(paths []string) string {
	slices.Sort(paths)
	quoted := make([]string, len(paths))
	for i, path := range paths {
		quoted[i] = strconv.Quote(path)
	}
	return nameList(quoted)
}

// submoduleWork fails over a submodule that holds what no commit of the checkout
// can, and what goes with it: edits, or a commit none of its remotes has.
func (r *Repo) submoduleWork(ctx context.Context, staged map[string]string) error {
	lost, err := r.changedSubmodules(ctx, "untracked")
	for path, entry := range staged {
		if !strings.HasPrefix(entry, ":160000 160000 ") {
			continue
		}
		sub := r.subRepo(filepath.Join(r.Dir, path))
		if out, _ := sub.run(ctx, gitQuick, "for-each-ref", "--count=1", "--contains=HEAD", "refs/remotes"); len(out) == 0 {
			lost = append(lost, path)
		}
	}
	if len(lost) > 0 {
		err = errors.Join(err, fmt.Errorf("a commit cannot hold the work inside a submodule: %s", quotedList(lost)))
	}
	return err
}

// changedSubmodules lists the submodules checked out otherwise than the index
// has them. ignore is what does not count, as for --ignore-submodules.
func (r *Repo) changedSubmodules(ctx context.Context, ignore string) (paths []string, err error) {
	if gone(filepath.Join(r.Dir, ".gitmodules")) {
		return nil, nil
	}
	changed, err := r.changedEntries(ctx, "--ignore-submodules="+ignore)
	for path, entry := range changed {
		if strings.HasPrefix(entry, ":160000 160000 ") {
			paths = append(paths, path)
		}
	}
	return paths, err
}

// commitAllReason is the reflog reason of a CommitAll commit, where git itself
// writes "commit".
const commitAllReason = "commit (review)"

// CommittedHere reports whether the local branch holds a CommitAll commit,
// made under this name or one it was renamed from. The answer comes from this
// repository's reflog, so a commit somebody else made does not count, nor does
// one whose entry has expired.
func (r *Repo) CommittedHere(ctx context.Context, branch string) (bool, error) {
	out, err := r.run(ctx, gitQuick, "log", "-g", "--format=%gs", "refs/heads/"+branch, "--")
	return strings.Contains("\n"+string(out), "\n"+commitAllReason+": "), err
}

// SquashIn stages another branch's work in this checkout without committing
// it, and reports the paths git could not merge on its own. An empty list with
// a nil error means the merge applied cleanly and is staged, or that the branch
// is known to add nothing.
//
// It is how a conflict gets somewhere private to be resolved: the conflicted
// state lives in a scratch checkout, never in the tree the user is working in.
func (w *Worktree) SquashIn(ctx context.Context, branch string) ([]string, error) {
	branch = "refs/heads/" + branch // a tag of that name would win
	paths, err := w.mergeIn(ctx, branch, "--ff", "--squash")
	if err != nil || len(paths) > 0 {
		return paths, err
	}
	sub := w.subRepo()
	clean, err := sub.nothingStaged(ctx)
	if err == nil && clean {
		err = sub.addsNothing(ctx, branch)
	}
	return nil, err
}

// MergeIn starts a true merge of ref into this checkout without committing
// it, and reports the paths git could not merge on its own, as SquashIn does.
// CommitMerge records it with ref as the second parent, which is what lets
// the result fast-forward a branch that ref's history already holds.
func (w *Worktree) MergeIn(ctx context.Context, ref string) ([]string, error) {
	return w.mergeIn(ctx, ref, "--no-commit", "--no-ff")
}

func (w *Worktree) mergeIn(ctx context.Context, ref string, mode ...string) ([]string, error) {
	if w == nil || w.repo == nil || w.Dir == "" {
		return nil, errors.New("nil worktree")
	}
	sub := w.subRepo()
	out, err := sub.run(ctx, gitSlow, append(append([]string{"merge"}, mode...), "--no-verify", "--", ref)...)
	w.merged, _ = sub.stagedEntries(ctx) // nil leaves everything to the scan
	if err == nil {
		return nil, nil
	}
	paths, uErr := sub.unmergedPaths(ctx)
	if uErr != nil {
		return nil, fmt.Errorf("git merge %s %s: %w (unmerged paths: %v)", strings.Join(mode, " "), ref, err, uErr)
	}
	if len(paths) == 0 {
		// The merge failed for a reason no editing can fix (a bad ref, a
		// checkout git refused). Report git's own words alongside the cause,
		// so a caller matching on the failure type still sees the narration.
		return nil, withDetail(fmt.Errorf("git merge %s %s: %w", strings.Join(mode, " "), ref, err), out)
	}
	w.unmarked = map[string]fs.FileInfo{}
	buf := make([]byte, scanBuffer)
	for _, p := range paths {
		name := filepath.Join(w.Dir, p)
		found, err := scanFileForMarker(name, buf)
		if fi, statErr := os.Lstat(name); err == nil && !found && statErr == nil {
			w.unmarked[p] = fi
		}
	}
	return paths, nil
}

// CommitMerge stages everything and commits the merge MergeIn started. Unlike
// CommitAll it commits when the tree matches HEAD too: the second parent is
// the point of the commit, not its diff.
//
// A second call is a no-op success. mergeUpstream can be retried after its
// first commit landed (a lost response, a crash between commit and
// fast-forward), and git commit with no merge in progress and nothing staged
// would fail and re-report a landed merge as failed. So when no merge is in
// progress and the index holds nothing, there is nothing left to record.
func (w *Worktree) CommitMerge(ctx context.Context, message string) error {
	if w == nil || w.repo == nil || w.Dir == "" {
		return errors.New("nil worktree")
	}
	sub := w.subRepo()
	if err := sub.stageAll(ctx, ""); err != nil {
		return err
	}
	// MERGE_HEAD names the merge MergeIn started. Without it the merge is
	// already committed (or never started), and a commit here would be an
	// empty one or a failure. Tip fails on an unknown ref, which is the
	// no-merge answer; a broken read fails nothingStaged too, below.
	// With a merge in progress the commit below records it even when the
	// resolved tree matches HEAD, which nothingStaged cannot say, so the
	// check only short-circuits the no-merge, nothing-staged case: a
	// second call after the first commit landed.
	if _, err := sub.Tip(ctx, "MERGE_HEAD"); err != nil {
		nothing, nErr := sub.nothingStaged(ctx)
		if nErr != nil {
			return nErr
		}
		if nothing {
			return nil
		}
		// Staged change with no merge in progress: commit it under the
		// caller's message, as a plain commit would.
	}
	if _, err := sub.run(ctx, gitNormal, "commit", "--no-verify", "--quiet", "-m", message); err != nil {
		return fmt.Errorf("git commit: %w", err)
	}
	return nil
}

// CommitScope lists the paths CommitAll would stage in this checkout, tracked
// and untracked alike, without those the last merge staged and nobody changed
// since. It is the set a conflict-marker scan has to cover: the resolver edits
// the files git reported as conflicted, but it runs with the whole tree open,
// and `git add -A` commits whatever else it touched. Git wrote no marker into
// what it merged by itself, which can be a symlink, a submodule, or a file too
// long to scan.
func (w *Worktree) CommitScope(ctx context.Context) ([]string, error) {
	if w == nil || w.repo == nil || w.Dir == "" {
		return nil, errors.New("nil worktree")
	}
	sub := w.subRepo()
	out, err := sub.run(ctx, gitQuick, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	var staged map[string]string
	if len(w.merged) > 0 {
		if staged, err = sub.stagedEntries(ctx); err != nil {
			return nil, err
		}
	}
	// Editing files leaves the index as the merge did. Without this a reset in
	// the checkout reads as a resolution that wants none of the work.
	undone := w.unmarked != nil && len(out) == 0
	for path := range w.merged {
		_, held := staged[path]
		undone = undone || !held
	}
	if undone {
		return nil, errors.New("the merge was undone in the index")
	}
	var scope []string
	for _, entry := range splitNUL(out) {
		if len(entry) < 4 {
			continue
		}
		path := entry[3:] // behind the states of the index and the file, and a space
		if was, ok := w.merged[path]; ok && was == staged[path] && entry[1] == ' ' {
			continue
		}
		scope = append(scope, path)
	}
	return scope, nil
}

// stagedEntries maps every path the index holds otherwise than HEAD to the
// modes and object ids of both, without the paths of a conflict.
func (r *Repo) stagedEntries(ctx context.Context) (map[string]string, error) {
	return r.changedEntries(ctx, "--cached", "--ignore-submodules=none")
}

// changedEntries is stagedEntries for the files as well: without "--cached" it
// has what they hold otherwise than the index.
func (r *Repo) changedEntries(ctx context.Context, how ...string) (map[string]string, error) {
	out, err := r.run(ctx, gitNormal, append([]string{"diff", "--raw", "-z", "--no-renames", "--no-abbrev"}, how...)...)
	if err != nil {
		return nil, fmt.Errorf("cannot read what changed: %w", err)
	}
	entries := map[string]string{}
	fields := splitNUL(out)
	for i := 1; i < len(fields); i += 2 {
		if entry := fields[i-1]; !strings.HasSuffix(entry, "U") {
			entries[fields[i]] = entry
		}
	}
	return entries, nil
}

// maxScanBytes bounds one file the marker scan reads. Anything larger is not
// source the resolver edited, and is refused: an unread answer is not a clean
// one.
const maxScanBytes = 8 << 20

const scanBuffer = 32 << 10

// scanFileForMarker streams one file through buf, looking for a marker, and
// refuses one past maxScanBytes, whether it was so to begin with or grew.
//
// The reviewed repository picked the name, and the agent that was asked to
// resolve the file can leave anything there. safefile.OpenRead, not os.Open:
// a symlink would be read out of the tree.
func scanFileForMarker(name string, buf []byte) (bool, error) {
	f, fi, err := safefile.OpenRead(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if fi.Size() > maxScanBytes {
		return false, fmt.Errorf("file is %d bytes, over the %d-byte scan limit", fi.Size(), maxScanBytes)
	}
	// The head of buf holds the end of the read before, too short for a marker
	// but maybe the start of one.
	kept, total := 0, 0
	for {
		n, err := f.Read(buf[kept:])
		seen := buf[:kept+n]
		if bytes.Contains(seen, conflictMarker) {
			return true, nil
		}
		if total += n; total > maxScanBytes {
			return false, fmt.Errorf("file is over the %d-byte scan limit", maxScanBytes)
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		kept = copy(buf, seen[max(0, len(seen)-len(conflictMarker)+1):])
	}
}

// Unresolved lists which of the given paths still carry conflict markers. It
// is the check on a resolution: an agent that stopped halfway leaves a file
// that looks edited and still has `<<<<<<<` in it, and committing that would
// put markers into the project's history. A conflicted file that never had
// markers is listed while nobody has written it: committing that would drop
// one side without a word.
//
// A path that is gone is resolved: deleting the file is a valid answer to a
// delete/modify conflict. A path that cannot be read at all is evidence of
// nothing, and reporting nothing would read as "resolved": a permissions
// problem on a half-edited file must fail the scan rather than authorize the
// commit. The paths inspected so far come back either way, with an error that
// tells the caller the resolution is unverified.
func (w *Worktree) Unresolved(ctx context.Context, paths []string) ([]string, error) {
	if w == nil || w.Dir == "" {
		return nil, errors.New("nil worktree")
	}
	buf := make([]byte, scanBuffer)
	var left []string
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return left, fmt.Errorf("conflict-marker scan stopped early: %w", err)
		}
		name := filepath.Join(w.Dir, p)
		if was := w.unmarked[p]; was != nil {
			if fi, err := os.Lstat(name); err == nil && os.SameFile(fi, was) && fi.ModTime().Equal(was.ModTime()) {
				left = append(left, p)
				continue
			}
		}
		found, err := scanFileForMarker(name, buf)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return left, fmt.Errorf("cannot read %s for conflict markers: %w", p, err)
		}
		if found {
			left = append(left, p)
		}
	}
	return left, nil
}

// ResetToBase restores the checkout to the commit it was cut from, undoing
// everything a failed attempt left behind: tracked files go back to base
// (staged or not), and untracked files the attempt created are removed.
//
// It is what makes a retried review converge: attempt N+1 must start from the
// same state attempt N did, or a review that half-applied its fixes before
// exiting nonzero would hand its successor a tree no rerun could reproduce,
// and one failed attempt would change what a later successful one commits.
//
// Like CommitAll, this is the runner writing, never the agent. Running it on
// an already-clean checkout is a no-op, so calling it before every retry is
// safe whatever the previous attempt actually did. Ignored files stay: only
// git-visible debris is the retry's problem.
func (w *Worktree) ResetToBase(ctx context.Context) error {
	if w == nil || w.repo == nil || w.Dir == "" {
		return nil
	}
	w.repo.wtMu.Lock()
	defer w.repo.wtMu.Unlock()
	return w.cleanAt(ctx, w.Branch, w.base)
}

// cleanAt puts the checkout on branch at commit, detached there for "", without
// uncommitted changes or untracked files. One that an agent deleted, or whose
// git directory it did, is cut again. Callers hold wtMu.
func (w *Worktree) cleanAt(ctx context.Context, branch, commit string) error {
	w.dirty = true
	err := w.subRepo().cleanHere(ctx, branch, commit)
	if err != nil {
		if !gone(w.Dir) && !gone(filepath.Join(w.gitDir, "HEAD")) {
			openDirs(w.Dir)
		} else if cutErr := w.cutAgain(ctx, commit); cutErr != nil {
			return errors.Join(err, cutErr)
		}
		err = w.subRepo().cleanHere(ctx, branch, commit)
	}
	w.dirty = err != nil
	return err
}

func gone(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

func (w *Worktree) cutAgain(ctx context.Context, commit string) error {
	if err := w.repo.ensureWorktreeRoot(); err != nil {
		return err
	}
	if _, err := w.repo.addWorktreeCheckout(ctx, w.Dir, "", commit); err != nil {
		return err
	}
	w.readLink()
	return nil
}

func (r *Repo) cleanHere(ctx context.Context, branch, commit string) error {
	if err := r.forceCheckout(ctx, branch, commit); err != nil {
		return err
	}
	if err := r.cleanUntracked(ctx, "", "-ffd"); err != nil {
		return err
	}
	// Neither looks into a submodule. An empty directory is what a new checkout
	// has for one.
	changed, err := r.changedSubmodules(ctx, "none")
	for _, path := range changed {
		dir := filepath.Join(r.Dir, path)
		err = errors.Join(err, removeTree(dir), os.Mkdir(dir, ownerOnly))
	}
	return err
}

// cleanUntracked removes every untracked file that no ignore rule covers, over
// the whole tree. Repositories in it go too with "-ffd", and stay with "-fd".
// index is that of runIndex.
func (r *Repo) cleanUntracked(ctx context.Context, index, how string) error {
	for {
		out, err := r.runIndex(ctx, index, gitNormal, "clean", how, "--", ":/")
		if err != nil {
			return fmt.Errorf("git clean: %w", err)
		}
		// What an ignore file of the review's own hid shows once that is gone.
		again := false
		for line := range outLines(out) {
			again = again || strings.HasPrefix(line, "Removing ") && strings.Contains(line, ".gitignore")
		}
		if !again {
			return nil
		}
	}
}

// forceCheckout puts branch at commit and checks it out, or detaches there for
// "", and drops every uncommitted change to a tracked file. `reset --hard`
// would move the branch HEAD is on, and an agent may have switched to one that
// is the user's.
func (r *Repo) forceCheckout(ctx context.Context, branch, commit string) error {
	args := []string{"checkout", "--quiet", "--force"}
	if branch == "" {
		args = append(args, "--detach")
	} else {
		args = append(args, "-B", branch)
	}
	if _, err := r.run(ctx, gitNormal, append(args, commit, "--")...); err != nil {
		return fmt.Errorf("git checkout: %w", err)
	}
	return nil
}

// Advance moves a persistent lane worktree to a new base, detaching from
// whatever branch the previous review used so it can be deleted by the
// caller. Uncommitted changes and untracked files from the previous review
// are cleaned up. After Advance the worktree is detached at newBase with
// Branch == ""; the next review calls StartBranch to begin its own work.
func (w *Worktree) Advance(ctx context.Context, newBase string) error {
	if w == nil || w.repo == nil || w.Dir == "" {
		return errors.New("nil worktree")
	}
	w.repo.wtMu.Lock()
	defer w.repo.wtMu.Unlock()
	if !commitIshUsable(newBase) {
		return errOptionRefused(newBase)
	}
	if err := w.cleanAt(ctx, "", newBase); err != nil {
		return err
	}
	w.Branch = ""
	w.base = newBase
	return nil
}

// Remove deletes the checkout. The branch is left alone: Merge decides
// whether it is still needed. It is idempotent: a second call on an
// already-removed checkout is a safe no-op.
func (w *Worktree) Remove(context.Context) error {
	if w == nil || w.repo == nil {
		return nil
	}
	w.repo.wtMu.Lock()
	defer w.repo.wtMu.Unlock()
	dir := w.Dir
	if dir == "" {
		return nil
	}
	// Cleared only once the directory is gone: on a failure the handle is
	// the caller's only record of where the checkout is, and a retry that
	// found Dir empty would report success over a directory still on disk.
	if err := w.repo.removeWorktreeDir(dir); err != nil {
		return err
	}
	w.Dir = ""
	w.sub = nil
	return nil
}

// DeleteBranch force-removes a review branch. It is only ever called once the
// review's content is in a commit, or for a branch that never left its base,
// so an unmerged branch is deleted rather than kept.
//
// It takes wtMu like every other worktree-bookkeeping command: deleting a
// branch walks the registered worktrees (a branch checked out anywhere has to
// survive), and reading that metadata while a checkout is being added or removed
// fails the way the wtMu comment on Repo describes.
//
// A branch that outlives its review is a leftover the operator has to find and
// delete by hand, so the error is returned rather than dropped: the wrapped
// message names the branch and carries git's own explanation. An empty branch
// name is a no-op, not a git invocation that always fails.
//
// A repeat of a delete that already landed succeeds: the branch is gone,
// which is the state the first call produced. Every call site runs under a
// retry or a re-read that can reach the delete twice (a lane advance after
// a failed review, a stack discard, a sweep retry), and reporting
// "not found" for work already done would read as a stranded branch when
// nothing is stranded. Only a failure to confirm the branch is gone keeps
// the error.
func (r *Repo) DeleteBranch(ctx context.Context, branch string) error {
	if branch == "" || r == nil || !Available() {
		return nil
	}
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	return r.deleteBranch(ctx, branch)
}

// deleteBranch is DeleteBranch for a caller that holds wtMu.
func (r *Repo) deleteBranch(ctx context.Context, branch string) error {
	// -D, not -d: a squashed branch is not "merged" as far as git is
	// concerned, though its content is in the commit that just landed.
	_, err := r.run(ctx, gitNormal, "branch", "-D", "--", branch)
	if err == nil {
		return nil
	}
	// Git says "branch <name> not found" of one that is gone. The ref has to
	// be missing too, so a delete refused for another reason reports.
	if strings.Contains(err.Error(), "not found") {
		if _, tipErr := r.Tip(ctx, "refs/heads/"+branch); tipErr != nil {
			return nil
		}
	}
	return fmt.Errorf("delete branch %s: %w", branch, err)
}

// DeleteMergedBranchesMatching deletes the branches matching pattern that
// HEAD already contains and keeps every other one, returning how many it
// deleted. It is the sweep for branches a killed process left: one still at
// the base it was cut from carries nothing, while one with a commit HEAD lacks
// is work, and `git branch -d` refuses exactly those. A squash-landed branch
// is not merged as far as git is concerned, so it is kept too.
//
// listBranchesMatching, which does the selecting, names the local branches
// the pattern selects, one per line. The `--` it passes is what keeps an
// option-shaped pattern from reaching git as an option, which is why a
// pattern like "--pattern*" lists nothing rather than changing what the
// sweep does.
//
// This reads the branch list with `branch --list` rather than sharing
// localRefNames' for-each-ref, because the two glob differently and the
// sweeps need this one's: a sweep pattern like "gauntlet/<run>-*" has to
// select "gauntlet/<run>-lane0-00/a-review", whose slash lies past the
// star, and for-each-ref's star stops at a slash, so that branch would
// survive every sweep the run makes of it. `branch --list` treats the
// pattern as a path glob and matches through the separator.
func (r *Repo) DeleteMergedBranchesMatching(ctx context.Context, pattern string) (int, error) {
	if r == nil || !Available() {
		return 0, nil
	}
	// A registration whose directory is gone still holds its branch.
	r.wtMu.Lock()
	pruneErr := r.forgetGone()
	r.wtMu.Unlock()
	names, err := r.listBranchesMatching(ctx, pattern)
	if err != nil {
		return 0, errors.Join(pruneErr, fmt.Errorf("list branches matching %s: %w", pattern, err))
	}
	if len(names) == 0 {
		return 0, pruneErr
	}
	r.wtMu.Lock()
	// The status is not an error to report: -d exits nonzero for every
	// branch it keeps, and keeping those is the point. The re-list below
	// is what says how many went.
	_, _ = r.run(ctx, gitNormal, append([]string{"branch", "-d", "--"}, names...)...)
	r.wtMu.Unlock()
	left, err := r.listBranchesMatching(ctx, pattern)
	if err != nil {
		return 0, errors.Join(pruneErr, fmt.Errorf("list branches matching %s: %w", pattern, err))
	}
	// Another process can have cut a matching branch between the two listings,
	// so the names are looked up rather than the lengths subtracted.
	deleted := 0
	for _, name := range names {
		if !slices.Contains(left, name) {
			deleted++
		}
	}
	return deleted, pruneErr
}

// listBranchesMatching is `branch --list` over the pattern. See
// DeleteMergedBranchesMatching for why this is not localRefNames.
func (r *Repo) listBranchesMatching(ctx context.Context, pattern string) ([]string, error) {
	out, err := r.run(ctx, gitQuick, "branch", "--list", "--no-column", "--format=%(refname:lstrip=2)", "--", pattern)
	if err != nil {
		return nil, err
	}
	return slices.Collect(outLines(out)), nil
}

// SweepWorktreeRoot removes the checkout directories an interrupted run left
// under the worktree root. CleanWorktreeRoot's os.Remove refuses a non-empty
// root, so a single SIGKILL, OOM, or power cut would otherwise pin every
// checkout that run left, each a full copy of the tree, for every run after it.
//
// The root is this package's own scratch, and the caller must hold the run lock
// on this directory: a second run in the same clone takes that lock before it
// cuts a checkout, so nothing under the root is in use here. Call it at
// startup only: later the lanes are live, and it would delete the checkouts in
// flight.
//
// What it could not remove is returned rather than dropped. Every entry here is
// a full copy of the reviewed tree, which may be private, and the sweep runs
// unattended at startup precisely when nothing is watching: a removal that
// failed on a permission bit or a busy mount left that copy behind, and the
// only place left to say so is the run that swept. Every failure is collected
// rather than the first, because one unreadable root is the common case and it
// would otherwise hide the entries behind it.
func (r *Repo) SweepWorktreeRoot(context.Context) error {
	if r == nil || !Available() {
		return nil
	}
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	// The same proof AddWorktree makes: a planted `.gauntlet` or `worktrees`
	// symlink would otherwise make ReadDir list, and the loop below delete,
	// whatever it points at.
	if err := r.ensureWorktreeRoot(); err != nil {
		return err
	}
	root := r.worktreeRootDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		// No root yet is not a failure: a run that cut no checkout has
		// nothing of ours to sweep. Anything else is a root that exists and
		// cannot be listed, so whatever it holds was never examined.
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("cannot read the worktree root %s: %w", root, err)
	}
	var errs []error
	for _, e := range entries {
		// IsDir is false for a symlink, whatever it points at, so a link
		// planted in the reviewed tree is left alone rather than followed.
		if !e.IsDir() {
			continue
		}
		if err := r.removeWorktreeDir(filepath.Join(root, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	// The root itself goes with its last entry. A root that survives because
	// an entry above did not go is already named by that entry, and the
	// parent is still wanted for everything else a run keeps there, so only
	// a root that is empty and still there is a failure of this sweep: it
	// holds nothing to preserve and something is stopping its removal.
	if err := r.CleanWorktreeRoot(); err != nil && len(errs) == 0 {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// CleanWorktreeRoot removes the per-review checkout directory when nothing is
// left in it, so a finished run leaves no trace in the reviewed tree.
// os.Remove on a non-empty directory fails, which is the intended guard, so
// that refusal is not an error: the root holding checkouts is the state the
// sweep at the next startup names. An empty root that still cannot be
// removed is returned, because nothing names it and a silently surviving
// empty root reads as a finished sweep.
func (r *Repo) CleanWorktreeRoot() error {
	if r == nil {
		return nil
	}
	root := r.worktreeRootDir()
	if err := os.Remove(root); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		if entries, lerr := os.ReadDir(root); lerr == nil && len(entries) == 0 {
			return fmt.Errorf("cannot remove the empty worktree root %s: %w", root, err)
		}
		return nil
	}
	// The parent went with the root only if it held nothing else; a parent
	// that still holds the run's state is supposed to be there.
	_ = os.Remove(filepath.Dir(root))
	return nil
}

// BranchSlug keeps a review name safe for a git ref.
//
// A git ref is UTF-8, not ASCII, so a letter or a digit in any script is kept,
// with '-' and '_', and everything else becomes a hyphen. An ASCII-only rule
// would give "日本語-review" and "тест-review" one lane branch, one worktree
// directory and one merge scratch directory.
//
// NFC first, for the same reason a subject is composed before it is cut: a
// macOS filesystem hands out the decomposed spelling of a name it created
// that way, and "café" as one code point and as "e" plus a combining accent
// are one review with two refs. ValidateBranchName and check-ref-format are
// left to refuse whatever survives that is still not a legal ref.
func BranchSlug(s string) string {
	slug := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '-'
	}, norm.NFC.String(s))
	return cmp.Or(strings.Trim(slug, "-"), "review")
}

// StackLoopPrefix is the deterministic head of every branch name one stack
// layer can publish under: the 1-based schedule position keeps merge order
// visible and sortable, and the review stem says which pass wrote it. It is
// computable before the review runs, which is what lets a repeated invocation
// find layers it already published whatever topic they ended up named after.
// Pass 1 keeps the historical review/<NN>-<review> form so a one-pass run
// and the first round of a multi-pass run recover the same branches. Later
// passes insert the loop number (review/<loop>-<NN>-<review>) so they cannot
// be mistaken for an earlier pass's layer.
func StackLoopPrefix(loop, index int, review string) string {
	// A counter outside the range the names are built for would put a sign in
	// one ("review/-5-...").
	pos := min(max(index, 0), math.MaxInt-1) + 1
	if loop < 2 {
		return fmt.Sprintf("review/%02d-%s", pos, BranchSlug(review))
	}
	return fmt.Sprintf("review/%02d-%02d-%s", loop, pos, BranchSlug(review))
}

// StackLoopProvisionalBranch names a layer before its commit exists, when
// there is no subject to take a topic from. The base-tip fragment keeps
// provisional branches of unrelated stacks (same repository, older base)
// from colliding on one name; the -wip- marker is what publication or a
// recovery pass renames away once the commit's subject is known.
func StackLoopProvisionalBranch(baseTip string, loop, index int, review string) string {
	// The first six characters of a commit id. Cutting anything else there can
	// split a letter, and git takes no invalid UTF-8 in a ref.
	tip := BranchSlug(baseTip)
	tip = strings.ToValidUTF8(tip[:min(6, len(tip))], "")
	return StackLoopPrefix(loop, index, review) + "-wip-" + tip
}

// StackLoopFinalBranch names a published layer after its commit subject, or
// "" when the subject yields no usable topic, in which case the layer keeps
// its provisional name.
func StackLoopFinalBranch(loop, index int, review, subject string) string {
	topic := TopicSlug(subject)
	if topic == "" {
		return ""
	}
	return StackLoopPrefix(loop, index, review) + "-" + topic
}

// topicSlugMax bounds the topic fragment of a branch name. The subject a
// stack branch is named from arrives already clipped to 72 runes by the
// runner; a ref longer than that stops being something a reviewer can read in
// a branch list.
const topicSlugMax = 40

// TopicSlug distills a commit subject into the short topic a stack branch
// name carries. The conventional-commit type and scope repeat what the
// review stem already says, so they are dropped; what remains is lowercased
// and reduced to hyphenated words, cut at a word boundary. The output is
// always a valid ref fragment: letters and digits in any script, plus single
// interior hyphens, carry none of the sequences check-ref-format refuses.
//
// Letters and digits rather than [a-z0-9], for the reason BranchSlug gives: a
// Japanese or Russian subject would yield no topic, and its layer would keep
// the provisional "wip" name.
//
// The second NFC is what makes the lowercase reproducible. Lowercasing the
// decomposed capital I a macOS history hands out ("I" plus a combining dot,
// the NFD of "İ") yields a lowercase i plus a combining dot that no
// composition takes back, so the same subject spelled composed and
// decomposed named two branches. Composing after the fold lands both on one.
func TopicSlug(subject string) string {
	if head, rest, ok := strings.Cut(subject, ":"); ok && isConventionalType(head) {
		subject = rest
	}
	var b strings.Builder
	pending := false // a hyphen is owed only between words
	for _, r := range norm.NFC.String(strings.ToLower(norm.NFC.String(subject))) {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
			// The budget is on the bytes of the ref fragment. A rune that
			// does not fit ends the topic.
			need := utf8.RuneLen(r)
			if pending {
				need++
			}
			if b.Len()+need > topicSlugMax {
				return b.String()
			}
			if pending {
				b.WriteByte('-')
				pending = false
			}
			b.WriteRune(r)
		default:
			if b.Len() > 0 {
				pending = true
			}
		}
	}
	return b.String()
}

// isConventionalType recognizes the "type" or "type(scope)!" head of a
// conventional-commit subject, so TopicSlug drops it rather than spending the
// topic's budget repeating what the branch prefix already says. The type may
// be in any script, like the topic.
func isConventionalType(head string) bool {
	// conventionalTypeMax bounds what may be read as a type. A longer prefix is
	// prose that happens to precede a colon, and dropping its first word would
	// cut the subject, not a type.
	const conventionalTypeMax = 30
	head = strings.TrimSpace(head)
	if head == "" || utf8.RuneCountInString(head) > conventionalTypeMax {
		return false
	}
	return !strings.ContainsFunc(head, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("()-_!", r)
	})
}

// RenameBranch moves the worktree's current branch to a new name, which is
// how a layer sheds its provisional name once its commit subject is known.
// The rename happens in the worktree so the checked-out HEAD follows it.
//
// A repeat of a rename that already landed succeeds and the handle follows the
// new name, the same way Repo.RenameBranch converges: from is gone and name is
// there, which is what the first call produced.
func (w *Worktree) RenameBranch(ctx context.Context, name string) error {
	if w == nil || w.repo == nil || w.Branch == "" || w.Dir == "" {
		return errors.New("no branch to rename")
	}
	if name == w.Branch {
		return nil
	}
	if err := w.repo.ValidateBranchName(ctx, name); err != nil {
		return err
	}
	w.repo.wtMu.Lock()
	defer w.repo.wtMu.Unlock()
	if w.repo.renamedAlready(ctx, w.Branch, name) {
		w.Branch = name
		return nil
	}
	sub := w.subRepo()
	// -m, never -M: a same-named branch holding real work is kept, and the
	// failure is reported, matching reclaimEmptyBranch's rule.
	if _, err := sub.run(ctx, gitNormal, "branch", "-m", "--", w.Branch, name); err != nil {
		return fmt.Errorf("git branch -m %s %s: %w", w.Branch, name, err)
	}
	w.Branch = name
	return nil
}

// CommonDir returns the shared metadata directory, including from a linked
// worktree. Agents committing there need this directory writable as well.
func (r *Repo) CommonDir(ctx context.Context) (string, error) {
	at, err := r.place()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(at.commonDir)
}
