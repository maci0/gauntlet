// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
)

func (r *Runner) scheduledReviewsLocked() []string {
	if len(r.live.reviews) == 0 || r.cfg.StackedPRs {
		return r.cfg.Reviews
	}
	var order []string
	added := make(map[string]int)
	for _, name := range r.cfg.Reviews {
		review := r.live.reviews[name]
		if !review.disabled && (review.weight == nil || added[name] < *review.weight) {
			order = append(order, name)
			added[name]++
		}
	}
	for _, name := range r.reviewRosterLocked() {
		review := r.live.reviews[name]
		if !review.disabled && review.weight != nil {
			for i := added[name]; i < *review.weight; i++ {
				order = append(order, name)
			}
		}
	}
	return order
}

func (r *Runner) removeReviewLocked(name string) {
	remove := func(s string) bool { return s == name }
	r.live.next = slices.DeleteFunc(r.live.next, remove)
	r.live.once = slices.DeleteFunc(r.live.once, remove)
	if r.cfg.StackedPRs {
		return
	}
	r.resume = slices.DeleteFunc(r.resume, remove)
	r.pending = slices.DeleteFunc(r.pending, func(q queued) bool { return q.review == name })
	if r.roll != nil {
		r.roll.queue = slices.DeleteFunc(r.roll.queue, func(q laneItem) bool {
			if q.review != name || r.splitStartedLocked(q) {
				return false
			}
			r.roll.open[q.loop].left--
			return true
		})
	}
}

func (r *Runner) skipReviewLocked(name string) bool {
	for i, q := range r.pending {
		if q.review == name && !q.skip {
			if r.cfg.StackedPRs {
				r.pending[i].skip = true
			} else {
				r.pending = slices.Delete(r.pending, i, i+1)
			}
			return true
		}
	}
	if r.roll == nil {
		return false
	}
	for i, q := range r.roll.queue {
		if q.review == name && !r.splitStartedLocked(q) {
			end := r.groupEndLocked(i)
			r.roll.queue = slices.Delete(r.roll.queue, i, end)
			r.roll.open[q.loop].left -= end - i
			return true
		}
	}
	return false
}

const maxPendingControlItems = 4096

func (r *Runner) insertReviewLocked(name string, first, promote bool) error {
	if r.soft.Load() || r.finish.Load() || r.workers.closed || r.budgetExhausted() != "" {
		return errors.New("the run is stopping")
	}
	if promote {
		if r.roll != nil {
			for i, q := range r.roll.queue {
				if q.review == name && !r.splitStartedLocked(q) {
					start := r.prioritySlotLocked(q.loop, i)
					r.moveGroupLocked(start, i, r.groupEndLocked(i))
					return nil
				}
			}
		} else if i := slices.IndexFunc(r.pending, func(q queued) bool { return q.review == name }); i >= 0 {
			q := r.pending[i]
			copy(r.pending[1:i+1], r.pending[:i])
			r.pending[0] = q
			return nil
		}
	}
	pending := len(r.pending)
	for _, staged := range [][]string{r.live.next, r.live.once} {
		for _, review := range staged {
			pending = saturatingAdd(pending, max(r.splitLocked(review), 1))
		}
	}
	if r.roll != nil {
		pending = saturatingAdd(pending, len(r.roll.queue))
	}
	if pending > maxPendingControlItems-max(r.splitLocked(name), 1) {
		return errors.New("too many queued reviews for another insertion")
	}
	if r.roll == nil && (r.live.seqOpen || len(r.pending)+len(r.taken) > 0) {
		q := r.queueItemLocked(name)
		if first {
			r.pending = slices.Insert(r.pending, 0, q)
		} else {
			r.pending = append(r.pending, q)
		}
		return nil
	}
	next := nextLoopNo(max(r.live.current, r.Loops()))
	if ro := r.roll; ro != nil {
		next = ro.next
		loop := ro.next - 1
		if ro.open[loop] != nil {
			i := len(ro.queue)
			if first {
				i = r.prioritySlotLocked(loop, i)
			}
			r.addRollingReviewLocked(i, loop, name, true)
			return nil
		}
	}
	if !r.canOpenLocked(next) {
		return errors.New("no remaining loop can accept the review")
	}
	if first {
		r.live.next = append(r.live.next, name)
	} else {
		r.live.once = append(r.live.once, name)
	}
	return nil
}

// groupStart identifies a logical review even after extra shards get new lane slots.
func (q laneItem) groupStart(jobs int) int {
	if q.slot != 0 {
		return q.slot - 1
	}
	return q.lane + q.idx*jobs - max(q.part-1, 0)
}

func (r *Runner) sameGroupLocked(a, b laneItem) bool {
	jobs := max(r.cfg.Jobs, 1)
	return a.loop == b.loop && a.review == b.review && a.groupStart(jobs) == b.groupStart(jobs)
}

func (r *Runner) groupEndLocked(start int) int {
	queue := r.roll.queue
	end := start + 1
	for end < len(queue) && r.sameGroupLocked(queue[start], queue[end]) {
		end++
	}
	return end
}

