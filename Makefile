BINARY  := gauntlet
CMD     := ./cmd/gauntlet
DIST    := dist
VERSION ?= dev

# Where `make install` puts the binary. The default is the per-user directory
# the README install and the runner's fallback PATH already assume, so the
# documented install is unchanged; a system install overrides it on the
# command line (`make install BINDIR=/usr/local/bin`), which writes wherever
# the caller can write rather than into a directory this Makefile picked.
BINDIR ?= $(HOME)/.local/bin

GO      ?= go
LDFLAGS := -s -w -X main.version=$(VERSION)

# Honor go.sum: a missing or extra module must fail the command rather than
# rewrite the manifests. `make staticcheck` and `make vuln` clear this: the
# analyzers they `go run` are not build inputs. `make tidy` uses -mod=mod.
#
# `override`, not `+=`: an exported GOFLAGS is a build input like any other,
# and a `go env -w GOFLAGS=-tags=notoktop` or an inherited GOFLAGS carrying
# -tags, -gcflags, or -ldflags would compile a different program under the same
# name, which is what -mod=readonly is here to rule out. GOFLAGS is fixed
# even on the command line; use TESTFLAGS to customize test invocations.
override GOFLAGS := -mod=readonly
export GOFLAGS
override GOWORK := off
export GOWORK
override GOTOOLCHAIN := local
export GOTOOLCHAIN
# GOROOT is resolved before the pin below, from the go binary itself, so the
# pin exports that root rather than an assumption about it; see there. The
# probe runs with GOROOT, GO111MODULE, GOEXPERIMENT, and GOFIPS140 already
# cleared in its own shell environment (and GOENV=off, GOTOOLCHAIN=local),
# because an inherited GOROOT=... is exactly the value being distrusted:
# `go env GOROOT` echoes a set GOROOT verbatim, so an unguarded probe would
# resolve the caller's root and pin it as if it were the toolchain's, an
# inherited GO111MODULE=off would make the probe run in GOPATH mode and fail
# outright, and an inherited GOFIPS140 makes `go env` itself fetch a FIPS
# module before answering. GOTOOLCHAIN=local is named outright: the export
# above does not reach a $(shell) probe at parse time (make exports only at
# recipe time), so without it an old `go` on PATH with a newer toolchain
# already in the module cache resolves GOROOT to the downloaded toolchain
# while every recipe runs the old binary under GOTOOLCHAIN=local — `make
# fmt` then formats with the new gofmt while `make vet` dies, and `make
# doctor` misreports the installed version. Naming it keeps the probe, the
# pinned GOROOT, and the recipes on the one toolchain on PATH.
GO111MODULE_PINNED_GOROOT := $(shell env -u GOROOT -u GO111MODULE -u GOEXPERIMENT -u GOFIPS140 GOENV=off GOTOOLCHAIN=local $(GO) env GOROOT 2>/dev/null)
# gofmt is the pinned toolchain's own, resolved from that same guarded root:
# resolving it with a plain `$(GO) env GOROOT` before the pins echoed a
# hostile GOROOT (environment or `go env` file) verbatim, so `make check`/
# `make fmt` ran a formatter from the caller's root while every other tool
# in the build read the pinned one. `:=`, not `?=`: an ambient GOFMT was
# kept too, so the formatter `make check`/`make fmt` executed was whatever
# the environment exported under this name. A command-line
# `make fmt GOFMT=...` still wins over the file (a toolchain whose gofmt is
# not beside its go binary is the case it exists for), so the deliberate
# override stays and only ambient state stops moving it — the same trade
# the version pins below make.
GOFMT := $(GO111MODULE_PINNED_GOROOT)/bin/gofmt
# `GO111MODULE` and `GOROOT` are build inputs like GOFLAGS: GO111MODULE=off
# drops go.mod from the build entirely (GOPATH mode, every import missing),
# and GOROOT relocates the standard library the compiler reads packages from,
# so a stale or hostile value builds a different program or no program at all
# under the same command. Unlike GOEXPERIMENT below, neither can be left
# merely exported: `go env` composes them from GOENV file, environment, and
# command line, and an empty environment value is the documented "derive it
# from the binary" spelling for GOROOT but GOPATH-mode for GO111MODULE, so
# the close has to name a value — `on` and the resolved root. GOROOT is
# derived from the go binary itself (`go env GOROOT` before the pins apply),
# so a caller naming a different toolchain with `GO=` still gets that
# toolchain's root; unexporting instead would let a `go env -w GOROOT=...`
# file value win, which is the state the GOENV=off pin below already refuses.
#
# Every pin in this file is `override` and `export` for the same reason GOFLAGS
# is: a command-line assignment (`make build GOEXPERIMENT=loopvar`,
# `make build GOTOOLCHAIN=auto`) beats a plain exported assignment and
# reaches the recipes unchanged, so the pin held for the environment but not
# for the command line the pin exists to distrust. `override` makes the
# Makefile's value win over both. The override and the export are two
# lines, as for GOFLAGS: GNU make 3.81 (macOS /usr/bin/make) reads
# `override export X := v` as a variable named `export X`, so the pin never
# reaches the recipes there.
override GO111MODULE := on
export GO111MODULE
# One step, not through an intermediate `GOROOT :=`: a plain assignment to
# GOROOT loses to a command-line one, and the exported value would then be
# the caller's root, which is the value being distrusted. The `override`
# assignment to GOROOT itself is what wins.
override GOROOT := $(GO111MODULE_PINNED_GOROOT)
export GOROOT
# `make build` names the host binary `gauntlet` and links a per-GOOS mode, so
# an inherited GOOS/GOARCH would silently produce a foreign binary under the
# host name (and, on Linux, an `exe` mode rather than the `pie` `dist` ships
# for that GOOS). Close both here, the way GOAMD64 is closed below: cross
# builds set them per target in `dist`/`repro`, where the asset name says so.
# A plain `unexport` closes the environment but not a command-line
# assignment, and GNU make has no `override unexport` spelling for the
# latter, so the recipes also clear both in their own command lines (see
# `make build` below); the per-target assignments in `dist` are shell
# variables in the recipe, not make variables, so they are unaffected.
unexport GOOS
unexport GOARCH
# GOENV=off closes the whole ambient `go env` file, not only the settings
# named below: the file outranks an exported variable (an empty
# GOEXPERIMENT exported here still loses to a GOEXPERIMENT=loopvar the file
# carries), so naming each one leaves GOPROXY, GOSUMDB, GOPRIVATE, GOMODCACHE,
# and GOTMPDIR to whatever a `go env -w` last wrote. With the file off, the
# paths fall back to their defaults under $HOME and the fetches pin the proxy
# and the checksum database the `go run` recipes verify against, so an
# ambient GOPRIVATE=* cannot turn sumdb verification off for them.
override GOENV := off
export GOENV
override GOPROXY := https://proxy.golang.org
export GOPROXY
override GOSUMDB := sum.golang.org
export GOSUMDB
override GOPRIVATE :=
export GOPRIVATE
override GONOPROXY :=
export GONOPROXY
override GONOSUMDB :=
export GONOSUMDB
override GOINSECURE :=
export GOINSECURE
# GOVCS is the one download knob left ambient: `*:off` refuses every direct
# version-control fetch, so a module the proxy cannot serve fails rather
# than running git, hg, fossil, or svn from a server against this tree.
override GOVCS := *:off
export GOVCS
override GOAMD64 := v1
export GOAMD64
override GOARM64 := v8.0
export GOARM64
# The rest of the toolchain state that changes the bytes rather than the build's
# shape, closed for the same reason GOAMD64 is: an ambient setting left in the
# go env file compiles the same source into a different binary, and the
# compiler records what it used. GOEXPERIMENT is recorded in every binary
# (`go version -m` prints it), so `dist` checks it below; GOFIPS140 selects a
# FIPS module for the standard library; a non-off selection is recorded
# (`GOFIPS140=…`, plus `fips140=on` in DefaultGODEBUG) and the version line
# names it, but `off` records no line, so it is closed here rather than
# checked. Empty GOEXPERIMENT is the toolchain's own
# default set, not "no experiments": a Go release that turns one on by default
# still gets it.
override GOEXPERIMENT :=
export GOEXPERIMENT
override GOFIPS140 := off
export GOFIPS140
# Runtime pacing the test binary reads at startup, closed for the bench
# figure: GOGC/GOMEMLIMIT set the collector the timed workload runs under
# (GOGC=off never collects), GODEBUG/GOMAXPROCS retime or pin the pool,
# GOTRACEBACK sets its crash output, and GORACE sets the race detector's
# own reporting. Empty is each setting's own default, so closing them
# here changes no shipped build; `make bench` refuses a non-empty
# TESTFLAGS beside its figure instead, and these pins keep an ambient
# export from retiming it silently.
override GOGC :=
export GOGC
override GOMEMLIMIT :=
export GOMEMLIMIT
override GODEBUG :=
export GODEBUG
override GOMAXPROCS :=
export GOMAXPROCS
override GOTRACEBACK :=
export GOTRACEBACK
override GORACE :=
export GORACE
# The compiler-cache program, the go command's temp directory, and the C
# toolchain the cgo test builds link through are the same class of ambient
# state: GOCACHEPROG names an external cache the go command execs for every
# build-cache request, so an exported value silently takes over (or breaks)
# every compile `make build` and `make dist` run, and no `go version -m`
# line records it. GOTMPDIR names where the go command writes its work
# files; an exported value relocates that scratch to host state the build
# never declared. CC/CXX/GCCGO name the C compiler the race and coverage
# builds use: an exported value compiles the test binary with a different
# toolchain than the one `test-cgo` probes, and a stale one fails the suite
# for a reason no recipe names. Empty is each setting's own default (the
# internal cache, the platform temp directory, the toolchain's derived
# `gcc`/`g++`/`gccgo`), so closing them changes no shipped build; the
# GOENV=off pin above already refuses these from the `go env` file, and
# these exports refuse them from the environment, which outranks the file.
# The CGO flag sets are the same door with a second spelling: the race and
# coverage builds link through cgo (the shipped builds pin CGO_ENABLED=0,
# where the values never reach a compiler), so an exported CGO_CFLAGS
# (`-O0`, `-fno-stack-protector`, a hardening flag dropped or added) or
# CGO_LDFLAGS silently compiles the tested binary with flags no recipe
# names, and no `go version -m` line records them. Empty is each setting's
# own default (`-O2 -g`), so closing them changes no build this tree
# already runs; GOENV=off above already refuses them from the `go env`
# file, and these exports refuse them from the environment.
override GOCACHEPROG :=
export GOCACHEPROG
override GOTMPDIR :=
export GOTMPDIR
override CC :=
export CC
override CXX :=
export CXX
override GCCGO :=
export GCCGO
override CGO_CFLAGS :=
export CGO_CFLAGS
override CGO_CXXFLAGS :=
export CGO_CXXFLAGS
override CGO_FFLAGS :=
export CGO_FFLAGS
override CGO_LDFLAGS :=
export CGO_LDFLAGS
# Reading an agent's own session transcript is on by default: it lives in
# toktop, costs one pure-Go dependency, and is the only source of counts for
# agents that print none. `sqlite` is on for the same reason: crush and
# opencode keep their counters in databases rather than transcripts, and the
# driver is pure Go, so cross-compilation is unaffected.
#
# TAGS=notoktop drops transcript reading; TAGS= keeps transcript reading but
# drops the database driver. Both builds retain the CLI and dashboard modules.
TAGS    ?= sqlite
GOTAGS  := $(if $(TAGS),-tags $(TAGS),)

# The one build input that cannot be normalized away is the compiler: a Go
# binary records the version that compiled it, so the same source under two
# toolchains is not the same artifact. The `go` line in go.mod is a language
# minimum, and GOTOOLCHAIN=local above compiles with whatever is installed, so
# without this pin the release is built by whichever 1.27.x the runner happened
# to have that week. Every workflow installs exactly this release, and the
# artifact targets refuse any other (TestGoVersionPinMatchesCI).
#
# Every version pin below is plain `:=`, never `?=`: the variable names are
# the pins a gate record quotes, and `?=` lets the caller's environment or
# command line replace the fetched tool under the pin's name (an inherited
# `RUFF_VERSION=...` in a shell profile, a wrapper's `make RUFF_VERSION=...`,
# the `GOVULNCHECK_VERSION` exported by `vulnscan.yml`'s environment). A bump
# edits the line, like every other pin above; the one documented override,
# `make dist GO_VERSION=<x.y.z>` for a deliberate toolchain bump, still works
# because `toolchain` reads the value `dist` was invoked with either way --
# with `:=` the command line wins over the file, so the override stays and
# only the ambient environment stops moving it.
GO_VERSION := 1.27.5

# Scripts job pins, matching .github/workflows/ci.yml (TestScriptsToolPinsMatchCI).
RUFF_VERSION := 0.17.7
TY_VERSION := 1.4.0
RICH_VERSION := 15.0.0
YAMLLINT_VERSION := 1.38.0
UV_VERSION := 0.13.15
# The lint tools that are not installed by uvx: shellcheck and node are PATH
# binaries, because those are the copies the Ubuntu runner already carries
# and pinning them here is a record of what CI runs, not something the job
# can install. The recipes below compare against them and warn on drift, and
# TestScriptsToolPinsMatchCI keeps these lines and the workflow's in step.
SHELLCHECK_VERSION := 0.11.0
NODE_VERSION := v22.23.5
GOVULNCHECK_VERSION := v1.7.0
# staticcheck is the Go half's linter the way ruff is the scripts half's: it
# is fetched through `go run` at a pinned version, exactly as govulncheck
# below it, so `make check` needs nothing installed and CI and a contributor
# read the same number. The version is the staticcheck release, which is
# also the Go release it was built against; bump it together with the
# toolchain pin above, never alone, since an analyzer that cannot read this
# compiler's export data fails every package rather than reporting findings.
STATICCHECK_VERSION := v0.8.2
# The site deploy tool, pinned like every other: `wrangler deploy` with
# whatever is on PATH made the published bytes depend on the maintainer's
# wrangler release rather than on a version this tree chose. Fetched with
# `npx wrangler@...` so no global install is needed; the same pin guards
# the dry-run check so a broken config fails before a deploy is attempted.
# Every npx fetch carries `--ignore-scripts`, as the dsh bunx fetch does
# (`internal/agent/dsh.go`): the pinned version names the bytes, but
# wrangler's tree (workerd, esbuild) ships install-time lifecycle scripts,
# and running them is code execution from the registry at fetch time for
# no benefit — both tools run identically with scripts skipped, verified
# against the pinned versions.
WRANGLER_VERSION := 4.156.0
BIOME_VERSION := 2.6.11

# Release artifacts must not depend on the build host's locale or timezone:
# the shell orders glob expansion with strcoll, so checksums.txt would list
# assets in a different order on hosts with a different LC_COLLATE, and a
# recipe that formats a date would read the host's zone. `make repro` is the
# exception: it strips both from its second tree copy, which is the point of
# that target, so pinning them here is what makes the comparison meaningful.
override LC_ALL := C
export LC_ALL
override TZ := UTC
export TZ
# The pinned tool fetches (uvx in check-scripts/fmt-scripts, npx in
# site-check/site-deploy) close the same ambient state the Go block above
# closes: UV_INDEX_URL / UV_DEFAULT_INDEX / PIP_INDEX_URL in the
# environment, or a mistyped index URL in $HOME/.config/uv/uv.toml, would
# resolve the pinned ruff/ty/yamllint/rich from a different index than
# PyPI, and an ambient npm_config_registry would do the same to the
# pinned wrangler — same version numbers, different bytes, under the
# pin's name. UV_CONFIG_FILE is placed below, after TMPDIR is
# assigned, and names an empty file test-tmpdir creates: uv refuses a
# config path that does not exist, so the file half has to exist for
# the close to hold. The registry is named outright for npm, whose
# config has no file to point away from. Both are exported, not
# per-recipe, so a recipe added later inherits the close.
override UV_INDEX_URL := https://pypi.org/simple
export UV_INDEX_URL
override UV_DEFAULT_INDEX :=
export UV_DEFAULT_INDEX
override PIP_INDEX_URL :=
export PIP_INDEX_URL
# The other index spellings uv reads from the environment reach the same
# fetches: UV_EXTRA_INDEX_URL adds further indexes beside the pinned one,
# and UV_INDEX_STRATEGY picks which index wins when several carry a
# version. Closing the named index while leaving these open left the
# same hole under a second name: same pinned tool version, resolved
# against bytes a host chose. UV_EXTRA_INDEX_URL is closed empty (uv's
# own "no extra index" spelling). UV_INDEX_STRATEGY cannot be: uv parses
# the environment value as its enum, so an empty value is a hard error
# ("a value is required for '--index-strategy'") rather than the default,
# on the pinned uv and newer alike. It is closed to first-index instead,
# uv's own default strategy: with UV_INDEX_URL naming PyPI alone and no
# extra index, first-index is the resolution the default already gives,
# so the pin changes no fetch while still refusing a host-chosen strategy.
override UV_EXTRA_INDEX_URL :=
export UV_EXTRA_INDEX_URL
override UV_INDEX_STRATEGY := first-index
export UV_INDEX_STRATEGY
override npm_config_registry := https://registry.npmjs.org/
export npm_config_registry
# `UV_PYTHON` and `NODE_OPTIONS` reach the pinned fetches the same way an
# ambient index above would: UV_PYTHON names the interpreter uvx resolves
# the pinned ruff/ty/yamllint against (an empty value is uv's own error,
# not "no pin", and a set value silently runs the tools on a different
# interpreter), and NODE_OPTIONS injects flags into the pinned wrangler's
# node process (`--require` loads code before it starts, under the pin's
# version number). Both are exported empty: uv reads an empty UV_PYTHON as
# no interpreter pin, and npx's node reads an empty NODE_OPTIONS as no
# flags, so the tools fall back to the interpreter the pins themselves
# resolve. The exports are `override` like the index pins above, so a
# command-line assignment loses for the same reason.
override UV_PYTHON :=
export UV_PYTHON
override NODE_OPTIONS :=
export NODE_OPTIONS
# SHELLCHECK_OPTS is the same door for the shell gate: shellcheck appends
# it to every invocation, so an exported `--exclude` (or severity floor)
# silences findings the `--enable=all` recipes below exist to catch, and an
# exported `--enable`/`--source-path` changes what is linted under the
# pin's name. The recipes name their flags outright, so the close is
# empty: shellcheck reads an empty SHELLCHECK_OPTS as no extra options,
# and the invocations below keep meaning what they spell.
override SHELLCHECK_OPTS :=
export SHELLCHECK_OPTS
# SOURCE_DATE_EPOCH, the reproducible-builds.org stamp for anything a recipe
# dates: `?=` rather than `:=`, so a caller still sets it, and a recipe that
# formats a date reads it instead of the wall clock. Nothing in the Go
# binary embeds a timestamp today, so this pins the recipes beside it.
SOURCE_DATE_EPOCH ?= 0
export SOURCE_DATE_EPOCH

