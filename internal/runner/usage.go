// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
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

// nopReader is what a build without the tag uses. It reads nothing, so
// every figure built on it is stdout's alone: a zero from it is "not read",
// never "the agent spent nothing".
type nopReader struct{}

// Run does nothing: there is no transcript to follow.
func (nopReader) Run(context.Context, func(int, int)) {}

// Final returns zeros, which mean "not read", never "the agent spent nothing".
func (nopReader) Final() (int, int) { return 0, 0 }

// unreadableReader is what a supported build uses for an agent that keeps no
// readable transcript. It reads nothing, as nopReader does, but it is a
// distinct type so a caller can tell "this build has no reader" from "this
// agent's transcript could not be read" — the second decides nothing about
// token use and must not pass as a measurement (see newTranscriptReader).
type unreadableReader struct{}

// Run does nothing: there was no transcript to follow.
func (unreadableReader) Run(context.Context, func(int, int)) {}

// Final returns zeros, which mean "not read", never "the agent spent nothing".
func (unreadableReader) Final() (int, int) { return 0, 0 }

// openTranscript builds the reader that tails an agent's session log. A var
// so a test can substitute a reader that outlives the agent process; the
// `halt` path in usageWatch then joins its goroutine instead of attributing
// its late ticks to the next review on the same lane.
var openTranscript = newTranscriptReader
