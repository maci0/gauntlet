// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// A leader whose probe panics must retire its in-flight entry and wake its
// waiters: without cleanup the entry stays forever and every later caller
// parks on a channel nobody will close, and this wait has no context to
// cancel out of it. The panic itself still propagates to the leader's
// caller; the waiter retries as the next leader and gets the probe's
// answer. Mirrors TestRunProbePanicReleasesWaiters for the dsh singleflight.
func TestDshProbePanicReleasesWaiters(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	probeDshConfig(t, func(base []string) (string, error) {
		if base[0] != "dsh-panic-test" {
			return "", errors.New("unexpected launcher")
		}
		once.Do(func() {
			close(started)
			<-release
			panic("probe boom")
		})
		return "prov-a", nil
	})
	base := []string{"dsh-panic-test"}
	leaderPanicked := make(chan any, 1)
	go func() {
		defer func() { leaderPanicked <- recover() }()
		_, _ = dshDefaultProvider(t.Context(), base, nil)
	}()
	<-started
	waiter := make(chan string, 1)
	waiterStarted := make(chan struct{})
	go func() {
		close(waiterStarted)
		p, _ := dshDefaultProvider(t.Context(), base, nil)
		waiter <- p
	}()
	<-waiterStarted
	// The waiter must be parked on the leader's in-flight entry before the
	// leader is released to panic, or it would simply become a second
	// leader and this test would prove nothing. Started proves the leader
	// holds the entry; waiterStarted proves the waiter goroutine has run,
	// but neither proves it has taken the inflight lock and parked on the
	// entry channel. Poll the entry itself (a work count, cheap and under
	// the mutex) until it exists, instead of sleeping a guessed interval:
	// a fixed sleep passes in silence when the waiter has not yet been
	// scheduled (the test then proves only the fresh-probe path) and fails
	// an unchanged build under load when it has not parked in time.
	key := "dsh-panic-test"
	deadline := time.Now().Add(10 * time.Second)
	for {
		dshProbes.Lock()
		_, parked := dshProbes.inflight[key]
		dshProbes.Unlock()
		if parked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter never parked on the leader's in-flight entry")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	if got := <-leaderPanicked; got == nil {
		t.Fatal("leader panic was swallowed, want it propagated")
	}
	select {
	case got := <-waiter:
		if got != "prov-a" {
			t.Fatalf("waiter after panic = %q, want the retry answer prov-a", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waiter parked forever on the panicked leader's entry")
	}
}
