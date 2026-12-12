// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"sync/atomic"
	"time"
)

// transcriptReader follows an agent's own session transcript and reports the
// tokens it spends there.
//
// This is the optional half of gauntlet's token accounting. The always-present
// half reads whatever an agent prints on stdout, which covers every agent with
// a counter or a machine-readable mode. Transcripts cover the rest, but knowing
// where each CLI keeps them, whose counters are cumulative, and which field
// means output is a monitoring concern that belongs to a monitoring tool.
//
// So it lives in toktop, and gauntlet links it in a default build; the
// `-tags notoktop` build drops it, the methods below become no-ops, and the
// stdout reading stands alone: fewer numbers for the quietest agents, no
// dependency, and nothing that pretends to a measurement it does not have.
type transcriptReader interface {
	// Run reports usage as it grows, until the context is canceled.
	Run(ctx context.Context, onChange func(output, thinking int))
	// Final takes one last reading, for the records an agent writes as it
	// exits. It returns zeros when there is nothing to read.
	Final() (output, thinking int)
}

// zeroReader reads nothing; Final's zeros mean "not read", never "the
// agent spent nothing". The two tags name it separately (below) only so a
// caller can tell "this build has no reader" from "this agent's transcript
// could not be read" — the second decides nothing about token use and
// must not pass as a measurement (see newTranscriptReader).
type zeroReader struct{}

func (zeroReader) Run(context.Context, func(int, int)) {}
func (zeroReader) Final() (int, int)                   { return 0, 0 }

// nopReader is what a build without the tag uses, so every figure built
// on it is stdout's alone. unreadableReader is the supported build's
// fallback for an agent that keeps no readable transcript. Distinct
// types embedding zeroReader: the methods are shared, the identity a
// caller tests is not.
type nopReader struct{ zeroReader }
type unreadableReader struct{ zeroReader }

// openTranscript builds the reader that tails an agent's session log. An
// atomic so a test can substitute a reader that outlives the agent process
// while lanes open theirs concurrently: a plain var would race that write
// against a lane's read. The func type is named so tests get a typed value
// to store. newTranscriptReader is the default.
type openTranscriptFunc func(tool, dir string, since time.Time) transcriptReader

var openTranscript atomic.Pointer[openTranscriptFunc]

func init() {
	f := openTranscriptFunc(newTranscriptReader)
	openTranscript.Store(&f)
}

func getOpenTranscript(tool, dir string, since time.Time) transcriptReader {
	return (*openTranscript.Load())(tool, dir, since)
}

func setOpenTranscript(f openTranscriptFunc) {
	openTranscript.Store(&f)
}