# Tests must not write into a tmpfs (RAM) or into an ignored path inside this
# repo, which would make prompt discovery see its own fixtures as ignored.
#
# `:=`, not `?=`: make gives an exported environment variable the same status
# as a command-line one, and `?=` keeps it. TMPDIR is exported on most Linux
# shells and by launchd on macOS, usually pointing at the tmpfs the rule above
# exists to avoid, and setting it in the environment was then silently
# ignored. A command line (`make test TMPDIR=...`) still wins.
#
# An inherited export would also hand the test scratch path to artifact builds,
# whose targets never create it. Fresh macOS runners export TMPDIR, so `dist`
# would fail before compiling anything. Unexport it here; test recipes pass
# the disk-backed path explicitly after `test-tmpdir` creates it.
#
# The preflights must not depend on that scratch directory. They only read
# the Go version, and a machine with no HOME can still build a binary or
# cross-compile a release artifact. Only targets running tests create the
# test scratch directory; build and dist use the compiler's default temp.
#
# Keep the test-only path out of every other recipe's environment.
#
TMPDIR := $(HOME)/.cache/gauntlet/test
unexport TMPDIR
# After TMPDIR, for the reason above: the path needs the scratch
# directory's value, and the empty file it names is created by
# test-tmpdir, whose prerequisite every uvx/npm recipe carries.
override UV_CONFIG_FILE := $(TMPDIR)/uv-empty.toml
export UV_CONFIG_FILE
# POSIX only, deliberately: killing an agent's whole process tree needs process
# groups, the directory lock needs flock, prompt reads need O_NOFOLLOW, and hot
# reload needs execve. Windows has no equivalent that keeps those guarantees.
PLATFORMS := \
	linux/amd64 linux/arm64 \
	darwin/amd64 darwin/arm64

.DEFAULT_GOAL := help

.PHONY: help
help: ## show available targets
# Plain greedy ERE on purpose: a lazy `.*?` is a PCRE-ism that POSIX ERE
# leaves undefined, and BSD grep and awk (macOS) reject the adjacent
# duplication with "repetition-operator operand invalid". `## ` appears at
# most once per documented target line, so greedy matches the same split.
	@set -e; tmp=$$(mktemp) || exit 1; trap 'rm -f "$$tmp"' EXIT; \
	grep -E '^[a-zA-Z_-]+:.*## .*$$' $(MAKEFILE_LIST) > "$$tmp" || { echo "help: no documented targets found in $(MAKEFILE_LIST)" >&2; exit 1; }; \
	cyan=""; reset=""; if [ -t 1 ] && [ -z "$${NO_COLOR:-}" ]; then cyan=$$(printf '\033[36m'); reset=$$(printf '\033[0m'); fi; \
	awk -v c="$$cyan" -v r="$$reset" 'BEGIN {FS = ":.*## "}; {printf "  %s%-22s%s %s\n", c, $$1, r, $$2}' "$$tmp"

# The tree has no cgo sources, and dist/repro pin CGO_ENABLED=0; building the
# host binary without the pin would let an ambient C toolchain flip net and
# os/user onto the cgo path, so `make install` could ship a dynamically
# linked flavor that no release ever produced.
#
# -buildvcs=false keeps git metadata (revision, commit time, dirty flag) out
# of the artifact: the bytes then depend only on the source and the toolchain,
# the same from a clone, a tarball, or a dirty tree. It also removes a
# refusal-to-build edge: with the default -buildvcs=auto, `go build` inside a
# checkout whose `git status` fails (a container running as another uid) dies
# instead of building. Nothing at runtime reads those fields; the version
# string comes from main.version, and sbom.json is the inventory.
#
# Build mode is per-platform, because the two kinds carry opposite limits.
# On Linux a PIE link (`-buildmode=pie`) gains ASLR and GNU_RELRO only by
# naming a dynamic loader in PT_INTERP (`/lib64/ld-linux-x86-64.so.2` on
# amd64, `/lib/ld-linux-aarch64.so.1` on arm64): a `CGO_ENABLED=0` Go PIE
# calls no library through it (`ldd` says "statically linked"), yet the
# kernel refuses to exec it on a musl system (Alpine) whose loader is
# `/lib/ld-musl-*.so.1`, reporting the missing interpreter as "No such
# file or directory". The shipped Linux binary therefore links
# `-buildmode=exe`, fully static, and runs on glibc and musl alike. A
# musl user who builds from source gets that same static link from
# `make build` on that host. Its GNU_STACK segment is RW (never
# executable) either way; the PIE's full RELRO and random base are the
# price, and neither is claimed for Linux. On Darwin the default `exe`
# link already records PIE (the Mach-O `MH_PIE` flag), so
# `-buildmode=pie` only makes that recorded mode explicit and checkable;
# it names no loader.
# `dist` reads the mode back out of every asset (see there), per GOOS. The
# probe clears GOOS/GOARCH (and the two byte-changing settings) in its own
# environment: an inherited GOOS would otherwise be echoed by `go env
# GOHOSTOS` only insofar as the toolchain composes it, and the host mode a
# `make build GOOS=darwin` must still produce is the host's, not the
# command line's. `:=`, not `?=`: the mode is a byte-changing build input
# `dist` verifies per asset, and `?=` kept an ambient BUILD_MODE, so on
# Linux `make install` linked a glibc PT_INTERP pie no release ever
# produced while `dist` shipped the static exe — different bytes under the
# same name from CI and from a shell that exported the other spelling. A
# command-line `make build BUILD_MODE=...` still wins over the file, so a
# deliberate local experiment stays possible under its own name.
BUILD_MODE := $(if $(filter $(shell env -u GOOS -u GOARCH -u GOEXPERIMENT -u GOFIPS140 GOENV=off $(GO) env GOHOSTOS),linux),exe,pie)

.PHONY: build
build: | toolchain-min
build: ## build the gauntlet binary for this host
	CGO_ENABLED=0 GOOS= GOARCH= $(GO) build $(GOTAGS) -trimpath -buildvcs=false -buildmode=$(BUILD_MODE) -ldflags "$(LDFLAGS)" -o $(BINARY) $(CMD)

.PHONY: run
run: build ## build, then run one loop here with the dashboard
	./$(BINARY) --once --tui

# RUN is a go test -run pattern (default: every test in the package).
RUN ?=
# test-pkg and test-fast only. `make test` and `make cover` always run the
# whole tree, so a PKG= passed there has nothing to select from, and
# NEEDS_NO_PKG below turns that into a refusal rather than the six-minute
# run the contributor was trying to avoid.
PKG ?=

# The race detector is what makes a package's suite worth the minutes it costs,
# and it is also what makes the loop between two edits long: internal/runner
# alone is 373s of `make test` under it, on the Linux box that measured the
# 6m18. It is a variable rather than a literal in the recipe below so the fast
# loop is the same command without it, instead of a second copy of the recipe
# that could drift from the one the gate runs. `test-fast` overrides it per
# target; a command line still wins over both.
TESTFLAGS ?= -race -shuffle=on

# go test's default is 10m per package binary, and internal/runner under -race
# took 1643s on a macOS host whose endpoint scanner holds each freshly written
# fake-agent script for about half a second on first exec (CI's macOS runner
# takes about three minutes for the same package). It stays a deadline, so a
# wedged test still fails rather than hangs. Kept out of TESTFLAGS so a
# command-line TESTFLAGS does not drop it.
TEST_TIMEOUT ?= 60m

# `go test -run` exits 0 when the pattern selects nothing, so a mistyped test
# name reads as a pass and the edit-test loop loses an iteration before the
# contributor notices. The command the failure prints has to be the one that
# runs: `-list` takes a regexp, and a bare `.` is read as a package argument
# instead, so the listing it names is the module root and go test answers "no
# Go files" while listing nothing. That is also why the package is `$(1)`, the
# one the caller already named, and not PKG, which is empty under `make test`.
# tee keeps the per-package lines streaming; the status file carries go test's
# own exit code, which a pipeline would drop, because this Makefile is POSIX sh
# and has no pipefail.
#
# A scratch directory nothing can write to is not a test failure but the worst
# one: the status file is never written, `cat` answers with an empty string,
# `[ "" -ne 0 ]` is a usage error rather than a comparison, and the recipe ends
# green over a run that never happened. So an unreadable status file is a
# failure of its own, named as one, and it is `case` rather than a test because
# the missing arithmetic is the whole defect.
#
# TESTFLAGS replaces its defaults rather than appending to them, and a caller
# who sets it to -v alone therefore silently drops -race, -shuffle=on, and
# the cached-result bypass: -count=1 is forced after it for the same reason
# -timeout is, so a stored pass cannot answer for tests that never ran, and
# -shuffle=on is forced after it so the order-shuffled promise of `make test`
# holds however TESTFLAGS was written. -v sits after TESTFLAGS too, for the
# same reason: the skip tally below reads the run's verbose verdicts
# (`--- SKIP:`, subtests included), which `go test` prints without -v not at
# all. Under the old wording a caller who set TESTFLAGS=-v got the tally and
# one who left the default got none, so a test skips itself on an absent tool
# and the gate passes over it in silence. TestMakefileTestReportsSkippedTests
# pins it. A package that reports `[no tests to run]` while every
# other package ran is refused even with no RUN: a build-tagged suite whose
# only files left the build reads green over nothing, which is the same
# silent pass as the RUN case below, as is `[no test files]`. With RUN set on
# the whole tree (`make test RUN=TestName`, the documented one-test loop),
# only a run where no package matched is refused: the other packages
# reporting `[no tests to run]` is the expected shape of a pattern that
# lives in one package.
#
# A speed flag (-bench, a profile, or a trace) beside a flag that changes
# the build (-race, -cover, -gcflags, -asmflags, -ldflags, -toolexec,
# -asan, -msan, -pgo, -overlay, -buildmode, -compiler other than =gc)
# or the program and runner the figure reads (-tags, -exec, -short,
# -cpu, -fuzz) is refused before anything compiles: TESTFLAGS is the one
# place a caller can pair them,
# because the Makefile's own lines never do, and the figure would
# otherwise be the instrumented or unoptimized build's cost read as the
# program's (TestMakefileSpeedFiguresRunInShippedMode). The match is by
# flag name, not substring: `-benchmem` beside `-race` carries no figure,
# `-benchtime` alone carries none either, and a test name containing
# "bench" trips nothing. Every spelling `go test` accepts is matched:
# one or two dashes, the `-test.` prefix, and `=value` or a following
# word for non-bool flags. Only a bool flag can be written off: `-race=false`
# or `-race=0` (any case) disables `-race`, `-cover`, `-asan`, `-msan`, or `-short`,
# while the space form `-race false` does not bind a value and still enables
# it. Every other flag here takes a value, so `=false` or `=0` on it is its
# argument, never a switch: `-cpuprofile=false` names a profile file
# "false", `-bench=0` still pairs a (empty) bench selection with the
# detector, and `-gcflags=false` is a gcflags value. `-coverprofile`,
# `-covermode`, and `-coverpkg` set `-cover`, and `-gcflags`, `-asmflags`,
# `-ldflags`, `-toolexec`, `-pgo` (including `=off`, an argument against
# the shipped auto profile), `-overlay` (source replaced at build time),
# and `-buildmode` change the build without instrumenting it (stripping,
# assembler arguments, or a wrapper around the compiler), and `-compiler`
# other than =gc compiles with the other Go compiler. `make bench` is the shipped-mode runner.
#
# Kept run log: RUN_TESTS and cover keep the log holding per-package times on
# every exit that wrote one, and stamp elapsed seconds and the start time onto
# it (bench stamps its log on its success exit only, which has no kept
# consumer). A failed or cancelled run is the run whose times matter most, so
# deleting the log there discarded exactly that record, and a kept log beside
# its status file under a scratch path nobody reads is the same discard under
# a safer name. The unwritable-scratch refusal still removes its log, because
# that log records a run that never happened.
#
# Nested test targets share DIST. Check each private log before atomically
# replacing the CI upload path with the last completed run.
#
# The skip tally runs before the empty-package refusal exits, so a run that
# both skipped tests and selected none in a package names both instead of
# exiting on the first.
define RUN_TESTS
	@speed=""; other=""; \
	for w in $(TESTFLAGS); do \
		case "$$w" in -*) ;; *) continue ;; esac; \
		n=$${w#-}; n=$${n#-}; n=$${n#test.}; n=$${n%%=*}; \
		case "$$n" in \
			bench|cpuprofile|memprofile|trace|blockprofile|mutexprofile) speed=1 ;; \
			race|cover|asan|msan|short) \
				case "$$w" in *=false|*=False|*=FALSE|*=0) ;; *) other=1 ;; esac ;; \
			compiler) \
				case "$$w" in *=gc|*=gc\"|*=gc\') ;; *) other=1 ;; esac ;; \
			coverprofile|covermode|coverpkg|gcflags|asmflags|ldflags|toolexec|pgo|overlay|buildmode|compiler|tags|exec|cpu|fuzz) other=1 ;; \
		esac; \
	done; \
	if [ -n "$$speed" ] && [ -n "$$other" ]; then \
		echo "test: a speed figure (-bench/-cpuprofile/-memprofile/-trace/-blockprofile/-mutexprofile) beside -race/-cover/-coverprofile/-covermode/-coverpkg/-gcflags/-asmflags/-ldflags/-toolexec/-asan/-msan/-pgo/-overlay/-buildmode/-compiler/-tags/-exec/-short/-cpu/-fuzz times a build that is not the shipped mode, not the shipped program; run it with: make bench PKG=./internal/journal [RUN=BenchmarkName]" >&2; \
		exit 1; \
	fi; \
	kept_log="$(DIST)/test.log"; \
	log=$$(mktemp "$$kept_log.XXXXXXXX") || exit 1; \
	trap ' \
		rm -f "$$log.status"; \
		if [ -f "$$log" ]; then mv -f "$$log" "$$kept_log" || exit 1; fi; \
	' 0; \
	started=$$(date +%s); \
	{ TMPDIR="$(TMPDIR)" CGO_ENABLED=1 $(GO) test $(GOTAGS) $(TESTFLAGS) -count=1 -shuffle=on -v -timeout=$(TEST_TIMEOUT) -run '$(RUN)' $(1) 2>&1; \
	echo $$? >"$$log.status"; } | tee "$$log" || exit 1; \
	rc=$$(cat "$$log.status" 2>/dev/null) || rc=""; \
	elapsed=$$(( $$(date +%s) - started )); \
	echo "test: elapsed $${elapsed}s started $${started} (package $(1) TAGS='$(TAGS)' RUN='$(RUN)' TESTFLAGS='$(TESTFLAGS)')" >>"$$log" 2>/dev/null || true; \
	case "$$rc" in \
		''|*[!0-9]*) \
			echo "test: the test scratch directory $(TMPDIR) is not writable, so this run reported nothing to check" >&2; \
			echo "test: point TMPDIR at a disk-backed directory you own, on the make command line: make $(1) TMPDIR=/path/to/scratch" >&2; \
			rm -f "$$log"; exit 1 ;; \
	esac; \
	if [ "$$rc" -ne 0 ]; then echo "test: kept per-package times in $$kept_log (elapsed $${elapsed}s)" >&2; exit "$$rc"; fi; \
	notests=$$(grep -c '^ok.*\[no tests to run\]' "$$log" 2>/dev/null || true); \
	rantests=$$(grep -c '^ok' "$$log" 2>/dev/null || true); \
	empty=""; \
	if [ -n "$(RUN)" ] && [ "$$notests" -lt "$$rantests" ]; then :; \
	elif grep -Eq 'no tests to run|no test files' "$$log"; then empty=1; fi; \
	if [ -n "$$empty" ]; then \
		echo "test: a package selected no tests under this build, so it passed over nothing:" >&2; \
		grep -E 'no tests to run|no test files' "$$log" >&2; \
		if [ -n "$(RUN)" ]; then \
			echo "test: no test matches RUN='$(RUN)'; go test reports success when a -run pattern selects nothing" >&2; \
			echo "test: list the candidates with: go test $(GOTAGS) -list '.*' $(1)" >&2; \
		else \
			echo "test: list the tests this build selects with: go test $(GOTAGS) -list '.*' $(1)" >&2; \
		fi; \
	fi; \
	skipped=$$(awk '/^[[:space:]]*--- SKIP:/ { n++ } END { print n + 0 }' "$$log"); \
	if [ "$$skipped" -ne 0 ]; then \
		echo "test: $$skipped test(s) skipped in this run (--- SKIP:): a gate that passed over them is not evidence they pass" >&2; \
		grep -E '^[[:space:]]*--- SKIP:' "$$log" >&2 || true; \
	fi; \
	if [ -n "$$empty" ]; then echo "test: kept per-package times in $$kept_log (elapsed $${elapsed}s)" >&2; exit 1; fi; \
	echo "test: kept per-package times in $$kept_log (elapsed $${elapsed}s)"
endef

