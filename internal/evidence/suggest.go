// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package evidence is the suggester that is not an agent.
//
// `--suggest-agent gauntlet` answers the same question the triage step asks,
// from what is on disk: which files exist, how many of them, what they say
// inside, what has changed lately, and how past runs on this directory went.
// It costs milliseconds and no tokens, and it is honest about what it is:
// evidence, not judgment. An agent reads the code and can tell a toy HTTP
// handler from a payment path; this cannot.
//
// Every observation is scored rather than merely present: one stray .css file
// in a Go repository is not a frontend, and a directory nobody has touched in
// a quarter is not where the next review should look.
package evidence

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/prompt"
)

// AgentName is the value --suggest-agent takes to use this instead of
// launching an agent.
const AgentName = "gauntlet"

// Scan limits. A repository with a million files is not worth a better answer
// than the first hundred thousand paths already give, and the content peek
// reads heads, not files: what a source file imports is in its first lines.
const (
	scanMaxFiles = 100_000
	scanMaxDepth = 12
	peekMaxFiles = 2_000
	peekBytes    = 4 << 10
)

// churnWindow is how far back a commit still counts as evidence that a part
// of the tree is alive. A duration rather than git's "90 days ago" so the
// cutoff is an instant on the injected clock: a relative phrase is resolved by
// git against its own wall clock, which would make the suggestion a function
// of the date the run happened on rather than of the tree and the seed.
const churnWindow = 90 * 24 * time.Hour

// Evidence weights. A rule's weight says how much its observation is worth;
// reviews below minScore are not proposed at all, which is what keeps a single
// matching file from dragging in a whole family of reviews.
const (
	weightWeak   = 0.5
	weightNormal = 1.0
	weightStrong = 2.0
	minScore     = 0.5
)

// A language is present when it has real presence, not one file: three files,
// or a twentieth of the tree. Below that its reviews would be noise. The
// share is compared in integers (see twentiethOf), so no float constant is
// needed.
const langMinFiles = 3

// twentiethOf is the ceiling of total/20: the smallest count that is at
// least a twentieth of total. Division, not total's counterpart n*20:
// the product wraps past MaxInt/20, the quotient cannot overflow. A
// non-positive total is not a count and reads as zero: the truncating
// division and remainder would otherwise read -1 as a twentieth of one
// and -21 as, by turns, a positive threshold and none.
func twentiethOf(total int) int {
	if total <= 0 {
		return 0
	}
	n := total / 20
	if total%20 != 0 {
		n++
	}
	return n
}

// How much recent churn moves a language's weight. A live area is worth more
// attention than a dormant one, and a dormant one is usually worth none: it
// drops most single-file leftovers below minScore on its own.
const (
	churnBonus     = 1.25
	churnDormant   = 0.6
	historyBoost   = 1.3
	historyPenalty = 0.5
	// historyMinRuns is how many finished runs it takes before "this review
	// never changes anything here" is a fact rather than a coincidence.
	historyMinRuns = 3
)

// reasonsShown bounds the evidence printed beside a suggestion: the strongest
// few say why, a full list says nothing.
const reasonsShown = 3

// skipDirs are excluded from both git listings and walks: dependency, build,
// and scratch files do not describe the application's capabilities. Every
// lookup folds case, so these exclusions also hold on case-sensitive volumes.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, "target": true, ".next": true, ".venv": true,
	"venv": true, ".gauntlet": true, ".crush": true, "__pycache__": true,
	".mypy_cache": true, ".pytest_cache": true, ".tox": true, ".idea": true,
	".deps": true, ".scratch": true, "third-party": true, "third_party": true,
	"thirdparty": true, "toolchain": true, "toolchains": true,
}

// skipDir applies equally to git listings and walks. Versioned MSVC installs
// contain the compiler's headers and examples, not the application's source.
func skipDir(name string) bool {
	if skipDirs[name] {
		return true
	}
	hasUpper := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x80 {
			folded := foldKey(name)
			return skipDirs[folded] || isMSVCVersion(folded)
		}
		if 'A' <= c && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return isMSVCVersion(name)
	}
	if len(name) <= 32 {
		var buf [32]byte
		for i := 0; i < len(name); i++ {
			c := name[i]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			buf[i] = c
		}
		b := buf[:len(name)]
		return skipDirs[string(b)] || isMSVCVersion(b)
	}
	folded := foldKey(name)
	return skipDirs[folded] || isMSVCVersion(folded)
}

