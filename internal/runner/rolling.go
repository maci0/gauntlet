// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"slices"
	"strconv"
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
}

// openLoop is a loop some lane has started and not every lane has finished.
type openLoop struct {
	left     int // reviews without a recorded result
	start    time.Time
	ins, del int
	lines    bool
}

// rolling is the queue of a --jobs run. Loops overlap: a lane that has run its
// share of one loop opens the next and carries on, so no lane idles until the
// slowest one is done. Which lane runs a review is still position%Jobs in
// that loop's seeded schedule. Guarded by Runner.pendingMu.
type rolling struct {
	queue   []laneItem // opened and not started, in loop then schedule order
	running []laneItem
	open    map[int]*openLoop
	next    int           // the next loop to open
	wake    chan struct{} // closed and replaced whenever a waiting lane should look again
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

func (r *Runner) wakeLanesLocked() {
	if r.roll != nil {
		close(r.roll.wake)
		r.roll.wake = make(chan struct{})
	}
}

// nextFor hands lane its next review, opening the next loop when the lane has
// run its share of every open one. It waits while an earlier loop's pass of
// that review is still running, so a review never works on the tree twice at
// once. False means the lane is done: the run is stopping, the loops are used
// up, or the schedule has no slot for this lane.
func (r *Runner) nextFor(ctx context.Context, lane int) (laneItem, bool) {
	for {
		if ctx.Err() != nil || r.soft.Load() || r.finish.Load() || r.budgetExhausted() != "" {
			return laneItem{}, false
		}
		r.pendingMu.Lock()
		ro := r.roll
		stop, wait := r.workerTurnLocked(lane, r.cfg.MaxLoops <= 0 || ro.next <= r.cfg.MaxLoops)
		if stop {
			r.pendingMu.Unlock()
			return laneItem{}, false
		}
		if wait {
			wake := ro.wake
			r.pendingMu.Unlock()
			select {
			case <-wake:
			case <-ctx.Done():
			}
			continue
		}
		shared := r.workers.shared
		i := slices.IndexFunc(ro.queue, func(q laneItem) bool { return shared || q.lane == lane })
		if i < 0 {
			openLane := lane
			if shared {
				openLane = 0
			}
			loopNo, opened := r.openNextLocked(openLane)
			if !opened {
				r.workerFinishedLocked(lane)
				r.pendingMu.Unlock()
				return laneItem{}, false
			}
			r.wakeLanesLocked()
			r.pendingMu.Unlock()
			r.bus.Publish(Event{Kind: EvLoopStart, Dir: r.cfg.Dir, Loop: loopNo, Total: r.perLoop()})
			// No slot of this lane's in the opened loop (a short resume
			// remainder) still loops: a later loop may have one.
			continue
		}
		blocked := func(q laneItem) bool {
			return slices.ContainsFunc(ro.running, func(o laneItem) bool {
				return o.review == q.review && o.loop < q.loop
			})
		}
		if shared {
			i = slices.IndexFunc(ro.queue, func(q laneItem) bool { return !blocked(q) })
		} else if blocked(ro.queue[i]) {
			i = -1
		}
		if i < 0 {
			wake := ro.wake
			r.pendingMu.Unlock()
			select {
			case <-wake:
			case <-ctx.Done():
			}
			continue
		}
		q := ro.queue[i]
		ro.queue = slices.Delete(ro.queue, i, i+1)
		ro.running = append(ro.running, q)
		r.workerClaimLocked(lane, q)
		r.pendingMu.Unlock()
		return q, true
	}
}

// openNextLocked queues the next loop's schedule, split across the lanes by
// position. It refuses past --max-loops, and for a lane the schedule is too
// short to ever reach, which would otherwise open loops forever.
func (r *Runner) openNextLocked(lane int) (loopNo int, opened bool) {
	ro := r.roll
	loopNo = ro.next
	if r.cfg.MaxLoops > 0 && loopNo > r.cfg.MaxLoops {
		return 0, false
	}
	if lane >= r.laneExitWidth() {
		return 0, false
	}
	// order locks pendingMu to consume r.resume, so it self-deadlocks
	// here where nextFor already holds it. Consume the resume queue
	// inline instead, under the lock held; only the first loop has one.
	resume := r.resume
	r.resume = nil
	var order []string
	if len(resume) > 0 {
		order = resume
	} else {
		order = append([]string(nil), r.cfg.Reviews...)
		// Same key construction as the sequential shuffle in loop.go: the
		// prefix is fixed for the whole shuffle, so it is built once and
		// only the per-step index is formatted, into a reused buffer.
		// fmt.Sprintf per step boxed both ints through the format engine
		// per review; the key bytes fed to drawIndex are identical, so a
		// seeded run replays exactly. stackPass, not ResumeLoops+loopNo:
		// the handoff count comes from disk, and the plain sum wraps at
		// MaxInt to a negative pass whose shuffle disagrees with the
		// sequential schedule.
		keyPrefix := "shuffle\x00" + strconv.Itoa(r.stackPass(loopNo)) + "\x00"
		keyBuf := make([]byte, 0, len(keyPrefix)+20)
		for i := len(order) - 1; i > 0; i-- {
			key := string(strconv.AppendInt(append(keyBuf[:0], keyPrefix...), int64(i), 10))
			j := drawIndex(r.seed, key, i+1)
			order[i], order[j] = order[j], order[i]
		}
		if n := r.cfg.MaxReviews; n > 0 && n < len(order) {
			order = order[:n]
		}
	}
	if len(order) == 0 {
		return 0, false
	}
	jobs := max(r.cfg.Jobs, 1)
	i := 0
	for _, name := range order {
		// A negative count queues one copy like the absent 0 (the loop
		// below runs max(parts, 1) times), so the item carries 0, not
		// the raw negative: part/parts log lines would read "1/-3", and
		// q.parts > 0 is the split discriminator runLane branches on.
		// parseSplit bounds the flag path to >= 2; a Config built outside
		// it can still carry the negative.
		parts := max(r.cfg.Split[name], 0)
		for part := range max(parts, 1) {
			// Consecutive positions, so the copies of one pass land in
			// different lanes and run side by side.
			ro.queue = append(ro.queue, laneItem{review: name, loop: loopNo, lane: i % jobs, idx: i / jobs,
				part: part + 1, parts: parts})
			i++
		}
	}
	ro.open[loopNo] = &openLoop{left: i, start: r.now()}
	ro.next++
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
	perLoop := r.perLoop()
	width := perLoop
	for _, n := range r.cfg.Split {
		if n > 1 {
			if w := saturatingMul(perLoop, n); w > width {
				width = w
			}
		}
	}
	resumeWidth := 0
	for _, name := range r.resume {
		resumeWidth = saturatingAdd(resumeWidth, max(r.cfg.Split[name], 1))
	}
	if resumeWidth > width {
		width = resumeWidth
	}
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
	if i := slices.Index(ro.running, q); i >= 0 {
		ro.running = slices.Delete(ro.running, i, i+1)
	}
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
// waiting on it.
func (r *Runner) settle(q laneItem, res Result) {
	r.st.Add(res)
	r.pendingMu.Lock()
	ro := r.roll
	if i := slices.Index(ro.running, q); i >= 0 {
		ro.running = slices.Delete(ro.running, i, i+1)
	}
	if ol := ro.open[q.loop]; ol != nil {
		ol.left--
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
	}
}

// closeLoop runs the loop-end steps and counts the loop. The steps hold the
// merge lock: other lanes keep reviewing, and their landings wait, so the
// commit step and the --merge-into merge see a launch checkout nothing else
// is writing.
func (r *Runner) closeLoop(ctx context.Context, ol *openLoop) {
	if r.cfg.JobsTarget == "" {
		r.mergeMu.Lock()
		if r.cfg.Commit || r.cfg.Push {
			r.runCommitStep(ctx)
		}
		r.mergeStep(ctx, nextLoopNo(r.Loops()))
		r.mergeMu.Unlock()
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
		if r.finish.Load() {
			r.pendingMu.Lock()
			r.workerResultLocked(lane, "")
			r.pendingMu.Unlock()
			// Another lane's probe tripped while this lane was taking.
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
	if r.cfg.Jobs < 2 || next > 1 {
		if err := r.prepareWorktreeMode(ctx); err != nil {
			r.log("Cannot switch to parallel workers: %v", err)
			return false
		}
	}
	defer r.repo.CleanWorktreeRoot()
	base, err := r.repo.Tip(ctx, r.jobsBase(ctx))
	if err != nil {
		if r.cfg.JobsTarget != "" {
			r.log("Cannot read %s: %v", r.jobsBase(ctx), err)
			r.st.addCommitFail()
			return true
		}
		r.log("Cannot read HEAD, falling back to sequential: %v", err)
		return false
	}
	if r.cfg.JobsTarget == "" {
		branch, err := r.repo.CurrentBranch(ctx)
		if err != nil {
			r.log("Cannot read the current branch, falling back to sequential: %v", err)
			return false
		}
		if branch == "" {
			r.log("Detached HEAD: merges would be lost, falling back to sequential")
			return false
		}
	}

	lanes := make([]*gitx.Worktree, jobs)
	for i := range lanes {
		wt, err := r.addLane(ctx, i, base)
		if err != nil {
			r.log("Cannot create lane %d: %v", i, err)
			r.removeLanes(ctx, lanes[:i])
			if r.cfg.JobsTarget != "" {
				r.st.addCommitFail()
				return true
			}
			return false
		}
		lanes[i] = wt
	}
	r.pendingMu.Lock()
	desired := r.workerJobsLocked()
	if r.cfg.Jobs < 2 && desired == 1 {
		r.pendingMu.Unlock()
		r.removeLanes(ctx, lanes)
		return false
	}
	r.roll = newRolling()
	r.roll.next = next
	p := &r.workers
	p.wake = make(chan struct{})
	p.jobs = desired
	p.lanes = make([]liveWorker, jobs)
	p.shared = jobs != r.cfg.Jobs || p.jobs != jobs
	for i := range lanes {
		p.lanes[i] = liveWorker{enabled: true, live: true}
	}
	p.resize(p.jobs)
	r.pendingMu.Unlock()
	for i, wt := range lanes {
		r.startLane(ctx, i, wt)
	}
	r.coordinateLanes(ctx)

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
			r.publishReviewEnd(res, q.loop, "", "", 1)
		}
		r.progress()
		return true
	}
	why := r.budgetExhausted()
	if why != "" {
		// The lanes stopped because a budget ran out, not because they were
		// interrupted: what they ran still commits and merges.
		r.log("%s budget exhausted, finishing up", why)
		r.budgetStop.Store(true)
		r.pendingMu.Lock()
		r.roll.queue = nil
		r.pendingMu.Unlock()
	}
	if !r.finish.Load() && why == "" {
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
