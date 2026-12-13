// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gauntlethome resolves the root of gauntlet's state tree: the
// directory holding the run journal, the hot-reload handoff files, and
// agents.json. Every consumer of that root resolves it here, so two
// copies of the rule cannot drift apart.
package gauntlethome

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Dir returns the state root and whether that root is usable.
//
// Precedence: GAUNTLET_HOME when set to anything non-empty, else the XDG state
// directory: $XDG_STATE_HOME/gauntlet when that variable is absolute (the spec
// says to ignore a relative one), else $HOME/.local/state/gauntlet. A tree
// still at $HOME/.gauntlet, where the root lived before, is the root for as
// long as the new one is not there, so a move Migrate could not make leaves
// the history in use rather than hidden.
// A GAUNTLET_HOME that is not already absolute is resolved against the
// working directory once, here, so every later read of the root agrees no
// matter where in the process it happens.
//
// The boolean is false whenever the source it took yields no usable root, with
// no fallback to the other one: a GAUNTLET_HOME naming something that is not a
// directory is refused rather than quietly answered from $HOME, because a
// mistyped variable should not look like a working setup. Only an unset or
// whitespace-only GAUNTLET_HOME falls through to HOME, and there the false
// answer means HOME itself yielded nothing. A root that does not exist yet is
// still a usable root: the journal creates it on first write. A root that
// exists but cannot be stat-ed, behind a permission this process does not hold
// or a symlink loop, is not: it is neither absent nor a directory, and a
// definitions file read from there would let the reviewed tree define its own
// agents, which is what the boolean exists to refuse. Dir then degrades to
// ".gauntlet" beside the working directory, acceptable for the journal (nothing
// it writes is load-bearing) and refused for anything carrying executable argv.
//
// The answer is memoized on its three environment inputs (GAUNTLET_HOME,
// XDG_STATE_HOME, HOME) plus the working directory, which a relative
// GAUNTLET_HOME resolves against. Dir is taken for every state read: the
// journal resolves the root per index commit, per quarantine move, and per
// lock path, and the resolution is a stat (GAUNTLET_HOME), two Lstats
// (legacy-root probe), an env expansion, and an absolute-path clean. Memoizing
// on the inputs keeps a run's common case to three Getenv calls and compares —
// no stat, no expansion, no allocation — while any input change re-resolves
// exactly as before. Two inputs a key cannot see are handled explicitly:
// a GAUNTLET_HOME naming another variable ($BASE/root) resolves through that
// variable, so the memo is bypassed whenever GAUNTLET_HOME names one — an
// env-only key would answer a changed $BASE with the old root — and the
// filesystem itself (a legacy tree appearing, or the root being removed,
// mid-process) is the one the process creates at startup: Migrate runs
// before any first read in main, and clears the memo when it moves the tree,
// so the next read re-resolves. A root created by another process after this
// one's first Dir read is not picked up until restart, whereas the journal's
// next write creates the chain under the already-resolved root either way, so
// no write lands somewhere else.
var dirMemo struct {
	mu       sync.Mutex
	warm     bool
	gauntlet string
	xdg      string
	home     string
	cwd      string
	result   string
	ok       bool
}

