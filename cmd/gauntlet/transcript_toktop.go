// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !notoktop

package main

import (
	"fmt"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/toktop/agentusage"
)

// enableOpenCodeDB turns reading of opencode's SQLite session store on or
// off, the only record of what an opencode review spends. False means the
// build lacks the sqlite tag, which links the driver.
func enableOpenCodeDB(on bool) bool { return agentusage.EnableOpenCodeDB(on) }

// registerTranscript tells the reader where a defined agent keeps its
// session transcripts, for live token counts; a nil spec makes it forget an
// earlier definition of the name. The reader expands neither ~ nor $VAR, so
// the roots are resolved here.
func registerTranscript(name string, u *agent.UsageSpec) error {
	if u == nil {
		agentusage.UnregisterSpec(name)
		return nil
	}
	roots, err := u.ResolvedRoots()
	if err != nil {
		return fmt.Errorf("custom agent %q: %w", name, err)
	}
	return agentusage.RegisterSpec(name, agentusage.Spec{
		Roots:      roots,
		Suffix:     u.Suffix,
		Cumulative: u.Cumulative,
		HeaderCwd:  u.HeaderCwd,
	})
}

// tokenSourceLine tells doctor which token sources this build can read.
var tokenSourceLine = "Token rates: from what agents print, plus their session transcripts (via toktop)" + crushNote()
