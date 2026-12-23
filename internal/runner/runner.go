// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package runner schedules reviews onto agents and reports what happened.
package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/ghx"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/prompt"
)

// Config describes one review loop over one directory.
type Config struct {
	NoSandbox    bool
	SandboxWrite []string
	Dir          string // absolute path of the tree under review
	Set          prompt.Set
	Reviews      []string // scheduled review names, in order, repeats meaning weight
	Agents       []agent.Spec
	Bin          map[string]string // agent -> executable override

	ExcludedReviews map[string]bool

	// Timeout bounds one review attempt. Zero or negative means the
	// default (30m, defaultReviewTimeout): New substitutes it, so a
	// Config built in code cannot launch unbounded by omission. The
	// CLI refuses --timeout 0 outright; there is no unlimited review.
	Timeout  time.Duration
	Jobs     int // 1: sequential, in place. >1: N persistent lane worktrees, then merge
	MaxLoops int
	// MaxReviews caps how many reviews one loop runs. The cut happens after
	// the seeded per-loop shuffle, so a seeded run replays exactly which
	// reviews made the cut, and every loop's draws match an uncapped run's.
	// A review scheduled twice holds two of the slots when both land inside
	// the cut. Zero means unlimited. A resume queue is never re-capped: it is
	// the already-truncated remainder of an interrupted loop.
	MaxReviews int
	Runtime    time.Duration

	// TokenBudget caps the tokens the run may report before it stops starting
	// reviews, across every loop, lane, and agent. Wall clock bounds a run on
	// a machine that is slow; it does not bound what the provider charges, and
	// an agent that stalls can spend a full timeout's worth of tokens in
	// seconds. Zero means unlimited.
	//
	// It counts the tokens the reviews report. The commit and conflict steps
	// launch agents too and are not counted, so the ceiling is on the review
	// schedule, which is where the multiplier (--jobs, --max-loops, a repeated
	// review) lives.
	//
	// The ceiling is one for the whole run. A process running several
	// directories builds one Runner per directory, each with its own Stats, so
	// RunTokens is the tally they share: a budget read from a directory's own
	// total would be a ceiling per directory, and a three-directory run under
	// --token-budget would spend up to three times it. nil for a single
	// directory, where the local total is the whole run.
	TokenBudget int
	RunTokens   *Tokens

	// UsageCmd is a command whose stdout is the percentage of the provider's
	// usage window already spent, and UsageLimit is the percentage at which
	// the run stops starting reviews. Both are needed for either to apply.
	// The runner cannot read that figure itself: it lives in the provider's
	// API response headers, and no agent CLI reports it to a headless launch.
	UsageCmd   []string
	UsageLimit float64

	// Retries is how many times a review is rerun on the same agent after a
	// launch failure or a nonzero exit, with a growing delay between tries.
	// The failures worth waiting out are transient: a rate limit, a dropped
	// connection, a CLI that died before it started. Zero keeps only the
	// fallback to a different agent. New clamps it to maxRetriesReruns,
	// so a programmatic caller cannot turn the count into a spend
	// multiplier either: each rerun is a whole agent launch on the same
	// model.
	Retries int

	Commit bool
	Push   bool
	// StackedPRs runs the configured review order in an isolated worktree,
	// publishing each changed review as a child PR of the previous one.
	// MaxLoops (default 1) is how many of those passes to run: each pass
	// gets a fresh worktree cut from the previous pass's last published tip,
	// so later rounds see earlier fixes instead of reopening them.
	StackedPRs bool
	PRBase     string // initial remote base branch; empty means current branch name
	PushRemote string // remote receiving stack branches; empty means origin
	// AllowDirtyStack confirms that changes in the original checkout may be
	// excluded. Stack mode never reads them: its worktree starts at the fetched
	// remote base. The CLI sets this only after explicit consent (or on resume).
	AllowDirtyStack bool
	// PRRepo and PRHost are normally inferred from PushRemote. They exist so
	// tests can pair a local fake Git remote with a fake gh endpoint.
	PRRepo string
	PRHost string
	// ResumeStackTip pins a resumed stacked run to the base commit its
	// predecessor fetched. PrepareStack keeps it when the object is still in
	// the store, so a remote base that advanced during the reload cannot
	// rename the layers and split the run into a new stack.
	ResumeStackTip string
	// ResumeLoops is how many stacked (or sequential) loops a predecessor
	// already finished. Stacked branch names include the 1-based pass, so a
	// successor that continues loop 2 must not name its layers as loop 1.
	ResumeLoops int
	// ResumeStackHead and ResumeStackHeadTip are the last published layer
	// when a stacked run is interrupted. The next pass cuts from this tip
	// rather than from the original --pr-base, so already-applied fixes stay
	// in the tree. Empty means the original base is still the head.
	ResumeStackHead      string
	ResumeStackHeadTip   string
	ResumeStackPublished int
	// StackPrep carries a preflight the CLI already ran (before the suggest
	// step and the dirty-checkout consent it fronts). Nil makes New run
	// PrepareStack itself.
	StackPrep *StackPrep
	// MergeInto is a branch this run's work is merged into after each loop,
	// once the commit step has left the tree clean. Empty leaves the work
	// where the reviews put it, on the branch that was checked out.
	MergeInto  string
	JobsTarget string // Local landing branch, or HEAD to resolve at startup.
	// ResolveConflicts hands a review branch that will not merge to an agent,
	// which resolves it in a scratch checkout so the work lands. Off leaves
	// the branch for a human, which is what a run does when the tree it
	// merges into is not one an agent should be editing blind.
	ResolveConflicts bool
	Yolo             bool
	// FixLimits bounds the fixes a review prompt allows; Yolo ignores it.
	FixLimits prompt.FixLimits
	// Paths is the operator's --paths scope: files, directories, or globs,
	// relative to Dir, that review prompts tell the agent to confine findings
	// and edits to. The agent still works from the whole tree; the scope is
	// prompt-enforced, not mechanical. Empty means unscoped, and only review
	// prompts carry it: suggest, commit, and conflict prompts are unchanged.
	Paths             []string
	AppendInstruction string
	// Split divides a review across lanes: each scheduled pass of a named
	// review becomes that many copies, each scoped to its own disjoint part of
	// the tree (splitShards). Lane runs only; New refuses it otherwise.
	Split map[string]int
	Raw   bool
	// Stream asks agents that support it for machine-readable output, which
	// carries token usage and separates reasoning from visible text.
	Stream           bool
	Quiet            bool
	ContinueSessions bool

	// Started is when the run began, which may predate this process: a hot
	// reload hands the original start time to its successor so the runtime
	// budget covers the whole run, not just the latest binary.
	Started time.Time

	// Seed drives every stochastic choice the runner makes: the per-loop
	// review shuffle, agent sampling, and backoff jitter. Each choice is a
	// pure function of this seed and inputs a journal already records (loop
	// number, review name, attempt number), so no choice depends on the order
	// goroutines run in or on how many choices ran before it, and a nonzero
	// seed replays a parallel run as exactly as a sequential one, across a hot
	// reload too. Zero derives one from the clock, as runs always have; the
	// effective seed is published on the run-start event so any journal can
	// be reproduced from what it records.
	Seed uint64

	// ResumeQueue is the unfinished part of a loop interrupted by a hot
	// reload or a crash. When set, it is the first loop's schedule.
	ResumeQueue []string
	// ResumeControls carries the preceding process's live settings and history.
	ResumeControls ControlHandoff
	// ResumeBaseLoopLimitReached records an argv cap already reached before
	// the handoff. A live override can still authorize further loops.
	ResumeBaseLoopLimitReached bool

	// Generation counts the processes that ran this run before this one (hot
	// reloads and `gauntlet resume`). It keeps lane and review branch names
	// apart from the ones a killed predecessor left behind: those sit at an
	// older base or carry commits, and a branch name that already exists
	// there is refused rather than reused.
	Generation int

	// OnProgress is called after results, loop ends, and live changes,
	// from the goroutine that recorded them. It must not block: the
	// caller reads the unfinished queue, Loops, and the stats from another goroutine.
	//
	// The journal record for the result precedes the call that retires
	// the review from the unfinished queue: publishReviewEnd (or publishPullRequest
	// for a stack layer) runs before the record at every site, so a
	// consumer that waits for the journal to drain after this signal
	// holds a checkpoint whose cited results are already journaled. The
	// one call that records without a preceding publish is the lanes'
	// hard-cancel sweep in runLanes, which publishes each interrupted
	// result before its single progress call.
	OnProgress func()

	// Gate, when set, holds scheduling while paused (the web UI's
	// pause/resume): in-flight reviews finish, no new review starts until
	// resumed or the run context ends. Nil means never paused.
	Gate *PauseGate
	// TraceChild, when set, names a new span for each review attempt: it returns
	// the span id, which rides on review_start, and the environment entries
	// that make that span the agent's parent.
	TraceChild func() (spanID string, env []string)

	RunID        string
	Version      string
	OwnArtifacts map[string]bool // real paths the runner itself created
}

