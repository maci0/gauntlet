// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/selfupdate"
)

// autoUpdateEvery is how often --auto-update asks GitHub for a new release.
// Deliberately slow: an update check is never on the critical path.
const autoUpdateEvery = 6 * time.Hour

// autoUpdateDelay is how long --auto-update waits before its first check, so
// the network never delays the first review.
const autoUpdateDelay = 30 * time.Second

// autoUpdateLoop replaces the binary in the background. The reload watcher
// notices the new file and schedules the swap, so nothing here touches the run.
func autoUpdateLoop(ctx context.Context, opts *options, bus *runner.Bus) {
	t := time.NewTicker(autoUpdateEvery)
	defer t.Stop()
	// A first check shortly after start, so a run shorter than the interval
	// still benefits; then on the interval. Never on the startup path itself.
	first := time.NewTimer(autoUpdateDelay)
	defer first.Stop()
	firstC := first.C
	applied := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-firstC:
			firstC = nil
		case <-t.C:
		}
		rel, err := selfupdate.Check(ctx, opts.updateRepo)
		if err != nil {
			// An opted-in updater that keeps failing should say so, not sit
			// silently on an old binary.
			bus.Publish(runner.Event{Kind: runner.EvLog,
				Text: fmt.Sprintf("update check failed: %v", err)})
			continue
		}
		if !rel.NewerThan(version) || rel.TagName == applied {
			continue
		}
		if _, err := selfupdate.Apply(ctx, rel); err != nil {
			bus.Publish(runner.Event{Kind: runner.EvLog,
				Text: fmt.Sprintf("auto-update to %s failed: %v", rel.TagName, err)})
			continue
		}
		applied = rel.TagName
		bus.Publish(runner.Event{Kind: runner.EvLog,
			Text: fmt.Sprintf("updated to %s on disk; reloading at the next safe point", rel.TagName)})
	}
}

// cmdUpdate implements `gauntlet update`.
func cmdUpdate(ctx context.Context, out io.Writer, pal report.Palette, opts *options) int {
	rel, err := selfupdate.Check(ctx, opts.updateRepo)
	if err != nil {
		if interrupted(ctx, err) {
			return exitInterrupted
		}
		return failExit("failed", fmt.Sprintf("cannot check for updates: %v", err))
	}
	if !rel.NewerThan(version) {
		if opts.wantsJSON() {
			return writeUpdateJSON(out, version, rel.TagName, false, rel.HTMLURL, "")
		}
		return writeStatus(out, "gauntlet %s is current (latest release: %s)\n", version, rel.TagName)
	}
	if opts.wantsJSON() {
		if opts.checkOnly {
			return writeUpdateJSON(out, version, rel.TagName, false, rel.HTMLURL, "")
		}
		path, err := selfupdate.Apply(ctx, rel)
		if err != nil {
			if interrupted(ctx, err) {
				return exitInterrupted
			}
			return failExit("failed", fmt.Sprintf("update failed: %v", err))
		}
		return writeUpdateJSON(out, version, rel.TagName, true, rel.HTMLURL, path)
	}
	if code := writeStatus(out, "New release: %s (running %s)\n", pal.Bold(rel.TagName), version); code != exitOK {
		return code
	}
	if opts.checkOnly {
		return writeStatus(out, "%s\n", rel.HTMLURL)
	}
	// The download and checksum check take a while on a slow link; say so
	// rather than sit silent.
	if code := writeStatus(out, "Downloading and verifying %s...\n", rel.TagName); code != exitOK {
		return code
	}
	path, err := selfupdate.Apply(ctx, rel)
	if err != nil {
		if interrupted(ctx, err) {
			return exitInterrupted
		}
		return failExit("failed", fmt.Sprintf("update failed: %v", err))
	}
	return writeStatus(out, "Installed %s to %s\n", rel.TagName, path)
}

// writeUpdateJSON prints what an update found. changed is false when the
// binary is already current and when --check refused to install. latest is
// the tag the human line names.
func writeUpdateJSON(out io.Writer, current, latest string, changed bool, url, installedTo string) int {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Current     string `json:"current"`
		Latest      string `json:"latest"`
		Changed     bool   `json:"changed"`
		URL         string `json:"url"`
		InstalledTo string `json:"installed_to"`
	}{current, latest, changed, url, installedTo}); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write update status: %v", err))
	}
	return exitOK
}

// writeStatus writes one line of what the update found and returns the exit
// code the command ends with: exitFail once a failed write has been reported,
// exitOK otherwise. Human-readable branches of cmdUpdate end in such a line
// (the newer-release branch writes two), and a failed write reads the same
// whichever branch it came from. JSON and error branches return through
// writeUpdateJSON and failExit instead.
func writeStatus(out io.Writer, format string, args ...any) int {
	if _, err := fmt.Fprintf(out, format, args...); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write update status: %v", err))
	}
	return exitOK
}
