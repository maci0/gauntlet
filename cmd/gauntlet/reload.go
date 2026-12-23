// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sync/atomic"
	"time"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/selfupdate"
)

// saveHandoff writes the reload handoff where the successor reads it, and
// refuses a state root that is not usable.
//
// gauntlethome degrades to ".gauntlet" beside the working directory when
// GAUNTLET_HOME cannot be stat-ed, is empty after expansion, and no usable
// HOME is there. The journal accepts that location, since nothing it writes
// is load-bearing; a handoff is not that. It carries the argv of the agents
// the successor launches, and the fallback sits inside the tree under review,
// so a repository could plant one there and a run could read it back. The
// same rule already refuses the working-directory fallback for agents.json
// (agent.CustomFilePath), and a reload with no state to hand over is better
// than one that hands over a file a hostile tree owns.
func saveHandoff(runID string, h handoff) (string, error) {
	if _, ok := gauntlethome.Dir(); !ok {
		return "", errors.New("no usable state root: set GAUNTLET_HOME to a directory this process can write")
	}
	return selfupdate.SaveState(gauntlethome.StateDir(), runID, h)
}

// handoff is the state a hot reload carries across the exec. It holds the
// full results, not just counters: the successor prints the run's summary and
// writes its index row, and both must describe the whole run.
type handoff struct {
	RunID     string    `json:"run_id"`
	StartedAt time.Time `json:"started_at"`
	// Elapsed is how long the run had been going when this handoff was
	// written, measured on the predecessor's monotonic clock. The successor
	// reconstructs a start from it so --runtime and the dashboard do not
	// jump when the wall clock steps (NTP, a manual set) during the exec.
	// Omitempty keeps an old handoff that lacks the field readable: resume
	// then falls back to the wall-clock difference from StartedAt.
	//
	// A time.Duration, so this is nanoseconds, the opposite unit from the
	// `elapsed_s` of a journal row and an event, which is JSON seconds. The
	// name is what keeps the two apart: a handoff is written and read by this
	// binary alone, and nothing outside it is in the contract.
	Elapsed time.Duration `json:"elapsed,omitempty"`
	// Seed is the run's effective RNG seed, the one the journal prints with
	// the summary. A successor keeps it, so the reviews it still has to run
	// draw from the same seed the interrupted process drew from and the run
	// as a whole replays from that one number. Omitempty: a handoff written
	// before the field existed resolves a fresh seed.
	Seed    uint64 `json:"seed,omitempty"`
	Reloads int    `json:"reloads"`
	// HelperTokens is what the launches that belong to no directory's results
	// spent, the suggest step and the commit offered before a --jobs run. They
	// count against --token-budget, so a successor starts its tally with them.
	HelperTokens int `json:"helper_tokens,omitempty"`
	// JournalError and JournalDropped carry a predecessor's journal
	// failure across the exec: the quiet close that precedes a reload
	// records what this process could not write, and the exec ends the
	// only process that could report it. The successor seeds its own
	// journal with it, so its Close names the whole run's loss. The
	// message already carries its dropped count; JournalDropped is the
	// count itself, for the successor's own suffix. Empty in a handoff
	// written before the fields existed, which reads as no loss.
	JournalError   string                `json:"journal_error,omitempty"`
	JournalDropped int                   `json:"journal_dropped,omitempty"`
	Dirs           map[string]dirHandoff `json:"dirs"`
}

// handoffKey is the name one directory's progress is filed under: its path,
// which `gauntlet resume` also locks. A path may hold bytes that are not valid
// UTF-8, and JSON rewrites those to U+FFFD in both directions. Written raw,
// such a directory would come back under another name, every lookup would miss,
// and the successor would repeat the loops it had finished and refetch the base
// commit a resumed stack was pinned to. Repairing on both sides gives the two
// lookups one spelling.
func handoffKey(dir string) string { return normalize.Repair(dir) }

// Dir returns what the interrupted process recorded for dir, or the zero
// dirHandoff when it recorded nothing.
func (h handoff) Dir(dir string) dirHandoff { return h.Dirs[handoffKey(dir)] }

// dirHandoff is one directory's progress at the moment of the swap.
type dirHandoff struct {
	JobsTarget string                `json:"jobs_target,omitempty"`
	Branch     string                `json:"branch,omitempty"` // see runner.Config.Branch
	Loops      int                   `json:"loops"`
	Controls   runner.ControlHandoff `json:"controls,omitzero"`
	// Pending is what the interrupted loop had not started yet, so the
	// successor finishes that loop instead of starting it over.
	Pending []string `json:"pending,omitempty"`
	// Reviews is the schedule this directory resolved, so a successor
	// continues the same run instead of deciding again: a suggest step would
	// ask an agent (and the user) a second time, and a launcher-composed run
	// would open the launcher.
	Reviews     []string        `json:"reviews,omitempty"`
	CommitRuns  int             `json:"commit_runs,omitempty"`
	CommitFails int             `json:"commit_fails,omitempty"`
	Results     []runner.Result `json:"results,omitempty"`
	// StackBase and StackBaseTip pin a stacked run to the exact remote base
	// commit its first process fetched. The successor resumes from this
	// commit rather than fetching a tip that may have advanced, which would
	// rename every layer and split the run into a new stack.
	StackBase    string `json:"stack_base,omitempty"`
	StackBaseTip string `json:"stack_base_tip,omitempty"`
	// StackHead / StackHeadTip are the last published layer when the run was
	// interrupted. The next --max-loops pass cuts from this tip so later
	// rounds see earlier fixes. StackPublished is how many PRs are already
	// in the chain, for layer numbers in later PR bodies.
	StackHead      string `json:"stack_head,omitempty"`
	StackHeadTip   string `json:"stack_head_tip,omitempty"`
	StackPublished int    `json:"stack_published,omitempty"`
}