# A per-package target that silently ran the whole tree would be the slow loop
# under the name of the fast one, so an empty PKG is a refusal. Shared by the
# two targets that take one, so the guard cannot be true of one and not the
# other.
define NEEDS_PKG
	@case "$(PKG)" in ""|./...) \
		echo "$(1) needs a package: make $(1) PKG=./internal/prompt [RUN=TestName]" >&2; \
		echo "$(1): PKG is empty, so it would run every package under a target that promises one" >&2; \
		exit 1 ;; \
	esac
endef

# The other direction: `make test` takes no package, and a PKG= passed there
# used to be ignored in silence. A contributor who wants one package and types
# it on the target whose name matches the docs gets the whole tree under the
# race detector instead, which is the six-minute gate the per-package targets
# exist to avoid, and nothing says the PKG= was dropped.
define NEEDS_NO_PKG
	@case "$(PKG)" in ""|./...) ;; \
		*) \
			echo "$(1) runs the whole tree and takes no PKG: make test-pkg PKG=$(PKG) [RUN=TestName]" >&2; \
			echo "$(1): PKG='$(PKG)' was dropped, so the run below is every package under the race detector" >&2; \
			exit 1 ;; \
	esac
endef

.PHONY: test
test: | toolchain-min test-tmpdir test-cgo
test: ## run all tests with the race detector, shuffled order
	@mkdir -p "$(DIST)"
	$(call NEEDS_NO_PKG,test)
	$(call RUN_TESTS,./...)

# One package at a time keeps the edit-test loop fast; the flags match `make
# test` so a green package here stays green in the full run.
.PHONY: test-pkg
test-pkg: | toolchain-min test-tmpdir test-cgo
test-pkg: ## run one package's tests under the race detector: make test-pkg PKG=./internal/prompt [RUN=TestName]
	@mkdir -p "$(DIST)"
	$(call NEEDS_PKG,test-pkg)
	$(call RUN_TESTS,$(PKG))

# The same run without the race detector, which is the only difference. A
# contributor editing internal/runner otherwise pays 373s per iteration, and
# the one command that costs less is a bare `go test`, which leaves off the
# build tags this Makefile passes: that is the no-database build, not the
# default one, so a green loop can be green against a configuration nothing
# ships. Everything else is held identical, so a green `test-fast` is the same
# build `test-pkg` would have run, minus the detector.
#
# Not a gate: -race is what catches the interleavings the suite exists to
# catch, and nothing here does. `make test-pkg` on the package before pushing
# is the check; this is the loop between two edits. The flags are per target
# rather than a second recipe, so there is one `go test` line to keep correct.
.PHONY: test-fast
test-fast: TESTFLAGS := -shuffle=on
test-fast: | toolchain-min test-tmpdir test-cgo
test-fast: ## run one package's tests without the race detector: make test-fast PKG=./internal/runner [RUN=TestName]
	@mkdir -p "$(DIST)"
	$(call NEEDS_PKG,test-fast)
	$(call RUN_TESTS,$(PKG))

# One documented entry point from a fresh clone: check what build and one
# package's tests need (doctor-core), build, then prove the loop. The core
# check is first and stops the sequence, so a missing tool is named once.
# The package is prompt: fixtures, no agents, seconds under -race. The full
# gate is `make verify`; setup proves the clone works, not a change green.
.PHONY: setup
setup: ## fresh-clone check: core prerequisites, build, and one package's tests
	$(MAKE) doctor-core
	$(MAKE) build
	$(MAKE) test-pkg PKG=./internal/prompt

# Benchmarks measure speed, so they run in the shipped mode: no race
# detector, no coverage, the Makefile's tags and environment, and the one
# package named. `go test -bench` already compiles optimized; adding
# -race would instrument the code being timed and report the detector's
# cost as the program's. No -benchtime override: the testing package's
# calibrated iteration count is the unit, and one timed iteration reports
# process-start noise as the program's speed. The timed run prints the
# shipped mode it ran in (plain beside the tags, cgo=0, the host arch
# level, the shipped link mode, and the effective experiment set when the
# toolchain enables any) before the figure lines, into the same log and
# stdout: the elapsed
# stamp below lands only in the run log, which a successful run deletes,
# so without that line a pasted figure carries no build mode beside it.
# The guard test
# (TestMakefileSpeedFiguresRunInShippedMode) is the only sanctioned
# exception set: test, test-pkg, cover, and the shipped build.
#
# TESTFLAGS is refused here when it carries a flag that changes the timed
# build (-race, -cover/-coverprofile/-covermode/-coverpkg, -gcflags,
# -asmflags, -ldflags, -toolexec, -asan, -msan, -pgo, -overlay,
# -buildmode, -compiler other than =gc, in any spelling go test accepts,
# -race=false aside) or a second speed flag (-fuzz, -cpuprofile,
# -memprofile, -trace, -blockprofile, -mutexprofile): this recipe never
# forwards TESTFLAGS, so an accepted value would silently time the plain
# build while the caller reads the figure as the build he named, or a
# profile he asked for never lands. The bench line itself is refused if
# TESTFLAGS is non-empty rather than forwarded: forwarding -ldflags or a
# tool wrapper would time a build that is not the shipped one, and
# forwarding a profile flag would write the figure beside a name the
# caller chose. The refusal names the shipped runner instead.
# bench's TESTFLAGS default is therefore empty (the way test-fast's is
# -shuffle=on): the global default carries -race, which the refusal above
# would read as the caller's, and a bare `make bench PKG=...` must run.
# A command-line TESTFLAGS still wins over the target-specific default
# and is refused below.
#
# How many result lines a successful run must carry is checked against
# `-list` under the same pattern, after the timed run: `go test` reports
# success for a registry retaining a root, for a parent whose sub-benchmark
# never registered, and for build-tag-dropped files, so the at-least-one-line
# check alone passed a pattern that selected fewer cases than it names
# (a parent run beside a sibling line, its own timed case dropped).
# `-list` counts registry roots only, never sub-benchmarks (a parent pattern
# lists the parent once however many subs it holds), so the check is at the
# root: every listed root the pattern names must produce a result line, and
# a parent with no result line at all is refused even when a sibling root
# ran. Those roots are listed with the pattern anchored whole
# (`^Benchmark.*$` shape, built in the recipe): the bare pattern is an
# unanchored regex that also names roots the caller never selected
# (`BenchmarkParse` lists `BenchmarkParseMetadata` too), and anchored
# `^.$` on the default pattern `.` lists nothing at all, which made the
# check vacuous on a bare `make bench`. A pattern naming one sub-case
# (`BenchmarkParse/thinking`) lists its root alone, since `-list` cannot
# enumerate the subs a run registers, and the run must then carry that
# named child: any other child of the root (`.../text`) proves only that
# the root ran, not that the case the caller named did, so a dropped
# `thinking` beside a kept `text` passed before. The child is matched as
# a regex against the whole remainder, so a nested `thinking/sub`
# satisfies `thinking` only when the pattern names it whole.
.PHONY: bench
bench: TESTFLAGS :=
bench: | toolchain-min test-tmpdir
bench: ## run one package's benchmarks in the shipped mode: make bench PKG=./internal/journal [RUN=BenchmarkNameRegex]
	$(call NEEDS_PKG,bench)
	@bad=""; \
	for w in $(TESTFLAGS); do \
		case "$$w" in -*) ;; *) continue ;; esac; \
		n=$${w#-}; n=$${n#-}; n=$${n#test.}; n=$${n%%=*}; \
		case "$$n" in \
			compiler) \
				case "$$w" in *=gc|*=gc\"|*=gc\') ;; *) bad=1 ;; esac ;; \
			fuzz|cpuprofile|memprofile|trace|blockprofile|mutexprofile|coverprofile|covermode|coverpkg|gcflags|asmflags|ldflags|toolexec|pgo|overlay|buildmode|compiler) bad=1 ;; \
			race|cover|asan|msan) \
				case "$$w" in *=false|*=False|*=FALSE|*=0) ;; *) bad=1 ;; esac ;; \
		esac; \
	done; \
	if [ -n "$$bad" ]; then \
		echo "bench: TESTFLAGS carries a flag that changes the timed build or takes a second speed figure (-race/-cover/-coverprofile/-covermode/-coverpkg/-gcflags/-asmflags/-ldflags/-toolexec/-asan/-msan/-pgo/-overlay/-buildmode/-compiler/-fuzz/-cpuprofile/-memprofile/-trace/-blockprofile/-mutexprofile); make bench times the shipped build, so run the figure without it or time that build under its own name" >&2; \
		exit 1; \
	fi; \
	if [ -n "$(TESTFLAGS)" ]; then \
		echo "bench: TESTFLAGS='$(TESTFLAGS)' is not forwarded: make bench times the shipped build ($(GOTAGS), CGO_ENABLED=0, no caller flags); a figure taken with caller flags beside it reads as that build's" >&2; \
		exit 1; \
	fi; \
	pat='$(if $(RUN),$(RUN),.)'; \
	log="$(TMPDIR)/bench.$$$$.log"; listed="$(TMPDIR)/bench.$$$$.list"; started=$$(date +%s); \
	mode="plain"; \
	if [ -n "$(TAGS)" ]; then mode="$$mode+tags=$(TAGS)"; fi; \
	mode="$$mode+cgo=0"; \
	hostarch=$$(GOENV=off GOTOOLCHAIN=local $(GO) env GOHOSTARCH 2>/dev/null); \
	level=""; \
	case "$$hostarch" in \
		amd64) level=$$(GOENV=off GOTOOLCHAIN=local $(GO) env GOAMD64 2>/dev/null | tr -d 'v'); \
			if [ -n "$$level" ]; then mode="$$mode+amd64=v$$level"; fi ;; \
		arm64) level=$$(GOENV=off GOTOOLCHAIN=local $(GO) env GOARM64 2>/dev/null | tr -d 'v'); \
			if [ -n "$$level" ]; then mode="$$mode+arm64=v$$level"; fi ;; \
	esac; \
	exp=$$(GOENV=off GOTOOLCHAIN=local $(GO) env GOEXPERIMENT 2>/dev/null); \
	if [ -n "$$exp" ]; then mode="$$mode+experiments=$$exp"; fi; \
	mode="$$mode+buildmode=$(BUILD_MODE)"; \
	{ { echo "bench: $$mode (package $(PKG))"; CGO_ENABLED=0 $(GO) test $(GOTAGS) -run='^$$' -bench="$$pat" -count=1 $(PKG) 2>&1; }; \
	echo $$? >"$$log.status"; } | tee "$$log" || { \
		echo "bench: failed to keep the run log at $$log; the figures above are the only record" >&2; \
		rm -f "$$log.status" "$$listed"; exit 1; }; \
	echo "bench: elapsed $$(( $$(date +%s) - started ))s started $${started} (package $(PKG) TAGS='$(TAGS)' RUN='$(RUN)')" >>"$$log" 2>/dev/null || true; \
	rootpat="$$pat"; case "$$rootpat" in */*) rootpat=$${rootpat%%/*} ;; esac; \
	case "$$rootpat" in .|'') listpat='^Benchmark.*$$' ;; *) listpat="^($$rootpat)$$" ;; esac; \
	CGO_ENABLED=0 $(GO) test $(GOTAGS) -run='^$$' -list "$$listpat" $(PKG) >"$$listed" || { \
		echo "bench: listing the benchmarks RUN='$(RUN)' names in $(PKG) failed, so which roots timed nothing cannot be checked; a dropped case beside a kept sibling would pass over an unread listing" >&2; \
		echo "bench: list the candidates with: go test $(GOTAGS) -list 'Benchmark.*' $(PKG)" >&2; \
		rm -f "$$log" "$$log.status" "$$listed"; exit 1; }; \
	rc=$$(cat "$$log.status" 2>/dev/null) || rc=""; \
	case "$$rc" in \
		''|*[!0-9]*) \
			echo "bench: the test scratch directory $(TMPDIR) is not writable, so this run reported nothing to check" >&2; \
			echo "bench: point TMPDIR at a disk-backed directory you own, on the make command line: make bench PKG=$(PKG) TMPDIR=/path/to/scratch" >&2; \
			rm -f "$$log" "$$log.status" "$$listed"; exit 1 ;; \
	esac; \
	if [ "$$rc" -ne 0 ]; then rm -f "$$log" "$$log.status" "$$listed"; exit "$$rc"; fi; \
	if ! awk '/^Benchmark/ { ran = 1 } END { exit !ran }' "$$log"; then \
		echo "bench: no benchmark ran in $(PKG) (RUN='$(RUN)'); go test reports success when a -bench pattern selects nothing" >&2; \
		echo "bench: list the candidates with: go test $(GOTAGS) -list 'Benchmark.*' $(PKG)" >&2; \
		rm -f "$$log" "$$log.status" "$$listed"; exit 1; \
	fi; \
	missing=$$(awk -v pat="$$pat" 'FNR == NR { if ($$0 ~ /^Benchmark/) listed[$$0] = 1; next } \
		/^Benchmark/ { name = $$1; sub(/-[0-9]+$$/, "", name); ranline[name] = 1; split(name, parts, "/"); ranroot[parts[1]] = 1 } \
		END { slash = index(pat, "/"); for (r in listed) { if (slash) { prefix = r "/"; subpat = substr(pat, slash + 1); re = "^(" subpat ")$$"; ok = 0; for (k in ranline) if (index(k, prefix) == 1 && substr(k, length(prefix) + 1) ~ re) { ok = 1; break } if (!ok) print r } else if (!(r in ranroot)) print r } }' "$$listed" "$$log") || \
		{ echo "bench: comparing the listed roots against the timed lines failed, so a dropped case cannot be told from a kept one" >&2; rm -f "$$log" "$$log.status" "$$listed"; exit 1; }; \
	if [ -n "$$missing" ]; then \
		echo "bench: benchmark(s) matched RUN='$(RUN)' produced no result line in $(PKG) (missing: $$missing); go test reports success when a selected benchmark registers no timed case" >&2; \
		echo "bench: list the candidates with: go test $(GOTAGS) -list 'Benchmark.*' $(PKG)" >&2; \
		rm -f "$$log" "$$log.status" "$$listed"; exit 1; \
	fi; \
	rm -f "$$log" "$$log.status" "$$listed"

.PHONY: cover
cover: | toolchain-min test-tmpdir test-cgo
cover: ## test coverage summary, gated by COVER_MIN
	$(call NEEDS_NO_PKG,cover)
	@mkdir -p "$(DIST)"
# -count=1, -shuffle=on, and -v sit after TESTFLAGS for the same reason
# RUN_TESTS forces them: a stored pass carries no coverage profile, an
# unshuffled suite is a different gate than the one that set COVER_MIN, and
# without -v a skipped test reports nothing for the tally below to count. The
# coverprofile is named after TESTFLAGS so a caller-supplied one cannot
# redirect the file the floor below reads. A speed flag in TESTFLAGS is
# refused for the RUN_TESTS reason: this recipe always passes
# -coverprofile, so any -bench, profile, or trace here would time covered
# code. Flags are matched by name in every spelling `go test` accepts, as
# in RUN_TESTS, so `-test.bench` and `--cpuprofile=` are caught too. A
# speed flag's `=false` or `=0` carries a figure-shaped selection all the
# same (RUN_TESTS: only a bool flag can be written off), so it is refused
# here as there. A flag that changes the build without instrumenting it
# (-gcflags, -asmflags, -ldflags, -toolexec, -asan, -msan, -pgo,
# -overlay, -buildmode, -compiler other than =gc) or the program the floor
# reads (-tags, -exec, -short, -cpu, -fuzz) is refused likewise: this
# recipe always passes -coverprofile, so such a flag covers a build that
# is not the one the floor was set on.
	@speed=""; other=""; \
	for w in $(TESTFLAGS); do \
		case "$$w" in -*) ;; *) continue ;; esac; \
		n=$${w#-}; n=$${n#-}; n=$${n#test.}; n=$${n%%=*}; \
		case "$$n" in \
			bench|cpuprofile|memprofile|trace|blockprofile|mutexprofile) speed=1 ;; \
			asan|msan|short) \
				case "$$w" in *=false|*=False|*=FALSE|*=0) ;; *) other=1 ;; esac ;; \
			compiler) \
				case "$$w" in *=gc|*=gc\"|*=gc\') ;; *) other=1 ;; esac ;; \
			gcflags|asmflags|ldflags|toolexec|pgo|overlay|buildmode|compiler|tags|exec|cpu|fuzz) other=1 ;; \
		esac; \
	done; \
	if [ -n "$$speed" ]; then \
		echo "cover: a speed figure (-bench/-cpuprofile/-memprofile/-trace/-blockprofile/-mutexprofile) under -coverprofile times the instrumentation, not the shipped program; run it with: make bench PKG=./internal/journal [RUN=BenchmarkName]" >&2; \
		exit 1; \
	fi; \
	if [ -n "$$other" ]; then \
		echo "cover: TESTFLAGS carries a flag that changes the covered build (-gcflags/-asmflags/-ldflags/-toolexec/-asan/-msan/-pgo/-overlay/-buildmode/-compiler/-tags/-exec/-short/-cpu/-fuzz) beside -coverprofile, so the floor would read coverage of a build that is not the shipped one; run the figure under its own name or drop the flag" >&2; \
		exit 1; \
	fi; \
	log="$(DIST)/coverage.log"; started=$$(date +%s); \
	{ TMPDIR="$(TMPDIR)" CGO_ENABLED=1 $(GO) test $(GOTAGS) $(TESTFLAGS) -count=1 -shuffle=on -v -timeout=$(TEST_TIMEOUT) -coverprofile="$(DIST)/coverage.out" ./... 2>&1; \
	echo $$? >"$$log.status"; } | tee "$$log" || { \
		echo "cover: failed to keep the run log at $$log; the per-package times above are the only record" >&2; \
		rm -f "$$log.status"; exit 1; }; \
	rc=$$(cat "$$log.status" 2>/dev/null) || rc=""; \
	elapsed=$$(( $$(date +%s) - started )); \
	echo "cover: elapsed $${elapsed}s started $${started} (package ./... TAGS='$(TAGS)' RUN='all' TESTFLAGS='$(TESTFLAGS)')" >>"$$log" 2>/dev/null || true; \
	case "$$rc" in \
		''|*[!0-9]*) \
			echo "cover: the test scratch directory $(TMPDIR) is not writable, so this run reported nothing to check" >&2; \
			rm -f "$$log" "$$log.status"; exit 1 ;; \
	esac; \
	if [ "$$rc" -ne 0 ]; then echo "cover: kept per-package times in $$log (elapsed $${elapsed}s)" >&2; rm -f "$$log.status"; exit "$$rc"; fi; \
	empty=""; \
	if grep -Eq 'no tests to run|no test files' "$$log"; then empty=1; fi; \
	if [ -n "$$empty" ]; then \
		echo "cover: a package selected no tests under this build, so it passed over nothing:" >&2; \
		grep -E 'no tests to run|no test files' "$$log" >&2; \
		echo "cover: list the tests this build selects with: go test $(GOTAGS) -list '.*' ./..." >&2; \
	fi; \
	skipped=$$(awk '/^[[:space:]]*--- SKIP:/ { n++ } END { print n + 0 }' "$$log"); \
	if [ "$$skipped" -ne 0 ]; then \
		echo "cover: $$skipped test(s) skipped in this run (--- SKIP:): a gate that passed over them is not evidence they pass" >&2; \
		grep -E '^[[:space:]]*--- SKIP:' "$$log" >&2 || true; \
	fi; \
	if [ -n "$$empty" ]; then echo "cover: kept per-package times in $$log (elapsed $${elapsed}s)" >&2; rm -f "$$log.status"; exit 1; fi; \
	echo "cover: kept per-package times in $(DIST)/coverage.log (elapsed $${elapsed}s; $(DIST)/coverage.out holds the profile)"; \
	rm -f "$$log.status"
	@total=$$($(GO) tool cover -func="$(DIST)/coverage.out" | awk '/^total:/ {print $$3}'); \
		echo "total coverage: $$total (floor $(COVER_MIN)%)"; \
		awk -v got="$${total%\%}" -v min="$(COVER_MIN)" 'BEGIN { \
			if (got + 0 < min + 0) { \
				printf "coverage fell to %s%%, below the %s%% floor\n", got, min > "/dev/stderr"; exit 1 \
			} }'

