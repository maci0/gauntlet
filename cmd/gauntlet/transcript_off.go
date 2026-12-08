// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build notoktop

package main

import "github.com/maci0/gauntlet/internal/agent"

// registerTranscript is a no-op: this build opted out of transcript reading
// with `-tags notoktop`, so a definition's usage block has nowhere to go.
// It returns nil so a definition that names transcript roots does not fail
// the run in a build that simply cannot read them.
func registerTranscript(string, *agent.UsageSpec) error { return nil }

// enableOpenCodeDB reports that this build cannot read opencode's database,
// so a caller that asked for it with --opencode-db fails at flag resolution
// instead of measuring nothing in silence.
func enableOpenCodeDB(bool) bool { return false }

// tokenSourceLine tells doctor which token sources this build can read.
var tokenSourceLine = "Token rates: from what agents print (this build opted out of reading session transcripts with -tags notoktop)" + crushNote()
