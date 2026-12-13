// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"slices"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
)

// laneItem is one scheduled review of a --jobs run: review idx of lane's
// share of loop.
type laneItem struct {
	review          string
	loop, lane, idx int
	// part and parts name which copy of a --split review this is, 1-based;
	// parts is 0 for a review that is not split.
	part, parts int
	slot        int // original group position plus one, after a live resize
}

// openLoop is a loop some lane has started and not every lane has finished.
type openLoop struct {
	left         int          // reviews without a recorded result
	width        int          // next unused lane position
	started      map[int]bool // split groups with a dispatched part
	start        time.Time
	ins, del     int
	lines        bool
	policyBefore string
}

// rolling is the queue of a --jobs run. Loops overlap: a lane that has run its
// share of one loop opens the next and carries on, so no lane idles until the
// slowest one is done. Which lane runs a review is still position%Jobs in
// that loop's seeded schedule. Guarded by Runner.pendingMu.
type rolling struct {
	queue         []laneItem // opened and not started, in loop then schedule order
	running       []laneItem
	open          map[int]*openLoop
	jobs          int           // slot numbering for the handoff
	next          int           // the next loop to open
	policyOpening bool          // a lane is sampling policyLoopStart for next outside pendingMu
	wake          chan struct{} // closed and replaced whenever a waiting lane should look again
}

// wakeLanes makes every lane waiting in nextFor look at the queue again.
func (r *Runner) wakeLanes() {
	r.pendingMu.Lock()
	r.wakeLanesLocked()
	if r.workers.wake != nil {
		r.workers.signal()
	}
	r.pendingMu.Unlock()
}

// nextFor takes a lane's next item or opens another loop for it.
func (r *Runner) nextFor(ctx context.Context, lane int) (laneItem, bool) {
	for ctx.Err() == nil && !r.soft.Load() && !r.finish.Load() && !r.stopForBudget() {
		r.pendingMu.Lock()
		ro := r.roll
		if ctx.Err() != nil || r.soft.Load() || r.finish.Load() {
			r.pendingMu.Unlock()
			break
		}
		wake := ro.wake
		if r.live.lanes {
			if oldest := ro.open[nextLoopNo(r.Loops())]; oldest != nil && oldest.left == 0 {
				r.pendingMu.Unlock()
				r.endLoops(ctx)
				continue
			}
		}
		more := r.canOpenLocked(ro.next)
		stop, park := r.workerTurnLocked(lane, more)
		if stop {
			r.pendingMu.Unlock()
			return laneItem{}, false
		}
		if !more && len(ro.queue)+len(ro.running) == 0 {
			r.workerFinishedLocked(lane)
			r.pendingMu.Unlock()
			break
		}
		if park || r.live.paused {
			r.pendingMu.Unlock()
			r.waitSchedule(ctx, wake, time.Time{})
			continue
		}
		shared := r.workers.shared
		i := slices.IndexFunc(ro.queue, func(q laneItem) bool { return shared || q.lane == lane })
		if i < 0 {
			openLane := lane
			if shared {
				openLane = 0
			}
			track := r.tracksUnchangedLoops()
			if track && (ro.next > nextLoopNo(r.Loops()) || ro.policyOpening) {
				r.pendingMu.Unlock()
				r.waitSchedule(ctx, wake, time.Time{})
				continue
			}
			var policyBefore string
			if track && r.canOpenNextLocked(openLane) {
				targetLoop := ro.next
				ro.policyOpening = true
				r.pendingMu.Unlock()
				policyBefore = r.policyLoopStart(ctx, targetLoop)
				r.pendingMu.Lock()
				ro.policyOpening = false
				if ctx.Err() != nil || r.soft.Load() || r.finish.Load() {
					r.wakeLanesLocked()
					r.pendingMu.Unlock()
					break
				}
			}
			loopNo, opened := r.openNextLocked(openLane)
			if opened && track {
				ro.open[loopNo].policyBefore = policyBefore
			} else if track {
				r.wakeLanesLocked()
			}
			wait := r.live.lanes && (len(ro.open)+len(ro.queue)+len(ro.running) > 0 ||
				r.canOpenLocked(ro.next) && r.perLoopLocked() == 0)
			if !opened && !wait {
				r.workerFinishedLocked(lane)
			}
			total := r.perLoopLocked()
			r.pendingMu.Unlock()
			if opened {
				r.bus.Publish(Event{Kind: EvLoopStart, Dir: r.cfg.Dir, Loop: loopNo, Total: total})
				continue
			}
			if !wait {
				break
			}
			r.waitSchedule(ctx, wake, time.Time{})
			continue
		}
		i, until := r.readyLaneItemLocked(i, lane, shared)
		if i < 0 {
			r.pendingMu.Unlock()
			r.waitSchedule(ctx, wake, until)
			continue
		}
		q := ro.queue[i]
		if q.parts > 0 {
			if loop := ro.open[q.loop]; loop != nil {
				if loop.started == nil {
					loop.started = make(map[int]bool)
				}
				loop.started[q.groupStart(max(r.cfg.Jobs, 1))] = true
			}
		}
		ro.queue = slices.Delete(ro.queue, i, i+1)
		ro.running = append(ro.running, q)
		if r.workers.lanes != nil {
			r.workers.lanes[lane].review = q.review
		}
		r.pendingMu.Unlock()
		return q, true
	}
	return laneItem{}, false
}