func isMSVCVersion[S ~string | ~[]byte](name S) bool {
	if len(name) < 5 || name[0] != 'm' || name[1] != 's' || name[2] != 'v' || name[3] != 'c' {
		return false
	}
	for i := 4; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

var manifestNames = map[string]bool{
	"package.json": true, "pyproject.toml": true, "cargo.toml": true,
	"plugin.json": true, "cmakelists.txt": true, "setup.cfg": true,
	"dockerfile": true, "containerfile": true,
	// Build files carry the ISA level a tree ships at (Makefile, .cargo/config.toml):
	// peek reads their heads for markFound alone, no import or domain scan. A Makefile
	// with no level flag marks nothing (the needles above require the flag).
	"makefile": true, "gnumakefile": true, "justfile": true, "config.toml": true,
	// CI workflows carry the shipped level too (`GOAMD64: v3` under env:), so
	// their heads are peeked for that flag alone; the `.yml` name keeps them
	// out of the source scan, and a workflow under .github/workflows ships a
	// tree even when examples/ would not.
	"ci.yml": true, "ci.yaml": true,
}

// buildFileNames are the build scripts peek reads a head of beside the sources
// and manifests above, so an instruction-set flag spelled only there (`CFLAGS
// += -march=native`, a Meson `buildtype` line) still records the marker it
// carries. They stay out of manifestNames: their heads feed the marker scan
// only, never the package-metadata scan that branch runs.
var buildFileNames = map[string]bool{
	"makefile": true, "gnumakefile": true, "meson.build": true, "build.ninja": true,
	"justfile": true, "build.gradle": true, "build.gradle.kts": true,
}

// markEntry is a capability marker. Built-ins bound identifiers; a review's
// own `mark:` signal searches literally in a separate mark: namespace.
type markEntry struct {
	text, says  string
	left, right bool // built-in identifier boundaries; declared marks stay literal
	// needle is text as bytes, set for ASCII marks so peek can search file
	// heads without allocating a copy per file per mark. Nil means the
	// haystack has to be folded for a non-ASCII needle.
	needle []byte
	// counted kinds are recorded once per file, up to langMinFiles files, so a
	// rule can ask how much of the tree spells them.
	counted bool
	// kindID is 1..128 for built-in says kinds (assigned at init) so
	// markFoundBucketed can track satisfied kinds in a [2]uint64 bitset;
	// 0 for declared or test-constructed marks.
	kindID uint8
}

// countedKinds are the mark kinds a rule weighs by how many files spell them:
// one stray script, or one file of notes, is not the repository's game.
var countedKinds = map[string]bool{"gameengine": true, "unitytype": true}

// mark is one built-in boundary-aware search. ASCII needles are stored as bytes
// once so peek does not allocate a copy per file per mark. text must be
// non-empty: every caller in the table below spells a non-empty needle, and
// text[0] would panic on an empty one.
func mark(text, says string) markEntry {
	e := markEntry{text: text, says: says,
		left: identifierByte(text[0]), right: identifierByte(text[len(text)-1]) && !strings.HasSuffix(text, "_"),
		counted: countedKinds[says]} // invariant: text != "" (see above)
	if fuzzy.IsASCII(text) {
		e.needle = []byte(text)
	}
	return e
}

// prefixMark recognizes API families such as CreateWindowA and psycopg2.
func prefixMark(text, says string) markEntry {
	e := mark(text, says)
	e.right = false
	return e
}

// marks maps a substring found in source to what it says about the code. Names
// on the left are lowercased before the search, so a match is case-insensitive
// without a regex engine or a second pass over the text.
var marks = []markEntry{
	prefixMark("http.listenandserve", "http"), prefixMark("http.serve", "http"), prefixMark("http.handle", "http"),
	mark("express(", "http"), mark("axum::", "http"), mark("gin.", "http"),
	mark("new hono(", "http"), mark("grpc.newserver", "http"), mark("http.server", "http"),
	mark("database/sql", "sql"), prefixMark("psycopg", "sql"), mark("sqlalchemy", "sql"),
	prefixMark("sqlite3", "sql"), mark("pg.pool", "sql"), mark("gorm.", "sql"),
	mark("time.now", "clock"), mark("datetime.now", "clock"), mark("time.sleep", "clock"),
	mark("utcnow", "clock"), mark("cron", "clock"),
	mark("go func", "concurrent"), mark("asyncio", "concurrent"), mark("threading.", "concurrent"),
	mark("sync.mutex", "concurrent"), mark("std::thread", "concurrent"), mark("tokio::", "concurrent"),
	mark("multiprocessing", "concurrent"), mark("pthread_", "concurrent"),
	mark("createthread(", "concurrent"), mark("thread::spawn", "concurrent"), mark("promise.all", "concurrent"), mark("promise.allsettled", "concurrent"),
	prefixMark("prometheus", "telemetry"), prefixMark("opentelemetry", "telemetry"), mark("otel", "telemetry"),
	mark("logrus", "telemetry"), mark("structlog", "telemetry"),
	mark("logger.", "logging"), mark("logging.", "logging"), mark("log.", "logging"),
	mark("redis.", "cache"), mark("memcache.", "cache"), mark("lru_cache", "cache"),
	mark("functools.cache", "cache"), mark("cached_property", "cache"), mark("cache.get", "cache"),
	mark("jwt", "auth"), mark("oauth", "auth"), mark("bcrypt", "auth"), mark("argon2", "auth"),
	mark("session[", "auth"), mark("set-cookie", "auth"),
	mark("unsafe.pointer", "unsafe"), mark("ctypes", "unsafe"), mark("eval(", "unsafe"),
	mark("pickle.loads", "unsafe"), mark("innerhtml", "unsafe"),
	mark("subprocess", "exec"), mark("exec.command", "exec"), mark("os/exec", "exec"),
	mark("anthropic.", "model"), mark("openai.", "model"), mark("completions.create", "model"),
	mark("chat/completions", "model"), mark("anthropic-version", "model"),
	mark("ollama.", "model"), mark("system_prompt", "model"),
	mark("dsh-llm", "model"), mark("llama.cpp", "model"), mark("vllm", "model"),
	mark("google.genai", "model"), mark("google_genai", "model"), mark("bedrock", "model"),
	mark("boto3", "cloud"), mark("kubernetes", "cloud"), mark("terraform", "cloud"),
	prefixMark("idempotenc", "retry"), mark("retry(", "retry"), mark("backoff", "retry"),
	mark("celery", "retry"), mark("sqs", "retry"),
	mark("argparse", "cli"), mark("click.command", "cli"), mark("cobra.command", "cli"),
	mark("flag.parse", "cli"), mark("clap::", "cli"), mark("commander", "cli"), mark("yargs", "cli"),
	mark("bubbletea", "tui"), mark("ratatui", "tui"), mark("curses", "tui"), mark("ncurses", "tui"),
	mark("rich.live", "tui"), mark("rich.layout", "tui"), mark("blessed", "tui"),
	mark("prompt_toolkit", "tui"), mark("readline/readline.h", "tui"), mark("readline.createinterface", "tui"), mark("linenoise", "tui"),
	mark("document.queryselector", "dom"), mark("document.createelement", "dom"),
	mark("getelementbyid(", "dom"), mark("react-dom", "dom"),
	prefixMark("createwindow", "gui"), prefixMark("dialogbox", "gui"), mark("wm_paint", "gui"),
	mark("qapplication", "gui"), mark("gtk_", "gui"), mark("imgui", "gui"),
	mark("system.windows.forms", "gui"), mark("swiftui", "gui"),
	// Interactive surfaces, routes and demand are independent signals.
	// A CLI parser or a server's HTTP/cache client proves none of them.
	mark("import uikit", "appui"), mark("import appkit", "appui"), mark("uiviewcontroller", "appui"),
	mark("androidx.compose", "appui"), mark("android.app.activity", "appui"), mark("appcompatactivity", "appui"),
	mark("package:flutter/", "appui"), mark("react-native", "appui"), mark("browserwindow(", "appui"),
	mark("qmainwindow", "appui"), mark("qtwidgets", "appui"), mark("tkinter", "appui"),
	mark("microsoft.ui.xaml", "appui"), mark("javafx.scene", "appui"), mark("fyne.io/fyne", "appui"),
	mark("document.addeventlistener(", "appui"), mark("onpointerdown", "appui"), mark("onkeydown", "appui"),
	mark("sdl_pollevent(", "appui"), mark("glfwgetkey(", "appui"), mark("input.getbuttondown(", "appui"),
	mark("react-router", "uipath"), mark("vue-router", "uipath"), mark("@angular/router", "uipath"),
	mark("next/navigation", "uipath"), mark("next/router", "uipath"), mark("next/link", "uipath"),
	mark("@react-navigation/", "uipath"), mark("navigationstack", "uipath"),
	mark("androidx.navigation", "uipath"), mark("navigator.push(", "uipath"), mark("pagingdataadapter", "uipath"),
	mark("react-query", "uipath"), mark("vue-query", "uipath"), mark("svelte-query", "uipath"),
	mark("useinfinitequery(", "uipath"), mark("useswr(", "uipath"),
	mark("usequery(", "uidata"), mark("indexeddb.open(", "uidata"), mark("caches.match(", "uidata"),
	mark("pagingconfig(", "uidata"), mark("urlcache", "uidata"), mark("urlsession.", "uidata"),
	mark("fetch(", "uidata"), mark("axios.get(", "uidata"), mark("http.get(", "uidata"),
	mark("router.prefetch(", "prefetch"), mark("prefetchquery(", "prefetch"), mark("prefetchinfinitequery(", "prefetch"),
	mark("speculationrules", "prefetch"), mark("uicollectionviewdatasourceprefetching", "prefetch"),
	mark("uitableviewdatasourceprefetching", "prefetch"), mark("prefetchdistance", "uidata"),
	// Power, wake-lock, timer-resolution, thermal and periodic-timer APIs.
	prefixMark("iopmassertion", "powerapi"), mark("islowpowermodeenabled", "powerapi"),
	mark("beginactivitywithoptions", "powerapi"), mark("nssupportsautomaticgraphicsswitching", "powerapi"),
	mark("setthreadexecutionstate", "powerapi"), mark("timebeginperiod", "powerapi"),
	prefixMark("process_power_throttling", "powerapi"), mark("powerregistersuspendresumenotification", "powerapi"),
	mark("pr_set_timerslack", "powerapi"), mark("navigator.wakelock", "powerapi"),
	mark("newwakelock(", "powerapi"), mark("ispowersavemode", "powerapi"),
	mark("powerpreference", "powerapi"), mark("systemd-inhibit", "powerapi"),
	mark("time.newticker(", "timerloop"), mark("time.tick(", "timerloop"),
	mark("tokio::time::interval(", "timerloop"), mark("dispatch_source_set_timer(", "timerloop"),
	mark("timerfd_create(", "timerloop"), mark("requestanimationframe(", "timerloop"),
	mark("setinterval(", "timerloop"), mark("qtimer", "timerloop"), mark("nstimer", "timerloop"),
	mark("sys.argv", "cli"), mark("os.args", "cli"), mark("getopt", "cli"), mark("getopt_", "cli"),
	mark("process.argv", "cli"),
	mark("date.now(", "clock"), mark("new date(", "clock"), mark("settimeout(", "clock"),
	mark("setinterval(", "clock"), prefixMark("gettickcount", "clock"), mark("std::chrono", "clock"),
	mark("runtime.goos", "portable"), mark("path/filepath", "portable"),
	mark("os.path", "portable"), mark("pathlib", "portable"),
	mark("#ifdef _win32", "portable"), mark("__linux__", "portable"),
	mark("find_package(", "dependency"), mark("fetchcontent_", "dependency"),
	mark("apt-get ", "dependency"), mark("apk add ", "dependency"), mark("pip install ", "dependency"),
	mark("json.loads", "parse"), mark("json.decode", "parse"), mark("json.unmarshal", "parse"),
	mark("encoding/json", "parse"), mark("serde_json", "parse"), mark("struct.unpack", "parse"),
	mark("json.parse", "parse"), mark("fread(", "parse"), mark("sscanf(", "parse"),
	mark("fgets(", "parse"), mark("getline(", "parse"),
	mark("os.write", "write"), mark("writefile", "write"), mark("write_file", "write"),
	mark("fwrite(", "write"), mark("write_text(", "write"), mark("write_bytes(", "write"),
	mark("fetch(", "httpclient"), mark("requests.", "httpclient"), mark("http.client", "httpclient"),
	mark("http.get", "httpclient"), mark("http.post", "httpclient"), mark("curl", "httpclient"),
	mark("os.getenv", "config"), mark("os.environ", "config"), mark("process.env", "config"),
	mark("getenv(", "config"), mark("env::var", "config"), mark("viper.", "config"),
	mark("export const config", "config"),
	mark("malloc(", "resource"), mark("calloc(", "resource"), mark("fopen(", "resource"),
	prefixMark("createfile", "resource"), mark("globalalloc", "resource"),
	mark("oauth", "personal"), mark("user.email", "personal"), mark("user_email", "personal"),
	mark("analytics", "personal"), mark("telemetry.track", "personal"),
	mark("gettext", "translate"), mark("i18n", "translate"), mark("usetranslation", "translate"),
	mark("backup", "recovery"), mark("restore(", "recovery"), mark("failover", "recovery"),
	mark("numpy", "numeric"), mark("math.", "numeric"), mark("sqrt(", "numeric"),
	mark("floor(", "numeric"), mark("ceil(", "numeric"), mark("sin(", "numeric"), mark("cos(", "numeric"),
	mark("decimal(", "numeric"), mark("round(", "numeric"),
	// Game, graphics and machine-level performance subjects. Every needle is an
	// API, header, engine or tool name that ordinary web and backend code does
	// not spell: no "render(", "canvas", "frame", "tick", "player", "snapshot",
	// "animation" or thread pool, and drawing, not GPU compute, for gpuapi. The
	// kinds below whose needles ordinary code also spells (gamesave, gamesocket,
	// gpuheader, pygame, pygameplay, unitytype, window) count only beside a
	// second piece of evidence. TestGamePerfNeedlesMatchRealCode holds each
	// needle to a line of the code it is meant to find that no other needle of
	// its kind matches.
	prefixMark("vkcmddraw", "gpuapi"), prefixMark("vkcmdbeginrender", "gpuapi"),
	mark("vkqueuepresentkhr", "gpuapi"), mark("vkcreateswapchainkhr", "gpuapi"),
	prefixMark("idxgiswapchain", "gpuapi"), prefixMark("id3d12graphicscommandlist", "gpuapi"),
	prefixMark("id3d11devicecontext", "gpuapi"), mark("mtlrendercommandencoder", "gpuapi"),
	mark("mtlrenderpassdescriptor", "gpuapi"), mark("cametallayer", "gpuapi"), prefixMark("mtkview", "gpuapi"),
	mark("sdl_begingpurenderpass", "gpuapi"), mark("sdl_acquiregpuswapchaintexture", "gpuapi"),
	mark("gpurenderpassencoder", "gpuapi"), mark("gpucanvascontext", "gpuapi"),
	mark("getpreferredcanvasformat", "gpuapi"), prefixMark("wgpu::surface", "gpuapi"), mark("bgfx::", "gpuapi"),
	mark("sg_begin_", "gpuapi"), mark("glcreateshader", "gpuapi"), mark(".createshader(", "gpuapi"),
	prefixMark("glframebuffertexture", "gpuapi"), mark("gl_fragcoord", "gpuapi"), prefixMark(": sv_target", "gpuapi"),
	// OpenGL, Direct3D 11 and 12, Metal and WebGPU programs that draw: loader
	// and context headers only drawing code includes, draw calls, swapchain and
	// pipeline descriptions, and a canvas's WebGPU context.
	mark("glad/glad.h", "gpuapi"), mark("glad/gl.h", "gpuapi"), mark("gl/glew.h", "gpuapi"), mark("gl/gl.h", "gpuapi"),
	mark("opengl/gl3.h", "gpuapi"), mark("gles2/gl2.h", "gpuapi"), mark("gles3/gl3.h", "gpuapi"),
	mark("import metalkit", "gpuapi"), mark("metalkit/metalkit.h", "gpuapi"), mark("org.lwjgl.opengl", "gpuapi"),
	prefixMark("gldrawarrays", "gpuapi"), prefixMark("gldrawelements", "gpuapi"), mark("beginrenderpass(", "gpuapi"),
	mark("getcontext('webgpu')", "gpuapi"), mark("getcontext(\"webgpu\")", "gpuapi"),
	mark("d3d11createdeviceandswapchain", "gpuapi"), prefixMark("dxgi_swap_chain_desc", "gpuapi"),
	mark("d3d11_input_element_desc", "gpuapi"), mark("d3d12_graphics_pipeline_state_desc", "gpuapi"),
	// Graphics API headers that GPU compute and video code include as well: they
	// count as drawing only beside a window library.
	prefixMark("vulkan/vulkan.h", "gpuheader"), mark("d3d11.h", "gpuheader"), mark("d3d12.h", "gpuheader"),
	mark("org.lwjgl.vulkan", "gpuheader"), mark("use ash::", "gpuheader"),
	// 3D and 2D drawing libraries that own the frame and draw it: the web's,
	// and SDL's and SFML's 2D renderers.
	mark("sdl_renderpresent", "drawlib"), mark("sdl_createrenderer", "drawlib"), mark("sdl2::render", "drawlib"),
	mark("sdl3::render", "drawlib"), mark("sf::renderwindow", "drawlib"),
	mark("three.webglrenderer", "drawlib"), mark("new webglrenderer(", "drawlib"), mark("webgpurenderer", "drawlib"),
	mark("three/addons/", "drawlib"), mark("three/examples/jsm/", "drawlib"), mark("pixi.js", "drawlib"),
	mark("@babylonjs/core", "drawlib"), mark("babylon.engine", "drawlib"),
	prefixMark("vkcmdwritetimestamp", "gputiming"), mark("vk_query_type_timestamp", "gputiming"),
	mark("vk_query_type_pipeline_statistics", "gputiming"), prefixMark("vk_khr_performance_query", "gputiming"),
	mark("vkacquireprofilinglockkhr", "gputiming"), mark("d3d12_query_type_timestamp", "gputiming"),
	mark("gl_gpu_disjoint_ext", "gputiming"), mark("glquerycounter", "gputiming"),
	mark("mtlcountersamplebuffer", "gputiming"), mark("resolvequeryset", "gputiming"),
	mark("cudaeventelapsedtime", "gputiming"), mark("hipeventelapsedtime", "gputiming"),
	mark("cueventelapsedtime", "gputiming"), mark("resolve_query_set", "gputiming"),
	mark("features::timestamp_query", "gputiming"), mark("gl_time_elapsed", "gputiming"),
	prefixMark("d3d11_query_timestamp", "gputiming"), mark("gpustarttime", "gputiming"),
	mark("enable_timing=true", "gputiming"),
	mark("vkcreateimage", "gputexture"), mark("sdl_creategputexture", "gputexture"),
	// Block-compressed texture formats: a texture encoder's or a renderer's,
	// since GPU compute does not use them.
	prefixMark("vk_format_bc", "gpublock"), prefixMark("dxgi_format_bc", "gpublock"),
	prefixMark("mtlpixelformatbc", "gpublock"), prefixMark("glcompressedteximage", "gpublock"),
	prefixMark("ktxtexture", "gpublock"),
	mark("stb_image.h", "assetload"), mark("stb_truetype.h", "assetload"), mark("ft2build.h", "assetload"),
	mark("cgltf", "assetload"), mark("tinygltf", "assetload"), mark("assimp", "assetload"),
	mark("tiny_gltf.h", "assetload"), mark("use gltf::", "assetload"), mark("fbxsdk.h", "assetload"),
	mark("ufbx.h", "assetload"), mark("meshoptimizer.h", "assetload"), mark("gltfloader", "assetload"),
	mark("bpy.ops.export_scene", "assetimport"), mark("bpy.ops.export_mesh", "assetimport"),
	mark("bpy.ops.wm.obj_export", "assetimport"), mark("bpy.ops.wm.usd_export", "assetimport"),
	mark("bpy.ops.wm.alembic_export", "assetimport"), mark("bpy.ops.wm.stl_export", "assetimport"),
	mark("bpy.ops.wm.ply_export", "assetimport"),
	mark("assetpostprocessor", "assetimport"), mark("scriptedimporter", "assetimport"),
	mark("editorimportplugin", "assetimport"), mark("public ufactory", "assetimport"),
	mark("aseprite -b", "assetimport"), mark("texturepacker", "assetimport"), mark("gltf-transform", "assetimport"),
	mark("gltfpack", "assetimport"), mark("toktx", "assetimport"), mark("basisu", "assetimport"),
	mark("immintrin.h", "simd"), mark("xmmintrin.h", "simd"), mark("emmintrin.h", "simd"),
	mark("x86intrin.h", "simd"), mark("smmintrin.h", "simd"), mark("tmmintrin.h", "simd"),
	mark("pmmintrin.h", "simd"), mark("nmmintrin.h", "simd"), mark("wmmintrin.h", "simd"),
	// SSE intrinsics by their operation, not the bare _mm_ prefix, which is also
	// a private attribute's name (self._mm_handle, "_mm_id").
	prefixMark("__m128", "simd"), mark("_mm_loadu_", "simd"), mark("_mm_storeu_", "simd"), mark("_mm_set1_", "simd"),
	mark("_mm_setzero_", "simd"), mark("_mm_add_", "simd"), mark("_mm_mul_", "simd"),
	mark("hwy/highway.h", "simd"), mark("xsimd/xsimd.hpp", "simd"),
	mark("simde/x86/", "simd"), mark("simde/arm/", "simd"), prefixMark("cpu.x86.has", "simd"),
	prefixMark("cpu.arm64.has", "simd"),
	// Vector instructions in assembly, Go's spellings (MOVOU, PSHUFB) included,
	// and the CPU feature packages Go code asks.
	prefixMark("vmovdq", "simd"), prefixMark("vmovup", "simd"), prefixMark("vmovap", "simd"), mark("movups", "simd"),
	mark("movupd", "simd"), mark("movou", "simd"), mark("movdqu", "simd"), mark("pshufb", "simd"), mark("vpshufb", "simd"),
	mark("github.com/klauspost/cpuid", "simd"), mark("golang.org/x/sys/cpu", "simd"),
	mark("is_aarch64_feature_detected!", "simd"), mark("jdk.incubator.vector", "simd"), mark("use wide::", "simd"),
	mark("arm_neon.h", "simd"), mark("arm_sve.h", "simd"), mark("wasm_simd128.h", "simd"),
	prefixMark("__m256", "simd"), prefixMark("__m512", "simd"), mark("_mm256_", "simd"), mark("_mm512_", "simd"),
	mark("vld1q_", "simd"), mark("float32x4_t", "simd"), mark("@vector(", "simd"), mark("@reduce(", "simd"),
	mark("std.simd", "simd"), mark("std::simd", "simd"), mark("std::experimental::simd", "simd"),
	prefixMark("core::arch::x86", "simd"), prefixMark("std::arch::x86", "simd"),
	mark("core::arch::aarch64", "simd"), mark("std::arch::aarch64", "simd"),
	mark("core::arch::wasm32", "simd"), mark("std::arch::wasm32", "simd"), mark("portable_simd", "simd"),
	mark("system.runtime.intrinsics", "simd"), mark("vector128<", "simd"), mark("vector256<", "simd"),
	mark("__builtin_cpu_supports", "simd"), mark("is_x86_feature_detected!", "simd"),
	mark("#pragma omp simd", "simd"),
	// Per-function vector targets and float modes the scalar spelling never
	// names: a GCC pragma or attribute, a Rust target_feature, a Zig float
	// mode. Each compiles one function at a wider level or under fast math
	// while the rest of the tree stays scalar, which is simd-review's
	// float-bit question in its smallest form.
	mark("#pragma gcc target", "simd"), mark("__attribute__((target(", "simd"),
	mark("target_feature(", "simd"), mark("@setfloatmode(", "simd"),
	mark("simde/simde-", "simd"), mark("float16x8_t", "simd"), mark("float64x2_t", "simd"),
	mark("int8x16_t", "simd"), mark("uint32x4_t", "simd"),
	// Release flags that pick an instruction set. A tree that spells one in its
	// build file and no intrinsic anywhere still ships a level: the binary
	// faults or fuses differently off that level, which is the shipped-level
	// question simd-review owns. Spelled lowercase as build files spell them;
	// the head is folded before the search. A Makefile assignment
	// (`GOAMD64 := v3`) spells the level without `=` adjoining the name, so
	// the spaced `:=`, `=`, `?=`, and `+=` forms and the tight `:=` form are
	// listed beside the `=` form; a YAML workflow spells `GOAMD64: v3`.
	mark("-march=", "simd"), mark("-mcpu=", "simd"), prefixMark("-mavx", "simd"),
	prefixMark("-msse", "simd"), mark("-mfma", "simd"), mark("target-cpu=", "simd"),
	mark("goamd64=", "simd"), mark("goarm64=", "simd"),
	prefixMark("goamd64 := v", "simd"), prefixMark("goarm64 := v", "simd"),
	prefixMark("goamd64:=v", "simd"), prefixMark("goarm64:=v", "simd"),
	prefixMark("goamd64 = v", "simd"), prefixMark("goarm64 = v", "simd"),
	prefixMark("goamd64 ?= v", "simd"), prefixMark("goarm64 ?= v", "simd"),
	prefixMark("goamd64 += v", "simd"), prefixMark("goarm64 += v", "simd"),
	prefixMark("goamd64: v", "simd"), prefixMark("goarm64: v", "simd"),
	// A window library and its event pump are no evidence of a frame budget by
	// themselves (an image viewer has both); the rule pairs them with a second
	// piece of evidence. An audio callback has a deadline by construction.
	mark("glfw/glfw3.h", "window"), mark("use winit", "window"), mark("glfwpollevents", "window"), mark("sdl_pollevent", "window"),
	mark("sdl_gl_swapwindow", "window"), mark("sdl.h", "window"), mark("sfml/graphics.hpp", "window"),
	mark("sfml/window.hpp", "window"), mark("allegro5/allegro.h", "window"), mark("use sdl2::", "window"),
	mark("use sdl3::", "window"), mark("org.lwjgl.glfw", "window"), mark("github.com/go-gl/glfw", "window"),
	mark("sdl_appiterate", "window"), mark("glfwswapbuffers", "window"),
	mark("portaudio.h", "audiocallback"), mark("juce::audioprocessor", "audiocallback"),
	mark("miniaudio.h", "audiocallback"), mark("jack/jack.h", "audiocallback"), mark("rtaudio.h", "audiocallback"),
	mark("use cpal", "audiocallback"), mark("audioworkletprocessor", "audiocallback"), mark("clap/clap.h", "audiocallback"),
	mark("nih_plug", "audiocallback"), prefixMark("sdl_openaudiodevice", "audiocallback"),
	mark("audiounitrender", "audiocallback"), prefixMark("aaudiostream", "audiocallback"), mark("oboe/oboe.h", "audiocallback"),
	// Unity's type names are what every Unity asset reader and ripper spells
	// too, in any language: they count as game code beside C# sources.
	mark("monobehaviour", "unitytype"), mark("scriptableobject", "unitytype"), mark("dontdestroyonload", "unitytype"),
	mark("playerprefs", "unitytype"),
	mark("using unityengine", "gameengine"), mark("using godot;", "gameengine"), mark("uclass(", "gameengine"), mark("ugameinstance", "gameengine"),
	mark("agamemodebase", "gameengine"), mark("usavegame", "gameengine"), mark("love.load", "gameengine"),
	mark("com.badlogic.gdx", "gameengine"), mark("github.com/hajimehoshi/ebiten", "gameengine"),
	mark("package:flame", "gameengine"), mark("macroquad", "gameengine"), mark("ggez", "gameengine"),
	mark("microsoft.xna.framework", "gameengine"), mark("monogame", "gameengine"),
	mark("bevy::prelude", "gameengine"), mark("raylib.h", "gameengine"), mark("phaser.game", "gameengine"),
	mark("phaser.scene", "gameengine"), mark("cocos2d", "gameengine"),
	mark("github.com/gen2brain/raylib-go", "gameengine"), mark("use raylib::", "gameengine"), mark("pyray", "gameengine"),
	mark("com.jme3", "gameengine"), mark("import spritekit", "gameengine"), mark("@import(\"raylib\")", "gameengine"),
	mark("using raylib_cs", "gameengine"),
	// Ordinary words in a sports feed or a chess service; the rule needs game
	// engine code, a frame loop or a window library beside them.
	prefixMark("savegame", "gamesave"), prefixMark("loadgame", "gamesave"), mark("save_game", "gamesave"),
	mark("load_game", "gamesave"),
	mark("fixedupdate", "gameloop"), mark("_physics_process", "gameloop"), mark("_physicsprocess", "gameloop"),
	mark("physics_ticks_per_second", "gameloop"), mark("max_physics_steps_per_frame", "gameloop"),
	mark("time.fixeddeltatime", "gameloop"), mark("get_process_delta_time", "gameloop"),
	mark("gdx.graphics.getdeltatime", "gameloop"),
	mark("love.update", "gameloop"), mark("time<fixed>", "gameloop"),
	// A pygame window and clock are also how a reinforcement-learning
	// environment renders; player input, sprites, loaded images or sound
	// beside them make a game. pg is pygame's common alias.
	mark("pygame.time.clock", "pygame"), mark("pygame.display.set_mode", "pygame"), mark("pygame.display.flip", "pygame"),
	mark("pg.display.set_mode", "pygame"), mark("pg.time.clock", "pygame"),
	mark("pygame.keydown", "pygameplay"), mark("pygame.key.get_pressed", "pygameplay"), mark("pygame.sprite.", "pygameplay"),
	mark("pygame.mouse.get_pressed", "pygameplay"), prefixMark("pygame.k_", "pygameplay"),
	mark("pygame.mousebuttondown", "pygameplay"), mark("pygame.keyup", "pygameplay"), mark("pygame.image.load", "pygameplay"),
	mark("pygame.mixer.", "pygameplay"), mark("pygame.joystick.", "pygameplay"), mark("pg.key.get_pressed", "pygameplay"),
	mark("pg.sprite.", "pygameplay"), mark("pg.keydown", "pygameplay"), mark("pg.image.load", "pygameplay"),
	mark("enet_host_create", "netgame"), mark("enet_peer_send", "netgame"),
	prefixMark("isteamnetworking", "netgame"), mark("steamnetworkingsockets", "netgame"),
	mark("yojimbo", "netgame"), mark("netcode_client_create", "netgame"), prefixMark("raknet", "netgame"),
	mark("slikenet", "netgame"), mark("litenetlib", "netgame"), mark("lidgren", "netgame"),
	mark("using riptide;", "netgame"), mark("use renet", "netgame"), mark("bevy_replicon", "netgame"),
	mark("use lightyear", "netgame"), mark("naia_", "netgame"), mark("colyseus", "netgame"),
	mark("heroiclabs", "netgame"), prefixMark("ggpo", "netgame"), mark("ggrs", "netgame"),
	mark("use backroll", "netgame"),
	mark("doreplifetime", "netgame"), mark("getlifetimereplicatedprops", "netgame"),
	mark("replicatedusing", "netgame"), mark("uproperty(replicated", "netgame"),
	mark("enetmultiplayerpeer", "netgame"), mark("multiplayersynchronizer", "netgame"),
	mark("multiplayerspawner", "netgame"), mark("get_remote_sender_id", "netgame"),
	mark("getremotesenderid", "netgame"), mark("unity.netcode", "netgame"), mark("networkvariable<", "netgame"),
	mark("[serverrpc]", "netgame"), mark("[clientrpc]", "netgame"), mark("[syncvar]", "netgame"),
	mark("using mirror;", "netgame"), mark("fishnet.object", "netgame"), mark("photon.pun", "netgame"),
	mark("ufunction(server", "netgame"), mark("ufunction(client", "netgame"), mark("ufunction(netmulticast", "netgame"),
	// Sockets and RPCs that a web app or a service uses as well: they count as
	// game messages only beside game code, a frame loop or an engine project.
	mark("socket.io", "gamesocket"), prefixMark("websocket", "gamesocket"), mark("net.listenudp", "gamesocket"),
	mark("udpclient", "gamesocket"), mark("packetpeerudp", "gamesocket"), mark("sendto(", "gamesocket"),
	mark("recvfrom(", "gamesocket"), mark("@rpc", "gamesocket"),
	mark("uaniminstance", "skeletal"), mark("uanimmontage", "skeletal"),
	prefixMark("uanimnotify", "skeletal"), mark("montage_play", "skeletal"), mark("onmontageended", "skeletal"),
	mark("visibilitybasedanimtickoption", "skeletal"), mark("using rootmotion.", "skeletal"),
	mark("applyrootmotion", "skeletal"), mark("animatorstateinfo", "skeletal"),
	mark("getcurrentanimatorstateinfo", "skeletal"), mark("onanimatormove", "skeletal"),
	prefixMark("animationnodestatemachine", "skeletal"), mark("bevy::animation", "skeletal"),
	// The Spine runtime by its headers and namespaces: a type named Spine (an
	// EPUB reading order, a book binding) is not it.
	mark("spine/spine.h", "skeletal"), prefixMark("spine::skeleton", "skeletal"),
	prefixMark("spine::animationstate", "skeletal"), mark("spine.unity", "skeletal"),
	mark("com.esotericsoftware.spine", "skeletal"), mark("@esotericsoftware/spine", "skeletal"), mark("dragonbones", "skeletal"),
	mark("inversebindmatrices", "skeletal"), mark("ozz::animation", "skeletal"),
	mark("ozz/animation", "skeletal"), mark("cgltf_animation", "skeletal"),
	mark("tinygltf::animation", "skeletal"),
	mark("*testing.b)", "benchmark"), mark("criterion_group!", "benchmark"),
	mark("criterion_main!", "benchmark"), mark("use criterion", "benchmark"), mark("#[bench]", "benchmark"),
	mark("test::bencher", "benchmark"), mark("benchmark/benchmark.h", "benchmark"),
	mark("benchmark::state", "benchmark"), mark("org.openjdk.jmh", "benchmark"),
	mark("using benchmarkdotnet", "benchmark"), prefixMark("donotoptimize", "benchmark"),
	mark("pytest_benchmark", "benchmark"), mark("pytest-benchmark", "benchmark"), mark("@pytest.mark.benchmark", "benchmark"),
	mark("benchmark.pedantic(", "benchmark"), mark("(benchmark):", "benchmark"), mark("k6/http", "benchmark"),
	mark("from locust", "benchmark"), mark("nanobench.h", "benchmark"), mark("mitata", "benchmark"),
	mark("tinybench", "benchmark"),
	// hyperfine with an argument: the bare word is also a physics term.
	mark("hyperfine -", "benchmark"), mark("hyperfine '", "benchmark"), mark("hyperfine \"", "benchmark"),
}

// Built-in mark metadata and default Aho–Corasick automata computed once at
// init: assigning each built-in says kind a dense ID (1..128) lets
// markFoundBucketed track satisfied kinds in a persistent [2]uint64 bitset
// instead of querying s.mark per needle or rebuilding the mask per file head.
var (
	builtinKindID         map[string]uint8
	builtinKindCounted    [2]uint64
	clientKinds           [2]uint64
	defaultWantedBuckets  markBuckets
	defaultInTestsBuckets markBuckets
	emptyMarkBuckets      markBuckets
)

func kindBit(id uint8) (word uint8, bit uint64) {
	id--
	return id >> 6, uint64(1) << (id & 63)
}

func init() {
	builtinKindID = make(map[string]uint8, 64)
	var nextID uint8
	for i := range marks {
		says := marks[i].says
		id, ok := builtinKindID[says]
		if !ok {
			if nextID >= 128 {
				panic("evidence: more than 128 built-in mark kinds")
			}
			nextID++
			id = nextID
			builtinKindID[says] = id
			w, b := kindBit(id)
			if countedKinds[says] {
				builtinKindCounted[w] |= b
			}
			switch says {
			case "appui", "uipath", "uidata", "prefetch", "powerapi", "timerloop":
				clientKinds[w] |= b
			}
		}
		marks[i].kindID = id
	}
	defaultWantedBuckets = compileMarkBuckets(marks)
	defaultInTestsBuckets = compileMarkBuckets(withoutProgramKinds(marks))
}

// signals is what one pass over a tree found. Counts, not booleans: how much
// of a thing there is decides whether its reviews are worth proposing.
type signals struct {
	files     int
	source    int
	ext       map[string]int
	name      map[string]bool
	path      map[string]bool
	mark      map[string]int
	satisfied [2]uint64      // built-in kinds already satisfied (uncounted >0, counted >=langMinFiles)
	hot       map[string]int // extension to files changed inside the churn window
	churn     bool           // the repository reported recent commits
	tests     bool
	goTests   bool // a Go module outside fixtures supplies the native runner
	rustTests bool // a Rust crate outside fixtures supplies the native runner
	// Engine project files outside test, fixture, example, sample, demo and
	// external trees: a project root marker, and how many scene and content
	// files there are.
	engineRoot    bool
	engineContent int
	// own is ext for the files outside those trees and outside template
	// trees: what the shader, texture and art rules count, so a shader
	// parser's fixtures are not the repository's shaders.
	own map[string]int
	// carriedSource is how many of the source files sit in a carried tree
	// (examples, samples, demos, templates, external). When all of them do,
	// what the repository carries is its program.
	carriedSource int
	// ruleCache memoizes the pure predicates the rule table asks several
	// times over one scanned (immutable) signals value: shaderSources and
	// everything built on it (drawsFrames, assetFiles), hasBenchmarks, whose
	// fallback walks every file name, and the "-review.md" / "_ske.json" name
	// scans. Keyed by the predicate, emptied only by starting a new scan, so a
	// stale entry can never answer for a different tree. The pointers are
	// shared by owned() copies, whose ext differs but whose name/path/mark
	// memo inputs are the same.
	rules *ruleCache
}

// setMark records a presence mark and keeps s.satisfied in sync for built-in
// kinds so peek never has to rebuild the bitset from s.mark per file head.
func (s *signals) setMark(k string) {
	s.mark[k] = 1
	if id := builtinKindID[k]; id != 0 {
		w, b := kindBit(id)
		if builtinKindCounted[w]&b == 0 {
			s.satisfied[w] |= b
		}
	}
}

// syncSatisfied populates s.satisfied from s.mark for callers (tests, fuzzers)
// that construct s.mark directly before calling markFound.
func (s *signals) syncSatisfied() {
	for k, v := range s.mark {
		if v <= 0 {
			continue
		}
		if id := builtinKindID[k]; id != 0 {
			w, b := kindBit(id)
			if builtinKindCounted[w]&b == 0 || v >= langMinFiles {
				s.satisfied[w] |= b
			}
		}
	}
}

type memoBool struct{ set, val bool }

func (m *memoBool) get(fn func() bool) bool {
	if !m.set {
		m.val = fn()
		m.set = true
	}
	return m.val
}

type ruleCache struct {
	bench, benchName, specsName, ske, promptFiles, cfg, draws, interactive memoBool
	shaderSet                                                              bool
	shaderVal                                                              float64
}

func (s signals) memo(slot func(*ruleCache) *memoBool, fn func() bool) bool {
	if s.rules == nil {
		return fn()
	}
	return slot(s.rules).get(fn)
}

func (s signals) anyNameFunc(slot func(*ruleCache) *memoBool, match func(string) bool) bool {
	return s.memo(slot, func() bool {
		for name := range s.name {
			if match(name) {
				return true
			}
		}
		return false
	})
}

// owned counts the project's own UI, shader, texture and art files.
func (s signals) owned() signals {
	s.ext = s.own
	return s
}

// countsProgram reports whether a file's head can establish a game, graphics
// or machine-level kind: not when it is data a test or fixture reads or a
// project the repository carries, unless every source file of the tree sits in
// carried trees, which makes them the program (a tutorial or game-jam
// repository of games under examples/).
func (s *signals) countsProgram(rel string) bool {
	return s.countsProgramFolded(rel, foldKey(filepath.ToSlash(rel)))
}

// countsProgramFolded is countsProgram over an already-folded path, so
// peek folds the path once instead of once per helper.
func (s *signals) countsProgramFolded(rel, lower string) bool {
	return s.countsProgramKinded(classifyPath(rel, lower))
}

func (s *signals) countsProgramKinded(k pathKinds) bool {
	return !(k.fixture || k.carried || !k.named && k.inTestDir) || k.carried && s.source > 0 && s.carriedSource == s.source
}

func (s signals) count(exts ...string) int {
	n := 0
	for _, e := range exts {
		v := s.ext[e]
		// Saturate like the summary tallies do: two shares at MaxInt
		// would wrap negative and read a present language as absent.
		// Counts are never negative here, so a negative addend (only a
		// hand-built signal) is skipped rather than shrunk below zero.
		if v <= 0 {
			continue
		}
		if n > math.MaxInt-v {
			return math.MaxInt
		}
		n += v
	}
	return n
}

func (s signals) anyName(names ...string) bool {
	for _, n := range names {
		if s.name[n] {
			return true
		}
	}
	return false
}

func (s signals) anyPath(frags ...string) bool {
	for _, f := range frags {
		if s.path[f] {
			return true
		}
	}
	return false
}

func (s signals) anyMark(keys ...string) bool {
	for _, k := range keys {
		if s.mark[k] > 0 {
			return true
		}
	}
	return false
}

// liveness scales an observation by whether those files are still being
// edited. Without commit history every area is equally plausible, so the
// scaling is skipped rather than guessed.
func (s signals) liveness(exts ...string) float64 {
	if !s.churn {
		return 1
	}
	for _, e := range exts {
		if s.hot[e] > 0 {
			return churnBonus
		}
	}
	return churnDormant
}

// rule maps one observation about a tree to the reviews it justifies. The
// reason is what the run prints, so it names the evidence, never the verdict.
type rule struct {
	reason  string
	weight  float64
	when    func(signals) float64 // 0 when the rule does not apply
	reviews []string
}

// present turns a yes-or-no observation into a rule condition.
func present(fn func(signals) bool) func(signals) float64 {
	return func(s signals) float64 {
		if fn(s) {
			return 1
		}
		return 0
	}
}

// absent fires when an observation is missing from a tree that has code in it.
// Only reviews which can act on that gap use it: documentation can be added,
// but a test-quality review needs existing tests, not their absence.
func absent(fn func(signals) bool) func(signals) float64 {
	return func(s signals) float64 {
		if s.source > 0 && !fn(s) {
			return 1
		}
		return 0
	}
}

func hasMark(keys ...string) func(signals) float64 {
	return present(func(s signals) bool { return s.anyMark(keys...) })
}

func hasName(names ...string) func(signals) float64 {
	return present(func(s signals) bool { return s.anyName(names...) })
}

// lang fires when a language has real presence in the tree, scaled by whether
// its files are still being edited.
func lang(exts ...string) func(signals) float64 {
	return func(s signals) float64 {
		n := s.count(exts...)
		if n == 0 {
			return 0
		}
		// Compare in integers: n/files >= 1/20 exactly, with no float
		// rounding at the boundary. Float happened to agree at reachable
		// counts, but the integer form cannot land a hair below 0.05.
		// The share is asked as a ceiling division, not n*20 against the
		// total: the product wraps negative past MaxInt/20, where the
		// division cannot overflow at any count.
		if n < langMinFiles && n < twentiethOf(max(s.files, 1)) {
			return 0
		}
		return s.liveness(exts...)
	}
}

// The predicates shared by a presence rule and its absence counterpart, so the
// two can never drift apart.
var (
	hasTests = func(s signals) bool {
		return s.tests || s.anyPath("test", "tests", "spec", "__tests__") || s.anyName("conftest.py")
	}
	hasDocs = func(s signals) bool {
		// Presence, not the sum: the addition wraps negative at MaxInt.
		return s.ext[".md"] > 0 || s.ext[".rst"] > 0 || s.ext[".adoc"] > 0
	}
	hasCI = func(s signals) bool {
		return s.anyPath(".github/workflows", ".gitlab-ci.yml") ||
			s.anyName(".gitlab-ci.yml", ".drone.yml", "jenkinsfile")
	}
	hasLinter = func(s signals) bool {
		return s.anyName(".eslintrc", ".eslintrc.json", "eslint.config.js", ".oxlintrc.json",
			".golangci.yml", ".golangci.yaml", "ruff.toml", ".ruff.toml", "clippy.toml",
			".clang-tidy", ".clang-format", ".editorconfig", "setup.cfg", ".flake8")
	}
)

// hasWeb is a language rule, not a predicate: a tree with no frontend in it is
// not evidence for anything, so it has no absence counterpart to share.
var hasWeb = lang(".html", ".css", ".scss", ".jsx", ".tsx", ".vue", ".svelte")

// Shader presence is a language rule: one stray file is not a renderer. The
// short shader extensions (.comp, .fx, .spv, .vs, .fs) and .geom, .vsh and
// .fsh also name other formats and are left out; a renderer that has them has
// one of these or a drawing call as well. .frag counts beside a .vert, since
// the pair names nothing but a vertex and a fragment shader.
var (
	shaderExts     = []string{".glsl", ".hlsl", ".hlsli", ".wgsl", ".metal", ".vert", ".tesc", ".tese", ".slang"}
	shaderPairExts = append(slices.Clone(shaderExts), ".frag")
)

func shaderSources(s signals) float64 {
	if s.rules != nil && s.rules.shaderSet {
		return s.rules.shaderVal
	}
	o := s.owned()
	var out float64
	if o.ext[".vert"] > 0 {
		out = lang(shaderPairExts...)(o)
	} else {
		out = lang(shaderExts...)(o)
	}
	if s.rules != nil {
		s.rules.shaderSet = true
		s.rules.shaderVal = out
	}
	return out
}

// nativeExts are the languages a window library's frame loop runs native code
// in.
var nativeExts = []string{".c", ".cc", ".cpp", ".cxx", ".rs", ".zig", ".swift"}

// buildExts are the languages whose build a developer waits on beside a build
// system: native code, Objective-C++, the JVM and .NET. .m is also MATLAB, so
// it counts only beside an Xcode project; .fs is also a GLSL fragment shader,
// so F# counts only beside an F# project.
var (
	buildExts      = []string{".c", ".cc", ".cpp", ".cxx", ".rs", ".zig", ".swift", ".mm", ".java", ".kt", ".scala", ".cs"}
	xcodeBuildExts = append(slices.Clone(buildExts), ".m")
)

// buildSizeMin is how many compiled source files a tree needs before its build
// is one someone waits on: a three-file CMake program builds in seconds. Go's
// floor is higher, since a Go module of a few dozen files builds in seconds
// too.
const (
	buildSizeMin   = 30
	buildSizeMinGo = 200
)

func isBenchFileName(name string) bool {
	return name == "bench_test.go" || strings.HasSuffix(name, "_bench_test.go") || name == "benchmark_test.go" ||
		name == "benchmarks_test.go" || strings.HasSuffix(name, "_benchmark_test.go") || strings.HasSuffix(name, "_bench.rs") ||
		strings.HasSuffix(name, "_benchmark.py") || strings.HasSuffix(name, ".bench.ts") ||
		strings.HasSuffix(name, ".bench.js") || strings.HasPrefix(name, "bench_") && strings.HasSuffix(name, ".py")
}

func isSpecFileName(name string) bool {
	return strings.HasPrefix(name, "adr-") || strings.HasPrefix(name, "rfc-") ||
		strings.HasSuffix(name, "-adr.md") || strings.HasSuffix(name, ".prd.md") || name == "requirements.md"
}

// Component files count outside tests and examples. A stylesheet or a
// static page by itself says nothing about input handling.
func interactiveUI(s signals) bool {
	return s.memo(func(r *ruleCache) *memoBool { return &r.interactive }, func() bool {
		return s.anyMark("tui", "gui", "dom", "appui", "uipath") ||
			s.owned().count(".xaml", ".qml", ".storyboard", ".xib", ".tsx", ".jsx", ".vue", ".svelte") > 0
	})
}

// The predicates several rules share.
var (
	// hasBenchmarks is a benchmark suite: its directory, a benchmark source's
	// own file name, or a benchmark harness in a file head.
	hasBenchmarks = func(s signals) bool {
		return s.memo(func(r *ruleCache) *memoBool { return &r.bench }, func() bool {
			return s.anyPath("bench", "benches", "benchmark", "benchmarks") ||
				s.anyName("asv.conf.json", "locustfile.py") || s.anyMark("benchmark") ||
				s.anyNameFunc(func(r *ruleCache) *memoBool { return &r.benchName }, isBenchFileName)
		})
	}
	// hasEngineProject is a Godot, Unity, Unreal, GameMaker or Defold
	// project: the engine owns the loop and the frame, the project owns its
	// rules, scenes, assets and clips. A root marker counts alone; scene and
	// content files count at three, since one is as often a sample another
	// tool reads. record leaves out both kinds under test, fixture, example,
	// sample, demo, template and external trees.
	hasEngineProject = func(s signals) bool {
		return s.engineRoot || s.engineContent >= langMinFiles
	}
	// drawCalls is the repository's own drawing: a draw, present or pipeline
	// call, or a graphics API header that compute code includes too, beside a
	// window library.
	drawCalls = func(s signals) bool {
		return s.anyMark("gpuapi") || s.anyMark("gpuheader") && s.anyMark("window")
	}
	// engineFiles is a counted kind in three files, or in a twentieth of the
	// source files: one stray script kept as evidence in a host of many files
	// is not the repository's game.
	engineFiles = func(s signals, kind string) bool {
		n := s.mark[kind]
		return n > 0 && (n >= langMinFiles || n >= twentiethOf(max(s.source, 1)))
	}
	// gameCode is game engine or framework code, Unity's type names beside C#
	// sources, or a pygame window beside player input, sprites, images or
	// sound.
	gameCode = func(s signals) bool {
		return engineFiles(s, "gameengine") || s.count(".cs") >= langMinFiles && engineFiles(s, "unitytype") ||
			s.anyMark("pygame") && s.anyMark("pygameplay")
	}
	// drawsFrames is the second piece of evidence that makes an asset file or
	// an asset loader a renderer's: drawing code, a drawing library, shader
	// sources, an engine project, or game code.
	drawsFrames = func(s signals) bool {
		return s.memo(func(r *ruleCache) *memoBool { return &r.draws }, func() bool {
			return drawCalls(s) || s.anyMark("drawlib") || shaderSources(s) > 0 || hasEngineProject(s) || gameCode(s)
		})
	}
	// assetFiles holds files of these extensions in real numbers, or one
	// beside a second piece of evidence: a single .blend or .aseprite is as
	// often a data file of another trade.
	assetFiles = func(s signals, also bool, exts ...string) bool {
		n := s.owned().count(exts...)
		return n >= langMinFiles || n > 0 && (also || drawsFrames(s))
	}
	// hasGate is a check that runs before code is shared: a CI system's
	// definitions or a tracked pre-push or pre-commit hook. Its own predicate,
	// wider than hasCI, which other reviews read.
	hasGate = func(s signals) bool {
		return hasCI(s) ||
			s.anyName(".travis.yml", "azure-pipelines.yml", "bitbucket-pipelines.yml", ".cirrus.yml", "appveyor.yml",
				".appveyor.yml", ".woodpecker.yml", ".pre-commit-config.yaml", "lefthook.yml", ".lefthook.yml",
				"lefthook.yaml", "pre-push") ||
			s.anyPath(".forgejo/workflows", ".gitea/workflows", ".circleci", ".buildkite", ".woodpecker", ".husky", ".githooks")
	}
	// hasBuildSystem is a build tool's own file. Bazel's BUILD and WORKSPACE
	// are ordinary names alone and count as a pair.
	hasBuildSystem = func(s signals) bool {
		return s.anyName("makefile", "gnumakefile", "cmakelists.txt", "meson.build", "build.ninja", "build.zig",
			"cargo.toml", "package.swift", "build.bazel", "module.bazel", "workspace.bazel", "build.gradle",
			"build.gradle.kts", "pom.xml", "build.sbt", "project.pbxproj", "go.mod") ||
			s.anyName("build") && s.anyName("workspace") || s.count(".vcxproj", ".sln", ".csproj", ".fsproj") > 0
	}
)

var fastRules = []rule{
	// Every tree with code in it gets these: any code can be wrong, wasteful,
	// padded, sloppily typed, or carrying a vulnerability.
	{"source files to read", weightNormal, present(func(s signals) bool { return s.source > 0 }),
		[]string{"code-review", "sec-review", "minimalism-review", "slop-review",
			"lint-review", "perfectionism-review", "error-review", "perf-review"}},
	{"a documented or tested program", weightNormal, present(func(s signals) bool {
		return s.source > 0 && (hasDocs(s) || hasTests(s) || s.anyMark("cli"))
	}), []string{"functionality-review"}},
	{"a test suite", weightNormal, present(hasTests), []string{"test-review"}},
	{"production code with a test runner and contract evidence", weightStrong, present(func(s signals) bool {
		return s.anyMark("test_production") && s.anyMark("test_runner") && (hasDocs(s) || s.anyMark("test_contract"))
	}), []string{"tdd-review"}},
	{"no tests in the source tree", weightStrong, present(func(s signals) bool {
		return s.source > 0 && !hasTests(s)
	}), []string{"test-review"}},
	{"documentation", weightNormal, present(hasDocs), []string{"doc-review"}},
	{"prose to read", weightNormal, present(hasDocs), []string{"slop-review"}},
	{"no documentation in the tree", weightStrong, absent(hasDocs),
		[]string{"doc-review"}},
	{"CI workflows", weightNormal, present(hasCI), []string{"infra-review", "build-review"}},
	{"a linter configuration", weightNormal, present(hasLinter), []string{"lint-review"}},
	{"a Dockerfile or compose file", weightStrong, hasName("dockerfile", "containerfile", "docker-compose.yml", "compose.yaml", "compose.yml"),
		[]string{"infra-review", "pkg-review", "threat-review", "build-review"}},
	{"infrastructure as code", weightStrong, present(func(s signals) bool {
		return s.count(".tf", ".tfvars") > 0 || s.anyName("ansible.cfg", "playbook.yml") ||
			s.anyPath("charts", "manifests", "kustomization.yaml")
	}), []string{"infra-review"}},
	{"Kubernetes manifests or kustomize files", weightStrong, present(func(s signals) bool {
		return s.anyName("kustomization.yaml", "kustomization.yml") ||
			s.anyPath("manifests", "overlays")
	}), []string{"k8s-review", "container-review"}},
	{"a GitOps delivery layer", weightStrong, present(func(s signals) bool {
		return s.anyPath("flux-system", "argocd") ||
			s.anyName("gotk-components.yaml", "gotk-sync.yaml", "application.yaml", "applicationset.yaml", "helmrelease.yaml")
	}), []string{"gitops-review", "k8s-review", "dr-review"}},
	{"a Helm chart", weightStrong, present(func(s signals) bool {
		return s.anyName("chart.yaml") || s.anyPath("charts")
	}), []string{"helm-review", "container-review"}},
	{"a build system", weightNormal, present(func(s signals) bool {
		return s.anyName("makefile", "justfile", "cmakelists.txt", "meson.build", "build.gradle", "build.gradle.kts", "pom.xml", "build.zig", "go.mod", "cargo.toml") || s.count(".csproj", ".vcxproj", ".sln") > 0
	}), []string{"build-review"}},
	{"shell scripts", weightNormal, lang(".sh", ".bash", ".zsh"),
		[]string{"compat-review", "idempotency-review"}},
	{"a Go module", weightNormal, hasName("go.mod"), []string{"error-review", "deps-review"}},
	{"a Rust crate", weightNormal, hasName("cargo.toml"), []string{"resource-review", "deps-review"}},
	{"C or C++ sources", weightNormal, lang(".c", ".cc", ".cpp", ".cxx", ".h", ".hpp"), []string{"build-review"}},
	{"portability-sensitive source", weightStrong, hasMark("portable"), []string{"compat-review"}},
	{"a Python package", weightNormal, hasName("pyproject.toml", "requirements.txt", "setup.py"),
		[]string{"deps-review", "error-review"}},
	{"a JavaScript or TypeScript package", weightNormal, hasName("package.json"),
		[]string{"deps-review", "dx-review", "build-review"}},
	{"dependency manifests", weightNormal, hasName("build.zig.zon", "vcpkg.json", "conanfile.py", "conanfile.txt", "composer.json", "gemfile", "pom.xml", "build.gradle", "build.gradle.kts"),
		[]string{"deps-review"}},
	{"a web frontend", weightNormal, hasWeb,
		[]string{"ux-review", "a11y-review", "uislop-review", "webperf-review", "design-review"}},
	{"mobile sources", weightNormal, lang(".swift", ".kt", ".dart"), []string{"mobile-review"}},
	{"SQL or migrations", weightNormal, present(func(s signals) bool {
		return s.count(".sql") > 0 || s.anyPath("migrations", "migrate")
	}), []string{"db-review", "dr-review"}},
	{"DDD model building blocks in source", weightStrong, hasMark("ddd_model"), []string{"ddd-review"}},
	{"guarded domain operations in source", weightStrong, hasMark("ddd_behavior"), []string{"ddd-review"}},
	{"an API description", weightStrong, present(func(s signals) bool {
		return s.anyName("openapi.yaml", "openapi.json", "swagger.yaml", "schema.graphql") ||
			s.count(".proto") > 0
	}), []string{"api-review", "compat-review"}},
	{"configuration files", weightWeak, present(func(s signals) bool {
		return s.anyNameFunc(func(r *ruleCache) *memoBool { return &r.cfg }, func(n string) bool { return strings.HasSuffix(n, ".cfg") && n != "setup.cfg" }) ||
			s.count(".ini", ".conf") > 0 || s.anyName(".env.example", "config.yaml", "config.yml", "config.toml") || s.anyMark("config")
	}), []string{"config-review"}},
	{"translation files", weightStrong, present(func(s signals) bool {
		return s.count(".po", ".pot") > 0 || s.anyPath("locale", "locales", "i18n", "translations")
	}), []string{"i18n-review"}},
	{"agent instruction files", weightStrong, hasName("claude.md", "agents.md", ".cursorrules", ".windsurfrules", "copilot-instructions.md"),
		[]string{"agentrules-review"}},
	{"review prompts or prompt templates", weightStrong, present(func(s signals) bool {
		return s.anyNameFunc(func(r *ruleCache) *memoBool { return &r.promptFiles }, func(n string) bool { return strings.HasSuffix(n, "-review.md") }) ||
			s.anyPath("prompts")
	}), []string{"prompt-review"}},
	{"skill definitions", weightStrong, present(func(s signals) bool {
		return s.anyName("skill.md") || s.anyPath(".claude/skills", ".agents/skills", ".claude/commands")
	}), []string{"skills-review"}},
	{"a packaged or released artifact", weightNormal, present(func(s signals) bool {
		return s.anyName("changelog.md", "pkgbuild", "debian") || s.count(".spec") > 0 || s.anyMark("release")
	}), []string{"release-review"}},
	{"packaging definitions", weightStrong, present(func(s signals) bool {
		return s.anyName("pkgbuild", "setup.py", "manifest.in", "control", "flatpak.json", "snapcraft.yaml") || s.count(".spec") > 0 || s.anyPath("debian") || s.anyMark("package")
	}), []string{"pkg-review"}},
	{"a public API surface", weightWeak, present(func(s signals) bool {
		// Two cases, and they are not one: a review prompt may declare the
		// mark itself, while an unmarked tree is judged by whether a
		// library-shaped directory holds a library-shaped entry point.
		// Go binds && tighter than ||, so the parentheses are what say which
		// of the two this is.
		return s.anyMark("library") ||
			(s.anyPath("pkg", "lib", "api", "include", "sdk") &&
				s.anyName("lib.rs", "setup.py", "index.d.ts", "py.typed"))
	}), []string{"sdk-review"}},
	{"decision or requirement documents", weightStrong, present(func(s signals) bool {
		return s.anyPath("docs/adr", "docs/decisions", "docs/rfcs", "docs/specs") ||
			s.anyNameFunc(func(r *ruleCache) *memoBool { return &r.specsName }, isSpecFileName)
	}), []string{"specs-review"}},
	{"compiled code where speed is visible", weightNormal, lang(".c", ".cc", ".cpp", ".rs", ".go", ".zig"),
		[]string{"perf-review"}},
	{"benchmarks", weightStrong, present(hasBenchmarks), []string{"perf-review", "bench-review"}},
	{"secrets or credentials handling", weightStrong, present(func(s signals) bool {
		return s.anyName(".env", "secrets.yaml") || s.anyPath("secrets", "credentials")
	}), []string{"sec-review", "config-review"}},
	{"a multi-file source tree", weightNormal, present(func(s signals) bool {
		return s.source >= 2
	}), []string{"arch-review", "design-review"}},

	// What the files say inside. Directory names are a guess about a codebase;
	// what it imports is a fact about it.
	{"HTTP handlers or server framework imports", weightStrong, hasMark("http"),
		[]string{"api-review", "threat-review", "perf-review", "fuzz-review", "resource-review"}},
	{"database access in the source", weightStrong, hasMark("sql"), []string{"db-review", "sec-review", "dr-review"}},
	{"clock and calendar handling", weightStrong, hasMark("clock"), []string{"time-review"}},
	{"threads, goroutines, or async code", weightStrong, hasMark("concurrent"),
		[]string{"concurrency-review", "resource-review"}},
	{"service logs, metrics or tracing", weightStrong, present(func(s signals) bool {
		return s.anyMark("http", "concurrent", "gui") && s.anyMark("telemetry", "logging")
	}), []string{"o11y-review"}},
	{"a cache client", weightStrong, hasMark("cache"), []string{"cache-review", "perf-review"}},
	{"authentication code", weightStrong, hasMark("auth"), []string{"authz-review", "sec-review", "threat-review"}},
	{"unsafe or dynamic evaluation", weightStrong, hasMark("unsafe"), []string{"sec-review"}},
	{"subprocess execution", weightStrong, hasMark("exec"), []string{"sec-review", "compat-review"}},
	{"model SDK imports or calls", weightStrong, hasMark("model"), []string{"llm-review"}},
	{"cloud or cluster APIs", weightStrong, hasMark("cloud"), []string{"infra-review", "config-review"}},
	{"retries, queues, or backoff", weightStrong, hasMark("retry"), []string{"idempotency-review", "dr-review", "error-review"}},
	{"translated strings in the source", weightStrong, hasMark("translate"), []string{"i18n-review"}},
	{"backup or failover code", weightStrong, hasMark("recovery"), []string{"dr-review", "idempotency-review"}},
	{"floating-point or decimal arithmetic", weightNormal, hasMark("numeric"), []string{"numerics-review"}},
	{"procedural geometry", weightNormal, lang(".scad"), []string{"numerics-review"}},
	{"a command line interface", weightStrong, hasMark("cli"), []string{"cli-review", "threat-review"}},
	{"interactive views or input handling", weightStrong, present(interactiveUI), []string{"responsiveness-review"}},
	{"client navigation or UI data hooks", weightNormal, hasMark("uipath"), []string{"prefetch-review"}},
	{"explicit client prefetching", weightStrong, hasMark("prefetch"), []string{"prefetch-review"}},
	{"client data loading in an interactive app", weightNormal, present(func(s signals) bool {
		return s.anyMark("uidata") && interactiveUI(s)
	}), []string{"prefetch-review"}},
	{"power, wake-lock, thermal or timer-resolution APIs", weightStrong, hasMark("powerapi"), []string{"power-review"}},
	{"periodic timers or render loops in an interactive or concurrent program", weightNormal, present(func(s signals) bool {
		return s.anyMark("timerloop") && (interactiveUI(s) || s.anyMark("concurrent", "http", "gameloop", "window"))
	}), []string{"power-review"}},
	{"a terminal interface", weightStrong, hasMark("tui"), []string{"ux-review", "design-review", "a11y-review", "uislop-review"}},
	{"a graphical interface", weightStrong, present(func(s signals) bool { return s.anyMark("gui") || s.count(".xaml", ".qml") > 0 }),
		[]string{"ux-review", "design-review", "a11y-review", "uislop-review", "resource-review"}},
	{"browser DOM code", weightStrong, hasMark("dom"), []string{"ux-review", "a11y-review", "uislop-review", "webperf-review"}},
	{"input parsing", weightStrong, hasMark("parse"), []string{"fuzz-review", "threat-review", "unicode-review"}},
	{"file or network side effects", weightStrong, hasMark("write", "httpclient"),
		[]string{"idempotency-review", "threat-review", "unicode-review"}},
	{"resource acquisition", weightStrong, hasMark("resource"), []string{"resource-review"}},
	{"personal data handling", weightStrong, hasMark("personal"), []string{"privacy-review"}},
	{"concurrent state or queued work", weightStrong, present(func(s signals) bool {
		return s.anyMark("concurrent") && s.anyMark("sql", "retry", "write")
	}), []string{"dst-review"}},
	{"declared build dependencies", weightNormal, hasMark("dependency"), []string{"deps-review"}},
	{"a source tree with a build and contribution surface", weightNormal, present(func(s signals) bool {
		return s.source >= 2 && (hasCI(s) || hasTests(s) || hasDocs(s)) && s.anyName("makefile", "cmakelists.txt", "go.mod", "cargo.toml", "package.json", "pyproject.toml")
	}), []string{"dx-review"}},

	// Games, graphics and machine-level performance. Each subject needs
	// evidence of its own: source files alone, a canvas, an image, a thread
	// pool or GPU compute never propose one, and an ordinary word is evidence
	// only beside a second, independent piece.
	{"shader sources", weightStrong, shaderSources, []string{"gpuperf-review", "render-review"}},
	{"graphics API draw or present calls", weightStrong, hasMark("gpuapi"), []string{"gpuperf-review", "render-review"}},
	{"a graphics API header beside a window library", weightStrong, present(func(s signals) bool {
		return s.anyMark("gpuheader") && s.anyMark("window")
	}), []string{"gpuperf-review", "render-review"}},
	// A drawing library owns the frame: render-review takes what the
	// repository adds to it, and gpuperf-review needs shaders or API calls.
	{"a 3D or 2D drawing library", weightNormal, hasMark("drawlib"), []string{"render-review"}},
	{"engine shader sources beside a game engine project or engine code", weightNormal, present(func(s signals) bool {
		return (hasEngineProject(s) || gameCode(s)) && s.owned().count(".gdshader", ".shader", ".usf", ".ush") > 0
	}), []string{"gpuperf-review"}},
	{"GPU timestamp queries", weightStrong, hasMark("gputiming"), []string{"gpubench-review"}},
	{"drawing code or shaders beside a benchmark suite", weightNormal, present(func(s signals) bool {
		return (drawCalls(s) || shaderSources(s) > 0) && hasBenchmarks(s)
	}), []string{"gpubench-review"}},
	// The engine owns the frame and its hot loops, so an engine project alone
	// is no evidence for the GPU cost, GPU timing and hot-path reviews: those
	// need the project's own shaders, timing code or loops.
	{"a game engine project", weightNormal, present(hasEngineProject),
		[]string{"gamearch-review", "gameloop-review", "animation-review", "assetpipe-review", "render-review"}},
	{"game engine or framework code", weightStrong, present(gameCode), []string{"gamearch-review", "gameloop-review"}},
	{"a game engine or framework that draws the frame", weightNormal, present(gameCode), []string{"render-review", "gfxassets-review"}},
	{"game save code beside game engine code, a frame loop or a window library", weightNormal, present(func(s signals) bool {
		return s.anyMark("gamesave") && (gameCode(s) || s.anyMark("gameloop", "window") || hasEngineProject(s))
	}), []string{"gamearch-review"}},
	{"a fixed-step or frame loop", weightStrong, hasMark("gameloop"), []string{"gameloop-review", "hotpath-review"}},
	// A window library alone is an image viewer as often as a game; beside
	// drawing code, shaders or a frame loop it paces frames of its own. A 2D
	// drawing library is not that evidence: an image viewer on SDL's renderer
	// presents frames too, and only when an event arrives.
	{"a window library beside drawing code, shaders or a frame loop", weightNormal, present(func(s signals) bool {
		return s.anyMark("window") && (drawCalls(s) || shaderSources(s) > 0 || s.anyMark("gameloop"))
	}), []string{"gameloop-review"}},
	{"a multiplayer transport or replication library", weightStrong, hasMark("netgame"), []string{"netcode-review"}},
	// A game server holds a transport and a fixed step and no engine to name.
	{"a multiplayer library beside a fixed-step or frame loop", weightNormal, present(func(s signals) bool {
		return s.anyMark("netgame") && s.anyMark("gameloop")
	}), []string{"gamearch-review"}},
	{"game code beside sockets or RPCs", weightNormal, present(func(s signals) bool {
		return s.anyMark("gamesocket") && (gameCode(s) || s.anyMark("gameloop") || hasEngineProject(s))
	}), []string{"netcode-review"}},
	{"skeletal animation or animation runtime code", weightStrong, hasMark("skeletal"), []string{"animation-review"}},
	{"sprite or skeletal animation files", weightStrong, present(func(s signals) bool {
		return assetFiles(s, false, ".aseprite", ".spine") ||
			s.anyNameFunc(func(r *ruleCache) *memoBool { return &r.ske }, func(n string) bool { return strings.HasSuffix(n, "_ske.json") })
	}), []string{"animation-review"}},
	// Art files with no code beside them are an art repository: nothing loads,
	// exports or cooks them here.
	{"native art sources", weightStrong, present(func(s signals) bool {
		return s.source > 0 && assetFiles(s, s.anyMark("assetimport"), ".blend", ".aseprite", ".kra", ".ldtk")
	}), []string{"assetpipe-review"}},
	{"an asset export script or import hook", weightStrong, hasMark("assetimport"), []string{"assetpipe-review"}},
	// .dds is also a game mod's texture and .basis a chemistry basis set, so a
	// texture file counts only beside something that draws frames.
	{"GPU texture files beside something that draws frames", weightStrong, present(func(s signals) bool {
		return s.owned().count(".ktx", ".ktx2", ".dds", ".basis") > 0 && drawsFrames(s)
	}), []string{"gfxassets-review", "assetpipe-review"}},
	// vkCreateImage and SDL's texture creation serve GPU compute too.
	{"texture creation or upload calls beside something that draws frames", weightStrong,
		present(func(s signals) bool { return s.anyMark("gputexture") && drawsFrames(s) }), []string{"gfxassets-review"}},
	// GPU compute does not use the block-compressed formats: a texture encoder
	// or a renderer does. With nothing beside it that draws frames, it is an
	// encoder, a tool that cooks textures.
	{"GPU block-compressed texture formats", weightStrong, hasMark("gpublock"), []string{"gfxassets-review"}},
	{"GPU block-compressed texture formats with nothing that draws frames", weightNormal, present(func(s signals) bool {
		return s.anyMark("gpublock") && !drawsFrames(s)
	}), []string{"assetpipe-review"}},
	// An image or font loader alone is a document tool or a converter as
	// often as a game; beside something that draws frames it is an asset path.
	{"image, font or model loaders beside something that draws frames", weightNormal, present(func(s signals) bool {
		return s.anyMark("assetload") && drawsFrames(s)
	}), []string{"gfxassets-review", "assetpipe-review"}},
	{"SIMD intrinsics or vector types", weightStrong, present(func(s signals) bool {
		return s.anyMark("simd") || s.count(".ispc") > 0 || s.anyPath("simd")
	}), []string{"simd-review"}},
	{"a window or frame library beside a frame loop, drawing calls, shaders or SIMD", weightNormal,
		present(func(s signals) bool {
			return s.anyMark("window") && s.count(nativeExts...) > 0 &&
				(s.anyMark("gameloop", "simd") || drawCalls(s) || shaderSources(s) > 0)
		}), []string{"hotpath-review"}},
	{"an audio-callback library", weightNormal, hasMark("audiocallback"), []string{"hotpath-review"}},
	// Size, not the build system, says whether a build is one someone waits
	// on: a small CMake program or a Cargo crate with a release profile builds
	// in seconds.
	{"a large compiled source tree with a build system", weightNormal, func(s signals) float64 {
		if !hasBuildSystem(s) {
			return 0
		}
		exts := buildExts
		if s.anyName("project.pbxproj") {
			exts = xcodeBuildExts
		}
		if s.count(".fsproj") > 0 {
			exts = append(slices.Clone(exts), ".fs")
		}
		switch {
		case s.count(exts...) >= buildSizeMin:
			return s.liveness(exts...)
		case s.ext[".go"] >= buildSizeMinGo:
			return s.liveness(".go")
		}
		return 0
	}, []string{"buildspeed-review"}},
	// The evidence says a gate exists, not that it is slow: weak, so it ranks
	// below every review with specific evidence and the history penalty can
	// drop it.
	{"CI definitions or a pre-push or pre-commit hook beside a test suite", weightWeak, present(func(s signals) bool {
		return hasGate(s) && hasTests(s)
	}), []string{"cispeed-review"}},
}

// scoreScale is the integer unit evidence scores accumulate in: every
// weight and strength the rules use (0.5, 1, 2, 1.25, 0.6) and every history
// multiplier (1, 1.3, 0.5) is exact in thousandths, so thresholding in
// integer thousandths cannot land a hair below a cutoff an exact decimal
// score reaches. As float64 the sum 0.5 x3 + 0.3 x5 is 2.9999999999999996,
// missing the passWeight cutoff at 3 that the exact 3.0 reaches (and the
// sum 0.5 x3 + 0.3 + 2.5 + 0.6 x2 + 2.5 is 7.999999999999999 at the cutoff
// at 8).
const scoreScale = 1000

func scoreUnits(score float64) int64 {
	units := math.Round(score * scoreScale)
	switch {
	case math.IsNaN(units):
		// A NaN must neither reach a cutoff nor outrank a real score:
		// int64(NaN) is implementation-defined (MinInt64 on amd64/arm64,
		// but the wrap above would have hidden that).
		return math.MinInt64
	case units >= math.MaxInt64:
		return math.MaxInt64
	case units <= math.MinInt64:
		return math.MinInt64
	default:
		return int64(units)
	}
}

// scoreAtLeast reports whether score reaches cutoff, compared in the
// integer thousandths scores are exact in.
func scoreAtLeast(score, cutoff float64) bool {
	return scoreUnits(score) >= scoreUnits(cutoff)
}

// scored is one review with the evidence behind it.
type scored struct {
	name    string
	score   float64
	reasons []reason
}

// reason is one piece of evidence for a review and what that evidence was
// worth, so the printed line can lead with the strongest rather than the first
// the rule table happened to reach.
type reason struct {
	text   string
	weight float64
}

// topReasons returns the reasons worth printing, strongest first, dropping the
// rest. Ties keep rule order, so an equal-weight list reads in table order.
// Weights compare in integer thousandths, as sortScored compares scores: a
// weight accumulated as 2.9999999999999996 ties a clean 3.0 here rather than
// sorting below it, and a NaN weight (scoreUnits maps it to MinInt64) sorts
// last instead of tying every weight cmp.Compare sees it against.
func (s scored) topReasons(n int) string {
	k := min(len(s.reasons), max(n, 0))
	if k == 0 {
		return ""
	}
	type ranked struct {
		text  string
		units int64
	}
	var buf [4]ranked
	var top []ranked
	if k <= len(buf) {
		top = buf[:0]
	} else {
		top = make([]ranked, 0, k)
	}
	for _, r := range s.reasons {
		u := scoreUnits(r.weight)
		// Ties keep rule order: only strictly greater weights displace an entry.
		if len(top) < k {
			pos := len(top)
			for pos > 0 && u > top[pos-1].units {
				pos--
			}
			top = append(top, ranked{})
			copy(top[pos+1:], top[pos:])
			top[pos] = ranked{text: r.text, units: u}
		} else if u > top[k-1].units {
			pos := k - 1
			for pos > 0 && u > top[pos-1].units {
				pos--
			}
			copy(top[pos+1:], top[pos:k-1])
			top[pos] = ranked{text: r.text, units: u}
		}
	}
	if k == 1 {
		return top[0].text
	}
	var b strings.Builder
	for i, r := range top {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(r.text)
	}
	return b.String()
}

// Reviews reads the tree and returns the reviews its files justify, best
// evidence first, restricted to the pool. Reviews whose evidence does not
// reach minScore are left out: proposing everything would be the same as
// proposing nothing.
//
// The error is the journal this directory's history is read from, returned
// beside the picks rather than folded into them: an unreadable index leaves
// every review at its neutral weight, which quietly re-proposes the reviews
// that have already finished here without changing a line several times
// over. The file evidence stands on its own, so the picks are still worth
// having; the caller says why the weighting is missing.
//
// now is the clock the churn window is measured back from. It is required:
// a nil clock read wall time here, so a replay that forgot to pass the run's
// clock judged churn against the calendar instead of the run's seed, and
// proposed a different set for the same tree on a later date -- a verdict
// that decided nothing about the tree. The caller passes the run's bus clock,
// so a seeded run replayed later reads the same churn over the same tree and
// proposes the same reviews instead of a different set because the calendar
// moved.
func Reviews(dir string, pool []string, set prompt.Set, now func() time.Time) ([]prompt.Suggestion, error) {
	if now == nil {
		return nil, errors.New("evidence: Reviews needs the run's clock, not wall time")
	}
	marks, declaredBy := declared(pool, set)
	s, scanErr := scan(dir, marks, now)
	rank := make(map[string]int, len(pool))
	for i, name := range pool {
		rank[name] = i
	}
	by := map[string]*scored{}
	add := func(name, why string, points float64) {
		// !(points > 0), not points <= 0: NaN fails every ordering comparison,
		// so a NaN strength or weight (a future rule) would otherwise pass
		// this guard and poison got.score for every other rule naming the
		// review, silently dropping it below minScore at scoreAtLeast.
		if _, ok := rank[name]; !ok || !(points > 0) {
			return
		}
		got := by[name]
		if got == nil {
			got = &scored{name: name}
			by[name] = got
		}
		got.score += points
		if !slices.ContainsFunc(got.reasons, func(r reason) bool { return r.text == why }) {
			got.reasons = append(got.reasons, reason{text: why, weight: points})
		}
	}

	for _, r := range fastRules {
		strength := r.when(s)
		if !(strength > 0) {
			continue
		}
		for _, review := range r.reviews {
			add(review, r.reason, r.weight*strength)
		}
	}
	// A review can also speak for itself, which is the only way a project's
	// own prompt is reachable here: the rules above only know built-in names.
	for _, name := range pool {
		if token, matched := matchDeclared(s, declaredBy[name]); matched {
			add(name, "signals it declares ("+token+")", weightStrong)
		}
	}

	history, historyErr := journal.History(dir)
	out := make([]scored, 0, len(by))
	for _, got := range by {
		got.score *= historyWeight(history[got.name])
		if scoreAtLeast(got.score, minScore) {
			out = append(out, *got)
		}
	}
	sortScored(out, rank)

	picked := make([]prompt.Suggestion, 0, len(out))
	for _, got := range out {
		picked = append(picked, prompt.Suggestion{
			Name:   got.name,
			Reason: got.topReasons(reasonsShown),
			Weight: got.passWeight(history[got.name], scanErr == nil && historyErr == nil),
		})
	}
	return picked, errors.Join(scanErr, historyErr)
}

// sortScored orders suggestions by score, then pool rank. Scores compare in
// the integer thousandths they are exact in: an exact 3.0 accumulated as
// 2.9999999999999996 must tie with a clean 3.0, not sort below it and skip
// the rank tie-break that orders equals.
func sortScored(out []scored, rank map[string]int) {
	slices.SortFunc(out, func(a, b scored) int {
		if c := cmp.Compare(scoreUnits(b.score), scoreUnits(a.score)); c != 0 {
			return c
		}
		return cmp.Compare(rank[a.name], rank[b.name])
	})
}

// matchDeclared reports whether the tree carries any signal a review declared,
// and which one, so the run can print the evidence rather than the claim.
func matchDeclared(s signals, declared []string) (string, bool) {
	for _, token := range declared {
		kind, value, ok := strings.Cut(token, ":")
		if !ok {
			continue
		}
		switch kind {
		case "ext":
			ok = s.ext[value] > 0
		case "name":
			ok = s.name[value]
		case "path":
			ok = s.path[value]
		case "mark":
			ok = s.mark["mark:"+value] > 0
		default:
			ok = false
		}
		if ok {
			return token, true
		}
	}
	return "", false
}

// historyWeight is what this directory's own past runs say about a review:
// one that keeps finding work here is worth more, and one that has finished
// several times without changing a line is worth less. Directories with no
// history are unaffected.
func historyWeight(h journal.ReviewHistory) float64 {
	switch {
	case h.Runs >= historyMinRuns && h.Changed == 0:
		return historyPenalty
	case h.Runs > 0 && h.Changed >= 0 && h.Changed >= h.Runs-h.Changed: // Changed/Runs >= 1/2, exactly
		return historyBoost
	default:
		return 1
	}
}

// scan collects what the rules ask about, in one pass over the tree. declared
// are the `mark:` substrings the reviews in the pool asked for, looked for
// while the heads are being read anyway.
//
// The error is what the scan could not see, not whether the scan worked: a
// tree that could not be listed and a root that could not be opened both
// still yield signals, but the ones derived from what is missing would read
// as evidence of absence. Reviews joins it with the history read's error so
// one message covers everything this pass had to assume.
func scan(dir string, declared []string, now func() time.Time) (signals, error) {
	root := filepath.Clean(dir)
	ctx, cancel := context.WithTimeout(context.Background(), churnTimeout)
	defer cancel()
	paths, repo, err := listTree(ctx, root)
	n := min(len(paths), scanMaxFiles)
	s := signals{
		ext:  make(map[string]int),
		name: make(map[string]bool, n),
		path: make(map[string]bool, n),
		mark: make(map[string]int),
		hot:  make(map[string]int),
		own:  make(map[string]int),
		rules: &ruleCache{
			ske:         memoBool{set: true},
			promptFiles: memoBool{set: true},
			cfg:         memoBool{set: true},
			benchName:   memoBool{set: true},
			specsName:   memoBool{set: true},
		},
	}
	for _, rel := range paths {
		if s.files >= scanMaxFiles {
			break
		}
		s.files++
		record(&s, rel)
	}
	peekErr := peek(root, paths, &s, declared)
	if repo == nil {
		return s, errors.Join(err, peekErr)
	}
	// Git listed the tree, so it can also say which part of it is alive.
	// The same handle already paid for the safe-config overlay on ListFiles;
	// a second Open would build that overlay again for the same repo.
	//
	// The window is measured back from the run's own clock, so a replay of the
	// same tree on the same seed sees the same churn: git resolving "90 days
	// ago" against its wall clock would let the calendar, not the seed, decide
	// which parts of a tree count as alive.
	cutoff := now().Add(-churnWindow)
	changed, churnErr := repo.ChangedSince(ctx, cutoff)
	switch {
	case churnErr != nil:
		// A read that failed leaves churn off, and churn off weights every
		// dormant area as live. That is a silent change to the suggestion
		// set, so it is reported rather than absorbed.
		//
		// The date is rendered in UTC because that is the zone the instant
		// goes to git in (ChangedSince carries the cutoff as
		// cutoff.UTC().Format(RFC3339)), and one message must not describe a
		// window in a second zone than the one the read actually used: the
		// run clock carries the host's zone, so a cutoff an hour ahead of
		// UTC in Europe/Warsaw printed 2025-10-17 while git was asked about
		// 2025-10-16T23:30:00Z, and the operator who ran the suggester to
		// see which day was read was sent after the wrong one.
		churnErr = fmt.Errorf("cannot read which files changed since %s: %w",
			cutoff.UTC().Format(time.DateOnly), churnErr)
	case len(changed) > 0:
		s.churn = true
		for _, rel := range changed {
			// Only the extension's bytes are read, off the tail: foldKey
			// over the whole path (NFC+lower+NFC, or a copy when it holds
			// an uppercase byte) per changed file bought nothing the tail
			// fold does not. The extension is ASCII-safe to fold alone:
			// NFC composes within it, lowercasing cannot cross the '.',
			// and a non-ASCII suffix folds exactly as the whole path did.
			s.hot[foldKey(fileExt(nfcPath(rel)))]++
		}
	}
	return s, errors.Join(err, peekErr, churnErr)
}

// churnTimeout caps the history read and the tree listing that runs beside it.
// A suggestion is not worth waiting on a repository with a decade of commits,
// or on one whose file listing never finishes.
const churnTimeout = 10 * time.Second

// record files one path into the signal sets.
//
// nfcPath first: a tree's filenames arrive in whatever bytes the filesystem
// and git carry (macOS hands out NFD), while the values a review declares in
// its Signals: line are author-typed, usually NFC. Both sides store NFC so
// the two forms meet byte-exactly when matchDeclared compares them.
func record(s *signals, rel string) {
	rel = nfcPath(rel)
	lower := foldKey(rel)
	base := path.Base(lower)
	// lower already is this path folded once. One classifyPath walk
	// serves fixture, carried, test-file and sample below: record
	// runs over every file in the tree (scanMaxFiles of them).
	kinds := classifyPath(rel, lower)
	if !kinds.fixture {
		s.goTests = s.goTests || base == "go.mod"
		s.rustTests = s.rustTests || base == "cargo.toml"
	}
	if kinds.named {
		s.tests = true
	}
	s.name[base] = true
	s.path[lower] = true
	// Walking the segments backwards records every ancestor path and
	// its base in one scan; once an ancestor is already recorded, all
	// of its ancestors were recorded with it.
	for rest := lower; ; {
		i := strings.LastIndexByte(rest, '/')
		if i < 0 {
			break
		}
		dir := rest[:i]
		if dir == "" {
			dir = "/"
		}
		if s.path[dir] {
			s.path[pathBaseOf(dir)] = true
			break
		}
		s.path[dir] = true
		s.path[pathBaseOf(dir)] = true
		if dir == "/" {
			break
		}
		rest = dir
	}
	ext := fileExt(base)
	if r := s.rules; r != nil {
		r.ske.val = r.ske.val || strings.HasSuffix(base, "_ske.json")
		r.promptFiles.val = r.promptFiles.val || strings.HasSuffix(base, "-review.md")
		r.cfg.val = r.cfg.val || ext == ".cfg" && base != "setup.cfg"
		r.benchName.val = r.benchName.val || isBenchFileName(base)
		r.specsName.val = r.specsName.val || isSpecFileName(base)
	}
	// The sample test is the classifyPath verdicts above, asked
	// only when one of the two consumers needs it.
	isSample := func() bool { return kinds.fixture || kinds.testFile || kinds.carried }
	if ext != "" {
		s.ext[ext]++
		if !isSample() {
			s.own[ext]++
		}
		if sourceExts[ext] {
			s.source++
			if kinds.carried {
				s.carriedSource++
			}
		}
	}
	root := base == "project.godot" || base == "game.project" || ext == ".uproject" || ext == ".uplugin" || ext == ".yyp" ||
		base == "projectversion.txt" && pathBaseOf(dirFolded(lower)) == "projectsettings"
	content := ext == ".tscn" || ext == ".uasset" || ext == ".umap" || ext == ".unity"
	if (root || content) && !isSample() {
		s.engineRoot = s.engineRoot || root
		if content {
			s.engineContent++
		}
	}
}

// listTree returns the tree's files relative to root, and the git handle that
// listed them (nil when the walk was the fallback). Git knows what the project
// considers source; the walk is for a directory that is not a repository. The
// handle is reused for the churn window so the safe-config overlay is paid
// once.
//
// ctx bounds both paths and covers the walk as well as the git read. The walk
// is the fallback taken precisely when git failed or was too slow, so leaving
// it unbounded replaced a ten-second failure with a hang on the interactive
// suggest path. The walk's own error is returned: a root that cannot be
// walked is not a tree with nothing in it, and the caller has to be able to
// say which one it got.
func listTree(ctx context.Context, root string) ([]string, *gitx.Repo, error) {
	repo := gitx.Open(root)
	// Cap at scanMaxFiles so a million-file listing is not kept as one
	// string that the first hundred thousand paths would pin. An empty
	// listing is an answer (a tree with no files in it), not a failure to
	// answer, and the walk below cannot tell the two apart.
	if paths, err := repo.ListFilesAtMost(ctx, scanMaxFiles); err == nil {
		// Segment scan in place of Split: the split allocated a slice
		// and a copy of every path per file to test its directories.
		paths = slices.DeleteFunc(paths, func(rel string) bool {
			slash := filepath.ToSlash(rel)
			for rest := slash; ; {
				i := strings.IndexByte(rest, '/')
				if i < 0 {
					return false
				}
				if skipDir(rest[:i]) {
					return true
				}
				rest = rest[i+1:]
			}
		})
		return paths, repo, nil
	}
	var out []string
	// root is Clean (scan cleans it), so every walked path is root or
	// root+"/"+rel: the relative path is a prefix cut, not filepath.Rel
	// per entry -- Rel Cleans both paths and walks components per call,
	// paid once per file and directory on a fallback walk that can
	// reach scanMaxFiles entries. Depth follows the same cut: count
	// separators in rel and stop counting past the cap, so a deep
	// branch prunes without scanning the whole tail. rel keeps native
	// separators; scan's consumers slash it via nfcPath/foldKey where
	// needed, as they already did for the git listing's '/'-paths (on
	// the only platforms this tool runs, Linux/macOS, they coincide).
	prefix := root + "/"
	if root == "/" {
		prefix = root
	}
	depthOver := func(rel string) bool {
		depth := 1
		for i := 0; i < len(rel) && depth <= scanMaxDepth; i++ {
			if rel[i] == filepath.Separator {
				depth++
			}
		}
		return depth > scanMaxDepth
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if p == root {
				// The root itself could not be read, so nothing was walked at
				// all. Skipping it like an unreadable corner below would
				// report an unreadable path as a tree with no files in it.
				return err
			}
			return nil // an unreadable corner says nothing; keep walking
		}
		rel := strings.TrimPrefix(p, prefix)
		if d.IsDir() {
			if p != root {
				if skipDir(d.Name()) {
					return fs.SkipDir
				}
				if depthOver(rel) {
					return fs.SkipDir
				}
			}
			return nil
		}
		if len(out) >= scanMaxFiles {
			return fs.SkipAll
		}
		out = append(out, rel)
		return nil
	})
	return out, nil, err
}