# The coverage floor, measured where it is enforced: a developer machine with
# agent CLIs installed runs paths a CI runner skips, so a number taken locally
# reads about two points high and would fail every pull request. This is CI's
# figure, kept a little under it to absorb the shuffle. It ratchets: raise it
# when CI reports higher, never lower it to make a change fit.
COVER_MIN ?= 74.0

# The `go` line in go.mod is the language minimum, and GOTOOLCHAIN above is
# pinned to local so a build never fetches a toolchain behind the caller's
# back. An older `go` therefore fails deep inside `go build` or `go test`, with
# a message about GOTOOLCHAIN, a knob the caller never set, and no pointer at
# the file that states the minimum. This preflight names the requirement
# instead. It gates the minimum only: the exact release stays `toolchain`,
# which gates the artifacts a release ships and not the dev loop.
.PHONY: toolchain-min
toolchain-min:
	@min=$$(awk '$$1 == "go" { print $$2; exit }' go.mod 2>/dev/null); \
	if [ -z "$$min" ]; then \
		echo "toolchain-min: no go.mod in $$(pwd), so there is no minimum to check against" >&2; \
		exit 1; \
	fi; \
	command -v "$(GO)" >/dev/null 2>&1 || { \
		echo "toolchain-min: $(GO) not found on PATH; install Go $$min or newer from https://go.dev/dl/" >&2; \
		exit 1; \
	}; \
	have="$$($(GO) env GOVERSION)"; have=$${have#go}; have=$${have%%-*}; \
	if [ -z "$$have" ]; then \
		echo "toolchain-min: '$(GO) env GOVERSION' printed nothing, so the Go on PATH cannot be identified" >&2; \
		exit 1; \
	fi; \
	awk -v have="$$have" -v want="$$min" 'BEGIN { \
		split(have, h, "."); split(want, w, "."); \
		for (i = 1; i <= 3; i++) { \
			if (h[i] + 0 > w[i] + 0) { exit 0 } \
			if (h[i] + 0 < w[i] + 0) { exit 1 } \
		} \
		exit 0 \
	}' || { \
		echo "toolchain-min: this tree needs Go $$min or newer (the go line in go.mod); $(GO) here is go$$have" >&2; \
		echo "toolchain-min: install $$min or newer from https://go.dev/dl/ (make pins GOTOOLCHAIN=local, so it will not fetch one for you)" >&2; \
		exit 1; \
	}
	@gocache="$$($(GO) env GOCACHE)"; \
	probe="$$gocache/.writable-buildcache.$$"; \
	if ! (mkdir -p "$$gocache" 2>/dev/null && umask 077 && : >"$$probe") 2>/dev/null; then \
		echo "toolchain-min: the Go build cache $$gocache is not writable, so this build cannot compile" >&2; \
		echo "toolchain-min: point GOCACHE at a directory you own and retry: GOCACHE=/path/to/gocache make build" >&2; \
		exit 1; \
	fi; \
	rm -f "$$probe"

.PHONY: test-tmpdir
test-tmpdir:
	@test "$(TMPDIR)" != "/.cache/gauntlet/test" || { echo "HOME is unset; set HOME or TMPDIR to a disk-backed directory. Tests must not use tmpfs or a gitignored path inside this repo" >&2; exit 1; }
# Created under umask 077 like the probes below; a pre-existing directory
# is tightened after the writability probe (below), so the chmod cannot
# repair a read-only directory the probe exists to refuse.
	@(umask 077 && mkdir -p "$(TMPDIR)") || { echo "test-tmpdir: cannot create $(TMPDIR)" >&2; exit 1; }
# `mkdir -p` reports success on a directory that already exists and cannot be
# written to, which is how a read-only home, a stale root-owned cache from a
# previous user, or a sandbox policy reaches the loop: every `go test` then
# fails inside the go command with a permission error naming no target, and the
# status file the test recipe reads is never written at all. The probe writes
# and removes its own file, so the check is the operation the recipes go on to
# perform rather than a second opinion about it.
	@probe="$(TMPDIR)/.writable.$$$$"; \
	if ! (umask 077 && : >"$$probe") 2>/dev/null; then \
		echo "test-tmpdir: $(TMPDIR) is not writable; every test target hands that path to go test" >&2; \
		echo "test-tmpdir: point TMPDIR at a disk-backed directory you own: make test TMPDIR=/path/to/scratch" >&2; \
		exit 1; \
	fi; \
	rm -f "$$probe"
# Owner-only: the scratch directory is shared by every test recipe and
# stages predictable names (the `check-started-*` stamp, `uv-empty.toml`),
# so the ambient umask must not leave another local user able to write
# into it or list it. Tightened only after the probe above has refused a
# directory this user cannot write to, never as a repair for one.
	@chmod 0700 "$(TMPDIR)" || { echo "test-tmpdir: cannot make $(TMPDIR) owner-only" >&2; exit 1; }
	@(umask 077 && : > "$(UV_CONFIG_FILE)") || { echo "test-tmpdir: cannot create $(UV_CONFIG_FILE)" >&2; exit 1; }

.PHONY: test-cgo
test-cgo:
	@cc="$$($(GO) env CC)"; \
	command -v "$$cc" >/dev/null 2>&1 || { \
		echo "test: C compiler '$$cc' not found on PATH; install GCC or Clang (the race detector requires cgo)" >&2; \
		exit 1; \
	}

.PHONY: vet
vet: | toolchain-min test-tmpdir
vet: ## run go vet
	$(GO) vet $(GOTAGS) ./...

# go vet is the compiler's own set, which is why it is not the only analysis
# `check` runs: it answers what the compiler can see (printf verbs, lost
# cancellation, unreachable code) and nothing about the mistakes a compiler
# cannot make, a mistyped format argument in a log line, a redundant
# conversion, a branch that can never be taken. staticcheck is that second
# set, and it is what catches a defect that compiles cleanly.
#
# Fetched with `go run` at a pinned version rather than installed, the same
# trade `make vuln` makes: nothing to install before a contributor can run
# the gate, and the version a run uses is the one this Makefile records
# instead of whatever is on PATH. GOFLAGS is cleared for the same reason
# govulncheck clears it: -mod=readonly is this module's build flag, and the
# analyzer is a separate module resolved by the proxy. GOTOOLCHAIN is
# local, the same pin every other recipe carries, and GOROOT is the pinned
# root the header resolves: naming `go$(GO_VERSION)` here fetched a second
# toolchain over the network for the analyzer alone (and re-derived its
# root), so the gate ran under a compiler no other recipe used and a
# machine with only the pinned local release still paid a download.
#
# The tag set is the caller's, the same variable vet reads, so one of the
# three shipped configurations can be checked on its own.
#
# -checks=all, not the default set: the defaults are simple, static, unused,
# and quickfix, and the groups left off by them are exactly the ones that
# catch drift a reviewer reads past. The tree passes every check the tool
# carries under all three tag sets, so nothing here is aspirational: a rule a
# later staticcheck adds fails this line rather than sitting off until
# somebody reports it. Style is the group that keeps a doc comment naming the
# symbol it documents, the one defect class in Go that compiles and reads
# fine but sends a reader to the wrong declaration.
#
# The analyzer is fetched with `go run`, so it writes under GOPATH (the
# module cache's parent), not the GOMODCACHE tidy probes: an unwritable
# GOPATH otherwise reaches this line as a sumdb or download permission
# error naming neither path nor fix. Probe it the way tidy probes its
# cache and name the override.
.PHONY: staticcheck
staticcheck: | test-tmpdir
staticcheck: ## run every staticcheck check under $(TAGS)
	@gopath="$$($(GO) env GOPATH)"; \
		probe="$$gopath/.doctor-writable-gopath.$$"; \
		if ! (mkdir -p "$$gopath" 2>/dev/null && umask 077 && : >"$$probe") 2>/dev/null; then \
			echo "staticcheck: GOPATH $$gopath is not writable, so the pinned analyzer cannot be fetched" >&2; \
			echo "staticcheck: point GOPATH at a directory you own and retry: GOPATH=/path/to/gopath make staticcheck" >&2; \
			exit 1; \
		fi; \
		rm -f "$$probe"
	env -u GOPRIVATE -u GONOPROXY -u GONOSUMDB -u GOINSECURE GOTOOLCHAIN=local GOFLAGS= GO111MODULE=on GOROOT=$(GO111MODULE_PINNED_GOROOT) GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOVCS='*:off' GOEXPERIMENT= GOFIPS140=off $(GO) run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) -checks=all $(GOTAGS) ./...

# go.mod carries the supply chain and go.sum the hashes, and nothing else
# reads either: -mod=readonly stops a build from rewriting them, and the
# pinned-module tests in cmd/gauntlet read what is there. A module that
# stopped being imported, or a require line a replacement left behind, is
# still downloaded and still hashed on every build until somebody notices.
# `go mod tidy -diff` reports that as a diff instead of applying it, so the
# check cannot become the change it is checking for. tidy takes no build
# tags: it resolves every configuration at once, so this one command covers
# the sqlite, bare, and notoktop builds alike.
#
# -e is not passed, and the substitution's status is checked instead. A tidy
# that cannot complete writes no diff, so the only thing that can catch it is
# the exit code: without that, `make check` would read an unresolvable module
# graph as a clean tree.
.PHONY: tidy
tidy: | test-tmpdir
tidy: ## fail unless go.mod and go.sum are exactly what go mod tidy writes
# The module cache holds downloads a previous run verified, and on a fresh
# machine tidy is often the first target to write a new entry there: an
# unwritable GOMODCACHE (a read-only home, a stale root-owned cache, a
# sandbox) otherwise arrives as a wall of 'permission denied' module errors
# under a one-line 'never resolved' summary that names neither path nor fix.
# Probe the directory itself (mkdir -p succeeds on an existing read-only
# directory, so create and remove a file in it) and name the override;
# a caller who sets GOMODCACHE in the environment is honoured by the probe.
	@modcache="$$($(GO) env GOMODCACHE)"; \
		probe="$$modcache/.doctor-writable-modcache.$$"; \
		if ! (mkdir -p "$$modcache" 2>/dev/null && umask 077 && : >"$$probe") 2>/dev/null; then \
			echo "tidy: the Go module cache $$modcache is not writable, so 'go mod tidy' cannot resolve the module graph" >&2; \
			echo "tidy: point GOMODCACHE at a directory you own and retry: GOMODCACHE=/path/to/modcache make tidy" >&2; \
			exit 1; \
		fi; \
		rm -f "$$probe"
	@out="$$(GOFLAGS=-mod=mod $(GO) mod tidy -diff)" || { \
		echo "tidy: 'go mod tidy -diff' failed, so the module graph was never resolved" >&2; \
		exit 1; \
	}; \
		if [ -n "$$out" ]; then \
			echo "tidy: go.mod or go.sum differs from the module graph's own answer:" >&2; \
			echo "$$out" >&2; \
			echo "tidy: run 'go mod tidy' and commit the result, or drop the require it no longer needs" >&2; \
			exit 1; \
		fi

# Release artifacts, and only those: `make build`, `make test`, and `make
# check` run on whatever toolchain a contributor has, which is right. A tagged
# release is a different question, since the compiler version is recorded in
# every binary it ships and the next patch release of Go would change those
# bytes. The suffix a vendor toolchain carries (`-X:nodwarf5`) is not part of
# the release, so only the goX.Y.Z prefix is compared. The pin is `:=`, so an
# ambient `GO_VERSION` cannot move it, while an explicit
# `make dist GO_VERSION=x.y.z` on the command line still wins over the file
# assignment -- which is how a maintainer ships a deliberate toolchain bump
# without editing this file first.
.PHONY: toolchain
toolchain:
toolchain: ## fail unless the local Go release is the one release artifacts are built with
	@got="$$($(GO) env GOVERSION)"; want="go$(GO_VERSION)"; \
		[ "$${got%%-*}" = "$$want" ] || { \
			echo "toolchain: this is $$got, release artifacts are built with $$want" >&2; \
			echo "toolchain: install $$want, or pass GO_VERSION=<x.y.z> to build and record a different one" >&2; \
			exit 1; \
		}

# Package directories only: the Go tool already ignores dot-directories, but
# gofmt walks everything, including scratch fixtures.
GOFILES = $(shell $(GO) list -mod=readonly -f '{{.Dir}}' ./...)

.PHONY: fmt
fmt: | toolchain-min
fmt: ## rewrite all Go files with gofmt
	@test -x "$(GOFMT)" || { echo "gofmt not found at $(GOFMT); install Go or set GOFMT to this toolchain's gofmt" >&2; exit 1; }
	@test -n "$(GOFILES)" || { echo "go list returned no packages" >&2; exit 1; }
	"$(GOFMT)" -s -w $(GOFILES)

# CI tests all three tag configurations (see the matrix in ci.yml); check
# compiles each of them so a break under one of them fails here and not
# after push. The bare pass is the third configuration: neither tag defined.
.PHONY: check
check: tidy
check: | toolchain-min
check: ## verify the module manifests, formatting, toolchain fixes, and vet (CI parity)
# The first line writes the start time to a stamp file under the same
# disk-backed scratch every test target uses (`test-tmpdir` creates it);
# each later leg reads it back to print its elapsed time on failure, and
# the last line on success, so a slow `check` leaves a start and elapsed
# beside the test legs' kept logs. Per-line shells lose shell variables,
# hence the file. The stamp is keyed by this checkout's path (`cksum` of
# CURDIR, stable across the recipe's per-line shells): the shared
# `/tmp/check-started` one this replaced was readable by any local run, so
# parallel `make check`s in two trees on one machine stamped each other's
# elapsed times. Two checks in the same checkout still share the stamp;
# that ceiling is the per-checkout key, not a per-run one. A leg that fails
# before the first line (tidy, toolchain-min) runs before the stamp is
# written and keeps its own words. A stamp missing or unreadable at a
# later leg reads as unknown, never as 0: the old `|| echo 0` printed an
# elapsed of ~1.8e9s (`started 0`) beside a real failure, so the kept
# record claimed the leg ran since the epoch; each leg below resets the
# start to now, says elapsed reads 0s, and keeps the failure's exit.
CHECK_STAMP := $(TMPDIR)/check-started-$(shell printf %s '$(CURDIR)' | cksum | awk '{print $$1}')
check: | test-tmpdir
	@started=$$(date +%s); echo $$started > "$(CHECK_STAMP)"; test -x "$(GOFMT)" || { echo "gofmt not found at $(GOFMT); install Go or set GOFMT to this toolchain's gofmt" >&2; started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during toolchain (gofmt) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }
	@test -n "$(GOFILES)" || { echo "go list returned no packages" >&2; started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during formatting (no packages) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }; \
		unformatted=$$("$(GOFMT)" -s -l $(GOFILES)) || exit 1; \
		if [ -n "$$unformatted" ]; then \
			echo "needs gofmt:"; echo "$$unformatted"; \
			echo "check: rewrite them with 'make fmt', then run this again" >&2; \
			started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during formatting after $$(( $$(date +%s) - started ))s started $${started}" >&2; \
			exit 1; \
		fi