// Dir resolves the state root. See the dirMemo comment below for the precedence, refusal, and memoization rules. (The memo comment sits above the var it describes.)
func Dir() (string, bool) {
	gauntletHome := os.Getenv("GAUNTLET_HOME")
	if strings.Contains(gauntletHome, "$") {
		return resolveDir()
	}
	xdg := os.Getenv("XDG_STATE_HOME")
	home, _ := os.UserHomeDir()
	// Getwd is a syscall on every memoized read, and it only feeds the key
	// when a relative GAUNTLET_HOME resolves against it: an absolute one,
	// a ~ one (expanded from HOME), and no GAUNTLET_HOME at all (XDG/HOME)
	// resolve cwd-independently, so "" stands in for the key there and a
	// chdir between such reads still hits. A key stored under "" never
	// matches a needed cwd, and vice versa, so the miss re-resolves.
	cwd := ""
	if t := strings.TrimSpace(gauntletHome); t != "" && !filepath.IsAbs(t) && !strings.HasPrefix(t, "~") {
		// A failed Getwd leaves cwd empty, which strings share with the
		// cwd-independent resolutions: a memo stored under "" would then
		// answer a later relative-GAUNTLET_HOME read from a different
		// (unknown) directory as that earlier one. Skip the memo read and
		// the store on that failure; resolveDir still resolves the value
		// against whatever Getwd does inside filepath.Abs.
		if c, err := os.Getwd(); err == nil {
			cwd = c
		} else {
			return resolveDir()
		}
	}
	dirMemo.mu.Lock()
	if dirMemo.warm && gauntletHome == dirMemo.gauntlet && xdg == dirMemo.xdg &&
		home == dirMemo.home && cwd == dirMemo.cwd {
		result, ok := dirMemo.result, dirMemo.ok
		dirMemo.mu.Unlock()
		return result, ok
	}
	dirMemo.mu.Unlock()
	result, ok := resolveDir()
	dirMemo.mu.Lock()
	dirMemo.warm = true
	dirMemo.gauntlet, dirMemo.xdg, dirMemo.home, dirMemo.cwd = gauntletHome, xdg, home, cwd
	dirMemo.result, dirMemo.ok = result, ok
	dirMemo.mu.Unlock()
	return result, ok
}

func resolveDir() (string, bool) {
	if h := strings.TrimSpace(os.Getenv("GAUNTLET_HOME")); h != "" {
		if exp, err := ExpandPath(h); err == nil && strings.TrimSpace(exp) != "" {
			// A bare "~" is a value ExpandPath deliberately leaves alone,
			// because for a flag that names a file it might be a directory
			// actually called "~". For the state root it cannot be: the
			// absolute() below would turn it into a literal directory named
			// "~" beside the working directory, and a run journals, takes
			// locks and drops handoff files there while `gauntlet doctor`
			// reports a working setup. The one spelling that means HOME is
			// GAUNTLET_HOME=~/..., which ExpandPath resolves; "~user" names
			// another account's home and is refused with it rather than
			// becoming a directory called that.
			if strings.HasPrefix(exp, "~") {
				return ".gauntlet", false
			}
			switch fi, err := os.Stat(exp); {
			case err != nil && !os.IsNotExist(err):
				return ".gauntlet", false
			case err == nil && !fi.IsDir():
				return ".gauntlet", false
			}
			return absolute(exp), true
		}
		return ".gauntlet", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".gauntlet", false
	}
	root := xdgRoot(home)
	if fi, err := os.Lstat(filepath.Join(home, legacyDir)); err == nil && fi.IsDir() {
		if _, err := os.Lstat(root); err != nil {
			return filepath.Join(home, legacyDir), true
		}
	}
	return root, true
}

// StateDir is the state root's "state" subdirectory, where the hot-reload
// handoff files live. The layout of the tree belongs here beside the resolver
// of its root, so a caller writing a handoff does not reach through the
// journal for a path the journal does not own.
//
// An unusable root yields the empty string rather than Dir's relative
// fallback: a handoff is load-bearing (a successor without one restarts the
// run), so it must fail to be written instead of landing in a .gauntlet
// beside the working directory, which in a run is the reviewed tree.
func StateDir() string {
	root, ok := Dir()
	if !ok {
		return ""
	}
	return filepath.Join(root, "state")
}

// MkdirAllPrivate is os.MkdirAll at 0700 that refuses to create through a
// symlink.
//
// os.MkdirAll follows a link at any component, and the state root can sit
// inside the reviewed tree: Dir degrades to ".gauntlet" beside the working
// directory when GAUNTLET_HOME names nothing usable and there is no usable
// HOME. A repository that ships .gauntlet/runs or .gauntlet/pruned as a
// symlink therefore decides where the journal's quarantine rename moves files
// to, and the 0700 below applies only to components this call creates, so a
// planted directory also keeps whatever mode it was given. Every existing
// component must be a real directory, checked on the directory the walk
// already holds open (see walkChain), so a component swapped for a symlink
// after the check is not created through either.
func MkdirAllPrivate(dir string) error {
	return mkdirAllPrivateOnly(dir)
}