// A review pause lets its lane take other work from the same loop.
func (r *Runner) readyLaneItemLocked(first, lane int, shared bool) (int, time.Time) {
	queue := r.roll.queue
	loop := queue[first].loop
	var until time.Time
	now := r.now()
	for i := first; i < len(queue) && (shared || queue[i].loop == loop); i++ {
		q := queue[i]
		if !shared && q.lane != lane {
			continue
		}
		if paused, deadline := r.live.reviews[q.review].pauseAt(now); paused && !r.splitStartedLocked(q) {
			until = earlierDeadline(until, deadline)
			continue
		}
		if !r.overlapLocked(i) {
			return i, time.Time{}
		}
		if !shared {
			break
		}
	}
	return -1, until
}

func (r *Runner) overlapLocked(i int) bool {
	ro := r.roll
	q := ro.queue[i]
	blocked := func(other laneItem) bool {
		return other.review == q.review && (other.loop < q.loop ||
			r.live.lanes && other.loop == q.loop && (q.parts > 0 || other.parts > 0) && !r.sameGroupLocked(other, q))
	}
	return slices.ContainsFunc(ro.running, blocked) ||
		r.live.lanes && slices.ContainsFunc(ro.queue[:i], blocked)
}

const maxOpenRollingLoops = 2 // one loop of lookahead

func (r *Runner) canOpenNextLocked(lane int) bool {
	ro := r.roll
	loopNo := ro.next
	if !r.canOpenLocked(loopNo) || lane >= r.laneExitWidth() {
		return false
	}
	if r.live.lanes {
		if len(ro.open) >= maxOpenRollingLoops {
			return false
		}
		if latest := ro.open[loopNo-1]; latest != nil && latest.left > 0 && lane >= latest.width {
			return false
		}
		// Do not accumulate loops behind a paused item while another lane
		// keeps finding work. Existing open loops can still drain.
		now := r.now()
		for _, q := range ro.queue {
			if paused, _ := r.live.reviews[q.review].pauseAt(now); paused && !r.splitStartedLocked(q) {
				return false
			}
		}
	}
	return true
}

func (r *Runner) openNextLocked(lane int) (loopNo int, opened bool) {
	if !r.canOpenNextLocked(lane) {
		return 0, false
	}
	ro := r.roll
	loopNo = ro.next
	order := r.orderLocked(loopNo)
	ro.jobs = max(r.cfg.Jobs, 1)
	ro.open[loopNo] = &openLoop{start: r.now()}
	for _, name := range order {
		r.addRollingReviewLocked(len(ro.queue), loopNo, name, false)
	}
	ro.next++
	r.wakeLanesLocked()
	return loopNo, true
}

// saturatingMul is a*b held at the largest int, for the lane gate widths
// below: a split count from a Config built outside parseSplit (a handoff,
// a test) can be past the point where the product wraps negative, and a
// negative width reads as no lane alive at all. The flag path bounds both
// factors (reviews in memory, splits at the --jobs ceiling), so this only
// turns a wrapped gate into a saturated one. saturatingAdd is its sum form.
func saturatingMul(a, b int) int {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > int(^uint(0)>>1)/b {
		return int(^uint(0) >> 1)
	}
	return a * b
}

