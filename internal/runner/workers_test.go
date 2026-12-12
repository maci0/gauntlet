// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	for _, ev := range started {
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
	if got := r.Pending(); len(got) != len(reviews)-len(started) {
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
	for ev := range events {
		if ev.Kind == EvReviewStart {
			if branches[ev.Branch] {
				t.Fatalf("review reused branch %q", ev.Branch)
			}
			branches[ev.Branch] = true
		}
	}
	<-done

	rows := r.workerRows()
	if rows[1].ID != "2" || rows[1].OK+rows[1].Failed != 4 {
		t.Fatalf("resumed worker failed to keep its ID and results: %+v", rows)
	}
	results := r.Stats().Results()
	if got := countByReview(results); !equalNames(got, reviews) {
		t.Fatalf("results = %v, want all scheduled reviews exactly once", got)
	}
	if got := r.Pending(); len(got) != 0 || r.Loops() != 1 {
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
			starts := 0
			for _, ev := range <-all {
				if ev.Kind != EvReviewStart {
					continue
				}
				starts++
				isolated := ev.Loop == 2 && !dirty
				if (ev.Branch != "") != isolated {
					t.Fatalf("loop %d review used branch %q, want isolated = %v", ev.Loop, ev.Branch, isolated)
				}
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
