// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"sync"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Concurrent paletteFormat calls must not race the cache insert that
// follows a miss: the published map is mutated in place under
// paletteFormatsMu, so a hit takes the read lock.
func TestPaletteFormatConcurrent(t *testing.T) {
	r := lipgloss.DefaultRenderer()
	prevProf, prevDark := r.ColorProfile(), r.HasDarkBackground()
	t.Cleanup(func() { r.SetColorProfile(prevProf); r.SetHasDarkBackground(prevDark) })
	for _, prof := range []termenv.Profile{termenv.TrueColor, termenv.ANSI256, termenv.ANSI, termenv.Ascii} {
		for _, dark := range []bool{true, false} {
			r.SetColorProfile(prof)
			r.SetHasDarkBackground(dark)
			_ = paletteFormat(paletteTitle)
		}
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				_ = paletteFormat(paletteStyle(i % int(paletteStyleCount)))
				paletteFormatsMu.Lock()
				if m := paletteFormats.Load(); m != nil {
					delete(*m, profileKey{prof: termenv.Ascii, dark: false})
				}
				paletteFormatsMu.Unlock()
			}
		}()
	}
	wg.Wait()
}