// ErrDirtyTree is the one worktree precondition a caller can do something
// about: the work is there, it is not committed. Callers that can ask a
// person offer the commit step rather than stopping.
var ErrDirtyTree = errors.New("--jobs > 1 needs a clean working tree")

// MaxRetriesReruns bounds same-agent reruns however the Config was built
// (see the Retries field): the flag refuses past it, and New clamps to
// it, so no caller can multiply the launches one review gets past it.
// Exported so the CLI flag cap derives from the same constant instead
// of restating 5: two literals for one ceiling drift independently, and
// the drift surfaces only when a live setting refuses a value the flag
// accepted (or the reverse).
const MaxRetriesReruns = 5

const maxRetriesReruns = MaxRetriesReruns

// DefaultReviewTimeout bounds one review when a Config built in code
// leaves Timeout unset. It is the CLI's --timeout default (30m): long
// enough for a real review of a large tree, short enough that a wedged
// agent does not hold a loop for an hour. The launch layer reads zero
// as no bound, so without this an omitted Timeout is an unbounded
// launch, which no token budget catches when the provider reports no
// usage. Exported so the CLI flag default derives from the same
// constant instead of restating 30m.
const DefaultReviewTimeout = 30 * time.Minute

const defaultReviewTimeout = DefaultReviewTimeout

