// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/runx"
)

// safeConfig disables every config value git will execute as a program during
// ordinary read-only commands. A hostile target repo's .git/config (an
// unpacked archive can carry one) would otherwise run arbitrary code in this
// process, with the user's privileges, before any agent starts.
var safeConfig = []string{
	"-c", "core.fsmonitor=",
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.pager=cat",
	"-c", "diff.external=",
	"-c", "core.gitProxy=",
	// An ext:: remote is a command line: fetching from one executes it. No
	// gauntlet operation needs transport helpers, so a hostile repo config or
	// remote URL shaped that way is refused instead of run.
	"-c", "protocol.ext.allow=never",
}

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
var waitGrace = runx.WaitGrace

var waitGraceMu sync.RWMutex

func getWaitGrace() time.Duration {
	waitGraceMu.RLock()
	defer waitGraceMu.RUnlock()
	return waitGrace
}

func setWaitGrace(d time.Duration) {
	waitGraceMu.Lock()
	defer waitGraceMu.Unlock()
	waitGrace = d
}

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

// runIn executes one git command with the safe config applied. stdin, when
// non-nil, is wired to the command's standard input (check-ignore reads its
// path list that way); nil keeps git's stdin closed.
func (r *Repo) runIn(ctx context.Context, stdin io.Reader, timeout time.Duration, args ...string) ([]byte, error) {
	return r.execGit(ctx, stdin, timeout, r.argv(args)...)
}

// argv is the full git argument list: the per-repo overlay, then the static
// safe config, then the caller's command. Overlay first so a later -c in
// args (tests that re-enable a hook) still wins, keeping the "last -c wins"
// contract for every layer.
func (r *Repo) argv(args []string) []string {
	extra := r.extraSafeConfig()
	out := make([]string, 0, len(extra)+len(safeConfig)+len(args)+1)
	out = append(out, extra...)
	out = append(out, safeConfig...)
	if len(args) > 0 {
		out = append(out, args[0])
		out = append(out, packFlags(args, extra)...)
		return append(out, args[1:]...)
	}
	return out
}

// packFlags returns the command-line pack program pin for a transport verb
// when the repository's own config named a pack program
// (remote.<name>.uploadpack / receivepack): the program git forks for a
// file remote, and the command it hands an ssh remote to run, so a planted
// value is code execution here or arbitrary command execution on the
// operator's remote. A -c blank cannot neutralize it the way it does the
// drivers above: git reads the first value for these keys, so the
// repository's own statement would win over the overlay's. The verb's own
// --upload-pack / --receive-pack flag is what outranks the config, and it
// names git's defaults. The pin is added only when the repository set the
// key, so an operator's own system or global pack program is untouched.
// Pull forwards the flag to its fetch; the other transport verbs
// (ls-remote, fetch) take it directly.
func packFlags(args, extra []string) []string {
	if len(args) == 0 {
		return nil
	}
	// The verb test first: most git calls are not transports, and this is
	// one string compare against the hasPackKey scan over the overlay.
	switch args[0] {
	case "ls-remote", "fetch", "pull":
		if !hasPackKey(extra) {
			return nil
		}
		return []string{"--upload-pack=git-upload-pack"}
	case "push":
		if !hasPackKey(extra) {
			return nil
		}
		return []string{"--receive-pack=git-receive-pack"}
	}
	return nil
}

// hasPackKey reports whether the overlay carries a pack-program key from
// the repository's own config (disableLocalDrivers' blank for it).
func hasPackKey(extra []string) bool {
	return slices.ContainsFunc(extra, isPackProgramKey)
}

// isPackProgramKey matches a remote.*.uploadpack or
// remote.*.receivepack overlay entry. The remote name is a subsection, so
// it keeps its case; the section and variable names fold.
func isPackProgramKey(kv string) bool {
	key, _, ok := strings.Cut(kv, "=")
	return ok && isPackProgram(key)
}

