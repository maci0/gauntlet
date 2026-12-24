// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/runx"
)

// waitGrace is how long Run may outlive its process before the output pipes
// are closed out from under whoever still holds them. A grandchild git spawned
// (a merge driver, a signing program, a credential helper) inherits those
// pipes, and without this bound one lingering child parks Run, and with it
// r.mu (Sample) and wtMu (the worktree calls), forever past the deadline. It
// is runx.WaitGrace, the bound every git child gets, since one lingering
// helper is the same failure whichever command spawned it; a var only so
// tests can shrink it. Lanes run concurrent git calls that read it, so tests
// write it through setWaitGrace: a plain write racing a lane's read is a data
// race. Same guard as retryDelays in internal/runner.
var waitGrace atomic.Int64

func init() {
	waitGrace.Store(int64(runx.WaitGrace))
	gitOutputMax.Store(32 << 20)
}

func getWaitGrace() time.Duration { return time.Duration(waitGrace.Load()) }

func setWaitGrace(d time.Duration) { waitGrace.Store(int64(d)) }

// How long one git command may take, by what it has to do. A query answers
// from the index or a ref; a normal command writes one; a slow one walks the
// tree (a worktree add, a merge); a push waits on a network nobody here
// controls. Every call names one of these rather than carrying a number.
const (
	gitQuick  = 10 * time.Second
	gitNormal = 60 * time.Second
	gitSlow   = 120 * time.Second
	gitPush   = 300 * time.Second
)

func (r *Repo) run(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	return r.runIn(ctx, nil, timeout, args...)
}

// errOptionRefused names a commit-ish that would land in an option
// position. Commands with no `--` separator (worktree add, switch -c)
// read a leading dash as a flag: `--force` would silently check out HEAD
// instead of the requested base, so the shape is refused before git runs.
func errOptionRefused(ref string) error {
	return fmt.Errorf("invalid ref %q: option-shaped refs are refused", ref)
}

// commitIshUsable reports whether ref may occupy a commit-ish position with
// no `--` separator: non-empty and not option-shaped.
func commitIshUsable(ref string) bool {
	return ref != "" && !strings.HasPrefix(ref, "-")
}

// runIn executes one git command with the repository's own configuration
// disarmed. stdin, when non-nil, is wired to the command's standard input
// (check-ignore reads its path list that way); nil keeps git's stdin closed.
func (r *Repo) runIn(ctx context.Context, stdin io.Reader, timeout time.Duration, args ...string) ([]byte, error) {
	return r.runEnv(ctx, stdin, nil, timeout, args...)
}

// runEnv is runIn with extra environment entries.
func (r *Repo) runEnv(ctx context.Context, stdin io.Reader, env []string, timeout time.Duration, args ...string) ([]byte, error) {
	o := r.overlay()
	if o.err != nil {
		return nil, o.err
	}
	return r.execGitEnv(ctx, stdin, nil, slices.Concat(o.env, env), timeout, o.argv(args)...)
}

func (r *Repo) execGit(ctx context.Context, stdin io.Reader, timeout time.Duration, args ...string) ([]byte, error) {
	return r.execGitEnv(ctx, stdin, nil, nil, timeout, args...)
}

// commitCreatingVerb reports whether verb mints a commit object whose hash
// covers the author and committer dates git stamps from its own wall
// clock: commit (CommitAll, CommitMerge, the squash land in Merge,
// StripAITrailers' amend), merge (MergeInto, the lanes' MergeIn), and
// pull --rebase, which replays local commits onto the fetched tip and
// restamps each one. A plain ff-only merge mints nothing, but pinning its
// dates changes no output, so the verbs are named rather than the outcomes.
func commitCreatingVerb(args []string) bool {
	// The overlay puts -c pairs before the verb.
	for len(args) > 1 && args[0] == "-c" {
		args = args[2:]
	}
	return len(args) > 0 && slices.Contains([]string{"commit", "merge", "pull", "rebase", "cherry-pick"}, args[0])
}

// commitDateEnv pins GIT_AUTHOR_DATE and GIT_COMMITTER_DATE to the repo
// clock for a commit-creating verb, so a run driven by an injected clock
// (a test, a seeded replay) mints the same SHA for the same content on
// every replay. A nil clock pins nothing: production keeps the dates git
// would have stamped, and an operator-exported GIT_AUTHOR_DATE is never
// overridden by a handle that has no clock of its own. r may be nil (a
// zero handle): now() already falls back to wall time, which is exactly
// the unpinned case, distinguished by checking Now itself.
func (r *Repo) commitDateEnv(args []string) []string {
	if r == nil || r.Now == nil || !commitCreatingVerb(args) {
		return nil
	}
	stamp := r.Now().UTC().Format("2006-01-02T15:04:05Z")
	return []string{"GIT_AUTHOR_DATE=" + stamp, "GIT_COMMITTER_DATE=" + stamp}
}

