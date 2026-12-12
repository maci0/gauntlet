// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"sync"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// TestPaletteFormatConcurrent: concurrent paletteFormat calls must not
// race the cache insert that follows a miss, and the value each caller
// gets must be the format its profile actually resolves to. The race
// detector covers the first half; asserting the values covers the
// second: a cache keyed on the wrong profile (or a torn read after the
// Ascii entry is deleted under the goroutines) returns another
// profile's escapes, which the race detector alone passes — and this
// test previously discarded every result, so that bug was invisible.
func TestPaletteFormatConcurrent(t *testing.T) {
	r := lipgloss.DefaultRenderer()
	prevProf, prevDark := r.ColorProfile(), r.HasDarkBackground()
	t.Cleanup(func() { r.SetColorProfile(prevProf); r.SetHasDarkBackground(prevDark) })

	// want[i] is the format for style i under the profile/dark pair, read
	// from a cold cache entry derived just now, so the concurrent reads
	// are checked against paletteStyleOf's own rendering, not against a
	// copy of paletteFormat's cache logic.
	want := make(map[profileKey][paletteStyleCount]plainFormat)
	for _, prof := range []termenv.Profile{termenv.TrueColor, termenv.ANSI256, termenv.ANSI, termenv.Ascii} {
		for _, dark := range []bool{true, false} {
			r.SetColorProfile(prof)
			r.SetHasDarkBackground(dark)
			key := profileKey{prof: prof, dark: dark}
			paletteFormatsMu.Lock()
			if m := paletteFormats.Load(); m != nil {
				delete(*m, key)
			}
			paletteFormatsMu.Unlock()
			var formats [paletteStyleCount]plainFormat
			for i := paletteStyle(0); i < paletteStyleCount; i++ {
				formats[i] = paletteFormat(i)
			}
			want[key] = formats
		}
	}

	// Park the renderer on one profile so every goroutine resolves the
	// same key, then churn: each goroutine deletes that profile's entry
	// between calls, forcing the miss/insert path to race the hits.
	const prof, dark = termenv.TrueColor, true
	r.SetColorProfile(prof)
	r.SetHasDarkBackground(dark)
	key := profileKey{prof: prof, dark: dark}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				style := paletteStyle(i % int(paletteStyleCount))
				if got := paletteFormat(style); got != want[key][style] {
					t.Errorf("paletteFormat(%d) under %v/dark=%v = %+v, want %+v", style, prof, dark, got, want[key][style])
					return
				}
				paletteFormatsMu.Lock()
				if m := paletteFormats.Load(); m != nil {
					delete(*m, key)
				}
				paletteFormatsMu.Unlock()
				if got := paletteFormat(style); got != want[key][style] {
					t.Errorf("paletteFormat(%d) after eviction = %+v, want %+v", style, got, want[key][style])
					return
				}
			}
		}()
	}
	wg.Wait()
}
