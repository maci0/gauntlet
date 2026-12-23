// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"sync"
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// The launch handler installs and clears the web tap while run() captures
// it and per-directory runners take the gate. Capturing the pair must be
// one atomic load: two plain globals could pair a new sink with the
// previous launch's gate, and the write/read itself was a data race.
func TestWebTapCaptureUnderConcurrentSwap(t *testing.T) {
	gate := runner.NewPauseGate()
	sink := func(runner.Event) {}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					s, g := loadWebTap()
					if (s == nil) != (g == nil) {
						t.Error("tap pair torn: sink and gate disagree on presence")
						return
					}
				}
			}
		})
	}
	for range 200 {
		setWebTap(sink, gate)
		setWebTap(nil, nil)
	}
	close(stop)
	wg.Wait()
}