// execGitEnv runs git with exactly args. Its standard output goes to stdout
// when that is set, and is returned otherwise.
func (r *Repo) execGitEnv(ctx context.Context, stdin io.Reader, stdout io.Writer, extraEnv []string, timeout time.Duration, args ...string) ([]byte, error) {
	g := gitBin.Path()
	if g == "" {
		return nil, exec.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, g, args...)
	if r != nil {
		cmd.Dir = r.Dir
		if r.ceiling != "" {
			extraEnv = append(slices.Clone(extraEnv), "GIT_CEILING_DIRECTORIES="+r.ceiling)
		}
	}
	cmd.Stdin = stdin
	// core.sshCommand is executed for every ssh fetch, ls-remote, and push,
	// and a reviewed repository's own .git/config can set it. The environment
	// variable outranks every config scope, so exporting plain ssh neutralizes
	// a repo-local command while a value the user exported themselves is kept.
	//
	// PATH is the same absolute-only list runx.LookPath uses: GIT_SSH_COMMAND=ssh
	// looks up ssh on PATH, and a relative entry (notably ".") would pick up
	// a planted executable in the reviewed tree.
	cmd.Env = gitEnv(append(extraEnv, r.commitDateEnv(args)...))
	// The deadline kill takes the whole process group down, not just the git
	// pid: git's own children (a hook, a merge driver) must not survive it as
	// orphans. It starts with SIGTERM, on which git removes the lock it holds:
	// one left behind has every later git refuse, the user's own too. WaitDelay
	// then bounds the wait on the output pipes such a child would still hold
	// open. The same rules runProc and runIndexer enforce on their own children.
	out, errBuf := runx.Bound(cmd, getGitOutputMax(), getWaitGrace())
	cmd.Cancel = func() error { return runx.KillGroup(cmd, syscall.SIGTERM) }
	if stdout != nil {
		cmd.Stdout = stdout
	}
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	err := runx.Outcome(ctx, cmd.Run())
	if err != nil && cmd.Process == nil && cmd.Dir != "" && gone(cmd.Dir) {
		err = fmt.Errorf("the directory %s is gone", cmd.Dir) // it would read as git being gone
	}
	// A capped read is a truncated read, never a complete prefix the caller
	// may parse as the whole listing: a Sample that counted the first half
	// of ls-files would pass as a smaller tree. Refuse it whatever the exit
	// was, and read the cap through Capped, not the racy Hit field.
	if out.Capped() || errBuf.Capped() {
		if err == nil {
			err = fmt.Errorf("git output exceeded %d bytes", getGitOutputMax())
		}
		return nil, err
	}
	if err != nil {
		// Git explains itself on stderr; dropping it turns every failure into
		// a bare exit status that says nothing about the cause. Userinfo and
		// credentials are stripped first: a remote stored as
		// https://user:pass@host/... is otherwise echoed verbatim into the
		// error the runner prints and journals, and so is the token in the
		// query or path of a remote an agent (steered by reviewed-repo
		// content) set, or the one an operator's credential helper or ssh
		// prints. RedactUserinfo only covers the scheme://user:pass@ spelling,
		// so both passes run, which is what every other child-output-to-error
		// path in the tree already does through runx.FirstLine.
		if msg := runx.RedactSecrets(runx.RedactUserinfo(oneLine(errBuf.String()))); msg != "" {
			return out.Bytes(), fmt.Errorf("%w: %s", err, msg)
		}
	}
	return out.Bytes(), err
}

// oneLine joins the lines git explains itself on, for an error that is logged
// as one line. A line that ends in a colon introduces the next.
func oneLine(s string) string {
	lines := strings.FieldsFunc(s, func(c rune) bool { return c == '\n' || c == '\r' })
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	return strings.ReplaceAll(strings.Join(lines, "; "), ":; ", ": ")
}

// gitOutputMax bounds stdout and stderr of one git command. Listings and
// short answers live far below this; a hostile tree or a runaway hook must
// not fill RAM. A var so tests can shrink it; production always sees this.
// Concurrent git calls read it, so tests write it through setGitOutputMax:
// a plain write racing a lane's read is a data race.
var gitOutputMax atomic.Int64

func getGitOutputMax() int { return int(gitOutputMax.Load()) }

func setGitOutputMax(n int) { gitOutputMax.Store(int64(n)) }

// gitLocale pins git's messages to the C locale. Git translates its own
// output, and the runner puts that output in the journal, in an event's Text,
// and in the error a failed review reports, so a machine set to a translated
// locale records different bytes for the same run than a CI machine does and
// a replayed seed no longer diffs cleanly. LC_ALL outranks LANG and
// LC_MESSAGES, so the one variable is enough and none of them have to be
// dropped. The pin is also load-bearing for the counts rather than tidiness:
// parseShortstat reads English "N insertion(s)" out of `git diff --shortstat`,
// and a translated git reports zero changed lines for a review that changed
// thousands. Paths stay byte-exact either way: core.quotepath decides that,
// and it is not the locale.
const gitLocale = "LC_ALL=C"

// gitEnv is the environment of every git child: this process's own without
// cwd-relative PATH entries and without the variables that name a repository,
// the locale pinned, GIT_SSH_COMMAND=ssh unless the operator exported a
// non-empty one, and then extra. Git's own helpers (ssh, credential helpers)
// inherit the PATH, so a planted ./ssh cannot run.
func gitEnv(extra []string) []string {
	pins := []string{gitLocale}
	if strings.TrimSpace(os.Getenv("GIT_SSH_COMMAND")) == "" {
		pins = append(pins, "GIT_SSH_COMMAND=ssh")
	}
	return runx.OverlayOn(runx.DropGitRepoEnv(runx.AbsPATHEnv()), append(pins, extra...))
}
