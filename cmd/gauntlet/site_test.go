// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The project site is a real user-facing page, and the only one here that
// renders in a browser rather than a terminal, so WCAG 2.2 AA applies to it
// directly. Nothing in the build reads site/public: a color edited to taste
// there ships unreviewed, and the two custom properties this file checks were
// both under their floor the first time it ran (--muted 4.27:1 and --accent
// 4.46:1 on the light background, against a 4.5:1 text floor). The tokens are
// therefore pinned here, and the page's markup invariants alongside them.

// siteRoot is site/public, found by walking up from this package so the test
// does not depend on the working directory the suite happens to run in.
func siteRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("resolving the repository root: %v", err)
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "site", "public", "index.html")); err == nil {
			return filepath.Join(dir, "site", "public")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("site/public/index.html not found above this package")
	return ""
}

func readSiteFile(t *testing.T, name string) string {
	t.Helper()
	siteFilesMu.Lock()
	defer siteFilesMu.Unlock()
	if s, ok := siteFiles[name]; ok {
		return s
	}
	b, err := os.ReadFile(filepath.Join(siteRoot(t), name))
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	siteFiles[name] = string(b)
	return string(b)
}

// Compare tags independently of attribute wrapping and self-closing whitespace.
func siteMarkup(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer(" />", "/>", " >", ">").Replace(s)
}

// siteToken matches one custom property's declaration. The page declares every
// property in the light :root block and overrides it in the dark one, so a
// property seen twice is a light value followed by a dark value.
var siteToken = regexp.MustCompile(`--([a-z-]+):\s*(#[0-9a-f]{6})`)

// siteTheme is every custom property the page declares, keyed by name, with
// the light value first and the dark-scheme value second. A property the dark
// block does not override has an empty second value, which the checks below
// read as "not declared for that scheme" rather than as a passing one.
func siteTheme(t *testing.T) map[string][2]string {
	t.Helper()
	theme := map[string][2]string{}
	for _, m := range siteToken.FindAllStringSubmatch(readSiteFile(t, "index.html"), -1) {
		if prev, seen := theme[m[1]]; seen {
			theme[m[1]] = [2]string{prev[0], m[2]}
			continue
		}
		theme[m[1]] = [2]string{m[2], ""}
	}
	return theme
}

// siteStyle is the page's inline style sheet, the only place it has one.
func siteStyle(t *testing.T) string {
	t.Helper()
	html := readSiteFile(t, "index.html")
	start, end := strings.Index(html, "<style>"), strings.Index(html, "</style>")
	if start < 0 || end < start {
		t.Fatal("the page has no inline style sheet to check")
	}
	return html[start:end]
}

// The site and the terminal are one product with one hue. The mark
// (assets/mark.svg) draws its arrow in a teal and its chevrons in a slate, the
// dashboard's wordmark is that teal as cMark in internal/ui/theme.go, and the
// page's --accent is the same ink pulled one step per surface until it clears
// the text floor. Nothing generated the page's palette from the mark: it was
// three different teals, and nothing in the build compared them. This holds the
// three together, so a page that stops looking like this product, or a mark
// recolored without the page following, fails rather than drifting.
const (
	markInk    = "#0e96a8"
	uiMarkLine = `cMark = adaptive("#0b7988", "#0e96a8")`
)

// siteValue is a hex color's value, the brightest channel at 0..1. Two colors
// of one hue pulled apart are separated by this and nothing else.
func siteValue(hexv string) float64 {
	r, g, b := siteRGB(hexv)
	return math.Max(r, math.Max(g, b))
}

// TestSiteAccentIsTheMarkInk pins the page's accent to the mark, per scheme.
// Both are the same hue pulled until the token clears the floor on the surface
// it is read on, so the comparison is on hue rather than on the exact hex: a
// pulled token is the mark, and a token pulled until it is a different color
// is a second palette.
func TestSiteAccentIsTheMarkInk(t *testing.T) {
	theme := siteTheme(t)
	pair, ok := theme["accent"]
	if !ok {
		t.Fatal("--accent is not declared on the page")
	}
	for i, scheme := range []string{"light", "dark"} {
		accent := pair[i]
		hue := siteHue(accent)
		if d := hueDistance(hue, siteHue(markInk)); d > 1.0 {
			t.Errorf("--accent %s-scheme %s is hue %.1f, want the mark's hue %.1f (the page has a second palette)",
				scheme, accent, hue, siteHue(markInk))
		}
	}
	// Each scheme pulls the ink the one way that surface needs: the light
	// accent darker, the dark one lighter. A pair that pulls the same way, or
	// not at all, is a mechanical inversion of a light token rather than a
	// variant drawn for the surface it is on, and the two schemes read as one
	// color swapped rather than as the same hue tuned twice.
	light, dark := siteValue(pair[0]), siteValue(pair[1])
	if !(light < dark) {
		t.Errorf("--accent is %s / %s: the light scheme has to be the ink pulled darker than the dark scheme's, since a dark surface needs more of it",
			pair[0], pair[1])
	}
	// The dark accent sits within a step of the mark as drawn. The mark ink
	// itself clears 5:1 on the page but 4.42:1 on the panel, and the panel is
	// where the code block is, so the page's dark accent is one step up from
	// the logo rather than a color of its own.
	if d := math.Abs(dark - siteValue(markInk)); !(d <= 0.12) {
		t.Errorf("the dark --accent %s is %.2f in value, more than a step from the mark ink %s at %.2f: the page has left the mark behind",
			pair[1], dark, markInk, siteValue(markInk))
	}
}

