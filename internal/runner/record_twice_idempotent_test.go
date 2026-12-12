// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
)

// TestRecordTakenTwiceCountsOnce: a repeated record of one queue occurrence
// (a stack layer recorded on its way to publish, a stale retry) must fold
// into the stats once. The taken entry retires on the first record; the
// second finds nothing to retire and must not double-count tokens, lines,
// or the result row.
func TestRecordTakenTwiceCountsOnce(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	r.setPending([]string{"dup-review"})
	q, ok := r.takeNext()
	if !ok {
		t.Fatal("takeNext failed")
	}
	res := Result{Review: "dup-review", Agent: agent.Spec{Tool: "claude"}, Status: StatusOK,
		Tokens: 100, Ins: 3, Del: 2, HaveLines: true}
	r.recordTaken(res, q)
	r.recordTaken(res, q)
	if got := r.st.Tokens(); got != 100 {
		t.Fatalf("Tokens after recording twice = %d, want 100 (state reached once)", got)
	}
	if got := len(r.st.Results()); got != 1 {
		t.Fatalf("detail rows after recording twice = %d, want 1", got)
	}
	if ins, del, _, _, _, _ := r.st.Totals(); ins != 3 || del != 2 {
		t.Fatalf("line totals = %d/%d after recording twice, want 3/2", ins, del)
	}
}

// TestRecordSyntheticTwiceStillFolds: a synthetic record (seq < 0, minted
// per stack recovery failure and never taken) has no entry to retire, so
// each one folds. Two distinct synthetic failures must both count.
func TestRecordSyntheticTwiceStillFolds(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	r.recordTaken(Result{Review: "a-review", Status: StatusFail, Tokens: 10}, queued{review: "a-review", seq: -1})
	r.recordTaken(Result{Review: "b-review", Status: StatusFail, Tokens: 20}, queued{review: "b-review", seq: -1})
	if got := r.st.Tokens(); got != 30 {
		t.Fatalf("Tokens after two synthetic records = %d, want 30", got)
	}
}

// TestPutBackTwiceQueuesOnce: a repeated put-back of the item a lane took
// and then stopped on must queue it once. Queued twice, nextFor would hand
// the same item out twice and launch its agent twice for one schedule slot.
func TestPutBackTwiceQueuesOnce(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}, cfg: Config{Jobs: 2}}
	q := laneItem{review: "a-review", loop: 1}
	r.roll = &rolling{
		running: []laneItem{q},
		open:    map[int]*openLoop{1: {left: 1}},
		wake:    make(chan struct{}),
	}
	r.putBack(q)
	r.putBack(q)
	if got := len(r.roll.queue); got != 1 {
		t.Fatalf("queue length after putting back twice = %d, want 1", got)
	}
	if got := len(r.roll.running); got != 0 {
		t.Fatalf("running length after putting back twice = %d, want 0", got)
	}
}

// TestSettleTwiceCountsOnce: a repeated settle of one lane item must not
// fold its stats or loop totals twice, nor decrement the loop's remaining
// count a second time (which would end the loop before its other reviews).
func TestSettleTwiceCountsOnce(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	q := laneItem{review: "a-review", loop: 1}
	// nextFor leaves the taken item in running; settle retires it there.
	r.roll = &rolling{
		running: []laneItem{q},
		open:    map[int]*openLoop{1: {left: 2}},
		wake:    make(chan struct{}),
	}
	res := Result{Review: "a-review", Status: StatusOK, Tokens: 50, HaveLines: true, Ins: 4, Del: 1}
	r.settle(q, res)
	r.settle(q, res)
	if got := r.st.Tokens(); got != 50 {
		t.Fatalf("Tokens after settling twice = %d, want 50", got)
	}
	ol := r.roll.open[1]
	if ol.left != 1 {
		t.Fatalf("loop left = %d after settling one of two reviews twice, want 1", ol.left)
	}
	if ol.ins != 4 || ol.del != 1 {
		t.Fatalf("loop lines = %d/%d after settling twice, want 4/1", ol.ins, ol.del)
	}
}
