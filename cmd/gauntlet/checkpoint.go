// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/safefile"
	"github.com/maci0/gauntlet/internal/selfupdate"
)

// checkpoint is what `gauntlet resume` needs to continue a run whose process
// died without a word: an OOM kill, a crashed desktop session, a power cut. It
// is the hot-reload handoff, rewritten after every recorded result and every
// finished loop, plus the command line and the directory the run started in.
// A run that ends on its own (finished, stopped, or interrupted) deletes it,
// so one still on disk belongs to a process that never got the chance.
type checkpoint struct {
	Handoff handoff   `json:"handoff"`
	Argv    []string  `json:"argv"`
	Cwd     string    `json:"cwd"`
	PID     int       `json:"pid"`
	Version string    `json:"version"`
	Updated time.Time `json:"updated"`
}

// maxCheckpointBytes bounds a checkpoint read, for the same reason the handoff
// read is bounded: a legitimate one is a few kilobytes.
const maxCheckpointBytes = 16 << 20

// sanitizedJournaledArgs is journaledArgs made display-safe element by
// element, with a nil argv read as empty so a JSON field never encodes null.
func sanitizedJournaledArgs(args []string) []string {
	argv := journaledArgs(args)
	for i, a := range argv {
		argv[i] = normalize.Sanitize(a)
	}
	if argv == nil {
		argv = []string{}
	}
	return argv
}

// checkpointDir is where checkpoints live: beside the reload handoffs but not
// among them, because SaveState sweeps every regular file in the state dir
// older than a day as a handoff nobody picked up, and a crashed run may wait
// longer than that. The working-directory fallback is refused, as for a
// handoff: a checkpoint carries the argv a resume executes, and that fallback
// sits inside the tree under review, where a repository could plant one.
func checkpointDir() (string, error) {
	root, ok := gauntlethome.Dir()
	if !ok {
		return "", errors.New("no usable state root: set GAUNTLET_HOME to a directory this process can write")
	}
	// Join the root Dir just resolved instead of StateDir(), which resolves
	// it again (a stat, an env expansion, a path clean) on every checkpoint
	// save, read, and listing.
	return filepath.Join(root, "state", "checkpoints"), nil
}

func checkpointPath(runID string) (string, error) {
	if !journal.ValidRunID(runID) {
		return "", fmt.Errorf("%w: %q", journal.ErrInvalidRunID, runID)
	}
	dir, err := checkpointDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, runID+".json"), nil
}

// saveCheckpoint replaces the run's checkpoint atomically and durably: the
// crash it exists for can be a power cut, and a torn or unrecorded file would
// leave the run with nothing to resume from.
func saveCheckpoint(cp checkpoint) error {
	path, err := checkpointPath(cp.Handoff.RunID)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	// The checkpoints dir is created once per run (the first save); after
	// that it exists with private permissions and a durable ancestor chain,
	// so re-creating and re-syncing it on every recorded result — the hot
	// path of a long run — is a path walk plus component joins per save for
	// nothing. Probe it with one stat and only pay the durable mkdir when
	// it is missing or not a directory: MkdirAllPrivateDurable already
	// syncs only the directories it created, so an existing dir needs
	// nothing recorded.
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		if err := gauntlethome.MkdirAllPrivateDurable(dir); err != nil {
			return err
		}
	}
	data, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	// WriteFileAtomic already syncs dir after the rename (WriteStreamAtomic
	// ends in SyncDir), so a second SyncDir here would pay a second fsync
	// to record the same rename.
	return gauntlethome.WriteFileAtomic(dir, "."+cp.Handoff.RunID+".json-", path, data)
}

// dropCheckpoint removes the run's checkpoint once the run has ended on its
// own. A checkpoint that outlived its run would offer to resume work that is
// already done.
func dropCheckpoint(runID string) error {
	path, err := checkpointPath(runID)
	if err != nil {
		return err
	}
	return selfupdate.DropState(path)
}

