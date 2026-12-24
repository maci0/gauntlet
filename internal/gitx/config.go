// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// What the reviewed repository's own git configuration may not decide. Any of
// its keys that names a program would otherwise run that program here, with the
// user's privileges, the first time git reached for it.

package gitx

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/maci0/gauntlet/internal/safefile"
)

// safeConfig overrides, in every git call, the settings that name a program
// whatever scope they came from, and the ones that change output this package
// parses.
var safeConfig = []string{
	"-c", "core.fsmonitor=",
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.pager=cat",
	"-c", "diff.external=",
	"-c", "core.gitProxy=",
	// An ext:: remote is a command line: fetching from one executes it. No
	// operation here needs transport helpers, so a hostile repo config or
	// remote URL shaped that way is refused instead of run.
	"-c", "protocol.ext.allow=never",
	"-c", "log.showSignature=false",
	"-c", "status.showUntrackedFiles=normal",
	"-c", "diff.relative=false",
	// A gc runs on the repository's terms. It can drop objects no ref names yet,
	// a snapshot's among them, and it prunes worktrees (forgetGone).
	"-c", "gc.auto=0",
	"-c", "maintenance.auto=false",
	// Messages are written and read here as UTF-8. Git labels and converts
	// them by these two, and the second follows the first when unset.
	"-c", "i18n.commitEncoding=UTF-8",
	"-c", "i18n.logOutputEncoding=UTF-8",
}

// staticArgv is safeConfig followed by args, on a fresh slice so a caller
// cannot append into safeConfig's own array.
func staticArgv(args ...string) []string {
	return append(slices.Clone(safeConfig), args...)
}

// setting is one config assignment. A subsection may hold any byte but a
// newline, "=" included, so the two halves stay apart: git splits the argument
// of -c at the first "=".
type setting struct{ key, value string }

// inertValues maps each key that names a program, its subsection left out, to
// the value that keeps git from running one. The signing toggles are here
// because a review's commits are written by this tool: a repository that asks
// for them to be signed does not get to choose the key. The format of a
// rebase's todo list can hold a line break and with it an exec line.
//
// A remote's pack programs are the exception: git reads the first value it
// finds, so the blank changes nothing and only marks that verbFlags has to
// pin the verb's own flag.
var inertValues = map[string]string{
	"commit.gpgsign":            "false",
	"core.alternaterefscommand": "",
	"core.askpass":              "",
	"core.editor":               "",
	"core.gitproxy":             "",
	"credential.helper":         "",
	"diff.command":              "",
	"diff.textconv":             "",
	"filter.clean":              "",
	"filter.process":            "",
	"filter.required":           "false",
	"filter.smudge":             "",
	"gc.recentobjectshook":      "",
	"gpg.defaultkeycommand":     "",
	"gpg.program":               "",
	"interactive.difffilter":    "",
	"merge.driver":              "",
	"push.gpgsign":              "false",
	"rebase.instructionformat":  "",
	"remote.receivepack":        "",
	"remote.uploadpack":         "",
	"sequence.editor":           "",
	"tag.gpgsign":               "false",
}

// landingValues maps each key that has a merge, a rebase, or a commit do
// something other than its command line says, and still succeed, to a value that
// does not. They hold whoever set the key: what lands is read off the exit
// status.
var landingValues = map[string]string{
	// More arguments for every merge into the branch, --squash or -s ours too.
	"branch.mergeoptions": "",
	// What git takes out of a message; strip takes the lines that start with "#".
	"commit.cleanup": "whitespace",
	// Marks the files of a checkout as unchanged, for git add as well.
	"core.ignorestat": "false",
	// Move the user's edits aside, and into the stash after a conflict.
	"merge.autostash":  "false",
	"rebase.autostash": "false",
	// The merge strategies, among them ours.
	"pull.twohead": "recursive",
	// Stages a recorded resolution, which leaves a conflict no unmerged path.
	"rerere.autoupdate": "false",
}

