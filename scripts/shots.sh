#!/usr/bin/env bash
# Regenerate the README screenshots from the program's own output.
#
#   ANSI  the renderer writes its frames (internal/ui/shots_test.go)
#   SVG   scripts/shots/render.py exports the terminal rich draws from them
#   PNG   a browser rasterizes that, because it has the font fallback the
#         box-drawing, braille, and geometric glyphs need
#
# Needs bash, uv, a Chromium-based browser, ImageMagick, ffmpeg, and
# fontconfig (fc-match). This is a maintainer task, not part of the build: the
# checked-in PNGs are what the README uses.
#
# `sh scripts/shots.sh` reaches this file too, and dash rejects
# `set -o pipefail` without saying which shell is missing.
if [ -z "${BASH_VERSION:-}" ]; then
	echo "scripts/shots.sh needs bash (try: bash scripts/shots.sh)" >&2
	exit 1
fi
set -euo pipefail
# The PNGs are checked in, so they must not follow the host the maintainer
# happens to be on. The Makefile closes the ambient Go settings for the one
# compile, `make test-fast` below; the renderer, the browser, and the encoders
# run outside it.
export LC_ALL=C
export TZ=UTC
export SOURCE_DATE_EPOCH=0

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[ -f "$root/go.mod" ] || { echo "cannot find the module root from ${BASH_SOURCE[0]}" >&2; exit 1; }
# The interpreter is pinned to the patch: `uv run` otherwise takes the newest
# one at or above .python-version, or the host's own Python.
UV_PYTHON="$(awk '{print; exit}' "$root/.python-version" 2>/dev/null || true)"
[ -n "$UV_PYTHON" ] || { echo "scripts/shots.sh cannot read .python-version at the repo root" >&2; exit 1; }
export UV_PYTHON
# `uv run` installs the rich pinned in render.py, from the named index only, as
# the Makefile's uvx fetches do. uv parses an empty UV_INDEX_STRATEGY as an
# error, so that one names its default.
export UV_INDEX_URL="https://pypi.org/simple"
export UV_DEFAULT_INDEX=""
export PIP_INDEX_URL=""
export UV_EXTRA_INDEX_URL=""
export UV_INDEX_STRATEGY="first-index"

# Disk, not the system temp dir: a shot is a few megabytes of PNG and /tmp is
# RAM here. .scratch is gitignored and is where this project's scratch lives.
work="$root/.scratch/shots"
rm -rf "$work"
mkdir -p "$work"
# An empty config closes uv.toml the same way; uv refuses a path that does not
# exist.
: >"$work/uv-empty.toml"
export UV_CONFIG_FILE="$work/uv-empty.toml"
# Assigned rather than defaulted: most Linux shells and macOS's launchd export a
# TMPDIR, usually the tmpfs this exists to avoid.
[ -n "${HOME:-}" ] || { echo "scripts/shots.sh needs HOME for its scratch directory, ~/.cache/gauntlet/test" >&2; exit 1; }
export TMPDIR="$HOME/.cache/gauntlet/test"
mkdir -p "$TMPDIR"

# Linux boxes usually have `chromium` on PATH; macOS typically has Chromium
# or Google Chrome as an .app. Either rasterizes the SVG.
browser=""
for c in chromium chromium-browser google-chrome google-chrome-stable; do
	if command -v "$c" >/dev/null 2>&1; then
		browser="$c"
		break
	fi
done
if [ -z "$browser" ]; then
	for c in \
		"/Applications/Chromium.app/Contents/MacOS/Chromium" \
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"; do
		if [ -x "$c" ]; then
			browser="$c"
			break
		fi
	done
fi
[ -n "$browser" ] || {
	echo "chromium or Google Chrome is required" >&2
	exit 1
}

if command -v magick >/dev/null 2>&1; then
	im=magick
elif command -v convert >/dev/null 2>&1; then
	im=convert
else
	echo "ImageMagick is required (magick or convert)" >&2
	exit 1
fi

# Without ffmpeg a fresh PNG would sit beside a stale WebP until `make test`
# compares the pair.
if ! command -v ffmpeg >/dev/null 2>&1; then
	echo "ffmpeg is required (it writes the lossless WebP twins)" >&2
	exit 1
fi

# Chromium substitutes a fallback at another advance width when a family
# render.py names is missing (macOS ships neither), and writes a valid PNG that
# is not the checked-in picture. fc-match prints the family it resolved to, so a
# substitute is refused by name here.
if ! command -v fc-match >/dev/null 2>&1; then
	echo "fontconfig (fc-match) is required to preflight the fonts this script names" >&2
	exit 1