// mkdirAllPrivateOnly is the unexported form of MkdirAllPrivate.
func mkdirAllPrivateOnly(dir string) error {
	_, err := mkdirAllPrivate(dir)
	return err
}

// CheckChain reports why mkdirAllPrivateOnly could not create dir, without
// creating any part of it.
//
// The state root being writable says nothing about the chain below it, and
// every journal, quarantine shard, and checkpoint is created through
// MkdirAllPrivateDurable. A runs/ or pruned/ shipped as a symlink refuses
// every journal write while a plain create in the root still succeeds, and so
// does a root reached through a symlinked ancestor: /var on macOS, or a home
// directory that is a link. Nothing about that shows up until a run cannot
// journal, and a run reports a journal it could not write as one warning line
// that scrolls past mid-run, so the tree quietly stops recording.
//
// The first component that does not exist ends the walk: everything below it
// is made by the caller, and a stat below a missing directory cannot say
// anything about what will be created there.
func CheckChain(dir string) error {
	_, err := walkChain(dir, false)
	return err
}

// walkChain walks dir's components from the filesystem root down, holding
// each directory open before moving to the next. The held os.Root anchors
// the walk: the next component is statted, created, and opened relative to
// the directory already verified, never by its full path, so a concurrent
// rename of a verified component cannot redirect the creation below it —
// the path-based Lstat-then-Mkdir this replaces could be slipped between
// the check and the create. A component that is not a real directory — a
// symlink included, since Root.Lstat does not follow one — refuses the
// walk. With create false the first missing component ends the walk;
// with create true missing components are made at 0700 under the held
// parent and reported outermost first.
func walkChain(dir string, create bool) (made []string, err error) {
	abs := absolute(filepath.Clean(dir))
	vol := filepath.VolumeName(abs)
	if vol != "" {
		return nil, fmt.Errorf("%s is not a real directory", abs)
	}
	rel, rerr := filepath.Rel(string(filepath.Separator), abs)
	if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s is not a real directory", abs)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	root, err := os.OpenRoot(string(filepath.Separator))
	if err != nil {
		return walkChainByPath(abs, create)
	}
	// The loop below closes each superseded root itself and defers only
	// the final one, so an explicit close per descent, not a defer per
	// iteration, keeps one handle held however deep the chain runs.
	defer func() { root.Close() }()
	prefix := string(filepath.Separator)
	for _, name := range parts {
		if name == "" || name == "." {
			continue
		}
		prefix = filepath.Join(prefix, name)
		fi, serr := root.Lstat(name)
		switch {
		case serr != nil && !errors.Is(serr, fs.ErrNotExist):
			return made, fmt.Errorf("%s: %w", prefix, serr)
		case serr == nil && !fi.IsDir():
			return made, fmt.Errorf("%s is not a real directory", prefix)
		case serr != nil:
			// Missing under the held parent: checked callers stop
			// here, creating callers make it under the same parent.
			if !create {
				return made, nil
			}
			if merr := root.Mkdir(name, 0o700); merr != nil {
				if !errors.Is(merr, fs.ErrExist) {
					return made, fmt.Errorf("%s: %w", prefix, merr)
				}
				// A concurrent creator won the mkdir: the name is
				// re-statted below like any existing component,
				// and creation by another gauntlet process is
				// this call's parent chain, not an attack.
				fi, serr = root.Lstat(name)
				if serr != nil {
					return made, fmt.Errorf("%s: %w", prefix, serr)
				}
				if !fi.IsDir() {
					return made, fmt.Errorf("%s is not a real directory", prefix)
				}
			} else {
				// Mkdir succeeding under the held parent proves the
				// new component is a directory this call made: no
				// second stat can say more, and the common case
				// (a fresh state tree, or Open's per-run shard)
				// pays one syscall per created component, not two.
				made = append(made, prefix)
			}
		}
		next, oerr := root.OpenRoot(name)
		if oerr != nil {
			return made, fmt.Errorf("%s: %w", prefix, oerr)
		}
		root.Close()
		root = next
	}
	return made, nil
}