// headText trims a peek head to the last complete rune. Only a head that
// filled its buffer can end mid-rune; a shorter read ended at EOF, so its
// tail is the file's own bytes, invalid or not, and left alone.
func headText(b []byte) []byte {
	if len(b) != peekBytes {
		return b
	}
	// Walk back over continuation bytes to the rune start, then drop that
	// start byte too when the rune it opens is still incomplete. A lone
	// invalid byte is its own one-byte RuneError, so it is kept whole.
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			return b
		}
	}
	return b
}

// asciiFold appends b lowercased to dst, ASCII-only. Source heads are
// overwhelmingly ASCII and bytes.ToLower would allocate a fresh buffer per
// file; folding in place keeps the peek allocation-free after startup.
func asciiFold(dst, b []byte) []byte {
	if len(b) == 0 {
		return dst
	}
	off := len(dst)
	dst = slices.Grow(dst, len(b))[:off+len(b)]
	out := dst[off:]
	_ = out[len(b)-1]
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return dst
}

// peek reads source and package/build manifest heads for capability markers.
// A bounded read keeps this a scan rather than an indexing pass. Opens are
// rooted at the reviewed tree, so a FIFO or escaping path is skipped.
// Imports and package fields share the same file/head budget as literal marks.
func peek(root string, paths []string, s *signals, declared []string) error {
	// Filter to peekable files before sorting: non-peekable files (images,
	// docs, data, lockfiles) are never opened, so keeping them in paths
	// paid UCA collation over up to scanMaxFiles entries only to skip them.
	paths = slices.DeleteFunc(paths, func(rel string) bool {
		name := foldKey(pathBaseOf(filepath.ToSlash(rel)))
		return !sourceExts[fileExt(name)] && !manifestNames[name] && !testConfig(name) && !buildFileNames[name]
	})
	// One canonical order for the head budget: the git listing's order
	// and a walk's order name different first files, and spending
	// peekMaxFiles in listing order reads different heads for one tree,
	// so a seeded replay proposed a different set on a second machine.
	// Collation, as every reader-facing name list orders (fuzzy.Sort).
	// paths is scan's own listing (listTree builds it), so sorting in
	// place spends no copy.
	fuzzy.Sort(paths)
	dir, err := os.OpenRoot(root)
	if err != nil {
		// A root the process cannot open turns every content rule off, so the
		// run would answer from file names alone and read as though the tree
		// carries no HTTP, no SQL, no auth. That is missing evidence, not
		// negative evidence.
		return fmt.Errorf("cannot open %s to read its files: %w", root, err)
	}
	defer dir.Close()
	// Built-in marks always use the init-compiled Aho–Corasick automata;
	// declared marks run through the small fallback bucket beside them so
	// dynamic marks never disable the compiled automaton.
	wantedBuckets := &defaultWantedBuckets
	inTestsBuckets := &defaultInTestsBuckets
	declaredOnlyBuckets := &emptyMarkBuckets
	if len(declared) > 0 {
		wanted := markSearch(declared)
		dob := bucketMarks(wanted[len(marks):])
		declaredOnlyBuckets = &dob
	}
	buf := make([]byte, peekBytes)
	scratch := make([]byte, peekBytes)
	maskBuf := make([]byte, peekBytes)
	read := 0
	for _, rel := range paths {
		if read >= peekMaxFiles {
			return nil
		}
		// One fold serves the name/ext gate below and every consumer
		// after the read: the gate used to fold the same path again
		// for `name` before the read and again for `lower` after it.
		pathLower := foldKey(filepath.ToSlash(rel))
		name := pathBaseOf(pathLower)
		config := testConfig(name)
		legacy := sourceExts[fileExt(name)] || manifestNames[name]
		buildFile := buildFileNames[name]
		if !legacy && !config && !buildFile {
			continue
		}
		f, err := openPeek(dir, rel)
		if err != nil {
			continue
		}
		n, readErr := f.Read(buf)
		f.Close()
		// A read that failed or returned nothing is not the head of the file,
		// and a partial head is worse than none: a mark past the truncation
		// reads as undeclared, and one inside the prefix reads as declared by
		// a file this pass never finished. Either way the signal would be
		// wrong, so the file is left unscanned.
		if readErr != nil || n == 0 {
			continue
		}
		read++
		// A read that filled the buffer may have cut a multi-byte rune at
		// peekBytes, and every text consumer below decodes that tail
		// differently (ranging yields U+FFFD, JSON decoding fails, the Go
		// parser sees a stray byte). Trim to the last complete rune so the
		// head is one well-formed text value on every path.
		head := headText(buf[:n])
		lower := pathLower
		ext := fileExt(lower)
		// name is the base already taken above; isTestFile over it is the
		// same call peek made over pathBaseOf(lower).
		isTest := isTestFile(name)
		// One classifyPath walk serves the fixture gate, the test
		// marks and every program-data verdict below.
		kinds := classifyPath(rel, lower)
		// Gate domainPath on eligible non-test source files: manifests,
		// build files, scripts, fixtures, and test files never enter
		// domainSignalsFolded, so evaluating domainPath or keeping a mask
		// for them buys nothing.
		domEligible := sourceExts[ext] && ext != ".sql" && ext != ".sh" && ext != ".bash" && ext != ".zsh" &&
			!kinds.fixture && !isTest
		domPath := false
		if domEligible {
			domPath = isDomainPath(lower)
		}
		needDomain := domEligible && !domainSettled(s, domPath)
		code := testSignalsFolded(s, head, maskBuf, name, ext, isTest, kinds, needDomain)
		scanMarks := func(program bool) {
			search := wantedBuckets
			if !program {
				search = inTestsBuckets
			}
			// Named tests can demonstrate engine use, but their requests
			// and mock routes say nothing about data loaded by the UI.
			var skip [2]uint64
			if !program || kinds.testFile || !sourceExts[ext] {
				skip = clientKinds
			}
			folded := asciiFold(scratch[:0], head)
			markFoundBucketed(s, search, folded, skip)
			if declaredOnlyBuckets.count > 0 {
				markFoundBucketed(s, declaredOnlyBuckets, folded, [2]uint64{})
			}
		}
		if buildFile && !legacy {
			// A Make or Meson head is build configuration, not code: record the
			// markers it spells (an instruction-set flag above all) without
			// letting it establish a production test contract. testSignals
			// above already read a Makefile test target into test_runner.
			scanMarks(!(kinds.fixture || kinds.named))
			continue
		}
		if !legacy {
			continue
		}
		if name == "package.json" || name == "plugin.json" || name == "pyproject.toml" || name == "cargo.toml" || name == "setup.cfg" {
			packageMetadataFolded(s, name, kinds.fixture, head)
			if declaredOnlyBuckets.count > 0 {
				markFoundBucketed(s, declaredOnlyBuckets, asciiFold(scratch[:0], head), [2]uint64{})
			}
		} else {
			if sourceExts[ext] {
				sourceImportsFolded(s, rel, head, ext, isTest, kinds.fixture, scratch[:0])
				if needDomain {
					domainSignalsFolded(s, rel, head, code, lower, domPath, true)
				}
			}
			// Build files (Makefile, .cargo/config.toml) carry no imports or
			// domain: only their level flag, at a path that ships it.
			scanMarks(s.countsProgramKinded(kinds))
		}
	}
	return nil
}

