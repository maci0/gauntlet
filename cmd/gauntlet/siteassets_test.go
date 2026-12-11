// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// shotImgRe is the dashboard screenshot's <img> tag, compiled once for the
// size check below rather than per test invocation.
var shotImgRe = regexp.MustCompile(`<img[^>]*class="shot"[^>]*>`)

// The published copy of an asset is the one a visitor downloads, and the site
// deploys site/public alone: the README reads assets/, the browser does not.
// Regenerating assets/dashboard.png with ./scripts/shots.sh rewrites both
// copies, but a copy made any other way (a hand-copied file, a partial deploy)
// can still leave the site serving the previous picture. This compares the
// two byte for byte, which is the difference a re-encoded or half-copied
// file would show. The resized screenshot variants are derived at that
// regeneration, so they are checked against their source's size below
// rather than against a copy: the invariant is that a visitor at the
// column's width never downloads the 2574px original.
func TestSiteServesCopiesOfTheShippedAssets(t *testing.T) {
	dir := siteRoot(t)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	assets := filepath.Join(moduleRoot(t), "assets")
	checked := 0
	for _, ent := range entries {
		name := ent.Name()
		// The page and its header file are written here rather than copied.
		// The resized screenshot variants are derived from dashboard.png by
		// scripts/shots.sh (see TestSiteScreenshotIsSizedForItsColumn) in every
		// format, so they have no assets/ copy to compare against. The
		// full-width AVIF is site-only too: the README offers WebP ahead of
		// PNG there, and the AVIF smaller at every width is derived at the
		// same regeneration rather than shipped under assets/.
		if ent.IsDir() || name == "_headers" || name == "index.html" || name == "dashboard.avif" || strings.HasPrefix(name, "dashboard-") {
			continue
		}
		deployed, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("reading site/public/%s: %v", name, err)
		}
		shipped, err := os.ReadFile(filepath.Join(assets, name))
		if err != nil {
			t.Errorf("site/public/%s has no assets/%s to be a copy of, so the deploy publishes a file nothing in the tree updates", name, name)
			continue
		}
		if !bytes.Equal(deployed, shipped) {
			t.Errorf("site/public/%s differs from assets/%s: the site deploys site/public alone, so a visitor downloads the stale copy", name, name)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("site/public ships no asset to compare against assets/; the walk is broken, not the site")
	}
}

// The screenshot's width and height are typed into the page so the browser
// reserves the right box before the picture loads, and nothing read them back
// against the PNG. A dashboard regenerated at another size then reflows the page
// on every visit, which is the layout shift those attributes exist to prevent,
// and the page looks right to whoever added the picture. The PNG's own IHDR is
// the authority here, not a second copy of the number.
func TestSiteScreenshotDeclaresItsRealSize(t *testing.T) {
	// Only the IHDR header is read: the eight-byte signature, then the chunk's
	// length and type, then the two dimensions. The rest of the screenshot is
	// never inspected here, so reading it whole only costs the bytes.
	f, err := os.Open(filepath.Join(siteRoot(t), "dashboard.png"))
	if err != nil {
		t.Fatalf("reading the dashboard screenshot: %v", err)
	}
	png := make([]byte, 24)
	_, herr := io.ReadFull(f, png)
	f.Close()
	if herr != nil {
		t.Fatalf("reading the dashboard screenshot: %v", herr)
	}
	if !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) || string(png[12:16]) != "IHDR" {
		t.Fatal("site/public/dashboard.png is not a PNG with an IHDR chunk")
	}
	width := binary.BigEndian.Uint32(png[16:20])
	height := binary.BigEndian.Uint32(png[20:24])
	shot := shotImgRe.FindString(readSiteFile(t, "index.html"))
	if shot == "" {
		t.Fatal("the dashboard screenshot is gone from the page")
	}
	want := `width="` + strconv.FormatUint(uint64(width), 10) + `" height="` + strconv.FormatUint(uint64(height), 10) + `"`
	if !strings.Contains(shot, want) {
		t.Errorf("the page reserves %s, but site/public/dashboard.png is %dx%d, so the page reflows when the screenshot loads",
			want, width, height)
	}
}

// A _headers block names one path and gives it a Cache-Control, and the file
// says in its own comment that every path is named explicitly rather than
// matched by extension. That leaves an asset added to site/public with no
// freshness directive at all, which the browser answers from its own guess at
// Last-Modified: a deploy then reaches some visitors and not others until their
// cache expires. Every file the deploy publishes has to have a block.
func TestSiteHeadersGiveEveryPublishedAssetACachePolicy(t *testing.T) {
	lines := strings.Split(readSiteFile(t, "_headers"), "\n")
	blocks := map[string]int{}
	for i, line := range lines {
		// The `/*` block carries the security headers and applies to every path,
		// which is a different claim from naming one asset.
		if strings.HasPrefix(line, "/") && line != "/*" {
			blocks[line] = i
		}
	}
	entries, err := os.ReadDir(siteRoot(t))
	if err != nil {
		t.Fatalf("reading site/public: %v", err)
	}
	checked := 0
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || name == "_headers" {
			continue
		}
		at, ok := blocks["/"+name]
		if !ok {
			t.Errorf("site/public/_headers names no block for /%s, so the deploy serves it with no Cache-Control", name)
			continue
		}
		policy := ""
		for _, line := range lines[at+1:] {
			if strings.TrimSpace(line) == "" {
				break
			}
			if strings.Contains(line, "Cache-Control:") {
				policy = line
				break
			}
		}
		if policy == "" {
			t.Errorf("site/public/_headers names /%s but gives it no Cache-Control", name)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("site/public ships no published asset for _headers to cover; the walk is broken, not the site")
	}
	// Visitors request `/`, not `/index.html`, and header rules match the
	// request path: a block naming only the file never fires for the
	// entry document, which then serves with the platform default
	// instead of the revalidation policy above. Both spellings need the
	// same Cache-Control, so dropping either is a failure here rather
	// than a deploy that quietly caches the page on a guess.
	for _, path := range []string{"/", "/index.html"} {
		at, ok := blocks[path]
		if !ok {
			t.Errorf("site/public/_headers names no block for %s, so the entry document serves there with no Cache-Control", path)
			continue
		}
		policy := ""
		for _, line := range lines[at+1:] {
			if strings.TrimSpace(line) == "" {
				break
			}
			if strings.Contains(line, "Cache-Control:") {
				policy = line
				break
			}
		}
		if !strings.Contains(policy, "max-age=0") || !strings.Contains(policy, "must-revalidate") {
			t.Errorf("site/public/_headers gives %s %q, want the revalidation policy the deploy relies on", path, policy)
		}
	}
}