// plainKey drops the subsection of a key as `git config --list` prints it, with
// the section and the name already in lower case.
func plainKey(key string) string {
	section, _, _ := strings.Cut(key, ".")
	return section + key[max(strings.LastIndexByte(key, '.'), len(section)):]
}

// inert returns the setting that disarms a repository's own key, if it names a
// program.
func inert(key string) (setting, bool) {
	switch plain := plainKey(key); plain {
	case "hook.command", "hook.event":
		// core.hooksPath does not reach a hook that is configured rather than
		// installed, and one with a blank command fails the commit.
		return setting{key[:strings.LastIndexByte(key, '.')] + ".enabled", "false"}, true
	default:
		value, ok := inertValues[plain]
		return setting{key, value}, ok
	}
}

// configEntry is one entry of git's own config listing.
type configEntry struct {
	setting
	repo   bool   // set by the reviewed repository, not by the operator
	origin string // the file it was read from, "" for the command line
}

// overlay is what every git call in one repository carries besides safeConfig:
// the programs the repository's configuration names, disarmed. It is never
// changed once built.
type overlay struct {
	// err refuses every git call: the configuration could not be read, or it
	// points git at another directory.
	err error
	// settings is empty only outside a repository.
	settings []setting
	// env carries the settings, or args does for a git before 2.31, which
	// reads none from the environment.
	env, args []string
	// packs says the repository or a submodule named a pack program, and
	// inSubmodule that a submodule names some program no setting here disarms.
	packs, inSubmodule bool
	// strategy says a merge strategy was configured.
	strategy bool
	// namesFormat says a repository names its object format, so that no index
	// is taken for one of SHA-1.
	namesFormat bool
	// unread says git could not read a submodule, so nothing watched here
	// tells when it can again.
	unread  bool
	watched []watchedConfig
}

// watchedConfig is one file the overlay was derived from, and its identity
// when it was.
type watchedConfig struct {
	path  string
	stamp configStamp
}

// watch adds a path to the watched ones, and reports whether it was new.
func (o *overlay) watch(path string) bool {
	if slices.ContainsFunc(o.watched, func(w watchedConfig) bool { return w.path == path }) {
		return false
	}
	o.watched = append(o.watched, watchedConfig{path, stampConfig(path)})
	return true
}

// stale reports whether a file the overlay was derived from has changed. A
// review runs with its permissions bypassed and can write .git/config itself,
// so the next git call has to see a program planted after the first one.
func (o *overlay) stale() bool {
	return o.err != nil || o.unread || slices.ContainsFunc(o.watched, func(w watchedConfig) bool {
		return w.stamp != stampConfig(w.path)
	})
}

// argv is the full git argument list. The overlay and safeConfig come first,
// so a later -c in args still wins.
func (o *overlay) argv(args []string) []string {
	out := slices.Concat(o.args, safeConfig)
	if len(args) == 0 {
		return out
	}
	out = append(out, args[0])
	return append(append(out, o.verbFlags(args[0])...), args[1:]...)
}

// verbFlags is what only a verb's own flags can say. When a pack program was
// named, git's own is pinned: remote.<name>.uploadpack is what a fetch forks
// for a file remote and asks an ssh remote to run, receivepack is its push
// counterpart, and no setting outranks them. An operator's own pack program is
// untouched while the repository names none.
//
// Inside a submodule git reads that submodule's configuration rather than this
// one, so a pull or a push stays out when one names a program. A fetch always
// does: nothing here reads a submodule's commits. So does a verb that moves a
// checkout, whatever submodule.recurse says: no snapshot holds the uncommitted
// work in a submodule, and a linked worktree has no git directory for one,
// where git fails.
func (o *overlay) verbFlags(verb string) (flags []string) {
	pack, stayOut := "--upload-pack=git-upload-pack", o.inSubmodule
	switch verb {
	case "checkout", "read-tree", "reset", "switch":
		return []string{"--no-recurse-submodules"}
	case "fetch":
		stayOut = true
	case "ls-remote":
		stayOut = false
	case "pull":
		if o.strategy {
			// A rebase goes by the first pull.twohead it finds.
			flags = append(flags, "--strategy="+landingValues["pull.twohead"])
		}
	case "push":
		pack = "--receive-pack=git-receive-pack"
	default:
		return nil
	}
	if o.packs {
		flags = append(flags, pack)
	}
	if stayOut {
		flags = append(flags, "--no-recurse-submodules")
	}
	return flags
}

