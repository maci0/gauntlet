// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/maci0/gauntlet/internal/runx"
	"github.com/maci0/gauntlet/internal/safefile"
)

// trimLineEnd strips the line terminator git wrote, and nothing else. A
// refname is a byte string: check-ref-format forbids only ASCII space and
// control characters, so every byte from 0x80 up is legal in one, and
// strings.TrimSpace removes the whole unicode.IsSpace set over them. A branch
// named "release " would come back as "release", which is a different
// ref, and a sweep that deleted what it had read under that name would
// delete the wrong branch. Trim the terminator, not the name.
func trimLineEnd(line string) string {
	return strings.TrimRight(line, "\r\n")
}

// refNames reads a listing of refnames one per line, blanks dropped. Both
// listings that answer a name split them the same way here, so a name read
// one way cannot be listed the other.
func refNames(out []byte) []string {
	var names []string
	eachLine(out, func(line []byte) {
		if name := trimLineEnd(string(line)); name != "" {
			names = append(names, name)
		}
	})
	return names
}

// eachLine calls fn once per newline-terminated line of out, with the
// terminator stripped, without copying: callers that only inspect a line
// (renamedAlready, BranchUpstream) avoid one allocation per ref plus the
// slice the old refNames-then-split path built. fn must not retain line.
func eachLine(out []byte, fn func(line []byte)) {
	for len(out) > 0 {
		var line []byte
		if i := bytes.IndexByte(out, '\n'); i >= 0 {
			line, out = out[:i], out[i+1:]
		} else {
			line, out = out, nil
		}
		fn(bytes.TrimSuffix(line, []byte("\r")))
	}
}

// CurrentBranch returns the checked-out branch name. A detached HEAD is
// ("", nil): that is a state, not a failure. Any other git error is returned
// so callers do not treat a broken repository as detached, and a directory git
// does not manage is ErrNotRepository so a caller can tell that from a query
// that failed on a tree it does.
func (r *Repo) CurrentBranch(ctx context.Context) (string, error) {
	if branch, ok := r.headBranch(); ok && ctx.Err() == nil {
		return branch, nil
	}
	out, err := r.run(ctx, gitQuick, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		if exitsWith(err, 1) {
			return "", nil
		}
		return "", classifyNotRepo(err)
	}
	return strings.TrimPrefix(trimLineEnd(string(out)), "refs/heads/"), nil
}

