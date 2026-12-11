// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build notoktop

package runner

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// warnedNoTranscript guards the one warning newTranscriptReader prints per
// process. It says so once, as the default build does per agent with no
// readable transcript: a run that never prints it reads its stdout-only
// token figures, and the budget they decide, as measurements this build
// never took. The line names the build because doctor's is the only other
// place it is said, and a plain run never reaches doctor.
var warnedNoTranscript sync.Once

// newTranscriptReader reports nothing: this build opted out of transcript
// reading with `-tags notoktop`, so tokens come only from what agents print.
func newTranscriptReader(string, string, time.Time) transcriptReader {
	warnedNoTranscript.Do(func() {
		fmt.Fprintln(os.Stderr, "Warning: this build (-tags notoktop) does not read session transcripts; token readings rest on stdout alone and decide nothing about token use")
	})
	return nopReader{}
}

// transcriptSource names where the optional numbers come from. Empty here:
// this build has no transcript reader, and the usage tests skip on it.
const transcriptSource = ""