// overlay returns the repository's overlay, rebuilt when a file it was derived
// from has changed.
func (r *Repo) overlay() *overlay {
	if r == nil {
		return &overlay{}
	}
	g := r.guard()
	g.Lock()
	defer g.Unlock()
	if g.safe == nil || g.safe.stale() || g.gainedSubmodule() {
		g.build(r)
	}
	return g.safe
}

// guard is the overlay of one directory and what it was built from. Handles
// SubRepo returned for one directory share it. Handles on two directories do
// not: a linked worktree has a .git file, an index and submodules of its own.
type guard struct {
	sync.Mutex
	safe  *overlay
	at    place       // where git found the checkout
	index configStamp // the index when its submodules were last read
}

func (r *Repo) guard() *guard { return cmp.Or(r.shared, &r.own) }

// maxGuards bounds the guards a handle keeps for a run that never ends.
const maxGuards = 64

func (r *Repo) guardOf(dir string) *guard {
	r.safeMu.Lock()
	defer r.safeMu.Unlock()
	g := r.guards[dir]
	if g == nil {
		if r.guards == nil || len(r.guards) >= maxGuards {
			r.guards = map[string]*guard{}
		}
		g = new(guard)
		r.guards[dir] = g
	}
	return g
}

// gainedSubmodule reports whether the index changed since the overlay was built
// and may hold a submodule that was not read. One that holds none is only
// looked at again when it changes.
func (g *guard) gainedSubmodule() bool {
	if g.at.gitDir == "" {
		return false
	}
	index := filepath.Join(g.at.gitDir, "index")
	stamp := stampConfig(index)
	if stamp == g.index {
		return false
	}
	if g.safe.mayListSubmodules(index) {
		return true
	}
	g.index = stamp
	return false
}

// place is where git finds one checkout: its git directory, the one it shares
// with the other worktrees of the repository, the root of its working tree,
// and the way from there down to the handle's directory, "" or ending in a
// slash. A bare repository has no top.
type place struct{ gitDir, commonDir, prefix, top string }

func (r *Repo) place() (place, error) {
	g := r.guard()
	g.Lock()
	defer g.Unlock()
	if g.at.gitDir == "" || g.safe.stale() {
		return r.findPlace()
	}
	return g.at, nil
}

func (r *Repo) findPlace() (place, error) {
	out, err := r.execGit(context.Background(), nil, gitQuick, staticArgv(
		"rev-parse", "--git-dir", "--git-common-dir", "--show-prefix", "--show-toplevel")...)
	lines := strings.Split(string(out), "\n")
	switch {
	case len(lines) < 4:
		return place{}, cmp.Or(err, errors.New("git rev-parse named no git directory"))
	case len(lines) > 5:
		return place{}, fmt.Errorf("the path of the repository at %q holds a newline", r.Dir)
	}
	for i, p := range lines[:2] {
		if !filepath.IsAbs(p) {
			lines[i] = filepath.Join(r.Dir, p)
		}
	}
	at := place{gitDir: lines[0], commonDir: lines[1], prefix: lines[2]}
	// Without a working tree git answers all but the last.
	if err == nil {
		at.top = lines[3]
	}
	return at, nil
}

