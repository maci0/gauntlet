// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Color policy and ANSI palette for the plain reporter. The package
// comment lives in report.go.

package report

import (
	"os"
	"strings"

	"github.com/maci0/gauntlet/internal/envx"
)

// Palette is ANSI styling for the plain (non-TUI) output. Kept to a handful
// of codes: this is a log, and the dashboard is where color does real work.
type Palette struct{ On bool }

const (
	ansiBold   = "\x1b[1m"
	ansiThink  = "\x1b[2;3m" // legible, but subordinate to what the agent wrote
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiBlue   = "\x1b[34m"
	ansiReset  = "\x1b[0m"
)

func (p Palette) wrapPrefix(prefix, s string) string {
	if !p.On {
		return s
	}
	var b strings.Builder
	b.Grow(len(prefix) + len(s) + len(ansiReset))
	b.WriteString(prefix)
	b.WriteString(s)
	b.WriteString(ansiReset)
	return b.String()
}

// Bold wraps s in the bold code.
func (p Palette) Bold(s string) string { return p.wrapPrefix(ansiBold, s) }

// Dim wraps s in the dim code.
func (p Palette) Dim(s string) string { return p.wrapPrefix(ansiDim, s) }

// Red wraps s in the red code.
func (p Palette) Red(s string) string { return p.wrapPrefix(ansiRed, s) }

// Green wraps s in the green code.
func (p Palette) Green(s string) string { return p.wrapPrefix(ansiGreen, s) }

// Yellow wraps s in the yellow code.
func (p Palette) Yellow(s string) string { return p.wrapPrefix(ansiYellow, s) }

// Blue wraps s in the blue code.
func (p Palette) Blue(s string) string { return p.wrapPrefix(ansiBlue, s) }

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

// ColorEnabled honors NO_COLOR (see no-color.org) and TERM=dumb, then
// CLICOLOR_FORCE / FORCE_COLOR, which color a pipe as `gauntlet … | less -R`
// needs, and else asks whether f is a terminal. Values are trimmed, and TERM is
// case-folded; a blank one decides nothing.
func ColorEnabled(f *os.File) bool {
	if strings.TrimSpace(os.Getenv(EnvNoColor)) != "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv(EnvTerm)), termDumb) {
		return false
	}
	// CLICOLOR_FORCE outranks FORCE_COLOR: an explicit false in the first
	// turns color off even when a CI exports FORCE_COLOR=1, and a blank one
	// defers. Resolve is that precedence, shared with the motion names.
	if forced, decided := envx.Resolve(os.Getenv(EnvCLIColorForce), os.Getenv(EnvForceColor)); decided {
		return forced
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
