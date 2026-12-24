// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
)

// subjectMax is the conventional 72-character cap for a subject, applied to
// the generated and the agent-supplied alike. An agent's SUBJECT: line is
// bounded separately at 100 runes by agent.ParseSubject, through
// cleanReportedLine (secret redaction, hidden-rune stripping, trim, then a
// grapheme-safe clip); the clip here is the second half, the one that keeps
// that 100-rune line from reaching history, a PR title, and a merge message.
const subjectMax = 72

// commitSubject is what the history will say about a review's change: what
// the agent called it, or a summary of the files it actually touched. Neither
// mentions this tool, a review, a run id, or a model: the commit is the
// project's, not the machinery's.
//
// The agent's line is model output, and a prompt asking for a subject is an
// instruction an agent can fail to follow, so nothing about it is taken on
// trust: a subject carrying attribution is dropped for the generated one, and
// the rest is held to the same 72 runes as a generated subject, because it
// becomes a PR title and a merge message as well as a history line.
func commitSubject(fromAgent string, ch gitx.Changes) string {
	if s := strings.TrimSpace(fromAgent); s != "" && !gitx.CreditsAI(s) {
		return clipSubject(s)
	}
	return subjectFromChanges(ch)
}

// treeChanges reads the status of the tree a review worked in. The error is
// returned rather than folded into an empty result: an empty status is what
// subjectFromChanges turns into a contentless "chore: update files", and that
// string becomes a history line, a merge message, and a PR title. A caller
// that cannot read git has to say so, not publish a subject describing
// nothing.
func treeChanges(ctx context.Context, repo *gitx.Repo, dir string) (gitx.Changes, error) {
	if repo != nil {
		return repo.SubRepo(dir).Status(ctx, nil)
	}
	return gitx.Open(dir).Status(ctx, nil)
}

// errWorkKept is a review whose work stays on a branch for a human to land.
var errWorkKept = errors.New("not landed")

var errMovedHead = errors.New("the agent committed or moved HEAD itself")

// commitReview records what a review left in its own checkout as one commit on
// the checkout's base, and returns the commit's subject. changed is false when
// the review left nothing.
//
// Only edits on top of the base are the review's for certain. Commits between
// the base and HEAD can be the agent's or those of a branch it switched to,
// merged, or reset to, so they never land: they and the edits go to a lane
// branch named from tag, wt's current one afterwards, with errWorkKept. Files git
// cannot commit stay in a directory the error names.
func (r *Runner) commitReview(ctx context.Context, wt *gitx.Worktree, res Result, tag string,
	loopNo, laneIdx int) (subject string, changed bool, err error) {

	keptName := gitx.LaneBranch(tag+"-kept", gitx.BranchSlug(res.Review))
	committed := false
	defer func() {
		if err == nil || committed {
			return
		}
		if dir, moveErr := wt.SetAside(keptName); moveErr != nil {
			err = fmt.Errorf("%w; what it left could not be kept: %w", err, moveErr)
		} else {
			err = fmt.Errorf("%w; what it left stays in %s until the next run that needs a checkout", err, dir)
		}
	}()
	tip, branch, err := r.worktreeHEAD(ctx, wt)
	if err != nil {
		return "", false, err
	}
	own, ownTip, base := wt.Branch, tip, wt.Base()
	if branch != own {
		// Unreadable is a branch the agent renamed or deleted.
		ownTip, _ = r.repo.Tip(ctx, "refs/heads/"+own)
	}
	keep := tip != base || ownTip != "" && ownTip != base
	if keep {
		if err := wt.KeepOn(ctx, keptName); err != nil {
			return "", false, fmt.Errorf("%w, up to %s, which is %w and could not be moved to another branch: %w",
				errMovedHead, tip, errWorkKept, err)
		}
	} else if branch != own {
		if err := wt.KeepOn(ctx, own); err != nil {
			return "", false, err
		}
	}
	changes, err := treeChanges(ctx, r.repo, wt.Dir)
	if err != nil {
		r.logReview(loopNo, laneIdx, res.Review, "Cannot read the status of the %s worktree, so the commit subject falls back to a generic one: %v",
			res.Review, err)
	}
	subject = commitSubject(res.Subject, changes)
	changed, err = wt.CommitAll(ctx, subject)
	committed = err == nil
	switch {
	case err != nil && changed:
		if !keep {
			err = errors.Join(err, wt.RenameBranch(ctx, keptName))
		}
		return "", false, fmt.Errorf("%w; what could be committed is %w but kept on branch %s, to land it once checked: %s",
			err, errWorkKept, wt.Branch, r.landingHint(wt.Branch, subject))
	case !keep:
		return subject, changed, err
	case err != nil:
		return "", false, fmt.Errorf("%w, which is %w but kept on branch %s without its uncommitted edits: %w",
			errMovedHead, errWorkKept, wt.Branch, err)
	}
	kept := wt.Branch
	switch ownTip {
	case "":
	case base, tip: // holds nothing the kept branch lacks
		err = r.repo.DeleteBranch(ctx, own)
	default:
		// Out of the names a later stacked run recovers and publishes.
		if err = r.repo.RenameBranch(ctx, own, kept+"-2"); err == nil {
			kept += " and " + kept + "-2"
		}
	}
	if err != nil {
		r.logReview(loopNo, laneIdx, res.Review, "Cannot clean up the %s branch: %v", res.Review, err)
	}
	return "", false, fmt.Errorf("%w, so its work is %w but kept on branch %s; to land it once checked: %s",
		errMovedHead, errWorkKept, kept, r.landingHint(wt.Branch, subject))
}