// build runs git with safeConfig alone: none of the commands it needs runs a
// program the repository can name.
func (g *guard) build(r *Repo) {
	o := &overlay{}
	g.safe = o
	at, err := r.findPlace()
	g.at = at
	if err != nil {
		if !IsNotRepository(classifyNotRepo(err)) {
			o.err = err
		}
		// A repository created here later brings a configuration with it.
		o.watch(filepath.Join(r.Dir, ".git"))
		return
	}
	// A repository can appear between here and the root, and the file of a
	// linked worktree can name another one.
	for dir := at.prefix; dir != ""; dir = dir[:strings.LastIndexByte(dir[:len(dir)-1], '/')+1] {
		o.watch(filepath.Join(at.top, dir, ".git"))
	}
	if fi, err := os.Lstat(filepath.Join(at.top, ".git")); at.top != "" && (err != nil || !fi.IsDir()) {
		o.watch(filepath.Join(at.top, ".git"))
	}
	if at.top != "" && !holds(at.top, at.gitDir) {
		// A submodule's core.worktree names the directory it is checked out
		// in. One that names another would have a commit pick up the files
		// there, and a reset or a clean lose them.
		o.err = fmt.Errorf("core.worktree of %s names %s, which is not its checkout", at.gitDir, at.top)
		return
	}
	// Watched whether or not they exist, and stamped before they are read.
	g.index = stampConfig(filepath.Join(at.gitDir, "index"))
	o.watch(filepath.Join(at.gitDir, "config"))
	o.watch(filepath.Join(at.gitDir, "config.worktree"))
	o.err = o.read(r.Dir, at.gitDir, cmp.Or(at.top, at.gitDir), 0)
	o.readModules(filepath.Join(RealPath(at.gitDir), "modules"))
}

// holds reports whether the .git entry of top, a directory or a file that
// names one, leads to gitDir.
func holds(top, gitDir string) bool { return sameDir(gitDirOf(top), gitDir) }

