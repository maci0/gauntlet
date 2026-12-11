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
		_, _ = dshDefaultProvider(base, nil)
	}()
	<-started
	waiter := make(chan string, 1)
	go func() {
		p, _ := dshDefaultProvider(base, nil)
		waiter <- p
	}()
	// The waiter must be parked on the leader's in-flight entry before the
	// leader is released to panic, or it would simply become a second
	// leader and this test would prove nothing. Started proves the leader
	// holds the entry; give the waiter a moment to find it.
	time.Sleep(50 * time.Millisecond)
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