// readCheckpoint loads one checkpoint, refusing anything but a regular file
// whose recorded run id is the one its name says.
//
// safefile.OpenRead, not os.Lstat followed by os.Open: an Lstat says a
// checkpoint is a regular file at the moment it looked, and the open that
// follows is a separate syscall the reviewed repository can lose a race
// against by swapping in a symlink. os.Open follows it, so the contents
// outside the tree would be read as the argv `gauntlet resume` executes. The
// guarded open carries O_NOFOLLOW into the open itself and refuses a FIFO or
// device in the same place, which is the rule every other repository-planted
// read in this tree already follows.
func readCheckpoint(path string) (checkpoint, error) {
	var cp checkpoint
	f, _, err := safefile.OpenRead(path)
	if err != nil {
		return cp, fmt.Errorf("checkpoint %s: %w", path, err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCheckpointBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return cp, fmt.Errorf("checkpoint %s: %w", path, err)
	}
	if len(data) > maxCheckpointBytes {
		return cp, fmt.Errorf("checkpoint %s exceeds %d bytes", path, maxCheckpointBytes)
	}
	if err := json.Unmarshal(data, &cp); err != nil {
		return cp, fmt.Errorf("checkpoint %s: %w", path, err)
	}
	if want := strings.TrimSuffix(filepath.Base(path), ".json"); cp.Handoff.RunID != want {
		return cp, fmt.Errorf("checkpoint %s records run %q", path, cp.Handoff.RunID)
	}
	return cp, nil
}

// busyDir names a directory of the run that blocks a resume, and why. The lock
// is the authority rather than the recorded pid: a pid gets reused, an flock
// dies with its process. A directory held by some other run blocks a resume
// just the same, so it is reported the same way.
//
// A lock this process cannot take for any reason other than someone else
// holding it is not evidence that no one holds it: the path may be
// unreadable, planted, or the descriptor table may be full, and a resume that
// read that as "idle" would launch a second gauntlet into a tree the first
// still owns. err is that failure, and the caller refuses the resume over it
// while saying which of the two it is, because the two need different things
// of the operator.
//
// The resume caller holds every lock this probe takes until the probe
// ends, so no directory can be claimed between its check and the next
// directory's check; the locks come off before the exec, as doReload's do,
// and the successor's own Acquire is the gate that keeps another run out
// of the tree. A listing only reports state, and releases each probe lock
// as it goes.
func busyDir(cp checkpoint) (string, error) {
	dir, _, err := probeBusy(checkpointDirs(cp), false)
	return dir, err
}

func checkpointDirs(cp checkpoint) []string {
	dirs := make([]string, 0, len(cp.Handoff.Dirs))
	for dir := range cp.Handoff.Dirs {
		dirs = append(dirs, dir)
	}
	return dirs
}

// probeBusy tries the directories in collation order and names the first
// busy one. With holdLocks it keeps each lock it takes until the probe
// ends and returns them for the caller to release; a listing passes false
// and the probe releases each lock as it goes.
func probeBusy(dirs []string, holdLocks bool) (string, []*runner.Lock, error) {
	var held []*runner.Lock
	release := func() {
		for _, lock := range held {
			lock.Release()
		}
	}
	// Collation, not byte order, for the same reason summarizeCheckpoint
	// sorts its listing that way: the directory this names is printed to
	// the operator, and a checkout called "Ökonto" has to be the one the
	// collated listing leads with rather than the one byte order reaches
	// last.
	fuzzy.Sort(dirs)
	for _, dir := range dirs {
		lock, err := runner.Acquire(runner.LockPath(dir))
		if errors.Is(err, runner.ErrLocked) {
			if holdLocks {
				return dir, held, nil
			}
			release()
			return dir, nil, nil
		}
		if err != nil {
			if holdLocks {
				return dir, held, err
			}
			release()
			return dir, nil, err
		}
		if holdLocks {
			held = append(held, lock)
		} else {
			lock.Release()
		}
	}
	return "", held, nil
}

// reexec is the exec a resume ends in, a variable so a test can run the
// successor in-process instead of replacing the test binary.
var reexec = selfupdate.Reexec

// cmdResumeAt lists the runs a crash cut off, or continues one. Continuing is a
// hot reload into this binary from the last checkpoint: the same run id,
// schedule, seed, and carried results, in the directory the run started in,
// with the command line it was started with. With JSON and no id
// the list is one document. With JSON and an id, one object is written
// before the process is replaced; a failed reexec leaves that object on
// stdout and the error on stderr.
func cmdResumeAt(out io.Writer, pal report.Palette, runID string, asJSON bool) int {
	if runID == "" {
		return listCheckpointsAt(out, pal, asJSON)
	}
	path, err := checkpointPath(runID)
	if err != nil {
		return failExit("usage", err.Error())
	}
	cp, err := readCheckpoint(path)
	if errors.Is(err, fs.ErrNotExist) {
		return failExit("not_found", fmt.Sprintf("run %s has no checkpoint: it ended on its own, or never recorded a result (see: gauntlet resume)", runID))
	}
	if err != nil {
		return failExit("failed", err.Error())
	}
	// Keep each probed lock until the probe ends, so no directory can be
	// claimed between its check and the next directory's check; the locks
	// come off again before the exec, as doReload's do, with the successor
	// taking them itself. Another run's lockAll takes directories in
	// schedule order and never blocks on a lock this probe is acquiring
	// briefly: its Acquire refuses rather than waits, so holding an
	// earlier directory while it holds a later one cannot deadlock here.
	busyDirName, heldLocks, lerr := probeBusy(checkpointDirs(cp), true)
	releaseHeld := func() {
		for _, lock := range heldLocks {
			lock.Release()
		}
	}
	defer releaseHeld()
	switch {
	case lerr != nil:
		msg := fmt.Sprintf("run %s cannot resume: cannot tell whether %s is busy: %v",
			runID, normalize.Sanitize(normalize.RedactHome(busyDirName)), lerr)
		fmt.Fprintln(os.Stderr, msg)
		// The same Acquire failure is a failed command everywhere else. Exit
		// 75 would tell a script that another instance holds the lock.
		noteExit("failed", msg, "")
		return exitFail
	case busyDirName != "":
		msg := fmt.Sprintf("run %s cannot resume: a gauntlet is running in %s", runID,
			normalize.Sanitize(normalize.RedactHome(busyDirName)))
		fmt.Fprintln(os.Stderr, msg)
		noteExit("locked", msg, "")
		return exitLocked
	}
	if err := os.Chdir(cp.Cwd); err != nil {
		return failExit("failed", fmt.Sprintf("run %s cannot resume: %v", runID, err))
	}
	h := cp.Handoff
	// Saturate rather than wrap: a checkpoint is readable from a planted
	// file (see readCheckpoint), and Reloads is the successor's
	// Generation. At math.MaxInt h.Reloads++ wraps to a negative, and the
	// generation-naming guard that skips non-positive generations would
	// then name the resumed run as generation 0, indistinguishable from
	// a fresh run. No run reloads that many times; the ceiling is a
	// corrupt-file guard, not a reachable count. A negative count is not
	// a count either: nextReloads reads it as zero prior reloads, so the
	// successor is generation 1, not a still-negative generation the
	// laneTag guard would drop to 0.
	h.Reloads = nextReloads(h.Reloads)
	statePath, err := saveHandoff(runID, h)
	if err != nil {
		return failExit("failed", fmt.Sprintf("run %s cannot resume: cannot save the handoff: %v", runID, err))
	}
	exe, err := os.Executable()
	if err == nil {
		if asJSON {
			argv := sanitizedJournaledArgs(cp.Argv)
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			err = enc.Encode(struct {
				RunID   string   `json:"run_id"`
				Cwd     string   `json:"cwd"`
				Argv    []string `json:"argv"`
				Changed bool     `json:"changed"`
			}{
				RunID:   runID,
				Cwd:     normalize.Sanitize(normalize.RedactHome(cp.Cwd)),
				Argv:    argv,
				Changed: true,
			})
			if err != nil {
				return failExit("failed", fmt.Sprintf("run %s cannot resume: %v", runID, err))
			}
			// Locks come off before the exec, as doReload's do: the
			// successor takes them itself, and a real exec would drop
			// them with the image either way. Another run starting in
			// the gap loses to the successor's own Acquire, which
			// refuses rather than sharing the tree.
			releaseHeld()
			err = reexec(exe, statePath, cp.Argv)
		} else {
			fmt.Fprintf(out, "Resuming run %s in %s: gauntlet %s\n", runID,
				normalize.Sanitize(normalize.RedactHome(cp.Cwd)),
				normalize.Sanitize(strings.Join(journaledArgs(cp.Argv), " ")))
			releaseHeld()
			err = reexec(exe, statePath, cp.Argv)
		}
	}
	if err != nil {
		// A failed reexec leaves this process running, so the held locks
		// go with its exit path below; a real reexec never returns here.
		msg := fmt.Sprintf("run %s cannot resume: %v", runID, err)
		if derr := selfupdate.DropState(statePath); derr != nil {
			msg = fmt.Sprintf("%s\n%s", msg, derr)
		}
		return failExit("failed", msg)
	}
	return exitOK
}

// listCheckpoints prints every run with a checkpoint, newest first, and the
// command that continues it.
func listCheckpoints(out io.Writer, pal report.Palette) int {
	return listCheckpointsAt(out, pal, false)
}

func listCheckpointsAt(out io.Writer, pal report.Palette, asJSON bool) int {
	dir, err := checkpointDir()
	if err != nil {
		return failExit("failed", err.Error())
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return failExit("failed", err.Error())
	}
	var cps []checkpoint
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue // a write in progress, or not ours
		}
		cp, err := readCheckpoint(filepath.Join(dir, name))
		if err != nil {
			return failExit("failed", err.Error())
		}
		cps = append(cps, cp)
	}
	w := report.ErrWriter{Out: out}
	if len(cps) == 0 {
		if asJSON {
			return writeResumeList(out, nil)
		}
		w.Println("No interrupted runs to resume.")
		if w.Err != nil {
			return failExit("failed", fmt.Sprintf("cannot write the resume list: %v", w.Err))
		}
		return exitOK
	}
	slices.SortFunc(cps, func(a, b checkpoint) int { return b.Updated.Compare(a.Updated) })
	if asJSON {
		items := make([]resumeItem, 0, len(cps))
		for _, cp := range cps {
			items = append(items, resumeItemFrom(cp))
		}
		return writeResumeList(out, items)
	}
	for _, cp := range cps {
		sum := summarizeCheckpoint(cp)
		w.Printf("%s  %s  %s\n", pal.Bold(cp.Handoff.RunID), startCell(cp.Updated, time.Local), sum.state)
		w.Printf("  %s, %d unfinished in the current loop, %s done\n",
			normalize.Sanitize(strings.Join(sum.dirs, ", ")), sum.pending, humanize.Plural(cp.Handoff.Loops(), "loop", "loops"))
		w.Printf("  gauntlet %s\n", normalize.Sanitize(strings.Join(journaledArgs(cp.Argv), " ")))
	}
	w.Println("\nContinue one with: gauntlet resume <run-id>")
	if w.Err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the resume list: %v", w.Err))
	}
	return exitOK
}