// programKinds are the game, graphics and machine-level kinds that data a test
// or a fixture reads does not establish: what it holds is code the repository
// checks or reads, not the program it ships (a GDScript linter's fixtures are
// game scripts). Benchmarks and GPU timing stay, since a measurement is as
// often written as a test.
var programKinds = map[string]bool{
	"gpuapi": true, "gpuheader": true, "drawlib": true, "gputexture": true, "gpublock": true, "assetload": true, "unitytype": true,
	"assetimport": true, "simd": true, "window": true, "audiocallback": true, "gameengine": true,
	"gamesave": true, "gameloop": true, "pygame": true, "pygameplay": true, "netgame": true,
	"gamesocket": true, "skeletal": true,
}

// withoutProgramKinds is the search a file under a test path gets.
func withoutProgramKinds(wanted []markEntry) []markEntry {
	return slices.DeleteFunc(slices.Clone(wanted), func(m markEntry) bool { return programKinds[m.says] })
}

func identifierByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '$' || b >= 0x80
}

// containsMark skips identifier fragments such as gin. in plugin. and redis
// in rediscover, but keeps searching for a later standalone occurrence.
// markFoundBucketed gates each needle on its first two bytes before calling
// this; the function itself keeps the full boundary walk for its standalone
// callers and tests.
func containsMark(head []byte, m markEntry) bool {
	for offset := 0; offset < len(head); {
		i := bytes.Index(head[offset:], m.needle)
		if i < 0 {
			return false
		}
		i += offset
		end := i + len(m.needle)
		if markBoundaryOK(head, m, i, end) {
			return true
		}
		offset = i + 1
	}
	return false
}

