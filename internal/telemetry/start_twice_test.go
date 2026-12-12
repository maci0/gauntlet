// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"testing"
	"time"
)

// TestStartTwiceKeepsOneLoop pins the one-Start claim: a second Start
// must not spawn a second export loop or overwrite the stop channel
// Close closes, or the first loop leaks for the life of the process.
func TestStartTwiceKeepsOneLoop(t *testing.T) {
	clearEnv(t)
	tel, err := FromEnv("test")
	if err != nil || tel == nil {
		t.Fatalf("FromEnv = %v, %v", tel, err)
	}
	tel.Start(time.Now, func(string) {})
	tel.mu.Lock()
	firstStop := tel.stop
	tel.mu.Unlock()
	tel.Start(time.Now, func(string) {})
	tel.mu.Lock()
	secondStop := tel.stop
	tel.mu.Unlock()
	if firstStop != secondStop {
		t.Fatal("second Start overwrote the stop channel; its loop would leak")
	}
	if err := tel.Close(); err != nil {
		t.Fatal(err)
	}
}
