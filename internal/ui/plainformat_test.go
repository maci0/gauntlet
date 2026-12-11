// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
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
				st := paletteStyleOf(i)
				for _, s := range samples {
					if got, want := renderPalette(i, s), st.Render(s); got != want {
						t.Errorf("prof=%v dark=%v style=%d in=%q: fast=%q lipgloss=%q", prof, dark, i, s, got, want)
					}
				}
			}
			for _, c := range []lipgloss.TerminalColor{cGreen, cCyan, lipgloss.Color("1"), lipgloss.Color("#123456")} {
				st := lipgloss.NewStyle().Foreground(c)
				for _, s := range samples {
					if got, want := styled(c, s), st.Render(s); got != want {
						t.Errorf("prof=%v dark=%v styled in=%q: fast=%q lipgloss=%q", prof, dark, s, got, want)
					}
				}
			}
			bold := lipgloss.NewStyle().Bold(true).Foreground(cGreen)
			if got, want := renderPlain(bold, "x"), bold.Render("x"); got != want {
				t.Errorf("prof=%v dark=%v bold: fast=%q lipgloss=%q", prof, dark, got, want)
			}
		}
	}
}
