// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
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

// autoUpdateLoop replaces the binary in the background. The reload watcher, if
// it runs, notices the new file and schedules the swap, so nothing here touches
// the run.
func autoUpdateLoop(ctx context.Context, opts *options, bus *runner.Bus) {
	// A first check shortly after start, so a run shorter than the interval
	// still benefits; then on the interval. Never on the startup path itself.
	next := time.NewTimer(autoUpdateDelay)
	defer next.Stop()
	applied := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-next.C:
			next.Reset(autoUpdateEvery)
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
			Text: installedNotice(rel.TagName, opts.hotReload)})
	}
}

// installedNotice reports a release installed during a run, and when it takes
// over: --hot-reload=false leaves the run on the binary it started with.
func installedNotice(tag string, hotReload bool) string {
	if hotReload {
		return "updated to " + tag + " on disk; reloading at the next safe point"
	}
	return "updated to " + tag + " on disk; the next run uses it"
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
	// The release names itself, and these lines go straight to a terminal.
	tag, page := normalize.Sanitize(rel.TagName), normalize.Sanitize(rel.HTMLURL)
	newer := rel.NewerThan(version)
	switch {
	case opts.wantsJSON():
		if !newer || opts.checkOnly {
			return writeUpdateJSON(out, version, rel.TagName, false, rel.HTMLURL, "")
		}
	case !newer:
		return writeStatus(out, "gauntlet %s is current (latest release: %s)\n", version, tag)
	default:
		if code := writeStatus(out, "New release: %s (running %s)\n", pal.Bold(tag), version); code != exitOK {
			return code
		}
		if opts.checkOnly {
			return writeStatus(out, "%s\n", page)
		}
		// The download and checksum check take a while on a slow link; say so
		// rather than sit silent.
		if code := writeStatus(out, "Downloading and verifying %s...\n", tag); code != exitOK {
			return code
		}
	}
	path, err := selfupdate.Apply(ctx, rel)
	if err != nil {
		if interrupted(ctx, err) {
			return exitInterrupted
		}
		return failExit("failed", fmt.Sprintf("update failed: %v", err))
	}
	if opts.wantsJSON() {
		return writeUpdateJSON(out, version, rel.TagName, true, rel.HTMLURL, path)
	}
	return writeStatus(out, "Installed %s to %s\n", tag, path)
}

// writeUpdateJSON prints what an update found. changed is false when the
// binary is already current and when --check refused to install. latest is
// the tag the human line names.
func writeUpdateJSON(out io.Writer, current, latest string, changed bool, url, installedTo string) int {
	if err := writeIndentedJSON(out, struct {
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

// writeStatus writes one line of what the update found and returns exitFail
// once a failed write has been reported, exitOK otherwise.
func writeStatus(out io.Writer, format string, args ...any) int {
	if _, err := fmt.Fprintf(out, format, args...); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write update status: %v", err))
	}
	return exitOK
}