// worktreeHEAD reads the commit and the branch wt's HEAD is on, "" when it is
// detached. An agent is told to change neither.
func (r *Runner) worktreeHEAD(ctx context.Context, wt *gitx.Worktree) (tip, branch string, err error) {
	sub := r.repo.SubRepo(wt.Dir)
	if tip, err = sub.Tip(ctx, "HEAD"); err == nil {
		branch, err = sub.CurrentBranch(ctx)
	}
	if err != nil {
		return "", "", fmt.Errorf("cannot read the worktree's HEAD: %w", err)
	}
	return tip, branch, nil
}

func subjectFromChanges(ch gitx.Changes) string {
	files := slices.Concat(ch.Tracked, ch.Untracked)
	if len(files) == 0 {
		return "chore: update files"
	}
	// The order decides which file the subject names, so it is the order a
	// reader would read the list in, not the order the bytes come out in.
	// Sorting by byte value names "Zebra.go" ahead of "apple.go" and every
	// capitalized path ahead of every lowercase one, and that name is what
	// reaches the history, the PR title, and the merge message. fuzzy.Sort and
	// fuzzy.Comparator share the collation ordering in this tree (see their
	// docs for why); internal sorts that never reach a reader (stack branch
	// names, sandbox roots) still use byte order.
	//
	// The subject names at most the first two files, so the minimum moves to
	// the front rather than all N being sorted.
	compare := fuzzy.Comparator()
	for i := range files {
		if compare(files[i], files[0]) < 0 {
			files[0], files[i] = files[i], files[0]
		}
	}
	slash := make([]string, len(files))
	for i, f := range files {
		slash[i] = filepath.ToSlash(f)
	}
	typ := subjectType(slash)
	what := subjectWhat(slash, len(ch.Tracked) == 0)
	if scope := subjectScope(slash); scope != "" {
		return clipSubject(typ + "(" + scope + "): " + what)
	}
	return clipSubject(typ + ": " + what)
}

func subjectType(slashFiles []string) string {
	docs, tests, ci := 0, 0, 0
	for _, f := range slashFiles {
		// Classification reads the folded path. The tables it consults are
		// lowercase by convention, and the rest of this tree folds a path
		// before looking it up (internal/evidence/suggest.go records a lowercased
		// path and a lowercased extension). A tree holding "FOO_TEST.GO" or a
		// "Docs/" directory would otherwise be typed chore, and on a
		// case-insensitive volume (macOS by default) that is the same
		// directory git and the reviewer are looking at. Only the classification
		// folds: the name printed in the subject is the real spelling.
		slash := strings.ToLower(f)
		base := path.Base(slash)
		switch {
		case isTestPath(slash, base):
			tests++
		case isDocPath(slash, base):
			docs++
		case isCIPath(slash):
			ci++
		}
	}
	n := len(slashFiles)
	switch {
	case tests == n:
		return "test"
	case docs == n:
		return "docs"
	case ci == n:
		return "ci"
	default:
		return "chore"
	}
}

