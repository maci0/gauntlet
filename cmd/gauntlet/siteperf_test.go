// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The screenshot renders at most 928 CSS px wide (the 960px column less
// 2x16px padding), so the 2574px original is 2.8x the pixels a visitor
// displays and, at 83919 bytes against 32488 at 928px, most of what the
// page costs to fetch. The page therefore serves resized variants through
// srcset and keeps the original only as the largest candidate. This holds
// the three together: each variant exists and is a complete PNG, its IHDR
// is the source scaled to its name, its bytes are smaller than the
// source's, and the img tag declares the srcset, a sizes matching the
// column, and lazy loading, since the screenshot sits below the tagline
// and the calls to action that are the first paint. A variant regenerated
// at another size, a truncated one, or a srcset that stops matching the
// files, fails here instead of silently returning the original bytes to
// the column.
func TestSiteScreenshotIsSizedForItsColumn(t *testing.T) {
	pngSize := func(name string) (uint32, uint32, int64) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(siteRoot(t), name))
		if err != nil {
			t.Fatalf("reading site/public/%s: %v", name, err)
		}
		if len(b) < 24 || string(b[0:8]) != "\x89PNG\r\n\x1a\n" || string(b[12:16]) != "IHDR" {
			t.Fatalf("site/public/%s is not a PNG with an IHDR chunk", name)
		}
		// IHDR alone passes a truncated file: a variant cut mid-stream
		// keeps its header and dimensions and fails only when a browser
		// decodes it. The terminating IEND chunk is the last twelve
		// bytes (zero length, "IEND", its CRC), so requiring it makes a
		// cut file fail here instead of shipping a broken screenshot
		// that the byte-size checks below would still call smaller.
		if len(b) < 12 || string(b[len(b)-8:len(b)-4]) != "IEND" {
			t.Fatalf("site/public/%s has no terminating IEND chunk: the file is truncated", name)
		}
		return binary.BigEndian.Uint32(b[16:20]), binary.BigEndian.Uint32(b[20:24]), int64(len(b))
	}
	srcW, srcH, srcBytes := pngSize("dashboard.png")
	prevBytes := int64(0)
	for _, name := range []string{"dashboard-928.png", "dashboard-1856.png"} {
		w, h, size := pngSize(name)
		wantW, _ := strconv.ParseUint(strings.TrimPrefix(strings.TrimSuffix(name, ".png"), "dashboard-"), 10, 32)
		if uint64(w) != wantW {
			t.Errorf("%s is %dpx wide, want %d from its name", name, w, wantW)
		}
		wantH := uint64(srcH) * uint64(w) / uint64(srcW)
		if d := uint64(h); d+1 < wantH || d > wantH+1 {
			t.Errorf("%s is %dx%d, want height %d scaled from the %dx%d source", name, w, h, wantH, srcW, srcH)
		}
		if size >= srcBytes {
			t.Errorf("%s is %d bytes, no smaller than the %d-byte source it exists to replace", name, size, srcBytes)
		}
		if prevBytes > 0 && size <= prevBytes {
			t.Errorf("%s is %d bytes, no larger than the smaller variant's %d; candidates must grow with their width", name, size, prevBytes)
		}
		prevBytes = size
	}
	shot := regexp.MustCompile(`<img[^>]*class="shot"[^>]*>`).FindString(readSiteFile(t, "index.html"))
	if shot == "" {
		t.Fatal("the dashboard screenshot is gone from the page")
	}
	for _, want := range []string{
		`src="dashboard-928.png"`,
		`srcset="dashboard-928.png 928w, dashboard-1856.png 1856w, dashboard.png 2574w"`,
		`sizes="(max-width: 960px) calc(100vw - 32px), 928px"`,
		`loading="lazy"`,
		`decoding="async"`,
	} {
		if !strings.Contains(shot, want) {
			t.Errorf("the screenshot img does not declare %s: %s", want, shot)
		}
	}
	if strings.Contains(shot, `fetchpriority="high"`) {
		t.Error("the below-the-fold screenshot claims high fetch priority, competing with the logo the first paint needs")
	}
	logo := regexp.MustCompile(`<img[^>]*src="logo-light\.svg"[^>]*>`).FindString(readSiteFile(t, "index.html"))
	if logo == "" || !strings.Contains(logo, `fetchpriority="high"`) {
		t.Errorf("the wordmark the first paint needs does not claim high fetch priority: %s", logo)
	}
	if strings.Contains(logo, `loading="lazy"`) {
		t.Error("the wordmark above the fold is lazy-loaded, so the heading paints without its name")
	}
}
