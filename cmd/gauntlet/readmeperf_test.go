// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"image"
	_ "image/png"
	"math"
	"os"
	"os/exec"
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
	// Memoized per name: the variant loop, the WebP twin loop, and the
	// height lookup below each ask for the same PNGs, and re-reading the
	// largest them on every ask re-paid the disk read for a cached answer
	// the second time.
	type pngInfo struct {
		w, h  uint32
		bytes int64
	}
	pngCache := map[string]pngInfo{}
	pngSize := func(name string) (uint32, uint32, int64) {
		t.Helper()
		if info, ok := pngCache[name]; ok {
			return info.w, info.h, info.bytes
		}
		// Header + size only: offsets 0..24 plus the last 8 bytes carry
		// everything this test reads, so the full file (up to ~90KB per
		// shot) need not be read to learn width, height and byte count.
		f, err := os.Open(filepath.Join(assets, name))
		if err != nil {
			t.Fatalf("reading assets/%s: %v", name, err)
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			t.Fatalf("reading assets/%s: %v", name, err)
		}
		head := make([]byte, 24)
		if _, err := f.ReadAt(head, 0); err != nil {
			t.Fatalf("reading assets/%s: %v", name, err)
		}
		tail := make([]byte, 8)
		if _, err := f.ReadAt(tail, fi.Size()-8); err != nil {
			t.Fatalf("reading assets/%s: %v", name, err)
		}
		if string(head[0:8]) != "\x89PNG\r\n\x1a\n" || string(head[12:16]) != "IHDR" {
			t.Fatalf("assets/%s is not a PNG with an IHDR chunk", name)
		}
		// Last 8 bytes are the IEND type then its CRC; the 4-byte length
		// before them falls outside this window.
		if string(tail[0:4]) != "IEND" {
			t.Fatalf("assets/%s has no terminating IEND chunk: the file is truncated", name)
		}
		if binary.BigEndian.Uint32(head[16:20]) == 0 {
			t.Fatalf("assets/%s declares a zero width in its IHDR, so the height scaling below divides by zero", name)
		}
		info := pngInfo{binary.BigEndian.Uint32(head[16:20]), binary.BigEndian.Uint32(head[20:24]), fi.Size()}
		pngCache[name] = info
		return info.w, info.h, info.bytes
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
		// The WebP pixel proof, as siteperf_test.go holds the site twins:
		// header and byte checks alone pass a twin encoding the wrong
		// picture or a corrupted payload at the right canvas, so each is
		// decoded and compared RGBA-equal to its PNG — lossless VP8L
		// promises identity, so no tolerance is taken. ffmpeg is the
		// decoder; a run that requires its verdict (GAUNTLET_REQUIRE_FFMPEG,
		// or a CI runner, which is where the gate decides merges) fails
		// without it rather than passing an unproven twin. A local run
		// without it still skips the pixel proof below, but says so.
		ffmpeg, ffmpegErr := exec.LookPath("ffmpeg")
		if ffmpegErr != nil && (os.Getenv("GAUNTLET_REQUIRE_FFMPEG") != "" || os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("CI") == "true") {
			t.Fatalf("ffmpeg not on PATH, but this run requires the WebP pixel proof: %v", ffmpegErr)
		}
		if ffmpegErr != nil {
			t.Logf("ffmpeg not on PATH: the WebP pixel proof did not run and decides nothing: %v", ffmpegErr)
		}
		proved := map[string][sha256.Size]byte{}
		if ffmpegErr == nil {
			decodeRGBA := func(name string) []byte {
				t.Helper()
				cmd := exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(assets, name), "-f", "rawvideo", "-pix_fmt", "rgba", "-")
				var out, errb bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &errb
				if err := cmd.Run(); err != nil {
					t.Fatalf("decoding assets/%s with ffmpeg: %v: %s", name, err, strings.TrimSpace(errb.String()))
				}
				return out.Bytes()
			}
			for _, name := range []string{shot + "-900.webp", shot + "-1800.webp", shot + ".webp"} {
				pngName := strings.TrimSuffix(name, ".webp") + ".png"
				webpPx, pngPx := decodeRGBA(name), decodeRGBA(pngName)
				if len(webpPx) == 0 || len(webpPx) != len(pngPx) {
					t.Fatalf("assets/%s decodes to %d RGBA bytes, its PNG twin %s to %d: the canvases differ", name, len(webpPx), pngName, len(pngPx))
				}
				proved[name] = sha256.Sum256(webpPx)
				if proved[name] != sha256.Sum256(pngPx) {
					t.Errorf("assets/%s is not pixel-identical to %s: a lossless twin must decode RGBA-equal to the PNG it replaces", name, pngName)
				}
			}
			for _, name := range []string{shot + "-900.webp", shot + "-1800.webp", shot + ".webp"} {
				if _, ok := proved[name]; !ok {
					t.Fatalf("assets/%s was not decoded: the WebP pixel proof did not run for every twin", name)
				}
			}
		}
		for _, name := range []string{shot + "-900.webp", shot + "-1800.webp", shot + ".webp"} {
			// The whole file is read: the header alone passes a truncated
			// or padded twin, as siteperf_test.go holds.
			b, err := os.ReadFile(filepath.Join(assets, name))
			if err != nil {
				t.Fatalf("reading assets/%s: %v", name, err)
			}
			if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" || string(b[12:16]) != "VP8L" || b[20] != 0x2f {
				t.Fatalf("assets/%s is not a lossless WebP", name)
			}
			if riff := int64(binary.LittleEndian.Uint32(b[4:8])) + 8; riff != int64(len(b)) {
				t.Fatalf("assets/%s declares %d RIFF bytes, want its %d-byte file size: the file is truncated or padded", name, riff, len(b))
			}
			if chunkEnd := int64(20) + int64(binary.LittleEndian.Uint32(b[16:20])); chunkEnd != int64(len(b)) && chunkEnd+1 != int64(len(b)) {
				t.Fatalf("assets/%s declares a VP8L chunk ending at byte %d, want its %d-byte file size: the file is truncated or padded", name, chunkEnd, len(b))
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
			`srcset="assets/` + shot + `-900.png 900w, assets/` + shot + `-1800.png 1800w, assets/` + shot + `.png ` + strconv.FormatUint(uint64(srcW), 10) + `w"`,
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
		wantSource := `<source type="image/webp" srcset="assets/` + shot + `-900.webp 900w, assets/` + shot + `-1800.webp 1800w, assets/` + shot + `.webp ` + strconv.FormatUint(uint64(srcW), 10) + `w" sizes="(max-width: 900px) 100vw, 900px">`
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
		// The AVIF source sits ahead of the WebP one, as on the site:
		// smaller than the lossless WebP at the 900/1800 widths a
		// visitor downloads (18,008 vs 28,304 bytes for the dashboard
		// at 900w, 18,438 vs 30,612 for the launcher) at a measured
		// mean channel difference under 1 against its PNG, so an
		// AVIF-capable browser downloads fewer bytes and the rest
		// keep the pixel-identical WebP. Each AVIF is a complete
		// avif-brand file smaller than its WebP twin at the same
		// canvas, proved against the PNG by the same decode path the
		// WebP twins use. A cancelled source is not a skipped case:
		// an earlier source a browser accepts wins over the checked
		// one, so nothing may precede the AVIF source.
		wantAvif := `<source type="image/avif" srcset="assets/` + shot + `-900.avif 900w, assets/` + shot + `-1800.avif 1800w, assets/` + shot + `.avif ` + strconv.FormatUint(uint64(srcW), 10) + `w" sizes="(max-width: 900px) 100vw, 900px">`
		if !strings.Contains(pic, wantAvif) {
			t.Errorf("the README %s AVIF source does not declare %s: %s", shot, wantAvif, pic[:min(len(pic), 200)])
		}
		if i := strings.Index(pic, "<source"); i >= 0 && !strings.HasPrefix(pic[i:], wantAvif) {
			t.Errorf("the README %s AVIF source is not the picture's first source, so an earlier source wins and browsers never download the AVIF: %s", shot, pic[:min(len(pic), 200)])
		}
		if i := strings.Index(pic, wantAvif); i < 0 || !strings.Contains(pic[i:], wantSource) || strings.Index(pic, wantAvif) > strings.Index(pic, wantSource) {
			t.Errorf("the README %s WebP source does not follow the AVIF source, so AVIF-capable browsers never reach the smaller file", shot)
		}
		for _, name := range []string{shot + "-900.avif", shot + "-1800.avif", shot + ".avif"} {
			b, err := os.ReadFile(filepath.Join(assets, name))
			if err != nil {
				t.Fatalf("reading assets/%s: %v", name, err)
			}
			if len(b) < 12 || string(b[4:8]) != "ftyp" || string(b[8:12]) != "avif" {
				t.Fatalf("assets/%s is not an AVIF file", name)
			}
			webpName := strings.TrimSuffix(name, ".avif") + ".webp"
			wb, err := os.ReadFile(filepath.Join(assets, webpName))
			if err != nil {
				t.Fatalf("reading assets/%s: %v", webpName, err)
			}
			if int64(len(b)) >= int64(len(wb)) {
				t.Errorf("%s is %d bytes, no smaller than the %d-byte %s it replaces for AVIF-capable browsers", name, len(b), len(wb), webpName)
			}
			if ffmpegErr != nil {
				t.Logf("ffmpeg not on PATH: the AVIF pixel proof for %s did not run and decides nothing: %v", name, ffmpegErr)
			}
			if ffmpegErr == nil {
				cmd := exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(assets, name), "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgba", "-")
				var out, errb bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &errb
				if err := cmd.Run(); err != nil {
					t.Fatalf("decoding %s with ffmpeg: %v: %s", name, err, strings.TrimSpace(errb.String()))
				}
				avifPx := out.Bytes()
				pngName := strings.TrimSuffix(name, ".avif") + ".png"
				cmd = exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(assets, pngName), "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgba", "-")
				out.Reset()
				cmd.Stdout, cmd.Stderr = &out, &errb
				if err := cmd.Run(); err != nil {
					t.Fatalf("decoding %s with ffmpeg: %v: %s", pngName, err, strings.TrimSpace(errb.String()))
				}
				pngPx := out.Bytes()
				if len(avifPx) == 0 || len(avifPx) != len(pngPx) {
					t.Fatalf("%s decodes to %d RGBA bytes, its PNG %s to %d: the canvases differ", name, len(avifPx), pngName, len(pngPx))
				}
				var sum float64
				for i := range avifPx {
					d := float64(avifPx[i]) - float64(pngPx[i])
					if d < 0 {
						d = -d
					}
					sum += d
				}
				if mean := sum / float64(len(avifPx)); mean > 4 {
					t.Errorf("%s differs from %s by %.1f per channel on average, want at most 4: it is not the screenshot at a readable quality", name, pngName, mean)
				}
			}
		}
	}
	if !strings.Contains(readme, `<img src="assets/logo-light.svg" alt="gauntlet" width="420" height="122" fetchpriority="high">`) {
		t.Error("the README wordmark does not declare width, height and high fetch priority, so its box reflows when the SVG loads and it queues behind the below-fold screenshots")
	}
}