# The three documented build modes are checked: sqlite+toktop, notoktop, and
# no tags at all (transcripts without database readers). CI tests all three; the
# analysis step must see the same set or a mode only it compiles goes unvetted.
#
# `go fix -diff` prints a unified diff and exits nonzero, which reaches the
# contributor as a red step carrying no command: applying it is the same
# invocation without -diff, under the tag set the diff came from. Each leg says
# so rather than leaving the fix to be guessed at. A leg's failure also stamps
# its elapsed time from the stamp file the first line wrote: `check` keeps no
# log of its own, so without it a slow leg leaves no start/elapsed beside the
# test legs' kept logs. The recipe stays one shell per line, as before: a
# single joined shell would make `make -n` execute the `$(MAKE)` staticcheck
# legs (make runs sub-makes under -n) and recurse into a dry run that fails.
	@$(GO) fix -diff -tags sqlite ./... || { \
		echo "check: '$(GO) fix -diff -tags sqlite ./...' reports rewrites; apply them with:" >&2; \
		echo "check:   $(GO) fix -tags sqlite ./..." >&2; \
		echo "check: then run this again" >&2; \
		started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during fix (sqlite) after $$(( $$(date +%s) - started ))s started $${started}" >&2; \
		exit 1; \
	}
	@$(GO) fix -diff ./... || { \
		echo "check: '$(GO) fix -diff ./...' reports rewrites; apply them with:" >&2; \
		echo "check:   $(GO) fix ./..." >&2; \
		echo "check: then run this again" >&2; \
		started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during fix (bare) after $$(( $$(date +%s) - started ))s started $${started}" >&2; \
		exit 1; \
	}
	@$(GO) fix -diff -tags notoktop ./... || { \
		echo "check: '$(GO) fix -diff -tags notoktop ./...' reports rewrites; apply them with:" >&2; \
		echo "check:   $(GO) fix -tags notoktop ./..." >&2; \
		echo "check: then run this again" >&2; \
		started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during fix (notoktop) after $$(( $$(date +%s) - started ))s started $${started}" >&2; \
		exit 1; \
	}
	@$(GO) vet -tags sqlite ./... || { started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during vet (sqlite) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }
	@$(GO) vet ./... || { started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during vet (bare) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }
	@$(GO) vet -tags notoktop ./... || { started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during vet (notoktop) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }
	$(MAKE) --no-print-directory staticcheck TAGS=sqlite || { started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during staticcheck (sqlite) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }
	$(MAKE) --no-print-directory staticcheck TAGS= || { started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during staticcheck (bare) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }
	$(MAKE) --no-print-directory staticcheck TAGS=notoktop || { started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: failed during staticcheck (notoktop) after $$(( $$(date +%s) - started ))s started $${started}" >&2; exit 1; }
	@started=$$(cat "$(CHECK_STAMP)" 2>/dev/null || echo 0); case "$$started" in ''|*[!0-9]*) started=$$(date +%s); echo "check: start stamp unreadable, so elapsed below reads 0s" >&2 ;; esac; echo "check: elapsed $$(( $$(date +%s) - started ))s started $${started}"

# The Go half of a pull request: analysis across all three tag sets, then
# the race suite. The scripts job is separate (check-scripts) because it
# needs uvx and shellcheck, which a Go-only change does not.
.PHONY: ci
ci: check test ## Go pull-request checks: fmt, fix, vet, and the test suite

# The pull request's static checks and its test matrix, in one command, on one
# host. It is the answer to "would this be green after push", and it is
# deliberately not the edit-test loop: three race suites in a row is minutes,
# not seconds. The three legs are recursive makes rather than three
# prerequisites, so a failing tag stops the run and names the leg instead of
# continuing to the next one. The dist job (dist, smoke, artifacts, repro) is
# left out as well: it compiles every platform for two trees from cold, and
# CONTRIBUTING says to run it when the change touches the release path. So is
# make cover: it reruns the sqlite suite the first leg already ran, and its
# floor is a CI measurement (see COVER_MIN).
.PHONY: verify
verify: check check-scripts ## the pull request's static checks and all three tag legs, locally
	$(MAKE) test
	$(MAKE) test TAGS=
	$(MAKE) test TAGS=notoktop

# Local mirror of ci.yml's scripts job, including the pins. uvx fetches
# those tools on first use; shellcheck and node stay PATH binaries because
# those are the copies the Ubuntu runner already has, so their pins are
# checked rather than installed and a mismatch is a note, not a failure. The
# workflow definitions are linted with the same uvx pins as the Python
# tools, since a malformed one is a syntax error the Go build never sees.
# Keep Node's syntax checks for classic scripts alongside Biome.
BIOME = npm_config_cache="$(TMPDIR)/npm-cache" NODE_OPTIONS= npx --yes --ignore-scripts @biomejs/biome@$(BIOME_VERSION)
.PHONY: check-web fmt-web
check-web fmt-web: | test-tmpdir
check-web: ## lint web assets and check formatting with Biome
	$(BIOME) check --error-on-warnings
fmt-web: ## format web assets with Biome
	$(BIOME) format --write

# shellcheck runs with `--enable=all`, not the default set, so a check a
# later shellcheck adds fails here rather than reading as a clean tree; that
# includes check-extra-masked-returns, where a pipeline, a test, or a process
# substitution reports success while the work inside it died. Two are
# excluded, SC2250 (braces around every expansion) and SC2292 ([[ ]] over
# [ ]), both spelling rules this tree does not follow anywhere and neither
# of which hides a defect. shots.sh and the zcode launcher pass the rest
# at the pinned version.
#
# `uv --version`, not `uv version`: the latter with no argument reports the
# version of the project pyproject.toml declares, which is the placeholder
# 0.0.0, so the drift note below compared that against UV_VERSION and fired
# on every run, on every machine, whatever uv was installed.
.PHONY: check-scripts
check-scripts: check-workflow-shell check-readme-shell site-check check-web ## ruff, ty check, and yamllint --strict, plus shellcheck, node --check, and the site dry run (CI parity)
	@command -v uvx >/dev/null 2>&1 || { \
		echo "check-scripts: uvx not found on PATH (install uv $(UV_VERSION): https://docs.astral.sh/uv/getting-started/installation/)" >&2; \
		echo "CI runs: uvx ruff@$(RUFF_VERSION) check scripts" >&2; \
		echo "         uvx ruff@$(RUFF_VERSION) format --check scripts" >&2; \
		echo "         uvx --with rich==$(RICH_VERSION) ty@$(TY_VERSION) check scripts" >&2; \
		echo "         uvx yamllint@$(YAMLLINT_VERSION) --strict .github" >&2; \
		echo "         shellcheck --enable=all --exclude=SC2250,SC2292 scripts/*.sh; shellcheck --enable=all --exclude=SC2250,SC2292 examples/zcode/macos/zcode" >&2; \
		echo "         node --check examples/zcode/macos/zcode-keyring.cjs" >&2; \
		echo "         node --check cmd/gauntlet/webassets/app.js" >&2; \
		echo "         node --check cmd/gauntlet/webassets/logos.js" >&2; \
		echo "         node --check cmd/gauntlet/testdata/page_test.cjs" >&2; \
		echo "         make site-check" >&2; \
		exit 1; \
	}
	@command -v shellcheck >/dev/null 2>&1 || { \
		echo "check-scripts: shellcheck not found on PATH; macOS ships none (brew install shellcheck), Linux packages it as shellcheck" >&2; \
		exit 1; \
	}
	@command -v node >/dev/null 2>&1 || { \
		echo "check-scripts: node not found on PATH (install node $(NODE_VERSION))" >&2; \
		exit 1; \
	}
	@got_uv=$$(uv --version 2>/dev/null | awk '{print $$2}'); \
		if [ -n "$$got_uv" ] && [ "$$got_uv" != "$(UV_VERSION)" ]; then \
			echo "note: uv $$got_uv; CI pins $(UV_VERSION). Tools are version-locked, but resolver behavior can differ." >&2; \
		fi
	@got_sc=$$(shellcheck --version 2>/dev/null | awk '/^version:/ {print $$2}'); \
		if [ -n "$$got_sc" ] && [ "$$got_sc" != "$(SHELLCHECK_VERSION)" ]; then \
			echo "note: shellcheck $$got_sc; the pin is $(SHELLCHECK_VERSION). A new upstream release adds checks, so a mismatch here is a false red, not a clean tree." >&2; \
		fi
	@got_node=$$(node --version 2>/dev/null); \
		if [ -n "$$got_node" ] && [ "$$got_node" != "$(NODE_VERSION)" ]; then \
			echo "note: node $$got_node; the pin is $(NODE_VERSION). A newer node parses more syntax, so a mismatch here can read as a clean tree the pin would reject." >&2; \
		fi
	mkdir -p "$(TMPDIR)/uv-cache" "$(TMPDIR)/uv-tools"
	UV_CACHE_DIR="$(TMPDIR)/uv-cache" UV_TOOL_DIR="$(TMPDIR)/uv-tools" UV_PYTHON= uvx ruff@$(RUFF_VERSION) check scripts
	UV_CACHE_DIR="$(TMPDIR)/uv-cache" UV_TOOL_DIR="$(TMPDIR)/uv-tools" UV_PYTHON= uvx ruff@$(RUFF_VERSION) format --check scripts
	UV_CACHE_DIR="$(TMPDIR)/uv-cache" UV_TOOL_DIR="$(TMPDIR)/uv-tools" UV_PYTHON= uvx --with rich==$(RICH_VERSION) ty@$(TY_VERSION) check scripts
	UV_CACHE_DIR="$(TMPDIR)/uv-cache" UV_TOOL_DIR="$(TMPDIR)/uv-tools" UV_PYTHON= uvx yamllint@$(YAMLLINT_VERSION) --strict .github
	shellcheck --enable=all --exclude=SC2250,SC2292 scripts/*.sh
	shellcheck --enable=all --exclude=SC2250,SC2292 examples/zcode/macos/zcode
	node --check examples/zcode/macos/zcode-keyring.cjs
	node --check cmd/gauntlet/webassets/app.js
	node --check cmd/gauntlet/webassets/logos.js
	node --check cmd/gauntlet/testdata/page_test.cjs

# A `run:` body is shell too: the release path runs four of them on every tag,
# and one of those bodies is what decides whether a release is published. The
# Go build never reads a workflow, yamllint reads the YAML around the body and
# not the shell inside it, and the only script shellcheck was given is
# shots.sh, so a quoting or masked-return defect in that shell was found by
# the tag that ran it rather than on the pull request that wrote it.
#
# Each body is written out as its own file and linted with the flags
# shots.sh gets, under the same TMPDIR every other test scratch path uses.
# The generated preamble assigns the three variables the runner sets
# (GITHUB_REF_NAME, SHELLCHECK_VERSION, NODE_VERSION), because a fragment of
# a workflow cannot assign them and a file-wide SC2154 disable would also
# silence a genuinely unassigned variable in the body. A GitHub `${{ ... }}`
# expression is not shell either, so
# it is written out as a bare word before the lint reads the file: an
# expression inside single quotes is SC2016 to shellcheck, which is a finding
# about the template rather than about the shell that runs it.
#
# An extraction that finds nothing has to fail rather than lint an empty glob:
# a rename of `run:` to something else would otherwise read as a clean tree.
# The awk program is one line because a workflow's YAML indentation is the
# only thing delimiting a body, and a backslash-continued awk function is one
# more dialect between GNU awk and the BSD one a macOS runner ships.
#
# Two things it takes from the YAML rather than the layout, because the two
# spellings of a step's shell are both common and one of them was missed
# here. `- run: |` puts the key and the block indicator on one line, and a
# pattern that only matches a `run:` at the start of a line never sees it: the
# release notes, the tag guard, the smoke test, and the publish step are all
# written that way, so the shell that decides whether a release is published
# was never the shell that got linted. And a body is cut by the indent its own
# first line carries, read out of the file rather than fixed at ten spaces, so
# a workflow that indents its steps deeper is still read. A body that came out
# empty is refused by name, with the file it came from: shellcheck reads a
# preamble-only script as a clean one, so a missed body is silent otherwise.
#
# A third spelling is one line: `- run: make repro`. Those steps are most of
# the `run:` steps in this tree, they are the shell a maintainer reads in the
# pull request, and the extractor read only block scalars, so a quoting or
# masked return in one of them was never linted. A one-line body is written
# out on its own, named for the line it came from. A block scalar that is not
# `|` (a folded `>`, whose lines a re-fold for the lint cannot reproduce) is
# refused by name rather than read as a one-line body, which would lint the
# indicator and nothing else.
.PHONY: check-workflow-shell
check-workflow-shell: | test-tmpdir
check-workflow-shell: ## shellcheck the shell the workflow `run:` steps execute
	@command -v shellcheck >/dev/null 2>&1 || { \
		echo "check-workflow-shell: shellcheck not found on PATH; macOS ships none (brew install shellcheck), Linux packages it as shellcheck" >&2; \
		exit 1; \
	}
	@dir="$(TMPDIR)/workflow-shell"; \
	rm -rf "$$dir"; mkdir -p "$$dir"; \
	for wf in .github/workflows/*.yml .github/workflows/*.yaml; do \
		[ -f "$$wf" ] || continue; \
		stem="$${wf##*/}"; stem="$${stem%.*}"; \
		awk -v dir="$$dir" -v stem="$$stem" 'function head(f) { print "#!/bin/bash" > f; print "# Generated from a `run:` body in " stem ".yml by `make check-workflow-shell`." > f; print "# The variables it reads (GITHUB_REF_NAME, SHELLCHECK_VERSION, NODE_VERSION) are set by the runner, and a GitHub expression is written __GH_EXPR__." > f; print "export GITHUB_REF_NAME=\"${GITHUB_REF_NAME:-}\"" > f; print "export SHELLCHECK_VERSION=\"${SHELLCHECK_VERSION:-}\"" > f; print "export NODE_VERSION=\"${NODE_VERSION:-}\"" > f } function neutralize(s) { gsub(/\$$\{[^}]*\}\}/, "__GH_EXPR__", s); return s } function flush() { if (out != "") { body = neutralize(body); head(out); print body > out; close(out); if (body !~ /[^[:space:]]/) print "EMPTY " stem ".yml body " n > "/dev/stderr"; out = ""; body = ""; cut = 0 } } /^[[:space:]]*(-[[:space:]]*)?run:[[:space:]]*\|[[:space:]]*$$/ { flush(); n++; out = dir "/" stem "-" n ".sh"; next } out != "" { if ($$0 ~ /^[[:space:]]*$$/) { if (cut > 0) body = body "\n"; next } match($$0, /^[[:space:]]*/); if (cut == 0) { cut = RLENGTH; body = body substr($$0, cut + 1) "\n"; next } if (RLENGTH >= cut) { body = body substr($$0, cut + 1) "\n"; next } flush() } /^[[:space:]]*(-[[:space:]]*)?run:/ { v = $$0; sub(/^[[:space:]]*(-[[:space:]]*)?run:[[:space:]]*/, "", v); sub(/[[:space:]]+$$/, "", v); if (v == "|") next; if (v ~ /^[|>]/) { print "UNSUPPORTED " stem ".yml line " NR ": run: " v > "/dev/stderr"; next } if (v != "") { v = neutralize(v); f = dir "/" stem "-inline-" NR ".sh"; head(f); print v > f; close(f) } } END { flush() }' "$$wf" 1>/dev/null 2>"$$dir/.empty" || true; \
		if [ -s "$$dir/.empty" ]; then \
			if grep -q '^UNSUPPORTED ' "$$dir/.empty"; then \
				echo "check-workflow-shell: $$wf has a \`run:\` block scalar the extractor does not read, so its shell was never linted:" >&2; \
				sed 's/^UNSUPPORTED /  /' "$$dir/.empty" >&2; \
				echo "check-workflow-shell: write the step as \`run: |\` so shellcheck reads the shell it runs" >&2; \
				rm -f "$$dir/.empty"; exit 1; \
			fi; \
			echo "check-workflow-shell: a \`run: |\` body in $$wf was extracted empty, so its shell was never linted:" >&2; \
			sed 's/^EMPTY /  /' "$$dir/.empty" >&2; \
			echo "check-workflow-shell: shellcheck reads a preamble-only script as clean, so fix the extractor rather than the body" >&2; \
			rm -f "$$dir/.empty"; exit 1; \
		fi; \
	done; \
	rm -f "$$dir/.empty"; \
	set -- "$$dir"/*.sh; \
	[ -f "$$1" ] || { echo "check-workflow-shell: no \`run:\` body was extracted from .github/workflows; the lint below would cover nothing" >&2; exit 1; }; \
	echo "check-workflow-shell: linting $$# shell bodies"; \
	shellcheck --enable=all --exclude=SC2250,SC2292 "$$dir"/*.sh

# A fenced ```sh block in the README or CONTRIBUTING is shell a user pastes
# into a terminal, and the install block is the highest-stakes shell in the
# tree: it downloads a release binary and verifies it before making it
# executable. Nothing read it: shellcheck was given the scripts and the
# workflow bodies, and a quoting or masked-return defect in the install
# snippet would ship in the landing page until a user's paste failed. Each
# ```sh block is written out as its own file and linted with the flags
# scripts get, under -s sh because a paste runs under the user's shell, not
# the bash the workflow preamble declares. An extraction that finds nothing
# in either file fails rather than linting an empty glob, as
# check-workflow-shell refuses a missed body.
.PHONY: check-readme-shell
check-readme-shell: | test-tmpdir
check-readme-shell: ## shellcheck the README and CONTRIBUTING fenced sh blocks
	@command -v shellcheck >/dev/null 2>&1 || { \
		echo "check-readme-shell: shellcheck not found on PATH; macOS ships none (brew install shellcheck), Linux packages it as shellcheck" >&2; \
		exit 1; \
	}
	@dir="$(TMPDIR)/readme-shell"; \
	rm -rf "$$dir"; mkdir -p "$$dir"; \
	awk -v dir="$$dir" '/^```sh$$/{n++; f=dir "/readme-" n ".sh"; next} /^```$$/{f=""} f!=""{print > f}' README.md || exit 1; \
	set -- "$$dir"/readme-*.sh; \
	[ -f "$$1" ] || { echo "check-readme-shell: no sh block was extracted from README.md; the lint below would cover nothing" >&2; exit 1; }; \
	awk -v dir="$$dir" '/^```sh$$/{n++; f=dir "/contributing-" n ".sh"; next} /^```$$/{f=""} f!=""{print > f}' CONTRIBUTING.md || exit 1; \
	set -- "$$dir"/contributing-*.sh; \
	[ -f "$$1" ] || { echo "check-readme-shell: no sh block was extracted from CONTRIBUTING.md; the lint below would cover nothing" >&2; exit 1; }; \
	set -- "$$dir"/*.sh; \
	echo "check-readme-shell: linting $$# sh blocks"; \
	shellcheck --enable=all --exclude=SC2250,SC2292 -s sh "$$dir"/*.sh

.PHONY: fmt-scripts
fmt-scripts: fmt-web | test-tmpdir
fmt-scripts: ## rewrite scripts with ruff format and web assets with Biome
	@command -v uvx >/dev/null 2>&1 || { \
		echo "fmt-scripts: uvx not found on PATH (install uv $(UV_VERSION): https://docs.astral.sh/uv/getting-started/installation/)" >&2; \
		exit 1; \
	}
	mkdir -p "$(TMPDIR)/uv-cache" "$(TMPDIR)/uv-tools"
	UV_CACHE_DIR="$(TMPDIR)/uv-cache" UV_TOOL_DIR="$(TMPDIR)/uv-tools" UV_PYTHON= uvx ruff@$(RUFF_VERSION) format scripts

# Maintainer screenshot regeneration. The script stays the owner of its
# preflights (bash, browser, ImageMagick, fc-match fonts); this target only
# gives the documented command a discoverable name in `make help`, matching
# what `make doctor` already calls the prerequisite set.
.PHONY: shots
shots: ## regenerate the README screenshots with scripts/shots.sh
	./scripts/shots.sh

# Advisory scan of the dependency graph, the same invocation vulnscan.yml
# runs on pull requests that touch go.mod or go.sum. The executable is pinned
# for reproducibility, and GOTOOLCHAIN is local with the pinned GOROOT for it,
# the same way `make staticcheck` runs its analyzer; it still reads the
# current advisory database. One of three network targets, with
# check-scripts and the first go command.
.PHONY: vuln
vuln: | test-tmpdir
vuln: ## scan dependencies for reachable vulnerabilities (what vulnscan.yml runs)
	@gopath="$$($(GO) env GOPATH)"; \
		probe="$$gopath/.doctor-writable-gopath.$$"; \
		if ! (mkdir -p "$$gopath" 2>/dev/null && umask 077 && : >"$$probe") 2>/dev/null; then \
			echo "vuln: GOPATH $$gopath is not writable, so the pinned govulncheck cannot be fetched" >&2; \
			echo "vuln: point GOPATH at a directory you own and retry: GOPATH=/path/to/gopath make vuln" >&2; \
			exit 1; \
		fi; \
		rm -f "$$probe"
	env -u GOPRIVATE -u GONOPROXY -u GONOSUMDB -u GOINSECURE GOTOOLCHAIN=local GOFLAGS= GO111MODULE=on GOROOT=$(GO111MODULE_PINNED_GOROOT) GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOVCS='*:off' GOEXPERIMENT= GOFIPS140=off $(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) $(GOTAGS) ./...

# The published site is the one deploy this tree ships, and it had no
# make target at all: a maintainer ran an unpinned wrangler from PATH with
# whatever config it picked up from the directory, so the bytes gauntlet.rocks
# served depended on the operator rather than on a pin, and a config the
# deployed wrangler rejected was discovered by the deploy itself. Both
# targets name the config explicitly, because the assets directory in it is
# relative to the config file: `wrangler deploy` from another directory
# with `--config site/wrangler.jsonc` either fails to read the file or reads
# a different site/public. The pin is fetched with npx so no global install
# is needed, at WRANGLER_VERSION above. `site-deploy` runs the dry run first.
# The npm cache under TMPDIR closes an ambient registry/cache; the wrangler
# config home stays the operator's own, because `wrangler login` writes the
# OAuth session there and a test-scratch override would hide it from the
# publish (`site-check` needs no auth, so it only failed at deploy).
# site-check is a dry run and needs no session, so it gets its own scratch
# config home under TMPDIR instead of the operator's: wrangler mkdirs
# $XDG_CONFIG_HOME/.wrangler for its log on every run (even --dry-run,
# before any auth check), so a read-only or root-owned ~/.config failed
# `make verify` on a clean machine with a filesystem error naming neither
# the override nor the recipe. site-deploy keeps the default home because
# it reads the login session there; point WRANGLER_CONFIG_HOME at a
# session home to deploy under a different one. `make doctor` probes both.
WRANGLER_CONFIG_HOME ?= $(HOME)/.config
WRANGLER_CHECK_CONFIG_HOME := $(TMPDIR)/wrangler-config
.PHONY: site-check
site-check: | test-tmpdir
site-check: ## validate the site config with a dry-run deploy (no upload)
	@command -v npx >/dev/null 2>&1 || { \
		echo "site-check: npx not found on PATH; install Node.js so the pinned wrangler ($(WRANGLER_VERSION)) can be fetched" >&2; \
		exit 1; \
	}
	mkdir -p "$(TMPDIR)/npm-cache" "$(WRANGLER_CHECK_CONFIG_HOME)"
	XDG_CONFIG_HOME="$(WRANGLER_CHECK_CONFIG_HOME)" npm_config_cache="$(TMPDIR)/npm-cache" NODE_OPTIONS= npx --yes --ignore-scripts wrangler@$(WRANGLER_VERSION) deploy --dry-run --config "$(CURDIR)/site/wrangler.jsonc"

.PHONY: site-deploy
site-deploy: site-check ## publish the project site with the pinned wrangler
	@command -v npx >/dev/null 2>&1 || { \
		echo "site-deploy: npx not found on PATH; install Node.js so the pinned wrangler ($(WRANGLER_VERSION)) can be fetched" >&2; \
		exit 1; \
	}
	mkdir -p "$(TMPDIR)/npm-cache"
	XDG_CONFIG_HOME="$(WRANGLER_CONFIG_HOME)" npm_config_cache="$(TMPDIR)/npm-cache" NODE_OPTIONS= npx --yes --ignore-scripts wrangler@$(WRANGLER_VERSION) deploy --config "$(CURDIR)/site/wrangler.jsonc"

.PHONY: install
install: build ## install into $(BINDIR) (BINDIR defaults to $(HOME)/.local/bin)
	install -d "$(BINDIR)"
	@# The binary being replaced is kept, under the same name `gauntlet
	@# update` gives its copy, so a locally built install can be rolled back
	@# the same way a released one is, unless it is the same binary: a second
	@# `make install` of an unchanged build would leave nothing to roll back to.
	@if [ -f "$(BINDIR)/$(BINARY)" ] && ! cmp -s "$(BINARY)" "$(BINDIR)/$(BINARY)"; then cp -p "$(BINDIR)/$(BINARY)" "$(BINDIR)/$(BINARY).previous" || exit 1; if command -v sha256sum >/dev/null 2>&1; then digest=$$(sha256sum "$(BINDIR)/$(BINARY).previous") || exit 1; else digest=$$(shasum -a 256 "$(BINDIR)/$(BINARY).previous") || exit 1; fi; [ -n "$${digest%% *}" ] || { echo "install: no digest recorded for $(BINARY).previous" >&2; exit 1; }; printf '%s\n' "$${digest%% *}" > "$(BINDIR)/$(BINARY).previous.sha256" || exit 1; fi
	install -m 0755 "$(BINARY)" "$(BINDIR)/$(BINARY)"
	@case ":$$PATH:" in *:"$(BINDIR)":*) ;; *) \
		echo "note: $(BINDIR) is not on PATH; add it so $(BINARY) can be found" >&2 ;; esac

.PHONY: clean
clean: ## remove build artifacts
	rm -rf "$(DIST)" "$(BINARY)" "$(BINARY)"_* *.test .scratch

# A previous dist with a different VERSION or PLATFORMS must not leak into
# this one: release globs dist/gauntlet_* both into checksums.txt and the
# uploaded assets, so stale binaries here would ship as release artifacts.
# checksums.txt and sbom.json are rewritten by `release`; drop them here so
# `make dist` cannot leave a previous version's inventory beside new binaries.
#
# The four cross-compiles run concurrently: they share a build cache and
# nothing else, so serializing them made every dist and every release pay four
# compile passes where the slowest one bounds the whole target. Each build
# waits on its own pid and the target fails if any of them did, so parallel
# here does not become "ship whatever finished".
#
# The last loop is the check the asset name alone cannot give: GOOS/GOARCH are
# set per build, so a typo in PLATFORMS produced a correctly named binary for
# the wrong platform, and the smoke test only ever ran the host's. `go version
# -m` reads the platform out of the binary itself, so the name and the
# contents are compared instead of trusted. The microarchitecture level is in
# the same list: GOAMD64 and GOARM64 are exported above precisely because a
# `go env -w GOAMD64=v3` left behind once would compile the same source into
# different bytes, and the compiler records the level it used. The asset name
# cannot carry it, so the binary is the only place the claim can be checked.
# The experiment set is in that list for the same reason and the same way:
# GOEXPERIMENT is pinned empty above, so what the toolchain enables by default
# is what every asset has to record. It is compared only when the default is
# not empty, because `go version -m` prints no line for an empty one.
# The build mode is in the list too, as a `-buildmode=<mode>` pair rather
# than a `key=value` one, and it is chosen per GOOS here (see BUILD_MODE
# above): Linux assets record `exe` (static, no PT_INTERP, so they exec on
# musl and glibc alike) and Darwin assets record `pie`. A dropped or swapped
# flag (or a hand-built replacement at the wrong mode) fails here instead
# of shipping bytes its name does not describe.
#
# `CGO_ENABLED=0` and `-trimpath=true` are in the list for the same reason:
# the compiler records both (`build CGO_ENABLED=0`, `build -trimpath=true`),
# and each changes bytes the asset name cannot describe. A cgo build links
# dynamically and takes the cgo path of net/os/user; an untrimmed build
# embeds absolute build paths, so it is not reproducible from another
# directory. The tag set is compared separately below, because an empty
# `TAGS=` records no `-tags` line at all: whatever line is recorded must
# equal `$(TAGS)`, so a build under the wrong tags (the no-database or
# no-transcript program under the release name) fails here.
#
# The link's hardening is read back the same way, from the asset's own
# headers, because no build setting records it: `go version -m` says the
# mode was asked for, not what the linker emitted. A Linux asset must carry
# a `GNU_STACK` segment that is RW and never RWE (an executable stack), and
# no `PT_INTERP` at all, which is the static `exe` link the musl claim above
# rests on — a PIE link satisfies the recorded `-buildmode` check only by
# also naming a glibc loader, so the header is what separates them. A
# Darwin asset must record `MH_PIE` (0x200000) in its Mach-O flags, the
# random-base load the `pie` mode names. The check is one `od` read from
# offset 0 and shell arithmetic over the bytes (ELF64 and Mach-O 64-bit,
# either endianness), so it runs on the macOS leg of CI where BSD
# `readelf`/`otool` spellings differ; a skip-offset `od` piped to `awk` read
# an empty offset on the macOS runner, so neither `-j` nor `awk` is used; `doctor` already requires `od` beside every other build tool. A
# truncated or foreign header fails here rather than passing unchecked.
.PHONY: dist
dist: | toolchain
dist: ## build every release platform into dist/
	@mkdir -p "$(DIST)"
	@rm -f "$(DIST)"/$(BINARY)_* "$(DIST)/checksums.txt" "$(DIST)/sbom.json" "$(DIST)/LICENSE"
	@set -e; pids=; for target in $(PLATFORMS); do \
		goos=$${target%/*}; goarch=$${target#*/}; \
		case "$$goos" in linux) mode=exe ;; *) mode=pie ;; esac; \
		name="$(BINARY)_$(VERSION)_$${goos}_$${goarch}"; \
		echo "building $$name"; \
		( CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch \
			$(GO) build $(GOTAGS) -trimpath -buildvcs=false -buildmode=$$mode -ldflags "$(LDFLAGS)" -o "$(DIST)/$$name" $(CMD) ) & \
		pids="$$pids $$name:$$!"; \
	done; \
	status=0; for entry in $$pids; do \
		name=$${entry%:*}; \
		if wait "$${entry#*:}"; then echo "built $$name"; else echo "build failed: $$name" >&2; status=1; fi; \
	done; [ $$status -eq 0 ] || exit $$status
	@set -e; experiments="$$($(GO) env GOEXPERIMENT)"; for target in $(PLATFORMS); do \
		goos=$${target%/*}; goarch=$${target#*/}; \
		case "$$goos" in linux) mode=exe ;; *) mode=pie ;; esac; \
		f="$(DIST)/$(BINARY)_$(VERSION)_$${goos}_$${goarch}"; \
		info=$$($(GO) version -m "$$f" 2>/dev/null) || { echo "dist: $$f is missing or not a Go binary" >&2; exit 1; }; \
		kv="GOOS=$$goos GOARCH=$$goarch -buildmode=$$mode CGO_ENABLED=0 -trimpath=true"; \
		case "$$goarch" in \
			amd64) kv="$$kv GOAMD64=$(GOAMD64)" ;; \
			arm64) kv="$$kv GOARM64=$(GOARM64)" ;; \
		esac; \
		if [ -n "$$experiments" ]; then kv="$$kv GOEXPERIMENT=$$experiments"; fi; \
		gottags=$$(printf '%s\n' "$$info" | awk '$$1 == "build" && $$2 ~ /^-tags=/ { sub(/^-tags=/, "", $$2); print $$2; exit }'); \
		[ "$$gottags" = "$(TAGS)" ] || { echo "dist: $$f records -tags=$$gottags, want -tags=$(TAGS)" >&2; exit 1; }; \
		for kv in $$kv; do \
			key=$${kv%%=*}; want=$${kv#*=}; \
			got=$$(printf '%s\n' "$$info" | awk -v k="$$key" -v v="$$want" '$$1 == "build" && $$2 == k "=" v { print v }'); \
			[ "$$got" = "$$want" ] || { echo "dist: $$f does not record $$kv, so it is not the binary its name claims" >&2; exit 1; }; \
		done; \
		case "$$goos" in \
			linux) \
				hdr=$$(od -An -tu1 -v -N 64 "$$f") || { echo "dist: $$f header unreadable" >&2; exit 1; }; \
				set -- $$hdr; \
				[ $$# -eq 64 ] || { echo "dist: $$f is shorter than an ELF64 header" >&2; exit 1; }; \
				[ "$$1" = "127" ] && [ "$$2" = "69" ] && [ "$$3" = "76" ] && [ "$$4" = "70" ] && [ "$$5" = "2" ] || { echo "dist: $$f is not ELF64, so its stack hardening cannot be read" >&2; exit 1; }; \
				case "$$6" in 1) en=little ;; 2) en=big ;; *) echo "dist: $$f has unknown ELF data encoding $$6" >&2; exit 1 ;; esac; \
				if [ "$$en" = little ]; then \
					phoff=$$(( $${33} + ($${34} << 8) + ($${35} << 16) + ($${36} << 24) + ($${37} << 32) + ($${38} << 40) + ($${39} << 48) + ($${40} << 56) )); \
					phentsize=$$(( $${55} + ($${56} << 8) )); phnum=$$(( $${57} + ($${58} << 8) )); \
				else \
					phoff=$$(( $${40} + ($${39} << 8) + ($${38} << 16) + ($${37} << 24) + ($${36} << 32) + ($${35} << 40) + ($${34} << 48) + ($${33} << 56) )); \
					phentsize=$$(( $${56} + ($${55} << 8) )); phnum=$$(( $${58} + ($${57} << 8) )); \
				fi; \
				[ "$$phoff" -ge 64 ] && [ "$$phoff" -le 65536 ] || { echo "dist: $$f has an unreadable program-header offset ($$phoff)" >&2; exit 1; }; \
				[ "$$phentsize" -ge 56 ] || { echo "dist: $$f program-header size $$phentsize is under an ELF64 header" >&2; exit 1; }; \
				[ "$$phnum" -le 64 ] || { echo "dist: $$f claims $$phnum program headers, past the bound this check reads" >&2; exit 1; }; \
				end=$$((phoff + phnum * phentsize)); \
				set -- $$(od -An -tu1 -v -N "$$end" "$$f"); \
				[ $$# -eq "$$end" ] || { echo "dist: $$f ends inside its program headers" >&2; exit 1; }; \
				shift "$$phoff"; i=0; stack=""; interp=0; \
				while [ "$$i" -lt "$$phnum" ]; do \
					if [ "$$en" = little ]; then \
						pt=$$(( $$1 + ($$2 << 8) + ($$3 << 16) + ($$4 << 24) )); pf=$$(( $$5 + ($$6 << 8) + ($$7 << 16) + ($$8 << 24) )); \
					else \
						pt=$$(( $$4 + ($$3 << 8) + ($$2 << 16) + ($$1 << 24) )); pf=$$(( $$8 + ($$7 << 8) + ($$6 << 16) + ($$5 << 24) )); \
					fi; \
					case "$$pt" in 3) interp=1 ;; 1685382481) stack=$$pf ;; esac; \
					shift "$$phentsize"; i=$$((i + 1)); \
				done; \
				[ -n "$$stack" ] || { echo "dist: $$f has no GNU_STACK segment, so its stack executability is unrecorded" >&2; exit 1; }; \
				[ $$((stack & 1)) -eq 0 ] || { echo "dist: $$f GNU_STACK is executable (flags $$stack), want RW without X" >&2; exit 1; }; \
				[ "$$interp" -eq 0 ] || { echo "dist: $$f names a PT_INTERP loader, so it is not the static exe link the linux asset claims" >&2; exit 1; }; \
				;; \
			darwin) \
				magic=$$(od -An -tx1 -N 4 "$$f" | tr -d ' '); \
				case "$$magic" in cffaedfe) en=little ;; feedfacf) en=big ;; *) echo "dist: $$f is not Mach-O 64-bit (magic $$magic), so its PIE flag cannot be read" >&2; exit 1 ;; esac; \
				set -- $$(od -An -tu1 -v -N 28 "$$f"); \
				[ $$# -eq 28 ] || { echo "dist: $$f Mach-O flags unreadable" >&2; exit 1; }; \
				if [ "$$en" = little ]; then flags=$$(( $${25} + ($${26} << 8) + ($${27} << 16) + ($${28} << 24) )); \
				else flags=$$(( $${28} + ($${27} << 8) + ($${26} << 16) + ($${25} << 24) )); fi; \
				[ $$((flags & 2097152)) -ne 0 ] || { echo "dist: $$f does not record MH_PIE (flags $$flags), so it is not the pie link the darwin asset claims" >&2; exit 1; }; \
				;; \
		esac; \
		echo "verified $$f ($$goos/$$goarch)"; \
	done

# The one place a release asset's name is computed. `gauntlet update` derives
# the same name from GOOS/GOARCH at runtime (internal/selfupdate), and both
# release workflows used to spell it out again in shell; asking the Makefile
# means a renamed asset fails one test rather than a job pointing at a file
# that no longer exists.
# GOHOSTOS/GOHOSTARCH, not GOOS/GOARCH: `go env GOOS` echoes an in-flight
# cross-compile target from the environment, so a caller who exports GOOS to
# make a scratch build for another platform (a Go developer testing arm64, or
# this Makefile's own dist, which sets it per target) got a path naming a
# binary that cannot run here, and `smoke` then refused a healthy release over
# a file it was never going to execute. What `smoke` runs has to be built for
# the machine it runs on, which is what GOHOST* names.
.PHONY: host-artifact
host-artifact: ## print the path dist/ uses for the binary built for this host
	@echo "$(DIST)/$(BINARY)_$(VERSION)_$$($(GO) env GOHOSTOS)_$$($(GO) env GOHOSTARCH)"

# Linking is not running: a host binary that builds and then refuses to start
# passes dist and fails only where it is used. Both workflows that build one
# run this target instead of the same block of shell twice, so the check a
# release is gated on is the one a contributor can run by hand before tagging.
# The version line also names the full build mode (`plain`, then the tags,
# platform, cgo, instruction level, and buildmode dist builds with): a
# release binary must report that mode, so a race, covered, or otherwise
# differently built asset staged here fails rather than passing on version
# alone and carrying its instrumentation into a figure a reader takes
# beside it. `dist` checks the same settings against the binary itself;
# smoke repeats the comparison against what the binary reports, so a
# gcflags, asan/msan, experiment-set, or wrong-link build fails here too.
.PHONY: smoke
smoke: ## run the host binary dist built and check the version it reports
	@binary="$$($(MAKE) --no-print-directory host-artifact VERSION=$(VERSION))"; \
	[ -x "$$binary" ] || { \
		echo "smoke: $$binary is missing or not executable; build it with 'make dist VERSION=$(VERSION)'" >&2; \
		exit 1; \
	}; \
	os="$$($(GO) env GOHOSTOS)"; arch="$$($(GO) env GOHOSTARCH)"; \
	case "$$arch" in amd64) level="+amd64=$(GOAMD64)" ;; arm64) level="+arm64=$(GOARM64)" ;; *) level= ;; esac; \
	exp=""; experiments="$$($(GO) env GOEXPERIMENT)"; if [ -n "$$experiments" ]; then exp="+experiments=$$experiments"; fi; \
	want="$(BINARY) $(VERSION) (plain$(if $(TAGS),+tags=$(TAGS),)+$$os/$$arch+cgo=0$$level+buildmode=$(if $(filter $(shell $(GO) env GOHOSTOS),linux),exe,pie)$$exp)"; \
	got="$$("$$binary" version)"; \
	echo "$$binary: $$got"; \
	[ "$$got" = "$$want" ] || { \
		echo "smoke: $$binary reports \"$$got\", want \"$$want\"" >&2; \
		exit 1; \
	}

