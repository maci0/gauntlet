// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"compress/gzip"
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
	"testing"
)

// Compiled once at package level, not per run of the one test that uses
// them: MustCompile in a test body re-parses the pattern on every run. The
// shot pattern reuses siteShotImgRe from site_test.go, the same pattern
// compiled once there.
var (
	siteLogoImgRe = regexp.MustCompile(`<img[^>]*src="logo-light\.svg"[^>]*>`)
	sitePictureRe = regexp.MustCompile(`(?s)<picture>.*?</picture>`)
)

// The screenshot renders at most 928 CSS px wide (the 960px column less
// 2x16px padding), so the 2574px original is 2.8x the pixels a visitor
// displays and, at 83919 bytes against 32488 at 928px, most of what the
// page costs to fetch. The page therefore serves resized variants through
// srcset and keeps the original only as the largest candidate. A
// lossless WebP twin of each candidate (a picture source ahead of the
// PNG img) is pixel-identical (RGBA-equal) and smaller at every width,
// so a browser that decodes WebP downloads the smaller file and one
// that does not keeps the PNG; ahead of the WebP an AVIF twin of each
// candidate is smaller still (18,578 vs 27,350 bytes at 928w) at about
// 48 dB PSNR against its PNG, so an AVIF-capable browser downloads
// fewer bytes again. This holds the three together: each
// variant exists in both formats and is a complete PNG, its IHDR is
// the source scaled to its name, its bytes are smaller than the
// source's (and the WebP's than the PNG's), and the img tag declares
// the srcset, a sizes matching the column, and lazy loading, since the
// screenshot sits below the tagline and the calls to action that are
// the first paint. A variant regenerated at another size, a truncated
// one, or a srcset that stops matching the files, fails here instead
// of silently returning the original bytes to the column. The bytes
// checks alone pass a variant of the wrong picture (a launcher
// screenshot resized to 928px is complete, smaller, and rightly
// shaped, and a visitor downloads it for the dashboard), so each
// PNG variant is also compared pixel-wise against the source it
// claims to scale: a sampled box-average difference, stated here
// rather than exact equality because a resize is not identity.
func TestSiteScreenshotIsSizedForItsColumn(t *testing.T) {
	// Each PNG is read once: the WebP-twin loop asks for the canvas of
	// names the variant loop already measured, and re-reading three
	// screenshots to learn their headers again buys nothing.
	type pngInfo struct {
		w, h  uint32
		bytes int64
	}
	seen := map[string]pngInfo{}
	pngSize := func(name string) (uint32, uint32, int64) {
		t.Helper()
		if info, ok := seen[name]; ok {
			return info.w, info.h, info.bytes
		}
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
		w := binary.BigEndian.Uint32(b[16:20])
		h := binary.BigEndian.Uint32(b[20:24])
		seen[name] = pngInfo{w: w, h: h, bytes: int64(len(b))}
		return w, h, int64(len(b))
	}
	srcW, srcH, srcBytes := pngSize("dashboard.png")
	if srcW == 0 || srcH == 0 {
		t.Fatalf("dashboard.png is %dx%d, want positive source dimensions to scale variants from", srcW, srcH)
	}
	prevBytes := int64(0)
	for _, name := range []string{"dashboard-928.png", "dashboard-1856.png"} {
		w, h, size := pngSize(name)
		wantW, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSuffix(name, ".png"), "dashboard-"), 10, 32)
		if err != nil {
			t.Fatalf("variant name %s does not carry its width: %v", name, err)
		}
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
	// Pixel proof that each variant is the dashboard scaled, not another
	// picture at the right size. Each variant pixel is compared with
	// the average of the source box it maps to (the resize footprint),
	// summed over channels; a true variant scores about 5 here, a wrong
	// screenshot about 27, so the ceiling leaves re-encode headroom while
	// refusing a planted wrong image. Every pixel is examined:
	// sampling every seventh pixel in both axes would let a fault
	// confined between sampled rows or columns pass unseen, so the
	// stride is 1 and the examined count is asserted against the
	// full canvas so a degenerate comparison (every pixel skipped)
	// cannot pass vacuously.
	decodeSitePNG := func(name string) image.Image {
		t.Helper()
		f, err := os.Open(filepath.Join(siteRoot(t), name))
		if err != nil {
			t.Fatalf("reading site/public/%s: %v", name, err)
		}
		defer f.Close()
		img, _, err := image.Decode(f)
		if err != nil {
			t.Fatalf("decoding site/public/%s: %v", name, err)
		}
		return img
	}
	srcImg := decodeSitePNG("dashboard.png")
	sb := srcImg.Bounds()
	for _, name := range []string{"dashboard-928.png", "dashboard-1856.png"} {
		vImg := decodeSitePNG(name)
		vb := vImg.Bounds()
		const stride = 1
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
		if want := int64(vb.Dx() * vb.Dy()); samples != want {
			t.Fatalf("%s pixel proof examined %d pixels, want every one of its %d; the comparison did not run in full", name, samples, want)
		}
		if mean := sum / float64(samples); mean > 12 {
			t.Errorf("%s differs from dashboard.png by %d per sampled pixel on average (channel sum), want at most 12: it is not the dashboard scaled to its name", name, int(mean))
		}
	}
	indexHTML := readSiteFile(t, "index.html")
	shot := siteShotImgRe.FindString(indexHTML)
	if shot == "" {
		t.Fatal("the dashboard screenshot is gone from the page")
	}
	for _, want := range []string{
		`fetchpriority="low"`,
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
	logo := siteLogoImgRe.FindString(indexHTML)
	if logo == "" || !strings.Contains(logo, `fetchpriority="high"`) {
		t.Errorf("the wordmark the first paint needs does not claim high fetch priority: %s", logo)
	}
	if strings.Contains(logo, `loading="lazy"`) {
		t.Error("the wordmark above the fold is lazy-loaded, so the heading paints without its name")
	}
	// The wordmark is the first paint, so the page preloads the one its
	// colour scheme selects: `media` keeps the unmatched scheme's file
	// off the wire, and `fetchpriority="high"` alone only reorders
	// requests the parser has already reached. A preload dropped for one
	// scheme, or pointed at the other scheme's file, costs a round trip
	// on that scheme's first paint while the img tag still looks eager.
	// The preload itself carries the high priority too: a default-priority
	// preload is discovered in the head but competes at default priority
	// with the below-fold screenshot the scanner reaches moments later,
	// so the round trip the preload saves can still be spent queuing.
	for _, want := range []string{
		`<link rel="preload" href="logo-light.svg" as="image" type="image/svg+xml" media="(prefers-color-scheme: light)" fetchpriority="high">`,
		`<link rel="preload" href="logo-dark.svg" as="image" type="image/svg+xml" media="(prefers-color-scheme: dark)" fetchpriority="high">`,
	} {
		if !strings.Contains(indexHTML, want) {
			t.Errorf("the page does not preload %s", want)
		}
	}
	// The WebP twins a WebP-capable browser downloads instead of the PNG.
	// Each is RIFF/WEBP with a lossless VP8L chunk at the source's canvas
	// size, smaller than the PNG at the same width, pixel-identical to
	// that PNG, and the picture must offer them in the same
	// srcset/sizes shape as the PNG candidates, so the smaller encoding
	// is the one a modern browser picks per width. Header and byte
	// checks alone pass a twin encoding the wrong picture at the right
	// canvas (a solid-colour or launcher image regenerated as WebP is
	// complete, smaller, and rightly shaped), so each twin is decoded
	// and compared RGBA-equal against its PNG, the exact claim above:
	// lossless VP8L promises identity, so no tolerance is taken.
	// ffmpeg is the decoder; a run that requires its verdict
	// (GAUNTLET_REQUIRE_FFMPEG, or a CI runner, which is where the gate
	// decides merges) fails without it rather than passing an unproven
	// twin, the same rule workflowshell_test.go holds shellcheck to.
	// A local run without it still skips the pixel proof below, but says
	// so: a silent pass here is a verdict over twins nobody decoded.
	ffmpeg, ffmpegErr := exec.LookPath("ffmpeg")
	if ffmpegErr != nil && (os.Getenv("GAUNTLET_REQUIRE_FFMPEG") != "" || os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("CI") == "true") {
		t.Fatalf("ffmpeg not on PATH, but this run requires the WebP pixel proof: %v", ffmpegErr)
	}
	if ffmpegErr != nil {
		t.Logf("ffmpeg not on PATH: the WebP pixel proof did not run and decides nothing: %v", ffmpegErr)
	}
	webpPixels := map[string][sha256.Size]byte{}
	if ffmpegErr == nil {
		decodeRGBA := func(name string) []byte {
			t.Helper()
			cmd := exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(siteRoot(t), name), "-f", "rawvideo", "-pix_fmt", "rgba", "-")
			var out, errb bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errb
			if err := cmd.Run(); err != nil {
				t.Fatalf("decoding %s with ffmpeg: %v: %s", name, err, strings.TrimSpace(errb.String()))
			}
			return out.Bytes()
		}
		for _, name := range []string{"dashboard-928.webp", "dashboard-1856.webp", "dashboard.webp"} {
			pngName := strings.TrimSuffix(name, ".webp") + ".png"
			webpPx, pngPx := decodeRGBA(name), decodeRGBA(pngName)
			if len(webpPx) == 0 || len(webpPx) != len(pngPx) {
				t.Fatalf("%s decodes to %d RGBA bytes, its PNG twin %s to %d: the canvases differ", name, len(webpPx), pngName, len(pngPx))
			}
			webpPixels[name] = sha256.Sum256(webpPx)
			if webpPixels[name] != sha256.Sum256(pngPx) {
				t.Errorf("%s is not pixel-identical to %s: a lossless twin must decode RGBA-equal to the PNG it replaces", name, pngName)
			}
		}
		// A cached twin was never compared with a fresh one above; the
		// map is the record that every twin was decoded this run, so a
		// future early exit cannot silently skip one and still pass.
		for _, name := range []string{"dashboard-928.webp", "dashboard-1856.webp", "dashboard.webp"} {
			if _, ok := webpPixels[name]; !ok {
				t.Fatalf("%s was not decoded: the WebP pixel proof did not run for every twin", name)
			}
		}
	}
	for _, name := range []string{"dashboard-928.webp", "dashboard-1856.webp", "dashboard.webp"} {
		b, err := os.ReadFile(filepath.Join(siteRoot(t), name))
		if err != nil {
			t.Fatalf("reading site/public/%s: %v", name, err)
		}
		if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" || string(b[12:16]) != "VP8L" || b[20] != 0x2f {
			t.Fatalf("site/public/%s is not a lossless WebP", name)
		}
		// The header alone passes a truncated or padded twin: a file cut
		// mid-chunk still opens with a complete VP8L header and still
		// beats its PNG on bytes, so the size checks below would pass a
		// screenshot no browser can decode, and trailing garbage sized
		// under the PNG would pass too. The RIFF size (file size minus
		// the 8-byte RIFF header) and the VP8L chunk size (plus its pad
		// byte when odd) must both consume the file exactly.
		if riff := int64(binary.LittleEndian.Uint32(b[4:8])) + 8; riff != int64(len(b)) {
			t.Fatalf("site/public/%s declares %d RIFF bytes, want its %d-byte file size: the file is truncated or padded", name, riff, len(b))
		}
		if chunkEnd := int64(20) + int64(binary.LittleEndian.Uint32(b[16:20])); chunkEnd != int64(len(b)) && chunkEnd+1 != int64(len(b)) {
			t.Fatalf("site/public/%s declares a VP8L chunk ending at byte %d, want its %d-byte file size: the file is truncated or padded", name, chunkEnd, len(b))
		}
		// VP8L packs width-1 and height-1 in 14 bits each at bytes 21-24.
		// The comment above promises each twin sits at its PNG's canvas
		// size; without this read a twin regenerated at half size passes
		// on header bytes alone, smaller than its PNG, while the browser
		// scales a blurry image into the column the srcset chose it for.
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
	pic := ""
	for _, cand := range sitePictureRe.FindAllString(indexHTML, -1) {
		if strings.Contains(cand, "dashboard-928.webp") {
			pic = cand
			break
		}
	}
	if pic == "" {
		t.Fatal("the screenshot has no picture element, so WebP-capable browsers download the PNG")
	}
	// The source carries its own sizes, identical to the img's. Omitting it
	// is not inheritance in Chromium/Firefox, which default a source with no
	// sizes to 100vw, so a 1440px DPR-1 viewport downloads the 1856w WebP
	// (67694 bytes) for a 928px slot instead of the 928w one (27350 bytes).
	// Safari inherits the img's sizes and the HTML spec now does too, but
	// the explicit attribute is the only spelling every engine reads alike.
	// The img check above already holds the img's sizes; this holds the
	// source's, so dropping either is a failure rather than a silent demotion.
	wantSource := `<source type="image/webp" srcset="dashboard-928.webp 928w, dashboard-1856.webp 1856w, dashboard.webp 2574w" sizes="(max-width: 960px) calc(100vw - 32px), 928px">`
	if !strings.Contains(pic, wantSource) {
		t.Errorf("the WebP source does not declare %s: %s", wantSource, pic[:min(len(pic), 200)])
	}
	// The AVIF source sits ahead of the WebP one: smaller than the
	// lossless WebP at every width (18,578 vs 27,350 bytes at 928w,
	// 45,386 vs 67,694 at 1856w, 53,791 vs 62,260 at 2574w) at a measured
	// PSNR of about 48 dB against its PNG, so an AVIF-capable browser
	// downloads the AVIF and the rest keep the lossless WebP. Each AVIF
	// is a complete avif-brand file smaller than its WebP twin at the
	// same canvas, proved against the PNG by the same decode path the
	// WebP twins use.
	wantAvif := `<source type="image/avif" srcset="dashboard-928.avif 928w, dashboard-1856.avif 1856w, dashboard.avif 2574w" sizes="(max-width: 960px) calc(100vw - 32px), 928px">`
	if !strings.Contains(pic, wantAvif) {
		t.Errorf("the AVIF source does not declare %s: %s", wantAvif, pic[:min(len(pic), 200)])
	}
	for _, name := range []string{"dashboard-928.avif", "dashboard-1856.avif", "dashboard.avif"} {
		b, err := os.ReadFile(filepath.Join(siteRoot(t), name))
		if err != nil {
			t.Fatalf("reading site/public/%s: %v", name, err)
		}
		if len(b) < 12 || string(b[4:8]) != "ftyp" || string(b[8:12]) != "avif" {
			t.Fatalf("site/public/%s is not an AVIF file", name)
		}
		webpName := strings.TrimSuffix(name, ".avif") + ".webp"
		wb, err := os.ReadFile(filepath.Join(siteRoot(t), webpName))
		if err != nil {
			t.Fatalf("reading site/public/%s: %v", webpName, err)
		}
		if int64(len(b)) >= int64(len(wb)) {
			t.Errorf("%s is %d bytes, no smaller than the %d-byte %s it replaces for AVIF-capable browsers", name, len(b), len(wb), webpName)
		}
		// The AVIF is lossy where the WebP twin is lossless, so bytes
		// alone would pass a blurry re-encode: ffmpeg decodes it and
		// the RGBA mean absolute difference against its PNG stays under
		// the same sample ceiling the resized variants are held to,
		// rather than the exact equality a lossless twin owes. A local
		// run without ffmpeg reaches here only after logging that the
		// WebP proof decides nothing; this arm must say the same of
		// itself, or an undecoded AVIF passes as proved.
		if ffmpegErr != nil {
			t.Logf("ffmpeg not on PATH: the AVIF pixel proof for %s did not run and decides nothing: %v", name, ffmpegErr)
		}
		if ffmpegErr == nil {
			cmd := exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(siteRoot(t), name), "-f", "rawvideo", "-pix_fmt", "rgba", "-")
			var out, errb bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errb
			if err := cmd.Run(); err != nil {
				t.Fatalf("decoding %s with ffmpeg: %v: %s", name, err, strings.TrimSpace(errb.String()))
			}
			avifPx := out.Bytes()
			pngName := strings.TrimSuffix(name, ".avif") + ".png"
			cmd = exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(siteRoot(t), pngName), "-f", "rawvideo", "-pix_fmt", "rgba", "-")
			out.Reset()
			cmd.Stdout, cmd.Stderr = &out, &errb
			if err := cmd.Run(); err != nil {
				t.Fatalf("decoding %s with ffmpeg: %v: %s", pngName, err, strings.TrimSpace(errb.String()))
			}
			pngPx := out.Bytes()
			if len(avifPx) == 0 || len(avifPx) != len(pngPx) {
				t.Fatalf("%s decodes to %d RGBA bytes, its PNG %s to %d: the canvases differ", name, len(avifPx), pngName, len(pngPx))
			}
			// Every channel is examined, not every 97th pixel:
			// a stride over pixels lets a blur or erased band between
			// sampled pixels pass while the sampled mean stays under
			// the ceiling (the full mean runs about 3x the stride-97
			// figure on the shipped twins), so the denominator is the
			// true channel count and the loop visits each channel.
			var sum float64
			for i := range avifPx {
				d := float64(avifPx[i]) - float64(pngPx[i])
				if d < 0 {
					d = -d
				}
				sum += d
			}
			if mean := sum / float64(len(avifPx)); mean > 4 {
				t.Errorf("%s differs from %s by %.1f per sampled channel on average, want at most 4: it is not the dashboard at a readable quality", name, pngName, mean)
			}
		}
	}
	// A cancelled source is not a skipped case: an earlier <source> that
	// a browser accepts (a duplicate WebP arm, or a stray PNG arm) wins
	// over the checked one, so the pinned source can be present yet
	// never serve the smaller file the whole gate exists for. Nothing
	// may precede the AVIF source, the first one, in the picture.
	if i := strings.Index(pic, "<source"); i >= 0 && !strings.HasPrefix(pic[i:], wantAvif) {
		t.Errorf("the AVIF source is not the picture's first source, so an earlier source wins and browsers never download the AVIF: %s", pic[:min(len(pic), 200)])
	}
	if i := strings.Index(pic, wantAvif); i < 0 || !strings.Contains(pic[i:], wantSource) || strings.Index(pic, wantAvif) > strings.Index(pic, wantSource) {
		t.Error("the WebP source does not follow the AVIF source, so AVIF-capable browsers never reach the smaller file")
	}
}

