// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"testing"
	"testing/synctest"
)

// A leader whose probe panics must retire its in-flight entry and wake its
// waiters: without cleanup every later caller parks on a channel nobody will
// close. The panic itself still reaches the leader's caller, and the waiter
// retries as the next leader. Mirrors TestRunProbePanicReleasesWaiters for the
// dsh singleflight. In the bubble a waiter left behind fails as a deadlock.
func TestDshProbePanicReleasesWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		probes := 0
		probeDshConfig(t, func([]string) (string, error) {
			if probes++; probes == 1 {
				<-release
				panic("probe boom")
			}
			return "prov-a", nil
		})
		base := []string{"dsh-panic-test"}
		leaderPanicked := make(chan any, 1)
		go func() {
			defer func() { leaderPanicked <- recover() }()
			_, _ = dshDefaultProvider(t.Context(), base, nil)
		}()
		synctest.Wait() // the leader is in its probe
		waiter := make(chan string, 1)
		go func() {
			p, _ := dshDefaultProvider(t.Context(), base, nil)
			waiter <- p
		}()
		synctest.Wait() // the waiter is parked on the leader's entry
		if probes != 1 {
			t.Fatalf("%d probes before the release, want the waiter to wait for the first", probes)
		}
		close(release)
		if got := <-leaderPanicked; got == nil {
			t.Fatal("leader panic was swallowed, want it propagated")
		}
		if got := <-waiter; got != "prov-a" {
			t.Fatalf("waiter after panic = %q, want the retry answer prov-a", got)
		}
	})
}