// TestSiteHueWrapsNegativeRed pins the red-max branch for g < b: math.Mod is
// truncated, so #ff00ff read -60 without the fold, and a hue comparison
// against the mark's ~187 would then pass or fail for the wrong reason.
// TestWebAccentIsTheSiteAccent pins the browser surface's tokens to the
// site's, per scheme: app.css copies the site palette by hand, and the copy
// drifted (dark accent #2fb3c4 against the site's #0f9bad, same hue two steps
// lighter) with nothing comparing them. Documented in docs/DESIGN.md as one
// palette in CSS, so the two files are read together here.
func TestWebAccentIsTheSiteAccent(t *testing.T) {
	site := siteTheme(t)
	css := readRepoFile(t, filepath.Join(moduleRoot(t), "cmd", "gauntlet", "webassets", "app.css"))
	webTheme := map[string][2]string{}
	for _, m := range siteToken.FindAllStringSubmatch(css, -1) {
		if prev, seen := webTheme[m[1]]; seen {
			webTheme[m[1]] = [2]string{prev[0], m[2]}
			continue
		}
		webTheme[m[1]] = [2]string{m[2], ""}
	}
	for _, name := range []string{"bg", "fg", "muted", "accent", "panel", "line"} {
		want, ok := site[name]
		if !ok {
			t.Fatalf("the site declares no --%s to pin the web surface to", name)
		}
		got, ok := webTheme[name]
		if !ok {
			t.Errorf("app.css declares no --%s, so the web surface has left the site palette", name)
			continue
		}
		if got != want {
			t.Errorf("app.css --%s is %v, want the site's %v: one palette in CSS, not two", name, got, want)
		}
	}
}

