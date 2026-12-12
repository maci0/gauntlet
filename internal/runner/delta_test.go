// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
)

// TestRunProbeRunsFnOnceUnderContention pins the singleflight contract in
// acp.go: concurrent lanes asking one probe key spawn the probe exactly
// once, every caller gets that answer, and a second wave is served from
// the memo without re-running. A fault that drops the in-flight wait (or
// the memo store) re-runs fn per lane: the count passes 1 and this fails.
// Uses a key no other test probes, so the process-lifetime memo cannot
// hand it a stale answer from an earlier test.
func TestRunProbeRunsFnOnceUnderContention(t *testing.T) {
	key := acpProbeKey{binary: "runprobe-once-test", dir: "once", path: "once", argv: "probe"}
	store := map[acpProbeKey]bool{}
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	fn := func() (bool, bool) {
		runs.Add(1)
		once.Do(func() { close(started) })
		<-release
		return true, true
	}
	const callers = 8
	results := make(chan bool, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() { results <- runProbe(store, key, fn) })
	}
	<-started
	close(release)
	wg.Wait()
	close(results)
	for got := range results {
		if !got {
			t.Fatal("probe answer = false, want the single run true")
		}
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("probe ran %d times under contention, want exactly once", n)
	}
	// Second wave: memo serves, fn never runs again.
	if got := runProbe(store, key, fn); !got {
		t.Fatal("memo answer = false, want true")
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("probe ran %d times after memo, want exactly once", n)
	}
}