func (r *Runner) splitStartedLocked(q laneItem) bool {
	loop := r.roll.open[q.loop]
	return q.parts > 0 && loop != nil && loop.started[q.groupStart(max(r.cfg.Jobs, 1))]
}

func (r *Runner) resizeSplitLocked(name string, parts int) {
	if r.roll == nil {
		return
	}
	ro := r.roll
	jobs := max(r.cfg.Jobs, 1)
	for i := 0; i < len(ro.queue); {
		q := ro.queue[i]
		end := r.groupEndLocked(i)
		if q.review != name || q.parts == parts || r.splitStartedLocked(q) {
			i = end
			continue
		}
		width := max(parts, 1)
		loop := ro.open[q.loop]
		replacement := make([]laneItem, width)
		copy(replacement, ro.queue[i:end])
		for part := range replacement {
			if part >= end-i {
				lane := (q.lane + part) % jobs
				replacement[part] = laneItem{review: name, loop: q.loop, lane: lane,
					idx: loop.width/jobs + 1}
				loop.width = replacement[part].idx*jobs + lane + 1
			}
			replacement[part].slot = q.groupStart(jobs) + 1
			replacement[part].part, replacement[part].parts = part+1, parts
		}
		loop.left += width - (end - i)
		ro.queue = slices.Replace(ro.queue, i, end, replacement...)
		i += width
	}
}

func (r *Runner) prioritySlotLocked(loop, before int) int {
	queue := r.roll.queue
	for before > 0 && queue[before-1].loop == loop && !r.splitStartedLocked(queue[before-1]) {
		before--
	}
	return before
}

func (r *Runner) moveGroupLocked(start, from, end int) {
	if start == from {
		return
	}
	queue := r.roll.queue
	group := slices.Clone(queue[from:end])
	copy(queue[start+len(group):end], queue[start:from])
	copy(queue[start:], group)
}

func (r *Runner) addRollingReviewLocked(at, loopNo int, name string, inserted bool) {
	ro := r.roll
	loop := ro.open[loopNo]
	jobs := max(r.cfg.Jobs, 1)
	parts := r.splitLocked(name)
	slot := 0
	if inserted {
		slot = loop.width + 1
	}
	for part := range max(parts, 1) {
		pos := loop.width
		ro.queue = slices.Insert(ro.queue, at+part, laneItem{review: name, loop: loopNo,
			lane: pos % jobs, idx: pos / jobs, part: part + 1, parts: parts, slot: slot})
		loop.width++
		loop.left++
	}
}

func (r *Runner) takeControlled(ctx context.Context) (queued, bool) {
	for !r.dispatchStopped(ctx) {
		r.pendingMu.Lock()
		if ctx.Err() != nil || r.soft.Load() || r.finish.Load() || len(r.pending) == 0 {
			r.pendingMu.Unlock()
			break
		}
		var until time.Time
		if !r.live.paused {
			for i, q := range r.pending {
				review := r.live.reviews[q.review]
				skip := r.cfg.StackedPRs && (q.skip || review.disabled)
				paused, deadline := review.pauseAt(r.now())
				if skip || !paused {
					taken := r.takeQueuedLocked(i)
					taken.skip = skip
					// Keep the taken identity aligned with recordTaken.
					r.taken[len(r.taken)-1] = taken
					r.pendingMu.Unlock()
					return taken, true
				}
				until = earlierDeadline(until, deadline)
				if r.cfg.StackedPRs {
					break
				}
			}
		}
		wake := r.controlWakeLocked()
		r.pendingMu.Unlock()
		r.waitSchedule(ctx, wake, until)
	}
	return queued{}, false
}

func (review liveReview) pauseAt(now time.Time) (bool, time.Time) {
	return review.paused || now.Before(review.until), review.until
}

func earlierDeadline(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

func (r *Runner) waitOpenSequential(ctx context.Context, loop int) bool {
	for !r.dispatchStopped(ctx) {
		r.pendingMu.Lock()
		if !r.canOpenLocked(loop) {
			r.pendingMu.Unlock()
			break
		}
		if !r.live.paused && (r.perLoopLocked() > 0 || len(r.resume)+len(r.live.next)+len(r.live.once) > 0) {
			r.live.current = loop
			if !r.cfg.StackedPRs {
				r.setPendingLocked(r.orderLocked(loop), 0)
				r.live.seqOpen = true
			}
			r.pendingMu.Unlock()
			return true
		}
		wake := r.controlWakeLocked()
		r.pendingMu.Unlock()
		r.waitSchedule(ctx, wake, time.Time{})
	}
	return false
}

func (r *Runner) reviewScope(review string, lane int, wt *gitx.Worktree) []string {
	if scope := r.splitScopeFor(lane, wt); len(scope) > 0 {
		return scope
	}
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if paths := r.live.reviews[review].paths; len(paths) > 0 {
		return paths
	}
	return r.cfg.Paths
}