// Loops totals the loops finished before the reload. The sum saturates:
// a handoff is read back from disk, so a corrupt or planted file can carry
// math.MaxInt per directory, and a plain sum would wrap negative and read
// as a run that finished no loops (checkpoint.go saturates Reloads the
// same way). A negative recorded count is not a count and adds nothing.
func (h handoff) Loops() int {
	n := 0
	for _, d := range h.Dirs {
		runner.AddSaturating(&n, d.Loops)
	}
	return n
}

// nextReloads is the reload count a successor records. It saturates at
// math.MaxInt rather than wrapping negative, for the same corrupt-handoff
// reason Loops saturates (and the same guard checkpoint.go applies to the
// resume path into doReload). A negative recorded count is not a count
// either: it reads as zero prior reloads, so its successor is the first
// reload rather than staying negative. A negative Generation is dropped
// by laneTag's > 0 guard, which would name the resumed run as generation
// 0, indistinguishable from a fresh run it must not reuse branches with.
func nextReloads(prior int) int {
	if prior < 0 {
		return 1
	}
	if prior < math.MaxInt {
		return prior + 1
	}
	return math.MaxInt
}

// resumeStart reconstructs a start time that carries this process's
// monotonic clock, offset by the elapsed the predecessor already measured.
// time.Since of the result equals that elapsed plus whatever this process
// then spends, even if the wall clock stepped during the exec.
//
// An old handoff with no elapsed field falls back to the wall-clock span
// from StartedAt, which is what those binaries already measured against.
// A handoff written before a wall clock that was later set back (or carrying
// a corrupt negative) would otherwise resume in the future, so the run then
// has extra runtime no clock reading can account for; treat that as a fresh
// start instead.
func resumeStart(now time.Time, prior handoff) time.Time {
	elapsed := prior.Elapsed
	if elapsed == 0 && !prior.StartedAt.IsZero() {
		elapsed = now.Sub(prior.StartedAt)
	}
	return now.Add(-max(elapsed, 0))
}

// resumeOrigin is the run's wall-clock start, for the paths that want the
// instant rather than the monotonic-reconstructable one. A handoff that never
// wrote a start, or one written before the clock was set back, resolves to
// the resumed start: an origin in the future would hand the run runtime no
// clock reading can account for.
func resumeOrigin(now time.Time, prior handoff) time.Time {
	if prior.StartedAt.IsZero() || prior.StartedAt.After(now) {
		return resumeStart(now, prior)
	}
	return prior.StartedAt
}

// effectiveSeed is the run's one RNG seed: what --seed named, else the seed
// the interrupted process recorded, else a value derived from the clock. It is
// resolved once per process because two consumers draw from it (the suggest
// step's agent order and the schedule's shuffles) and two clock reads would
// hand them two seeds, leaving the one the journal prints replaying only the
// schedule. priorSeed 0 means no handoff carried one, which is also a handoff
// written before the field existed.
func effectiveSeed(flagSeed, priorSeed uint64, now func() time.Time) uint64 {
	if flagSeed != 0 {
		return flagSeed
	}
	return runner.SeedOrClock(priorSeed, now)
}

// pendingReload is the new binary to hand the run to once its runners return,
// "" for none. A confirmed rerun is a new run with the same arguments, and a
// request to finish (`s`, Ctrl-C, SIGQUIT) or to stop (`q`, SIGTERM) asked this
// run to end, so none of them is carried forward into a successor, whichever
// came first.
func pendingReload(path *atomic.Pointer[string], rerun, ending bool) string {
	if p := path.Load(); p != nil && !rerun && !ending {
		return *p
	}
	return ""
}

// reloadPoll is how often the watcher looks at the executable. A variable so a
// test's process can look sooner.
var reloadPoll = 5 * time.Second

