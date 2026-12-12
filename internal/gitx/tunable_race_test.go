// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runx"
)

// Concurrent lanes read waitGrace, gitOutputMax, and lineCountCacheMax on
// every git call and sample; a test shrinking them must not race those
// reads. The setters take the same locks the getters do, so this loop is
// clean under -race where a plain assignment would report.
func TestTunableGuardsConcurrentReadWrite(t *testing.T) {
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = getWaitGrace()
					_ = getGitOutputMax()
					_ = getLineCountCacheMax()
				}
			}
		})
	}
	for range 200 {
		setWaitGrace(200 * time.Millisecond)
		setGitOutputMax(1)
		setLineCountCacheMax(2)
	}
	close(stop)
	wg.Wait()
	setWaitGrace(runx.WaitGrace)
	setGitOutputMax(32 << 20)
	setLineCountCacheMax(4096)
}
