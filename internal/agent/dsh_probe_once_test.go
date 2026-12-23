// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

// launchTogether parks every caller on one barrier so all lanes enter
// dshDefaultProvider before any of them can finish; releasing the start
// channel lets them race for the inflight entry together.
func launchTogether(callers int, fn func()) (releaseStart func(), wg *sync.WaitGroup) {
	ready := make(chan struct{}, callers)
	start := make(chan struct{})
	wg = &sync.WaitGroup{}
	for range callers {
		wg.Go(func() {
			ready <- struct{}{}
			<-start
			fn()
		})
	}
	for range callers {
		<-ready
	}
	return func() { close(start) }, wg
}

// TestDshProbeRunsOnceForConcurrentLanes pins the singleflight contract in
// dshDefaultProvider: concurrent lanes asking for one launcher run its
// --dump-config probe exactly once, a waiter for another launcher runs
// concurrently rather than behind the first, and a second wave is served
// from the memo without re-probing. The sequential probe tests never
// overlap calls, so a lost inflight wait re-probed per lane in silence.
func TestDshProbeRunsOnceForConcurrentLanes(t *testing.T) {
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	probeDshConfig(t, func(base []string) (string, error) {
		runs.Add(1)
		once.Do(func() { close(started) })
		<-release
		return "prov-once", nil
	})
	const callers = 8
	results := make(chan string, callers)
	releaseStart, wg := launchTogether(callers, func() {
		p, err := dshDefaultProvider(t.Context(), []string{"dsh-once"}, nil)
		if err != nil {
			t.Error(err)
			return
		}
		results <- p
	})
	releaseStart()
	<-started
	close(release)
	wg.Wait()
	close(results)
	for got := range results {
		if got != "prov-once" {
			t.Fatalf("probe answer = %q, want the single run prov-once", got)
		}
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("probe ran %d times under contention, want exactly once", n)
	}
	if p, err := dshDefaultProvider(t.Context(), []string{"dsh-once"}, nil); err != nil || p != "prov-once" {
		t.Fatalf("memo answer = %q, %v; want prov-once", p, err)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("probe ran %d times after memo, want exactly once", n)
	}
}

// A waiter for one launcher must not park behind another launcher's probe:
// the inflight entry is per key, so unrelated launchers probe concurrently.
func TestDshProbesForDifferentLaunchersRunConcurrently(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	probeDshConfig(t, func(base []string) (string, error) {
		started <- struct{}{}
		<-release
		return "prov-" + base[0], nil
	})
	results := make(chan string, 2)
	var wg sync.WaitGroup
	for _, bin := range []string{"dsh-a", "dsh-b"} {
		wg.Go(func() {
			p, err := dshDefaultProvider(t.Context(), []string{bin}, nil)
			if err != nil {
				t.Error(err)
				return
			}
			results <- p
		})
	}
	for range 2 {
		<-started
	}
	close(release)
	wg.Wait()
	close(results)
	got := map[string]bool{}
	for p := range results {
		got[p] = true
	}
	if !got["prov-dsh-a"] || !got["prov-dsh-b"] {
		t.Fatalf("answers = %v, want one per launcher", got)
	}
}

// A failed probe under contention is shared once within its retry window:
// every lane gets the same error and the subprocess runs once, so a launch
// storm against a missing dsh does not exec it per lane. Past the window a
// fresh wave re-probes exactly once again (covered serially elsewhere).
func TestDshFailedProbeSharedOnceUnderContention(t *testing.T) {
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	wantErr := errors.New("no provider")
	probeDshConfig(t, func(base []string) (string, error) {
		runs.Add(1)
		once.Do(func() { close(started) })
		<-release
		return "", wantErr
	})
	const callers = 8
	errs := make(chan error, callers)
	releaseStart, wg := launchTogether(callers, func() {
		_, err := dshDefaultProvider(t.Context(), []string{"dsh-missing"}, nil)
		errs <- err
	})
	releaseStart()
	<-started
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, wantErr) {
			t.Fatalf("concurrent failure = %v, want the single probe error", err)
		}
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("failing probe ran %d times under contention, want exactly once", n)
	}
}