// TestShippedReviewCountsMatchBundled pins every shipped "N specialized /
// loops N review" claim to the bundled prompt count. The count drifted to 70
// while 71 reviews shipped, and the README grid test pins the table but not
// the prose numbers around it, so a new review silently falsified the header.
func TestShippedReviewCountsMatchBundled(t *testing.T) {
	prompts, err := filepath.Glob(filepath.Join(moduleRoot(t), "internal", "prompt", "prompts", "*-review.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := strconv.Itoa(len(prompts))
	claims := []struct{ path, needle string }{
		{filepath.Join(moduleRoot(t), "README.md"), " specialized review prompts"},
		{filepath.Join(moduleRoot(t), "README.md"), " review prompts over your repository"},
		{filepath.Join(moduleRoot(t), "docs", "DESIGN.md"), " specialized review prompts"},
		{filepath.Join(siteRoot(t), "index.html"), " specialized review prompts"},
		{filepath.Join(siteRoot(t), "index.html"), " review prompts over your repository"},
	}
	re := regexp.MustCompile(`(\d+)`)
	for _, c := range claims {
		text := readRepoFile(t, c.path)
		for line := range strings.SplitSeq(text, "\n") {
			if !strings.Contains(line, c.needle) {
				continue
			}
			m := re.FindString(line)
			if m != want {
				t.Errorf("%s: %q claims %s reviews, want %s (the bundled count)", c.path, strings.TrimSpace(line), m, want)
			}
		}
	}
}

func TestSiteHueWrapsNegativeRed(t *testing.T) {
	if got := siteHue("#ff00ff"); !(math.Abs(got-300) <= 1e-9) {
		t.Errorf("siteHue(#ff00ff) = %v, want 300", got)
	}
	if got := siteHue("#ff0080"); !(got >= 0 && got < 360) {
		t.Errorf("siteHue(#ff0080) = %v, want in [0, 360)", got)
	}
	// Hue is circular: #ff0001 (359.76°) and #ff0100 (0.24°) sit half a
	// degree apart across the 0/360 seam, so a plain absolute difference
	// (359.5) would fail a same-hue accent that merely crosses the seam.
	if d := hueDistance(siteHue("#ff0001"), siteHue("#ff0100")); d > 1.0 {
		t.Errorf("hueDistance across the 0/360 seam = %.3f, want at most 1.0", d)
	}
	// An achromatic color has no hue (-1): it must not read as near any hue.
	a := siteHue("#808080")
	if a != -1 {
		t.Errorf("siteHue(#808080) = %v, want -1 (no hue)", a)
	}
	if d := hueDistance(a, siteHue(markInk)); d <= 1.0 {
		t.Errorf("an achromatic accent read within %.3f degrees of the mark hue, want a miss", d)
	}
}

// hueDistance is the circular distance between two hues in degrees, at
// most 180. A negative hue (achromatic, -1) has no position on the circle,
// so its distance to any hue is a full half-turn plus one: always a miss
// against a one-degree tolerance. A non-finite hue misses the same way:
// NaN compares false against every bound, so letting it through would read
// as distance zero at each `d > tol` check that consumes this.
func hueDistance(a, b float64) float64 {
	if a < 0 || b < 0 || math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return 181
	}
	d := math.Mod(math.Abs(a-b), 360)
	if d > 180 {
		d = 360 - d
	}
	return d
}

// TestTheTerminalWordmarkIsTheMarkInk holds the dashboard wordmark to the
// same mark the page and the logo draw. cMark is the one token in the terminal
// palette that names a brand color rather than a Catppuccin tone, and a hand
// edit to it would leave the screens, the mark, and the site in three hues.
func TestTheTerminalWordmarkIsTheMarkInk(t *testing.T) {
	theme := readRepoFile(t, filepath.Join(moduleRoot(t), "internal", "ui", "theme.go"))
	if !strings.Contains(theme, uiMarkLine) {
		t.Errorf("internal/ui/theme.go no longer declares %s; the wordmark has drifted from assets/mark.svg", uiMarkLine)
	}
	mark := readRepoFile(t, filepath.Join(moduleRoot(t), "assets", "mark.svg"))
	if !strings.Contains(mark, markInk) {
		t.Errorf("assets/mark.svg no longer draws its arrow in %s, so the wordmark and the page follow a color nothing ships", markInk)
	}
}

// TestTheSiteCarriesTheMonospaceWordmark holds the page's type to the two
// faces the product ships: the proportional stack the README body is set in
// and the monospace the wordmark is drawn in (assets/logo-*.svg). Every
// accent, every command, and every panel title is the CLI's own vocabulary,
// so they are set in the CLI's own face. The check is that the page sets a
// mono stack at all, and that it is the one the logo names: a page whose body
// stack leads with the browser default instead is the interchangeable default.
func TestTheSiteCarriesTheMonospaceWordmark(t *testing.T) {
	block := siteStyle(t)
	if !strings.Contains(block, "--mono:") {
		t.Fatal("the page declares no --mono token, so nothing is set in the face the wordmark is drawn in")
	}
	logo := readRepoFile(t, filepath.Join(moduleRoot(t), "assets", "logo-light.svg"))
	if !strings.Contains(logo, "ui-monospace") {
		t.Fatal("assets/logo-light.svg no longer sets the wordmark in a monospace stack, so the page's --mono has no authority")
	}
	// The token is declared once and consumed by name. A second monospace
	// stack spelled out beside it is the drift this catches: two faces, one
	// from the logo and one invented.
	if n := strings.Count(block, "ui-monospace"); n != 1 {
		t.Errorf("the style sheet spells out a monospace stack %d times; declare it once as --mono and use the token", n)
	}
	// A page with a type scale has more than one size in it, and the body
	// carries one of them rather than the browser default.
	sizes := siteFontSizeRe.FindAllStringSubmatch(block, -1)
	if len(sizes) < 2 {
		t.Errorf("the page has %d rem type sizes; a scale needs at least the body and one step above it", len(sizes))
	}
}

// TestSiteKeepsALeftEdge holds the page to the one decision its layout makes:
// the running text hangs from a single left edge, under the wordmark, at a
// capped measure. A centered column of evenly padded sections is the shape
// every generated page has, and nothing in the build stops the page becoming
// one.
func TestSiteKeepsALeftEdge(t *testing.T) {
	block := strings.Join(strings.Fields(siteStyle(t)), " ")
	// The running text is capped at a measure rather than left at the column's
	// width, which at 960px is a line too long to read.
	if !strings.Contains(block, "--measure:") {
		t.Error("the page declares no --measure token, so its line length is whatever the column happens to be")
	}
	// Centered running text is the other half of the same default.
	if hit := siteCenteredTextRe.FindString(block); hit != "" {
		t.Errorf("running text is centered: %q", hit)
	}
	if strings.Contains(block, "margin: 0 auto") && !strings.Contains(block, ".col { max-width") {
		t.Error("the page centers blocks without a stated column")
	}
	// A wordmark 420px wide over body text at a 62ch measure reads as an
	// unbalanced banner, so the logo stays at the column's own width.
	// The landmarks are siblings: a header nested in main carries no banner
	// role and a footer nested in main no contentinfo role, so a screen
	// reader's landmark list would name main alone (SC 1.3.1). Each carries
	// the shared .col column rule so the three read as one page.
	html := readSiteFile(t, "index.html")
	if !strings.Contains(html, `<header class="col">`) {
		t.Error("the header is gone")
	}
	if !strings.Contains(html, `<main class="col" id="main" tabindex="-1">`) {
		t.Error("the main landmark is gone")
	}
	if !strings.Contains(html, `<footer class="col">`) {
		t.Error("the footer landmark is gone")
	}
	if strings.Contains(html, `<header class="col">`) && strings.Index(html, "</header>") > strings.Index(html, "<main") {
		t.Error("the header is nested in main, so it is no banner landmark")
	}
	if strings.Index(html, "</main>") > strings.Index(html, "<footer") {
		t.Error("the footer is nested in main, so it is no contentinfo landmark")
	}
}

// TestTheSiteDeclaresOneTypeAndOneRadius holds the two tokens the mono pin
// does not: the proportional stack is declared once as --sans and consumed by
// name like --mono, and every corner on the page reads one --radius token.
// A system-ui spelled inline beside a --mono token is a second, unmanaged
// face, and a radius picked per element (buttons rounder, panel rounder
// still) is the generated look at token level: nothing chose the corners,
// each box just took the framework's.
// The web wordmark is the one surface that drops the mark's teal and motif:
// app.css pins the palette to the site's, but .brand set no color, so the
// browser wordmark read in --fg while the terminal wordmark (cMark) and the
// site logo carry the mark hue, and the header held bare text where every
// other surface pairs the name with the blade-arrow mark. One hue per surface
// is pinned by TestWebAccentIsTheSiteAccent; this pins its use and motif.
// The live-run badge likewise: a round 50% dot was the one stock status
// glyph in a 2px-square instrument (the switch and every panel share
// --radius), so it reads var(--radius) now. Configure's section heads are
// set in the wordmark's monospace like the site's own, not in the sans
// display face the Run title keeps: one shared stock heading style across
// both views is the interchangeable default this surface already avoids
// on the site.
func TestWebBrandIsTheMarkInk(t *testing.T) {
	css := readRepoFile(t, filepath.Join(moduleRoot(t), "cmd", "gauntlet", "webassets", "app.css"))
	found := strings.Contains(css, ".brand {\n  display: flex;\n  align-items: center;\n  gap: 8px;\n  font: 700 1.1rem var(--mono);\n  letter-spacing: 0.01em;\n  color: var(--accent);\n}")
	if !found {
		t.Error("the web wordmark does not read --accent, so the browser surface drops the mark teal")
	}
	html := readRepoFile(t, filepath.Join(moduleRoot(t), "cmd", "gauntlet", "webassets", "index.html"))
	if !strings.Contains(html, `<img class="brand-mark" src="mark.svg"`) {
		t.Error("the web header carries no blade mark beside the wordmark, so removing the logo leaves the same bare text as any product")
	}
	if strings.Contains(css, "border-radius: 50%") {
		t.Error("the live-run badge is a round dot, the one stock glyph in the 2px-square instrument; it reads var(--radius)")
	}
	if !strings.Contains(css, ".run-badge {\n  display: inline-block;\n  width: 8px;\n  height: 8px;\n  border-radius: var(--radius);") {
		t.Error("the live-run badge does not read --radius, so its corner is a second corner decision")
	}
	if !strings.Contains(css, "h2 {\n  font: 700 1.15rem / 1.25 var(--mono);") {
		t.Error("Configure section heads are not set in the wordmark monospace, so the web surface shares the stock sans heading every generated page ships")
	}
	if !strings.Contains(css, ".run-title {\n  font: 700 1.35rem / 1.2 var(--sans);") {
		t.Error("the Run title no longer keeps the sans display face, so Configure's mono heads and the Run title no longer read as two views of one product")
	}
}

func TestTheSiteDeclaresOneTypeAndOneRadius(t *testing.T) {
	block := siteStyle(t)
	for _, token := range []string{"--sans:", "--radius:"} {
		if !strings.Contains(block, token) {
			t.Errorf("the page declares no %s token, so that choice is spelled per element instead of made once", token)
		}
	}
	// The sans stack leads with Avenir Next, the face the README body is set
	// in, rather than the system-ui default every generated page ships.
	if !siteSansStackRe.MatchString(block) {
		t.Error("the --sans stack does not lead with Avenir Next, so the body falls back to the system-ui default every generated page ships")
	}
	if n := strings.Count(block, "system-ui"); n != 1 {
		t.Errorf("the style sheet spells out a proportional stack %d times; declare it once as --sans and use the token", n)
	}
	for _, hit := range siteBorderRadiusRe.FindAllString(block, -1) {
		if !strings.Contains(hit, "var(--radius)") {
			t.Errorf("a corner does not read --radius: %q; one radius token, so the page has one corner decision", hit)
		}
	}
	// The token itself stays small: the terminal frames its panels with
	// square instrument corners, so the page's corner is that near-square
	// decision in CSS, not a rounded card look.
	m := siteRadiusRe.FindStringSubmatch(block)
	if m == nil {
		t.Fatal("--radius is not a pixel length to check")
	}
	if px, err := strconv.ParseUint(m[1], 10, 64); err != nil || px > 2 {
		t.Errorf("--radius is %spx; the page's corners stay at 2px, the near-square frame the terminal draws, not a rounded-card radius", m[1])
	}
}

// TestTheSiteHeadsAndCallsReadAsCommands holds the header end of the page
// off the two stock shapes it had drifted into: section heads in the
// uppercase, letter-spaced micro-label (the one heading idea every
// generated page ships) at a size no other surface uses, and the header
// links as a filled-and-outline button pair in the body sans under bare
// labels. The heads now read in the wordmark's monospace at the Configure
// heads' own size, the links as monospace commands, the same two decisions
// app.css makes; the labels name what each link is, so they read as this
// product's commands rather than the demo pair.
func TestTheSiteHeadsAndCallsReadAsCommands(t *testing.T) {
	block := siteStyle(t)
	if strings.Contains(block, "text-transform: uppercase") {
		t.Error("a section head is set in uppercase micro-labels, the stock heading every generated page ships")
	}
	if !strings.Contains(block, "h2 {\n      font-family: var(--mono);\n      font-size: 1.15rem;") {
		t.Error("the site section heads do not read at the Configure heads' mono size, so the two surfaces carry two head decisions")
	}
	if !strings.Contains(block, "font: 600 0.94rem var(--mono);") {
		t.Error("the header links are not set in the wordmark monospace, so they read as the stock body-sans button pair")
	}
	html := readSiteFile(t, "index.html")
	for _, label := range []string{">Download<", ">GitHub<"} {
		if strings.Contains(html, label) {
			t.Errorf("a header link reads bare %q, the filled-and-outline demo pair", label)
		}
	}
	for _, label := range []string{">Latest release</a", ">Source on GitHub</a"} {
		if !strings.Contains(html, label) {
			t.Errorf("the header links do not name their destinations: no %q", label)
		}
	}
}

// The site's deployment config is a line-oriented file Cloudflare reads and
// nothing in the build validates, so the two things that make it work are
// pinned here rather than discovered on a deploy. It is parsed by line, and a
// last line with no terminating newline is a truncated one to every reader
// that is not Cloudflare's parser, so the header that matters most, the
// transport one, is the one a truncated file drops silently. The pattern line
// is the other: a `_headers` file that never names a path applies to nothing,
// and the page it was written for then serves with none of these headers.
func TestSiteHeadersAreTerminatedAndScoped(t *testing.T) {
	raw := readSiteFile(t, "_headers")
	if !strings.HasSuffix(raw, "\n") {
		t.Error("site/public/_headers does not end with a newline; the last header is read as a truncated line and is dropped")
	}
	if !strings.Contains(raw, "\n/*\n") {
		t.Error("site/public/_headers names no path pattern, so the headers apply to no asset and the site serves with none of them")
	}
	for _, want := range []string{
		"Content-Security-Policy:",
		"Referrer-Policy:",
		"X-Content-Type-Options: nosniff",
		"X-Frame-Options: DENY",
		"Strict-Transport-Security:",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("site/public/_headers is missing %q", want)
		}
	}
}

