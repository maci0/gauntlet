// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package report renders a run for a reader, on a plain stream rather than on
// a screen. It is the counterpart to internal/ui: both consume the same event
// bus and the same result types, one drawing a dashboard and one writing lines,
// and a run with no TTY is not a run with no report.
//
// It takes a run's contribution as values (a Dir per directory, a Result per
// review) rather than the composition root's own run state, so the layering
// stays one-way: cmd/gauntlet decides what ran, this decides how it reads.

package report

import (
	"os"
	"strings"

	"github.com/maci0/gauntlet/internal/envx"
)

// Palette is ANSI styling for the plain (non-TUI) output. Kept to a handful
// of codes: this is a log, and the dashboard is where color does real work.
type Palette struct{ On bool }

func (p Palette) wrap(code, s string) string {
	if !p.On {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p Palette) Bold(s string) string { return p.wrap("1", s) }

// Think renders reasoning: dim and italic, so it stays legible but visibly
// subordinate to what the agent actually wrote.
func (p Palette) Think(s string) string  { return p.wrap("2;3", s) }
func (p Palette) Dim(s string) string    { return p.wrap("2", s) }
func (p Palette) Red(s string) string    { return p.wrap("31", s) }
func (p Palette) Green(s string) string  { return p.wrap("32", s) }
func (p Palette) Yellow(s string) string { return p.wrap("33", s) }
func (p Palette) Blue(s string) string   { return p.wrap("34", s) }

// Consumer-facing environment variables this package reads. One definition,
// so the help screen's environment section (helpEnvVars in help.go) cannot
// drift from what ColorEnabled actually reads.
const (
	EnvNoColor       = "NO_COLOR"
	EnvTerm          = "TERM"
	EnvCLIColorForce = "CLICOLOR_FORCE"
	EnvForceColor    = "FORCE_COLOR"
)

// termDumb is the TERM value that cannot render a Palette.
const termDumb = "dumb"

// ColorEnabled honors NO_COLOR (any value but empty after trimming, see
// no-color.org), TERM=dumb, and whether the stream is a terminal.
// CLICOLOR_FORCE / FORCE_COLOR turn color back on for a pipe, which is what
// `gauntlet … | less -R` needs.
//
// TERM and NO_COLOR are compared the way every other documented value is
// read, trimmed (and TERM case-folded). An exact match let TERM=DUMB, or a
// TERM carrying a trailing space from a wrapper that appends to it, keep a
// Palette a dumb terminal cannot show, while the variable two lines below
// answered the same question the documented way; a NO_COLOR of only spaces
// likewise counted as set while stating nothing, unlike every other variable
// here, where a blank value defers to the next rule instead of deciding it.
func ColorEnabled(f *os.File) bool {
	if strings.TrimSpace(os.Getenv(EnvNoColor)) != "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv(EnvTerm)), termDumb) {
		return false
	}
	for _, name := range []string{EnvCLIColorForce, EnvForceColor} {
		if envx.On(os.Getenv(name)) {
			return true
		}
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