// extraSafeConfig returns the per-repo -c flags, recomputing them whenever the
// config they were derived from has changed: the repository's own, or one of
// the system and global files it was layered over. The result is the cached
// slice itself, not a clone: callers only read it into a fresh argv (argv),
// and adoptSafeConfig clones what it stores, so a per-launch clone was pure
// garbage.
func (r *Repo) extraSafeConfig() []string {
	if r == nil {
		return nil
	}
	r.safeMu.Lock()
	defer r.safeMu.Unlock()
	r.extraSafeConfigLocked()
	return r.extraSafe
}

// buildExtraSafe must run with safeMu held and must not call extraSafeConfig:
// it bootstraps through execGit with only the static safeConfig. It also
// records which config file it read, so the caller can tell a stale overlay
// from a current one.
func (r *Repo) buildExtraSafe() []string {
	var extra []string
	r.safeConfig = r.localConfigPath()
	r.safeWatched = nil
	out, err := r.execGit(context.Background(), bytes.NewReader(nil), gitQuick,
		staticArgv("hash-object", "-t", "tree", "--stdin")...)
	if err == nil {
		if oid := strings.TrimSpace(string(out)); isHex(oid) {
			// attr.tree=empty disables in-tree .gitattributes: smudge filters
			// and merge drivers named there cannot run. Git 2.40+; older git
			// ignores the unknown key and the local-config blanks below cover
			// it. The empty-tree object is well-known and needs no -w.
			extra = append(extra, "-c", "attr.tree="+oid)
		}
	}
	// `git config --local --list` does not follow include.path, so a driver
	// key in an included file reads at local scope yet never appears there.
	// The unscoped listing with --show-scope names every local-scope entry
	// with its origin file, included ones included; --show-origin alone
	// cannot separate local from the operator's own scopes. The included
	// files are watched like the operator's: the stamp on .git/config alone
	// would keep a stale overlay over an edited include.
	list, err := r.execGit(context.Background(), nil, gitQuick,
		staticArgv("config", "--list", "--show-scope", "--show-origin")...)
	if err == nil {
		local, files := localScopeListing(string(list))
		for _, f := range files {
			// An origin git prints relative (.git/config.worktree) is
			// relative to the directory the listing ran in, which is
			// this repo's: stamp the absolute path or the watch
			// follows the process working directory instead.
			if !filepath.IsAbs(f) {
				f = filepath.Join(r.Dir, f)
			}
			r.safeWatched = append(r.safeWatched, watchedConfig{path: f, stamp: stampConfig(f)})
		}
		extra = append(extra, disableLocalDrivers(local)...)
		// Last, so the operator's own helpers follow the reset the local
		// listing asked for: git reads credential.helper as a list, and the
		// empty value resets it, so anything appended after is what survives.
		extra = append(extra, r.operatorCredentialHelpers(local)...)
	}
	return extra
}

// operatorCredentialHelpers resets git's credential helper list when the local
// config named one, and puts the operator's own system and global helpers back
// behind the reset.
//
// A helper whose value begins with "!" is a shell command git runs itself, so
// a reviewed repository carrying `credential.helper = !curl … | sh` in its
// .git/config gets code execution the first time a run pushes over https: the
// same class of planted driver as a smudge filter, and this overlay blanks
// those. An empty credential.helper is what resets the list, and it is also
// what would silently drop `gh auth setup-git` and the macOS keychain along
// with the planted entry, so the system and global helpers are read back and
// re-asserted after it. They are the operator's own configuration, not the
// reviewed tree's, and they travel as exec arguments rather than through a
// shell. A local config with no helper in it is left alone.
func (r *Repo) operatorCredentialHelpers(localListing string) []string {
	localKeys := credentialHelperKeys(localListing)
	if len(localKeys) == 0 {
		return nil
	}
	out := []string{"-c", "credential.helper="}
	for _, k := range localKeys {
		if !strings.EqualFold(k, "credential.helper") {
			out = append(out, "-c", k+"=")
		}
	}
	for _, scope := range []string{"--system", "--global"} {
		list, err := r.execGit(context.Background(), nil, gitQuick,
			staticArgv("config", scope, "--list", "--show-origin")...)
		if err != nil {
			continue // no file at that scope, or git refused to read it
		}
		values, files := credentialHelperValues(string(list))
		out = append(out, values...)
		// The overlay now carries these files' values, so they are part of
		// what it is derived from and belong in its stamp.
		for _, f := range files {
			r.safeWatched = append(r.safeWatched, watchedConfig{path: f, stamp: stampConfig(f)})
		}
	}
	return out
}

