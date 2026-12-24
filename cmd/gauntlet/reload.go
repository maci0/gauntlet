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
// refuses gauntlethome's ".gauntlet" fallback for an unusable root. That is
// inside the tree under review, where a repository could plant the argv a
// successor executes: agents.json is refused there for the same reason
// (agent.CustomFilePath). The journal accepts it, since nothing runs from
// what it holds.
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
	// Elapsed is how long the run had been going, on the predecessor's
	// monotonic clock, so a wall-clock step during the exec moves neither
	// --runtime nor the dashboard. Without it, as in an old handoff, the
	// start is StartedAt.
	//
	// In nanoseconds, unlike the elapsed_s of a journal row. Only this
	// binary reads a handoff.
	Elapsed time.Duration `json:"elapsed,omitempty"`
	// Seed is the run's effective RNG seed, which the journal prints. The
	// successor keeps it, so one number replays the whole run. A handoff
	// without one resolves a fresh seed.
	Seed    uint64 `json:"seed,omitempty"`
	Reloads int    `json:"reloads"`
	// HelperTokens is what the suggest step and the commit offered before a
	// --jobs run spent. They belong to no directory's results, but count
	// against --token-budget.
	HelperTokens int `json:"helper_tokens,omitempty"`
	// JournalError and JournalDropped are the predecessor's journal failure,
	// which its quiet close found and the exec left nobody to report. The
	// successor seeds its own journal with it, so its Close reports the
	// whole run's loss.
	JournalError   string `json:"journal_error,omitempty"`
	JournalDropped int    `json:"journal_dropped,omitempty"`
	// ExitJSON keeps the error object of a `pick --json` or `resume --json`,
	// whose run has no --json of its own for the successor to read.
	ExitJSON bool                  `json:"exit_json,omitempty"`
	Dirs     map[string]dirHandoff `json:"dirs"`
}

// handoffKey is the name one directory's progress is filed under: its path,
// which `gauntlet resume` also locks. JSON rewrites bytes that are not valid
// UTF-8 to U+FFFD, so such a path would miss every lookup, and the successor
// would repeat finished loops and refetch a stack's pinned base.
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
	// Reviews is the schedule this directory resolved. Deciding again would
	// repeat the suggest step, or reopen the launcher.
	Reviews     []string        `json:"reviews,omitempty"`
	CommitRuns  int             `json:"commit_runs,omitempty"`
	CommitFails int             `json:"commit_fails,omitempty"`
	Results     []runner.Result `json:"results,omitempty"`
	// StackBase and StackBaseTip pin a stacked run to the remote base commit
	// its first process fetched. A later tip would rename every layer and
	// split the run into a new stack.
	StackBase    string `json:"stack_base,omitempty"`
	StackBaseTip string `json:"stack_base_tip,omitempty"`
	// StackHead and StackHeadTip are the last published layer, which the
	// next --max-loops pass cuts from. StackPublished numbers the layers in
	// later PR bodies.
	StackHead      string `json:"stack_head,omitempty"`
	StackHeadTip   string `json:"stack_head_tip,omitempty"`
	StackPublished int    `json:"stack_published,omitempty"`
}

// Loops totals the loops finished before the reload. Saturating, since a
// corrupt or planted file can hold MaxInt per directory. A negative count
// adds nothing.
func (h handoff) Loops() int {
	n := 0
	for _, d := range h.Dirs {
		runner.AddSaturating(&n, d.Loops)
	}
	return n
}

// nextReloads is the reload count a successor records, saturating at MaxInt.
// A negative count reads as none, so the successor is the first reload:
// laneTag ignores a generation below 1, and would name its branches like a
// fresh run's.
func nextReloads(prior int) int {
	if prior < 0 {
		return 1
	}
	if prior < math.MaxInt {
		return prior + 1
	}
	return math.MaxInt
}

// resumeStart is a start time on this process's monotonic clock, as far back
// as the predecessor measured, so a wall-clock step during the exec does not
// count.
//
// An old handoff without an elapsed time falls back to the span from
// StartedAt. A negative one, as after a clock set back, counts as zero: a
// start in the future would extend the run.
func resumeStart(now time.Time, prior handoff) time.Time {
	elapsed := prior.Elapsed
	if elapsed == 0 && !prior.StartedAt.IsZero() {
		elapsed = now.Sub(prior.StartedAt)
	}
	return now.Add(-max(elapsed, 0))
}

// resumeOrigin is the run's wall-clock start. One that was never written, or
// lies in the future because the clock was set back, resolves to the resumed
// start.
func resumeOrigin(now time.Time, prior handoff) time.Time {
	if prior.StartedAt.IsZero() || prior.StartedAt.After(now) {
		return resumeStart(now, prior)
	}
	return prior.StartedAt
}

// effectiveSeed is the run's one RNG seed: --seed, else the interrupted
// process's, else one from the clock. Resolved once per process: the suggest
// step's agent order and the schedule's shuffles both draw from it, and the
// journal prints one.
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
// every runner is asked to stop at its next quiescent point, and the
// successor writes the summary of the whole run.
//
// The runners are read here, not in the goroutine, which would race run()'s
// assignments. All of them exist by now.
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
			dh.StackHead, dh.StackHeadTip, dh.StackPublished = controls.StackHead, controls.StackHeadTip, controls.StackPublished
		}
		h.Dirs[handoffKey(d.dir)] = dh
	}
	return h
}

// doReload hands control to the new binary. It returns only when saving the
// handoff or the exec failed, and the caller then finishes the run.
// journalErr, or else the predecessor's, goes with the handoff.
func doReload(path, runID string, start time.Time, elapsed time.Duration, runs []*dirRun, prior handoff,
	seed uint64, argv []string, out io.Writer, journalErr error) {
	h := buildHandoff(runID, start, elapsed, seed, nextReloads(prior.Reloads), prior.HelperTokens, runs, false)
	h.ExitJSON = exitJSON()
	if journalErr != nil {
		h.JournalError = journalErr.Error()
	} else {
		h.JournalError = prior.JournalError
		h.JournalDropped = prior.JournalDropped
	}
	fail := func(msg string) {
		fmt.Fprintln(os.Stderr, msg)
		noteExit("failed", msg, "")
	}
	statePath, err := saveHandoff(runID, h)
	if err != nil {
		// Without the handoff the successor would start a fresh run and
		// repeat every review, and this one, its journal quiet-closed, would
		// have no index row. The caller finishes the run, and the next start
		// uses the new binary.
		fail(fmt.Sprintf("Reload aborted: cannot save reload state: %v", err))
		return
	}
	// Locks are released here, before the exec: the successor takes them.
	releaseAll(runs)
	fmt.Fprintf(out, "Reloading into the new binary at %s\n", path)
	msg := fmt.Sprintf("Reload failed: %v", selfupdate.Reexec(path, statePath, argv))
	// No successor will pick the handoff up. The drop is durable: one that
	// came back after a power cut would resume a finished run.
	if err := selfupdate.DropState(statePath); err != nil {
		msg += fmt.Sprintf("; the handoff at %s could not be dropped: %v", statePath, err)
	}
	fail(msg)
}
