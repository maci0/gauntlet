// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/safefile"
)

// stateEnv names the handoff file passed to the reloaded process.
const stateEnv = "GAUNTLET_STATE"

// fingerprint identifies one build of the executable on disk.
type fingerprint struct {
	inode uint64
	size  int64
	mtime time.Time
}

func (f fingerprint) valid() bool { return f.size > 0 }

// same reports whether two stats describe one file. The times are compared
// with Equal because == includes the Location, so one instant in two zones
// would look like a new binary.
func (f fingerprint) same(o fingerprint) bool {
	return f.inode == o.inode && f.size == o.size && f.mtime.Equal(o.mtime)
}

func stat(path string) (fingerprint, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return fingerprint{}, err
	}
	var ino uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino = st.Ino
	}
	return fingerprint{inode: ino, size: fi.Size(), mtime: fi.ModTime()}, nil
}

// Watcher notices when the running executable is replaced on disk. It polls:
// one stat every few seconds, and a missed change only waits for the next
// tick.
type Watcher struct {
	path   string
	every  time.Duration
	Change <-chan string // receives the executable path once it changes
}

// image is the running executable as its first reader found it on disk.
type image struct {
	path string
	base fingerprint
	err  error
}

var running = sync.OnceValue(func() (img image) {
	if img.path, img.err = os.Executable(); img.err != nil {
		return img
	}
	if resolved, err := filepath.EvalSymlinks(img.path); err == nil {
		img.path = resolved
	}
	img.base, img.err = stat(img.path)
	return img
})

// Remember notes what the executable looks like now, for a Watch that starts
// later to compare with: a binary replaced in between is a change too.
func Remember() { running() }

// Watch starts watching the current executable. A zero interval means 5s.
func Watch(ctx context.Context, every time.Duration) (*Watcher, error) {
	img := running()
	if img.err != nil {
		return nil, img.err
	}
	if every <= 0 {
		every = 5 * time.Second
	}
	ch := make(chan string, 1)
	w := &Watcher{path: img.path, every: every, Change: ch}
	go w.run(ctx, ch, img.base)
	return w, nil
}

func (w *Watcher) run(ctx context.Context, ch chan<- string, base fingerprint) {
	defer close(ch)
	t := time.NewTicker(w.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cur, err := stat(w.path)
			if err != nil || !cur.valid() {
				continue // mid-rename: the next tick sees the new file
			}
			if cur.same(base) {
				continue
			}
			// Require a second, equal reading: a file caught mid-rename
			// comes back different or missing. That proves only that it has
			// settled; the writers here (self-update, go build) rename whole
			// files into place.
			settled, err := stat(w.path)
			if err != nil || !settled.same(cur) {
				continue
			}
			select {
			case ch <- w.path:
			default:
			}
			return
		}
	}
}

// SaveState writes the handoff blob the reloaded process picks up, and
// returns its path. The write is atomic, so a kill leaves the previous state
// or none: the successor exits on a torn blob. Handoffs past the retention
// window belong to a reload that died before its exec and are swept here.
//
// dir is made absolute first. The state root degrades to a relative
// ".gauntlet" when neither GAUNTLET_HOME nor HOME yields one, and LoadState
// refuses a relative path, by which time this process has already released
// its locks.
func SaveState(dir, runID string, v any) (string, error) {
	if dir == "" {
		return "", errors.New("no usable state directory for the handoff")
	}
	if runID == "" || runID == "." || strings.ContainsAny(runID, "/\\") || strings.Contains(runID, "..") {
		return "", errors.New("invalid run id for state")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("cannot resolve the reload state dir %q: %w", dir, err)
	}
	dir = abs
	if err := gauntlethome.MkdirAllPrivateDurable(dir); err != nil {
		return "", err
	}
	// Every regular file in dir is a handoff or the temp of one that died
	// mid-write.
	gauntlethome.SweepStaleTemps(dir, "", gauntlethome.StaleTempAge, nil)
	path := filepath.Join(dir, runID+".json")
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if err := gauntlethome.WriteFileAtomic(dir, "."+runID+".json-", path, data); err != nil {
		return "", err
	}
	return path, nil
}

// maxHandoffBytes bounds the handoff that is read; a real one is a few
// kilobytes.
const maxHandoffBytes = 16 << 20

// LoadState reads and removes the handoff blob named by GAUNTLET_STATE.
//
// ok is true only when a handoff was parsed. A normal start has none and
// returns (false, nil). When the environment names a file that cannot be
// read or parsed, it returns an error: the successor must not treat that as
// a fresh start, which would re-run finished reviews under a new run id.
func LoadState(v any) (ok bool, err error) {
	path := gauntlethome.Relocated(os.Getenv(stateEnv))
	if path == "" {
		return false, nil
	}
	if !strings.HasSuffix(path, ".json") {
		return false, fmt.Errorf("reload handoff %s: invalid state file extension", path)
	}
	if !filepath.IsAbs(path) {
		return false, fmt.Errorf("reload handoff %s: path must be absolute", path)
	}
	if path != filepath.Clean(path) {
		return false, fmt.Errorf("reload handoff %s: path is not clean", path)
	}
	// safefile.OpenRead refuses a symlink, a FIFO, or a device in the open
	// itself, so the reviewed repository cannot win a race by swapping one
	// into the name. A refusal leaves the file where it is: LoadState drops
	// only what it read.
	f, _, err := safefile.OpenRead(path)
	if err != nil {
		return false, fmt.Errorf("reload handoff %s: %w", path, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxHandoffBytes+1))
	if cerr := f.Close(); readErr == nil {
		readErr = cerr
	}
	// Read once, then drop it: a stale handoff must not resurrect old
	// counters on the next manual start. The variable goes with it, or every
	// child would inherit it and fail to start on the missing file.
	dropErr := errors.Join(DropState(path), os.Unsetenv(stateEnv))
	if readErr != nil {
		return false, fmt.Errorf("reload handoff %s: %w", path, readErr)
	}
	if dropErr != nil {
		return false, dropErr
	}
	if len(data) > maxHandoffBytes {
		return false, fmt.Errorf("reload handoff %s exceeds %d bytes", path, maxHandoffBytes)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("reload handoff %s: %w", path, err)
	}
	return true, nil
}

// DropState removes a handoff durably: one LoadState consumed, or one
// written for a successor that will never start. The unlink is synced and
// its failure reported, because a handoff that comes back after a power cut
// resumes a run that already finished. A file another process dropped first,
// or a directory that never was, is no failure.
func DropState(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reload handoff %s: cannot drop it: %w", path, err)
	}
	if err := safefile.SyncDir(filepath.Dir(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reload handoff %s: cannot record its removal: %w", path, err)
	}
	return nil
}

// Reexec replaces this process with the binary at path, adding the handoff
// file to the environment. execve, not fork: the pid, the terminal, and the
// exit status stay, so a supervisor or a shell job sees one process.
func Reexec(path, statePath string, args []string) error {
	if path == "" {
		return errors.New("no executable to reload")
	}
	filtered := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, stateEnv+"=")
	})
	if statePath != "" {
		filtered = append(filtered, stateEnv+"="+statePath)
	}
	// args are the ones this process is running, not the ones it was typed
	// with: otherwise a run composed by the launcher would reopen the
	// launcher, and a `--suggest` run would ask an agent to choose again.
	argv := append([]string{path}, args...)
	if err := syscall.Exec(path, argv, filtered); err != nil {
		return fmt.Errorf("exec %s: %w", path, err)
	}
	return nil // unreachable on success
}