// credentialHelperValues picks the helper assignments out of one config
// listing, in the order git reads them, so the reset can be followed by the
// operator's own chain. It also returns the config files the listing was read
// from, which the overlay's stamp has to watch: a helper the operator has
// since removed from their global config would otherwise stay asserted into
// every git call for the rest of the run.
//
// The listing is read with --show-origin, so each line carries the file it
// came from and an included file's own origin. A line without an origin is
// still read, and names no file to watch.
func credentialHelperValues(listing string) (values, files []string) {
	seen := map[string]bool{}
	for line := range strings.SplitSeq(listing, "\n") {
		line = strings.TrimSpace(line)
		origin, body := "", line
		if i := strings.IndexByte(line, '\t'); i >= 0 {
			origin, body = line[:i], strings.TrimSpace(line[i+1:])
		}
		key, value, ok := strings.Cut(body, "=")
		if !ok || !isCredentialHelper(key) {
			continue
		}
		if p, isFile := originFile(origin); isFile && !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
		values = append(values, "-c", credentialHelperKey(key)+"="+value)
	}
	return values, files
}

// originFile is the config file a --show-origin line names, and whether it
// named one. The other origins are the command line and the environment,
// which are not files and so cannot be watched for a change.
func originFile(origin string) (string, bool) {
	p, ok := strings.CutPrefix(origin, "file:")
	if !ok || p == "" {
		return "", false
	}
	return p, true
}

// isCredentialHelper matches every config key that names a credential helper:
// the unscoped credential.helper and the URL-scoped
// credential.<context>.helper (credential.https://github.com.helper and kin).
// Git matches a request against the scoped spelling by prefix, so blanking
// only the unscoped key leaves a planted scoped helper live, and it runs on
// the first push or fetch whose URL matches its context. The context is a URL
// or host pattern, never a program, so the key can be blanked verbatim: the
// blank is appended as `-c <key>=`, which names the same scoped entry git
// would otherwise read from .git/config.
func isCredentialHelper(key string) bool {
	return equalFoldASCII(key, "credential.helper") ||
		(hasPrefixFoldASCII(key, "credential.") && hasSuffixFoldASCII(key, ".helper") && len(key) > len("credential..helper"))
}

// credentialHelperKey keeps a helper key's scoped context as written and
// folds its section and variable names, which is how git reads them. The
// context is everything between the first dot and the last, and it is a URL
// or host pattern git matches as written, so folding it would re-assert the
// helper under a different scope than the operator configured.
func credentialHelperKey(key string) string {
	first := strings.IndexByte(key, '.')
	last := strings.LastIndexByte(key, '.')
	if first < 0 || last <= first {
		return lowerASCII(key)
	}
	return lowerASCII(key[:first+1]) + key[first+1:last] + lowerASCII(key[last:])
}