// The logos draw the gauntlet as two rows of faceted blades, and the lower
// row is the upper row mirrored about the canvas centre (y -> H-y, fills
// carried across). Spelling both rows out shipped that mirror twice:
// 2,975 raw bytes (871 gzipped) for each logo against 2,257 (785 gzipped)
// once the lower row is one <use> of the upper group under
// translate(0 H) scale(1 -1), and 2,790 (762) against 2,072 (676) for the
// mark. The rendered picture is unchanged: both rows are drawn, the second
// from the first, verified pixel-identical against the spelled-out rows.
// This holds the one fact the saving depends on: each mark declares its
// lower row zero times over, with the mirrored use present exactly once.
// Re-spelling the lower row passes every other site check and silently
// costs every first paint the duplicated bytes again, so the duplication
// is the failure here, not a style preference.
//
// The same duplication ran across a row: four identical blades (three for
// the icon), each spelled out as three facets (two for the icon) at a
// +24px (+44px) offset, which gzip only partly absorbs — each logo drops
// from 2,257 to 1,640 bytes (785 to 691 gzipped) and the mark from 2,072
// to 1,455 (676 to 584) once one blade is drawn and the rest are <use>d
// from it, verified pixel-identical against the spelled-out rows. This
// holds that too: one #blade group, no polygon spelled twice at a blade
// offset, and the blade uses cover the row's blades past the first.
//
// The structural counts above pass a mark whose <use> never renders: a
// mistyped href, a duplicate id, or a <use> moved outside the canvas
// still declares one #row, one #blade and every offset once, while a
// browser draws half the mark. The render proof below closes it: the
// asset is rasterised through ffmpeg (the decoder this file already
// requires on a gating runner) and the blade ink is counted in the
// mirrored halves, which must be equal under scale(1 -1) and non-empty
// in each — a <use> that renders nothing leaves the lower half empty
// and fails here rather than passing as proved. A run without ffmpeg
// logs that the proof decides nothing, and a gating runner (CI, or
// GAUNTLET_REQUIRE_FFMPEG) fails without it, the same rule the WebP
// twin proof above holds.
func TestSiteMarksDrawMirroredRowOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		file   string
		h      int
		step   int
		blades int
	}{
		{"logo-light", "logo-light.svg", 128, 24, 4},
		{"logo-dark", "logo-dark.svg", 128, 24, 4},
		{"mark", "mark.svg", 128, 24, 4},
		{"icon", "icon.svg", 256, 44, 3},
	} {
		// Read the shipped original in assets/, not readSiteFile's memoized
		// site copy: the asset-sync test holds the two copies byte-equal,
		// so gating the original gates both, and a regression planted in
		// either copy fails here or there rather than passing on a cache.
		b, err := os.ReadFile(filepath.Join(moduleRoot(t), "assets", tc.file))
		if err != nil {
			t.Fatalf("reading assets/%s: %v", tc.file, err)
		}
		svg := string(b)
		if n := strings.Count(svg, "<polygon"); n == 0 {
			t.Errorf("%s declares no polygons, so the mirrored-row check did not run", tc.name)
		}
		upper := 0
		for _, m := range sitePolygonRe.FindAllStringSubmatch(svg, -1) {
			if sitePointsBelowCentre(m[1], tc.h) {
				t.Errorf("%s re-spells a mirrored facet %q below the centre line; draw the lower row once with the mirrored <use>", tc.name, m[1])
				continue
			}
			upper++
		}
		if upper == 0 {
			t.Fatalf("%s has no upper-row facets to mirror; the check cannot pass vacuously", tc.name)
		}
		wantUse := `<use href="#row" transform="translate(0 ` + strconv.Itoa(tc.h) + `) scale(1 -1)"/>`
		if n := strings.Count(svg, wantUse); n != 1 {
			t.Errorf("%s carries %d mirrored-row uses, want exactly one %q", tc.name, n, wantUse)
		}
		if !strings.Contains(svg, `<g id="row">`) {
			t.Errorf("%s declares no #row group for the mirrored use to reference", tc.name)
		}
		if n := strings.Count(svg, `<g id="blade">`); n != 1 {
			t.Errorf("%s declares %d #blade groups, want exactly one to <use> for the row's other blades", tc.name, n)
		}
		for i := 1; i < tc.blades; i++ {
			want := `<use href="#blade" x="` + strconv.Itoa(tc.step*i) + `"/>`
			if n := strings.Count(svg, want); n != 1 {
				t.Errorf("%s carries %d blade uses at x=%d, want exactly one %q", tc.name, n, tc.step*i, want)
			}
		}
		// A facet spelled again past the first blade is the duplication
		// this guards, at the offsets the uses now cover.
		seen := map[string]bool{}
		for _, m := range sitePolygonRe.FindAllStringSubmatch(svg, -1) {
			pts := sitePolygonPoints(m[1], tc.step, tc.h)
			if pts == "" {
				continue
			}
			if seen[pts] {
				t.Errorf("%s spells facet %q again at a blade offset; draw the blade once and <use> it", tc.name, m[1])
			}
			seen[pts] = true
		}
	}
	siteMarkRendersOnce(t)
}