# A release is a claim about a tag, and -buildvcs=false is what makes the
# binaries reproducible: the bytes carry no revision and no dirty flag, so a
# build from a modified tree is indistinguishable from a clean one, and the
# published assets would name source no reviewer read. Order-only, so the
# refusal comes before the suite and the four cross-compiles rather than
# after them.
#
# A source tarball is not a git work tree, and "clean" is a question only git
# can answer there; the tag and the pinned toolchain are the whole claim there,
# and `make dist` and `make repro` are the checks behind it.
.PHONY: clean-tree
clean-tree: ## fail unless the working tree has no uncommitted or untracked change
	@git rev-parse --is-inside-work-tree >/dev/null 2>&1 || exit 0; \
	dirty=$$(git status --porcelain) || exit 1; \
	if [ -n "$$dirty" ]; then \
		echo "clean-tree: the working tree is not the tag, so assets built here would ship unreviewed source:" >&2; \
		printf '%s\n' "$$dirty" >&2; \
		echo "clean-tree: commit or discard the above, then run this again" >&2; \
		exit 1; \
	fi

# `check` is a prerequisite, not a separate CI step: the test suite compiles
# the tree but never vets it or checks its formatting, so without it a tag
# could ship a binary built from a tree that `make ci` rejects.
#
# if/else, not `cmd && sum || fallback`: a sha256sum that exists but fails
# mid-list would otherwise fall through to shasum and append a second,
# conflicting copy of the entries to checksums.txt.
#
# The inventory is CycloneDX JSON, read out of each built binary's own build
# info, so it names what shipped rather than what the tree would resolve to,
# and a scanner reads it without this Makefile. cmd/sbom uses the standard
# library alone: the artifact that describes the dependency surface must not
# add to it.
.PHONY: release
release: | clean-tree release-version check test dist artifacts ## build every platform and write dist/checksums.txt, dist/sbom.json and dist/LICENSE
	@echo "release artifacts in $(DIST)/ (upload every binary plus checksums.txt, sbom.json and LICENSE)"