// pendingMu guards the queues, live schedule, and dispatch decisions.
type pendingMu = sync.Mutex

// Runner executes Config until it is stopped, the loop limit is reached, or
// the runtime budget runs out.
type Runner struct {
	cfg Config
	bus *Bus
	st  *Stats
	// wallClock, when set, is the wall-clock reading wallNow returns
	// instead of time.Now; tests that step the bus clock set it to the
	// same simulated instant unless the step itself is under test.
	wallClock func() time.Time

	live     liveControl // guarded by pendingMu
	pool     livePool
	settings liveSettings

	jobsPushRemote string
	jobsPushRef    string

	repo *gitx.Repo
	gh   ghx.Client

	stackBase    string
	stackBaseTip string
	// stackHead / stackHeadTip are the last published layer (branch name and
	// commit), or the original base when nothing has published yet. Each
	// stacked --max-loops pass cuts its worktree from this tip.
	stackHead      string
	stackHeadTip   string
	stackPublished int
	// stackReadFromPush records whether ls-remote and fetch must read from the
	// remote's push URL instead of its fetch URL (fork workflows).
	stackReadFromPush bool
	// holdStackCheckout is set when a stacked pass leaves a commit that was
	// not pushed, or a pull request the head/base lookup cannot see. Later
	// passes of the same run reuse that checkout instead of deleting it.
	// Only the stack loop writes it, on the goroutine that owns the run.
	holdStackCheckout bool

	mu sync.Mutex // guards sessionStarted, stackHead, stackPublished
	// splits caches each split pass's shards per loop, so every copy reads the
	// same cut, and laneScope is the scope a lane's current copy runs under.
	// Both guarded by mu.
	splits         map[splitKey][][]string
	laneScope      map[int][]string
	seed           uint64 // effective seed: cfg.Seed, or clock-derived when zero
	sessionStarted map[agent.Spec]bool
	acpSessions    map[agent.Spec]string
	// tools is where this machine's helper binaries resolved to, probed once
	// at startup rather than per review; SplitTools treats an empty or
	// absent entry as missing.
	tools   map[string]string
	mergeMu sync.Mutex // serializes merges into the main tree

	loopMu    sync.Mutex
	loopCount int

	// pending is what the current loop has not started yet, in scheduled
	// order. A soft stop hands it to the successor, so a reload never re-runs
	// reviews that already ran in the interrupted loop. taken is what was
	// popped off it and has no recorded result yet, in the order it was taken:
	// a crash checkpoint counts those as unfinished, since their agent dies
	// with the process. Entries carry their queue identity, because a name
	// can appear twice (a weighted review) and only one occurrence retires
	// when its result is recorded.
	taken     []queued
	pendingMu pendingMu
	pending   []queued
	// queueSeq mints queued identities. It never resets: setPending arms a
	// new loop over the same taken list, and an identity reused across
	// loops would let a stale record retire a later loop's occurrence.
	queueSeq int
	// resume is the queue handed over by a previous process; it replaces the
	// first loop's schedule.
	resume []string
	// roll is the queue of a --jobs run, nil in every other mode. It is
	// guarded by pendingMu, and endMu serializes the loop-end steps.
	roll    *rolling
	endMu   sync.Mutex
	workers liveWorkers // guarded by pendingMu

	controlJournal        controlJournal
	controlActivity       controlActivity
	unavailablePoolAgents []agentHandoff // guarded by pool.mu
	resumeStackSkips      []int
	resumeWorkers         *workersHandoff

	// soft is set when the run should end at the next quiescent point: a hot
	// reload waiting for in-flight reviews, or a runtime budget that expired.
	soft atomic.Bool
	// finish is the graceful quit: like soft, no new review starts, but what
	// is in flight is drained and its work is committed, published, or merged
	// before the run ends. A reload hands its unfinished reviews to a
	// successor; a graceful quit has no successor, so it must not leave the
	// loop's output uncommitted.
	finish atomic.Bool
	// usageProbeFailed keeps a broken usage probe from narrating once per
	// review. The first failure is worth a line; the rest are the same line.
	usageProbeFailed atomic.Bool
	// budgetStop is set when a run budget stopped the loop from starting
	// another review. Like finish it ends the run once the loop's commit and
	// merge steps have run, which is what a review that ran to completion owes
	// the tree.
	budgetStop atomic.Bool
}

