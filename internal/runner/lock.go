// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
)

// A lock note is one terminal line, bounded on the way in and on the way out.
// The file sits in the reviewed tree, where an agent could rewrite it, so what
// comes back is untrusted text: one line, stripped before it reaches a
// terminal, and never longer than gauntlet itself would write.
const (
	noteRunes = 120             // what a holder may say
	noteLimit = 4*noteRunes + 8 // its worst case in bytes, plus room for the newline
)

// ErrLocked means another gauntlet holds the lock of this checkout.
var ErrLocked = errors.New("another gauntlet is already running here")

// LockPath is the lock file of the checkout dir is in, or of dir itself outside
// one. A run works on the whole checkout wherever in it the run started: a
// retry resets all of it and a commit step commits all of it.
func LockPath(dir string) string {
	return filepath.Join(cmp.Or(gitx.CheckoutRoot(dir), dir), gitx.LockName)
}

// Lock is an exclusive, advisory lock on one checkout.
type Lock struct {
	mu   sync.Mutex
	fd   int    // -1 once released; guarded by mu
	path string // the heldLocks key; guarded by mu
}

// heldLocks is the locks this process holds, keyed by the lock file's real
// path. flock alone cannot say so: on Linux a lock belongs to the open file
// description, so a second open of the same file conflicts with the first,
// while on macOS it belongs to the process and the second flock call
// converts the lock already held rather than failing. A run that locked one
// tree twice therefore refused to start on one claimed platform and quietly
// carried on with two sets of agents in one tree on the other. The registry is
// what makes Acquire mean the same thing on both.
var heldLocks = struct {
	sync.Mutex
	byPath map[string]bool
}{byPath: map[string]bool{}}

// hold reports whether this process already holds path, and claims it when it
// does not. Release gives it back.
func hold(path string) bool {
	heldLocks.Lock()
	defer heldLocks.Unlock()
	if heldLocks.byPath[path] {
		return true
	}
	heldLocks.byPath[path] = true
	return false
}

func unhold(path string) {
	heldLocks.Lock()
	defer heldLocks.Unlock()
	delete(heldLocks.byPath, path)
}

// Acquire takes the lock at path. The descriptor stays open for the lifetime
// of the process: closing it would release the flock.
//
// O_NOFOLLOW rejects a symlinked lock path and O_NONBLOCK keeps a planted FIFO
// from blocking the open forever; the mode is checked on the descriptor, not
// the path, so the check cannot be raced. O_CLOEXEC keeps the descriptor out
// of agent and git children: Go's fork+exec only closes extra fds that have
// it set, and without it a killed parent leaves the directory locked for as
// long as those children live. The mode is 0o600 because the note names the
// run ID, the review, and the agent CLI, none of which belong to every local
// account, and the reviewed tree decides where the file lands.
func Acquire(path string) (*Lock, error) {
	fd, err := syscall.Open(path,
		syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open lock file %s: %w "+
			"(the lock path must be a creatable regular file)", path, err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		syscall.Close(fd)
		return nil, fmt.Errorf("lock path is not a regular file: %s", path)
	}
	// O_CREAT's mode applies only to a file this call creates, so a lock left
	// behind by an older run keeps whatever mode it was made with. Tighten it
	// on the descriptor, and refuse the lock when it cannot be tightened: a
	// lock file this account could not chmod is one it does not own, and the
	// note written into it would stay world-readable to every other local
	// account. The flock below governs who gets the run; the mode governs
	// who can read the note, and neither failure covers the other's.
	if err := syscall.Fchmod(fd, 0o600); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("cannot restrict lock file %s to its owner: %w", path, err)
	}
	key := gitx.RealPath(path)
	if hold(key) {
		defer syscall.Close(fd)
		return nil, lockedErr(fd, path)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer syscall.Close(fd)
		unhold(key)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, lockedErr(fd, path)
		}
		return nil, err
	}
	// A predecessor that was killed leaves its file behind with its note in
	// it. The flock is gone, so the run it describes is gone too: clear it
	// rather than let a dead run keep answering for this directory.
	// Best effort: a failed clear leaves a stale note, but the flock
	// governs, not the note, and the next Note overwrites from offset 0.
	// Refusing a lock we hold over a cosmetic clear would be worse.
	_ = syscall.Ftruncate(fd, 0)
	return &Lock{fd: fd, path: key}, nil
}

// Note records what the holder is doing now, so the next gauntlet to try this
// directory is told what it is waiting for instead of just that it must wait.
// Best effort: a note that cannot be written costs nothing but the message.
func (l *Lock) Note(text string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fd < 0 {
		return
	}
	line := append([]byte(normalize.Truncate(norm.NFC.String(normalize.Sanitize(text)), noteRunes)), '\n')
	for off := 0; off < len(line); {
		n, err := syscall.Pwrite(l.fd, line[off:], int64(off))
		if err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return
		}
		if n <= 0 {
			return
		}
		off += n
	}
	// A shorter note must not leave the tail of a longer one behind it.
	// Best effort like the write above: if it fails, the tail survives
	// past the newline this note placed, and readNote stops at that
	// newline, so the visible note is still this one.
	_ = syscall.Ftruncate(l.fd, int64(len(line)))
}

// lockedErr builds the refusal for a directory another gauntlet holds,
// naming the holder's note when there is one to read.
func lockedErr(fd int, path string) error {
	if note := readNote(fd); note != "" {
		return fmt.Errorf("%w: %s (lock: %s)", ErrLocked, note, path)
	}
	return fmt.Errorf("%w (lock: %s)", ErrLocked, path)
}

// readNote returns the holder's note, or "" when there is none to read. The
// descriptor is the one just opened, so no second path lookup can be raced.
func readNote(fd int) string {
	buf := make([]byte, noteLimit)
	for {
		n, err := syscall.Pread(fd, buf, 0)
		if err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return ""
		}
		if n <= 0 {
			return ""
		}
		line, _, _ := strings.Cut(string(dropPartialRune(buf[:n])), "\n")
		return normalize.Display(strings.TrimSpace(line))
	}
}

// dropPartialRune trims an incomplete UTF-8 sequence off the end of a read.
// A note this process wrote is whole by construction, but the lock file sits
// in the reviewed tree: an agent can rewrite it, and a read cut at the buffer
// edge or mid-sequence would otherwise decode the fragment as U+FFFD and put
// that replacement character in the "another gauntlet is running here"
// message the next invocation prints.
func dropPartialRune(b []byte) []byte {
	for n := 1; n <= utf8.UTFMax && n <= len(b); n++ {
		i := len(b) - n
		if !utf8.RuneStart(b[i]) {
			continue // a continuation byte: the rune it belongs to starts earlier
		}
		if !utf8.FullRune(b[i:]) {
			return b[:i]
		}
		return b
	}
	return b
}

// Release clears the noted lock file and closes the lock. It is a no-op on
// a nil or already-released lock.
func (l *Lock) Release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fd < 0 {
		return
	}
	fd := l.fd
	l.fd = -1
	// Clear the note and drop the flock before freeing the registry slot:
	// a successor registers the instant the slot frees, and on macOS,
	// where flock is per-process, this process's unlock would otherwise
	// drop the successor's just-acquired lock on the same file.
	_ = syscall.Ftruncate(fd, 0)
	_ = syscall.Flock(fd, syscall.LOCK_UN)
	unhold(l.path)
	_ = syscall.Close(fd)
}