// markBoundaryOK is containsMark's boundary rule at one occurrence.
func markBoundaryOK(head []byte, m markEntry, i, end int) bool {
	return (!m.left || i == 0 || !identifierByte(head[i-1])) &&
		(!m.right || end == len(head) || !identifierByte(head[end]))
}

// markAC is an immutable ASCII Aho–Corasick automaton
// (https://en.wikipedia.org/wiki/Aho%E2%80%93Corasick_algorithm) compiled once
// at init for built-in ASCII marks. Invariant: alpha, stride, next, out,
// outPats, and pats never change after compileMarkAC returns, so concurrent
// scans read it without locking. Dynamic insertion is unsupported; non-ASCII
// and declared marks take markFoundBucketed's small fallback loop.
type markAC struct {
	alpha   [256]uint8  // byte -> 1..stride for bytes appearing in any needle; 0 resets to root
	stride  int         // distinct ASCII bytes across compiled needles
	next16  []uint16    // packed (child<<1)|hasOut when len(out) <= 32768 (halves L2 footprint)
	next32  []uint32    // fallback packed (child<<1)|hasOut for >32768 states
	out     []int32     // state -> start index in outPats, or -1 if no pattern ends at state
	outPats []int32     // -1-terminated lists of indices into pats per accepting state
	pats    []markACPat // metadata for each compiled ASCII needle
}