// siteRGB is a hex color's channels at 0..1. siteToken only matches six-digit
// hex, so the parse cannot fail; a byte that would not parse reads as zero.
func siteRGB(hexv string) (float64, float64, float64) {
	h := strings.TrimPrefix(hexv, "#")
	v := func(i int) float64 {
		n, _ := strconv.ParseUint(h[i:i+2], 16, 8)
		return float64(n) / 255
	}
	return v(0), v(2), v(4)
}

// siteHue is a hex color's hue in degrees, 0..360. An achromatic color has no
// hue and reads as -1, so a token edited to gray is one no longer carrying
// the mark's hue and cannot pass a comparison by coincidence.
func siteHue(hexv string) float64 {
	r, g, b := siteRGB(hexv)
	maxc := math.Max(r, math.Max(g, b))
	minc := math.Min(r, math.Min(g, b))
	d := maxc - minc
	if d == 0 {
		return -1
	}
	switch maxc {
	case r:
		// math.Mod keeps the sign of its argument, so a red-max color
		// with g < b (magenta family, for example #ff00ff) would read hue -60
		// rather than 300. Fold the negative residue back into 0..360.
		h := math.Mod(60*math.Mod((g-b)/d, 6), 360)
		if h < 0 {
			h += 360
		}
		return h
	case g:
		return 60 * ((b-r)/d + 2)
	default:
		return 60 * ((r-g)/d + 4)
	}
}

