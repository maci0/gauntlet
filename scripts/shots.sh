#!/usr/bin/env bash
# Regenerate the README screenshots from the program's own output.
#
#   ANSI  the renderer writes its frames (internal/ui/shots_test.go)
#   SVG   scripts/shots/render.py exports the terminal rich draws from them
#   PNG   a browser rasterizes that, because it has the font fallback the
#         box-drawing, braille, and geometric glyphs need
#
# Needs bash, uv, a Chromium-based browser, ImageMagick, ffmpeg, and
# fontconfig (fc-match). This is a
# maintainer task, not part of the build: the checked-in PNGs are what the
# README uses. Bash is named as a prerequisite rather than left to the
# shebang: `sh scripts/shots.sh` also reaches this file, and under dash the
# first bashism is `set -o pipefail`, which exits with no usable message
# before any preflight can name the missing shell.
if [ -z "${BASH_VERSION:-}" ]; then
	echo "scripts/shots.sh needs bash (try: bash scripts/shots.sh)" >&2
	exit 1
fi
set -euo pipefail
export GOFLAGS="-mod=readonly"
export GOWORK=off
export GOTOOLCHAIN=local
# The two the Makefile resolves the same way: GO111MODULE=on keeps an
# ambient GO111MODULE=off from dropping go.mod into GOPATH mode, and a
# GOROOT derived from the go binary itself closes an ambient GOROOT that
# would relocate the standard library. The probe clears both in its own
# environment first, because `go env GOROOT` echoes a set GOROOT verbatim.
export GO111MODULE=on
GOROOT="$(env -u GOROOT -u GO111MODULE -u GOEXPERIMENT -u GOFIPS140 GOENV=off go env GOROOT 2>/dev/null)"; export GOROOT
if [ -z "$GOROOT" ]; then
	echo "scripts/shots.sh cannot resolve GOROOT from the go binary on PATH" >&2
	exit 1
fi
# GOENV=off closes the ambient `go env` file for the same reason the
# Makefile sets it: the file outranks an exported variable, so the exports
# below would still lose to a GOEXPERIMENT=loopvar or GOAMD64=v3 written
# there by an earlier `go env -w`, and the frames would be drawn from a
# build no release ships.
export GOENV=off
# The proxy and checksum pins follow the same rule: with GOENV=off they fall
# back to the defaults, but naming them here closes an ambient GOPRIVATE=*
# (or GOPROXY=off) in this process's environment, which GOENV does not
# reach. The frames must be built from the same verified graph `make dist`
# builds from, not from whatever proxy or privacy setting the shell carries.
export GOPROXY=https://proxy.golang.org
export GOSUMDB=sum.golang.org
export GOPRIVATE=
export GONOPROXY=
export GONOSUMDB=
export GOINSECURE=
export GOVCS='*:off'
export CGO_ENABLED=0
# The baseline the shots are built from, named here as the Makefile names it:
# both are the go defaults, so pinning them only closes the ambient `go env`
# file, where a GOAMD64=v3 set once would otherwise compile the same source
# into a different binary than the one the README's picture stands for.
export GOAMD64=v1
export GOARM64=v8.0
# The other two toolchain settings the Makefile closes for the same reason.
# GOEXPERIMENT is recorded in every binary `go version -m` prints, so an
# ambient `go env -w GOEXPERIMENT=loopvar` compiles the same source into
# different bytes than the one `make dist` ships, and `dist` checks that
# field. GOFIPS140 selects a FIPS module for the standard library; a
# non-off selection is recorded and named by the version line, but `off`
# records no line, which is why the Makefile closes it rather than
# checking it. Empty GOEXPERIMENT is the toolchain's own default set, not
# "no experiments".
export GOEXPERIMENT=
export GOFIPS140=off
# The test binary must run on this host, so an inherited cross target would
# either fail to exec or draw frames from a foreign build.
unset GOOS GOARCH
# The PNGs are checked in, so they must not follow the host the maintainer
# happens to be on. LC_ALL fixes collation, TZ fixes any date the renderer
# prints. The Makefile pins the same two for everything it runs.
export LC_ALL=C
export TZ=UTC
export SOURCE_DATE_EPOCH=0
# The interpreter that renders the frames is pinned too: `uv run` otherwise
# resolves the newest patch at or above .python-version, or the runner
# image's system Python where uv has no managed one, so the same commit
# screenshots under a different interpreter after a patch release.
# SCRIPT_DIR is set before root is walked below; it names the repo root.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
UV_PYTHON="$(awk '{print; exit}' "$SCRIPT_DIR/.python-version" 2>/dev/null)"
[ -n "$UV_PYTHON" ] || { echo "scripts/shots.sh cannot read .python-version at the repo root" >&2; exit 1; }
export UV_PYTHON
# The render's one fetch (`uv run` installing rich==15.0.0 from the PEP 723
# header) resolves from the named index only, the way the Makefile pins
# UV_INDEX_URL for its uvx fetches: an ambient UV_INDEX_URL, UV_DEFAULT_INDEX,
# or PIP_INDEX_URL in the maintainer's shell would serve a different build of
# the pinned rich under the pin's name, and the checked-in PNGs would carry
# bytes no other run of this script reproduces. UV_CONFIG_FILE points at an
# empty file this script creates in its work directory, so a uv.toml index
# entry loses the same way; uv refuses a config path that does not exist, so
# the file is created before the export is relied on (the work directory is
# made below, so the export is spelled after it).
export UV_INDEX_URL="https://pypi.org/simple"
export UV_DEFAULT_INDEX=""
export PIP_INDEX_URL=""
# The same two closes the Makefile makes for its uvx fetches: an ambient
# UV_EXTRA_INDEX_URL adds a second index beside the pinned one where the
# pinned rich could resolve from either, and UV_INDEX_STRATEGY picks which
# index wins. Empty is uv's own no-extra-index spelling; first-index is its
# default strategy (uv parses an empty value as an error, so there is no
# empty close).
export UV_EXTRA_INDEX_URL=""
export UV_INDEX_STRATEGY="first-index"