// A waiter whose context cancels while the leader's probe is in flight
// returns the zero answer at once instead of parking until the leader
// finishes; the leader still stores its answer for the next caller.
func TestRunProbeWaiterReturnsOnContextCancel(t *testing.T) {
	key := acpProbeKey{binary: "runprobe-cancel-test", dir: "cancel", path: "cancel", argv: "probe"}
	store := map[acpProbeKey]bool{}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	fn := func() (bool, bool) {
		once.Do(func() { close(started) })
		<-release
		return true, true
	}
	leader := make(chan bool, 1)
	go func() { leader <- runProbe(store, key, fn) }()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	waiter := make(chan bool, 1)
	go func() { waiter <- runProbeCtx(ctx, store, key, fn) }()
	cancel()
	select {
	case got := <-waiter:
		if got {
			t.Fatal("cancelled waiter got the leader answer, want zero")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled waiter parked past its context")
	}
	close(release)
	if got := <-leader; !got {
		t.Fatal("leader answer = false, want true")
	}
	if got := runProbe(store, key, fn); !got {
		t.Fatal("memo answer after leader = false, want true")
	}
}

// A leader whose probe fn panics must retire its in-flight entry and wake
// its waiters: without cleanup the entry stays forever and every later
// caller parks on a call nobody will finish (Background-context callers
// have no cancellation to escape with). The panic itself still propagates
// to the leader's caller; the waiter retries as the next leader.
func TestRunProbePanicReleasesWaiters(t *testing.T) {
	key := acpProbeKey{binary: "runprobe-panic-test", dir: "panic", path: "panic", argv: "probe"}
	store := map[acpProbeKey]bool{}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var calls atomic.Int32
	fn := func() (bool, bool) {
		if calls.Add(1) == 1 {
			once.Do(func() { close(started) })
			<-release
			panic("probe boom")
		}
		return true, true
	}
	leaderPanicked := make(chan any, 1)
	go func() {
		defer func() { leaderPanicked <- recover() }()
		_ = runProbe(store, key, fn)
	}()
	<-started
	waiter := make(chan bool, 1)
	go func() { waiter <- runProbe(store, key, fn) }()
	close(release)
	if got := <-leaderPanicked; got == nil {
		t.Fatal("leader panic was swallowed, want it propagated")
	}
	select {
	case got := <-waiter:
		if !got {
			t.Fatal("waiter after panic = false, want retry answer true")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waiter parked forever on the panicked leader's entry")
	}
	// The waiter's retry stored its answer: the memo serves now.
	if got := runProbe(store, key, fn); !got {
		t.Fatal("memo after waiter retry = false, want true")
	}
}

func TestDelta(t *testing.T) {
	tests := []struct {
		name          string
		before, after gitx.Stats
		wantIns       int
		wantDel       int
	}{
		{
			name:    "pure insertion",
			before:  gitx.Stats{},
			after:   gitx.Stats{Ins: 10},
			wantIns: 10,
		},
		{
			name:    "pure deletion",
			before:  gitx.Stats{},
			after:   gitx.Stats{Del: 7},
			wantDel: 7,
		},
		{
			name:    "add and delete in one review",
			before:  gitx.Stats{},
			after:   gitx.Stats{Ins: 5, Del: 3},
			wantIns: 5,
			wantDel: 3,
		},
		{
			// Deleting a file a previous review added moves Ins down and
			// Del up by the same count: one event, read two ways.
			name:    "revert of a previous insertion",
			before:  gitx.Stats{Ins: 10},
			after:   gitx.Stats{Ins: 0, Del: 10},
			wantDel: 10,
		},
		{
			// The partial case: three of ten added lines go back.
			name:    "partial revert of a previous insertion",
			before:  gitx.Stats{Ins: 10},
			after:   gitx.Stats{Ins: 7, Del: 3},
			wantDel: 3,
		},
		{
			name:    "restoration of a previous deletion",
			before:  gitx.Stats{Del: 10},
			after:   gitx.Stats{},
			wantIns: 10,
		},
		{
			// Adding lines and restoring deleted ones are two events, and
			// both count as insertions.
			name:    "insertion beside a restoration",
			before:  gitx.Stats{Del: 3},
			after:   gitx.Stats{Ins: 5},
			wantIns: 8,
		},
		{
			// Reverting ten prior additions (Ins 10 to 0, Del 5 to 10 pairs
			// five of them) and deleting five more at the baseline (Del 10
			// to 15) are ten deletions total, not five.
			name:    "revert plus baseline deletion",
			before:  gitx.Stats{Ins: 10, Del: 5},
			after:   gitx.Stats{Ins: 0, Del: 15},
			wantDel: 10,
		},
		{
			name:   "no change",
			before: gitx.Stats{Ins: 4, Del: 2},
			after:  gitx.Stats{Ins: 4, Del: 2},
		},
		{
			// A negative sample field is no count (Sample never
			// produces one): clamping at entry keeps a corrupt or
			// hand-built Stats from reading as phantom lines.
			name:   "negative before counts as zero",
			before: gitx.Stats{Ins: -5, Del: -3},
			after:  gitx.Stats{},
		},
		{
			name:   "negative after counts as zero",
			before: gitx.Stats{},
			after:  gitx.Stats{Ins: -7, Del: -2},
		},
		{
			// Samples saturate at MaxInt (gitx addLinesSaturating). Both
			// movements at once are MaxInt each; their plain sum wrapped
			// to -2, recording a review that added lines as deleting
			// them. The fix saturates the sum.
			name:    "both sides saturated",
			before:  gitx.Stats{Ins: 0, Del: math.MaxInt},
			after:   gitx.Stats{Ins: math.MaxInt, Del: 0},
			wantIns: math.MaxInt,
		},
		{
			name:    "both sides saturated reversed",
			before:  gitx.Stats{Ins: math.MaxInt, Del: 0},
			after:   gitx.Stats{Ins: 0, Del: math.MaxInt},
			wantDel: math.MaxInt,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ins, del := delta(tc.before, tc.after)
			if ins != tc.wantIns || del != tc.wantDel {
				t.Errorf("delta(%+v, %+v) = +%d/-%d, want +%d/-%d",
					tc.before, tc.after, ins, del, tc.wantIns, tc.wantDel)
			}
		})
	}
}

// TestDeltaMatchesPairingOracle pins delta's pairing arithmetic against
// the reading its comment states, over every small movement and the
// saturated corners the hand cases in TestDelta cannot cover: a drop in
// one sample pairs with at most an equal rise in the other, and the
// unpaired excess is a fresh insertion or deletion. The oracle is the
// plain clamped arithmetic (no saturating helpers), so a drift in
// subSat, negSat, or addSat -- a pairing that double-counts a revert, or
// an excess that vanishes at MaxInt -- fails here instead of passing as
// the plausible ordinary case.
func TestDeltaMatchesPairingOracle(t *testing.T) {
	oracle := func(before, after gitx.Stats) (int, int) {
		clamp := func(v int) int64 {
			if v < 0 {
				return 0
			}
			return int64(v)
		}
		dIns := clamp(after.Ins) - clamp(before.Ins)
		dDel := clamp(after.Del) - clamp(before.Del)
		// SatAdd64 mirrors addSat's rule in int64 without calling addSat:
		// the two movements can each be near MaxInt, and their plain
		// int64 sum overflows before any clamp could see it.
		satAdd64 := func(a, b int64) int {
			if a > int64(math.MaxInt)-b {
				return math.MaxInt
			}
			return int(a + b)
		}
		ins := satAdd64(max(dIns, 0), max(-dDel, 0))
		paired := min(max(-dIns, 0), max(dDel, 0))
		del := satAdd64(max(dDel, 0), max(-dIns, 0)-paired)
		return ins, del
	}
	vals := []int{0, 1, 2, 5, 10, math.MaxInt - 1, math.MaxInt}
	for _, bi := range vals {
		for _, bd := range vals {
			for _, ai := range vals {
				for _, ad := range vals {
					before, after := gitx.Stats{Ins: bi, Del: bd}, gitx.Stats{Ins: ai, Del: ad}
					gi, gd := delta(before, after)
					wi, wd := oracle(before, after)
					if gi != wi || gd != wd {
						t.Errorf("delta(%+v, %+v) = +%d/-%d, want oracle +%d/-%d", before, after, gi, gd, wi, wd)
					}
				}
			}
		}
	}
	// Negative fields clamp at entry (the hand cases cover the single
	// corners; the oracle clamps the same way, so pair them too).
	for _, before := range []gitx.Stats{{Ins: -5}, {Del: -3}, {Ins: -5, Del: -3}} {
		for _, after := range []gitx.Stats{{Ins: 4}, {Del: 2}, {Ins: -7, Del: -2}, {}} {
			gi, gd := delta(before, after)
			wi, wd := oracle(before, after)
			if gi != wi || gd != wd {
				t.Errorf("delta(%+v, %+v) = +%d/-%d, want oracle +%d/-%d", before, after, gi, gd, wi, wd)
			}
		}
	}
}

// TestStackPassSaturates pins the corrupt-handoff guard: a planted
// ResumeLoops at MaxInt must saturate, not wrap loop 1 to a negative pass
// whose shuffle keys and branch names collide with a fresh run's.
func TestStackPassSaturates(t *testing.T) {
	r := &Runner{cfg: Config{ResumeLoops: math.MaxInt}}
	if got := r.stackPass(1); got != math.MaxInt {
		t.Errorf("stackPass(1) at MaxInt = %d, want saturated %d", got, math.MaxInt)
	}
	if got := r.stackPass(0); got != math.MaxInt {
		t.Errorf("stackPass(0) at MaxInt = %d, want %d", got, math.MaxInt)
	}
	neg := &Runner{cfg: Config{ResumeLoops: math.MinInt}}
	if got := neg.stackPass(-1); got != math.MinInt {
		t.Errorf("stackPass(-1) at MinInt = %d, want saturated %d", got, math.MinInt)
	}
}

// TestACPProbesRunOncePerKey pins probe memoization by work count, not wall
// time: concurrent lanes and later launches against one binary exec its
// probe once. Counting execs fails on unmemoized code directly; a timing
// check passes on a fast host while every launch re-execs. A cancelled
// probe stores nothing, so the next caller probes fresh.

// TestRollingShuffleMatchesSequential pins the one contract the lane queue
// rests on: a --jobs run opens each loop by re-deriving the seeded shuffle
// the sequential loop would have run (openNextLocked keys on stackPass, the
// same key order builds), so the banded form deals exactly the one-thread
// schedule to its lanes. The resume-ceiling test in rolling_wrap_test.go
// holds only that corner; every ordinary seed and loop compared only the
// saturated case, so a key drift in the rolling copy (a pass off by one, a
// separator dropped) replayed a different schedule than a sequential run
// of the same seed and no test caught it. Several seeds and loops, with a
// truncated loop beside a full one (the cap cuts after the shuffle on both
// paths, so the truncated prefixes must still agree).
func TestRollingShuffleMatchesSequential(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review", "ae-review"}
	for _, seed := range []uint64{1, 7, 42, 4242} {
		for _, maxReviews := range []int{0, 3} {
			cfg := Config{Reviews: reviews, Jobs: 3, Seed: seed, MaxReviews: maxReviews, MaxLoops: 3}
			seq := &Runner{cfg: cfg}
			roll := &Runner{cfg: cfg}
			roll.roll = newRolling()
			for loopNo := 1; loopNo <= 3; loopNo++ {
				want := seq.order(loopNo)
				if _, opened := roll.openNextLocked(0); !opened {
					t.Fatalf("seed %d cap %d loop %d: rolling loop did not open", seed, maxReviews, loopNo)
				}
				var got []string
				for _, q := range roll.roll.queue {
					if q.loop == loopNo {
						got = append(got, q.review)
					}
				}
				if len(got) != len(want) {
					t.Fatalf("seed %d cap %d loop %d: rolling dealt %v, want sequential %v", seed, maxReviews, loopNo, got, want)
				}
				for i := range want {
					if got[i] != want[i] {
						t.Fatalf("seed %d cap %d loop %d: rolling order %v, want sequential %v", seed, maxReviews, loopNo, got, want)
					}
				}
			}
		}
	}
}

// TestRollingShuffleMatchesSequentialWithSplit is the split half of the
// banded-vs-one-thread schedule contract: openNextLocked expands each
// review into max(Split,1) consecutive lane items, so a seeded --jobs
// schedule with splits must still deal, lane by lane, exactly the items
// the sequential schedule would run expanded the same way. The plain
// shuffle test above never sets Split, so the expansion loop (part
// numbering, consecutive positions, parts=0 for unsplit reviews) had no
// one-thread reference: a position drift there replays a different
// banded schedule than the seed promises and nothing caught it. Queue
// lengths past the lane count, past one loop, and across the cap are
// covered so an off-by-one band start shows as a dealt-order mismatch.
func TestRollingShuffleMatchesSequentialWithSplit(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review"}
	split := map[string]int{"ab-review": 3, "ac-review": 2}
	for _, seed := range []uint64{1, 42} {
		for _, maxReviews := range []int{0, 2} {
			cfg := Config{Reviews: reviews, Jobs: 4, Seed: seed, MaxReviews: maxReviews, MaxLoops: 2, Split: split}
			seq := &Runner{cfg: cfg}
			roll := &Runner{cfg: cfg}
			roll.roll = newRolling()
			for loopNo := 1; loopNo <= 2; loopNo++ {
				wantOrder := seq.order(loopNo)
				if _, opened := roll.openNextLocked(0); !opened {
					t.Fatalf("seed %d cap %d loop %d: rolling loop did not open", seed, maxReviews, loopNo)
				}
				// The one-thread expansion: consecutive positions, lane by
				// position%Jobs, part 1..max(parts,1), parts 0 when unsplit.
				// The split map is keyed by review name, so an unsplit
				// review reads 0 exactly as the flag path leaves it.
				var want []laneItem
				i := 0
				for _, name := range wantOrder {
					parts := max(split[name], 0)
					for part := range max(parts, 1) {
						want = append(want, laneItem{review: name, loop: loopNo, lane: i % cfg.Jobs, idx: i / cfg.Jobs, part: part + 1, parts: parts})
						i++
					}
				}
				var got []laneItem
				for _, q := range roll.roll.queue {
					if q.loop == loopNo {
						got = append(got, q)
					}
				}
				if len(got) != len(want) {
					t.Fatalf("seed %d cap %d loop %d: rolling dealt %d items %v, want %d %v", seed, maxReviews, loopNo, len(got), got, len(want), want)
				}
				for j := range want {
					if got[j] != want[j] {
						t.Fatalf("seed %d cap %d loop %d: item %d = %+v, want %+v (full got %v, want %v)", seed, maxReviews, loopNo, j, got[j], want[j], got, want)
					}
				}
				// The banded path must actually band: with splits expanding
				// past one lane, every lane in range carries an item, or
				// this compares the one-thread expansion with itself.
				if maxReviews == 0 && len(want) > 1 {
					lanes := map[int]bool{}
					for _, q := range got {
						lanes[q.lane] = true
					}
					if len(lanes) < 2 {
						t.Fatalf("seed %d loop %d: rolling items ran on %v lanes, want the banded path over more than one lane", seed, loopNo, lanes)
					}
				}
			}
		}
	}
}

func TestQueueSeqSaturatesAtMaxInt(t *testing.T) {
	r := &Runner{}
	r.queueSeq = math.MaxInt
	r.setPending([]string{"a-review", "b-review"})
	if r.queueSeq != math.MaxInt {
		t.Fatalf("queueSeq = %d, want saturated MaxInt", r.queueSeq)
	}
	if r.pending[0].seq != math.MaxInt || r.pending[1].seq != math.MaxInt {
		t.Fatalf("seqs = %d, %d, want both saturated at MaxInt", r.pending[0].seq, r.pending[1].seq)
	}
}

func TestACPProbesRunOncePerKey(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "calls")
	bin := fakeAgent(t, dir, "agent", `echo probe >> "`+counter+`"; echo 'Agent Client Protocol'`)
	lines := func() int64 {
		b, err := os.ReadFile(counter)
		if err != nil {
			if os.IsNotExist(err) {
				return 0
			}
			t.Fatal(err)
		}
		n := int64(0)
		for _, c := range b {
			if c == '\n' {
				n++
			}
		}
		return n
	}
	before := probeExecCount()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if !subcommandACP(t.Context(), bin, dir) {
				t.Error("subcommandACP = false through a concurrent probe")
			}
		})
	}
	wg.Wait()
	if n := lines(); n != 1 {
		t.Fatalf("concurrent probes exec'd %d times, want 1 (singleflight)", n)
	}
	if got := probeExecCount() - before; got != 1 {
		t.Fatalf("probe execs rose %d under concurrency, want 1", got)
	}
	for range 3 {
		if !subcommandACP(t.Context(), bin, dir) {
			t.Fatal("memoised probe read false")
		}
	}
	if n := lines(); n != 1 {
		t.Fatalf("memoised probes exec'd %d times, want still 1", n)
	}
	// Cancelled: nothing stored, next caller probes fresh.
	slow := fakeAgent(t, dir, "slow", "sleep 30")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if subcommandACP(ctx, slow, dir) {
		t.Fatal("a cancelled probe reported success")
	}
	afterCancel := probeExecCount()
	if subcommandACP(context.Background(), slow, dir) {
		t.Fatal("sleeper probe should not detect ACP")
	}
	if probeExecCount() <= afterCancel {
		t.Fatal("probe after a cancelled one did not re-exec: aborted answer was stored")
	}
	// Own-deadline timeout: the 5s probe deadline, not the caller's
	// cancel, cuts a sleeper short. That timeout is not a settled
	// false either: storing it would read "no ACP" for the process
	// lifetime from a binary that never got to answer. The next
	// caller must probe fresh (and time out again), never inherit
	// the first timeout. A sleeper costs the full 5s per probe, so
	// this runs the pair once.
	afterTimeout := probeExecCount()
	if subcommandACP(context.Background(), slow, dir) {
		t.Fatal("sleeper probe should not detect ACP")
	}
	if probeExecCount() <= afterTimeout {
		t.Fatal("probe after a timed-out one did not re-exec: timeout was stored as a settled false")
	}
}