// New prepares a runner. It opens the repository (if any) and validates the
// preconditions for the requested concurrency.
func New(ctx context.Context, cfg Config, bus *Bus) (*Runner, error) {
	if len(cfg.Agents) == 0 {
		return nil, errors.New("no agents to run reviews with: install one (see `gauntlet doctor`)")
	}
	if len(cfg.Reviews) == 0 {
		return nil, errors.New("no reviews scheduled")
	}
	if cfg.Jobs < 1 {
		cfg.Jobs = 1
	}
	// A negative count is no retries, not a sentinel the retry path
	// could read as a budget of attempts: attempt starts at 0, so
	// attempt < Retries is already false, but the log line would name
	// Retries+1 as its total.
	cfg.Retries = min(max(cfg.Retries, 0), maxRetriesReruns)
	// A zero or negative Timeout is no bound at the launch layer, so a
	// programmatic caller that omits it would run every review to
	// completion however long a wedged agent thinks. The flag parser
	// already refuses --timeout 0 for the same reason; New carries
	// the refusal for a Config built in code: the CLI's 30 minutes.
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultReviewTimeout
	}
	if len(cfg.Split) > 0 && (cfg.Jobs < 2 || cfg.StackedPRs) {
		return nil, errors.New("--split needs --jobs 2 or more and no --stacked-prs: its copies run side by side in lanes")
	}
	if cfg.StackedPRs {
		cfg.Jobs = 1
		if cfg.PushRemote == "" {
			cfg.PushRemote = "origin"
		}
		// Stack mode never shuffles: each pass walks cfg.Reviews in
		// configured order, and the resume suffix check indexes into it, so
		// the cap truncates the schedule itself rather than the per-loop draw.
		if n := cfg.MaxReviews; n > 0 && n < len(cfg.Reviews) {
			cfg.Reviews = cfg.Reviews[:n]
		}
	}
	start := cfg.Started
	if start.IsZero() {
		start = bus.now()
	}
	seed := SeedOrClock(cfg.Seed, bus.now)
	repo := gitx.Open(cfg.Dir)
	// The sample debounce is a time decision about a review's line
	// attribution, so it reads the run's clock, not the wall clock: one seed
	// has to attribute the same lines to the same review on every replay.
	repo.Now = bus.now
	r := &Runner{
		cfg:            cfg,
		bus:            bus,
		st:             NewStats(start, cfg.RunTokens),
		repo:           repo,
		sessionStarted: map[agent.Spec]bool{},
		acpSessions:    map[agent.Spec]string{},
		tools:          resolveTools(slices.Concat(cfg.Reviews, cfg.Set.Names())),
		resume:         slices.DeleteFunc(slices.Clone(cfg.ResumeQueue), func(name string) bool { return cfg.ExcludedReviews[name] }),
	}
	r.seed = seed
	// Whatever this run does, it writes a lock in the reviewed tree and may
	// write worktrees under it. Neither is the project's, so neither should
	// ever show up in its git status: the exclusion is local to the clone,
	// which is the right place for one tool's scratch.
	if err := r.repo.ExcludeOwnArtifacts(ctx); err != nil {
		// Nothing downstream depends on the exclusion, so the run continues.
		// Saying so keeps a full disk from reading as a run that never
		// created its scratch.
		r.log("Cannot record scratch paths in git exclude: %v", err)
	}
	if cfg.StackedPRs {
		prep := cfg.StackPrep
		if prep == nil {
			var err error
			if prep, err = PrepareStack(ctx, cfg); err != nil {
				return nil, err
			}
		}
		r.cfg.PRBase = prep.Base
		r.gh = prep.GH
		r.stackBase, r.stackBaseTip = prep.Base, prep.BaseTip
		r.stackHead, r.stackHeadTip = prep.Base, prep.BaseTip
		if cfg.ResumeStackHeadTip != "" {
			r.stackHead = cfg.ResumeStackHead
			r.stackHeadTip = cfg.ResumeStackHeadTip
			r.stackPublished = cfg.ResumeStackPublished
		}
		r.stackReadFromPush = prep.ReadFromPushURL
	} else if cfg.Jobs > 1 {
		if err := r.prepareWorktreeMode(ctx); err != nil {
			return nil, err
		}
	}
	r.restoreControls(cfg.ResumeControls)
	r.cfg.ResumeControls = ControlHandoff{}
	return r, nil
}