// resumeItem is one interrupted run in the JSON list. The state strings are
// the ones the text listing prints.
type resumeItem struct {
	RunID   string    `json:"run_id"`
	Updated time.Time `json:"updated"`
	State   string    `json:"state"`
	Dirs    []string  `json:"dirs"`
	Pending int       `json:"pending"`
	Loops   int       `json:"loops"`
	Argv    []string  `json:"argv"`
}

// checkpointSummary is the shared shape of one checkpoint entry: pending
// count, sorted redacted directory names, and the lock state string the
// text and JSON listings both print.
type checkpointSummary struct {
	pending int
	dirs    []string
	state   string
}

func summarizeCheckpoint(cp checkpoint) checkpointSummary {
	pending := 0
	// One sorted key list serves both the printed names and the lock
	// probe: busyDir would range the map and sort the same directories
	// again, heap-allocating a second list per checkpoint in a listing.
	raw := make([]string, 0, len(cp.Handoff.Dirs))
	for d, dh := range cp.Handoff.Dirs {
		// Saturate like Loops: a planted checkpoint sums len over every
		// directory, and a plain sum wraps negative once the total passes
		// MaxInt, printing a negative unfinished count. The 16MiB read
		// cap keeps a real file far below it; the ceiling is the guard.
		if n := len(dh.Pending); pending > math.MaxInt-n {
			pending = math.MaxInt
		} else {
			pending += n
		}
		raw = append(raw, d)
	}
	fuzzy.Sort(raw)
	dirs := make([]string, 0, len(raw))
	for _, d := range raw {
		dirs = append(dirs, normalize.RedactHome(d))
	}
	// Collation, not byte order: this list is printed, and the directory
	// names come from the reviewed tree, so a checkout called "Ökonto"
	// has to file under O where the operator looks for it rather than at
	// the end of the list after every capital. This is the one ordering
	// every other printed list of names in the tool uses; see
	// internal/fuzzy for why.
	state := "ready"
	switch dir, lerr := lockState(raw); {
	case lerr != nil:
		state = "unknown: cannot read the lock in " +
			normalize.Sanitize(normalize.RedactHome(dir))
	case dir != "":
		state = "busy: a gauntlet holds its directory"
	}
	return checkpointSummary{pending: pending, dirs: dirs, state: state}
}

