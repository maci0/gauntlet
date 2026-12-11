// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !notoktop

package runner

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/toktop/agentusage"
)

// newTranscriptReader follows an agent's session transcript through toktop,
// which is where the per-agent knowledge of those formats is maintained.
// since bounds what counts: anything written before it belongs to whatever ran
// earlier.
func newTranscriptReader(tool, dir string, since time.Time) transcriptReader {
	w := agentusage.Watch(tool, dir, since)
	if w == nil {
		// Print the fallback: silently returning zeros reads as a measured
		// zero wherever the stdout half reports nothing either.
		fmt.Fprintf(os.Stderr, "Warning: no readable transcript for %s; token readings rest on stdout alone and decide nothing about this agent's token use\n", normalize.Sanitize(tool))
		// Deliberate, but it decides nothing about token use: the review-cap
		// provider readings and the token budget then rest on stdout alone,
		// and a launch this reported no transcript may run past a token
		// budget only its wall-clock timeout bounds. The no-transcript
		// build in usage_off.go says the same of itself.
		return unreadableReader{} // this agent keeps nothing readable
	}
	return watcher{w}
}

const transcriptSource = "toktop"

type watcher struct{ w *agentusage.Watcher }

// Run forwards each transcript sample as output and thinking counts.
func (t watcher) Run(ctx context.Context, onChange func(output, thinking int)) {
	t.w.Run(ctx, 0, func(s agentusage.Sample) { onChange(s.Output, s.Thinking) })
}

// Final polls the transcript once for the last reading.
func (t watcher) Final() (int, int) {
	s := t.w.Poll()
	return s.Output, s.Thinking
}