fi
for face in 'DejaVu Sans Mono' 'MesloLGS Nerd Font Mono'; do
	got="$(fc-match "$face")"
	case "$got" in
	*"\"$face\""*) ;;
	*)
		echo "font $face not found (fc-match resolved to: $got); install it or the screenshot substitutes glyphs at other widths" >&2
		exit 1
		;;
	esac
done

# The Makefile owns the build configuration the frames come from, and its test
# runner refuses a pattern that selected nothing, which a bare `go test` passes
# and this script would then rasterize an earlier run's frames.
CLICOLOR_FORCE=1 SHOT_DIR="$work" make -C "$root" --no-print-directory test-fast PKG=./internal/ui RUN=TestWriteShots >/dev/null

encode_webp() {
	ffmpeg -y -v error -i "$1" -pix_fmt rgba -c:v libwebp -lossless 1 "$2"
	echo "${2#"$root/"}"
}

encode_avif() {
	ffmpeg -y -v error -i "$1" -pix_fmt yuv444p -c:v libaom-av1 -crf "$3" -b:v 0 -cpu-used 8 "$2"
	echo "${2#"$root/"}"
}

emit_resized_variants() {
	local src="$1" out_prefix="$2" variant
	shift 2
	for variant in "$@"; do
		# Half the source's colors: smoothed edges compress worse than sharp
		# ones, and a copy has to be smaller than what it stands in for.
		"$im" "$src" -resize "${variant}x" -strip -colors 64 \
			-define png:compression-level=9 "$out_prefix-$variant.png"
		echo "${out_prefix#"$root/"}-$variant.png"
		encode_webp "$out_prefix-$variant.png" "$out_prefix-$variant.webp"
		encode_avif "$out_prefix-$variant.png" "$out_prefix-$variant.avif" 32
	done
}

for shot in 'dashboard:gauntlet --tui' 'launcher:gauntlet pick'; do
	name="${shot%%:*}"
	title="${shot#*:}"

	if ! size="$(uv run --isolated --quiet "$root/scripts/shots/render.py" \
		"$work/$name.ansi" "$work/$name.svg" "$title")"; then
		echo "$name: render failed" >&2
		exit 1
	fi
	read -r w h <<<"$size"
	if [ -z "$w" ] || [ -z "$h" ]; then
		echo "$name: renderer printed no size" >&2
		exit 1
	fi

	printf '<html><body style="margin:0;background:#1e1e2e"><img src="%s.svg" width="%s" height="%s"></body></html>' \
		"$name" "$w" "$h" > "$work/$name.html"
	# A user-data-dir of its own keeps headless Chrome on macOS from failing
	# on a locked default profile.
	if ! "$browser" --headless --disable-gpu --hide-scrollbars \
		--user-data-dir="$work/chrome-$name" \
		--force-device-scale-factor=2 --window-size="$w,$h" \
		--screenshot="$work/$name.raw.png" "$work/$name.html" >/dev/null 2>&1 ||
		[ ! -s "$work/$name.raw.png" ]; then
		echo "$name: $browser failed to rasterize $work/$name.html" >&2
		exit 1
	fi

	"$im" "$work/$name.raw.png" -strip -colors 128 \
		-define png:compression-level=9 "$root/assets/$name.png"
	# README serves 900/1800 srcset variants with AVIF ahead of lossless WebP
	# twins ahead of PNGs (site does the same at 928/1856). Launcher's 2574px
	# original needs crf 35 to beat its WebP; dashboard and resized variants
	# use crf 32 (yuv444p keeps text at full chroma; source is opaque).
	# TestReadmeScreenshotsAreSizedForTheirWidth and
	# TestSiteScreenshotIsSizedForItsColumn hold sizes and decode difference.
	avif_crf=32
	if [ "$name" == launcher ]; then
		avif_crf=35
	fi
	encode_webp "$root/assets/$name.png" "$root/assets/$name.webp"
	encode_avif "$root/assets/$name.png" "$root/assets/$name.avif" "$avif_crf"
	emit_resized_variants "$root/assets/$name.png" "$root/assets/$name" 900 1800
	# Update any deployed copy under site/public; leave uncopied shots alone.
	# TestSiteServesCopiesOfTheShippedAssets holds assets/ and site/public/ in sync.
	if [ -f "$root/site/public/$name.png" ]; then
		cp "$root/assets/$name.png" "$root/site/public/$name.png"
		echo "site/public/$name.png"
		if [ "$name" == dashboard ]; then
			for ext in webp avif; do
				cp "$root/assets/$name.$ext" "$root/site/public/$name.$ext"
				echo "site/public/$name.$ext"
			done
			emit_resized_variants "$root/assets/$name.png" "$root/site/public/$name" 928 1856
		fi
	fi
	echo "assets/$name.png"
done