// isolated reports whether reviews run in their own worktrees rather than in
// the main tree: lane worktrees under --jobs, one stack worktree per stacked
// pass. Every mode it names also means the run owns worktree scratch of its
// own and the main tree's line counts are not attributable to a review.
func (r *Runner) isolated() bool { return r.cfg.StackedPRs || r.cfg.Jobs > 1 }

// JobsTarget returns the resolved landing branch for a run handoff. Taken
// under r.mu, which guards every cfg mutation a live run makes (the stacked
// pass, the lane scope, a handoff): a checkpoint goroutine reads the handoff
// while lanes run, and the string's two words must not tear against a
// concurrent assignment.
func (r *Runner) JobsTarget() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg.JobsTarget
}

// Run executes loops until the context is canceled or a limit is reached.
func (r *Runner) Run(ctx context.Context) {
	r.bus.Publish(Event{
		Kind: EvRunStart, Dir: r.cfg.Dir, Version: r.cfg.Version,
		Agents: agent.Labels(r.cfg.Agents), Total: r.perLoop(),
		Seed: r.seed,
	})
	defer func() {
		r.controlJournal.applyMu.Lock()
		r.controlJournal.finished = true
		r.pendingMu.Lock()
		r.workers.closed = true
		r.pendingMu.Unlock()
		r.controlJournal.applyMu.Unlock()
		r.controlJournal.progress.Wait()
		r.bus.Publish(Event{Kind: EvRunEnd, Dir: r.cfg.Dir, Loop: r.Loops()})
	}()
	if r.cfg.StackedPRs {
		defer r.cleanWorktreeRoot()
	}
	if r.cfg.JobsTarget != "" {
		defer func() {
			if err := r.repo.AttachJobsTarget(context.WithoutCancel(ctx), r.cfg.JobsTarget); err != nil {
				r.log("Cannot finish landing on %s: %v", r.cfg.JobsTarget, err)
				r.st.addCommitFail()
			}
		}()
	}

	stopSettings := r.startSettingTicks(ctx)
	defer stopSettings()

	firstLoop := true
	for {
		if ctx.Err() != nil || r.soft.Load() {
			return
		}
		if why := r.budgetExhausted(); why != "" {
			r.log("%s budget exhausted, finishing up", why)
			return
		}
		if jobs := r.workerJobs(); !r.cfg.StackedPRs && (jobs > 1 || firstLoop && (r.cfg.Jobs > 1 || r.hasResumeWorkerSlots())) {
			if r.runLanes(ctx, jobs) {
				return
			}
			r.resetWorkerJobs(jobs)
		}
		firstLoop = false
		loopNo := nextLoopNo(r.Loops())
		if !r.waitOpenSequential(ctx, loopNo) {
			return
		}
		r.bus.Publish(Event{Kind: EvLoopStart, Dir: r.cfg.Dir, Loop: loopNo, Total: r.perLoop()})

		start := r.now()
		policyBefore := r.policyLoopStart(ctx, loopNo)
		// An isolated loop's line counts come from the run's own totals, not
		// from sampling the main tree: nothing in it is written in place, so a
		// sample there would only be discarded.
		var before gitx.Stats
		var haveBefore bool
		var beforeIns, beforeDel int
		if r.isolated() {
			beforeIns, beforeDel, _, _, _, _ = r.st.Totals()
		} else {
			before, haveBefore = r.sample(ctx)
		}

		var completed bool
		if r.cfg.StackedPRs {
			completed = r.runLoopStack(ctx, loopNo)
		} else {
			completed = r.runLoopSequential(ctx, loopNo)
		}
		if !completed {
			return // interrupted: the loop's last review did not finish
		}

		loops := r.completeLoop()

		ev := Event{
			Kind: EvLoopEnd, Dir: r.cfg.Dir, Loop: loops,
			Elapsed: max(r.now().Sub(start), 0).Seconds(),
		}
		if r.isolated() {
			afterIns, afterDel, _, _, _, haveLines := r.st.Totals()
			if haveLines {
				ins, del := afterIns-beforeIns, afterDel-beforeDel
				ev.Ins, ev.Del = new(ins), new(del)
			}
		} else if after, ok := r.sample(ctx); ok && haveBefore {
			ins, del := delta(before, after)
			ev.Ins, ev.Del = new(ins), new(del)
		}
		// Published before progress: the checkpoint the progress report
		// triggers cites this loop count, so its loop_end record must
		// reach the journal first.
		r.bus.Publish(ev)
		r.progress()

		if r.finish.Load() {
			return // the graceful quit's last loop is done
		}
		if r.budgetStop.Load() {
			return // the budget stopped the last loop, after its commit and merge
		}
		if r.policyLoopDone(ctx, policyBefore) {
			r.log("Stopping after consecutive unchanged loops")
			return
		}
		if loops == math.MaxInt {
			return
		}
	}
}