// channel is one sRGB channel at 0..1, linearized the way WCAG 2.x defines it.
func channel(v float64) float64 {
	if v <= 0.03928 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

// relativeLuminance is the WCAG 2.x relative luminance of an sRGB hex color.
// siteToken only matches six-digit hex, so the parse cannot fail; a byte that
// would not parse reads as zero rather than stopping the run.
func relativeLuminance(hex string) float64 {
	h := strings.TrimPrefix(hex, "#")
	v := func(i int) float64 {
		n, _ := strconv.ParseUint(h[i:i+2], 16, 8)
		return channel(float64(n) / 255)
	}
	return 0.2126*v(0) + 0.7152*v(2) + 0.0722*v(4)
}

// siteContrast is the WCAG contrast ratio between two hex colors.
func siteContrast(a, b string) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	ratio := (la + 0.05) / (lb + 0.05)
	// A non-finite luminance (none a parsed byte reaches, but the guard
	// costs one branch) would otherwise fail open: NaN < every floor is
	// false, so the `got < siteText` checks would pass on garbage.
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return 0
	}
	return ratio
}

// The surfaces the page's text sits on, one pair per color scheme, and the
// floors the terminal palette is held to in internal/ui: 4.5:1 for anything
// behind text (SC 1.4.3) and 3:1 for a stroke (SC 1.4.11).
const (
	lightPage   = "#f6f9fa"
	lightPanel  = "#e8eff2"
	darkPage    = "#11191e"
	darkPanel   = "#1a252c"
	siteText    = 4.5
	siteStroke  = 3.0
	schemeLight = 0
	schemeDark  = 1
)