// lockState runs busyDir's lock probe over directories already in the
// order busyDir would try them, so a caller holding that order need not
// sort twice. busyDir itself keeps its sorted traversal for the resume
// path, which names a busy directory directly.
func lockState(dirs []string) (string, error) {
	for _, dir := range dirs {
		lock, err := runner.Acquire(runner.LockPath(dir))
		if errors.Is(err, runner.ErrLocked) {
			return dir, nil
		}
		if err != nil {
			return dir, err
		}
		lock.Release()
	}
	return "", nil
}

func resumeItemFrom(cp checkpoint) resumeItem {
	sum := summarizeCheckpoint(cp)
	pending, dirs, state := sum.pending, sum.dirs, sum.state
	for i, d := range dirs {
		dirs[i] = normalize.Sanitize(d)
	}
	argv := sanitizedJournaledArgs(cp.Argv)
	return resumeItem{
		RunID:   cp.Handoff.RunID,
		Updated: cp.Updated,
		State:   state,
		Dirs:    dirs,
		Pending: pending,
		Loops:   cp.Handoff.Loops(),
		Argv:    argv,
	}
}

func writeResumeList(out io.Writer, items []resumeItem) int {
	if items == nil {
		items = []resumeItem{}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Items []resumeItem `json:"items"`
	}{items}); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the resume list: %v", err))
	}
	return exitOK
}