// RequestStop asks the runner to finish the reviews already in flight and then
// return. Unlike canceling the context, it never kills a running agent: the
// reviews now running finish normally, including their commit and publication
// or merge work.
func (r *Runner) RequestStop() {
	r.requestDispatchStop(&r.soft)
}

// RequestFinish asks the runner to stop starting reviews and end the run once
// the ones already running are done, their results committed, pushed, and
// merged as the flags ask. Reviews not yet started are dropped, not deferred:
// nothing follows this run.
func (r *Runner) RequestFinish() {
	r.requestDispatchStop(&r.finish)
}

func (r *Runner) requestDispatchStop(flag *atomic.Bool) bool {
	r.pendingMu.Lock()
	first := !flag.Swap(true)
	r.wakeLanesLocked()
	if r.workers.wake != nil {
		r.workers.signal()
	}
	r.pendingMu.Unlock()
	r.wakeAgentPool()
	// Release the web pause gate so a waiting review can observe the stop.
	r.cfg.Gate.Resume()
	return first
}

// oldestLocked splits a --jobs run's queue down to its oldest loop with work
// left, which is the loop a successor continues.
//
// shortcut: reviews a lane ran ahead in later loops run again after a hot
// reload or a resume, because only this loop's queue is handed over; carry
// the later loops' progress in the handoff if that repeat work shows up.
func (ro *rolling) oldestLocked() (running, queued []string) {
	// found, not a 0 sentinel: loop 0 is a real value here (the zero-value
	// laneItem), and a sentinel of 0 treats "oldest is loop 0" as "nothing
	// seen yet", so a later loop overwrites it and loop 0's reviews drop
	// out of the handoff a successor continues from, silently lost.
	oldest, found := 0, false
	for _, q := range ro.running {
		if !found || q.loop < oldest {
			oldest, found = q.loop, true
		}
	}
	for _, q := range ro.queue {
		if !found || q.loop < oldest {
			oldest, found = q.loop, true
		}
	}
	if !found {
		return nil, nil
	}
	type splitOccurrence struct {
		review string
		slot   int
	}
	seen := make(map[splitOccurrence]bool)
	add := func(names *[]string, items []laneItem) {
		for _, q := range items {
			if q.loop != oldest {
				continue
			}
			if q.parts > 0 {
				group := splitOccurrence{q.review, q.groupStart(max(ro.jobs, 1))}
				if seen[group] {
					continue
				}
				seen[group] = true
			}
			*names = append(*names, q.review)
		}
	}
	add(&running, ro.running)
	add(&queued, ro.queue)
	return running, queued
}