// TestProbeKeyDistinguishesOutOfRangeMtimes pins the probeKey stamp in
// acp.go: a same-size replacement stamped outside UnixNano's range must
// not key on the wrapped int64 another stamp shares. The pair collides
// under UnixNano (both 6770648073709551616); the stamp is size, Unix
// seconds, and nanosecond remainder instead. Asserted on the stamp
// itself and, where the filesystem holds the stamps, end to end through
// probeKey: ext4 clamps 1600 to its 1901 floor, which still differs from
// 2184, so the pair arrives apart on any filesystem that stores either.
func TestProbeKeyDistinguishesOutOfRangeMtimes(t *testing.T) {
	before := time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC)
	after := time.Date(2184, 7, 20, 23, 34, 33, 709551616, time.UTC)
	if before.UnixNano() != after.UnixNano() {
		t.Fatalf("pair no longer collides under UnixNano: %d vs %d", before.UnixNano(), after.UnixNano())
	}
	if probeStamp(29, before) == probeStamp(29, after) {
		t.Fatalf("stamps %v and %v share the probe stamp %q", before, after, probeStamp(29, before))
	}
	if got, want := probeStamp(29, after), "29:6770648073:709551616"; got != want {
		t.Fatalf("probeStamp(%v) = %q, want %q (size:unix-seconds:nanoseconds)", after, got, want)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "fakebin")
	body := "#!/bin/sh\necho probe\n"
	stamped := func(when time.Time) (acpProbeKey, time.Time) {
		t.Helper()
		if err := os.WriteFile(bin, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
		// os.Chtimes converts through UnixNano, which wraps 1600 onto the
		// 2184 stamp before the filesystem sees it; set seconds and
		// nanoseconds directly.
		ts := syscall.Timespec{Sec: when.Unix(), Nsec: int64(when.Nanosecond())}
		if err := syscall.UtimesNano(bin, []syscall.Timespec{ts, ts}); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(bin)
		if err != nil {
			t.Fatal(err)
		}
		return probeKey(bin, dir, "--help"), fi.ModTime()
	}
	bk, b := stamped(before)
	ak, a := stamped(after)
	if b.Equal(a) {
		// The stamp-level assertions above pin the collision directly; the
		// end-to-end probeKey half needs a filesystem that holds both
		// stamps. On CI that clamp cannot pass unseen: fail rather than
		// skip, so a runner gating merges proves the key separation there
		// or says so loudly. Locally the skip stands with its stamp proof.
		if os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("CI") == "true" {
			t.Fatalf("filesystem clamped both stamps to %v on CI; probeKey end-to-end separation unproved", b)
		}
		t.Skipf("filesystem clamped both stamps to %v; stamp-level assertions above already ran", b)
	}
	if bk == ak {
		t.Fatalf("stamps %v and %v share a probe key (stamp %q)", b, a, bk.stamp)
	}
}