# The files that sit beside the binaries rather than being them, split out of
# `release` so the dist job runs them on every push. Before this they were
# written only by a tagged release, so a change that broke the inventory, or a
# checksums.txt whose entries no longer matched what it names, reached a tag
# before anything noticed; `dist` and `smoke` in CI exercise the binaries alone.
# A file that verifies its own checksums can still be empty, so the recipe ends
# by refusing to report success for a missing or empty one: `test -s` over
# dist/sbom.json was otherwise a check CI ran and no make target reproduced.
# The verification and the test are each wrapped so their failure is the
# recipe's own: a command substitution or a `||` chain whose status the next
# `;` discards reports success over a checksum that never matched.
#
# checksums.txt names the binaries and, once sbom has written it, sbom.json:
# the inventory's hash rides in the same list the release attestation signs
# per entry, so the document a scanner reads is bound to the attested set
# rather than merely sitting beside it. `gauntlet update` looks its asset
# up by name, so the extra line changes nothing it reads.
#
# LICENSE is the third, copied out of the tree rather than built: a binary
# released under the AGPL travels with the text of the grant it is offered
# under, and a consumer who downloads one over a link has no other way to read
# the terms without the repository beside it. It is not in checksums.txt and
# the release attestations do not cover it, so it is a document beside the
# release rather than an artifact of it.
.PHONY: artifacts
artifacts: dist ## write dist/checksums.txt, dist/sbom.json and dist/LICENSE from the built binaries
	@install -m 0644 LICENSE "$(DIST)/LICENSE"
	@set -e; if command -v sha256sum >/dev/null 2>&1; then \
		cd "$(DIST)" && LC_ALL=C sha256sum $(BINARY)_* > checksums.txt; \
	else \
		cd "$(DIST)" && LC_ALL=C shasum -a 256 $(BINARY)_* > checksums.txt; \
	fi
	$(GO) run ./cmd/sbom -o "$(DIST)/sbom.json" -version $(VERSION) "$(DIST)"/$(BINARY)_*
	@set -e; if command -v sha256sum >/dev/null 2>&1; then \
		cd "$(DIST)" && LC_ALL=C sha256sum sbom.json >> checksums.txt; \
	else \
		cd "$(DIST)" && LC_ALL=C shasum -a 256 sbom.json >> checksums.txt; \
	fi
	@cd "$(DIST)" || exit 1; \
	if command -v sha256sum >/dev/null 2>&1; then sha256sum -c checksums.txt >/dev/null; \
	else shasum -a 256 -c checksums.txt >/dev/null; fi || { \
		echo "artifacts: $(DIST)/checksums.txt does not match the files it names" >&2; \
		exit 1; \
	}; \
	for f in checksums.txt sbom.json LICENSE; do \
		[ -s "$$f" ] || { echo "artifacts: $(DIST)/$$f is missing or empty" >&2; exit 1; }; \
	done; \
	echo "artifacts: checksums.txt, sbom.json and LICENSE in $(DIST)/"

# The same source must produce the same bytes wherever it is built: -trimpath
# strips build paths, nothing in a Go binary embeds a timestamp, and
# -buildvcs=false keeps git metadata out, so two builds from different
# directories, locale, timezone, and git state are byte-identical. This
# target proves it instead of asserting it: two full copies of the tree, one
# built pinned to C/UTC, one under the ambient environment, then cmp. Side b
# strips LC_ALL and TZ rather than inheriting the C and UTC this Makefile
# exports, so the second build really does see the host's locale and zone.
# Side b also strips SOURCE_DATE_EPOCH (the Makefile exports a default of 0,
# so inheriting it would pin both sides to the same stamp and a recipe that
# dated itself from the wall clock would pass) and has every file's mtime
# reset to a fixed distant date: tar preserves mtimes, so without the reset
# both copies carry identical timestamps and a build that embedded file
# mtimes would compare equal to itself. `touch -t` is POSIX, so the reset
# reads the same under GNU and BSD userland. The
# tree is archived to a file then extracted twice: a tar pipe would hide a
# failing create behind a successful extract (POSIX sh has no pipefail). The archive is the whole working tree minus what .gitignore
# covers, so anything a build or a run leaves behind would otherwise be copied
# into two trees under $HOME. That is why `.gauntlet/` and `.gauntlet.lock`
# are ignored (a run of this tool in its own checkout leaves a lane worktree
# per job and its lock behind) and why `.env` is: the tokens .env.example is a
# template for. One of the copies would then build from state the other does
# not have.
#
# The members come from git's own ignore-aware listing, handed to tar as file
# names, not from tar `--exclude` patterns. libarchive matches a pattern with
# no slash against the basename of every path component, so a pattern like
# `--exclude=./gauntlet` also drops `cmd/gauntlet` and the copies cannot
# build, while GNU tar anchors its patterns and never did: the two
# implementations archived different trees. A name list has no dialect. It
# also reaches into subdirectories, where an anchored `./__pycache__` exclude
# never did, and a new `.gitignore` entry covers the archive the moment it is
# written, which is what TestMakefileReproArchiveMirrorsGitignore holds the
# recipe to. A tracked path missing from the working tree makes the tar step
# fail, which is the honest reading of an archive of the working tree.
#
# Every platform in PLATFORMS is checked, not just the host's: those are the
# binaries `dist` ships, and a reproducibility claim that covers one of four
# proves nothing about the other three. CI runs it on every push.
#
# The two files that sit beside the binaries are compared too, and each copy
# writes them under the release asset name rather than a bare binary name, so
# the glob that fills checksums.txt reads the same names here as it does in
# `artifacts`. A release ships six files, not four: checksums.txt and sbom.json
# are built from the binaries and read by `gauntlet update` and by a scanner, so
# a claim covering only the binaries leaves two published artifacts unverified.
# sbom.json is the interesting one, since its serial number is hashed from what
# it describes rather than drawn at random and its licenses are resolved out of
# the module cache: that is a claim about determinism, and this is where it is
# checked. The stamp is VERSION, the same value `dist` is handed, so the two
# targets describe the same release.
#
# The two copies of a platform build at the same time and the platforms stay
# in sequence, so a mismatch is still reported next to the platform it belongs
# to. `set -e` carries the recipe rather than a `&&` chain: `cmd && (build) &`
# would background the whole preceding list, archive and all.
#
# Each copy gets its own GOCACHE, because a shared one lets the second build
# reuse the first build's compiled objects: -trimpath makes the two builds
# hash to the same cache key, so a build that leaked its own directory would
# hand copy b the object copy a compiled, and cmp would compare a with a and
# pass. GOMODCACHE stays shared, since it holds downloads verified by go.sum
# and nothing path-dependent is built from it.
# `:=` for the reason TMPDIR has it, and the recipe below rm -rf's this path
# before building: an exported REPRO_DIR would otherwise choose it.
REPRO_DIR := $(HOME)/.cache/gauntlet/repro

.PHONY: repro
repro: | toolchain
repro: ## verify reproducibility: build twice from different paths/locale/TZ, compare
	@test "$(REPRO_DIR)" != "/.cache/gauntlet/repro" || { echo "HOME is unset; set HOME or REPRO_DIR to a disk-backed directory" >&2; exit 1; }
	@set -e; \
		rm -rf "$(REPRO_DIR)"; \
		mkdir -p "$(REPRO_DIR)/a/dist" "$(REPRO_DIR)/b/dist"; \
		trap 'rm -rf "$(REPRO_DIR)"' EXIT; \
		git ls-files -z --cached --others --exclude-standard > "$(REPRO_DIR)/src.files" && \
		tar -cf "$(REPRO_DIR)/src.tar" --null -T "$(REPRO_DIR)/src.files" && \
		for side in a b; do \
			tar -C "$(REPRO_DIR)/$$side" -xf "$(REPRO_DIR)/src.tar" || exit 1; \
		done; \
		find "$(REPRO_DIR)/b" -exec touch -t 200102030405.06 {} + || exit 1; \
		for target in $(PLATFORMS); do \
			goos=$${target%/*}; goarch=$${target#*/}; \
			case "$$goos" in linux) mode=exe ;; *) mode=pie ;; esac; \
			asset="$(BINARY)_$(VERSION)_$${goos}_$${goarch}"; \
			echo "repro: $$target (copy a: LC_ALL=C TZ=UTC SOURCE_DATE_EPOCH pinned, copy b: ambient locale/TZ/SOURCE_DATE_EPOCH and reset mtimes)"; \
			(cd "$(REPRO_DIR)/a" && GOCACHE="$(REPRO_DIR)/a.gocache" CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch TZ=UTC LC_ALL=C \
				$(GO) build $(GOTAGS) -trimpath -buildvcs=false -buildmode=$$mode -ldflags "$(LDFLAGS)" -o dist/$$asset $(CMD)) & \
			pa=$$!; \
			(cd "$(REPRO_DIR)/b" && GOCACHE="$(REPRO_DIR)/b.gocache" CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch env -u LC_ALL -u TZ -u SOURCE_DATE_EPOCH \
				$(GO) build $(GOTAGS) -trimpath -buildvcs=false -buildmode=$$mode -ldflags "$(LDFLAGS)" -o dist/$$asset $(CMD)) & \
			pb=$$!; \
			wait $$pa || exit 1; wait $$pb || exit 1; \
			cmp "$(REPRO_DIR)/a/dist/$$asset" "$(REPRO_DIR)/b/dist/$$asset" || exit 1; \
		done; \
		for side in a b; do \
			(cd "$(REPRO_DIR)/$$side/dist" && if command -v sha256sum >/dev/null 2>&1; then \
				LC_ALL=C sha256sum $(BINARY)_* > checksums.txt; \
			else \
				LC_ALL=C shasum -a 256 $(BINARY)_* > checksums.txt; \
			fi) || exit 1; \
			(cd "$(REPRO_DIR)/$$side" && $(GO) run ./cmd/sbom -o dist/sbom.json -version $(VERSION) dist/$(BINARY)_$(VERSION)_*) \
				|| { echo "repro: sbom generation failed on copy $$side" >&2; exit 1; }; \
			(cd "$(REPRO_DIR)/$$side/dist" && if command -v sha256sum >/dev/null 2>&1; then \
				LC_ALL=C sha256sum sbom.json >> checksums.txt; \
			else \
				LC_ALL=C shasum -a 256 sbom.json >> checksums.txt; \
			fi) || exit 1; \
		done; \
		for f in checksums.txt sbom.json; do \
			cmp "$(REPRO_DIR)/a/dist/$$f" "$(REPRO_DIR)/b/dist/$$f" || exit 1; \
		done; \
		echo "repro: identical bytes from different paths, locales, timezones, file mtimes, and SOURCE_DATE_EPOCH"

# A release is cut from a tag, and the tag is the one thing that names the
# version: the workflow derives it from GITHUB_REF_NAME and hands it to both
# `release` and `smoke`. `VERSION` still defaults to `dev` so a contributor's
# `make build` needs no version, and a `make release` that inherited that
# default would build a complete, self-consistent, wrong release: assets named
# gauntlet_dev_darwin_arm64, a binary reporting `gauntlet dev`, and a
# `make smoke VERSION=dev` that passes, because it compares the stamp against
# the same placeholder it was handed. The pull-request dist job is not
# affected: it builds `VERSION=ci`, which is a version like any other and ships
# nothing. `ci` stays allowed for that leg only; every other accepted value
# must be version-shaped (a dot, a prerelease `-`, or the bare `ci`), because
# VERSION is interpolated unquoted into `LDFLAGS` (`-X main.version=$(VERSION)`)
# and into release asset names: `VERSION='1.2.3 -s -w'` would inject linker
# flags into a release build, and `VERSION='1.2/x'` would write assets outside
# `dist/`. The character closure (`0-9A-Za-z.+-`, no `..`, no leading/trailing
# dot, at most one `+`) is what keeps either spelling out while admitting
# `1.26.0-rc.1`, `1.44.0+build`, and a `v`-prefixed tag.
#
# Order-only where `release` names it, so the refusal comes before the suite
# and the four cross-compiles rather than after them, and so it sits below
# every line docs/THREAT_MODEL.md points at.
.PHONY: release-version
release-version:
	@case "$(VERSION)" in \
		""|dev) \
			echo "release-version: VERSION='$(VERSION)' is the local default; a release is built from a tag: 'make release VERSION=x.y.z'" >&2; \
			exit 1;; \
	esac; \
	case "$(VERSION)" in \
		*[!0-9A-Za-z.+-]*|*..*|.*|*.|*+*+*|*-*+*) \
			echo "release-version: VERSION='$(VERSION)' is not a version; a release is built from a tag: 'make release VERSION=x.y.z'" >&2; \
			exit 1;; \
	esac; \
	rest="$(VERSION)"; \
	case "$$rest" in *+*) rest=$${rest%%+*} ;; esac; \
	case "$$rest" in *-*|*.*|ci) ;; *) echo "release-version: VERSION='$(VERSION)' is not a version; a release is built from a tag: 'make release VERSION=x.y.z'" >&2; exit 1 ;; esac

