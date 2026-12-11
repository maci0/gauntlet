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
	"sync"
	"testing"
)

// Compiled once at package level, not per shot inside the test loop:
// MustCompile re-parses the pattern on every call, and the picture
// pattern never varies while the img patterns are the two fixed shots.
var (
	readmePictureRe         = regexp.MustCompile(`(?s)<picture>.*?</picture>`)
	readmeShotImgRe         = map[string]*regexp.Regexp{}
	readmeShotImgReInitOnce = sync.Once{}
)

func readmeShotImg(shot string) *regexp.Regexp {
	readmeShotImgReInitOnce.Do(func() {
		for _, s := range []string{"dashboard", "launcher"} {
			readmeShotImgRe[s] = regexp.MustCompile(`<img[^>]*src="assets/` + s + `-900\.png"[^>]*>`)
		}
	})
	return readmeShotImgRe[shot]
}

// The README renders both screenshots at 900 CSS px wide, so the 2574px
// originals were oversized for the slot: 83919 bytes for the dashboard and
// 88506 for the launcher where the 900px variants are far smaller. The
// README therefore serves the same srcset shape as the site, with the
// original only as the largest candidate, lazy loading, low fetch priority
// (both sit below the fold), and width/height matching the 900px canvas so
// the box is reserved before the picture loads.
func TestReadmeScreenshotsAreSizedForTheirWidth(t *testing.T) {
	assets := filepath.Join(moduleRoot(t), "assets")
	pngSize := func(name string) (uint32, uint32, int64) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(assets, name))
		if err != nil {
			t.Fatalf("reading assets/%s: %v", name, err)
		}
		if len(b) < 24 || string(b[0:8]) != "\x89PNG\r\n\x1a\n" || string(b[12:16]) != "IHDR" {
			t.Fatalf("assets/%s is not a PNG with an IHDR chunk", name)
		}
		if len(b) < 12 || string(b[len(b)-8:len(b)-4]) != "IEND" {
			t.Fatalf("assets/%s has no terminating IEND chunk: the file is truncated", name)
		}
		if binary.BigEndian.Uint32(b[16:20]) == 0 {
			t.Fatalf("assets/%s declares a zero width in its IHDR, so the height scaling below divides by zero", name)
		}
		return binary.BigEndian.Uint32(b[16:20]), binary.BigEndian.Uint32(b[20:24]), int64(len(b))
	}
	readme := readRepoFile(t, filepath.Join(moduleRoot(t), "README.md"))
	for _, shot := range []string{"dashboard", "launcher"} {
		srcW, srcH, srcBytes := pngSize(shot + ".png")
		prevBytes := int64(0)
		for _, variant := range []string{"900", "1800"} {
			name := shot + "-" + variant + ".png"
			w, h, size := pngSize(name)
			wantW, _ := strconv.ParseUint(variant, 10, 32)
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
		for _, name := range []string{shot + "-900.webp", shot + "-1800.webp", shot + ".webp"} {
			b, err := os.ReadFile(filepath.Join(assets, name))
			if err != nil {
				t.Fatalf("reading assets/%s: %v", name, err)
			}
			if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" || string(b[12:16]) != "VP8L" || b[20] != 0x2f {
				t.Fatalf("assets/%s is not a lossless WebP", name)
			}
			packed := binary.LittleEndian.Uint32(b[21:25])
			webpW, webpH := packed&0x3fff+1, packed>>14&0x3fff+1
			pngName := strings.TrimSuffix(name, ".webp") + ".png"
			pngW, pngH, pngBytes := pngSize(pngName)
			if webpW != pngW || webpH != pngH {
				t.Errorf("%s is %dx%d, want its PNG twin's %dx%d canvas", name, webpW, webpH, pngW, pngH)
			}
			if int64(len(b)) >= pngBytes {
				t.Errorf("%s is %d bytes, no smaller than the %d-byte %s it is a twin of", name, len(b), pngBytes, pngName)
			}
		}
		img := readmeShotImg(shot).FindString(readme)
		if img == "" {
			t.Fatalf("the README %s screenshot img does not start from the 900px variant", shot)
		}
		_, h900, _ := pngSize(shot + "-900.png")
		for _, want := range []string{
			`src="assets/` + shot + `-900.png"`,
			`srcset="assets/` + shot + `-900.png 900w, assets/` + shot + `-1800.png 1800w, assets/` + shot + `.png 2574w"`,
			`sizes="(max-width: 900px) 100vw, 900px"`,
			`width="900" height="` + strconv.FormatUint(uint64(h900), 10) + `"`,
			`loading="lazy"`,
			`decoding="async"`,
			`fetchpriority="low"`,
		} {
			if !strings.Contains(img, want) {
				t.Errorf("the README %s img does not declare %s: %s", shot, want, img)
			}
		}
		wantSource := `<source type="image/webp" srcset="assets/` + shot + `-900.webp 900w, assets/` + shot + `-1800.webp 1800w, assets/` + shot + `.webp 2574w" sizes="(max-width: 900px) 100vw, 900px">`
		pic := ""
		for _, cand := range readmePictureRe.FindAllString(readme, -1) {
			if strings.Contains(cand, "assets/"+shot+"-900.webp") {
				pic = cand
				break
			}
		}
		if pic == "" {
			t.Errorf("the README %s screenshot has no WebP picture source", shot)
			continue
		}
		if !strings.Contains(pic, wantSource) {
			t.Errorf("the README %s WebP source does not declare %s: %s", shot, wantSource, pic[:min(len(pic), 200)])
		}
	}
	if !strings.Contains(readme, `<img src="assets/logo-light.svg" alt="gauntlet" width="420" height="122">`) {
		t.Error("the README wordmark does not declare width and height, so its box reflows when the SVG loads")
	}
}
