// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

// The files are those of the win2kcss 0.11.0 release, so a fix belongs there and
// comes back with an update, not as an edit here.
func TestWin2kcssIsTheReleasedCopy(t *testing.T) {
	for name, want := range map[string]string{
		"tokens.css": "e0593cf856c974a3a0740c0671cf62a06ac259b78d02f3f99c96c89c0ea6f2ef",
		"core.css":   "2b2b8fc60fb4b7e38865cce763dd1ae2f8f176f72d0af946f17a68c1e83db3ac",
		"LICENSE":    "39765e2557b118709e41a957a54c496396a696dea12ab0a93994523c9ee9b62c",
	} {
		b, err := webAssets.ReadFile("webassets/win2kcss/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != want {
			t.Errorf("webassets/win2kcss/%s is not the file of the 0.11.0 release", name)
		}
	}
}

// A page in the default theme pays for theme.js alone.
func TestWebPageAsksForNoThemeSheet(t *testing.T) {
	html := string(webFiles()["index.html"].identity)
	if strings.Contains(html, "win2k.css") || strings.Contains(string(webFiles()["app.css"].identity), "win2k") {
		t.Error("the default page loads the Windows 2000 sheet")
	}
	// Before the body, and neither deferred nor async: it runs before the first paint.
	script := strings.Index(html, `<script src="theme.js"></script>`)
	if script < 0 || script > strings.Index(html, "<body") {
		t.Error("theme.js does not block the first paint, so a page in another theme shows the default one first")
	}
}

// win2k.css draws text in win2kcss's system colors, in its accessible variant.
// These are the pairs it uses.
func TestWin2kThemeTextContrast(t *testing.T) {
	tokens := string(webFiles()["win2kcss/tokens.css"].identity)
	base, _, _ := strings.Cut(tokens, "@media")
	_, accessible, found := strings.Cut(tokens, ":where(.win2k-accessible) {")
	if !found {
		t.Fatal("tokens.css has no accessible variant")
	}
	accessible, _, _ = strings.Cut(accessible, "}")
	color := map[string]string{}
	for _, m := range regexp.MustCompile(`--sys-([\w-]+):\s*(#[0-9a-f]{6});`).FindAllStringSubmatch(base+accessible, -1) {
		color[m[1]] = m[2]
	}
	for _, pair := range [][2]string{
		{"text", "face"}, {"window-text", "window"}, {"gray-text", "face"},
		{"dk-shadow", "face"}, {"dk-shadow", "window"}, {"dk-shadow", "info"},
		{"error", "face"}, {"error", "window"}, {"error", "info"}, {"sel", "window"},
		{"sel-text", "sel"}, {"sel-text", "error"}, {"face", "sel"}, {"face", "error"},
		{"title-text", "title"}, {"title-text", "title-grad"},
	} {
		ink, ground := color[pair[0]], color[pair[1]]
		if ink == "" || ground == "" {
			t.Errorf("tokens.css declares no --sys-%s or --sys-%s", pair[0], pair[1])
		} else if got := siteContrast(ink, ground); got < 4.5 {
			t.Errorf("--sys-%s on --sys-%s is %.2f:1, under 4.5:1 (SC 1.4.3)", pair[0], pair[1], got)
		}
	}
}