// sameDir reports whether two paths lead to one directory. Paths git printed
// or recorded are compared with it and not by spelling: git resolves links,
// and on macOS composes accents the file system keeps decomposed.
func sameDir(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// gitDirOf is the .git entry of top, or what it names if it is a file.
func gitDirOf(top string) string {
	entry := filepath.Join(top, ".git")
	fi, err := os.Stat(entry)
	if err != nil || !fi.Mode().IsRegular() {
		return entry
	}
	link, err := os.ReadFile(entry)
	if err != nil {
		return entry
	}
	target := strings.TrimRight(strings.TrimPrefix(string(link), "gitdir: "), "\r\n")
	if !filepath.IsAbs(target) {
		target = filepath.Join(top, target)
	}
	return target
}

// maxNestedRepos bounds how deep submodules within submodules are followed.
const maxNestedRepos = 16

// emptyTrees is the id of the empty tree by object format. Git knows both
// without an object on disk.
var emptyTrees = map[string]string{
	"sha1":   "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
	"sha256": "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321",
}

// read derives the overlay from the configuration git reads in dir, whose
// relative origins are relative to top.
func (o *overlay) read(dir, gitDir, top string, nested int) error {
	var env []string
	if nested > 0 {
		// The way git enters a submodule, which trusts any owner.
		env = []string{"GIT_DIR=.git"}
	}
	entries, byEnv, err := configEntries(dir, env)
	if err != nil {
		return fmt.Errorf("cannot read the git configuration of %s: %w", dir, err)
	}
	helper, format := false, "sha1"
	for _, e := range entries {
		plain := plainKey(e.key)
		if value, ok := landingValues[plain]; ok && nested == 0 {
			o.settings = append(o.settings, setting{e.key, value})
			o.strategy = o.strategy || plain == "pull.twohead"
		}
		if !e.repo {
			continue
		}
		origin := e.origin
		if !filepath.IsAbs(origin) {
			origin = filepath.Join(top, origin)
		}
		o.watch(origin)
		switch plain {
		case "include.path", "includeif.path":
			// Watched here because a target that does not exist yet has no
			// entries to be watched for.
			target := e.value
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(origin), target)
			}
			o.watch(target)
		case "extensions.objectformat":
			format, o.namesFormat = e.value, true
		case "submodule.gitdir":
			o.inSubmodule = o.inSubmodule || !inModules(e.value)
		}
		s, ok := inert(e.key)
		pack := plain == "remote.uploadpack" || plain == "remote.receivepack"
		if !ok {
			continue
		}
		o.packs = o.packs || pack
		if nested > 0 && !strings.HasPrefix(plain, "filter.") {
			// Only a status runs in there, which reads the filters and can
			// fetch a missing object.
			o.inSubmodule = true
			continue
		}
		helper = helper || plain == "credential.helper"
		o.settings = append(o.settings, s)
	}
	if helper {
		// Git reads the helpers as a list that an empty value resets, so the
		// operator's own follow the reset or a push has nothing to ask.
		o.settings = append(o.settings, setting{"credential.helper", ""})
		for _, e := range entries {
			if !e.repo && plainKey(e.key) == "credential.helper" {
				o.settings = append(o.settings, e.setting)
				if e.origin != "" {
					o.watch(e.origin)
				}
			}
		}
	}
	index := filepath.Join(gitDir, "index")
	if nested > 0 {
		o.watch(index) // the guard follows the first one
	}
	if nested < maxNestedRepos && o.mayListSubmodules(index) {
		if err := o.readSubmodules(top, env, nested+1); err != nil {
			return err
		}
	}
	if nested > 0 {
		return nil
	}
	// attr.tree=<empty tree> keeps a .gitattributes in the tree from choosing a
	// filter or a merge driver. Git before 2.43 ignores the key, and no version
	// applies it to .git/info/attributes, which is what the settings above are
	// for.
	o.settings = append(o.settings, setting{"attr.tree", emptyTrees[format]})
	if o.packs {
		// A partial clone runs the pack program to fetch a missing object
		// from under any command, where no verb takes the flag.
		o.env = append(o.env, "GIT_NO_LAZY_FETCH=1")
	}
	if byEnv {
		o.env = append(o.env, configEnv(o.settings)...)
		return nil
	}
	for _, s := range o.settings {
		if strings.Contains(s.key, "=") {
			return fmt.Errorf("git before 2.31 cannot override %s, which the repository sets", s.key)
		}
		o.args = append(o.args, "-c", s.key+"="+s.value)
	}
	return nil
}

// readSubmodules reads the configuration of every submodule checked out under
// top: git status and git add run git inside each one, where the environment is
// this overlay's and the filters are the submodule's own. One that git fails to
// read runs nothing and refuses nothing else: it only keeps git out.
func (o *overlay) readSubmodules(top string, env []string, nested int) error {
	var links []string
	entries := records{do: func(record []byte) {
		octal, _, _ := bytes.Cut(record, []byte{' '})
		if mode, err := strconv.ParseUint(string(octal), 8, 32); err != nil || !isFileMode(uint32(mode)) {
			_, path, _ := bytes.Cut(record, []byte{'\t'})
			links = append(links, string(path))
		}
	}}
	r := &Repo{Dir: top}
	_, err := r.execGitEnv(context.Background(), nil, &entries, env, gitQuick, staticArgv("ls-files", "-s", "-z")...)
	if err != nil {
		return fmt.Errorf("cannot list the submodules of %s: %w", top, err)
	}
	for _, path := range links {
		dir := filepath.Join(top, path)
		entry := filepath.Join(dir, ".git")
		fi, err := os.Lstat(entry)
		if err != nil || !fi.IsDir() {
			// A repository can appear here, or the file name another one.
			o.watch(entry)
		}
		if err != nil {
			continue
		}
		gitDir := gitDirOf(dir)
		err = o.read(dir, gitDir, dir, nested)
		if failed, ok := errors.AsType[*exec.ExitError](err); ok && failed.Exited() {
			o.inSubmodule, o.unread = true, true
		} else if err != nil {
			return err
		}
		o.readModules(filepath.Join(gitDir, "modules"))
	}
	return nil
}