// headBranch is CurrentBranch without a git process, which every review would
// otherwise wait for. It answers for a branch or a commit id written as git
// writes them, and leaves everything else to git: another ref, a branch that is
// itself a symbolic ref, and the placeholder of a repository that keeps its
// refs in reftable.
func (r *Repo) headBranch() (branch string, ok bool) {
	if r == nil || r.overlay().err != nil {
		return "", false
	}
	g := r.guard()
	g.Lock()
	at := g.at
	g.Unlock()
	if at.gitDir == "" {
		return "", false
	}
	head, err := readRef(filepath.Join(at.gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	branch, isBranch := strings.CutPrefix(head, "ref: refs/heads/")
	if !isBranch {
		return "", isObjectID(head)
	}
	if !plainBranch(branch) {
		return "", false
	}
	target, err := readRef(filepath.Join(at.commonDir, "refs", "heads", filepath.FromSlash(branch)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) || strings.HasPrefix(target, "ref:") {
		return "", false
	}
	return branch, true
}

// refFileMax is more than a file that holds one ref can need.
const refFileMax = 4096

// readRef reads the line a loose ref file holds. The file is the reviewed
// repository's, so a link, a pipe, and a large one are refused.
func readRef(path string) (string, error) {
	f, fi, err := safefile.OpenRead(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi.Size() > refFileMax {
		return "", fmt.Errorf("%s is too large for a ref", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, refFileMax))
	return strings.TrimSuffix(string(data), "\n"), err
}

func isObjectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// plainBranch reports whether git accepts name as a branch, by the rules of
// git check-ref-format. It may refuse one that git accepts.
func plainBranch(name string) bool {
	if name == "" || name == "@" || strings.ContainsAny(name, " ~^:?*[\\\x7f") ||
		strings.ContainsFunc(name, func(c rune) bool { return c < ' ' }) ||
		strings.Contains(name, "..") || strings.Contains(name, "@{") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// LaneBranchPrefix namespaces the branches a run's lane work runs on, and
// StackBranchPrefix the layers a stacked-PR run publishes. A reviewed
// repository can list and delete both as a set, and nothing else in the branch
// namespace is the tool's.
const (
	LaneBranchPrefix  = "gauntlet/"
	StackBranchPrefix = "review/"
)

// LaneBranch is the branch one review runs on inside a lane, from the tag that
// keeps concurrent runs apart and the review's own slug.
func LaneBranch(tag, slug string) string { return LaneBranchPrefix + tag + "/" + slug }

// jobsTargetPattern selects the parked --jobs-target landings JobsTargetRef
// holds. Derived from JobsTargetRef("x") rather than restated, so the
// listing and the writer cannot drift apart: a side ref the pattern missed
// would read as landed work that no backup carries.
var jobsTargetPattern = func() string {
	ref := JobsTargetRef("x")
	return strings.TrimSuffix(ref, "x") + "*"
}()

// Branches lists local branch names, excluding gauntlet's own review
// branches (a run's lane scratch space under gauntlet/ and stacked-PR layers
// under review/), since neither is ever a merge target. A listing that fails
// reports its failure: an empty list over a broken store reads as "no merge
// targets", which is the claim the launcher would then act on.
func (r *Repo) Branches(ctx context.Context) ([]string, error) {
	all, err := r.localRefNames(ctx, "refs/heads/")
	if err != nil {
		if r == nil || !Available() {
			return nil, nil
		}
		return nil, err
	}
	return slices.DeleteFunc(all, func(name string) bool {
		return strings.HasPrefix(name, LaneBranchPrefix) || strings.HasPrefix(name, StackBranchPrefix)
	}), nil
}

// localRefNames lists the short names of the local branches matching the given
// ref patterns, one name per line with blanks dropped. Every branch listing
// that reports names to a person reads the same command and splits it the same
// way, so the spelling of a ref pattern and the shape of a name are decided in
// one place: a second copy is where "the list the run deleted" and "the list
// the run reports" would start to disagree.
//
// A sweep is the exception and does not come here: `branch --list` globs a
// pattern through a slash where for-each-ref's star stops, so a pattern
// selecting "gauntlet/<run>-lane0-00/a-review" needs that command. See
// listBranchesMatching.
func (r *Repo) localRefNames(ctx context.Context, patterns ...string) ([]string, error) {
	out, err := r.run(ctx, gitQuick, append([]string{
		"for-each-ref", "--format=%(refname:short)",
	}, patterns...)...)
	if err != nil {
		return nil, classifyNotRepo(err)
	}
	return refNames(out), nil
}

// LaneBranches lists the local lane branches still on disk.
//
// A run deletes a lane branch once its review lands, and keeps it when the
// merge conflicted or failed, so what survives is the work no merge carried:
// the commits live in this repository and in the branch that names them, and
// the run journal records only the branch. Nothing else holds them, which is
// what makes them the one output a copy of the state tree does not.
//
// Stacked layers are not listed: a stacked run publishes each one as a pull
// request, so the remote holds those commits.
//
// A parked --jobs-target landing is listed too, under its full ref name:
// while the launch checkout still has the target branch checked out, landed
// reviews sit only on refs/gauntlet/jobs-target/<branch> (JobsTargetRef),
// so the branch pointer still names the pre-run tip and a bundle of
// refs/heads alone loses exactly the commits the landing carried. The
// journal records landed reviews against the target branch, never the side
// ref, so nothing else names it either.
func (r *Repo) LaneBranches(ctx context.Context) ([]string, error) {
	if r == nil || !Available() {
		return nil, nil
	}
	lanes, err := r.localRefNames(ctx, "refs/heads/"+LaneBranchPrefix)
	if err != nil {
		return nil, err
	}
	parked, err := r.localRefNames(ctx, jobsTargetPattern)
	if err != nil {
		return nil, err
	}
	// localRefNames prints short names, which drop the refs/gauntlet/
	// prefix; restore the full ref so doctor names the side ref itself
	// rather than a branch that reads as a lane under gauntlet/.
	prefix := strings.TrimSuffix(JobsTargetRef("x"), "x")
	for i, name := range parked {
		parked[i] = prefix + strings.TrimPrefix(name, strings.TrimPrefix(prefix, "refs/"))
	}
	return append(lanes, parked...), nil
}

// Tip returns the commit the given ref points at.
func (r *Repo) Tip(ctx context.Context, ref string) (string, error) {
	out, err := r.run(ctx, gitQuick, "rev-parse", "--verify", "--end-of-options", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// MergeResult says what happened when a review's branch met the main tree.
type MergeResult struct {
	Merged   bool
	Conflict bool
	Detail   string
}

// Merge lands a review branch on the current branch of the main tree as one
// commit. The branch is squashed rather than merged: a loop of forty reviews
// should leave forty commits in the project's history, not forty of them
// threaded through forty merge nodes.
//
// Callers must serialize merges: git allows one at a time per worktree, and a
// conflicting merge must be aborted before the next one starts.
//
// A branch that carries nothing new succeeds as a no-op rather than adding an
// empty commit: a rerun that reaches an already-landed review (a crash
// between merge and branch cleanup) leaves the tree exactly as the first pass
// did.
//
// On conflict nothing lands and the branch is kept, so the work can be
// inspected or merged by hand. Dropping it silently would lose a review's
// entire output.
//
// A merge failure that leaves nothing unmerged is reported as neither merged
// nor conflicted: a bad ref or a refused checkout cannot be edited past, and
// labeling it a conflict would send a resolver to fix what no edit fixes and
// count the review as MERGE CONFLICT instead of failed.
func (r *Repo) Merge(ctx context.Context, branch, message string) MergeResult {
	if r == nil || !Available() {
		return MergeResult{Detail: "git is not available"}
	}
	// The merge lands a review's lines in the tree Sample measures, so the
	// cached sample describes a tree that no longer exists. Dropping it here
	// rather than at the call sites: every path below, including the aborts
	// that put the tree back, leaves the previous sample describing something
	// else, and a caller that forgot Invalidate would attribute the merged
	// review's lines to whichever review sampled next.
	r.Invalidate()
	// The commit takes the whole index and the abort resets it, so nothing of
	// the user's may be in there. Git itself looks only once HEAD has moved past
	// the branch's base.
	held, err := r.staged(ctx)
	if err != nil {
		return MergeResult{Detail: err.Error()}
	}
	if held != "" {
		return MergeResult{Detail: "staged changes in the checkout are in the way, commit or unstage them: " + held}
	}
	out, err := r.run(ctx, gitSlow, "merge", "--ff", "--squash", "--no-verify", "--", branch)
	if err != nil {
		// The index tells a conflict from a merge git refused, and has to be
		// read before the abort. A refused one changed nothing: what the tree
		// holds then is the user's.
		paths, uErr := r.unmergedPaths(ctx)
		mr := classifyMergeFailure(out, err, paths, uErr)
		if mr.Conflict {
			mr = withAbort(mr, r.abortMerge(ctx))
		}
		return mr
	}
	if err = r.commitIndex(ctx, message, nil); err != nil {
		// Git fails over an empty commit too.
		if clean, readErr := r.nothingStaged(ctx); readErr == nil && clean {
			err = r.addsNothing(ctx, branch)
		}
	}
	if err != nil {
		// The squash applied cleanly, so this is not a conflict for anyone to
		// resolve.
		return withAbort(MergeResult{Detail: err.Error()}, r.abortMerge(ctx))
	}
	return MergeResult{Merged: true}
}

// commitIndex commits what is staged. The caller gives up a branch or a checkout
// once its work is committed, so the index has to bear out what the exit status
// says.
func (r *Repo) commitIndex(ctx context.Context, message string, env []string, config ...string) error {
	args := append(config, "commit", "--no-verify", "--quiet", "-m", message)
	if out, err := r.runEnv(ctx, nil, env, gitNormal, args...); err != nil {
		return withDetail(fmt.Errorf("git commit: %w", err), out)
	}
	clean, err := r.nothingStaged(ctx)
	if err == nil && !clean {
		err = errors.New("git commit succeeded without a commit")
	}
	return err
}

// addsNothing fails unless a merge of branch into HEAD would change nothing,
// which is what a squash with nothing staged claims. Git before 2.38 cannot
// tell, and is believed.
func (r *Repo) addsNothing(ctx context.Context, branch string) error {
	tree, err := r.Tip(ctx, "HEAD^{tree}")
	if err != nil {
		return err
	}
	out, err := r.run(ctx, gitSlow, "merge-tree", "--write-tree", "--no-messages", "HEAD", branch)
	if merged, _, _ := strings.Cut(string(out), "\n"); err == nil && merged != tree || exitsWith(err, 1) {
		return fmt.Errorf("git merge staged nothing of %s, which has changes to land", branch)
	}
	if exitsWith(err, 129) {
		return nil
	}
	return err
}

// headHolds fails unless HEAD's history has commit, which is what the merge that
// was to put it there claims.
func (r *Repo) headHolds(ctx context.Context, commit string) error {
	if _, err := r.run(ctx, gitQuick, "merge-base", "--is-ancestor", "--", commit, "HEAD"); err != nil {
		return fmt.Errorf("git merge succeeded without %s: %w", commit, err)
	}
	return nil
}

// abortMerge takes back what a squash that conflicted or could not be committed
// staged, so the next review does not inherit it. It takes back everything
// staged; edits that are not stay, and a file that holds both fails the reset.
// `merge --abort` runs the same one, but not after a squash.
func (r *Repo) abortMerge(ctx context.Context) error {
	if out, err := r.run(context.WithoutCancel(ctx), gitNormal, "reset", "--merge", "HEAD", "--"); err != nil {
		return withDetail(fmt.Errorf("cannot restore the tree after a failed merge: git reset --merge: %w", err), out)
	}
	return nil
}

func appendMergeDetail(detail, note string) string {
	return strings.TrimSpace(strings.TrimSuffix(detail, ".") + " (" + note + ")")
}

// withAbort appends a failed abortMerge to a merge result's detail, so a tree
// left holding the review's staged changes is named rather than reported as
// restored.
func withAbort(mr MergeResult, abortErr error) MergeResult {
	if abortErr != nil {
		mr.Detail = appendMergeDetail(mr.Detail, abortErr.Error())
	}
	return mr
}

// MergeInto merges branch into target, in a scratch checkout of target rather
// than in the tree the user is working in: gauntlet never switches the branch
// under someone's editor, and a run that merges is still a run they can watch.
//
// Like Merge, a repeat over an already-landed branch succeeds as a no-op, so
// the next loop's merge step cannot stack a second merge commit onto work
// that never changed.
//
// The target branch must exist locally. On conflict the merge is aborted and
// nothing moves, exactly as a review branch that will not merge is kept for a
// human.
func (r *Repo) MergeInto(ctx context.Context, target, branch, message string) (mr MergeResult) {
	if r == nil || !Available() {
		return MergeResult{Detail: "git is not available"}
	}
	// `worktree add <dir> <commit-ish>` takes no `--`, so target arrives as a
	// bare positional and a leading dash would be read as an option. Refuse
	// the shape before anything else, the same check --pr-base gets.
	if err := r.ValidateBranchName(ctx, target); err != nil {
		return MergeResult{Detail: fmt.Sprintf("cannot merge into %s: %v", target, err)}
	}
	if _, err := r.Tip(ctx, "refs/heads/"+target); err != nil {
		return MergeResult{Detail: fmt.Sprintf("no local branch %s to merge into: %v", target, err)}
	}
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	if err := r.ensureWorktreeRoot(); err != nil {
		return MergeResult{Detail: err.Error()}
	}

	dir := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot), "merge-"+BranchSlug(target))
	// Clearing a checkout a killed run left here; if it fails, the add below
	// reports it rather than this line.
	if err := r.prepareWorktreeDir(ctx, dir); err != nil {
		return MergeResult{Detail: err.Error()}
	}
	if _, err := r.run(ctx, gitSlow, "worktree", "add", "--quiet", dir, target); err != nil {
		// A target already checked out elsewhere is the common cause, and it
		// is the user's own checkout: say so rather than the raw git error.
		return MergeResult{Detail: errors.Join(
			fmt.Errorf("cannot check out %s to merge into: %w", target, err),
			r.abortWorktreeAdd(ctx, dir, "")).Error()}
	}
	// The scratch checkout is a full copy of the target, so a cleanup that
	// fails leaves a private tree behind in the reviewed repository. Saying so
	// is the caller's only chance: the merge itself landed, and a bare
	// "Merged" reads as nothing being left over.
	defer func() {
		cleanCtx := context.WithoutCancel(ctx)
		if err := r.removeWorktreeDir(cleanCtx, dir); err != nil {
			leftover := fmt.Sprintf("cannot remove the merge checkout %s: %v", dir, err)
			if mr.Merged {
				mr.Detail = strings.TrimSpace(mr.Detail + " (merged, but " + leftover + ")")
				return
			}
			mr.Detail = appendMergeDetail(mr.Detail, leftover)
		}
	}()

	sub := r.subRepo(dir)
	out, err := sub.run(ctx, gitSlow,
		"merge", "--no-ff", "--no-verify", "-m", message, "--", branch)
	if err == nil {
		if err := sub.headHolds(ctx, branch); err != nil {
			return MergeResult{Detail: err.Error()}
		}
		return MergeResult{Merged: true}
	}
	// Classify the same way Merge does, by what the index still holds, before
	// the abort throws that state away: runMergeStep reports a genuine
	// conflict differently from a merge git could not even start.
	paths, uErr := sub.unmergedPaths(ctx)
	mr = classifyMergeFailure(out, err, paths, uErr)
	// Abort only a merge git actually started: a failed merge that never
	// began has no MERGE_HEAD, and `merge --abort` on it exits 128 naming
	// the missing head, which would read as a cleanup failure where there
	// was nothing to clean. A started merge whose abort fails leaves the
	// scratch checkout mid-merge, so it is named the way abortMerge names
	// a failed restore.
	if _, tipErr := sub.Tip(context.WithoutCancel(ctx), "MERGE_HEAD"); tipErr == nil {
		if abortOut, abortErr := sub.run(context.WithoutCancel(ctx), gitNormal, "merge", "--abort"); abortErr != nil {
			abortFail := withDetail(fmt.Errorf("cannot abort the failed merge in the scratch checkout: git merge --abort: %w", abortErr), abortOut)
			mr.Detail = appendMergeDetail(mr.Detail, abortFail.Error())
		}
	}
	return mr
}

// unmergedPaths lists index entries git still has not resolved. -z keeps
// non-ASCII names as raw bytes, the same form Unresolved and the conflict
// prompt can open.
func (r *Repo) unmergedPaths(ctx context.Context) ([]string, error) {
	out, err := r.run(ctx, gitNormal, "diff", "--name-only", "-z", "--diff-filter=U")
	if err != nil {
		return nil, err
	}
	return splitNUL(out), nil
}

// classifyMergeFailure records whether the merge left unmerged paths and keeps a
// one-line explanation. Git exits 1 after a conflict, and otherwise over a merge
// of the user's that is still open, whose paths are not this one's.
func classifyMergeFailure(out []byte, cause error, paths []string, pathErr error) MergeResult {
	return MergeResult{
		Conflict: pathErr == nil && len(paths) > 0 && exitsWith(cause, 1),
		Detail:   mergeNarration(out, cause),
	}
}

// mergeNarration is the first CONFLICT line of a failed merge, which follows an
// "Auto-merging <path>" one, or else why git refused to start it, which it
// writes to stderr and so is in cause.
func mergeNarration(out []byte, cause error) string {
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "CONFLICT") {
			return line
		}
	}
	why, rest, _ := strings.Cut(cause.Error(), "\n")
	if strings.HasSuffix(why, ":") { // the files in the way follow, one a line
		path, _, _ := strings.Cut(rest, "\n")
		why += " " + strings.TrimSpace(path)
	}
	return runx.FirstLine(why)
}

// withDetail attaches git's first line of narration to cause. The cause stays
// wrapped so callers can still match on it; the narration goes beside it
// because git splits the two across streams, and it says why git stopped.
func withDetail(cause error, out []byte) error {
	if detail := runx.FirstLine(strings.TrimSpace(string(out))); detail != "" {
		return fmt.Errorf("%w: %s", cause, detail)
	}
	return cause
}

// Push sends the current branch to its upstream. It is used after a review
// lands, so a long run publishes as it goes instead of holding everything
// until the end, and a failure is reported rather than fatal: the work is
// committed either way, and the next push will carry it.
func (r *Repo) Push(ctx context.Context) error {
	if r == nil || !Available() {
		return errGitUnavailable
	}
	if out, err := r.run(ctx, gitPush, "push"); err != nil {
		return withDetail(fmt.Errorf("git push: %w", err), out)
	}
	return nil
}

// abortRebase clears whatever a failed rebase left behind, so subsequent git
// commands are not blocked by a mid-rebase state. Its failure is returned
// rather than dropped, as abortMerge does: a tree left mid-rebase blocks
// every later git command, and the caller is the only place left to say so.
// A pull that failed before any rebase started has nothing to abort and
// `rebase --abort` on it exits 128 naming the missing rebase, so the abort
// runs only while git still holds rebase state.
func (r *Repo) abortRebase(ctx context.Context) error {
	cleanCtx := context.WithoutCancel(ctx)
	at, err := r.place()
	if err != nil {
		return fmt.Errorf("cannot abort the failed rebase: %w", err)
	}
	inRebase := false
	for _, state := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(at.gitDir, state)); err == nil {
			inRebase = true
			break
		}
	}
	if !inRebase {
		return nil
	}
	if out, err := r.run(cleanCtx, gitNormal, "rebase", "--abort"); err != nil {
		return withDetail(fmt.Errorf("cannot abort the failed rebase: git rebase --abort: %w", err), out)
	}
	return nil
}

// PullRebase integrates the upstream into the current branch, replaying
// local work on top. A conflict is reported, never resolved: the caller
// decides what divergence means.
func (r *Repo) PullRebase(ctx context.Context) error {
	if r == nil || !Available() {
		return errGitUnavailable
	}
	// A rebase rewrites the working tree, so a sample taken before it
	// measures a tree this call replaces.
	r.Invalidate()
	if out, err := r.run(ctx, gitPush, "pull", "--rebase"); err != nil {
		return errors.Join(withDetail(fmt.Errorf("git pull --rebase: %w", err), out), r.abortRebase(ctx))
	}
	return nil
}

// FastForward moves the checked-out branch to tip, refusing anything that is
// not a fast-forward so no local commit can be dropped.
func (r *Repo) FastForward(ctx context.Context, tip string) error {
	if r == nil || !Available() {
		return errGitUnavailable
	}
	r.Invalidate()
	if out, err := r.run(ctx, gitSlow, "merge", "--ff-only", "--no-verify", "--", tip); err != nil {
		return withDetail(fmt.Errorf("git merge --ff-only: %w", err), out)
	}
	return r.headHolds(ctx, tip)
}

func hasControlOrForbidden(s, forbidden string) bool {
	return strings.ContainsFunc(s, func(c rune) bool { return c <= ' ' || c == 0x7f }) || strings.ContainsAny(s, forbidden)
}

// remoteNameUsable reports whether remote is a plain configured remote
// name. Git's <repository> position accepts a URL or a local path as well
// as a remote name, so a value shaped that way (ext::, file://, /path,
// host:path, -option) would fetch or push to an arbitrary source instead
// of the named remote. Every transport here takes only the name.
func remoteNameUsable(remote string) bool {
	return remote != "" && remote != "." &&
		!strings.HasPrefix(remote, "-") && !strings.Contains(remote, "..") && !strings.HasSuffix(remote, ".lock") &&
		!hasControlOrForbidden(remote, `/\: ~^*?[`)
}

func errRemoteName(remote string) error {
	return fmt.Errorf("invalid Git remote %q", remote)
}

func (r *Repo) pushChecked(ctx context.Context, remote, refspec string, validate func() error, flags ...string) error {
	if r == nil || !Available() {
		return errGitUnavailable
	}
	if !remoteNameUsable(remote) {
		return errRemoteName(remote)
	}
	if err := validate(); err != nil {
		return err
	}
	args := make([]string, 0, len(flags)+4)
	args = append(args, "push")
	args = append(args, flags...)
	args = append(args, "--", remote, refspec)
	if out, err := r.run(ctx, gitPush, args...); err != nil {
		return withDetail(err, out)
	}
	return nil
}

// PushBranch publishes one stack layer under the same local and remote name.
// It never force-pushes: a divergent remote branch is preserved and reported.
func (r *Repo) PushBranch(ctx context.Context, remote, branch string) error {
	return r.pushChecked(ctx, remote, "refs/heads/"+branch+":refs/heads/"+branch, func() error {
		return r.ValidateBranchName(ctx, branch)
	}, "--set-upstream", "--no-follow-tags")
}

// pushRefspecSideUsable reports whether ref may occupy one side of a push
// refspec (src:dst). A refspec is parsed on ':' and a leading '+' forces
// the update, so either character in a caller-supplied side lets that
// side name a second ref or turn a fast-forward-only publish into a
// forced one: source "HEAD:refs/heads/main" would publish HEAD to main
// whatever branch the caller named, and "+HEAD" would force it there.
// Only a plain ref or commit-ish (non-empty, no ':', no leading '+' or
// '-', no glob, no whitespace or control) may join one. The caller
// resolves it to a commit before pushing (Tip), so a revision expression
// such as "HEAD~1" still resolves, but it cannot smuggle a second refspec.
func pushRefspecSideUsable(ref string) bool {
	return ref != "" && !strings.HasPrefix(ref, "+") && !strings.HasPrefix(ref, "-") &&
		!hasControlOrForbidden(ref, `:*?[\`)
}

func errPushRefspecSide(ref string) error {
	return fmt.Errorf("invalid push ref %q", ref)
}

// CanPushBranch checks new-branch permission without changing the remote.
func (r *Repo) CanPushBranch(ctx context.Context, remote, source, branch string) error {
	return r.pushChecked(ctx, remote, source+":refs/heads/"+branch, func() error {
		if err := r.ValidateBranchName(ctx, branch); err != nil {
			return err
		}
		if !pushRefspecSideUsable(source) {
			return errPushRefspecSide(source)
		}
		return nil
	}, "--dry-run")
}

// remoteConfig reads one remote.<name>.<key> config value, trimmed.
func (r *Repo) remoteConfig(ctx context.Context, remote, key string) (string, error) {
	out, err := r.run(ctx, gitQuick, "config", "--get", "remote."+remote+"."+key)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// RemoteURL returns the remote's configured fetch URL, as written, before any
// url.<base>.insteadOf rewriting: the rewrite redirects transport, while what
// the user configured is what names the repository.
func (r *Repo) RemoteURL(ctx context.Context, remote string) (string, error) {
	if !remoteNameUsable(remote) {
		return "", errRemoteName(remote)
	}
	u, err := r.remoteConfig(ctx, remote, "url")
	if err != nil {
		if exitsWith(err, 1) {
			return "", fmt.Errorf("no Git remote %s", remote)
		}
		return "", fmt.Errorf("git remote %s: %w", remote, err)
	}
	return u, nil
}

// RemotePushURL returns where `git push` sends this remote's branches: the
// configured push URL when one exists, the fetch URL otherwise. Raw like
// RemoteURL, for the same reason.
func (r *Repo) RemotePushURL(ctx context.Context, remote string) (string, error) {
	if !remoteNameUsable(remote) {
		return "", errRemoteName(remote)
	}
	u, err := r.remoteConfig(ctx, remote, "pushurl")
	if err == nil {
		return u, nil
	}
	// Exit 1 is "no such key": fall back to the fetch URL. Any other failure
	// (timeout, not a repository) must not be papered over with a different URL.
	if !exitsWith(err, 1) {
		return "", fmt.Errorf("git remote %s push URL: %w", remote, err)
	}
	return r.RemoteURL(ctx, remote)
}

// HasCommit reports whether the object store already holds sha as a commit.
// A hot-reload successor uses it to keep a pinned stack base that its
// predecessor fetched, instead of fetching a tip that may have moved.
//
// Missing is a normal answer (false, nil). A git failure is returned, not
// reported as missing: treating a locked or broken store as "not there"
// would make a resumed stacked run fetch a new base and split the stack.
func (r *Repo) HasCommit(ctx context.Context, sha string) (bool, error) {
	if !isHex(sha) {
		return false, nil // never a revision expression or an option
	}
	// rev-parse --verify --quiet: exit 0 if the commit exists, 1 if it does
	// not, anything else if git itself failed. cat-file -e exits 128 for a
	// missing object, the same status as "not a repository", so it cannot
	// tell those apart.
	_, err := r.run(ctx, gitQuick, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	if err == nil {
		return true, nil
	}
	if exitsWith(err, 1) {
		return false, nil
	}
	return false, err
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// resolveReadTarget validates remote as a plain remote name and returns
// either remote itself or its configured push URL when fromPush is true.
func (r *Repo) resolveReadTarget(ctx context.Context, remote string, fromPush bool) (string, error) {
	if !remoteNameUsable(remote) {
		return "", errRemoteName(remote)
	}
	if !fromPush {
		return remote, nil
	}
	u, err := r.RemotePushURL(ctx, remote)
	if err != nil {
		return "", err
	}
	if u == "" || strings.HasPrefix(u, "-") || strings.HasPrefix(strings.ToLower(u), "ext::") {
		return "", errRemoteName(u)
	}
	return u, nil
}

// RemoteBranchTip reports a remote branch's object id without updating local
// refs. Missing is a normal answer used by stack resumption.
func (r *Repo) RemoteBranchTip(ctx context.Context, remote, branch string) (tip string, found bool, err error) {
	if err := r.ValidateBranchName(ctx, branch); err != nil {
		return "", false, err
	}
	target, err := r.resolveReadTarget(ctx, remote, false)
	if err != nil {
		return "", false, err
	}
	out, runErr := r.run(ctx, gitPush, "ls-remote", "--heads", "--", target, "refs/heads/"+branch)
	if runErr != nil {
		return "", false, runErr
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return "", false, nil
	}
	return fields[0], true, nil
}

// LocalBranchesWithPrefix lists local branches that are the prefix itself or
// extend it past a hyphen: the shape every name a stack layer can publish
// under takes, provisional or topic-final. A layer's branch name depends on a
// commit subject that does not exist yet at recovery time, so recovery
// matches this deterministic prefix and verifies candidates by commit graph.
func (r *Repo) LocalBranchesWithPrefix(ctx context.Context, prefix string) ([]string, error) {
	return r.localRefNames(ctx, "refs/heads/"+prefix, "refs/heads/"+prefix+"-*")
}

// RemoteBranchesWithPrefix is LocalBranchesWithPrefix against the remote,
// read via ls-remote so no local ref moves. It returns branch name to tip.
//
// The line is cut on the tab separating the object id from the ref rather
// than split into fields. A refname may hold U+00A0 or any of the other
// spaces strings.Fields splits on, and a branch named "release "
// would then read as two fields, fail the arity check, and be
// dropped from a recovery pass that could not see the layer it had published.
func (r *Repo) RemoteBranchesWithPrefix(ctx context.Context, remote, prefix string) (map[string]string, error) {
	return r.remoteBranchesWithPrefix(ctx, remote, prefix, false)
}

// RemotePushBranchesWithPrefix is RemoteBranchesWithPrefix against remote's
// push URL, for fork workflows where fetch and push point at different
// repositories.
func (r *Repo) RemotePushBranchesWithPrefix(ctx context.Context, remote, prefix string) (map[string]string, error) {
	return r.remoteBranchesWithPrefix(ctx, remote, prefix, true)
}

func (r *Repo) remoteBranchesWithPrefix(ctx context.Context, remote, prefix string, fromPush bool) (map[string]string, error) {
	target, err := r.resolveReadTarget(ctx, remote, fromPush)
	if err != nil {
		return nil, err
	}
	out, err := r.run(ctx, gitPush, "ls-remote", "--heads", "--", target,
		"refs/heads/"+prefix, "refs/heads/"+prefix+"-*")
	if err != nil {
		return nil, err
	}
	tips := make(map[string]string)
	eachLine(out, func(line []byte) {
		oid, ref, ok := strings.Cut(trimLineEnd(string(line)), "\t")
		if !ok {
			return
		}
		if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			tips[name] = oid
		}
	})
	return tips, nil
}

// RenameBranch moves a local branch, which is how recovery finishes the
// provisional-to-final rename a killed run left undone. Like
// Worktree.RenameBranch it refuses to overwrite: -m keeps a same-named branch
// holding real work and reports the failure. It takes wtMu like DeleteBranch:
// a rename walks the registered worktrees to follow a checked-out branch.
//
// A repeat of a rename that already landed succeeds: `from` is gone and `to`
// is there, which is the state the first call produced, so the recovery that
// finishes a killed run's rename converges whether it runs once or twice. Only
// a missing `to` keeps the failure, since that is the rename not having
// happened.
func (r *Repo) RenameBranch(ctx context.Context, from, to string) error {
	if r == nil || !Available() {
		return errGitUnavailable
	}
	if from == to {
		return nil
	}
	if err := r.ValidateBranchName(ctx, to); err != nil {
		return err
	}
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	if r.renamedAlready(ctx, from, to) {
		return nil
	}
	if _, err := r.run(ctx, gitNormal, "branch", "-m", "--", from, to); err != nil {
		return fmt.Errorf("git branch -m %s %s: %w", from, to, err)
	}
	return nil
}

// renamedAlready reports whether from is gone and to exists, which is what a
// rename of from to to leaves behind. The caller holds wtMu.
func (r *Repo) renamedAlready(ctx context.Context, from, to string) bool {
	// One for-each-ref for both names: two rev-parse processes for a check
	// whose answer is two booleans. The tab separates the fields because a
	// refname may hold any other space (see RemoteBranchesWithPrefix).
	out, err := r.run(ctx, gitQuick, "for-each-ref", "--format=%(refname)%09%(objectname)",
		"--", "refs/heads/"+from, "refs/heads/"+to)
	if err != nil {
		return false // let the rename below report the failure
	}
	var fromSeen, toSeen bool
	fromRef, toRef := "refs/heads/"+from, "refs/heads/"+to
	eachLine(out, func(line []byte) {
		ref, _, _ := bytes.Cut(line, []byte("\t"))
		switch string(ref) {
		case fromRef:
			fromSeen = true
		case toRef:
			toSeen = true
		}
	})
	return !fromSeen && toSeen
}

// FetchRemoteBranchTip downloads the selected remote branch and returns the
// fetched commit without moving any local branch or checkout. FETCH_HEAD is
// a repo-wide side file: a concurrent fetch parks its tip there, so two
// fetch-then-read sequences can return each other's branch. wtMu serializes
// the pair and the read, which is why this must stay a method on Repo. The
// lock is held for one fetch round-trip; every other wtMu holder is
// bookkeeping measured in milliseconds.
func (r *Repo) FetchRemoteBranchTip(ctx context.Context, remote, branch string) (string, error) {
	if !remoteNameUsable(remote) {
		return "", errRemoteName(remote)
	}
	if err := r.ValidateBranchName(ctx, branch); err != nil {
		return "", err
	}
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	if _, err := r.run(ctx, gitPush, "fetch", "--quiet", "--no-tags", "--", remote,
		"refs/heads/"+branch); err != nil {
		return "", err
	}
	tip, err := r.Tip(ctx, "FETCH_HEAD")
	if err != nil {
		return "", fmt.Errorf("fetch returned no branch tip: %w", err)
	}
	if tip == "" {
		return "", errors.New("fetch returned no branch tip")
	}
	return tip, nil
}

// FetchBranch restores a stack branch into local refs for a resumed run.
func (r *Repo) FetchBranch(ctx context.Context, remote, branch string) error {
	return r.fetchBranch(ctx, remote, branch, false)
}

// FetchPushBranch is FetchBranch against remote's push URL, for fork workflows
// where fetch and push point at different repositories.
func (r *Repo) FetchPushBranch(ctx context.Context, remote, branch string) error {
	return r.fetchBranch(ctx, remote, branch, true)
}

func (r *Repo) fetchBranch(ctx context.Context, remote, branch string, fromPush bool) error {
	if err := r.ValidateBranchName(ctx, branch); err != nil {
		return err
	}
	target, err := r.resolveReadTarget(ctx, remote, fromPush)
	if err != nil {
		return err
	}
	if _, err := r.run(ctx, gitPush, "fetch", "--quiet", "--", target,
		"refs/heads/"+branch+":refs/heads/"+branch); err != nil {
		return fmt.Errorf("fetch branch %s: %w", branch, err)
	}
	return nil
}

// ValidateBranchName rejects revision expressions and option-shaped input
// before a user-supplied base is joined into refs/heads or a refspec. A
// leading dash is refused before git sees it: check-ref-format parses a
// dash-leading argument as its own option, so such a name would be judged
// by the option parser rather than the refname rules.
func (r *Repo) ValidateBranchName(ctx context.Context, branch string) error {
	if strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	if _, err := r.run(ctx, gitQuick, "check-ref-format", "--branch", branch); err != nil {
		if exitsWith(err, 1) {
			return fmt.Errorf("invalid branch name %q", branch)
		}
		return fmt.Errorf("invalid branch name %q: %w", branch, err)
	}
	return nil
}

// CommitSubject returns the subject at ref, for completing publication after
// a previous process committed or pushed but stopped before creating its PR.
func (r *Repo) CommitSubject(ctx context.Context, ref string) (string, error) {
	out, err := r.run(ctx, gitQuick, "log", "-1", "--format=%s", "--end-of-options", ref, "--")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ParentTip returns a commit's first parent. Stack layers are deliberately one
// commit each, so this proves a recovered branch is based on the expected
// preceding layer rather than merely sharing some older ancestor.
func (r *Repo) ParentTip(ctx context.Context, ref string) (string, error) {
	out, err := r.run(ctx, gitQuick, "rev-parse", "--verify", "--end-of-options", ref+"^")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// JobsTargetRef holds commits for a pinned branch while the launch checkout
// still has that branch checked out. Updating refs/heads/<branch> then would
// move that checkout's HEAD.
func JobsTargetRef(branch string) string {
	return "refs/gauntlet/jobs-target/" + branch
}

// MergePinned squashes a review in a detached checkout. The commits land on
// JobsTargetRef. refs/heads/<branch> moves only when this checkout is not on
// it and the branch is still an ancestor of the landed tip.
func (r *Repo) MergePinned(ctx context.Context, branch, reviewBranch, message string) (mr MergeResult) {
	// Two landings into one target cut the same fixed "landing" checkout and
	// CAS the same side ref from the same base: the second prepareWorktreeDir
	// destroys the first's checkout mid-merge, and the loser advances the ref
	// onto a squash that never included the winner's commit. wtMu does not
	// cover this: addDetachedWorktree takes and releases it in one call.
	// Hold pinnedMu for the whole landing; the merge inside is the only
	// slow step and landings were already serialized by the merge lock.
	pinnedMu.Lock()
	defer pinnedMu.Unlock()
	base, err := r.Tip(ctx, JobsTargetRef(branch))
	baseRef := JobsTargetRef(branch)
	if err != nil {
		baseRef = "refs/heads/" + branch
		base, err = r.Tip(ctx, baseRef)
	}
	if err != nil {
		return MergeResult{Detail: err.Error()}
	}
	wt, err := r.addDetachedWorktree(ctx, "landing", base)
	if err != nil {
		return MergeResult{Detail: err.Error()}
	}
	defer func() {
		if err := wt.Remove(context.WithoutCancel(ctx)); err != nil {
			mr.Detail = strings.TrimSpace(mr.Detail + fmt.Sprintf(" cannot remove landing checkout: %v", err))
		}
	}()
	if mr = wt.sub.Merge(ctx, "refs/heads/"+reviewBranch, message); !mr.Merged {
		return mr
	}
	tip, err := wt.sub.Tip(ctx, "HEAD")
	if err != nil {
		return MergeResult{Detail: err.Error()}
	}
	if err := r.advanceJobsTarget(ctx, branch, baseRef, base, tip); err != nil {
		return MergeResult{Detail: err.Error()}
	}
	if err := r.attachJobsTarget(ctx, branch, tip, base); err != nil && mr.Detail == "" {
		mr.Detail = err.Error()
	}
	return mr
}

func (r *Repo) updateRef(ctx context.Context, action, ref string, args ...string) error {
	if out, err := r.run(ctx, gitNormal, append([]string{"update-ref", "--no-deref"}, args...)...); err != nil {
		return withDetail(fmt.Errorf("%s %s: %w", action, ref, err), out)
	}
	return nil
}

// advanceJobsTarget records tip on the side ref. The expected old value is
// the squash base when that ref already existed, and the all-zero id when
// this commit creates it.
func (r *Repo) advanceJobsTarget(ctx context.Context, branch, baseRef, base, tip string) error {
	ref := JobsTargetRef(branch)
	old := ""
	if baseRef == ref {
		old = base
	}
	return r.updateRef(ctx, "cannot record", ref, ref, tip, old)
}

// AttachJobsTarget points the local branch at the parked tip once this
// checkout is no longer on it, then drops the side ref. A checkout that is
// still on the branch is left untouched.
//
// The side-ref read, the branch advance, and the side-ref delete run
// under pinnedMu, the same lock MergePinned holds for a whole landing:
// without it, a landing that records a newer tip between this read and
// the delete would have its tip deleted here as if it were the one
// attached (update-ref -d ... tip only refuses when the ref moved past
// the value read, so the delete itself is refused and the error is
// reported, but the branch has already been advanced to the older tip
// and the newer parked tip is left stranded until the next attach).
func (r *Repo) AttachJobsTarget(ctx context.Context, branch string) error {
	pinnedMu.Lock()
	defer pinnedMu.Unlock()
	tip, err := r.Tip(ctx, JobsTargetRef(branch))
	if err != nil {
		return nil
	}
	return r.attachJobsTarget(ctx, branch, tip, "")
}

// attachJobsTarget is AttachJobsTarget with the parked tip already known.
// knownBase, when non-empty, is the base the tip was built on: the branch
// can still move to it by other means, so the fast-forward is checked
// against that value in the compare-and-swap rather than a fresh Tip plus
// a merge-base walk. A missing base falls back to that walk.
func (r *Repo) attachJobsTarget(ctx context.Context, branch, tip, knownBase string) error {
	cur, err := r.CurrentBranch(ctx)
	if err != nil {
		return err
	}
	if cur == branch {
		return nil
	}
	ref := "refs/heads/" + branch
	var ffErr error
	if knownBase != "" {
		ffErr = r.advanceRefFrom(ctx, ref, tip, knownBase)
	}
	if knownBase == "" || errors.Is(ffErr, errRefMoved) {
		// The branch moved after the landing checkout was cut;
		// fall back to the ancestor check rather than failing.
		ffErr = r.fastForwardRef(ctx, ref, tip)
	}
	if ffErr != nil {
		return ffErr
	}
	sideRef := JobsTargetRef(branch)
	return r.updateRef(context.WithoutCancel(ctx), "cannot clear", sideRef, "-d", sideRef, tip)
}

var errRefMoved = errors.New("ref moved")

// advanceRefFrom moves ref to tip when ref still points at old, failing
// with errRefMoved when it does not.
func (r *Repo) advanceRefFrom(ctx context.Context, ref, tip, old string) error {
	if old == tip {
		return nil
	}
	if out, err := r.run(ctx, gitNormal, "update-ref", "--no-deref", ref, tip, old); err != nil {
		// update-ref with an old value fails the same way for a moved ref
		// and for any other error; distinguish by re-reading the ref.
		cur, terr := r.Tip(ctx, ref)
		if terr == nil && cur != old {
			return errRefMoved
		}
		return withDetail(fmt.Errorf("cannot advance %s: %w", ref, err), out)
	}
	return nil
}

// fastForwardRef moves ref to tip when ref's current tip is an ancestor of
// tip. The compare-and-swap refuses a ref that moved after the check.
func (r *Repo) fastForwardRef(ctx context.Context, ref, tip string) error {
	old, err := r.Tip(ctx, ref)
	if err != nil {
		return err
	}
	if old == tip {
		return nil
	}
	if _, err := r.run(ctx, gitQuick, "merge-base", "--is-ancestor", "--", old, tip); err != nil {
		return fmt.Errorf("%s has commits the landing does not contain", ref)
	}
	return r.updateRef(ctx, "cannot advance", ref, ref, tip, old)
}

// BranchUpstream returns the remote name and its full destination ref.
func (r *Repo) BranchUpstream(ctx context.Context, branch string) (remote, ref string, err error) {
	target := "refs/heads/" + branch
	out, err := r.run(ctx, gitQuick, "for-each-ref",
		"--format=%(refname)%09%(upstream:remotename)%09%(upstream:remoteref)", "--", target)
	if err != nil {
		return "", "", err
	}
	var remoteName, upstreamRef string
	eachLine(out, func(line []byte) {
		if remoteName != "" {
			return
		}
		f0, rest, ok0 := bytes.Cut(line, []byte("\t"))
		f1, f2, ok1 := bytes.Cut(rest, []byte("\t"))
		if !ok0 || !ok1 || string(f0) != target || bytes.IndexByte(f2, '\t') >= 0 ||
			len(f1) == 0 || string(f1) == "." || !bytes.HasPrefix(f2, []byte("refs/heads/")) {
			return
		}
		remoteName, upstreamRef = string(f1), string(f2)
	})
	if remoteName != "" {
		return remoteName, upstreamRef, nil
	}
	return "", "", fmt.Errorf("branch %q needs an upstream branch on a remote", branch)
}

// PushRef publishes one explicit ref without force or upstream changes.
// Both sides are shape-checked before they join a refspec: a ':' or a
// leading '+' in either would let that side name a second ref or force
// the update past the fast-forward check this publish relies on, and a
// leading '-' would read as an option to git despite the '--' separator
// when the joined refspec is parsed. The target must also be a fully
// qualified ref: a bare name would publish to the caller's default
// refspec mapping instead of the one ref this call names.
func (r *Repo) PushRef(ctx context.Context, remote, source, target string) error {
	return r.pushChecked(ctx, remote, source+":"+target, func() error {
		if !pushRefspecSideUsable(source) {
			return errPushRefspecSide(source)
		}
		if !pushRefspecSideUsable(target) || !strings.HasPrefix(target, "refs/") {
			return errPushRefspecSide(target)
		}
		if _, err := r.run(ctx, gitQuick, "check-ref-format", target); err != nil {
			if exitsWith(err, 1) {
				return errPushRefspecSide(target)
			}
			return fmt.Errorf("invalid push ref %q: %w", target, err)
		}
		return nil
	}, "--no-follow-tags", "--recurse-submodules=no")
}

// pinnedMu serializes MergePinned landings and AttachJobsTarget: the
// wtMu guard in worktree.go is taken and released inside
// addDetachedWorktree and Remove, so it cannot span the fixed "landing"
// checkout, the squash, and the side-ref CAS as one unit. A package
// mutex here spans it instead, at the cost of also serializing landings
// into different targets on different Repo handles; landings were
// already serialized by the caller's merge lock, and the checkout is a
// single fixed path per repository, so narrower would buy nothing
// observable. Holding it in AttachJobsTarget too keeps that read,
// advance, and delete from interleaving with a landing's record.
var pinnedMu sync.Mutex