// pendingQueue is what the current loop had not started when the runner stopped.
// Handing it to a successor lets a hot reload finish the loop rather than
// starting it over.
func (r *Runner) pendingQueue() []string { return r.queueSnapshot(false) }

// unfinished is what a crash at this moment would leave undone in the current
// loop: the reviews running now, whose agents may survive a crash, then the
// ones not started, in scheduled order. A review whose result is recorded is
// never in it. Read it before the stats when the two must agree: a review
// that finishes between the two reads then shows in both and runs again on
// resume, rather than in neither and being lost.
func (r *Runner) unfinished() []string { return r.queueSnapshot(true) }

func (r *Runner) queueSnapshot(includeRunning bool) []string {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	queue, _ := r.queueSnapshotLocked(includeRunning)
	return queue
}

func (r *Runner) queueSnapshotLocked(includeRunning bool) (queue []string, stackSkips []int) {
	if r.roll != nil {
		running, queued := r.roll.oldestLocked()
		if includeRunning {
			return append(running, queued...), nil
		}
		return queued, nil
	}
	n := len(r.pending)
	if includeRunning {
		n += len(r.taken)
	}
	queue = make([]string, 0, n)
	appendItem := func(q queued) {
		if r.cfg.StackedPRs && q.skip {
			stackSkips = append(stackSkips, len(queue))
		}
		queue = append(queue, q.review)
	}
	if includeRunning {
		for _, q := range r.taken {
			appendItem(q)
		}
	}
	for _, q := range r.pending {
		appendItem(q)
	}
	return queue, stackSkips
}