// TestSiteClearsWCAGContrastFloors pins the page's own tokens on both color
// schemes. A token has to clear the floor on the page and on the panel, since
// the tagline, the footer and the code block sit on one or the other, and the
// primary button inverts the pair so its label is read against the fill.
func TestSiteClearsWCAGContrastFloors(t *testing.T) {
	theme := siteTheme(t)

	// value resolves a token for one scheme, reporting an undeclared one
	// rather than comparing a color that is not on the page.
	value := func(name string, scheme int) (string, bool) {
		pair, ok := theme[name]
		if !ok {
			t.Errorf("--%s is not declared on the page", name)
			return "", false
		}
		if pair[scheme] == "" {
			t.Errorf("--%s has no %s-scheme value", name,
				map[int]string{schemeLight: "light", schemeDark: "dark"}[scheme])
			return "", false
		}
		return pair[scheme], true
	}

	for _, name := range []string{"fg", "muted", "accent"} {
		for _, scheme := range []int{schemeLight, schemeDark} {
			fg, ok := value(name, scheme)
			if !ok {
				continue
			}
			page, panel := lightPage, lightPanel
			if scheme == schemeDark {
				page, panel = darkPage, darkPanel
			}
			if got := siteContrast(fg, page); got < siteText {
				t.Errorf("--%s %q is %.2f:1 on %s, want at least %.1f",
					name, fg, got, page, siteText)
			}
			if got := siteContrast(fg, panel); got < siteText {
				t.Errorf("--%s %q is %.2f:1 on the panel %s, want at least %.1f",
					name, fg, got, panel, siteText)
			}
		}
	}

	// The primary button inverts the pair: --accent is its fill and --bg the
	// label on it. That is where a link color is easiest to leave under the
	// floor, because there it is never read as text on the page itself.
	for _, scheme := range []int{schemeLight, schemeDark} {
		label, ok1 := value("bg", scheme)
		fill, ok2 := value("accent", scheme)
		if !ok1 || !ok2 {
			continue
		}
		if got := siteContrast(label, fill); got < siteText {
			t.Errorf("the primary button label %q is %.2f:1 on the fill %q, want at least %.1f",
				label, got, fill, siteText)
		}
	}

	// The focus ring is drawn in --fg against the page, so it only owes the
	// non-text floor: SC 2.4.7 asks for a visible indicator, not a legible
	// one. Pinned anyway, because --fg is the token the rule reads.
	for _, scheme := range []int{schemeLight, schemeDark} {
		fg, ok := value("fg", scheme)
		if !ok {
			continue
		}
		page := lightPage
		if scheme == schemeDark {
			page = darkPage
		}
		if got := siteContrast(fg, page); got < siteStroke {
			t.Errorf("the focus ring %q is %.2f:1 on %s, want at least %.1f",
				fg, got, page, siteStroke)
		}
	}
}

// TestSiteKeepsAKeyboardFocusIndicator holds the ring the page draws. A link
// with an outline removed and no replacement is invisible to a keyboard user,
// and the removal is invisible to everyone else (SC 2.4.7).
func TestSiteKeepsAKeyboardFocusIndicator(t *testing.T) {
	if html := readSiteFile(t, "index.html"); !strings.Contains(html, `class="skip-link" href="#main"`) || !strings.Contains(html, `id="main"`) {
		t.Error("the page has no skip link past the header links (SC 2.4.1)")
	}
	block := siteStyle(t)
	if !strings.Contains(block, ":focus-visible") {
		t.Error("the page draws no focus indicator: every link is tabbed past unannounced")
	}
	// A rule that takes the outline away without drawing another one is the
	// failure this test exists for, so both halves are pinned.
	if siteOutlineRemovalRe.MatchString(block) {
		t.Error("the page removes an outline without replacing it")
	}
	// The rule has to reach every link, not one kind of link, so it is
	// attached to a bare a and not to a class.
	if !siteFocusVisibleRe.MatchString(block) {
		t.Error("the focus rule is not attached to a bare a selector, so some links have no ring")
	}
}

// TestSiteSurvivesForcedColors holds the page under a system in high-contrast
// mode. That mode replaces every author color with the system palette, so the
// fill the primary button is read by and the ring the focus rule draws are two
// of the colors it discards: without a restatement, the page is a pair of
// links whose one visual distinction (the filled one) is gone. The button
// border is kept and the ring is restated in the system highlight, which is
// what makes the two readable there.
func TestSiteSurvivesForcedColors(t *testing.T) {
	block := siteStyle(t)
	if !strings.Contains(block, "forced-colors: active") {
		t.Error("the page has no forced-colors rules, so a high-contrast system replaces the button's fill and the focus ring with its own palette and drops the page's only two visual distinctions (SC 1.4.1)")
	}
	// The primary button's border is what tells the two links apart once the
	// fill is gone, so it has to be re-asserted, not left to a color the
	// system drops.
	if !siteCtaPrimaryBorderRe.MatchString(block) {
		t.Error("the primary button has no border under forced colors, so it is no longer distinguishable from the secondary link")
	}
	// The focus ring is drawn in a color, and that color is one of the ones
	// forced mode replaces, so the ring is restated in a system color rather
	// than left to resolve against a background the page no longer sets.
	if !siteFocusOutlineRe.MatchString(block) {
		t.Error("the focus ring is not restated in a system color under forced colors, so a high-contrast user has no focus indicator (SC 2.4.7)")
	}
}