func saturatingAdd(a, b int) int {
	if b <= 0 {
		return a
	}
	if a <= 0 {
		return b
	}
	if a > int(^uint(0)>>1)-b {
		return int(^uint(0) >> 1)
	}
	return a + b
}

// laneExitWidth is the widest loop left to open, in expanded (split) items:
// the count of lanes that must stay alive because a later loop may give
// them a slot. With several split reviews --max-reviews can leave a loop
// holding any one of them, so the gate needs the widest split value, not
// the first map order offered: a lane past that gate would exit before a
// loop whose widest review reaches it. The resume remainder expands by
// the same parts, for the same reason. Gate only: the queue itself assigns
// by position%Jobs, so a wider gate starts no extra work.
//
// Caller holds pendingMu (nextFor does). The former laneGateWidth helper
// re-acquired pendingMu itself and saturated perLoop*n by plain wrap,
// which self-deadlocked here and could still wrap negative; its resume
// term folded len(r.resume) unexpanded, which laneExitWidth supersedes.
func (r *Runner) laneExitWidth() int {
	perLoop := r.perLoopLocked()
	width := perLoop
	for _, n := range r.cfg.Split {
		if n > 1 {
			if w := saturatingMul(perLoop, n); w > width {
				width = w
			}
		}
	}
	for _, review := range r.live.reviews {
		if review.split != nil {
			width = max(width, saturatingMul(perLoop, *review.split))
		}
	}
	for _, name := range r.live.next {
		width = saturatingAdd(width, max(r.splitLocked(name), 1))
	}
	for _, name := range r.live.once {
		width = saturatingAdd(width, max(r.splitLocked(name), 1))
	}
	resumeWidth := 0
	for _, name := range r.resume {
		resumeWidth = saturatingAdd(resumeWidth, max(r.splitLocked(name), 1))
	}
	width = max(width, resumeWidth)

	return width
}

// putBack returns a taken item to its scheduled slot and wakes the lanes,
// so no taken item is lost from every loop count. The item leaves running
// in the same locked section: left in both, Unfinished would count it twice
// while the queue hands it out once. Its slot is its loop, then schedule
// position lane+idx*Jobs -- the order queue holds and Unfinished promises
// ("the ones not started, in scheduled order"), and a successor handed
// Pending reads. Head of its lane's share alone would restore this lane's
// order while scrambling the global one whenever another lane's queued
// items sit between its neighbours. Only this lane takes its items, so no
// other lane's items move.
func (r *Runner) putBack(q laneItem) {
	r.pendingMu.Lock()
	ro := r.roll
	i := slices.Index(ro.running, q)
	if i < 0 {
		// Not running: already put back (or settled). Requeueing again
		// would hand this item out a second time and launch its agent
		// twice, so a repeat put-back is a no-op.
		r.pendingMu.Unlock()
		return
	}
	ro.running = slices.Delete(ro.running, i, i+1)
	jobs := max(r.cfg.Jobs, 1)
	pos := q.lane + q.idx*jobs
	at := len(ro.queue)
	for i, queued := range ro.queue {
		if queued.loop > q.loop || (queued.loop == q.loop && queued.lane+queued.idx*jobs > pos) {
			at = i
			break
		}
	}
	ro.queue = slices.Insert(ro.queue, at, q)
	close(ro.wake)
	ro.wake = make(chan struct{})
	r.pendingMu.Unlock()
}

// settle files one lane review's result against its loop and wakes the lanes
// waiting on it. The running entry is the dedup token, as the taken entry
// is for recordTaken: only the settle that retires it folds the result and
// decrements the loop's remaining count. A repeat settle of an item no
// longer running is a no-op, so a retried settle cannot double-count
// tokens or end the loop before its other reviews settle.
func (r *Runner) settle(q laneItem, res Result) {
	r.pendingMu.Lock()
	ro := r.roll
	i := slices.Index(ro.running, q)
	if i < 0 {
		r.pendingMu.Unlock()
		return // already settled: no second fold
	}
	ro.running = slices.Delete(ro.running, i, i+1)
	r.st.Add(res)
	if ol := ro.open[q.loop]; ol != nil {
		ol.left--
		if q.parts > 0 {
			r.releaseSplitGroupLocked(ol, q)
		}
		if res.HaveLines {
			addBounded(&ol.ins, res.Ins)
			addBounded(&ol.del, res.Del)
			ol.lines = true
		}
	}
	close(ro.wake)
	ro.wake = make(chan struct{})
	r.pendingMu.Unlock()
	r.progress()
}