var testSuffixes = []string{"_test.go", "_test.py", "_test.rb", "_test.ts", "_test.js", ".test.ts", ".test.js", ".spec.ts", ".spec.js"}

func isTestPath(slash, base string) bool {
	if strings.Contains(slash, "/testdata/") || strings.HasPrefix(slash, "testdata/") {
		return true
	}
	for _, suf := range testSuffixes {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return strings.HasPrefix(base, "test_")
}

func isDocPath(slash, base string) bool {
	if strings.HasPrefix(slash, "docs/") || strings.HasPrefix(slash, "doc/") {
		return true
	}
	switch base { // lowercased by subjectType
	case "readme", "license", "copying":
		return true
	}
	return strings.HasSuffix(base, ".md")
}

func isCIPath(slash string) bool {
	return strings.HasPrefix(slash, ".github/") ||
		strings.HasPrefix(slash, ".gitlab-ci") ||
		strings.HasPrefix(slash, ".circleci/")
}

// boringScope reports a directory name that names a layout convention, not an
// area of the project. Using one as a conventional-commit scope would read
// as "the src package" rather than what changed. dir is folded to lowercase:
// "SRC" and "src" are one directory on a case-insensitive volume, and both
// name the convention.
func boringScope(dir string) bool {
	switch dir {
	case "src", "lib", "pkg", "internal", "app", "cmd", "testdata", "vendor",
		"scripts", "workflows", "github", "circleci":
		return true
	}
	return false
}

func subjectScope(slashFiles []string) string {
	var scope string
	for _, f := range slashFiles {
		dir := path.Base(path.Dir(f))
		if dir == "/" || strings.HasPrefix(dir, ".") || boringScope(strings.ToLower(dir)) {
			return ""
		}
		dir = commitToken(dir)
		if dir == "" {
			return ""
		}
		if scope == "" {
			scope = dir
			continue
		}
		if scope != dir {
			return ""
		}
	}
	return scope
}

func subjectWhat(slashFiles []string, allNew bool) string {
	verb := "update"
	if allNew {
		verb = "add"
	}
	switch len(slashFiles) {
	case 1:
		return verb + " " + displayName(slashFiles, 0)
	case 2:
		return verb + " " + displayName(slashFiles, 0) + " and " + displayName(slashFiles, 1)
	default:
		return verb + " " + displayName(slashFiles, 0) + " and " + strconv.Itoa(len(slashFiles)-1) + " other files"
	}
}

// displayName is the base name of slashFiles[i], or its whole path when another
// file shares that name.
func displayName(slashFiles []string, i int) string {
	name := commitToken(path.Base(slashFiles[i]))
	for j, f := range slashFiles {
		if j != i && commitToken(path.Base(f)) == name {
			name = commitToken(slashFiles[i])
			break
		}
	}
	return cmp.Or(name, "file")
}

func commitToken(s string) string {
	// Filenames arrive in whatever form the filesystem handed git (macOS
	// writes NFD); compose so the subject stores the same spelling discovery
	// and signal matching already use, and so a combining mark cannot sit on
	// the 72-rune cut by itself. Sanitize first so dropping a hidden control
	// character leaves the surrounding runes adjacent for composition.
	s = normalize.Sanitize(s)
	s = norm.NFC.String(s)
	return strings.TrimSpace(s)
}

// clipSubject is the one function every subject passes through, whatever its
// source: generated from the changed files, parsed out of agent output, or
// read back out of history during a recovery pass. Sanitizing here rather than
// at each call site means a source added later inherits the guarantee, and it
// is idempotent for the sources that already sanitized upstream.
//
// Identity goes with the controls: a subject becomes a commit message, a PR
// title, and a merge message, the copies that leave the machine. An agent
// subject that echoed the operator's home path or address, a generated
// subject naming a file like alice@myhost.go, or a title read back out of
// history during a recovery pass reaches GitHub here, so home shortening and
// address redaction happen at this one choke point, the same pass
// cleanReportedLine applies to the persisted notes (home first, so a path is
// shortened whole rather than leaving an account fragment).
func clipSubject(s string) string {
	s = norm.NFC.String(normalize.Sanitize(normalize.RedactEmails(normalize.RedactHome(s))))
	if utf8.RuneCountInString(s) <= subjectMax {
		return s
	}
	return strings.TrimSpace(normalize.Clip(s, subjectMax))
}