type markACPat struct {
	length int32
	word   uint8  // index into [2]uint64 satisfied bitset
	bit    uint64 // precomputed bit for kindID
	left   bool
	right  bool
	says   string
}

func compileMarkAC(entries []markEntry) *markAC {
	var alpha [256]uint8
	var stride int
	var pats []markACPat
	for _, m := range entries {
		if m.needle == nil || m.kindID == 0 {
			continue
		}
		w, b := kindBit(m.kindID)
		pats = append(pats, markACPat{
			length: int32(len(m.needle)),
			word:   w,
			bit:    b,
			left:   m.left,
			right:  m.right,
			says:   m.says,
		})
		for _, ch := range m.needle {
			if alpha[ch] == 0 {
				stride++
				alpha[ch] = uint8(stride)
			}
		}
	}
	if len(pats) == 0 || stride == 0 {
		return nil
	}
	next := make([]int32, stride)
	nodeOut := make([][]int32, 1)
	var pi int32
	for _, m := range entries {
		if m.needle == nil || m.kindID == 0 {
			continue
		}
		cur := 0
		for _, ch := range m.needle {
			idx := cur*stride + int(alpha[ch]-1)
			if next[idx] == 0 {
				id := len(nodeOut)
				next = append(next, make([]int32, stride)...)
				nodeOut = append(nodeOut, nil)
				next[idx] = int32(id)
			}
			cur = int(next[idx])
		}
		nodeOut[cur] = append(nodeOut[cur], pi)
		pi++
	}
	fail := make([]int32, len(nodeOut))
	queue := make([]int32, 0, len(nodeOut))
	for col := range stride {
		if child := next[col]; child != 0 {
			queue = append(queue, child)
		}
	}
	for qi := 0; qi < len(queue); qi++ {
		u := int(queue[qi])
		uRow := u * stride
		fRow := int(fail[u]) * stride
		for col := range stride {
			child := next[uRow+col]
			if child != 0 {
				f := next[fRow+col]
				fail[child] = f
				nodeOut[child] = append(nodeOut[child], nodeOut[f]...)
				queue = append(queue, child)
			} else {
				next[uRow+col] = next[fRow+col]
			}
		}
	}
	out := make([]int32, len(nodeOut))
	var outPats []int32
	for s, list := range nodeOut {
		if len(list) == 0 {
			out[s] = -1
			continue
		}
		out[s] = int32(len(outPats))
		outPats = append(outPats, list...)
		outPats = append(outPats, -1)
	}
	ac := &markAC{
		alpha:   alpha,
		stride:  stride,
		out:     out,
		outPats: outPats,
		pats:    pats,
	}
	if len(nodeOut) <= 1<<15 {
		packed := make([]uint16, len(next))
		for i, child := range next {
			v := uint16(child) << 1
			if out[child] >= 0 {
				v |= 1
			}
			packed[i] = v
		}
		ac.next16 = packed
	} else {
		packed := make([]uint32, len(next))
		for i, child := range next {
			v := uint32(child) << 1
			if out[child] >= 0 {
				v |= 1
			}
			packed[i] = v
		}
		ac.next32 = packed
	}
	return ac
}