// siteMarkRendersOnce rasterises each mark through ffmpeg and counts
// blade ink in the mirrored halves: under translate(0 H) scale(1 -1)
// the lower row is the upper row reflected, so the opaque counts in
// the leftmost quarter (blades only: no beam, text or gradient reaches
// it at the rasterised size) must be equal and non-empty. A <use> that
// renders nothing — a mistyped href the structural counts still pass —
// leaves the lower half at zero and fails here.
func siteMarkRendersOnce(t *testing.T) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		if os.Getenv("GAUNTLET_REQUIRE_FFMPEG") != "" || os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv("CI") == "true" {
			t.Fatalf("ffmpeg not on PATH, but this run requires the mark render proof: %v", err)
		}
		t.Logf("ffmpeg not on PATH: the mark render proof did not run and decides nothing: %v", err)
		return
	}
	for _, tc := range []struct {
		name string
		file string
	}{
		{"logo-light", "logo-light.svg"},
		{"logo-dark", "logo-dark.svg"},
		{"mark", "mark.svg"},
		{"icon", "icon.svg"},
	} {
		probe := exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(moduleRoot(t), "assets", tc.file), "-frames:v", "1", "-f", "null", "-")
		var perrb bytes.Buffer
		probe.Stderr = &perrb
		if err := probe.Run(); err != nil {
			t.Fatalf("rasterising assets/%s with ffmpeg: %v: %s", tc.file, err, strings.TrimSpace(perrb.String()))
		}
		// Dimensions come from the raster itself via ffprobe when present;
		// ffmpeg's svg input defaults to 100x100 for a cropped viewBox, so
		// read them from the decoded frame the same way the twin proof does:
		// decode to rawvideo and size from the stream.
		dims := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "csv=p=0", filepath.Join(moduleRoot(t), "assets", tc.file))
		dout, derr := dims.CombinedOutput()
		if derr != nil {
			t.Fatalf("probing assets/%s dimensions: %v: %s", tc.file, derr, strings.TrimSpace(string(dout)))
		}
		parts := strings.Split(strings.TrimSpace(string(dout)), ",")
		if len(parts) != 2 {
			t.Fatalf("assets/%s probed dimensions %q, want width,height", tc.file, strings.TrimSpace(string(dout)))
		}
		w, werr := strconv.Atoi(strings.TrimSpace(parts[0]))
		h, herr := strconv.Atoi(strings.TrimSpace(parts[1]))
		if werr != nil || herr != nil || w <= 0 || h <= 0 {
			t.Fatalf("assets/%s probed dimensions %q unusable", tc.file, strings.TrimSpace(string(dout)))
		}
		cmd := exec.Command(ffmpeg, "-v", "error", "-i", filepath.Join(moduleRoot(t), "assets", tc.file), "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgba", "-")
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			t.Fatalf("decoding assets/%s with ffmpeg: %v: %s", tc.file, err, strings.TrimSpace(errb.String()))
		}
		px := out.Bytes()
		if len(px) != w*h*4 {
			t.Fatalf("assets/%s rasterised to %d RGBA bytes, want %d for its %dx%d canvas", tc.file, len(px), w*h*4, w, h)
		}
		x1 := w / 4
		if x1 == 0 {
			t.Fatalf("assets/%s canvas %dpx wide leaves no blade column to count", tc.file, w)
		}
		var top, bottom int
		for y := 0; y < h; y++ {
			row := y * w * 4
			for x := 0; x < x1; x++ {
				if px[row+x*4+3] <= 10 {
					continue
				}
				if y < h/2 {
					top++
				} else {
					bottom++
				}
			}
		}
		if top == 0 || bottom == 0 {
			t.Errorf("%s rasterises %d blade pixels in its upper half and %d in its mirrored lower half, want ink in both: the mirrored <use> renders nothing", tc.name, top, bottom)
		} else if top != bottom {
			t.Errorf("%s rasterises %d blade pixels in its upper half against %d in its mirrored lower half, want equal under scale(1 -1): the <use> does not mirror the row", tc.name, top, bottom)
		}
	}
}