# Walk up to the module root rather than assuming where this script sits.
root="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
while [ ! -f "$root/go.mod" ] && [ "$root" != "/" ]; do
	root="$(dirname "$root")"
done
[ -f "$root/go.mod" ] || { echo "cannot find the module root from ${BASH_SOURCE[0]}" >&2; exit 1; }
# Disk, not the system temp dir: a shot is a few megabytes of PNG and /tmp is
# RAM here. .scratch is gitignored and is where this project's scratch lives.
work="$root/.scratch/shots"
rm -rf "$work"
mkdir -p "$work"
# The empty uv config the UV_INDEX_URL block above points at: created here,
# in the work directory this script already deletes and recreates, so no
# maintainer path is named and a stale file from an earlier run cannot
# survive into this one.
: >"$work/uv-empty.toml"
export UV_CONFIG_FILE="$work/uv-empty.toml"
# `go test` needs a work directory of its own, and the system temp dir is a
# tmpfs on the machines that run this. Same path the Makefile hands its tests,
# and assigned rather than defaulted: an ambient TMPDIR is exported by most
# Linux shells and by launchd on macOS, so `${TMPDIR:-...}` kept pointing at
# the tmpfs this line exists to avoid.
[ -n "${HOME:-}" ] || { echo "scripts/shots.sh cannot resolve the test scratch directory: HOME is unset; set HOME or run under make (make test sets TMPDIR)" >&2; exit 1; }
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

# ffmpeg writes the lossless WebP twins beside every PNG. Optional here it
# was a warning and an exit 0: a fresh PNG beside a stale WebP, green until
# the next `make test` compares the pair. Refuse up front instead.
if ! command -v ffmpeg >/dev/null 2>&1; then
	echo "ffmpeg is required (it writes the lossless WebP twins)" >&2
	exit 1
fi

# The faces render.py names have to be the ones the browser drew with.
# Chromium substitutes a fallback at another advance width when a family
# is missing (macOS ships neither), and the result is a valid PNG that is
# not the checked-in picture; the script could not tell, so a maintainer
# had to run fc-match by hand first. Refuse here instead, before the test
# that renders the frames, and name the family that is absent. fc-match
# prints the family it resolved to, so a substitute reads as a mismatch
# rather than a silent pass.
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