func (ac *markAC) scan(s *signals, head []byte, satisfied *[2]uint64) {
	alpha := &ac.alpha
	stride := ac.stride
	out := ac.out
	outPats := ac.outPats
	pats := ac.pats
	headLen := len(head)
	emit := func(state, end int) {
		for oi := out[state]; ; oi++ {
			pi := outPats[oi]
			if pi < 0 {
				break
			}
			p := &pats[pi]
			if satisfied[p.word]&p.bit != 0 {
				continue
			}
			start := end - int(p.length)
			if (!p.left || start == 0 || !identifierByte(head[start-1])) &&
				(!p.right || end == headLen || !identifierByte(head[end])) {
				s.mark[p.says]++
				satisfied[p.word] |= p.bit
				if builtinKindCounted[p.word]&p.bit == 0 || s.mark[p.says] >= langMinFiles {
					s.satisfied[p.word] |= p.bit
				}
			}
		}
	}
	if next := ac.next16; next != nil {
		state := 0
		for i, b := range head {
			cls := alpha[b]
			if cls == 0 {
				state = 0
				continue
			}
			t := next[state*stride+int(cls-1)]
			state = int(t >> 1)
			if t&1 != 0 {
				emit(state, i+1)
			}
		}
		return
	}
	next := ac.next32
	state := 0
	for i, b := range head {
		cls := alpha[b]
		if cls == 0 {
			state = 0
			continue
		}
		t := next[state*stride+int(cls-1)]
		state = int(t >> 1)
		if t&1 != 0 {
			emit(state, i+1)
		}
	}
}