func (o *overlay) mayListSubmodules(index string) bool {
	return o.namesFormat || mayHoldSubmodules(index)
}

// mayHoldSubmodules reports whether the index file could list a submodule. The
// listing readSubmodules asks git for is as long as the tree, so it is only
// made when an entry is no file, and whenever git could find entries this does
// not see: in a version with compressed names, behind an extension that leaves
// entries out (split, sparse) or says where they are (EOIE), or in a file that
// is not laid out as git writes it. Object names are taken for SHA-1.
func mayHoldSubmodules(index string) bool {
	f, fi, err := safefile.OpenRead(index)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist) // without one nothing is tracked
	}
	defer f.Close()
	const sum = 20
	// Git looks for EOIE at this offset, inside another extension or not.
	var eoie [4]byte
	if _, err := f.ReadAt(eoie[:], fi.Size()-sum-32); err != nil || string(eoie[:]) == "EOIE" {
		return true
	}
	br := bufio.NewReaderSize(f, 16<<10)
	head, err := br.Peek(12)
	if err != nil || string(head[:7]) != "DIRC\x00\x00\x00" || head[7] != 2 && head[7] != 3 {
		return true
	}
	entries := binary.BigEndian.Uint32(head[8:])
	_, _ = br.Discard(12)
	left := fi.Size() - 12
	for range entries {
		// 40 bytes of stat with the mode at 24, the object name, the flags.
		const fixed = 40 + sum + 2
		entry, err := br.Peek(fixed)
		if err != nil || !isFileMode(binary.BigEndian.Uint32(entry[24:])) {
			return true
		}
		flags := binary.BigEndian.Uint16(entry[40+sum:])
		size := fixed + int(flags&0xfff)
		if flags&0xfff == 0xfff {
			return true // a name too long for the field
		}
		if flags&0x4000 != 0 {
			size += 2 // more flags
		}
		size = (size + 8) &^ 7
		if _, err := br.Discard(size); err != nil {
			return true
		}
		left -= int64(size)
	}
	for left > sum {
		ext, err := br.Peek(8)
		if err != nil {
			return true
		}
		switch string(ext[:4]) {
		case "TREE", "REUC", "UNTR", "FSMN": // caches, which add no entry
		default:
			return true
		}
		size := 8 + int64(binary.BigEndian.Uint32(ext[4:]))
		if _, err := br.Discard(int(size)); err != nil {
			return true
		}
		left -= size
	}
	return left != sum
}

// isFileMode reports whether mode is one git gives the index entry of a file or
// a symbolic link. Git takes an entry for a submodule by four bits of its mode,
// whatever the others are.
func isFileMode(mode uint32) bool {
	return mode == 0o100644 || mode == 0o100755 || mode == 0o120000
}

// inModules reports whether the git directory a submodule.<name>.gitdir names
// is where readModules looks, which is where git itself puts them.
func inModules(gitdir string) bool {
	return strings.HasPrefix(filepath.Clean(gitdir), ".git/modules/")
}

// readModules looks for the git directories of submodules in dir, a name with a
// slash in it being a directory further down. One outlives its checkout, and a
// fetch or a pull of a commit that moves the submodule runs git in there.
func (o *overlay) readModules(dir string) {
	_, err := os.Lstat(filepath.Join(dir, "HEAD"))
	holdsRepo := err == nil
	if !holdsRepo {
		o.watch(dir)
	}
	fi, err := os.Lstat(dir)
	switch {
	case err != nil:
	case !fi.IsDir():
		// A link or a file that names a git directory can lead anywhere.
		o.inSubmodule = true
	case holdsRepo:
		o.readAbsorbed(filepath.Join(dir, "config"))
		o.readModules(filepath.Join(dir, "modules"))
	default:
		entries, err := os.ReadDir(dir)
		o.inSubmodule = o.inSubmodule || err != nil
		for _, e := range entries {
			o.readModules(filepath.Join(dir, e.Name()))
		}
	}
}