// walkChainByPath is walkChain for a platform whose os.Root cannot be
// opened at the filesystem root. It keeps the lstat-before-mkdir refusal
// and gives up the held-directory anchor, so the check-then-create window
// it leaves is the documented cost of a platform with no fd-relative
// walk; Linux and macOS, the only platforms this tool runs on, take the
// anchored walk.
func walkChainByPath(abs string, create bool) ([]string, error) {
	var made []string
	for _, p := range chainComponents(abs) {
		fi, err := os.Lstat(p)
		switch {
		case err == nil:
			if !fi.IsDir() {
				return made, fmt.Errorf("%s is not a real directory", p)
			}
			continue
		case !errors.Is(err, fs.ErrNotExist):
			return made, err
		}
		if !create {
			return made, nil
		}
		if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return made, err
		}
		made = append(made, p)
	}
	return made, nil
}

// chainComponents is the components of dir from the filesystem root down to
// dir itself, which is the order both the creation and the check walk them
// in: a component is checked before anything below it is made.
func chainComponents(dir string) []string {
	dir = filepath.Clean(dir)
	var stack []string
	for p := dir; ; p = filepath.Dir(p) {
		stack = append(stack, p)
		if parent := filepath.Dir(p); parent == p {
			break
		}
	}
	slices.Reverse(stack)
	return stack
}

// mkdirAllPrivate creates dir's chain, reporting the components it made
// outermost first, which is what MkdirAllPrivateDurable syncs.
func mkdirAllPrivate(dir string) ([]string, error) {
	return walkChain(dir, true)
}