// markBuckets holds an optional init-compiled Aho–Corasick automaton for
// built-in ASCII marks plus any entries searched by the small fallback loop
// (non-ASCII needles, and all needles for declared/dynamic tables).
type markBuckets struct {
	ac      *markAC
	entries []markEntry
	count   int
}

func compileMarkBuckets(wanted []markEntry) markBuckets {
	var b markBuckets
	b.ac = compileMarkAC(wanted)
	for _, m := range wanted {
		if b.ac == nil || m.needle == nil || m.kindID == 0 {
			b.entries = append(b.entries, m)
		}
		b.count++
	}
	return b
}

func bucketMarks(wanted []markEntry) markBuckets {
	return markBuckets{entries: wanted, count: len(wanted)}
}

// markFound records which of the given searches a file head satisfies. A kind
// already recorded is left alone, since its consumers treat it as seen or
// unseen; a counted kind is recorded once per file until it reaches
// langMinFiles files.
//
// Callers on the peek hot path pass init-compiled automata (markFoundBucketed)
// and maintain s.satisfied incrementally; this wrapper syncs s.satisfied from
// s.mark so tests and fuzz seeds can construct s.mark directly.
func markFound(s *signals, wanted []markEntry, head []byte) {
	s.syncSatisfied()
	b := bucketMarks(wanted)
	markFoundBucketed(s, &b, head, [2]uint64{})
}

func markFoundBucketed(s *signals, buckets *markBuckets, head []byte, skip [2]uint64) {
	if buckets.count == 0 {
		return
	}
	// Local copy so per-file skip bits (e.g. clientKinds on test files)
	// suppress matches for this head without mutating s.satisfied.
	satisfied := [2]uint64{s.satisfied[0] | skip[0], s.satisfied[1] | skip[1]}
	if buckets.ac != nil {
		buckets.ac.scan(s, head, &satisfied)
	}
	if len(buckets.entries) == 0 {
		return
	}
	var present [256]bool
	presentReady := false
	var folded string
	hasFolded := false
	var doneBuf [2]string
	done := doneBuf[:0]
	for _, m := range buckets.entries {
		if m.kindID != 0 {
			w, b := kindBit(m.kindID)
			if satisfied[w]&b != 0 {
				continue
			}
		} else if m.counted {
			if s.mark[m.says] >= langMinFiles || slices.Contains(done, m.says) {
				continue
			}
		} else if s.mark[m.says] > 0 {
			continue
		}
		hit := false
		if m.needle != nil {
			if !presentReady {
				for _, b := range head {
					present[b] = true
				}
				presentReady = true
			}
			if present[m.needle[0]] {
				hit = containsMark(head, m)
			}
		} else {
			// Non-ASCII needles are stored by Signals the way foldKey stores a
			// path: NFC, then lowercased, then NFC again. A macOS file may
			// hold the NFD spelling, and a capital É survives asciiFold. Fold
			// the haystack the same way so the two forms meet.
			if !hasFolded {
				folded = foldKey(string(head))
				hasFolded = true
			}
			hit = strings.Contains(folded, m.text)
		}
		if hit {
			s.mark[m.says]++
			if m.kindID != 0 {
				w, b := kindBit(m.kindID)
				satisfied[w] |= b
				if builtinKindCounted[w]&b == 0 || s.mark[m.says] >= langMinFiles {
					s.satisfied[w] |= b
				}
			} else if m.counted {
				done = append(done, m.says)
			}
		}
	}
}

// openPeek opens rel under root for a bounded head read. The root is the
// reviewed tree: a path that escapes it, a last-component symlink, or a
// planted FIFO or device is skipped rather than followed or waited on.
func openPeek(root *os.Root, rel string) (*os.File, error) {
	f, err := root.OpenFile(filepath.ToSlash(rel), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	// Clearing O_NONBLOCK is load-bearing, not tidiness: if it fails, the
	// caller's read returns EAGAIN at once and reads as an empty head, so
	// the file is silently left unscanned. SyscallConn().Control avoids
	// f.Fd()'s own SetBlocking() syscall before SetNonblock.
	raw, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	var setErr error
	if err := raw.Control(func(fd uintptr) {
		setErr = syscall.SetNonblock(int(fd), false)
	}); err != nil {
		return nil, err
	}
	if setErr != nil {
		return nil, setErr
	}
	ok = true
	return f, nil
}

// passWeight maps accumulated evidence to repeat priority, not confidence.
// The cutoffs were calibrated on training projects with ordinal reference
// weights. Incomplete reads and repeatedly unproductive reviews stay at one.
// ponytail: evidence cannot establish critical consequences; revisit these
// cutoffs when held-out repeat-value agreement stops improving.
func (s scored) passWeight(h journal.ReviewHistory, complete bool) int {
	switch {
	case !complete || historyWeight(h) == historyPenalty:
		return 1
	case scoreAtLeast(s.score, 8):
		return 3
	case scoreAtLeast(s.score, 3):
		return 2
	default:
		return 1
	}
}

// declaredMarkMax bounds how many review-declared substrings are searched for.
// Each one costs a scan of every file head, the prompts come from the reviewed
// tree, and Signals already caps a single review at signalMax: this is the
// ceiling across all of them, so a tree carrying fifty prompts cannot turn a
// suggestion into a full-text search.
const declaredMarkMax = 64

// markSearch is the built-in table plus the substrings reviews declared with
// `mark:`.
//
// Declared substrings use their own namespace, so a category derived from an
// import or package field cannot satisfy a literal mark: declaration.
func markSearch(declared []string) []markEntry {
	if len(declared) == 0 {
		return marks
	}
	// A fresh slice: appending onto the package-level table would write into
	// it the moment it had spare capacity.
	out := make([]markEntry, 0, len(marks)+min(len(declared), declaredMarkMax))
	out = append(out, marks...)
	seen := make(map[string]bool, len(declared))
	for _, d := range declared {
		if d == "" || seen[d] {
			continue
		}
		if len(out)-len(marks) >= declaredMarkMax {
			break
		}
		seen[d] = true
		e := mark(d, "mark:"+d)
		e.left, e.right = false, false
		out = append(out, e)
	}
	return out
}

// declared reads the pool's reviews' `Signals:` lines once and returns them
// two ways: the `mark:` values in pool order and without repeats, which is
// what peek looks for in the same pass it already makes over the file heads,
// and every review's full token list, which the scoring loop matches. Reading
// them once is the point: Signals re-reads the prompt body, and a project
// prompt is an open and a read per call.
func declared(pool []string, set prompt.Set) ([]string, map[string][]string) {
	var marks []string
	seen := map[string]bool{}
	byReview := make(map[string][]string, len(pool))
	for _, name := range pool {
		rev, ok := set.Get(name)
		if !ok {
			continue
		}
		tokens := rev.Signals()
		if len(tokens) == 0 {
			continue
		}
		byReview[name] = tokens
		for _, token := range tokens {
			kind, value, ok := strings.Cut(token, ":")
			if !ok || kind != "mark" || value == "" || seen[value] {
				continue
			}
			seen[value] = true
			marks = append(marks, value)
		}
	}
	return marks, byReview
}