// endLoops closes every loop whose reviews all have results, oldest first.
// Each lane runs its share of a loop before its share of the next, so loops
// finish in order, and endMu keeps two lanes from closing loops at once.
func (r *Runner) endLoops(ctx context.Context) {
	r.endMu.Lock()
	defer r.endMu.Unlock()
	for {
		loopNo := nextLoopNo(r.Loops())
		r.pendingMu.Lock()
		ol := r.roll.open[loopNo]
		done := ol != nil && ol.left == 0
		if done {
			delete(r.roll.open, loopNo)
		}
		r.pendingMu.Unlock()
		if !done {
			return
		}
		r.closeLoop(ctx, ol)
		r.wakeLanes()
	}
}

// closeLoop runs the loop-end steps and counts the loop. The steps hold the
// merge lock: other lanes keep reviewing, and their landings wait, so the
// commit step and the --merge-into merge see a launch checkout nothing else
// is writing.
func (r *Runner) closeLoop(ctx context.Context, ol *openLoop) {
	loop := nextLoopNo(r.Loops())
	r.mu.Lock()
	for key := range r.splits {
		if key.loop == loop {
			delete(r.splits, key)
		}
	}
	r.mu.Unlock()
	if r.cfg.JobsTarget == "" {
		r.mergeMu.Lock()
		if r.cfg.Commit || r.cfg.Push {
			r.runCommitStep(ctx)
		}
		r.mergeStep(ctx, nextLoopNo(r.Loops()))
		r.mergeMu.Unlock()
	}
	if ol.left == 0 && r.policyLoopDone(ctx, ol.policyBefore) {
		r.log("Stopping after consecutive unchanged loops")
		r.RequestFinish()
	}
	r.loopMu.Lock()
	r.loopCount = nextLoopNo(r.loopCount)
	loops := r.loopCount
	r.loopMu.Unlock()
	ev := Event{Kind: EvLoopEnd, Dir: r.cfg.Dir, Loop: loops, Elapsed: max(r.now().Sub(ol.start), 0).Seconds()}
	if ol.lines {
		ev.Ins, ev.Del = new(ol.ins), new(ol.del)
	}
	// Published before progress, as in the sequential loop: the triggered
	// checkpoint cites this loop count.
	r.bus.Publish(ev)
	r.progress()
	r.wakeLanes()
}

// runLane runs one persistent lane until nextFor has nothing more for it.
// The lane keeps one worktree across reviews, so prompts share a working
// directory. Cache reuse depends on the agent and provider.
func (r *Runner) runLane(ctx context.Context, wt *gitx.Worktree, lane int) {
	for {
		// One probe per attempt this lane actually starts, and none on the way
		// out: asked before nextFor takes an item, a probe that spends the
		// window leaves the queue untouched, so the item is handed over or
		// counted by the drain below instead of sitting in running with no
		// settle. nextFor then refuses it on the same flag.
		r.checkUsageLimit(ctx)
		if r.finish.Load() {
			return // the probe just spent the window: nothing more starts
		}
		q, ok := r.nextFor(ctx, lane)
		if !ok {
			return
		}
		if r.finish.Load() || r.budgetStop.Load() {
			r.pendingMu.Lock()
			r.workerResultLocked(lane, "")
			r.pendingMu.Unlock()
			// Another lane stopped the run while this lane was taking.
			r.putBack(q)
			return
		}
		var res Result
		if q.parts > 0 {
			res = r.runSplitPart(ctx, wt, q, lane)
		} else {
			res = r.runLaneReview(ctx, wt, q, lane)
		}
		r.pendingMu.Lock()
		r.workerResultLocked(lane, res.Status)
		r.pendingMu.Unlock()
		r.settle(q, res)
		r.endLoops(ctx)
	}
}

