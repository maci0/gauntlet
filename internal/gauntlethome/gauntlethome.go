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
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/safefile"
)

// Dir returns the absolute state root and whether that root is usable.
//
// GAUNTLET_HOME names it when set to anything but whitespace. Otherwise it is
// $XDG_STATE_HOME/gauntlet, or $HOME/.local/state/gauntlet when that variable
// is not absolute (the XDG spec says to ignore a relative one). A tree still at
// $HOME/.gauntlet, where the root lived before, is the root for as long as the
// new one is not there, so a move Migrate could not make leaves the history in
// use rather than hidden.
//
// The two sources never stand in for each other: a GAUNTLET_HOME naming
// something that is not a directory is refused rather than answered from $HOME,
// because a mistyped variable should not look like a working setup. A root that
// does not exist yet is usable, since the journal creates it on first write.
// One that cannot be stat-ed (a permission, a symlink loop) is not, because an
// agents.json read from there would let the reviewed tree define its own
// agents. An unusable root is ".gauntlet" beside the working directory:
// acceptable for the journal, refused for anything carrying executable argv.
func Dir() (string, bool) {
	const unusable = ".gauntlet"
	if h := strings.TrimSpace(os.Getenv("GAUNTLET_HOME")); h != "" {
		// ExpandPath leaves "~" and "~user" alone, since a flag may name a file
		// called that. As the root either would become a directory of that name
		// in the reviewed tree, journaled into while doctor reports it working.
		exp, err := ExpandPath(h)
		if err != nil || strings.TrimSpace(exp) == "" || strings.HasPrefix(exp, "~") {
			return unusable, false
		}
		fi, err := os.Stat(exp)
		if err != nil && !os.IsNotExist(err) || err == nil && !fi.IsDir() {
			return unusable, false
		}
		return absolute(exp), true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return unusable, false
	}
	root := xdgRoot(home)
	legacy := filepath.Join(home, legacyDir)
	if fi, err := os.Lstat(legacy); err == nil && fi.IsDir() {
		if _, err := os.Lstat(root); err != nil {
			return legacy, true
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

// CheckChain reports why MkdirAllPrivateDurable could not create dir, without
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

// walkChain walks dir from the filesystem root down, making what is missing at
// 0700 when create is set and reporting it outermost first; otherwise the first
// missing component ends the walk.
//
// Every component must be a real directory. os.MkdirAll follows a symlink, and
// the root can sit inside the reviewed tree (see Dir), so a repository shipping
// .gauntlet/runs as a link would decide where journals go. Each component is
// checked, made, and opened relative to its parent, which is held open, so
// swapping a checked one for a link redirects nothing. Below a directory that
// can be searched but not read (a 0711 /home) there is nothing to hold, and the
// rest of the walk goes by path.
func walkChain(dir string, create bool) (made []string, err error) {
	abs := absolute(dir)
	if !filepath.IsAbs(abs) {
		return nil, fmt.Errorf("%s: the working directory is unknown", abs)
	}
	const sep = string(filepath.Separator)
	prefix := sep
	parent, err := os.OpenRoot(sep)
	if err != nil && !errors.Is(err, fs.ErrPermission) {
		return nil, err
	}
	defer func() {
		if parent != nil {
			parent.Close()
		}
	}()
	for name := range strings.SplitSeq(abs, sep) {
		if name == "" {
			continue
		}
		path := filepath.Join(prefix, name)
		at, lstat, mkdir := path, os.Lstat, os.Mkdir
		if parent != nil {
			at, lstat, mkdir = name, parent.Lstat, parent.Mkdir
		}
		fi, err := lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				return made, nil
			}
			if err = mkdir(at, 0o700); err == nil {
				made = append(made, path)
			}
			// A concurrent run may have made it first.
			if err == nil || errors.Is(err, fs.ErrExist) {
				fi, err = lstat(at)
			}
		}
		if err != nil {
			return made, fmt.Errorf("%s: %w", path, err)
		}
		if !fi.IsDir() {
			return made, fmt.Errorf("%s is not a real directory", path)
		}
		prefix = path
		if parent == nil {
			continue
		}
		next, err := parent.OpenRoot(name)
		if err != nil && !errors.Is(err, fs.ErrPermission) {
			return made, fmt.Errorf("%s: %w", path, err)
		}
		parent.Close()
		parent = next
	}
	return made, nil
}

// MkdirAllPrivateDurable is os.MkdirAll at 0700 that refuses to create through
// a symlink and syncs what it made.
//
// A synced file is half of a durable write: a power cut can still lose the
// entries that lead to it, so each new directory is synced along with the
// directory that names it. A chain already on disk costs no sync. Failures are
// joined, so every directory that could not be recorded is named.
func MkdirAllPrivateDurable(dir string) error {
	made, err := walkChain(dir, true)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range unrecorded(made) {
		err := safefile.SyncDir(p)
		// A directory this call did not make may allow creating in it but not
		// opening it, and then there is no way to sync it.
		if err != nil && (slices.Contains(made, p) || !errors.Is(err, fs.ErrPermission)) {
			errs = append(errs, fmt.Errorf("%s: cannot record the directory: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

// unrecorded lists the directories to sync, outermost first, once made has been
// created: the parent holding each new entry, and each new directory.
func unrecorded(made []string) []string {
	var dirs []string
	for _, p := range made {
		dirs = append(dirs, filepath.Dir(p), p)
	}
	return slices.Compact(dirs)
}

// absolute resolves p against the working directory, or returns it as given
// when that is unknown.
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
	expanded := os.Expand(p, func(key string) string {
		v, ok := os.LookupEnv(key)
		if !ok || v == "" {
			if !slices.Contains(missing, key) {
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
	return safefile.SyncDir(dir)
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
// prefix.
const sweepMinInterval = time.Minute

// sweepSeen holds the last sweep of each directory and prefix.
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
	// A marker past the interval says what no marker says. Dropping those keeps
	// a long-lived process, whose checkpoint prefixes each name a run, from
	// holding one per run.
	maps.DeleteFunc(sweepSeen.last, func(_ string, t time.Time) bool { return now.Sub(t) >= sweepMinInterval })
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
		err = errors.Join(safefile.SyncDir(filepath.Dir(to)), safefile.SyncDir(home))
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