// readAbsorbed reads the configuration of a submodule, unless it was read from
// its checkout. Git finds no repository in a directory whose core.worktree is
// gone, so the file is listed on its own, and a key that leads to another file
// counts as one that names a program.
func (o *overlay) readAbsorbed(config string) {
	if !o.watch(config) {
		return
	}
	out, err := (*Repo)(nil).execGit(context.Background(), nil, gitQuick,
		staticArgv("config", "--file", config, "--list", "-z")...)
	o.inSubmodule = o.inSubmodule || err != nil
	for entry := range strings.SplitSeq(string(out), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		_, program := inert(key)
		switch plainKey(key) {
		case "include.path", "includeif.path", "extensions.worktreeconfig":
			program = true
		case "submodule.gitdir":
			program = !inModules(value)
		}
		o.inSubmodule = o.inSubmodule || program
	}
}

// records hands each record of a `-z` listing to do as it is written, for one
// that is as long as the tree.
type records struct {
	do   func(record []byte)
	held []byte
}

func (r *records) Write(p []byte) (int, error) {
	n := len(p)
	for {
		record, rest, ok := bytes.Cut(p, nulByte)
		r.held = append(r.held, record...)
		if !ok {
			return n, nil
		}
		r.do(r.held)
		r.held, p = r.held[:0], rest
	}
}

// configEntries is everything git reads as configuration in dir, included
// files too, in the order it reads them. byEnv says this git takes settings
// from the environment. env is extra environment for git.
func configEntries(dir string, env []string) (entries []configEntry, byEnv bool, err error) {
	r := &Repo{Dir: dir}
	ctx := context.Background()
	probe := setting{"overlay.probe", "1"}
	out, err := r.execGitEnv(ctx, nil, nil, append(configEnv([]setting{probe}), env...), gitQuick,
		staticArgv("config", "--list", "--show-scope", "--show-origin", "-z")...)
	scoped := true
	if exitsWith(err, 129) {
		// Git before 2.26 does not name scopes, so only the repository's own
		// entries are asked for.
		scoped = false
		out, err = r.execGitEnv(ctx, nil, nil, env, gitQuick,
			staticArgv("config", "--local", "--includes", "--list", "--show-origin", "-z")...)
	}
	if err != nil {
		return nil, false, err
	}
	entries = parseConfigList(string(out), scoped)
	byEnv = slices.ContainsFunc(entries, func(e configEntry) bool {
		return !e.repo && e.setting == probe
	})
	return entries, scoped && byEnv, nil
}

// parseConfigList reads a -z listing of `git config`: the scope when scoped,
// the origin, and "key\nvalue", or the key alone for one set without a value.
func parseConfigList(listing string, scoped bool) (entries []configEntry) {
	fields := strings.Split(listing, "\x00")
	for len(fields) > 2 {
		e := configEntry{repo: true}
		if scoped {
			e.repo = fields[0] == "local" || fields[0] == "worktree"
			fields = fields[1:]
		}
		if path, ok := strings.CutPrefix(fields[0], "file:"); ok {
			e.origin = path
		}
		e.key, e.value, _ = strings.Cut(fields[1], "\n")
		fields = fields[2:]
		entries = append(entries, e)
	}
	return entries
}

// configEnv spells settings as the environment git reads them from, behind any
// the operator exported the same way. They stay off the command line, which
// every user of the machine can read: a credential helper can hold a token.
func configEnv(settings []setting) []string {
	n, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	n = max(n, 0)
	env := make([]string, 0, 2*len(settings)+1)
	for _, s := range settings {
		i := strconv.Itoa(n)
		env = append(env, "GIT_CONFIG_KEY_"+i+"="+s.key, "GIT_CONFIG_VALUE_"+i+"="+s.value)
		n++
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(n))
}