// startReloadWatch arms the hot-reload watcher. When the executable changes,
// every runner is asked to stop at its next quiescent point; the exec happens
// before anything final is printed, and the successor writes the one summary
// that covers the whole run.
//
// The watcher goroutine stops the runners built by arm time, snapshotted
// here before it starts: reading dirRun.r from that goroutine raced the
// assignment in run() and the checkpoint writer's reads of the same
// field. run() assigns every runner before arming, and no runner is
// built after, so the snapshot is the whole set.
func startReloadWatch(ctx context.Context, opts *options, runs []*dirRun, bus *runner.Bus) *atomic.Pointer[string] {
	var pending atomic.Pointer[string]
	if !opts.hotReload {
		return &pending
	}
	w, err := selfupdate.Watch(ctx, reloadPoll)
	if err != nil {
		// The run can proceed without reloads; staying silent would leave the
		// user assuming a safety net that is not there.
		bus.Publish(runner.Event{Kind: runner.EvLog,
			Text: fmt.Sprintf("hot reload disabled: %v", err)})
		return &pending
	}
	runners := make([]*runner.Runner, 0, len(runs))
	for _, d := range runs {
		runners = append(runners, d.r)
	}
	go func() {
		path, ok := <-w.Change
		if !ok || path == "" {
			return
		}
		pending.Store(&path)
		bus.Publish(runner.Event{
			Kind: runner.EvReload,
			Text: "new binary detected, reloading after in-flight reviews finish",
		})
		for _, r := range runners {
			if r != nil {
				r.RequestStop()
			}
		}
	}()
	return &pending
}

// buildHandoff captures queue and live controls before results so a review
// finishing between the reads cannot disappear from both.
func buildHandoff(runID string, start time.Time, elapsed time.Duration, seed uint64, reloads, helperTokens int,
	runs []*dirRun, includeRunning bool) handoff {
	h := handoff{
		RunID: runID, StartedAt: start, Elapsed: elapsed, Seed: seed,
		Reloads: reloads, HelperTokens: helperTokens,
		Dirs: make(map[string]dirHandoff, len(runs)),
	}
	for _, d := range runs {
		if d.stats == nil {
			continue
		}
		// d.loops is written by the directory's worker as it returns, so a
		// directory that has a runner is read through the runner: the
		// checkpoint writer calls this while workers are still running.
		var loops int
		controls := d.carriedControls
		var pending []string
		// Seeded stats already include what earlier processes did, so this is
		// the whole run's history, not just this process's slice.
		var results []runner.Result
		if d.r != nil {
			loops, pending, controls = d.r.ControlHandoff(includeRunning)
			runner.AddSaturating(&loops, d.carriedLoops)
			results = controls.Results
		} else {
			loops = d.loops
			results = d.stats.Results()
		}
		dh := dirHandoff{
			Loops:       loops,
			Controls:    controls,
			Pending:     pending,
			Reviews:     d.reviews,
			CommitRuns:  d.stats.CommitRuns(),
			CommitFails: d.stats.CommitFails(),
			Results:     results,
		}
		if d.prep != nil {
			dh.StackBase, dh.StackBaseTip = d.prep.Base, d.prep.BaseTip
		}
		if d.r != nil {
			dh.JobsTarget, dh.Branch = d.r.JobsTarget(), d.r.Branch()
			dh.StackHead, dh.StackHeadTip = d.r.StackHead()
			dh.StackPublished = d.r.StackPublished()
		}
		h.Dirs[handoffKey(d.dir)] = dh
	}
	return h
}

// doReload hands control to the new binary. It returns only when that failed,
// because the handoff could not be saved or the exec itself failed, and the
// caller should finish the run instead.
// journalErr is this process's quiet-close journal failure, if any: it rides
// the handoff so the successor's Close reports the whole run's loss, and a
// second reload in a row carries it forward unchanged.
func doReload(path, runID string, start time.Time, elapsed time.Duration, runs []*dirRun, prior handoff,
	seed uint64, argv []string, out io.Writer, journalErr error) {
	h := buildHandoff(runID, start, elapsed, seed, nextReloads(prior.Reloads), prior.HelperTokens, runs, false)
	if journalErr != nil {
		h.JournalError = journalErr.Error()
	} else {
		h.JournalError = prior.JournalError
		h.JournalDropped = prior.JournalDropped
	}
	statePath, err := saveHandoff(runID, h)
	if err != nil {
		// Without the handoff the successor would start a fresh run: a new
		// run id, every loop restarted, and this process's journal already
		// quiet-closed with no index row, so the run would vanish from
		// `gauntlet runs` and the history weighting while its reviews ran a
		// second time. Stay in this process instead: the caller finishes the
		// run normally (summary, index row, lock release), and the new binary
		// is picked up at the next start.
		fmt.Fprintf(os.Stderr, "Reload aborted: cannot save reload state: %v\n", err)
		return
	}
	// Locks are released here, before the exec: the successor takes them.
	releaseAll(runs)
	fmt.Fprintf(out, "Reloading into the new binary at %s\n", path)
	msg := fmt.Sprintf("Reload failed: %v", selfupdate.Reexec(path, statePath, argv))
	// The exec failed, so no successor will pick the handoff up; leaving
	// it would strand one file in the state dir per failed reload. The
	// drop is durable for the same reason the successor's is: a handoff
	// the filesystem never recorded as gone comes back after a power cut
	// and resumes a run that has already finished.
	if err := selfupdate.DropState(statePath); err != nil {
		msg += fmt.Sprintf("; the handoff at %s could not be dropped: %v", statePath, err)
	}
	fmt.Fprintln(os.Stderr, msg)
}
