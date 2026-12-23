// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
)

func TestLiveWorkersResizeWithReviewsInFlight(t *testing.T) {
	repo := testRepo(t)
	gates := t.TempDir()
	t.Setenv("WORKER_TEST_GATES", gates)
	reviews := []string{"a-review", "b-review", "c-review", "d-review", "e-review", "f-review"}
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", `
mkdir .active-review || exit 1
trap 'rmdir .active-review' EXIT
echo "worker started"
if mkdir "$WORKER_TEST_GATES/${PWD##*/}" 2>/dev/null; then
	printf '// %s\n' "${PWD##*/}" >> main.go
	while [ ! -f "$WORKER_TEST_GATES/release" ]; do sleep 0.01; done
fi
echo "RESULT: changed=0"
`)
	cfg := baseConfig(t, repo, set, reviews, bin)
	cfg.Jobs = 2
	bus := NewBus()
	events := bus.Subscribe(256)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	r, err := New(ctx, cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer bus.Close()
		r.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		for range events {
		}
		<-done
	})

	waitStart := func() Event {
		t.Helper()
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatal("run ended before expected review")
				}
				if ev.Kind == EvReviewStart {
					return ev
				}
			case <-ctx.Done():
				t.Fatal("review never started")
			}
		}
	}
	control := func(action, target, value string) {
		t.Helper()
		if err := r.workerControl(ControlCommand{Action: action, Target: target, Value: value}); err != nil {
			t.Fatalf("%s %s %s: %v", action, target, value, err)
		}
	}

	started := []Event{waitStart(), waitStart()}
	control("jobs", "", "3")
	started = append(started, waitStart())
	branches := map[string]bool{}
	initialReviews := map[string]bool{}
	for _, ev := range started {
		initialReviews[ev.Review] = true
		if ev.Branch == "" || branches[ev.Branch] {
			t.Fatalf("expected a distinct branch for every review: %v", started)
		}
		branches[ev.Branch] = true
	}
	if got := gitOut(t, repo, "worktree", "list"); strings.Count(got, "\n") != 3 {
		t.Fatalf("expected three worker checkouts plus the launch tree:\n%s", got)
	}

	control("worker-pause", "1", "")
	control("worker-drain", "2", "")
	control("jobs", "", "1")
	if err := os.WriteFile(filepath.Join(gates, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		rows := r.workerRows()
		if rows[0].State == "paused" && rows[0].Busy == 0 &&
			rows[1].State == "drained" && rows[2].State == "drained" {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("workers did not drain: %+v", rows)
		}
	}
	if got := r.pendingQueue(); len(got) != len(reviews)-len(started) {
		t.Fatalf("unexpected queue after drain: %v", got)
	}
	if got := gitOut(t, repo, "worktree", "list"); strings.Count(got, "\n") != 1 {
		t.Fatalf("expected just the paused worker and launch tree:\n%s", got)
	}
	control("worker-drain", "1", "")
	for {
		rows := r.workerRows()
		if rows[0].State == "drained" {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("last worker did not drain: %+v", rows)
		}
	}
	if got := r.workerJobs(); got != 0 {
		t.Fatalf("jobs = %d after draining the pool, want 0", got)
	}
	control("worker-resume", "2", "")
	var resumedOutput int
	for ev := range events {
		if ev.Kind == EvOutput && ev.Text == "worker started" && !initialReviews[ev.Review] {
			if ev.Lane != 2 || ev.Loop != 1 {
				t.Fatalf("resumed worker's output lost its lane or loop: %+v", ev)
			}
			resumedOutput++
		}
		if ev.Kind == EvReviewStart {
			if branches[ev.Branch] {
				t.Fatalf("review reused branch %q", ev.Branch)
			}
			branches[ev.Branch] = true
		}
	}
	<-done
	if want := len(reviews) - len(started); resumedOutput != want {
		t.Fatalf("resumed worker printed %d first lines, want %d", resumedOutput, want)
	}

	rows := r.workerRows()
	if rows[1].ID != "2" || rows[1].OK+rows[1].Failed != 4 {
		t.Fatalf("resumed worker failed to keep its ID and results: %+v", rows)
	}
	results := r.Stats().Results()
	if got := countByReview(results); !equalNames(got, reviews) {
		t.Fatalf("results = %v, want all scheduled reviews exactly once", got)
	}
	if got := r.pendingQueue(); len(got) != 0 || r.Loops() != 1 {
		t.Fatalf("run did not finish the loop: pending %v, loops %d", got, r.Loops())
	}
	if got := gitOut(t, repo, "worktree", "list"); strings.Contains(got, "\n") {
		t.Fatalf("worker worktrees survived shutdown:\n%s", got)
	}
	if got := gitOut(t, repo, "branch", "--list", "gauntlet/*"); strings.Count(got, "\n") != 1 {
		t.Fatalf("expected two retained conflict branches:\n%s", got)
	}
}

func TestLiveWorkersSwitchAtLoopBoundary(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		name := "clean"
		if dirty {
			name = "dirty"
		}
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			reviews := []string{"a-review", "b-review"}
			set, _ := promptSet(t, reviews...)
			body := `echo "RESULT: changed=0"`
			if dirty {
				body = "echo '// review edit' >> main.go\n" + body
			}
			bin := fakeAgent(t, t.TempDir(), "claude", body)
			cfg := baseConfig(t, repo, set, reviews, bin)
			cfg.MaxLoops = 2
			var r *Runner
			requested := false
			var controlErr error
			cfg.OnProgress = func() {
				if !requested && r.Loops() == 1 {
					requested = true
					controlErr = r.workerControl(ControlCommand{Action: "jobs", Value: "2"})
				}
			}

			var resetOnce sync.Once
			cfg.TraceChild = func() (string, []string) {
				if !dirty && r.Loops() == 1 {
					resetOnce.Do(r.resetWorkers)
				}
				return "", nil
			}

			bus := NewBus()
			events := bus.Subscribe(256)
			all := make(chan []Event, 1)
			go collect(events, all)
			var err error
			r, err = New(t.Context(), cfg, bus)
			if err != nil {
				bus.Close()
				t.Fatal(err)
			}
			r.Run(t.Context())
			bus.Close()
			if !requested || controlErr != nil || r.Loops() != 2 {
				t.Fatalf("scale request = %v, error = %v, loops = %d", requested, controlErr, r.Loops())
			}
			if jobs := r.workerJobs(); jobs != 1 {
				t.Fatalf("jobs after reset or failed transition = %d, want 1", jobs)
			}
			starts := 0
			rejected := false
			for _, ev := range <-all {
				if ev.Kind == EvLog && strings.Contains(ev.Text, ErrDirtyTree.Error()) {
					rejected = true
				}
				if ev.Kind != EvReviewStart {
					continue
				}
				starts++
				isolated := ev.Loop == 2 && !dirty
				if (ev.Branch != "") != isolated {
					t.Fatalf("loop %d review used branch %q, want isolated = %v", ev.Loop, ev.Branch, isolated)
				}
			}
			if rejected != dirty {
				t.Fatalf("dirty-tree rejection logged = %v, dirty = %v", rejected, dirty)
			}
			if starts != 4 {
				t.Fatalf("started %d reviews, want 4", starts)
			}
			if got := gitOut(t, repo, "worktree", "list"); strings.Contains(got, "\n") {
				t.Fatalf("worker worktrees survived shutdown:\n%s", got)
			}
		})
	}
}

func TestSharedWorkerTakesFirstEligibleReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		earlier := laneItem{review: "a-review", loop: 1, lane: 0}
		head := laneItem{review: "a-review", loop: 2, lane: 0}
		first := laneItem{review: "b-review", loop: 2, lane: 1}
		second := laneItem{review: "c-review", loop: 2, lane: 0, idx: 1}
		r := &Runner{
			cfg: Config{Jobs: 2, MaxLoops: 3, Reviews: []string{"d-review"}},
			bus: NewBus(), st: &Stats{}, roll: newRolling(),
			workers: liveWorkers{jobs: 2, lanes: []liveWorker{{enabled: true}, {enabled: true}}, wake: make(chan struct{})},
		}
		r.roll.queue = []laneItem{head, first, second}
		r.roll.running = []laneItem{earlier}
		r.roll.next = 3
		if err := r.workerControl(ControlCommand{Action: "jobs", Value: "3"}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		claimed := make(chan laneItem, 1)
		go func() {
			for range 3 {
				q, ok := r.nextFor(ctx, 2)
				if !ok {
					return
				}
				claimed <- q
				r.settle(q, Result{Review: q.review, Status: StatusOK})
			}
		}()
		for _, want := range []laneItem{first, second} {
			synctest.Wait()
			select {
			case q := <-claimed:
				if q != want {
					t.Fatalf("claimed %+v, want %+v", q, want)
				}
			default:
				t.Fatalf("eligible review %q stayed queued", want.review)
			}
		}
		synctest.Wait()
		if len(claimed) != 0 || r.roll.next != 3 || !slices.Equal(r.roll.queue, []laneItem{head}) {
			t.Fatalf("worker did not wait behind the earlier pass: queue = %v, next = %d", r.roll.queue, r.roll.next)
		}
		r.settle(earlier, Result{Review: earlier.review, Status: StatusOK})
		synctest.Wait()
		select {
		case q := <-claimed:
			if q != head {
				t.Fatalf("claimed %+v after settle, want %+v", q, head)
			}
		default:
			t.Fatal("head stayed queued after the earlier pass settled")
		}
	})
}

func TestAllDrainedCoordinatorWakesOnStopAndFinish(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*Runner)
	}{
		{"stop", (*Runner).RequestStop},
		{"finish", (*Runner).RequestFinish},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q := laneItem{review: "a-review", loop: 1}
				r := &Runner{
					bus: NewBus(), st: &Stats{}, roll: newRolling(),
					workers: liveWorkers{jobs: 1, lanes: []liveWorker{{enabled: true}}, wake: make(chan struct{})},
				}
				r.roll.queue = []laneItem{q}
				if err := r.workerControl(ControlCommand{Action: "worker-drain", Target: "1"}); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan struct{})
				go func() {
					r.coordinateLanes(ctx)
					close(done)
				}()
				synctest.Wait()
				select {
				case <-done:
					t.Fatal("coordinator exited with queued work and no stop request")
				default:
				}
				tc.stop(r)
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("stop request did not wake the drained coordinator")
				}
				if !slices.Equal(r.roll.queue, []laneItem{q}) {
					t.Fatalf("coordinator changed the review queue: %v", r.roll.queue)
				}
			})
		})
	}
}

func TestResetWorkersRestoresLaunchSlots(t *testing.T) {
	r := &Runner{
		cfg: Config{Jobs: 2}, roll: newRolling(),
		workers: liveWorkers{
			jobs: 2, shared: true, wake: make(chan struct{}),
			lanes: []liveWorker{
				{live: true, review: "a-review", ok: 1},
				{enabled: true, paused: true, live: true},
				{enabled: true, live: true},
			},
		},
	}
	wake, queueWake := r.workers.wake, r.roll.wake
	r.resetWorkers()
	rows := r.workerRows()
	want := []ControlRow{
		{ID: "1", State: "busy", Busy: 1, OK: 1},
		{ID: "2", State: "ready"},
		{ID: "3", State: "draining"},
	}
	if len(rows) != len(want) {
		t.Fatalf("workers after reset = %+v, want %d", rows, len(want))
	}
	for i, row := range rows {
		expected := want[i]
		if row.ID != expected.ID || row.State != expected.State || row.Busy != expected.Busy || row.OK != expected.OK {
			t.Fatalf("worker %d after reset = %+v, want %+v", i+1, row, expected)
		}
	}
	if got := r.workerJobs(); got != 2 || !r.workers.shared {
		t.Fatalf("reset left jobs = %d and shared = %v", got, r.workers.shared)
	}
	for _, ch := range []<-chan struct{}{wake, queueWake} {
		select {
		case <-ch:
		default:
			t.Fatal("reset left a worker or coordinator parked")
		}
	}
}

func TestLiveWorkersRejectIncompatibleModes(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"sessions", Config{Jobs: 1, ContinueSessions: true}, "--continue-sessions"},
		{"stacked", Config{Jobs: 1, StackedPRs: true}, "non-stacked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Runner{cfg: tc.cfg}
			err := r.workerControl(ControlCommand{Action: "jobs", Value: "2"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("jobs request error = %v, want %q", err, tc.want)
			}
			if jobs := r.workerJobs(); jobs != 1 || r.roll != nil {
				t.Fatalf("rejected request changed the run: jobs = %d, queue = %v", jobs, r.roll)
			}
		})
	}
}

func TestResetWorkersClearsPendingTransition(t *testing.T) {
	repo := testRepo(t)
	reviews := []string{"a-review"}
	set, _ := promptSet(t, reviews...)
	r, err := New(t.Context(), baseConfig(t, repo, set, reviews, ""), NewBus())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.workerControl(ControlCommand{Action: "jobs", Value: "2"}); err != nil {
		t.Fatal(err)
	}
	attempt := r.workerJobs()
	r.resetWorkers()
	if r.runLanes(t.Context(), attempt) {
		t.Fatal("a transition already read by Run survived reset")
	}
	if jobs := r.workerJobs(); jobs != 1 || r.roll != nil {
		t.Fatalf("reset left a pending transition: jobs = %d, queue = %v", jobs, r.roll)
	}
	if got := gitOut(t, repo, "worktree", "list"); strings.Contains(got, "\n") {
		t.Fatalf("canceled transition left worktrees:\n%s", got)
	}
}

// A restored worker that cannot get its checkout leaves its reviews to the
// others. Without any, the run waits for a dashboard to retry one, and ends when
// there is none.
func TestRestoredWorkersThatCannotStart(t *testing.T) {
	for _, tc := range []struct {
		name     string
		blocked  []int
		attended bool
		ok       int
	}{
		{"one", []int{1}, false, 3},
		{"all", []int{0, 1}, false, 0},
		{"all, attended", []int{0, 1}, true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := testRepo(t)
			names := []string{"a-review", "b-review", "c-review"}
			set, _ := promptSet(t, names...)
			cfg := baseConfig(t, repo, set, names, fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`))
			cfg.Jobs, cfg.Attended, cfg.RunID, cfg.ResumeQueue = 2, tc.attended, "blocked", names
			cfg.ResumeControls = ControlHandoff{Workers: workersHandoff{Jobs: 2, Slots: []workerHandoff{{Enabled: true}, {Enabled: true}}}}
			// A branch with a commit under the worker's name is never replaced.
			branch := func(lane int) string { return gitx.LaneBranch("blocked-l1", fmt.Sprintf("lane-%d", lane)) }
			commit := gitOut(t, repo, "commit-tree", "-p", "HEAD", "-m", "kept", "HEAD^{tree}")
			for _, lane := range tc.blocked {
				gitOut(t, repo, "branch", branch(lane), commit)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			bus := NewBus()
			events := bus.Subscribe(256)
			r, err := New(ctx, cfg, bus)
			if err != nil {
				t.Fatal(err)
			}
			go func() { defer bus.Close(); r.Run(ctx) }()
			failed := 0
			for ev := range events {
				if ev.Kind != EvLog || !strings.HasPrefix(ev.Text, "Cannot create worker") {
					continue
				}
				if failed++; tc.attended && failed == len(tc.blocked) {
					gitOut(t, repo, "branch", "-D", branch(0))
					if err := r.workerControl(ControlCommand{Action: "worker-resume", Target: "1"}); err != nil {
						t.Error(err)
					}
				}
			}
			if ctx.Err() != nil {
				t.Fatal("the run did not end")
			}
			if failed != len(tc.blocked) {
				t.Errorf("%d workers failed to start, want %d", failed, len(tc.blocked))
			}
			if c := r.Stats().Counts(); c.OK != tc.ok || c.Total() != tc.ok {
				t.Errorf("counts %+v, want %d passed", c, tc.ok)
			}
			if fails := r.Stats().CommitFails(); (fails > 0) != (tc.ok == 0) {
				t.Errorf("%d failed steps, want one only when nothing ran", fails)
			}
		})
	}
}
