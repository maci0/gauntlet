// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// The concatenation fast path must stay byte-identical to the lipgloss
// render it replaces, in every profile and on both backgrounds: an
// adaptive color resolves differently per background, and Ascii has no
// escapes at all, so all four combinations are exercised.
func TestRenderPaletteMatchesLipgloss(t *testing.T) {
	r := lipgloss.DefaultRenderer()
	prevProf := r.ColorProfile()
	prevDark := r.HasDarkBackground()
	t.Cleanup(func() {
		r.SetColorProfile(prevProf)
		r.SetHasDarkBackground(prevDark)
	})
	samples := []string{"", "x", "a b", "✓ done", "  pad  ", "line\nnext", "a\tb", "a\r\nb"}
	for _, prof := range []termenv.Profile{termenv.TrueColor, termenv.ANSI256, termenv.ANSI, termenv.Ascii} {
		for _, dark := range []bool{true, false} {
			r.SetColorProfile(prof)
			r.SetHasDarkBackground(dark)
			for i := range paletteStyleCount {
				st := paletteStyles[i]
				for _, s := range samples {
					if got, want := renderPalette(i, s), st.Render(s); got != want {
						t.Errorf("prof=%v dark=%v style=%d in=%q: fast=%q lipgloss=%q", prof, dark, i, s, got, want)
					}
				}
			}
			for _, c := range []lipgloss.TerminalColor{cGreen, cCyan, lipgloss.Color("1"), lipgloss.Color("#123456")} {
				st := lipgloss.NewStyle().Foreground(c)
				for _, s := range samples {
					if got, want := fg(c).render(s), st.Render(s); got != want {
						t.Errorf("prof=%v dark=%v styled in=%q: fast=%q lipgloss=%q", prof, dark, s, got, want)
					}
				}
			}
			for i, c := range heatSteps {
				var bold strings.Builder
				paletteNow().boldHeat[i].writeBytes(&bold, []byte("x"))
				if got, want := bold.String(), lipgloss.NewStyle().Bold(true).Foreground(c).Render("x"); got != want {
					t.Errorf("prof=%v dark=%v bold: fast=%q lipgloss=%q", prof, dark, got, want)
				}
			}
		}
	}
}

// A rate a replayed bound figure yields (1<<40 tokens over the
// half-second window, ~2.2e12) must stay dashboard-width: the k branch
// printed its thirteen digits verbatim and pushed the lane row out.
func TestFmtRateScalesPastK(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want string
	}{
		{999_949, "999.9k"},
		{999_950, "1.0M"},
		{1_500_000, "1.5M"},
		{999_949_999, "999.9M"},
		{999_950_000, "1.0G"},
		{2_199_023_255_552, "2199.0G"},
	} {
		if got := fmtRate(tc.v); got != tc.want {
			t.Errorf("fmtRate(%v) = %q, want %q", tc.v, got, tc.want)
		}
	}
}
