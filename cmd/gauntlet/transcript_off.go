// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build notoktop

package main

import (
	"fmt"

	"github.com/maci0/gauntlet/internal/agent"
)

// registerTranscript is a no-op: this build opted out of transcript reading
// with `-tags notoktop`, so a definition's usage block has nowhere to go.
// A spec naming roots returns an error naming the dropped measurement,
// because a silent nil reads as registered and the custom agent then
// reports no live token counts — a zero rate that decides budgets and
// doctor output — with no line saying this checkout cannot measure it.
// The caller (configureAgents) already refuses on this error, so such a
// definition fails fast in this build instead of running unmeasured. A
// spec naming no roots measures nothing either way and stays accepted; a
// nil spec is the caller's skip, but is harmless here.
func registerTranscript(name string, u *agent.UsageSpec) error {
	// A shipped definition goes unmeasured, which is what this build opted
	// into; only an operator's own definition naming roots is refused.
	if u == nil || len(u.Roots) == 0 || agent.Shipped(name) {
		return nil
	}
	return fmt.Errorf("custom agent %q names transcript roots, but this build (-tags notoktop) cannot read session transcripts: its live token counts would decide nothing; rebuild without notoktop or drop the usage roots", name)
}

// enableOpenCodeDB reports that this build cannot read opencode's database,
// so a caller that asked for it with --opencode-db fails at flag resolution
// instead of measuring nothing in silence.
func enableOpenCodeDB(bool) bool { return false }

// tokenSourceLine tells doctor which token sources this build can read.
var tokenSourceLine = "Token rates: from what agents print (this build opted out of reading session transcripts with -tags notoktop)" + crushNote()