// sitePolygonPoints reports a facet with its blade offset removed: the
// points translated back by one blade step, so a facet re-spelled for the
// second blade reads as the first blade's facet and the duplicate shows.
// A facet whose points do not translate by an exact step is not a copy
// of one at an offset, and reads "".
func sitePolygonPoints(points string, step int, h int) string {
	fields := strings.Fields(points)
	if len(fields) == 0 {
		return ""
	}
	var out []string
	allAbove := true
	for _, p := range fields {
		xy := strings.Split(p, ",")
		if len(xy) != 2 {
			return ""
		}
		x, err1 := strconv.Atoi(xy[0])
		y, err2 := strconv.Atoi(xy[1])
		if err1 != nil || err2 != nil {
			return ""
		}
		if y > h/2 {
			allAbove = false
		}
		out = append(out, strconv.Itoa(x%step)+","+strconv.Itoa(y))
	}
	if !allAbove {
		return ""
	}
	return strings.Join(out, " ")
}

// The first paint the site asks a browser for is the document, the
// scheme's wordmark and the favicon mark, all same-origin: at the last
// measurement 2,637 + 627 + 514 = 3,778 gzipped bytes, inside one initial
// congestion window, with the dashboard screenshot lazy and low priority
// behind it. Nothing else on the page may join that set unmeasured, so
// this budgets the three together with headroom for the copy and the
// tokens the page legitimately gains, and fails when the critical path
// grows past it rather than when a visitor's throttled phone notices.
// An empty member gzips to about twenty bytes and passes that budget
// while the first paint has lost its document or its wordmark, so each
// member must also be non-empty: a budget over a missing case decides
// nothing.
func TestSiteCriticalPathStaysInOneCongestionWindow(t *testing.T) {
	gzipped := func(name string) int {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(siteRoot(t), name))
		if err != nil {
			t.Fatalf("reading site/public/%s: %v", name, err)
		}
		if len(b) == 0 {
			t.Fatalf("site/public/%s is empty, so the critical-path budget timed no work for it", name)
		}
		var buf bytes.Buffer
		w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			t.Fatalf("gzipping %s: %v", name, err)
		}
		if _, err := w.Write(b); err != nil {
			t.Fatalf("gzipping %s: %v", name, err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("gzipping %s: %v", name, err)
		}
		return buf.Len()
	}
	html := gzipped("index.html")
	logo := gzipped("logo-light.svg")
	mark := gzipped("mark.svg")
	const budget = 4096
	if total := html + logo + mark; total > budget {
		t.Errorf("the critical path is %d gzipped bytes (index.html %d, logo-light.svg %d, mark.svg %d), over the %d-byte budget; the first paint should fit the initial congestion window",
			total, html, logo, mark, budget)
	}
}

// sitePolygonRe captures one facet's points attribute.
var sitePolygonRe = regexp.MustCompile(`<polygon points="([^"]+)"`)

// sitePointsBelowCentre reports whether every point of a facet lies below
// the canvas centre line, which is how a re-spelled mirrored facet reads:
// its points sit across the line from the upper row, so every y is past
// H/2. A facet straddling the line is neither row and does not count.
func sitePointsBelowCentre(points string, h int) bool {
	fields := strings.Fields(points)
	if len(fields) == 0 {
		return false
	}
	for _, p := range fields {
		parts := strings.Split(p, ",")
		if len(parts) != 2 {
			return false
		}
		y, err := strconv.Atoi(parts[1])
		if err != nil {
			return false
		}
		if y <= h/2 {
			return false
		}
	}
	return true
}