// MkdirAllPrivateDurable is mkdirAllPrivateOnly plus a sync of every directory this
// call created.
//
// A synced file is only half of a durable write: the entries naming it live in
// the parent directory, and a power cut between the two loses what the caller
// was told is on disk. mkdirAllPrivateOnly returns having created the components
// without recording any of them, so a caller that syncs the leaf alone has
// synced a directory its parent does not yet name: runs/<shard>/ holds a
// journal whose ancestors a reboot may not know about. The components are
// synced outermost last, so the chain is recorded from the top down and a cut
// leaves directories a later run recreates rather than an entry nothing can
// reach.
//
// The sync failures join rather than stopping at the first, so one unwritable
// component reports instead of the next taking over as the error. A component
// that already existed is not synced: recording it says nothing about this
// write, and a state root holding a year of runs would pay a syscall per
// existing directory on every append.
func MkdirAllPrivateDurable(dir string) error {
	made, err := mkdirAllPrivate(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range made {
		if err := SyncDir(p); err != nil {
			errs = append(errs, fmt.Errorf("%s: cannot record the directory: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

// absolute resolves p against the working directory. If the working directory
// cannot be determined, p passes through unchanged rather than failing a path
// that may well be fine: filepath.Abs only fails when Getwd fails, and the
// callers that treat the result as a state root (resolveDir, walkChain) then
// re-resolve per call rather than memoizing under an empty cwd (Dir above),
// so a deleted cwd misresolves for that call alone instead of pinning a
// wrong root for the process.
func absolute(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

// ExpandPath expands $VARIABLES and a leading ~ in a user-supplied path.
//
// Every flag or file entry that takes a directory or file from the user goes
// through this one function, so --dir, --dirs, --log, --prompt-dir, and
// --bin all expand the same way. A bare "~" or "~user" is left alone: only
// "~/..." names something under HOME.
//
// A $VAR or ${VAR} whose environment variable is unset or empty is an error:
// replacing it with nothing would turn --dir $TYPO into the current
// directory, --prompt-dir $TYPO into the bundled prompts, and --log $TYPO
// into a silently dropped log. A leading ~/ with no usable HOME is the same
// class of miss: the path would otherwise be taken relative to cwd.
func ExpandPath(p string) (string, error) {
	var missing []string
	// seen stays nil until the first miss: most expansions name no missing
	// variable (many name none at all), and an empty map per call is one
	// allocation on a path gauntlethome.Dir takes for every state read.
	var seen map[string]bool
	expanded := os.Expand(p, func(key string) string {
		v, ok := os.LookupEnv(key)
		if !ok || v == "" {
			if seen == nil {
				seen = map[string]bool{}
			}
			if !seen[key] {
				seen[key] = true
				missing = append(missing, key)
			}
			return ""
		}
		return v
	})
	if len(missing) == 1 {
		return "", fmt.Errorf("environment variable %s is unset or empty", missing[0])
	}
	if len(missing) > 1 {
		return "", fmt.Errorf("environment variables %s are unset or empty", strings.Join(missing, ", "))
	}
	after, ok := strings.CutPrefix(expanded, "~"+string(os.PathSeparator))
	if !ok {
		return expanded, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot expand ~: home directory is unknown")
	}
	return filepath.Join(home, after), nil
}

// SyncDir flushes a directory entry change (a file created, or a rename that
// replaced one) to stable storage. The state tree's writes are rename-based,
// and a synced temp file is only half of that: without the directory sync the
// rename itself is lost to a power cut, so the state the caller just made
// durable is not there after a reboot.
//
// A kernel that refuses to sync a directory at all reports EINVAL or ENOTSUP;
// there is no entry to flush there and the file contents are already synced,
// so those two are not failures. Every other error is reported.
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		return nil
	}
	return err
}

// StaleTempAge is how old a leftover temp file beside a rename-based write
// must be before the next write removes it. The window that creates one
// closes when the process does, so anything a day old belongs to a write that
// never finished; the age keeps a concurrent writer's in-flight file safe.
const StaleTempAge = 24 * time.Hour

// WriteFileAtomic writes data to path atomically: see WriteStreamAtomic,
// which also syncs dir so the rename itself survives a power cut. Callers
// whose write is itself a durability claim, a checkpoint or a reload
// handoff, already sync the directory after this returns; WriteStreamAtomic
// does it too, so a caller that trusts "atomic" is not silently trusting a
// rename the next boot may not remember.
func WriteFileAtomic(dir, prefix, path string, data []byte) error {
	return WriteStreamAtomic(dir, prefix, path, 0, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// WriteStreamAtomic writes what write emits to a temp file in dir named by
// prefix, syncs it, and renames it over path, then syncs dir so the rename
// itself is durable. The temp file is removed if anything fails and the
// rename never happens, so a reader sees either the previous file or the
// whole new one, never a truncated one. A non-zero perm is applied to the
// temp file before the rename; zero keeps the mode CreateTemp chose.
func WriteStreamAtomic(dir, prefix, path string, perm os.FileMode, write func(io.Writer) error) error {
	tmp, err := NewTempFile(dir, prefix, nil)
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(name) // no-op once the rename succeeded
	}()
	if perm != 0 {
		if err := tmp.Chmod(perm); err != nil {
			return err
		}
	}
	w := bufio.NewWriter(tmp)
	if err := write(w); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	return SyncDir(dir)
}

// NewTempFile creates a temp file in dir whose name starts with prefix, after
// removing the leftovers there older than StaleTempAge that start with the same
// prefix. The sweep and the new file take one prefix because a caller that
// spells both has to keep them equal: a file created under a prefix the sweep
// does not look for is a leftover nothing will ever remove.
//
// now is the clock the cutoff is measured against, nil meaning time.Now, as in
// SweepStaleTemps.
//
// The sweep is throttled per directory and prefix: it scans the whole
// directory, so running it on every write makes each atomic write O(dir
// size). A temp
// must be a day old before it is swept, so a minute between sweeps removes
// nothing later than that bound by more than a minute.
func NewTempFile(dir, prefix string, now func() time.Time) (*os.File, error) {
	if now == nil {
		now = time.Now
	}
	if sweepDue(dir, prefix, now()) {
		SweepStaleTemps(dir, prefix, StaleTempAge, now)
	}
	return os.CreateTemp(dir, prefix+"*")
}

// sweepMinInterval bounds how often NewTempFile rescans a directory for one
// prefix. Entries per distinct dir+prefix are few in production (the state
// root and a handful of prefixes).
const sweepMinInterval = time.Minute

// sweepSeenMax bounds sweepSeen.last: dir+prefix pairs are few in
// production, but a caller handing distinct dirs per write would grow the
// throttle map without bound for the life of the process. Past the cap the
// oldest marker is dropped; losing it only re-arms that pair's throttle.
const sweepSeenMax = 64

var sweepSeen = struct {
	sync.Mutex
	last map[string]time.Time
}{last: make(map[string]time.Time)}

func sweepDue(dir, prefix string, now time.Time) bool {
	key := dir + "\x00" + prefix
	sweepSeen.Lock()
	defer sweepSeen.Unlock()
	// A clock behind the last sweep (a replayed or injected clock, a
	// stepped wall clock) reads as a negative interval: refuse it as
	// not due and leave the marker, so the interval still measures
	// from the last real sweep instead of re-arming from the past and
	// sweeping on every write until the clock passes the marker.
	if t, ok := sweepSeen.last[key]; ok && now.Sub(t) < sweepMinInterval {
		return false
	}
	if _, ok := sweepSeen.last[key]; !ok && len(sweepSeen.last) >= sweepSeenMax {
		var oldest string
		var oldestT time.Time
		for k, t := range sweepSeen.last {
			if oldest == "" || t.Before(oldestT) {
				oldest, oldestT = k, t
			}
		}
		delete(sweepSeen.last, oldest)
	}
	sweepSeen.last[key] = now
	return true
}

// SweepStaleTemps removes regular files in dir matching prefix whose modification
// time is older than age. Best effort: failures are ignored.
//
// now is the clock the cutoff is measured against, nil meaning time.Now. The
// cutoff is the one decision here that depends on when the sweep runs, so a
// caller that owns a clock passes it and the sweep boundary is reproducible
// from that clock alone rather than from when it happened to run.
func SweepStaleTemps(dir, prefix string, age time.Duration, now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	// Age is a duration, so a negative one is not a duration either: the
	// cutoff would move into the future and sweep every file the prefix
	// matches, however fresh, where the caller meant "keep everything
	// younger than age". Clamp it to a no-op age that sweeps nothing: a
	// file modified exactly now still survives the After check below, and
	// one modified in the future keeps surviving it too.
	if age < 0 {
		return
	}
	cutoff := now().Add(-age)
	// Streamed, not ReadDir: this runs on every journal index commit, and a
	// state root holding a year of runs pays one entry slice per write for a
	// scan that needs one entry at a time. A missing directory ends the
	// stream with its error, which is the no-op ReadDir's error gave.
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(128)
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			// The mode comes from the stat, not from the directory entry type. A
			// readdir that reports no type (some network and FUSE mounts, and
			// XFS without ftype) makes Go hand back ModeIrregular, which reads as
			// "not a regular file", and the sweep would then never remove
			// anything on a tree whose state root is exactly such a mount: the
			// leftovers accumulate beside the binary forever. Info is the lstat
			// Go already performed for the entry's other fields, so it costs
			// nothing extra where the type is known, and it keeps a symlink out
			// of the way because the link itself is what is stat-ed.
			fi, err := e.Info()
			if err != nil || !fi.Mode().IsRegular() || fi.ModTime().After(cutoff) {
				continue
			}
			_ = os.Remove(filepath.Join(dir, name))
		}
		if err != nil {
			return
		}
	}
}

// legacyDir is the root's name under HOME before it moved to the XDG state
// directory.
const legacyDir = ".gauntlet"

// xdgRoot is the root when GAUNTLET_HOME does not name one.
func xdgRoot(home string) string {
	if base := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(base) {
		return filepath.Join(base, "gauntlet")
	}
	return filepath.Join(home, ".local", "state", "gauntlet")
}

// Source names where Dir took its answer from, for `gauntlet doctor`.
func Source() string {
	root, ok := Dir()
	switch {
	case !ok:
		if strings.TrimSpace(os.Getenv("GAUNTLET_HOME")) != "" {
			return "no usable root: GAUNTLET_HOME names nothing usable, so beside the working directory"
		}
		return "no usable HOME: GAUNTLET_HOME unset and HOME missing, so beside the working directory"
	case strings.TrimSpace(os.Getenv("GAUNTLET_HOME")) != "":
		return "from GAUNTLET_HOME"
	case filepath.IsAbs(os.Getenv("XDG_STATE_HOME")) && root == filepath.Join(os.Getenv("XDG_STATE_HOME"), "gauntlet"):
		return "from XDG_STATE_HOME"
	}
	// The legacy root is under $HOME too, but naming it as the XDG default
	// sends an operator debugging a stale tree to the wrong directory.
	if home, err := os.UserHomeDir(); err == nil && root == filepath.Join(home, legacyDir) {
		return "from $HOME (legacy root)"
	}
	return "from $HOME"
}

// Migrate moves a state tree left at $HOME/.gauntlet to the XDG state
// directory and returns the sentence to show the operator, "" when there was
// nothing to move.
//
// The move is one rename, so a reader finds the whole tree in one place or the
// other, and it replaces nothing but an empty directory. Two trees are not
// merged, and a rename that fails (another filesystem, a parent that cannot be
// created) is not retried as a copy: the old tree is left whole either way,
// and Dir keeps answering with it until the new root exists, which
// MkdirAllPrivateDurable records before the rename. GAUNTLET_HOME set means
// the operator chose the root, so nothing moves. Both parents are synced
// after the rename: without them a power cut loses the rename itself and the
// tree reappears at the old root, which Dir no longer reads once the new root
// exists.
func Migrate() string {
	if strings.TrimSpace(os.Getenv("GAUNTLET_HOME")) != "" {
		return ""
	}
	// The move below changes what Dir answers (its legacy probe keys on the
	// filesystem, which the memo cannot see), so a memo warmed before the
	// move is dropped here: the next Dir re-resolves from the moved tree.
	defer func() {
		dirMemo.mu.Lock()
		dirMemo.warm = false
		dirMemo.mu.Unlock()
	}()
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	from, to := filepath.Join(home, legacyDir), xdgRoot(home)
	if fi, err := os.Lstat(from); err != nil || !fi.IsDir() {
		return ""
	}
	if err = MkdirAllPrivateDurable(filepath.Dir(to)); err == nil {
		err = os.Rename(from, to)
	}
	if err == nil {
		err = errors.Join(SyncDir(filepath.Dir(to)), SyncDir(home))
		if err == nil {
			return fmt.Sprintf("the state tree moved from %s to %s, its XDG location; "+
				"set GAUNTLET_HOME to keep it somewhere else", from, to)
		}
		return fmt.Sprintf("the state tree moved from %s to %s, its XDG location, but the move cannot be recorded: %v; "+
			"set GAUNTLET_HOME to keep it somewhere else", from, to, err)
	}
	// Another process finished the same move between the check and the rename.
	if _, statErr := os.Lstat(from); errors.Is(statErr, fs.ErrNotExist) {
		return ""
	}
	if _, statErr := os.Lstat(to); statErr == nil {
		return fmt.Sprintf("%s is no longer read: the state tree is %s. Move what you still need "+
			"there and remove %s, or set GAUNTLET_HOME=%s to keep using it", from, to, from, from)
	}
	return fmt.Sprintf("cannot move the state tree from %s to %s: %v. It stays in use where it is; "+
		"move it by hand, or set GAUNTLET_HOME=%s to keep it there", from, to, err, from)
}

// Relocated returns where a file named under the pre-XDG root is now: the same
// path under Dir's root when the old one is gone, else path as given. A reload
// handoff written by a predecessor from before the move names the old root.
func Relocated(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	rest, ok := strings.CutPrefix(path, filepath.Join(home, legacyDir)+string(filepath.Separator))
	if !ok {
		return path
	}
	if _, err := os.Lstat(path); err == nil {
		return path
	}
	root, _ := Dir()
	return filepath.Join(root, rest)
}