// runLanes runs a --jobs run to its end on persistent lane worktrees. It
// returns false, having started nothing, when lanes cannot be set up and the
// run should go on in place instead.
func (r *Runner) runLanes(ctx context.Context, jobs int) bool {
	next := nextLoopNo(r.Loops())
	restoring := r.hasResumeWorkerSlots()
	setupFailed := func(format string, args ...any) bool {
		if restoring || r.cfg.JobsTarget != "" {
			r.log(format, args...)
			r.st.addCommitFail()
			return true
		}
		r.log(format+", falling back to sequential", args...)
		return false
	}
	if r.cfg.Jobs < 2 || next > 1 {
		if err := r.prepareWorktreeMode(ctx); err != nil {
			return setupFailed("Cannot prepare isolated workers: %v", err)
		}
	}
	defer func() {
		if err := r.repo.CleanWorktreeRoot(); err != nil {
			r.log("Cannot clean the worktree root: %v", err)
		}
	}()
	base, err := r.repo.Tip(ctx, r.jobsBase(ctx))
	if err != nil {
		return setupFailed("Cannot read %s: %v", r.jobsBase(ctx), err)
	}
	if r.cfg.JobsTarget == "" {
		branch, err := r.repo.CurrentBranch(ctx)
		if err != nil {
			return setupFailed("Cannot read the current branch: %v", err)
		}
		if branch == "" {
			return setupFailed("Detached HEAD: merges would be lost")
		}
	}

	initialJobs := jobs
	if restoring {
		initialJobs = 0 // The coordinator starts only the restored enabled IDs.
	}
	lanes := make([]*gitx.Worktree, initialJobs)
	for i := range lanes {
		wt, err := r.addLane(ctx, i, base)
		if err != nil {
			r.removeLanes(ctx, lanes[:i])
			return setupFailed("Cannot create lane %d: %v", i, err)
		}
		lanes[i] = wt
	}
	r.pendingMu.Lock()
	desired := r.workerJobsLocked()
	if !restoring && r.cfg.Jobs < 2 && desired == 1 {
		r.pendingMu.Unlock()
		r.removeLanes(ctx, lanes)
		return false
	}
	r.roll = newRolling()
	r.live.lanes = true
	r.roll.next = next
	p := &r.workers
	p.wake = make(chan struct{})
	p.jobs = desired
	p.lanes = make([]liveWorker, initialJobs)
	p.shared = jobs != r.cfg.Jobs || p.jobs != jobs
	for i := range lanes {
		p.lanes[i] = liveWorker{enabled: true, live: true}
	}
	if r.resumeWorkers != nil {
		r.restoreWorkerSlotsLocked()
	} else {
		p.resize(p.jobs)
	}
	r.pendingMu.Unlock()
	for i, wt := range lanes {
		r.startLane(ctx, i, wt)
	}
	r.coordinateLanes(ctx)

	if ctx.Err() == nil {
		r.endLoops(ctx)
	}
	r.pendingMu.Lock()
	queued := r.roll.queue
	if ctx.Err() != nil || r.finish.Load() {
		r.roll.queue = nil
	}
	r.pendingMu.Unlock()
	if ctx.Err() != nil {
		// A hard cancel has no successor to hand the queue to, so every
		// review an opened loop never started is recorded, not dropped.
		for _, q := range queued {
			res := r.interrupted(q.review)
			r.st.Add(res)
			r.publishReviewEnd(res, q.loop, noLane, "", "", 1)
		}
		r.progress()
		return true
	}
	if r.stopForBudget() {
		r.pendingMu.Lock()
		r.roll.queue = nil
		r.pendingMu.Unlock()
	}
	if !r.finish.Load() && !r.budgetStop.Load() {
		return true // every loop ran, or a soft stop left the queue for a successor
	}
	// A run that is ending on purpose counts its oldest unfinished loop as
	// its last, the way a single loop cut short always was.
	last := nextLoopNo(r.Loops())
	r.pendingMu.Lock()
	ol := r.roll.open[last]
	delete(r.roll.open, last)
	r.pendingMu.Unlock()
	if ol != nil {
		r.closeLoop(ctx, ol)
	}
	return true
}

func newRolling() *rolling {
	return &rolling{open: map[int]*openLoop{}, next: 1, wake: make(chan struct{})}
}