// recordTaken files one review's result once. A stack layer is recorded
// more than once on its way to publish, and a stale record can arrive after
// its occurrence retired, so the taken entry is the dedup token: only the
// record that retires it folds the result into the stats. A repeat finds
// nothing to retire and is a no-op, so tokens, lines, and counts reach the
// state of one recording, not two. Synthetic records (seq < 0, the stack
// recovery failures that were never taken) have no entry to retire and
// always fold: each such caller mints its own, so there is no duplicate to
// suppress. The taken entry drops by occurrence identity, not by name, so
// recording the second of two same-named reviews cannot retire the first
// still running.
//
// The fold runs with pendingMu held, after the delete: a concurrent
// unfinished-then-results read takes pendingMu in unfinished, so it either
// ran before this record (and sees the review unfinished) or waits until
// both the retire and the fold are done (and sees it in the stats). The
// review is visible at least once, as before, and exactly once in the
// totals.
func (r *Runner) recordTaken(res Result, q queued) {
	r.pendingMu.Lock()
	i := slices.Index(r.taken, q)
	if q.seq >= 0 && i < 0 {
		r.pendingMu.Unlock()
		return // already recorded: no second fold
	}
	if i >= 0 {
		r.taken = slices.Delete(r.taken, i, i+1)
	}
	r.st.Add(res)
	r.pendingMu.Unlock()
	r.progress()
}

func (r *Runner) progress() {
	r.wakeBudgetWaiters()
	if r.cfg.OnProgress != nil {
		r.cfg.OnProgress()
	}
}

// laneTag names one loop's lane and review branches. A handed-over run adds
// its generation, so a resumed process never cuts a branch a killed one left.
func (r *Runner) laneTag(loopNo int) string {
	if r.cfg.Generation > 0 {
		return fmt.Sprintf("%s-g%d-l%d", r.cfg.RunID, r.cfg.Generation, loopNo)
	}
	return fmt.Sprintf("%s-l%d", r.cfg.RunID, loopNo)
}

// StackHead is the last published stacked layer (branch name and tip), or the
// original --pr-base when nothing has published yet. A hot-reload successor
// cuts the next pass from this tip.
func (r *Runner) StackHead() (branch, tip string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stackHead, r.stackHeadTip
}

// StackPublished is how many layers this stacked run has opened PRs for.
func (r *Runner) StackPublished() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stackPublished
}

// Stats exposes the accumulated results.
func (r *Runner) Stats() *Stats { return r.st }

// Loops is the number of completed loops.
func (r *Runner) Loops() int {
	r.loopMu.Lock()
	defer r.loopMu.Unlock()
	return r.loopCount
}

func (r *Runner) completeLoop() int {
	r.loopMu.Lock()
	defer r.loopMu.Unlock()
	r.loopCount = nextLoopNo(r.loopCount)
	return r.loopCount
}

func (r *Runner) cleanWorktreeRoot() {
	if err := r.repo.CleanWorktreeRoot(); err != nil {
		r.log("Cannot clean the worktree root: %v", err)
	}
}

// nextLoopNo is the loop about to run, or the count after one completes:
// completed+1, held at math.MaxInt rather than wrapping negative. loopCount
// starts at zero and only this package increments it, so the ceiling needs
// MaxInt completed loops no run reaches; the guard matches queueSeq in
// loop.go and stackPass, whose inputs arrive from a handoff on disk. A
// wrapped loop number would publish a negative Loop and collide lane tags.
func nextLoopNo(completed int) int {
	if completed < math.MaxInt {
		return completed + 1
	}
	return math.MaxInt
}