# The screenshots come from the build configuration `make build` ships, the
# Makefile's default TAGS. The two agree today; the tag is here so a future
# tag-gated code path cannot quietly change a picture out from under the
# checked-in PNGs, which nothing else would notice. The render goes through
# `make test-fast` rather than a bare `go test`: a bare run exits 0 when the
# -run pattern selects nothing (or the test skips), so a renamed or
# constrained-away TestWriteShots left the script rasterizing stale frames
# from an earlier run; the Makefile's RUN_TESTS refuses a run that selected
# nothing anywhere, and names what to run instead. test-fast rather than
# test-pkg: the render writes pictures, not figures, and the race
# detector's compile is the slow part of regenerating them while changing
# nothing it draws.
CLICOLOR_FORCE=1 SHOT_DIR="$work" make -C "$root" --no-print-directory test-fast PKG=./internal/ui RUN=TestWriteShots >/dev/null

for shot in 'dashboard:gauntlet --tui' 'launcher:gauntlet pick'; do
	name="${shot%%:*}"
	title="${shot#*:}"

	# A process substitution masks the renderer's exit status, so a failed
	# render used to leave w and h empty and rasterize an empty page. Take
	# the output as a value instead and stop on a non-zero status.
	if ! size="$(uv run --isolated --quiet "$root/scripts/shots/render.py" \
		"$work/$name.ansi" "$work/$name.svg" "$title")"; then
		echo "$name: render failed" >&2
		exit 1
	fi
	read -r w h <<<"$size"
	# Spelled as an if, not `A && B || C`: shellcheck's SC2015 is right that the
	# `||` branch also runs when the left side fails for another reason, and the
	# runner image carries an older shellcheck than the pin that reports it.
	if [ -z "$w" ] || [ -z "$h" ]; then
		echo "$name: renderer printed no size" >&2
		exit 1
	fi

	printf '<html><body style="margin:0;background:#1e1e2e"><img src="%s.svg" width="%s" height="%s"></body></html>' \
		"$name" "$w" "$h" > "$work/$name.html"
	# A unique user-data-dir keeps headless Chrome on macOS from failing
	# on a locked default profile. Its output and status are both discarded
	# so nothing lands in the terminal, which means a browser that exits
	# non-zero without a screenshot used to be reported as an ImageMagick
	# failure on a file that was never written.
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
	# The README renders each screenshot at 900 CSS px wide, so the 2574px
	# original is never the right first candidate there either: it serves
	# 900/1800 variants through srcset with lossless WebP twins ahead of the
	# PNGs, keeping the original only as the largest candidate, exactly as
	# the site does at 928/1856. Deriving them here, with the same strip and
	# colour reduction as the source, keeps a regenerated README from
	# silently returning the original bytes; TestReadmeScreenshotsAreSizedForTheirWidth
	# holds the sizes.
	for variant in 900 1800; do
		"$im" "$root/assets/$name.png" -resize "${variant}x" -strip -colors 128 \
			-define png:compression-level=9 "$root/assets/$name-$variant.png"
		echo "assets/$name-$variant.png"
	done
	ffmpeg -y -v error -i "$root/assets/$name.png" -pix_fmt rgba \
		-c:v libwebp -lossless 1 "$root/assets/$name.webp"
	echo "assets/$name.webp"
	for variant in 900 1800; do
		ffmpeg -y -v error -i "$root/assets/$name-$variant.png" -pix_fmt rgba \
			-c:v libwebp -lossless 1 "$root/assets/$name-$variant.webp"
		echo "assets/$name-$variant.webp"
	done
	# AVIF ahead of the lossless WebP twins at the same three widths, as
	# the site does below: smaller than the WebP at the 900/1800 widths a
	# visitor downloads (18,008 vs 28,304 bytes for the dashboard at
	# 900w) at about 48 dB PSNR against the PNG, so an AVIF-capable
	# browser downloads that file and the rest keep the pixel-identical
	# WebP. TestReadmeScreenshotsAreSizedForTheirWidth holds the sizes
	# and the decode difference. The launcher's 2574px original needs
	# crf 35 to beat its WebP at all (70,500 bytes at crf 32 against
	# 64,198); the dashboard gains at crf 32, so the step is per-shot
	# rather than one setting for both.
	avif_crf=32
	if [ "$name" == launcher ]; then
		avif_crf=35
	fi
	ffmpeg -y -v error -i "$root/assets/$name.png" -pix_fmt yuv444p \
		-c:v libaom-av1 -crf "$avif_crf" -b:v 0 -cpu-used 8 "$root/assets/$name.avif"
	echo "assets/$name.avif"
	for variant in 900 1800; do
		ffmpeg -y -v error -i "$root/assets/$name-$variant.png" -pix_fmt yuv444p \
			-c:v libaom-av1 -crf 32 -b:v 0 -cpu-used 8 "$root/assets/$name-$variant.avif"
		echo "assets/$name-$variant.avif"
	done
	# The site deploys site/public alone, so the copy of this picture under it is
	# the one a visitor downloads: regenerating only the asset leaves the site
	# serving the previous dashboard until somebody copies it over by hand. Any
	# deployed copy of this shot is rewritten here, and a picture the site has
	# not copied is left where it is.
	# TestSiteServesCopiesOfTheShippedAssets holds the two together either way.
	if [ -f "$root/site/public/$name.png" ]; then
		cp "$root/assets/$name.png" "$root/site/public/$name.png"
		echo "site/public/$name.png"
		# The site's screenshot renders at most 928 CSS px wide, so the
		# 2574px original is never the right first candidate there: the
		# page serves these resized variants through srcset and keeps the
		# original only as the largest. Deriving them here, with the same
		# strip and colour reduction as the source, is what keeps a
		# regenerated page from silently returning the original bytes;
		# TestSiteScreenshotIsSizedForItsColumn holds the sizes.
		if [ "$name" == dashboard ]; then
			for variant in 928 1856; do
				"$im" "$root/assets/$name.png" -resize "${variant}x" -strip -colors 128 \
					-define png:compression-level=9 "$root/site/public/$name-$variant.png"
				echo "site/public/$name-$variant.png"
			done
			# Lossless WebP twins at the same three widths: the page offers
			# them ahead of the PNGs, and a WebP-capable browser downloads
			# the smaller file. ImagMagick writes WebP when its delegate
			# is present; ffmpeg, which ships on the same machines, is the
			# fallback. Regenerating only the PNGs would leave a stale
			# WebP twin beside a fresh PNG, and
			# TestSiteScreenshotIsSizedForItsColumn would then compare
			# files from two renders.
			cp "$root/assets/$name.webp" "$root/site/public/$name.webp"
			echo "site/public/$name.webp"
			for variant in 928 1856; do
				ffmpeg -y -v error -i "$root/site/public/$name-$variant.png" -pix_fmt rgba \
					-c:v libwebp -lossless 1 "$root/site/public/$name-$variant.webp"
				echo "site/public/$name-$variant.webp"
			done
			# AVIF ahead of the lossless WebP twins at the same three
			# widths: smaller than the WebP at every width (18,578 vs
			# 27,350 bytes at 928w) at about 48 dB PSNR against the PNG,
			# so a browser that decodes AVIF downloads that file and the
			# rest keep the pixel-identical WebP. yuv444p keeps the
			# screenshot's text at full chroma; the source is opaque
			# (every alpha is 255), so no alpha plane is encoded.
			# TestSiteScreenshotIsSizedForItsColumn holds the sizes and
			# the decode difference.
			cp "$root/assets/$name.avif" "$root/site/public/$name.avif"
			echo "site/public/$name.avif"
			for variant in 928 1856; do
				ffmpeg -y -v error -i "$root/site/public/$name-$variant.png" -pix_fmt yuv444p \
					-c:v libaom-av1 -crf 32 -b:v 0 -cpu-used 8 "$root/site/public/$name-$variant.avif"
				echo "site/public/$name-$variant.avif"
			done
		fi
	fi
	echo "assets/$name.png"
done