// TestSiteReflowsWithoutHorizontalScroll holds the page to 320 CSS pixels
// (SC 1.4.10). A scroll container inside the page is a scrollbar for the whole
// document there, so the code block wraps rather than scrolling sideways.
func TestSiteReflowsWithoutHorizontalScroll(t *testing.T) {
	block := siteStyle(t)
	if !strings.Contains(block, "white-space: pre-wrap") {
		t.Error("the code block does not wrap, so the page scrolls sideways at 320px (SC 1.4.10)")
	}
	if strings.Contains(block, "overflow-x: auto") {
		t.Error("the code block still scrolls sideways, which is a horizontal scrollbar for the page")
	}
	// A width pinned in pixels on a property that is not max-width or
	// min-width is the same reflow failure in a different place. Both of
	// those are fine: max-width still lets the box shrink, and min-width
	// is checked against the 320px width below. The style sheet is one
	// declaration per line, so the property name and its value are on the
	// same line and can be matched together.
	if hit := siteFixedWidthRe.FindStringSubmatch(block); hit != nil {
		t.Errorf("a fixed %spx width in the style sheet blocks reflow (SC 1.4.10)", hit[1])
	}
	// 320 CSS pixels is the narrower of the two reflow widths; a page may not
	// demand more of either axis than the viewport has.
	if hit := siteMinWidthRe.FindStringSubmatch(block); hit != nil {
		// ParseUint, not Atoi: a digit string past int range must read as
		// over the floor, not saturate to MaxInt and compare by luck (and
		// a future narrowing would wrap it under). Compare in uint64.
		if w, err := strconv.ParseUint(hit[1], 10, 64); err != nil || w > 320 {
			t.Errorf("the style sheet demands %s px of horizontal room, over the 320px reflow width", hit[1])
		}
	}
}

// TestSiteNamesEveryImageAndTheLanguage holds the two things a screen reader
// reads before anything else: the document's language (SC 3.1.1) and an
// alternative for every image (SC 1.1.1). The logo is the one image that is
// decoration beside an h1 already carrying the name, so it is the one image
// allowed to say nothing.
func TestSiteNamesEveryImageAndTheLanguage(t *testing.T) {
	html := readSiteFile(t, "index.html")
	if !strings.Contains(html, `<html lang="en">`) {
		t.Error(`the document has no lang attribute, so a screen reader picks a voice by guess (SC 3.1.1)`)
	}
	// List markers hang from the inline-start edge: padding-left keeps them
	// on the left in an RTL writing direction, where the text starts at right.
	if hit := siteDirectionalPropRe.FindString(siteStyle(t)); hit != "" {
		t.Errorf("directional %q instead of a logical property: list indentation does not follow the writing direction", hit)
	}
	for _, tag := range siteImgTagRe.FindAllString(html, -1) {
		alt := siteAltAttrRe.FindStringSubmatch(tag)
		if alt == nil {
			t.Errorf("an image carries no alt attribute at all: %s", tag)
			continue
		}
		if strings.TrimSpace(alt[1]) == "" && !strings.Contains(tag, "logo-") {
			t.Errorf("a content image has an empty alt: %s", tag)
		}
	}
	// The dashboard screenshot is the page's only picture of the product, so
	// its alt has to say what is in it rather than name the file.
	shot := siteShotImgRe.FindString(html)
	if shot == "" {
		t.Fatal("the dashboard screenshot is gone from the page")
	}
	alt := siteAltAttrRe.FindStringSubmatch(shot)
	if alt == nil || len(strings.Fields(alt[1])) < 8 {
		t.Errorf("the screenshot's alt describes nothing a reader can picture: %v", alt)
	}
}

// TestSiteLinksAreNotColorAlone holds SC 1.4.1 and SC 1.4.4 on the page: a
// link and the prose around it differ only in hue when both clear 4.5:1, so
// nothing but color says which words go somewhere, and a px body size never
// reaches a reader who enlarged the browser's default text. Every link but
// the button-styled pair carries an underline; the pair is told apart by its
// border and fill, and the exemption is exactly the .cta a rule that removes
// the decoration.
func TestSiteLinksAreNotColorAlone(t *testing.T) {
	block := siteStyle(t)
	if !siteBareLinkUnderlineRe.MatchString(block) {
		t.Error("a bare link rule carries no underline, so links are told from prose by color alone (SC 1.4.1)")
	}
	if !siteCtaLinkNoneRe.MatchString(block) {
		t.Error("the button-styled links lost the rule that exempts them from the underline, so a line is drawn through the button label")
	}
	if sitePxFontRe.MatchString(block) {
		t.Error("the body font is sized in px, so a larger default text size never reaches the page (SC 1.4.4)")
	}
	if !siteRemFontRe.MatchString(block) {
		t.Error("the body font is not sized in rem, so text scaling does not reach it (SC 1.4.4)")
	}
}