// Each resized PNG variant must be the source scaled, not another
// picture at the right size: the byte and IHDR checks above pass a
// same-aspect wrong screenshot, so each variant is compared against
// the box average of the source it maps to, as
// TestSiteScreenshotIsSizedForItsColumn does for the site's variants.
// A sample count is asserted so a degenerate comparison cannot pass
// vacuously.
func TestReadmeVariantsAreTheirSourceScaled(t *testing.T) {
	assets := filepath.Join(moduleRoot(t), "assets")
	decode := func(name string) image.Image {
		t.Helper()
		f, err := os.Open(filepath.Join(assets, name))
		if err != nil {
			t.Fatalf("reading assets/%s: %v", name, err)
		}
		defer f.Close()
		img, _, err := image.Decode(f)
		if err != nil {
			t.Fatalf("decoding assets/%s: %v", name, err)
		}
		return img
	}
	for _, shot := range []string{"dashboard", "launcher"} {
		srcImg := decode(shot + ".png")
		sb := srcImg.Bounds()
		for _, variant := range []string{"900", "1800"} {
			name := shot + "-" + variant + ".png"
			vImg := decode(name)
			vb := vImg.Bounds()
			const stride = 7
			var sum float64
			var samples int64
			for y := vb.Min.Y; y < vb.Max.Y; y += stride {
				y0 := sb.Min.Y + (y-vb.Min.Y)*sb.Dy()/vb.Dy()
				y1 := sb.Min.Y + (y-vb.Min.Y+1)*sb.Dy()/vb.Dy()
				if y1 <= y0 {
					y1 = y0 + 1
				}
				for x := vb.Min.X; x < vb.Max.X; x += stride {
					x0 := sb.Min.X + (x-vb.Min.X)*sb.Dx()/vb.Dx()
					x1 := sb.Min.X + (x-vb.Min.X+1)*sb.Dx()/vb.Dx()
					if x1 <= x0 {
						x1 = x0 + 1
					}
					var ar, ag, ab, n float64
					for yy := y0; yy < y1; yy++ {
						for xx := x0; xx < x1; xx++ {
							r, g, b, _ := srcImg.At(xx, yy).RGBA()
							ar += float64(r >> 8)
							ag += float64(g >> 8)
							ab += float64(b >> 8)
							n++
						}
					}
					r2, g2, b2, _ := vImg.At(x, y).RGBA()
					sum += math.Abs(ar/n-float64(r2>>8)) + math.Abs(ag/n-float64(g2>>8)) + math.Abs(ab/n-float64(b2>>8))
					samples++
				}
			}
			if samples < 1000 {
				t.Fatalf("%s pixel proof sampled only %d pixels; the comparison did not run", name, samples)
			}
			if mean := sum / float64(samples); mean > 12 {
				t.Errorf("%s differs from %s.png by %.2f per sampled pixel on average (channel sum), want at most 12: it is not the source scaled to its name", name, shot, mean)
			}
		}
	}
}