// TestSandboxRootsCachedConcurrentLanesShareAnswerNotSlice pins the
// cache sharing contract: concurrent lanes with one launch input get
// equal roots, and mutating one lane's returned slice must not rewrite
// another lane's -- the cache hands out clones, never its stored slice.
// A unique tool name keys a fresh entry no other test derives.
func TestSandboxRootsCachedConcurrentLanesShareAnswerNotSlice(t *testing.T) {
	dir := t.TempDir()
	o := procOpts{Dir: dir, Tool: "sandbox-cache-test-tool"}
	var wg sync.WaitGroup
	results := make([][]string, 8)
	errs := make([]error, 8)
	for i := range results {
		wg.Go(func() {
			results[i], errs[i] = sandboxRootsCached(o)
		})
	}
	wg.Wait()
	for i := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if !slices.Equal(results[i], results[0]) {
			t.Fatalf("lane %d roots %v, want the shared answer %v", i, results[i], results[0])
		}
	}
	if len(results[0]) == 0 {
		t.Fatal("sandbox roots empty, want at least the checkout root")
	}
	results[0][0] = "mutated-root"
	_ = append(results[0], "appended-root")
	again, err := sandboxRootsCached(o)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(results); i++ {
		if slices.Contains(results[i], "mutated-root") || slices.Contains(results[i], "appended-root") {
			t.Fatalf("lane %d roots %v alias lane 0 slice", i, results[i])
		}
	}
	if slices.Contains(again, "mutated-root") || slices.Contains(again, "appended-root") {
		t.Fatalf("later cache hit %v aliases a mutated lane slice", again)
	}
	if !slices.Equal(again, results[1]) {
		t.Fatalf("later hit %v, want the untouched shared answer %v", again, results[1])
	}
}