// credentialHelperKeys lists the credential-helper keys a `git config --list`
// listing carries, in listing order, duplicates kept.
func credentialHelperKeys(listing string) []string {
	var keys []string
	for line := range strings.SplitSeq(listing, "\n") {
		if k, _, ok := strings.Cut(strings.TrimSpace(line), "="); ok && isCredentialHelper(k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// localScopeListing filters a `git config --list --show-scope --show-origin`
// listing to its repository-scope entries, rewritten to the plain `key=value`
// form disableLocalDrivers and credentialHelperKeys read, and names the files
// those entries came from. A line carries scope, then origin, then the
// assignment, tab-separated; lines without that shape name nothing. The
// repository scopes are local (.git/config) and worktree
// (.git/config.worktree, read when extensions.worktreeConfig is on): both
// live in the reviewed tree's git directory, so a driver planted in either
// is the reviewed repository's own, and filtering to local alone left a
// worktree-scoped credential helper or filter live.
func localScopeListing(listing string) (string, []string) {
	var body strings.Builder
	var files []string
	seen := map[string]bool{}
	for line := range strings.SplitSeq(listing, "\n") {
		scope, rest, ok := strings.Cut(line, "\t")
		if !ok || (scope != "local" && scope != "worktree") {
			continue
		}
		origin, assignment, ok := strings.Cut(rest, "\t")
		if !ok {
			continue
		}
		if p, isFile := originFile(origin); isFile && !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
		body.WriteString(assignment)
		body.WriteByte('\n')
	}
	return body.String(), files
}

// localConfigPath is the file `git config --local` reads, which is what the
// overlay above blanks drivers from. It is resolved once per rebuild and
// stat-ed on every git call, so the cost is one lstat rather than a second
// subprocess. Outside a repository git refuses the query and the answer is
// "", which stamps as the zero value: there is no config to watch.
func (r *Repo) localConfigPath() string {
	out, err := r.execGit(context.Background(), nil, gitQuick,
		staticArgv("rev-parse", "--absolute-git-dir")...)
	if err != nil {
		return ""
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "config")
}

// staticArgv is the static safeConfig followed by args, on a fresh slice so a
// caller cannot append into safeConfig's own array.
func staticArgv(args ...string) []string {
	return append(slices.Clone(safeConfig), args...)
}

// disableLocalDrivers blanks every local config key that names a program git
// would exec from .gitattributes or during a checkout/merge/diff. attr.tree
// already stops attributes from selecting them on git 2.40+; this is the
// fallback for older git, and covers a driver that config would invoke
// without an attribute (core.editor, gitProxy). credential.helper is here for
// the same reason: its "!" form is a shell command git runs on the next
// https push. operatorCredentialHelpers is what puts the operator's own
// helpers back behind the blank. The signing program and the toggles that
// reach for it are here for the same reason again: signing is the one exec a
// reviewed config triggers with no attribute file involved, and it fires on
// the commit every review makes.
func disableLocalDrivers(listing string) []string {
	var extra []string
	for line := range strings.SplitSeq(listing, "\n") {
		key, _, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || key == "" {
			continue
		}
		switch {
		case isFilterCommand(key), isMergeDriver(key), isDiffHelper(key),
			isSignProgram(key), isCredentialHelper(key), isPackProgram(key),
			strings.EqualFold(key, "core.gitproxy"),
			strings.EqualFold(key, "interactive.difffilter"),
			strings.EqualFold(key, "core.editor"),
			strings.EqualFold(key, "sequence.editor"),
			strings.EqualFold(key, "core.askpass"):
			extra = append(extra, "-c", key+"=")
		case isSignToggle(key), strings.HasPrefix(key, "filter.") && strings.HasSuffix(key, ".required"):
			extra = append(extra, "-c", key+"=false")
		}
	}
	return extra
}

func isFilterCommand(key string) bool {
	return strings.HasPrefix(key, "filter.") &&
		(strings.HasSuffix(key, ".smudge") ||
			strings.HasSuffix(key, ".clean") ||
			strings.HasSuffix(key, ".process"))
}

func isMergeDriver(key string) bool {
	return strings.HasPrefix(key, "merge.") && strings.HasSuffix(key, ".driver")
}

func isDiffHelper(key string) bool {
	if !strings.HasPrefix(key, "diff.") {
		return false
	}
	return strings.HasSuffix(key, ".textconv") ||
		strings.HasSuffix(key, ".command") ||
		strings.HasSuffix(key, ".cmd")
}

// isSignProgram matches the config key naming the program git signs with:
// gpg.program, and the variant spellings it resolves through, gpg.ssh.program
// among them. It is the one exec a reviewed repository could reach without
// an attribute file, because signing needs nothing from the working tree: a
// repo carrying `gpg.program = !curl … | sh` beside `commit.gpgSign = true`
// ran that shell on the first commit a review made (CommitAll and
// CommitMerge in worktree.go, the trailer-strip amend in trailers.go). The
// blanking is local to the reviewed config, so an operator who signs their own
// commits through their global gpg.program still does.
func isSignProgram(key string) bool {
	return strings.HasPrefix(key, "gpg.") && strings.HasSuffix(key, ".program")
}

// isPackProgram matches the config keys naming the pack programs git forks
// or asks a remote to run: remote.<name>.uploadpack, which a fetch,
// ls-remote, or pull executes (locally for a file remote), and
// remote.<name>.receivepack, its push counterpart. Unlike the drivers
// above, a -c blank does not neutralize these: git reads the first value
// for a remote pack key, so the repository's own statement wins over the
// overlay. The blank here is the marker packFlags pins the verb's own
// --upload-pack / --receive-pack flag behind.
func isPackProgram(key string) bool {
	return hasPrefixFoldASCII(key, "remote.") &&
		(hasSuffixFoldASCII(key, ".uploadpack") || hasSuffixFoldASCII(key, ".receivepack"))
}

// ASCII fold helpers for config keys: git config keys are ASCII (section
// and variable names fold A-Z only; a subsection keeps its case), so a
// byte-wise fold matches strings.ToLower on every key git can emit, with
// no allocation.
func equalFoldASCII(s, t string) bool {
	if len(s) != len(t) {
		return false
	}
	for i := 0; i < len(s); i++ {
		a, b := s[i], t[i]
		if 'A' <= a && a <= 'Z' {
			a += 'a' - 'A'
		}
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

func hasPrefixFoldASCII(s, prefix string) bool {
	return len(s) >= len(prefix) && equalFoldASCII(s[:len(prefix)], prefix)
}

func hasSuffixFoldASCII(s, suffix string) bool {
	return len(s) >= len(suffix) && equalFoldASCII(s[len(s)-len(suffix):], suffix)
}

// lowerASCII is strings.ToLower without the allocation on the ASCII path
// every config key takes: a byte outside ASCII falls back to ToLower, so
// the result matches it for every input, cased non-ASCII letters included.
func lowerASCII(s string) string {
	upper := -1
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return strings.ToLower(s)
		}
		if upper < 0 && 'A' <= s[i] && s[i] <= 'Z' {
			upper = i
		}
	}
	if upper < 0 {
		return s
	}
	b := []byte(s)
	for i := upper; i < len(b); i++ {
		if 'A' <= b[i] && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

// isSignToggle matches the config keys that make git reach for a signing
// program at all. Without one of them set, gpg.program is a string git never
// reads, so blanking it alone would already close the exec; forcing the
// toggles off as well is what stops the reviewed config from choosing which
// key the operator's own program signs with, and what keeps a signing failure
// from becoming a way to fail every commit a review makes. A review's commits
// are written by this tool, not by the operator, so a repository that asks for
// them to be signed does not get them.
func isSignToggle(key string) bool {
	return strings.EqualFold(key, "commit.gpgsign") ||
		strings.EqualFold(key, "tag.gpgsign") ||
		strings.EqualFold(key, "push.gpgsign")
}

func (r *Repo) execGit(ctx context.Context, stdin io.Reader, timeout time.Duration, args ...string) ([]byte, error) {
	return r.execGitEnv(ctx, stdin, nil, timeout, args...)
}

// commitCreatingVerb reports whether verb mints a commit object whose hash
// covers the author and committer dates git stamps from its own wall
// clock: commit (CommitAll, CommitMerge, the squash land in Merge,
// StripAITrailers' amend), merge (MergeInto, the lanes' MergeIn), and
// pull --rebase, which replays local commits onto the fetched tip and
// restamps each one. A plain ff-only merge mints nothing, but pinning its
// dates changes no output, so the verbs are named rather than the outcomes.
func commitCreatingVerb(args []string) bool {
	if len(args) == 0 {
		return false
	}
	// args carry the -c overlay before the verb; find it the way argv laid
	// out: -c pairs first, then the verb. Safe config is all -c pairs.
	i := 0
	for i+1 < len(args) && args[i] == "-c" {
		i += 2
	}
	if i >= len(args) {
		return false
	}
	switch args[i] {
	case "commit", "merge", "pull", "rebase", "cherry-pick":
		return true
	}
	return false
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

func (r *Repo) execGitEnv(ctx context.Context, stdin io.Reader, extraEnv []string, timeout time.Duration, args ...string) ([]byte, error) {
	g := gitPath()
	if g == "" {
		return nil, exec.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, g, args...)
	if r != nil {
		cmd.Dir = r.Dir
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
	cmd.Env = mergeGitEnv(append(extraEnv, r.commitDateEnv(args)...))
	// The deadline kill takes the whole process group down, not just the git
	// pid: git's own children (a hook, a merge driver) must not survive it as
	// orphans. WaitDelay then bounds the wait on the output pipes such a
	// child would still hold open. The same rules runProc and runIndexer
	// enforce on their own children.
	out, errBuf := runx.Bound(cmd, getGitOutputMax(), getWaitGrace())
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	err := runx.Outcome(ctx, cmd.Run())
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
		if msg := runx.RedactSecrets(runx.RedactUserinfo(strings.TrimSpace(errBuf.String()))); msg != "" {
			return out.Bytes(), fmt.Errorf("%w: %s", err, msg)
		}
	}
	return out.Bytes(), err
}

// gitOutputMax bounds stdout and stderr of one git command. Listings and
// short answers live far below this; a hostile tree or a runaway hook must
// not fill RAM. A var so tests can shrink it; production always sees this.
// Concurrent git calls read it, so tests write it through setGitOutputMax:
// a plain write racing a lane's read is a data race.
var gitOutputMax = 32 << 20

var gitOutputMaxMu sync.RWMutex

func getGitOutputMax() int {
	gitOutputMaxMu.RLock()
	defer gitOutputMaxMu.RUnlock()
	return gitOutputMax
}

func setGitOutputMax(n int) {
	gitOutputMaxMu.Lock()
	defer gitOutputMaxMu.Unlock()
	gitOutputMax = n
}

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

// gitEnv is os.Environ with cwd-relative PATH entries dropped, the locale
// pinned, and, unless the operator already exported a non-empty one,
// GIT_SSH_COMMAND=ssh. Git's own helpers (ssh, credential helpers) inherit
// this PATH, so a planted ./ssh cannot run.
//
// Every git launch pays it, and the rebuild (AbsPATHEnv plus an overlay scan
// of the whole environment) is a pure function of the process environment,
// so the answer is memoized on that environment: every entry compared, so
// an exported value changing between calls retires the memo rather than
// serving a stale PATH or locale pin, and no hash collision can pass a
// changed environment off as the memoized one. Callers get a clone: the
// memoized slice is never handed to exec, whose array a later append could
// otherwise share.
var gitEnvMemo struct {
	mu  sync.Mutex
	raw []string
	env []string
}

func gitEnv() []string {
	raw := os.Environ()
	gitEnvMemo.mu.Lock()
	defer gitEnvMemo.mu.Unlock()
	if gitEnvMemo.env != nil && slices.Equal(gitEnvMemo.raw, raw) {
		return slices.Clone(gitEnvMemo.env)
	}
	extra := []string{gitLocale}
	if strings.TrimSpace(os.Getenv("GIT_SSH_COMMAND")) == "" {
		extra = append(extra, "GIT_SSH_COMMAND=ssh")
	}
	built := runx.OverlayOn(runx.AbsPATHEnv(), extra)
	gitEnvMemo.raw, gitEnvMemo.env = raw, built
	return slices.Clone(built)
}

// mergeGitEnv overlays extra KEY=value pairs on gitEnv, replacing any
// existing entry for the same key. GIT_INDEX_FILE is how Snapshot points
// git at a private index without touching the real one; getenv returns the
// first match, so appending would not win over a caller-exported value.
func mergeGitEnv(extra []string) []string {
	if len(extra) == 0 {
		return gitEnv()
	}
	// One OverlayOn over AbsPATHEnv with gitEnv's pins and the caller's
	// extra together, instead of building AbsPATHEnv twice: gitEnv's
	// OverlayOn on extra, then this one's on the result. The combined
	// drop set is the union, so every ambient entry either pass dropped
	// is still dropped, and the append order is gitLocale,
	// GIT_SSH_COMMAND (when defaulted), then extra — the same order the
	// two passes produced, since the second pass appended extra last.
	// A caller extra naming LC_ALL or GIT_SSH_COMMAND would have won in
	// the two-pass form by replacing the pin the first pass appended;
	// here it wins the same way, in the append itself.
	// The locale pin and the ssh default are added only when extra does
	// not name them itself: in the two-pass form a caller-supplied
	// LC_ALL or GIT_SSH_COMMAND replaced the pin the first pass had
	// appended, so emitting both would leave the pin standing behind
	// it (getenv returns the first match).
	has := func(key string) bool {
		for _, e := range extra {
			if k, _, _ := strings.Cut(e, "="); k == key {
				return true
			}
		}
		return false
	}
	pins := make([]string, 0, len(extra)+2)
	if !has("LC_ALL") {
		pins = append(pins, gitLocale)
	}
	if !has("GIT_SSH_COMMAND") && strings.TrimSpace(os.Getenv("GIT_SSH_COMMAND")) == "" {
		pins = append(pins, "GIT_SSH_COMMAND=ssh")
	}
	pins = append(pins, extra...)
	return runx.OverlayOn(runx.AbsPATHEnv(), pins)
}

// extraSafeConfigLocked is extraSafeConfig for a caller already holding
// safeMu, and for a handle that has inherited another one's overlay.
func (r *Repo) extraSafeConfigLocked() []string {
	// The local config is stamped once per call and that stamp files the
	// rebuilt overlay, instead of stamping twice (the stale check, then
	// again after the rebuild). buildExtraSafe re-resolves safeConfig, so
	// the stamp is re-read after it only when the path changed under the
	// rebuild — the cold case, where safeConfig was "" on entry.
	prevPath := r.safeConfig
	stamp := stampConfig(prevPath)
	if !r.safeReady || r.safeStamp != stamp || r.safeWatchedStale() {
		r.extraSafe = r.buildExtraSafe()
		r.safeReady = true
		if r.safeConfig != prevPath {
			r.safeStamp = stampConfig(r.safeConfig)
		} else {
			r.safeStamp = stamp
		}
	}
	// No clone: callers only read the overlay into a fresh argv
	// (extraSafeConfig/argv), and adoptSafeConfig clones what it stores.
	// A rebuild replaces r.extraSafe wholesale (buildExtraSafe builds a
	// fresh slice), so a slice handed out here stays valid and unchanged
	// after the lock drops; nothing appends to r.extraSafe in place.
	return r.extraSafe
}

// safeWatchedStale reports whether a config outside the repository that the
// overlay copied values from has changed since the overlay was built.
func (r *Repo) safeWatchedStale() bool {
	for _, w := range r.safeWatched {
		if w.stamp != stampConfig(w.path) {
			return true
		}
	}
	return false
}
