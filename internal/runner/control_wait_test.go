// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/maci0/gauntlet/internal/agent"
)

func TestWaitControlUnblocksPausedDispatch(t *testing.T) {
	for _, action := range []string{"resume", "cancel", "stop", "finish"} {
		t.Run(action, func(t *testing.T) {
			cfg := seedConfig(t, []string{"pause-review"}, []agent.Spec{{Tool: "claude"}}, 1)
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r, err := New(ctx, cfg, NewBus())
				if err != nil {
					t.Fatal(err)
				}
				if err := r.Control(ControlCommand{Action: "pause"}); err != nil {
					t.Fatal(err)
				}

				result := make(chan bool, 1)
				go func() { result <- r.waitControl(ctx) }()
				synctest.Wait()
				select {
				case got := <-result:
					t.Fatalf("paused waitControl returned %t before %s", got, action)
				default:
				}

				switch action {
				case "resume":
					if err := r.Control(ControlCommand{Action: "resume"}); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				case "stop":
					r.RequestStop()
				case "finish":
					r.RequestFinish()
				}
				synctest.Wait()
				select {
				case got := <-result:
					if want := action == "resume"; got != want {
						t.Errorf("waitControl after %s returned %t, want %t", action, got, want)
					}
				default:
					t.Fatalf("%s did not unblock waitControl", action)
				}
			})
		})
	}
}