# The first command a contributor runs on a new machine answers the whole
# "what is missing" question in one run: without it the Go minimum is caught
# by toolchain-min, the C compiler by test-cgo, and uvx and shellcheck by
# check-scripts, which `make verify` reaches only after `make check` has run,
# so a machine missing two of them learns about the second only after
# installing the first and running the loop again.
#
# Every check below reports the tool, what to install, and which targets need
# it, and the failure is counted rather than raised at the first gap: a
# contributor who is told one missing thing at a time re-runs this once per
# tool, which is the loop this target exists to remove. The exit status is 1
# when anything is missing, so a script can gate on it, and the checks that
# passed are still printed, because a target that works is worth saying so.
#
# The Go comparison, the Go version to name, and the shellcheck pin are the
# ones toolchain-min and check-scripts already use, so the three cannot report
# three different answers about one machine.
#
# The scratch directory is probed by writing a file, not by `mkdir -p`, which
# answers for a directory that exists and cannot be written to: the one case
# where every test target is about to fail and the preflight said ok.
#
# tar, cmp, and a checksum tool are the other three, and no other target
# preflights them: repro archives the tree with tar and compares the binaries
# with cmp, and artifacts writes and verifies dist/checksums.txt with one, so a
# machine missing them learns it from a raw tar or shasum error after the
# release-path targets have already been read. `install` belongs here for the
# same reason and was the one gap left: `make install` writes the binary with
# it and compares the one it replaces with cmp, and neither was named anywhere
# but the recipe that needed them.
#
# The screenshot script's browser and image tool belong here for the same
# reason fc-match does: scripts/shots.sh is the only target that needs them,
# a fresh machine learns about all three from that script's own failure
# otherwise, and doctor already names the font preflight the script runs.
# Bash belongs here too: the script's shebang names it, but `sh
# scripts/shots.sh` reaches the bashisms without the shebang, and doctor
# is where a fresh machine learns that before the first run.
.PHONY: doctor-core
doctor-core: ## check only what build and test-pkg need (what make setup gates on)
	@DOCTOR_CORE=1 $(MAKE) --no-print-directory doctor DOCTOR_CORE=1

.PHONY: doctor
doctor: ## report every missing prerequisite in one run, with what to install
	@missing=0; \
	ok() { printf '  ok      %s\n' "$$1"; }; \
	bad() { printf '  MISSING %s\n            install: %s\n            needed by: %s\n' "$$1" "$$2" "$$3" >&2; missing=$$((missing + 1)); }; \
	min=$$(awk '$$1 == "go" { print $$2; exit }' go.mod 2>/dev/null); \
	if [ -z "$$min" ]; then \
		echo "doctor: no go.mod in $$(pwd), so there is no Go minimum to check against" >&2; \
		exit 1; \
	fi; \
	if ! command -v "$(GO)" >/dev/null 2>&1; then \
		bad "Go $$min or newer" "install $$min or newer from https://go.dev/dl/" "build, run, install, and every check and test target"; \
	else \
		have=$$($(GO) env GOVERSION); have=$${have#go}; have=$${have%%-*}; \
		if awk -v have="$$have" -v want="$$min" 'BEGIN { \
			split(have, h, "."); split(want, w, "."); \
			for (i = 1; i <= 3; i++) { \
				if (h[i] + 0 > w[i] + 0) { exit 0 } \
				if (h[i] + 0 < w[i] + 0) { exit 1 } \
			} \
			exit 0 \
		}'; then \
			ok "go $$have (go.mod asks for $$min or newer)"; \
		else \
			bad "Go $$min or newer" "install $$min or newer from https://go.dev/dl/ (make pins GOTOOLCHAIN=local, so it will not fetch one for you)" "build, run, install, and every check and test target"; \
		fi; \
	fi; \
	cc=cc; command -v "$(GO)" >/dev/null 2>&1 && cc=$$($(GO) env CC); \
	if command -v "$$cc" >/dev/null 2>&1; then \
		ok "C compiler $$cc (the race detector needs cgo)"; \
	else \
		bad "a C compiler ($$cc)" "install GCC or Clang; on macOS: xcode-select --install" "test, test-pkg, cover, ci, verify"; \
	fi; \
	if command -v git >/dev/null 2>&1; then \
		gitver=$$(git --version 2>/dev/null | awk '{print $$3}'); \
		gitwant="2.24"; \
		if awk -v have="$$gitver" -v want="$$gitwant" 'BEGIN { \
			split(have, h, "."); split(want, w, "."); \
			for (i = 1; i <= 2; i++) { \
				if ((h[i] + 0) > (w[i] + 0)) { exit 0 } \
				if ((h[i] + 0) < (w[i] + 0)) { exit 1 } \
			} \
			exit 0 \
		}'; then \
			ok "git $$gitver (needs $$gitwant or newer)"; \
		else \
			bad "git $$gitwant or newer (found $$gitver)" "install git $$gitwant or newer: branch and revision arguments are separated with --end-of-options, which older git rejects" "every target: the worktrees a run cuts live under .gauntlet/worktrees in the reviewed repository"; \
		fi; \
	else \
		bad "git" "install git" "every target: the worktrees a run cuts live under .gauntlet/worktrees in the reviewed repository"; \
	fi; \
	if [ "$$(uname -s)" = Darwin ]; then \
		if [ -x /usr/bin/sandbox-exec ]; then \
			ok "Seatbelt launcher /usr/bin/sandbox-exec"; \
		else \
			bad "/usr/bin/sandbox-exec" "restore the macOS system Seatbelt launcher" "run, test, test-pkg, cover, ci, verify"; \
		fi; \
	fi; \
	if [ -z "$$DOCTOR_CORE" ]; then \
	if command -v uvx >/dev/null 2>&1; then \
		ok "uvx (uv $$(uv --version 2>/dev/null | awk '{print $$2}'), CI pins $(UV_VERSION))"; \
	else \
		bad "uvx" "install uv $(UV_VERSION): https://docs.astral.sh/uv/getting-started/installation/" "check-scripts, fmt-scripts, verify"; \
	fi; \
	pywant=$$(awk '{print; exit}' .python-version 2>/dev/null); \
	if [ -n "$$pywant" ] && command -v uv >/dev/null 2>&1 && uv python find --no-project "$$pywant" >/dev/null 2>&1; then \
		ok "Python $$pywant (.python-version; uv resolves it for check-scripts)"; \
	else \
		bad "Python $$pywant (.python-version)" "install Python $$pywant, or install uv so 'uv python install $$pywant' fetches it" "check-scripts, fmt-scripts, verify"; \
	fi; \
	if command -v shellcheck >/dev/null 2>&1; then \
		ok "shellcheck $$(shellcheck --version 2>/dev/null | awk '/^version:/ {print $$2}') (pin $(SHELLCHECK_VERSION))"; \
	else \
		bad "shellcheck" "macOS: brew install shellcheck; Linux: your package manager ships it as shellcheck" "check-scripts, verify"; \
	fi; \
	if command -v node >/dev/null 2>&1; then \
		ok "node $$(node --version 2>/dev/null) (pin $(NODE_VERSION))"; \
	else \
		bad "node" "install node $(NODE_VERSION) from https://nodejs.org/" "check-scripts, verify"; \
	fi; \
	fi; \
	probe="$(TMPDIR)/.doctor-writable.$$$$"; \
	if mkdir -p "$(TMPDIR)" 2>/dev/null && (umask 077 && : >"$$probe") 2>/dev/null; then \
		rm -f "$$probe"; ok "test scratch directory $(TMPDIR)"; \
	else \
		bad "a writable disk-backed test scratch directory ($(TMPDIR))" "set TMPDIR on the make command line; tests must not use a tmpfs or an ignored path inside this repository" "test, test-pkg, cover, ci, verify"; \
	fi; \
	modcache=""; command -v "$(GO)" >/dev/null 2>&1 && modcache=$$($(GO) env GOMODCACHE 2>/dev/null); \
	if [ -n "$$modcache" ]; then \
		mprobe="$$modcache/.doctor-writable-modcache.$$$$"; \
		if mkdir -p "$$modcache" 2>/dev/null && (umask 077 && : >"$$mprobe") 2>/dev/null; then \
			rm -f "$$mprobe"; ok "Go module cache $$modcache (the first build or tidy downloads there)"; \
		else \
			bad "a writable Go module cache ($$modcache)" "point GOMODCACHE at a directory you own: GOMODCACHE=/path/to/modcache make check; a read-only home or stale root-owned cache otherwise fails tidy with permission errors" "build, tidy, check, test, ci, verify"; \
		fi; \
	fi; \
	if [ -z "$$DOCTOR_CORE" ]; then \
	gopath=""; command -v "$(GO)" >/dev/null 2>&1 && gopath=$$($(GO) env GOPATH 2>/dev/null); \
	if [ -n "$$gopath" ]; then \
		gprobe="$$gopath/.doctor-writable-gopath.$$$$"; \
		if mkdir -p "$$gopath" 2>/dev/null && (umask 077 && : >"$$gprobe") 2>/dev/null; then \
			rm -f "$$gprobe"; ok "Go path $$gopath (go run fetches the pinned analyzers there)"; \
		else \
			bad "a writable Go path ($$gopath)" "point GOPATH at a directory you own: GOPATH=/path/to/gopath make check; a read-only home or stale root-owned tree otherwise fails the pinned analyzer fetch with permission errors" "check, staticcheck, vuln, ci, verify"; \
		fi; \
	fi; \
	fi; \
	gocache=""; command -v "$(GO)" >/dev/null 2>&1 && gocache=$$($(GO) env GOCACHE 2>/dev/null); \
	if [ -n "$$gocache" ]; then \
		cprobe="$$gocache/.doctor-writable-gocache.$$$$"; \
		if mkdir -p "$$gocache" 2>/dev/null && (umask 077 && : >"$$cprobe") 2>/dev/null; then \
			rm -f "$$cprobe"; ok "Go build cache $$gocache (every build and test compiles there)"; \
		else \
			bad "a writable Go build cache ($$gocache)" "point GOCACHE at a directory you own: GOCACHE=/path/to/gocache make build; a read-only home or stale root-owned cache otherwise fails the first build with 'failed to initialize build cache' and no fix" "build, run, install, tidy, check, test, ci, verify"; \
		fi; \
	fi; \
	if [ -z "$$DOCTOR_CORE" ]; then \
	if command -v tar >/dev/null 2>&1 && command -v cmp >/dev/null 2>&1; then \
		ok "tar and cmp (repro archives the tree twice and compares the binaries)"; \
	else \
		bad "tar and cmp" "both are in the base system on Linux and macOS; a trimmed container image is the usual gap" "repro"; \
	fi; \
	if command -v install >/dev/null 2>&1; then \
		ok "install (make install writes the binary with it, and cmp keeps the one it replaces)"; \
	else \
		bad "install" "coreutils on Linux, part of the base system on macOS; a minimal container image drops it" "install"; \
	fi; \
	if command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1; then \
		ok "sha256sum or shasum (artifacts writes and verifies dist/checksums.txt with it)"; \
	else \
		bad "sha256sum or shasum" "coreutils on Linux, shasum from perl on macOS" "artifacts, release"; \
	fi; \
	if command -v npx >/dev/null 2>&1; then \
		ok "npx (wrangler $(WRANGLER_VERSION) and Biome $(BIOME_VERSION))"; \
		wprobe="$(WRANGLER_CHECK_CONFIG_HOME)/.doctor-writable-wrangler.$$$$"; \
		if mkdir -p "$(WRANGLER_CHECK_CONFIG_HOME)" 2>/dev/null && (umask 077 && : >"$$wprobe") 2>/dev/null; then \
			rm -f "$$wprobe"; ok "wrangler check config home $(WRANGLER_CHECK_CONFIG_HOME) (site-check's dry run writes its log there)"; \
		else \
			bad "a writable wrangler check config home ($(WRANGLER_CHECK_CONFIG_HOME))" "point TMPDIR at a disk-backed directory you own: make check-scripts TMPDIR=/path/to/scratch; wrangler mkdirs the config home for its log on every run, dry run included" "site-check, check-scripts, verify"; \
		fi; \
		wprobe2="$(WRANGLER_CONFIG_HOME)/.doctor-writable-wrangler-deploy.$$$$"; \
		if mkdir -p "$(WRANGLER_CONFIG_HOME)" 2>/dev/null && (umask 077 && : >"$$wprobe2") 2>/dev/null; then \
			rm -f "$$wprobe2"; ok "wrangler deploy config home $(WRANGLER_CONFIG_HOME) (the login session site-deploy reads)"; \
		elif [ "$(WRANGLER_CONFIG_HOME)" = "$(HOME)/.config" ]; then \
			echo "  note    wrangler deploy config home $(WRANGLER_CONFIG_HOME) is not writable: point WRANGLER_CONFIG_HOME at a session home you own before make site-deploy" >&2; \
		else \
			bad "a writable wrangler deploy config home ($(WRANGLER_CONFIG_HOME))" "point WRANGLER_CONFIG_HOME at a directory you own holding the login session: WRANGLER_CONFIG_HOME=/path/to/config make site-deploy; a read-only or root-owned config home otherwise fails the deploy's log write" "site-deploy"; \
		fi; \
	else \
		bad "npx" "install Node.js; it provides the npx that fetches the pinned wrangler" "site-check, site-deploy, check-web, fmt-web"; \
	fi; \
	if command -v fc-match >/dev/null 2>&1; then \
		ok "fc-match (scripts/shots.sh preflights the fonts it names)"; \
	else \
		bad "fc-match" "install fontconfig; scripts/shots.sh needs it to refuse a substitute font before rendering" "shots"; \
	fi; \
	browser=""; \
	for c in chromium chromium-browser google-chrome google-chrome-stable; do \
		if command -v "$$c" >/dev/null 2>&1; then browser="$$c"; break; fi; \
	done; \
	if [ -n "$$browser" ]; then \
		ok "$$browser (scripts/shots.sh rasterizes the screenshots with it)"; \
	elif [ -x "/Applications/Chromium.app/Contents/MacOS/Chromium" ] || [ -x "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" ]; then \
		ok "Chromium or Google Chrome app (scripts/shots.sh rasterizes the screenshots with it)"; \
	else \
		bad "chromium or Google Chrome" "install a Chromium-based browser; scripts/shots.sh rasterizes the SVG screenshots with it" "shots"; \
	fi; \
	if command -v magick >/dev/null 2>&1 || command -v convert >/dev/null 2>&1; then \
		ok "ImageMagick (magick or convert; scripts/shots.sh writes the PNGs with it)"; \
	else \
		bad "ImageMagick (magick or convert)" "install ImageMagick; scripts/shots.sh writes and strips the screenshot PNGs with it" "shots"; \
	fi; \
	if command -v ffmpeg >/dev/null 2>&1; then \
		ok "ffmpeg (scripts/shots.sh writes the site's lossless WebP screenshot twins with it; the WebP/AVIF pixel proofs in cmd/gauntlet decode with it)"; \
	else \
		bad "ffmpeg" "install ffmpeg; scripts/shots.sh writes the lossless WebP twins with it and the WebP/AVIF pixel proofs decode with it" "shots, test, test-pkg, cover, ci, verify"; \
	fi; \
	if command -v rsvg-convert >/dev/null 2>&1; then \
		ok "rsvg-convert (the site-mark render proof rasterizes with it)"; \
	else \
		bad "rsvg-convert" "install librsvg (Linux: librsvg2-bin; macOS: brew install librsvg); the site-mark render proof rasterizes the logo SVGs with it" "test, test-pkg, cover, ci, verify"; \
	fi; \
	fi; \
	ok "flock syscall (the runner's directory lock is syscall.Flock in the binary; no flock binary is exec'd, and macOS ships none)"; \
	if [ -z "$$DOCTOR_CORE" ]; then \
	if command -v perl >/dev/null 2>&1 && command -v python3 >/dev/null 2>&1; then \
		ok "perl and python3 (the runner pump-leak and session-isolation tests require them)"; \
	else \
		bad "perl and python3" "install perl and python3; the runner tests that simulate a detached grandchild and read session ids fail without them" "test, test-pkg, cover, ci, verify"; \
	fi; \
		if command -v bash >/dev/null 2>&1; then \
			ok "bash (scripts/shots.sh runs under it)"; \
		else \
			bad "bash" "install bash; scripts/shots.sh needs it (its shebang names it, and sh cannot run it)" "shots"; \
		fi; \
	fi; \
	if [ "$$missing" -gt 0 ]; then \
		if [ -n "$$DOCTOR_CORE" ]; then \
			echo "doctor-core: $$missing prerequisite(s) missing; run 'make doctor' for the full prerequisite list" >&2; \
		else \
			echo "doctor: $$missing prerequisite(s) missing; the targets above still work without them" >&2; \
		fi; \
		exit 1; \
	fi; \
	if [ -n "$$DOCTOR_CORE" ]; then \
		echo "doctor-core: every prerequisite build and test-pkg need is present. Start with 'make build', then 'make test-pkg PKG=./internal/<package>'."; \
	else \
		echo "doctor: every prerequisite is present. Start with 'make build', then 'make test-pkg PKG=./internal/<package>'."; \
	fi
