// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build notoktop

package main

import (
	"fmt"

	"github.com/maci0/gauntlet/internal/agent"
)

// registerTranscript has nothing to register: this build reads no
// transcripts. A definition of the operator's own that names roots is an
// error, so that it fails at once instead of running with a token count of
// zero.
func registerTranscript(name string, u *agent.UsageSpec) error {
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