// TestSiteNamesEveryLinkAndHeading holds the two structural invariants a
// screen reader navigates by: link text that says where the link goes
// (SC 2.4.4), and one h1 with no level skipped below it (SC 1.3.1).
func TestSiteNamesEveryLinkAndHeading(t *testing.T) {
	html := readSiteFile(t, "index.html")
	for _, bad := range []string{"click here", "here", "read more", "learn more", "link"} {
		if siteBadLinkRe(bad).MatchString(html) {
			t.Errorf("a link reads %q, which says nothing about where it goes", bad)
		}
	}
	if n := strings.Count(html, "<h1"); n != 1 {
		t.Errorf("the page has %d h1 elements, want exactly one", n)
	}
	// The slashes before each section head are decoration, and generated
	// content joins the heading's accessible name (SC 4.1.2): drawn by a
	// pseudo-element they were announced at the head of every heading.
	// They sit in the text behind aria-hidden, so the name is the words
	// alone, and no pseudo-element carries content into a name again.
	if hit := siteBeforeContentRe.FindString(siteStyle(t)); hit != "" {
		t.Errorf("a pseudo-element carries text into an accessible name: %q", hit)
	}
	if n := strings.Count(html, `<h2><span aria-hidden="true">// </span>`); n != 2 {
		t.Errorf("%d section heads carry the hidden decorative mark, want both", n)
	}
	// WCAG 2.2 SC 2.5.8: the footer link's line box alone is under the
	// 24px target floor, so the link itself carries the padding.
	if !siteFooterPaddingRe.MatchString(siteStyle(t)) {
		t.Error("the footer link is under the 24px target floor (SC 2.5.8)")
	}
	prev := 0
	for _, m := range siteHeadingRe.FindAllStringSubmatch(html, -1) {
		lvl, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("bad heading level %q", m[1])
		}
		if prev != 0 && lvl > prev+1 {
			t.Errorf("heading level jumps from h%d to h%d (SC 1.3.1)", prev, lvl)
		}
		prev = lvl
	}
}

// The remaining patterns are compiled once for the same reason: a MustCompile in a
// test body recompiles on every run of that test, and about twenty of them across
// this file priced the suite by pattern count, not by anything the page changed.
var siteFontSizeRe = regexp.MustCompile(`font-size:\s*([0-9.]+)rem`)
var siteCenteredTextRe = regexp.MustCompile(`(?s)\.(?:tagline|p)\s*\{[^}]*text-align:\s*center`)
var siteSansStackRe = regexp.MustCompile(`--sans:\s*"Avenir Next"`)
var siteBorderRadiusRe = regexp.MustCompile(`border-radius:\s*[^;]+`)
var siteRadiusRe = regexp.MustCompile(`--radius:\s*(\d+)px`)
var siteOutlineRemovalRe = regexp.MustCompile(`outline:\s*(none|0)\b`)
var siteCtaPrimaryBorderRe = regexp.MustCompile(`\.cta a\.primary\s*\{[^}]*border-color`)
var siteFocusVisibleRe = regexp.MustCompile(`(^|[^-\w.])a:focus-visible`)
var siteFocusOutlineRe = regexp.MustCompile(`a:focus-visible\s*\{[^}]*outline-color`)
var siteFixedWidthRe = regexp.MustCompile(`(?m)^[^;{}]*[;{ ]\s*width:\s*(\d+)px`)
var siteMinWidthRe = regexp.MustCompile(`\bmin-width:\s*(\d+)px`)
var siteDirectionalPropRe = regexp.MustCompile(`(?:padding|margin)-(?:left|right)\s*:`)
var siteImgTagRe = regexp.MustCompile(`<img\b[^>]*>`)
var siteAltAttrRe = regexp.MustCompile(`\balt="([^"]*)"`)
var siteShotImgRe = regexp.MustCompile(`<img[^>]*class="shot"[^>]*>`)
var siteCtaLinkNoneRe = regexp.MustCompile(`\.cta\s+a\s*\{[^}]*text-decoration:\s*none`)
var siteBareLinkUnderlineRe = regexp.MustCompile(`(^|[^-\w.])a\s*\{[^}]*text-decoration:\s*underline`)
var sitePxFontRe = regexp.MustCompile(`font:[^;]*\b\d+px`)
var siteRemFontRe = regexp.MustCompile(`font:[^;]*\d+(\.\d+)?rem`)
var siteBeforeContentRe = regexp.MustCompile(`::before\s*\{[^}]*content:`)
var siteFooterPaddingRe = regexp.MustCompile(`footer a\s*\{[^}]*padding-block`)
var siteHeadingRe = regexp.MustCompile(`<h([1-6])\b`)

// siteBadLinkRes memoizes the per-phrase patterns TestSiteNamesEveryLinkAndHeading
// builds for its fixed phrase list, for the same reason the patterns above are
// package-level: a MustCompile in the test body recompiles per run.
var siteBadLinkRes sync.Map

func siteBadLinkRe(bad string) *regexp.Regexp {
	if re, ok := siteBadLinkRes.Load(bad); ok {
		return re.(*regexp.Regexp)
	}
	re := regexp.MustCompile(`(?i)>\s*` + regexp.QuoteMeta(bad) + `\s*<`)
	actual, _ := siteBadLinkRes.LoadOrStore(bad, re)
	return actual.(*regexp.Regexp)
}

// siteFiles memoizes readSiteFile: the page is read once per test binary, not
// once per helper that trusts it. It sits with the compiled patterns at the
// end of the file so the helpers above keep the line numbers the threat
// model cites for them. The mutex guards the map against concurrent callers.
var (
	siteFilesMu sync.Mutex
	siteFiles   = map[string]string{}
)
