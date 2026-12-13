// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command gauntlet runs a codebase through its bundled review prompts,
// dispatched to whichever AI coding agents are installed.
package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/runx"
	"github.com/maci0/gauntlet/internal/safefile"
	"github.com/maci0/gauntlet/internal/selfupdate"
	"github.com/maci0/gauntlet/internal/telemetry"
	"github.com/maci0/gauntlet/internal/ui"
)

func main() {
	version = resolveVersion(version)
	// Go's runtime exits with SIGPIPE (141) on a broken stdout/stderr pipe
	// before any handler runs, so `gauntlet --help | head -n1` died 141 while
	// `schema | head -n1` (one buffered write) and `runs --json | head -n1`
	// (exit 1) disagreed. Ignoring it lets every write path report EPIPE the
	// same way its other write failures already do: exit 1, named on stderr.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run(os.Args[1:]))
}

// version is stamped at build time: go build -ldflags "-X main.version=1.2.3".
// A build that stamps nothing keeps the source default, and then the version
// the Go toolchain embedded is read instead, so `go install ...@v1.2.3`
// reports 1.2.3 rather than dev. Resolution happens in main, not here: -X
// can only replace variables whose initializer is a constant, and this file
// must stay one for release stamping to reach every display surface.
var version = "dev"

// writeRecorder wraps a writer and remembers its first failure, so a
// stream of unchecked line writes can report a dead destination once, at
// the end, instead of every caller checking after its own line. Writers
// reach it under report.Serialized's lock, but the run's tail reads the
// failure without that lock and signal handlers are not joined before it
// runs, so Err is guarded by mu and read through firstErr.
type writeRecorder struct {
	W   io.Writer
	mu  sync.Mutex
	Err error
}

func (w *writeRecorder) Write(p []byte) (int, error) {
	n, err := w.W.Write(p)
	if err != nil {
		w.mu.Lock()
		if w.Err == nil {
			w.Err = err
		}
		w.mu.Unlock()
	}
	return n, err
}

// firstErr returns the first write failure recorded, synchronised with Write.
func (w *writeRecorder) firstErr() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Err
}

func setExitJSON() {
	exitMu.Lock()
	exitState.json = true
	exitMu.Unlock()
}

func exitKind() string {
	exitMu.Lock()
	defer exitMu.Unlock()
	return exitState.kind
}

func setLastFailExit(msg string) {
	exitMu.Lock()
	exitState.lastWrite = msg
	exitMu.Unlock()
}

// buildInfo is this binary's recorded build info, read once: both the
// version stamp and the build mode come from it.
var buildInfo, _ = debug.ReadBuildInfo()

// resolveVersion returns the stamped version unless nothing was stamped, in
// which case it falls back to the module version the build recorded.
func resolveVersion(stamped string) string {
	return resolveStamped(stamped, buildInfo)
}

func buildModeOf() string {
	return buildMode(buildInfo)
}

// resolveStamped keeps an explicit -ldflags stamp untouched. A toolchain build
// without one records "(devel)" for an out-of-module build, possibly nothing,
// and since go1.27 its own tag plus "+dirty" for a working-tree build; the
// first two stay dev, everything else names the tag honestly rather than
// inventing a number an update check could act on.
func resolveStamped(stamped string, bi *debug.BuildInfo) string {
	if stamped != "dev" || bi == nil || bi.Main.Version == "" || bi.Main.Version == "(devel)" {
		return stamped
	}
	return strings.TrimPrefix(bi.Main.Version, "v")
}

// buildMode names how this binary was compiled, from the build settings the
// toolchain recorded in it. A figure read beside the version is only
// comparable when the mode that produced the binary travels with it: a
// race-detector test binary and a plain release build differ in
// optimization and instrumentation, yet carried the same version line. The
// go command records -race and -cover only when they were passed, so absent
// means neither was used. The recorded -compiler travel by value when it
// is not gc: a gccgo build read alike as plain while timing code
// generation the shipped gc build never ran. The recorded -tags and
// CGO_ENABLED travel too:
// `make bench` and a shipped build differ in them (bench pins CGO off;
// TAGS=notoktop or an empty TAGS drops a driver or transcript reading), and
// a mode that named only instrumentation read those builds alike as
// "plain", so a figure from one passed for a figure from the other. The
// recorded GOAMD64 or GOARM64 travels for the same reason: the shipped
// level is v1 or v8.0, and a GOAMD64=v3 build beside it read alike as
// "plain" while carrying different, wider instruction encodings, so a
// figure timed on the v3 binary passed for a shipped-level figure. The
// recorded GOOS and GOARCH travel the same way: a linux/arm64 figure beside
// a darwin/amd64 one read alike as "plain" while timing a different
// binary, so the platform is named whenever the toolchain recorded it. A
// binary recorded at no level names none rather than guessing the host's.
// No build info at all (a fixture carrying none) names nothing rather
// than guessing. The recorded -gcflags travel too, as the value itself:
// `-gcflags=all=-N` compiles unoptimized, so a figure from that binary
// read alike as a plain shipped figure while times over (or under)
// optimization it never ran. The recorded -asmflags travel the same
// way, as the value itself: assembler arguments change code generation
// (a language-level or trimpath pin beside a figure), yet the toolchain
// records it and a mode dropping it read that binary as plain shipped.
// The recorded coverage build flags travel by name: the toolchain
// stamps `-coverpkg`/`-covermode` (which set `-cover` the same way, so
// the lead already reads `cover`), `-coverbindir`, and a
// `-coverprofile` path; a binary whose coverage was scoped to a
// different package set or mode read alike as full-package coverage.
// The recorded -pgo is unrecoverable after the fact: the toolchain
// stamps no `-pgo` setting (its `=off` read alike as the shipped auto
// profile), and `-overlay` likewise stores no setting, its replaced
// sources unrecoverable from the binary. Both are refused beside a
// timed figure by the Makefile guards instead, as `-toolexec` is below.
// The recorded -asan and -msan travel as
// `asan` and `msan` for the same reason: both instrument the code they
// time the way -race does, and their absence is recorded only when the
// flag went unpassed. The recorded -buildmode travels as its value for
// the same reason: the shipped build links `exe` on Linux and `pie`
// elsewhere, and a figure from the other link read alike as plain while
// timing a different link. The recorded GOEXPERIMENT travels for the
// same reason: the toolchain stamps the experiment set that differs
// from its baseline into every binary, so a GOEXPERIMENT=greenteagc
// build read alike as plain while running an experiment the shipped
// empty set never enables; an experiment beside the shipped build's
// pinned empty set (and GOFIPS140=off) — GOEXPERIMENT=simd, which the
// Makefile's bench guard refuses by name — or an ambient
// `go env GOEXPERIMENT` turns on code generation this figure never
// ran, yet read alike as plain. An empty recording (the shipped
// default set, or no line at all) names none. The recorded GOFIPS140
// travels for the same reason: `off` records no line, while
// `inprocess` (or a pinned module version) stamps the FIPS module it
// selects — with `fips140=on` in DefaultGODEBUG and a
// `fips140v1.26` entry in -tags — so a FIPS build read alike as the
// shipped `off` build unless the selection travels. -ldflags does not
// travel: the shipped build stamps the version through it, so naming
// it would mark the release binary itself as odd. A -toolexec wrapper
// is recorded nowhere in the binary, so no name here can carry it; the
// Makefile refuses it beside a timed figure instead.
func buildMode(bi *debug.BuildInfo) string {
	if bi == nil {
		return ""
	}
	var race, cover, asan, msan, coverPkg, coverMode, coverBindir bool
	var coverProfile string
	var tags, cgo, level, gcflags, asmflags, goos, goarch, linkmode, experiments, fips, compiler string
	for _, s := range bi.Settings {
		switch s.Key {
		case "-race":
			race = s.Value == "true"
		case "-cover":
			cover = s.Value == "true"
		case "-asan":
			asan = s.Value == "true"
		case "-msan":
			msan = s.Value == "true"
		case "-compiler":
			compiler = s.Value
		case "-gcflags":
			gcflags = s.Value
		case "-asmflags":
			asmflags = s.Value
		case "-coverpkg":
			coverPkg = s.Value != ""
			cover = cover || s.Value != ""
		case "-covermode":
			coverMode = s.Value != ""
			cover = cover || s.Value != ""
		case "-coverbindir":
			coverBindir = s.Value != ""
		case "-coverprofile":
			coverProfile = s.Value
		case "-buildmode":
			linkmode = s.Value
		case "-tags":
			tags = s.Value
		case "CGO_ENABLED":
			cgo = s.Value
		case "GOOS":
			goos = s.Value
		case "GOARCH":
			goarch = s.Value
		case "GOAMD64":
			level = "amd64=" + s.Value
		case "GOARM64":
			level = "arm64=" + s.Value
		case "GOEXPERIMENT":
			experiments = s.Value
		case "GOFIPS140":
			fips = s.Value
		}
	}
	platform := goos
	if goos != "" && goarch != "" {
		platform = goos + "/" + goarch
	} else if goarch != "" {
		platform = goarch
	}
	var parts []string
	switch {
	case race && cover:
		parts = append(parts, "race+cover")
	case race:
		parts = append(parts, "race")
	case cover:
		parts = append(parts, "cover")
	default:
		parts = append(parts, "plain")
	}
	if tags != "" {
		parts = append(parts, "tags="+tags)
	}
	if platform != "" {
		parts = append(parts, platform)
	}
	switch cgo {
	case "0", "1":
		parts = append(parts, "cgo="+cgo)
	}
	if level != "" {
		parts = append(parts, level)
	}
	if gcflags != "" {
		parts = append(parts, "gcflags="+gcflags)
	}
	if asmflags != "" {
		parts = append(parts, "asmflags="+asmflags)
	}
	if coverPkg {
		parts = append(parts, "coverpkg")
	}
	if coverMode {
		parts = append(parts, "covermode")
	}
	if coverBindir {
		parts = append(parts, "coverbindir")
	}
	if coverProfile != "" {
		parts = append(parts, "coverprofile")
	}
	if linkmode != "" {
		parts = append(parts, "buildmode="+linkmode)
	}
	if asan {
		parts = append(parts, "asan")
	}
	if msan {
		parts = append(parts, "msan")
	}
	if experiments != "" {
		parts = append(parts, "experiments="+experiments)
	}
	if fips != "" {
		parts = append(parts, "fips140="+fips)
	}
	if compiler != "" && compiler != "gc" {
		parts = append(parts, "compiler="+compiler)
	}
	return strings.Join(parts, "+")
}

// Exit codes, matching the Python original so scripts keep working.
const (
	exitOK          = 0
	exitFail        = 1  // a run failed, or a report (doctor) and an update found nothing usable
	exitUsage       = 2  // usage error
	exitLocked      = 75 // EX_TEMPFAIL: another instance holds the lock
	exitInterrupted = 128 + int(syscall.SIGINT)
)

// interrupted reports whether err is ctx's cancellation, which every caller
// maps to exitInterrupted rather than to a usage error. ctx.Err is read as
// well because the run's own quit cancels ctx without the err it returns
// naming the cause.
func interrupted(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || ctx.Err() != nil
}

// dirRun is one directory's slice of a run.
type dirRun struct {
	dir     string
	set     prompt.Set
	reviews []string
	// split is --split resolved against this directory's reviews.
	split     map[string]int
	lock      *runner.Lock
	r         *runner.Runner
	controlMu sync.Mutex
	stats     *runner.Stats
	loops     int
	// carriedLoops are the loops this directory finished in an earlier
	// process, before a hot reload handed the run over.
	carriedLoops    int
	carriedControls runner.ControlHandoff
	excludedReviews map[string]bool
	// prep and snapshot exist only in stacked mode: the preflight already run
	// for this directory, and the checkout of its pinned base commit that
	// prompt discovery and the suggest step read instead of the user's tree.
	prep     *runner.StackPrep
	repo     *gitx.Repo
	snapshot *gitx.Worktree
}

func (d *dirRun) run(ctx context.Context) {
	d.r.Run(ctx)
	d.loops = addLoopsSaturating(d.carriedLoops, d.r.Loops())
}

// reportDirs is the shape the end-of-run summary reads: what each directory
// contributed, and nothing about how the run holds its state. The summary is
// presentation, so it takes a value and not the run's own record.
func reportDirs(runs []*dirRun) []report.Dir {
	dirs := make([]report.Dir, 0, len(runs))
	for _, d := range runs {
		dirs = append(dirs, report.Dir{Stats: d.stats, Loops: d.loops})
	}
	return dirs
}

// scanDir is where this directory's prompts and suggestion signals are read.
// A stacked run reads the snapshot of the fetched remote base, so uncommitted
// or local-only files cannot steer a run that publishes remote-based work.
func (d *dirRun) scanDir() string {
	if d.snapshot != nil {
		return d.snapshot.Dir
	}
	return d.dir
}

func run(argv []string) (code int) {
	resetExit()
	defer func() { writeExitEnvelope(code) }()
	var feed *ndjsonText
	defer func() {
		if feed != nil {
			if err := feed.Flush(); err != nil {
				// A write failure the command already reported (its prose
				// line and the envelope naming it) needs no second line:
				// a flush retry of the same dead pipe only duplicates it.
				// Only a failure no failExit named reaches here.
				if lastFailExit() == "" {
					fmt.Fprintf(os.Stderr, "cannot write JSON output: %v\n", err)
				}
			}
		}
	}()

	opts, err := parseFlags(argv)
	if err != nil {
		if hw, ok := errors.AsType[errHelpWrite](err); ok {
			if jsonRequested(argv) {
				setExitJSON()
			}
			return failExit("failed", hw.Error())
		}
		if errors.Is(err, errHelp) {
			return exitOK
		}
		if jsonRequested(argv) {
			setExitJSON()
		}
		if pe, ok := errors.AsType[parseError](err); ok {
			kind := pe.kind
			if kind == "" {
				kind = "usage"
			}
			noteExit(kind, pe.Error(), pe.hint)
			return exitUsage
		}
		fmt.Fprintln(os.Stderr, err)
		noteExit("usage", err.Error(), "")
		return exitUsage
	}
	if opts.presetArgv != nil {
		argv = opts.presetArgv
	}
	if opts.wantsJSON() {
		opts.noColor = true
		setExitJSON()
	}

	// A state tree from before the root moved to the XDG state directory is
	// moved here, before anything below reads it. schema and version promise
	// not to touch the state root.
	if opts.command != "schema" && opts.command != "version" {
		if msg := gauntlethome.Migrate(); msg != "" {
			fmt.Fprintf(os.Stderr, "Warning: %s\n", normalize.RedactHome(msg))
		}
	}

	// Every stream this process prints goes here, and three goroutines write
	// it in a plain run: the reporter, and the two signal handlers. The
	// wrapper is applied last, after --log has decided the destination, so a
	// caller's write is one unit of work across every file it reaches. A lock
	// per file would not do that: a multi-writer's Write is a loop, and the
	// second file would then be free to interleave inside the first one's
	// line.
	//
	// JSON on the review path turns each existing line into one record. The
	// wrapper sits on the console side of the tee, so the log file keeps the
	// human bytes.
	out := io.Writer(os.Stdout)
	if opts.wantsJSON() && (opts.command == "" || opts.command == "review") {
		feed = &ndjsonText{dst: os.Stdout}
		out = feed
	}
	pal := report.Palette{On: report.ColorEnabled(os.Stdout) && !opts.noColor}

	// The launcher and the dashboard draw through lipgloss, which sees
	// NO_COLOR but not this flag; hand the request over before either draws.
	if opts.noColor {
		ui.SetMonochrome()
	}

	// --log tees every stream this process writes. Native multi-writer, not a
	// tee subprocess: one less dependency and no broken-pipe failure mode.
	var logWriter io.Writer
	var logRec *writeRecorder
	if opts.logFile != "" {
		f, err := openLogFile(opts.logFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			noteExit("usage", err.Error(), "")
			return exitUsage
		}
		defer func() {
			// Record the log before closing it: a run's --log file is the
			// copy kept where the terminal was not, so a power cut between
			// the last write and the close must not lose the tail the
			// operator kept the file for. Close alone leaves the bytes in
			// the page cache, the same window the journal's Flush closes
			// with a sync. A failed sync is the failure, reported like a
			// failed close, and the close still runs.
			serr := f.Sync()
			if err := f.Close(); serr == nil {
				serr = err
			}
			// The synced bytes are half of a new file: its name lives in
			// the directory until that is synced, so a power cut keeps the
			// contents and loses the file the operator kept them for. The
			// journal records the same entry on create; the log's close is
			// the only place left that claimed durability without it.
			if serr == nil {
				serr = safefile.SyncDir(filepath.Dir(opts.logFile))
			}
			if serr != nil {
				fmt.Fprintf(os.Stderr, "Warning: closing log file %s: %v\n", opts.logFile, serr)
			}
		}()
		// The lock belongs on the file, not on the console stream: while the
		// dashboard owns the screen, the run-control messages, the file
		// reporter, and both signal handlers write here and nowhere else, and
		// only the console stream goes through stdout's wrapper. The file's own
		// wrapper also covers the copy the console stream makes of every line,
		// so the log holds whole lines whichever way they arrived.
		// out may already be the NDJSON wrapper. The log keeps the
		// human bytes; the wrapper turns them into records on the console.
		// The recorder under the file's lock records a dead log the way
		// the console recorder records a dead stdout: the reporter and
		// the TUI summary write unchecked, and a full disk must fail the
		// run's tail rather than truncate the log it kept the file for.
		logRec = &writeRecorder{W: f}
		logWriter, out = report.LogWriters(out, logRec)
		pal.On = false // escape codes would land in the file too
	}
	// The review run's reporter and summary write unchecked line by line,
	// so a dead stdout pipe would truncate the report and still exit on
	// the reviews alone. The recorder sits under the Serialized lock, so
	// every writer reaches it one line at a time, and the run's tail
	// reports its first failure the way the listing commands do.
	console := &writeRecorder{W: out}
	stdout := io.Writer(&report.Serialized{W: console})

	// Run-control messages ("Finishing: …", signal receipts) must not fight
	// the dashboard for a screen it owns: a raw write into the alt screen
	// leaves stray text across the frame. While --tui is up, the header's
	// FINISHING label carries the news, and --log keeps the words.
	runCtl := io.Writer(stdout)
	if opts.tui {
		if logWriter != nil {
			runCtl = logWriter
		} else {
			runCtl = io.Discard
		}
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	graceful := &gracefulStop{}
	if stagesInterrupts(opts.command) {
		watchSignals(ctx, stop, runCtl, graceful)
	} else {
		// No reviews run in this process (`pick` composes one and calls run
		// again; `resume` re-execs into one): Ctrl-C or SIGTERM stops it.
		var stopSignals context.CancelFunc
		ctx, stopSignals = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stopSignals()
	}

	switch opts.command {
	case "pick":
		return cmdPick(ctx, stdout, opts)
	case "doctor":
		return doctorAt(stdout, pal, opts.bin, opts.width, opts.wantsJSON())
	case "update":
		return cmdUpdate(ctx, stdout, pal, opts)
	case "runs":
		return cmdRuns(stdout, pal, opts.runsLimit, opts.runsOffset, opts.fields, opts.restoreRun, opts.wantsJSON())
	case "show":
		return cmdShow(stdout, opts.showRun, opts.wantsJSON())
	case "resume":
		return cmdResumeAt(stdout, pal, opts.resumeRun, opts.wantsJSON())
	case "web":
		return cmdWeb(ctx, stdout, opts)
	case "schema":
		return cmdSchema(stdout, opts.schemaArgs)
	case "version":
		if opts.wantsJSON() {
			return writeVersionJSON(stdout)
		}
		// The mode rides beside the version in text too, not only in JSON:
		// a figure copied from this line (a benchmark transcript, a
		// `make smoke` log) otherwise reads alike for a plain release build
		// and a race-detector build, which differ in instrumentation and
		// in what a timing taken beside them means. No build info recorded
		// means mode "" and the bare line, as writeVersionJSON's omitempty.
		line := "gauntlet " + version
		if mode := buildModeOf(); mode != "" {
			line += " (" + mode + ")"
		}
		if _, err := fmt.Fprintf(stdout, "%s\n", line); err != nil {
			return failExit("failed", fmt.Sprintf("cannot write the version: %v", err))
		}
		return exitOK
	}

	dirs := opts.resolvedDirs

	// OTel export is configured once, before any work, so a bad variable stops
	// the run instead of losing its telemetry.
	tel, err := telemetry.FromEnv(version)
	if err != nil {
		return failExit("usage", err.Error())
	}

	// Continue a run that a hot reload interrupted, so counters and the
	// journal survive the swap. Loaded before discovery: a resumed stacked
	// run must pin its predecessor's base commit before anything is read.
	// A successor whose handoff cannot be read must stop here: starting a
	// fresh run would re-apply finished reviews under a new id.
	var prior handoff
	resumed, err := selfupdate.LoadState(&prior)
	if err != nil {
		return failExit("failed", fmt.Sprintf("Cannot resume the interrupted run: %v", err))
	}
	if prior.Dirs == nil {
		prior.Dirs = map[string]dirHandoff{}
	}
	// A negative Reloads is not a count (LoadState reads unvalidated JSON):
	// it would read as generation 0 in laneTag, colliding with a fresh run's
	// branch names, and nextReloads would hand it back to the successor.
	if prior.Reloads < 0 {
		prior.Reloads = 0
	}

	// Agents: explicit list, or everything installed. --list and --show-prompt
	// only read prompts, so they must work on a machine that has not installed
	// an agent yet; doctor is how you find that out.
	agents := opts.agents
	autoDetected := false
	if len(agents) == 0 {
		agents = agent.Installed()
		autoDetected = true
	}
	if opts.needsAgents() {
		if len(agents) == 0 {
			return failExit("usage", fmt.Sprintf("No auto-detectable agents found in PATH. Install one of: %s, "+
				"or name an agent explicitly with --agents.", strings.Join(agent.Valid, ", ")))
		}
		if missing := missingAgentTool(agents, opts.bin); missing != "" {
			return failExit("usage", fmt.Sprintf("Required tool not found in PATH: %s", missing))
		}
	}
	// The indexer --semcode needs is checked here, beside the agent CLIs and
	// before the locks: a machine without it learns so from the invocation,
	// rather than from a run that took its locks and then stopped. The check
	// is the same one buildSemcodeIndex makes, kept beside the flag so the
	// two cannot disagree about which binary is meant.
	if opts.semcode && !opts.list && !opts.dryRun && opts.showPrompt == "" && !resumed && agent.Resolve(semcodeIndexer) == "" {
		return failExit("usage", fmt.Sprintf("Required tool not found in PATH: %s "+
			"(named by --semcode; `gauntlet doctor` reports it)", semcodeIndexer))
	}

	runs := make([]*dirRun, 0, len(dirs))
	for _, dir := range dirs {
		runs = append(runs, &dirRun{dir: dir})
	}
	defer releaseAll(runs)

	runID := prior.RunID
	// origin is the wall instant the run began, for the journal. startedAt
	// is what time.Since measures against in this process: a fresh run uses
	// now (monotonic), a resumed one is reconstructed from the predecessor's
	// measured elapsed so an NTP step during the exec cannot exhaust or
	// extend --runtime.
	var origin, startedAt time.Time
	// One clock read for both the id and the shard: two reads either side of
	// a UTC midnight would put a fresh run's id date and its directory one
	// day apart.
	now := time.Now()
	// The same reading everywhere below: the seed this run derives has to be
	// the one the id was stamped with, not a second read a microsecond later.
	clock := func() time.Time { return now }
	if !resumed || runID == "" {
		runID = journal.NewRunID(now)
		origin, startedAt = now, now
		// The run's one RNG seed, resolved here and nowhere else: the suggest
		// step's agent order and the schedule's shuffles both draw from it, so
		// the number the journal prints on failure replays the whole run
		// rather than the schedule alone.
		opts.seed = effectiveSeed(opts.seed, 0, clock)
	} else {
		origin = resumeOrigin(now, prior)
		startedAt = resumeStart(now, prior)
		// The interrupted process's seed, so the reviews this one still has to
		// run draw from the number the journal already recorded.
		opts.seed = effectiveSeed(opts.seed, prior.Seed, clock)
	}
	// Name the journal run on every span and metric point, before Start
	// publishes a reader: the id is the pivot from a trace or metric back
	// to the journal line (gauntlet show <id>).
	if tel != nil {
		tel.SetRunID(runID)
	}

	// The run's clock, defined next to the instant it is anchored on so every
	// reader below shares one handle: the suggest transcript's stamps, the
	// runner's elapsed times and runtime budget, the sample debounce, the
	// event stamps, and the dashboard. Advanced by the monotonic reading, so
	// an NTP step during the run cannot expire or extend a budget.
	runClock := func() time.Time { return startedAt.Add(time.Since(startedAt)) }

	ownArtifacts := map[string]bool{}
	if opts.logFile != "" {
		ownArtifacts[gitx.RealPath(opts.logFile)] = true
	}
	locked := false
	lockAll := func() int {
		for _, d := range runs {
			lockPath := runner.LockPath(d.dir)
			lock, err := runner.Acquire(lockPath)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				if errors.Is(err, runner.ErrLocked) {
					noteExit("locked", err.Error(), "")
					return exitLocked
				}
				noteExit("failed", err.Error(), "")
				return exitFail
			}
			d.lock = lock
			ownArtifacts[gitx.RealPath(lockPath)] = true
		}
		locked = true
		return -1
	}

	// Stacked mode fronts every check before any agent, the suggestion agent
	// included: the dirty-checkout consent, remote and gh validation, the
	// pinned base fetch, and the snapshot worktree that discovery reads. The
	// locks come first, so the fetch and the snapshot never race another
	// gauntlet in the same clone. Informational modes skip all of it: they
	// read the local tree and open no remote of their own. They are not
	// silent, though -- the suggest step below runs before --list and
	// --dry-run print, because the schedule they print is what it decides.
	informational := opts.showPrompt != "" || opts.list || opts.dryRun
	if opts.stackedPRs && !informational {
		if code := lockAll(); code >= 0 {
			return code
		}
		stdin := bufio.NewReader(os.Stdin)
		interactive := stdinIsTerminal()
		// Registered before the loop: with several directories, a decline or
		// failure on a later one must still remove the snapshots the earlier
		// ones already created.
		defer cleanupSnapshots(runs)
		for _, d := range runs {
			err := stackPreflight(ctx, d, opts, prior.Dir(d.dir), resumed, runID,
				ownArtifacts, stdin, interactive, stdout)
			if errors.Is(err, errAborted) {
				fmt.Fprintln(stdout, "Aborted.")
				return exitOK
			}
			if interrupted(ctx, err) {
				return exitInterrupted
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				if errors.Is(err, errStackConfirm) {
					noteExit("confirmation_required", err.Error(), "Pass --yes or --yolo.")
				} else {
					noteExit("usage", err.Error(), "")
				}
				return exitUsage
			}
		}
	}

	// Discovery and selection happen per directory: a project can carry its
	// own *-review.md files, so the available set differs per tree. A stacked
	// run discovers in its base snapshot rather than the user's checkout.
	for _, d := range runs {
		set, warnings, err := prompt.Discover(ctx, opts.promptDir, d.scanDir())
		if err != nil {
			if interrupted(ctx, err) {
				return exitInterrupted
			}
			if opts.promptDir != "" {
				err = fmt.Errorf("--prompt-dir %s: %w", opts.promptDir, err)
			}
			return failExit("usage", err.Error())
		}
		for _, w := range warnings {
			fmt.Fprintf(os.Stderr, "Warning: %s\n", w)
		}
		if set.Len() == 0 {
			return failExit("usage", fmt.Sprintf("No reviews found for %s", d.dir))
		}
		d.set = set
	}

	// Informational modes print prompts or schedules, then exit. A review
	// found in a later directory is the one asked for: the first directory to
	// carry the name decides, and a name no set has reports the miss against
	// the first one.
	if opts.showPrompt != "" {
		for _, d := range runs {
			if setHasReview(d.set, opts.showPrompt) {
				return cmdShowPrompt(stdout, d.set, opts)
			}
		}
		return cmdShowPrompt(stdout, runs[0].set, opts)
	}

	// Resolved for every directory, a resumed one included: a hot reload keeps
	// its schedule but must keep splitting it too.
	for _, d := range runs {
		var err error
		if d.split, err = splitIn(d, opts); err != nil {
			return failExit("usage", err.Error())
		}
	}
	// One tally for every directory's runner: --token-budget is a ceiling on
	// what the run spends, and a per-runner total would make it a ceiling per
	// directory, so N directories would allow N times the budget. It starts at
	// zero here because each directory's carried results are seeded into it
	// below, which is what carries a reload's spending into its successor.
	// It is declared before planning so the suggest step's spend joins it.
	var runTokens runner.Tokens
	opts.runTokens = &runTokens

	if err := planReviews(ctx, needPlanning(runs, prior, resumed), opts, agents, stdout, pal,
		runClock, func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTimer(d)
			return t.C, func() { t.Stop() }
		}); err != nil {
		if errors.Is(err, errAborted) {
			return exitOK
		}
		if interrupted(ctx, err) {
			return exitInterrupted
		}
		if errors.Is(err, errAgentFailed) {
			return failExit("failed", err.Error())
		}
		return failExit("usage", err.Error())
	}

	if opts.list {
		for i, d := range runs {
			if len(runs) > 1 {
				if i > 0 {
					fmt.Fprintln(stdout)
				}
				fmt.Fprintln(stdout, pal.Bold(d.dir))
			}
			if err := report.ListReviews(stdout, pal, d.set, d.reviews, opts.width); err != nil {
				return failExit("failed", fmt.Sprintf("cannot write review listing: %v", err))
			}
		}
		return exitOK
	}
	if opts.dryRun {
		if err := dryRun(stdout, pal, runs, agents, opts); err != nil {
			return failExit("failed", fmt.Sprintf("cannot write dry run: %v", err))
		}
		// A dry run prints what a real run would do, so a flag on it that
		// this machine cannot honor is said once, beside the schedule it
		// would have had to build. stderr: the schedule stays on stdout.
		if opts.semcode && agent.Resolve(semcodeIndexer) == "" {
			fmt.Fprintf(os.Stderr, "Warning: --semcode needs %s in PATH, which this machine "+
				"does not have: a real run would stop with exit 2 before its first review\n", semcodeIndexer)
		}
		return exitOK
	}
	for _, d := range runs {
		d.excludedReviews, err = excludedIn(d, opts)
		if err != nil {
			return failExit("usage", err.Error())
		}
		if len(d.excludedReviews) > 0 {
			d.reviews = slices.DeleteFunc(slices.Clone(d.reviews), func(name string) bool {
				return d.excludedReviews[name]
			})
		}
	}

	if opts.presetArgv != nil && !opts.yes {
		if !stdinIsTerminal() {
			return failExit("confirmation_required", "starting a preset without a terminal requires --yes")
		}
		fmt.Fprintf(stdout, "Preset directory: %s\n", normalize.Display(dirs[0]))
		if !confirm(stdout, opts, len(runs[0].reviews)) {
			fmt.Fprintln(stdout, "Aborted.")
			return exitOK
		}
	}

	// From here the run is real: take the locks before doing anything an agent
	// could observe. A stacked run already took them, before its preflight.
	if !locked {
		if code := lockAll(); code >= 0 {
			return code
		}
	}

	// The index describes the tree, not this process: a reload inherits the
	// one its predecessor built rather than spending another half hour.
	if opts.semcode && !resumed {
		if code := buildSemcodeIndex(ctx, stdout, runs); code != exitOK {
			return code
		}
	}

	jrnl, err := journal.Open(runID, now)
	if err != nil {
		// The run continues without a journal, so this line is the only
		// record that the machine is not recording anything: say what is
		// lost and where the reason is spelled out, rather than leaving a
		// path error to be read as a one-off.
		fmt.Fprintf(os.Stderr, "Warning: cannot write run journal: %v\n", err)
		fmt.Fprintln(os.Stderr, "Warning: this run leaves no history; gauntlet doctor reports why the state root cannot hold one")
	} else if prior.JournalError != "" {
		// A predecessor process could not record the whole run and its
		// quiet close said so before the exec; seed this journal with
		// that loss so this process's Close reports it instead of a
		// summary that reads as though the journal were complete.
		jrnl.SeedError(errors.New(prior.JournalError), prior.JournalDropped)
	}

	bus := runner.NewBus()
	// The run's one clock, set before anything reads it: the dashboard and
	// the reporter take theirs from Clock below, and the runner, the sample
	// debounce, and the event stamps all read the bus itself.
	bus.SetClock(runClock)
	reportEvents := bus.Subscribe(1024)
	journalEvents := bus.Subscribe(1024)
	lockEvents := bus.Subscribe(1024)
	var telEvents <-chan runner.Event
	if tel != nil {
		telEvents = bus.Subscribe(1024)
		tel.Start(bus.Clock(), func(msg string) { bus.Publish(runner.Event{Kind: runner.EvLog, Text: msg}) })
	}
	closeTelemetry := func() {
		if tel == nil {
			return
		}
		if err := tel.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: telemetry flush failed: %v\n", err)
		}
	}

	// journalDrained is closed by the journal consumer after it has
	// written and, at a review or loop boundary, flushed the event it just
	// handled. The checkpoint writer waits on it: a checkpoint saved
	// before the flush would be durable (saveCheckpoint syncs) while the
	// journal record for the review it just retired sat in the page
	// cache, so a power cut would lose that result and resume would skip
	// the review. Events published before the checkpoint snapshot entered
	// the channel before the snapshot; the consumer is FIFO, so once the
	// post-snapshot drain reports back, every record the snapshot cited
	// is on disk. A nil journal (Open failed) still signals, so the
	// checkpoint remains the only record and resume stays available.
	// Buffered one: a level signal, not a counting token. The consumer
	// keeps at most one pending signal, and the writer takes at most
	// one per checkpoint, so a progress report with no fresh journal
	// event behind it never blocks — the Flush the writer takes itself
	// covers that tail.
	journalDrained := make(chan struct{}, 1)
	journalDone := make(chan struct{})
	var consumers sync.WaitGroup
	tapSink, tapGate := loadWebTap()
	// The web server's live tap: when a launch set a tap, forward a
	// subscription to it and record this run's finish/cancel controls for
	// the web endpoints. The CLI path leaves all three unset.
	if tapSink != nil {
		tapEvents := bus.Subscribe(8192)
		sink := tapSink
		consumers.Go(func() {
			for ev := range tapEvents {
				sink(ev)
			}
		})
		setWebRunControls(func() { graceful.request(nil) }, stop, runID)
	}
	consumers.Go(func() { noteLocks(runs, runID, lockEvents) })
	if tel != nil {
		consumers.Go(func() { tel.Consume(telEvents) })
	}
	consumers.Go(func() {
		for ev := range journalEvents {
			if runner.Droppable(ev.Kind) {
				continue
			}
			jrnl.Write(journaledEvent(ev))
			// Flush resume boundaries before a successor appends to this file.
			if ev.Kind == runner.EvLoopEnd || ev.Kind == runner.EvReviewEnd || ev.Control != nil {
				jrnl.Flush()
			}
			select {
			case journalDrained <- struct{}{}:
			default:
			}
		}
		close(journalDone)
	})

	var dashboardEvents <-chan runner.Event
	if opts.tui {
		dashboardEvents = bus.Subscribe(4096)
	} else {
		rep := &report.Reporter{Out: stdout, Pal: pal, MultiDir: len(runs) > 1, Quiet: opts.quiet, Now: bus.Clock()}
		consumers.Go(func() {
			rep.Consume(reportEvents)
		})
		// No explicit stamp, so each line reads the reporter's own clock at the
		// moment it is written. `now` is one reading taken before planReviews,
		// which blocks on a real agent for as long as --suggest-timeout allows,
		// so passing it here dated every header by the start of the suggest
		// step: a twelve-minute triage wrote a line stamped twelve minutes
		// early, and a --log file carried its timestamps out of order. The
		// next line, the seed, is written from the event stream and is stamped
		// when it happens.
		if resumed {
			rep.Logf(time.Time{}, "Reloaded into gauntlet %s (run %s, reload #%d, %d loops carried over)",
				version, runID, prior.Reloads, prior.Loops())
		}
		rep.Logf(time.Time{}, "gauntlet %s, run %s, agents: %s", version, runID, strings.Join(agent.Labels(agents), ", "))
		if autoDetected {
			rep.Logf(time.Time{}, "Auto-detected agents (name them with --agents to pin the pool)")
		}
		if opts.jobs > 1 {
			rep.Logf(time.Time{}, "Parallel mode: %d lanes, worktree-isolated and merged back", opts.jobs)
		} else if opts.stackedPRs {
			if opts.maxLoops == 1 {
				rep.Logf(time.Time{}, "Stacked PR mode: sequential reviews in one isolated worktree")
			} else {
				rep.Logf(time.Time{}, "Stacked PR mode: sequential reviews, new worktree per loop from the previous tip")
			}
		}
	}
	if opts.tui {
		// The dashboard owns the screen, so the reporter has nowhere to print.
		// With --log it still has somewhere to write: the file. Without one,
		// its subscription is drained, or the bus blocks when its buffer fills.
		if logWriter != nil {
			fileRep := &report.Reporter{Out: logWriter, Pal: report.Palette{}, MultiDir: len(runs) > 1, Quiet: opts.quiet, Now: bus.Clock()}
			consumers.Go(func() {
				fileRep.Consume(reportEvents)
			})
		} else {
			consumers.Go(func() {
				for range reportEvents {
				}
			})
		}
	}

	// Results, loop ends, and live controls request a crash checkpoint.
	// A waiting request captures the latest state.
	progress := make(chan struct{}, 1)
	onProgress := func() {
		select {
		case progress <- struct{}{}:
		default:
		}
	}

	for _, d := range runs {
		// A reloaded process inherits the same argv, so each directory's loop
		// budget must be reduced by what it already finished before the swap.
		carried := prior.Dir(d.dir)
		if _, done := carried.Controls.RemainingLoops(opts.maxLoops, carried.Loops); done {
			d.stats = runner.NewStats(startedAt, &runTokens)
			d.stats.Seed(carried.Results, carried.CommitRuns, carried.CommitFails)
			d.loops, d.carriedControls = carried.Loops, carried.Controls
			continue
		}
		maxLoops, baseDone := (runner.ControlHandoff{}).RemainingLoops(opts.maxLoops, carried.Loops)
		cfg := runner.Config{
			NoSandbox: opts.noSandbox, SandboxWrite: opts.sandboxWrite,
			Dir: d.dir, Set: d.set, Reviews: d.reviews, ExcludedReviews: d.excludedReviews, Agents: agents, Bin: opts.bin,
			Timeout: opts.timeout, Jobs: opts.jobs, Retries: opts.retries, MaxLoops: maxLoops,
			MaxReviews: opts.maxReviews,
			Started:    startedAt, ResumeQueue: carried.Pending,
			ResumeControls:             carried.Controls,
			ResumeBaseLoopLimitReached: baseDone,
			Runtime:                    opts.runtime, UsageCmd: opts.usageArgv, UsageLimit: opts.usageLimit,
			TokenBudget: opts.tokenBudget,
			RunTokens:   &runTokens,
			Commit:      opts.commit, Push: opts.push,
			StackedPRs: opts.stackedPRs, PRBase: opts.prBase, PushRemote: opts.pushRemote,
			// The stacked preflight (dirty consent included) already ran,
			// before the suggest step; New reuses its result instead of
			// checking or fetching again.
			StackPrep:            d.prep,
			ResumeLoops:          carried.Loops,
			ResumeStackHead:      carried.StackHead,
			ResumeStackHeadTip:   carried.StackHeadTip,
			ResumeStackPublished: carried.StackPublished,
			MergeInto:            opts.mergeInto,
			JobsTarget:           cmp.Or(carried.JobsTarget, opts.jobsTarget),
			ResolveConflicts:     opts.resolveConflicts,
			Seed:                 opts.seed,
			// The dashboard renders the feed from these events, so --tui must
			// not suppress them; only --quiet does.
			Yolo: opts.yolo, Paths: opts.paths, Split: d.split, AppendInstruction: opts.appendInstruction, Raw: opts.raw, Quiet: opts.quiet, Stream: opts.stream,
			ContinueSessions: opts.continueSessions,
			Gate:             tapGate,
			RunID:            runID, Version: version, OwnArtifacts: ownArtifacts,
			Generation: prior.Reloads, OnProgress: onProgress,
		}
		if tel != nil && tel.Tracing() {
			cfg.TraceChild = tel.ChildTrace
		}
		r, err := runner.New(ctx, cfg, bus)
		if errors.Is(err, runner.ErrDirtyTree) && !opts.stackedPRs {
			committed, refused := commitFirst(ctx, d.dir, agents, opts, stdout, pal, bus.Clock(), bus.AfterFn(), &runTokens)
			if committed {
				r, err = runner.New(ctx, cfg, bus)
			} else if refused {
				noteExit("confirmation_required", err.Error(), "Pass --yes or --yolo.")
			} else {
				noteExit("usage", err.Error(), "")
			}
		}
		if err != nil {
			code := exitUsage
			if interrupted(ctx, err) {
				code = exitInterrupted
			} else {
				fmt.Fprintln(os.Stderr, err)
				if exitKind() == "" {
					noteExit("usage", err.Error(), "")
				}
			}
			bus.Close()
			consumers.Wait()
			closeTelemetry()
			// The run never started, so it gets no index row; the quiet close
			// still flushes whatever New logged before it failed. A flush
			// that itself fails loses those events, so name it rather than
			// leaving the startup failure as the only word.
			if jerr := jrnl.CloseQuiet(); jerr != nil {
				fmt.Fprintf(os.Stderr, "Warning: cannot finish the run journal: %v\n", jerr)
			}
			return code
		}
		d.r = r
		d.stats = r.Stats()
		d.stats.Seed(carried.Results, carried.CommitRuns, carried.CommitFails)
		d.carriedLoops = carried.Loops
	}

	var dash *ui.Dashboard
	var rerun atomic.Bool
	controls := dashboardControls{runs: runs, argv: argv, bin: opts.bin, output: os.Stdout}
	if tapSink != nil {
		if err := webRun.attach(controls); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: cannot transfer the startup pause to the run: %v\n", err)
		}
	}
	if opts.tui {
		dash = ui.New(ui.Config{
			Version:    version,
			RunID:      runID,
			Dirs:       dirs,
			Agents:     agent.Labels(agents),
			Reviews:    allReviews(runs),
			Jobs:       opts.jobs,
			StackedPRs: opts.stackedPRs,
			Timeout:    opts.timeout,
			Budget:     opts.runtime,
			Started:    startedAt,
			// The run's clock, not a second wall clock: the dashboard's
			// first reading and its end-of-run stamp measure elapsed against
			// the same instant the runner does.
			Now: bus.Clock(),
			// `s` on the dashboard is the same request SIGQUIT makes.
			OnFinish: func() { graceful.request(nil) },
			OnRerun:  func() { rerun.Store(true) },
			Controls: controls.snapshot,
			Control:  controls.apply,
		}, dashboardEvents)
		defer dash.Release()
	}

	var checkpoints sync.WaitGroup
	checkpoints.Go(func() {
		writeCheckpoints(progress, journalDrained, journalDone, jrnl, runs, runID, origin, startedAt, opts.seed, prior.Reloads, argv, bus, runClock)
	})

	// From here a graceful quit has runners to reach; one that arrived while
	// they were being built applies now.
	graceful.arm(runs, runCtl)

	reloadPath := startReloadWatch(ctx, opts, runs, bus)
	var autoDone sync.WaitGroup
	autoCtx, stopAuto := context.WithCancel(ctx)
	if opts.autoUpdate {
		autoDone.Go(func() { autoUpdateLoop(autoCtx, opts, bus) })
	}

	// One goroutine per directory: distinct trees, distinct locks, no shared
	// mutable state beyond the event bus.
	var workers sync.WaitGroup
	for _, d := range runs {
		if d.r == nil {
			continue // finished its loops before the reload
		}
		workers.Go(func() { d.run(ctx) })
	}

	// ranToEnd records that every runner finished on its own. The dashboard
	// returning does not say whether they did: q on a finished screen closes a
	// run that completed, and q during a review stops one that did not.
	var ranToEnd atomic.Bool
	interrupted := false
	if dash != nil {
		// The dashboard owns the terminal and returns when the user quits or
		// the run ends; quitting cancels the run. A pending hot reload closes
		// it instead: the successor needs the terminal, and waiting for a
		// keypress would stall the swap indefinitely.
		go func() {
			workers.Wait()
			ranToEnd.Store(true)
			dash.Finish()
			// A reload needs the terminal back, and a graceful quit was a
			// request to leave: neither should wait for a keypress.
			if p := reloadPath.Load(); (p != nil && *p != "") || graceful.asking() {
				dash.Quit()
			}
		}()
		if err := dash.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "dashboard error: %v\n", err)
		}
		// The alt screen is gone and the runners may still be stopping. Say
		// why the dashboard left before that wait, which is otherwise a blank
		// terminal until the same command comes back.
		if rerun.Load() {
			fmt.Fprintf(stdout, "Running this command again.\n")
		}
		// Settle the ending before the cancel below: that cancel is this
		// process letting go of the context now the dashboard is gone, and a
		// run that finished would then exit 130 for closing its own screen.
		interrupted = wasInterrupted(ctx.Err() != nil, true, ranToEnd.Load())
		stop()
	}
	workers.Wait()
	// Every runner has returned, so nothing sends on progress any more; the
	// last checkpoint is on disk before anything below can exec or exit.
	close(progress)
	checkpoints.Wait()
	stopAuto()
	autoDone.Wait()
	bus.Close()
	consumers.Wait()
	closeTelemetry()

	// A pending reload takes over before anything final is printed: the
	// successor continues this run, and it writes the one summary that covers
	// all of it. pendingReload says when it does not.
	reloadFailed := false
	if path := pendingReload(reloadPath, rerun.Load(), graceful.asking()); path != "" {
		// The quiet close's failure rides the handoff to the successor:
		// a successful exec ends this process before any Close could
		// report what the journal dropped, and a silent short journal
		// reads as a complete run.
		journalErr := jrnl.CloseQuiet()
		// The run clock, not a second reading of the process's monotonic
		// source: the handoff's elapsed has to be the same figure the
		// checkpoint and the summary carry, or a replayed run records three
		// slightly different elapsed times for one instant.
		if code := doReload(path, runID, origin, max(runClock().Sub(startedAt), 0), runs, prior,
			opts.seed, argv, stdout, journalErr); code >= 0 {
			// The exec failed, or the handoff could not be saved and the
			// reload was aborted: no successor is coming, so finish the run
			// here. Returning without the summary would orphan the whole
			// journal, because the quiet close already skipped this process's
			// index row and the successor that was to write it will never
			// exist.
			reloadFailed = true
		}
	}

	wall := max(runClock().Sub(startedAt), 0)
	var summaryErr error
	switch {
	case !opts.tui:
		summaryErr = report.Summary(stdout, pal, reportDirs(runs), wall)
	case logWriter != nil:
		summaryErr = report.Summary(logWriter, report.Palette{}, reportDirs(runs), wall)
	}
	if summaryErr != nil {
		// stdout is the console recorder below, and the log file is
		// logRec's; a failure either already recorded would be named
		// twice (once here, once by its recorder check). Name it here
		// only when neither recorder saw it, and fail the run either way:
		// the summary, failed-review list included, did not land.
		seen := console.firstErr() != nil || (logRec != nil && logRec.firstErr() != nil)
		if !seen && lastFailExit() == "" {
			msg := fmt.Sprintf("cannot write the run summary: %v", summaryErr)
			fmt.Fprintln(os.Stderr, msg)
			replaceExit("failed", msg, "")
			setLastFailExit(msg)
		}
		code = exitFail
	}
	// The dashboard cleared itself on the way out, so a terminal-only run
	// leaves nothing behind: point at the journal before exiting. A rerun
	// already said it is starting the same command again.
	if opts.tui && !rerun.Load() {
		fmt.Fprintf(stdout, "Run %s saved. Replay it with: gauntlet show %s\n", runID, runID)
	}

	// Without a dashboard, nothing cancels the context on the way out but a
	// signal, so the two are the same question.
	if dash == nil {
		interrupted = ctx.Err() != nil
	}
	code = exitCode(interrupted, runs)
	if reloadFailed {
		code = exitFail
	}
	if logRec != nil {
		if err := logRec.firstErr(); err != nil && lastFailExit() == "" {
			msg := fmt.Sprintf("cannot write the run log %s: %v", opts.logFile, err)
			fmt.Fprintln(os.Stderr, msg)
			replaceExit("failed", msg, "")
			setLastFailExit(msg)
			code = exitFail
		}
	}
	if err := console.firstErr(); err != nil && lastFailExit() == "" {
		// The reporter and the summary above wrote unchecked, so this is
		// the first signal that stdout died: name it once and fail on it
		// rather than exiting on the reviews as though the report landed.
		msg := fmt.Sprintf("cannot write the run report: %v", err)
		fmt.Fprintln(os.Stderr, msg)
		replaceExit("failed", msg, "")
		setLastFailExit(msg)
		code = exitFail
	}
	writeSummary(jrnl, origin, runClock(), wall, dirs, agents, runs, code, opts.keepRuns)
	// The run ended on its own and its index row is written: nothing is left
	// to resume. A reload never gets here, so its checkpoint stays as the
	// fallback until the successor writes its own.
	if err := dropCheckpoint(runID); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
	}
	// The summary and the checkpoint are settled, so a successor is a new run
	// and `gauntlet resume` does not offer this one. Locks go before the exec:
	// the successor takes them, and an exec that fails still leaves.
	if rerun.Load() {
		releaseAll(runs)
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Rerun failed: %v\n", err)
			return code
		}
		if err := reexec(exe, "", argv); err != nil {
			fmt.Fprintf(os.Stderr, "Rerun failed: %v\n", err)
			return code
		}
	}
	return code
}

// writeCheckpoints rewrites the run's crash checkpoint each time a runner
// reports progress, until progress closes. A checkpoint that cannot be
// written costs only the ability to resume after a crash, so the run goes on
// and says so once.
//
// now is the run's clock, the one the dashboard and the reporter read, so
// the stamp and the elapsed the checkpoint records are the same figures the
// summary will carry. Reading the wall clock here instead left a second clock
// inside the run: two runs of one seed under one frozen run clock wrote
// checkpoints whose `updated` and whose handoff elapsed differed, so
// `gauntlet resume` after a replay was not the state the replay described.
func writeCheckpoints(progress <-chan struct{}, journalDrained chan struct{}, journalDone <-chan struct{}, jrnl *journal.Journal, runs []*dirRun, runID string, origin, startedAt time.Time,
	seed uint64, reloads int, argv []string, bus *runner.Bus, now func() time.Time) {

	cwd, err := os.Getwd()
	pid := os.Getpid()
	warned := false
	warn := func(err error) {
		if !warned {
			warned = true
			bus.Publish(runner.Event{Kind: runner.EvLog,
				Text: fmt.Sprintf("Cannot write the crash checkpoint, so `gauntlet resume` cannot continue this run: %v", err)})
		}
	}
	for range progress {
		if err != nil {
			warn(err)
			continue
		}
		// Snapshot first, then wait for the journal consumer to drain
		// everything enqueued before the snapshot and flush it. Every
		// result the snapshot cites had its event published before the
		// snapshot read it (publishReviewEnd precedes recordTaken at the
		// call sites that matter, and publishPullRequest precedes the
		// stack record), so the FIFO drain covers them. Waiting before
		// the snapshot would race a review finishing in between.
		at := now()
		cp := checkpoint{
			Handoff: buildHandoff(runID, origin, max(at.Sub(startedAt), 0), seed, reloads, runs, true),
			Argv:    argv, Cwd: cwd, PID: pid, Version: version, Updated: at,
		}
		if journalDrained != nil {
			select {
			case <-journalDrained:
			case <-journalDone:
				// Consumer drained every queued event; the Flush
				// below records what it handed the journal.
			default:
				// No signal yet: wait for the consumer to catch
				// up, or for it to finish. Progress cannot close
				// while a runner still publishes, and the only
				// close path runs after the workers return, by
				// which point every cited event is queued and
				// the consumer signal follows.
				select {
				case <-journalDrained:
				case <-journalDone:
				}
			}
		}
		if jrnl != nil {
			jrnl.Flush()
		}
		// The stamp and the elapsed above share one reading: a stamp and
		// an elapsed either side of a tick would disagree about when this
		// progress happened.
		if serr := saveCheckpoint(cp); serr != nil {
			warn(serr)
		}
	}
}

// openLogFile opens the run's log for append, refusing anything but a regular
// file the process then owns. The Lstat repeats what flag parsing already
// checked, because the path was validated before the run did any work and the
// file can have changed since; O_NOFOLLOW would refuse the last symlink
// anyway, but with an errno rather than a sentence that names the file.
//
// 0600, like the journal: the file captures agent output, and reviews quote
// what they find in the target tree, credentials included. The 0600 in the
// open call applies only at creation, so a pre-existing file that a looser
// umask or an older run left group- or world-readable gets its permissions
// tightened here, before this run writes anything.
//
// A file this call creates has its directory entry synced before it returns,
// the entry journal Open records for a new journal: the deferred close syncs
// the bytes and then the directory, but a power cut mid-run never reaches
// that close, and without the entry recorded at create the synced tail lands
// in a file no name points at. An existing file's entry is already recorded,
// so only the create pays the sync. O_EXCL is what proves the create rather
// than a stat guessing at it, the same proof the journal and index appends
// use; the append open that follows an ErrExist is the pre-existing path
// above, re-checked under O_NOFOLLOW.
func openLogFile(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("cannot write log file %s: is a symlink", path)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("cannot write log file %s: not a regular file", path)
		}
	}
	f, created, err := openLogAppend(path)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
		if err := f.Chmod(0o600); err != nil {
			return nil, errors.Join(
				fmt.Errorf("cannot secure log file %s: %w", path, err),
				f.Close())
		}
	}
	if created {
		if err := syncLogDir(filepath.Dir(path)); err != nil {
			return nil, errors.Join(
				fmt.Errorf("cannot record log file %s: %w", path, err),
				f.Close())
		}
	}
	return f, nil
}

// openLogAppend opens path for appending, reporting whether this call created
// it. O_EXCL proves the create; an existing file falls through to the plain
// append open, whose O_NOFOLLOW still refuses a last-component symlink
// swapped in between the create attempt and the append open.
func openLogAppend(path string) (*os.File, bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err == nil {
		return f, true, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, false, fmt.Errorf("cannot write log file %s: %w", path, err)
	}
	f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("cannot write log file %s: %w", path, err)
	}
	return f, false, nil
}

// syncLogDir records a log file's creation in its directory. A variable so a
// test can observe the ask and refuse it, the way a journal's syncFile does:
// whether the kernel recorded the entry is not something a test can observe.
var syncLogDir = safefile.SyncDir

// missingAgentTool returns the binary a run needs and this machine does not
// have, or "" when every one of them is launchable. dsh is exempt when bunx
// can build it, because BuildCmd falls back to bunx and the pinned dsh spec.
func missingAgentTool(agents []agent.Spec, bin map[string]string) string {
	for _, spec := range agents {
		if bin[spec.Tool] != "" {
			continue
		}
		if spec.Tool == "dsh" && agent.Resolve("dsh") == "" && agent.Resolve("bunx") != "" {
			continue
		}
		if b := agent.Binary(spec.Tool); agent.Resolve(b) == "" {
			return b
		}
	}
	return ""
}

// setHasReview reports whether a directory's set has the review --show-prompt
// names, under the given name or its -review suffix: the same two lookups
// cmdShowPrompt makes before it prints.
func setHasReview(set prompt.Set, name string) bool {
	if _, ok := set.Get(name); ok {
		return true
	}
	_, ok := set.Get(name + "-review")
	return ok
}

// stdinIsTerminal reports whether stdin is a real terminal. A character
// device check is not enough: /dev/null is a character device, and treating
// it as interactive would park an unattended run on a prompt nobody answers.
func stdinIsTerminal() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// wasInterrupted reports whether the run was cut short instead of running to
// its own end. A cancelled context does not say on its own: the dashboard
// cancels the run context as it closes, so a run that finished would report an
// interrupt nobody asked for. Whether the runners had finished by the time the
// dashboard returned settles it: a q on a finished screen closes a run that
// completed, a q during a review stops one that did not, and a signal cancels
// the context either way.
func wasInterrupted(cancelled, dashboardClosing, ranToEnd bool) bool {
	if dashboardClosing {
		return cancelled || !ranToEnd
	}
	return cancelled
}

// exitCode maps the run's outcome onto the documented codes.
func exitCode(interrupted bool, runs []*dirRun) int {
	if interrupted {
		return exitInterrupted
	}
	for _, d := range runs {
		if d.stats == nil {
			continue
		}
		if d.stats.Counts().Failures() > 0 || d.stats.CommitFails() > 0 {
			return exitFail
		}
	}
	return exitOK
}

// inFlight is what tells two concurrent instances of the same review apart. A
// name is not an identity: a review scheduled twice means weight, and under
// --jobs the two instances run at once in two lanes, each with its own branch.
// Keyed by the name alone, the first one to end removed the other's entry and
// the note read "idle" while a review was still running.
type inFlight struct {
	loop   int
	review string
	branch string
}

// noteLocks keeps each directory's lock file describing what that run is doing
// now, so a second gauntlet turned away from the directory is told what holds
// it rather than only that something does.
func noteLocks(runs []*dirRun, runID string, events <-chan runner.Event) {
	locks := make(map[string]*runner.Lock, len(runs))
	running := make(map[string]map[inFlight]string, len(runs))
	// pid and runID are fixed for this process and run, so the note prefix
	// is built once instead of per directory and per review event.
	prefix := fmt.Sprintf("gauntlet %s (pid %d, run %s): ", version, os.Getpid(), runID)
	for _, d := range runs {
		locks[d.dir] = d.lock
		running[d.dir] = map[inFlight]string{}
		d.lock.Note(prefix + "starting")
	}
	write := func(dir string) {
		lock, ok := locks[dir]
		if !ok {
			return
		}
		what := "idle"
		if active := running[dir]; len(active) > 0 {
			parts := make([]string, 0, len(active))
			for review, agent := range active {
				parts = append(parts, review.review+" ("+agent+")")
			}
			fuzzy.Sort(parts) // map order would make the note flicker
			// Two lanes on one repeated review with the same agent would
			// otherwise print it twice, which reads as two reviews rather
			// than the one the reader is waiting for.
			parts = slices.Compact(parts)
			what = strings.Join(parts, ", ")
		}
		lock.Note(prefix + what)
	}
	for ev := range events {
		active, ours := running[ev.Dir]
		if !ours {
			continue // an event from a directory this process does not hold
		}
		key := inFlight{loop: ev.Loop, review: ev.Review, branch: ev.Branch}
		switch ev.Kind {
		case runner.EvReviewStart:
			active[key] = ev.Agent
		case runner.EvReviewEnd:
			delete(active, key)
		default:
			continue
		}
		write(ev.Dir)
	}
}

func releaseAll(runs []*dirRun) {
	for _, d := range runs {
		d.lock.Release()
	}
}

// journaledEvent is an event as it is written to disk. The journal outlives
// the run and is the file a backup, a sync, or a pasted "gauntlet runs
// --json" carries away, so the operator's home directory is shortened and
// email addresses are redacted in the free-text field: git errors and path
// errors reach Event.Text with the absolute path of the reviewed tree and
// the operator's address in them, and both name the account. The live
// terminal still shows the full text; the --log file is a tee of that same
// stream, so it shows the reporter-sanitized text rather than the journal's
// shortened copy.
func journaledEvent(ev runner.Event) runner.Event {
	if ev.Control != nil {
		change := *ev.Control
		change.Target = redactControlText(change.Target)
		change.Value = redactControlText(change.Value)
		ev.Control = &change
	}
	if ev.Text != "" {
		ev.Text = redactJournalText(runx.RedactSecrets(ev.Text)) // secrets first: the email pass would eat a URL's host as a false address's domain
	}
	if ev.Agent != "" {
		// The scalar Agent is the same tool:model@effort label Agents
		// carries, so it takes the same pass: a gateway-pinned model id
		// can carry an address RedactHome alone would leave standing.
		ev.Agent = redactJournalText(runx.RedactSecrets(ev.Agent))
	}
	if ev.Review != "" {
		// The review stem is a file name from the reviewed tree
		// (alice@myhost-review.md): discovery keeps any printable stem,
		// and the journal is the copy that leaves the machine — telemetry
		// already shortens it at export (reviewName), so the on-disk
		// copy takes the same pass or leaks what the export redacts.
		ev.Review = redactJournalText(runx.RedactSecrets(ev.Review))
	}
	// Agents is the run list (tool:model@effort), URL the PR link, and
	// Branch/Base the stack names: a model id or a branch cut from a
	// commit subject can carry a home path or an address the scalar
	// fields above never saw, and the journal is the copy that leaves
	// the machine. Dir stays resolved: the run matches its own locks
	// and index rows against it.
	for i := range ev.Agents {
		ev.Agents[i] = redactJournalText(runx.RedactSecrets(ev.Agents[i]))
	}
	if ev.URL != "" {
		ev.URL = redactJournalText(runx.RedactSecrets(ev.URL))
	}
	if ev.Branch != "" {
		ev.Branch = redactJournalText(runx.RedactSecrets(ev.Branch))
	}
	if ev.Base != "" {
		ev.Base = redactJournalText(runx.RedactSecrets(ev.Base))
	}
	return ev
}

func redactControlText(target string) string {
	// Display last would join a credential name or address it strips a
	// control byte out of ("tok<US>en=...", "0@<DC2>0") only after the
	// passes ran, persisting it whole; scrub the joined text again.
	return redactJournalText(runx.RedactSecrets(normalize.Display(redactJournalText(runx.RedactSecrets(target)))))
}

// journaledArgs is the command line as the index keeps it, for the same
// reason: an argument naming a directory, a log file, or an agent binary
// carries the account name, and the index row is what "gauntlet runs --json"
// hands out.
//
// A credential goes through the same pass. A command line is not only paths:
// an operator who defines a wrapper agent, or pins a gateway endpoint, hands
// the key on the command line because that is where the agent CLIs read it
// (`--agent-cmd 'x=y --key sk-…'`, `--agent-cmd 'x=y --api-key $…'`). That
// argument is written to index.jsonl and printed by "gauntlet runs" — and
// echoed by "gauntlet resume" and listCheckpoints, which pass it through
// this function for display — all of which outlive the run and are read by
// people who are not the operator. The resume checkpoint itself stores the
// argv verbatim, because resume execs it. runx.RedactSecrets is the same
// redaction every child process's output already goes through, for the same
// reason: a key printed
// by a tool reaches the journal, and this one is printed by the operator's
// own shell. redactJournalText runs too, since a userinfo-bearing argument
// carries both an account and a password.
func journaledArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		// Secrets and URL userinfo first: RedactSecrets strips URL userinfo
		// whole, leaving the host, before RedactEmails can read a
		// password-at-host pair as an address and leave scheme, account,
		// and a placeholder where the credential stood, with the URL no
		// longer a URL. redactJournalText reapplies RedactUserinfo, then
		// shortens home and redacts emails, so an address a secret value
		// carried is redacted once the secret itself is gone -- the shape
		// the test pins (scheme, host, path).
		out[i] = redactJournalText(runx.RedactSecrets(a))
	}
	return out
}

// redactJournalText applies the identity redactions shared by journaled text
// and exported notes. URL userinfo goes first: otherwise the email pass can
// consume a password-and-host suffix as an address, leaving the account and
// a placeholder where the credential stood.
func redactJournalText(s string) string {
	return normalize.RedactEmails(runx.RedactUserinfo(normalize.RedactHome(s)))
}

// writeSummary closes the journal with this run's index entry. end is the
// run's last clock reading, so the entry's span and its elapsed come from one
// clock rather than a wall-clock read beside them.
func writeSummary(j *journal.Journal, start, end time.Time, elapsed time.Duration, dirs []string,
	agents []agent.Spec, runs []*dirRun, code, keepRuns int) {

	summaryAgents := agent.Labels(agents)
	for i := range summaryAgents {
		summaryAgents[i] = redactJournalText(runx.RedactSecrets(summaryAgents[i]))
	}
	s := journal.Summary{
		Version: version, Dirs: dirs, Agents: summaryAgents,
		Args: journaledArgs(os.Args[1:]), Start: start, End: end, ExitCode: &code,
	}
	if elapsed > 0 {
		s.Elapsed = elapsed.Seconds()
	}
	for _, d := range runs {
		if d.stats == nil {
			continue
		}
		c := d.stats.Counts()
		// Saturating adds, as Counts.Add and Stats.Seed already hold: the
		// per-directory tallies fold a handoff's seeded figures, so a plain
		// sum across directories could wrap a saturated bucket negative in
		// the persisted row and report fewer failures than either held.
		addSummarySaturating(&s.Loops, d.loops)
		addSummarySaturating(&s.Reviews, c.Total())
		addSummarySaturating(&s.OK, c.OK)
		addSummarySaturating(&s.Failed, c.Fail)
		addSummarySaturating(&s.Timeouts, c.Timeout)
		addSummarySaturating(&s.Skipped, c.Skipped)
		addSummarySaturating(&s.Conflicts, c.Conflict)
		addSummarySaturating(&s.Interrupted, c.Interrupted)
		addSummarySaturating(&s.Other, c.Other)
		ins, del, tokens, _, _, haveLines := d.stats.Totals()
		addSummarySaturating(&s.Ins, ins)
		addSummarySaturating(&s.Del, del)
		s.LinesMeasured = s.LinesMeasured || haveLines
		addSummarySaturating(&s.Tokens, tokens)
		addSummarySaturating(&s.Thinking, d.stats.Thinking())
	}
	if err := j.Close(s); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: run journal incomplete: %v\n", err)
	}
	// The run's own row is the newest one, so pruning here never touches the
	// run that just finished, and a failure only means the state tree keeps
	// growing: it is not this run's problem to report as its own.
	//
	// Evicted runs are the one loss a prune makes permanent. Every other run
	// it touched was renamed into the quarantine and `gauntlet runs --restore`
	// can bring it back; the ones the bound pushed out of that quarantine were
	// unlinked, which happens when --keep-runs is lowered. Silence there would
	// make history the operator could have restored five minutes ago simply
	// stop existing, so the count is what the run says it destroyed.
	res, err := journal.Prune(keepRuns)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: cannot prune old run journals: %v\n", err)
	}
	if res.Evicted > 0 {
		fmt.Fprintf(os.Stderr, "Warning: the --keep-runs %d bound unlinked %s from the quarantine, and nothing else holds them\n",
			keepRuns, humanize.Plural(res.Evicted, "run", "runs"))
	}
}

// addSummarySaturating folds add into *total with runner's saturating
// pair: writeSummary sums tallies a handoff seeded, and a wrapped-negative
// bucket in the persisted row would read as fewer failures than the run had.
func addSummarySaturating(total *int, add int) { runner.AddSaturating(total, add) }

// needPlanning returns the directories whose reviews still have to be chosen,
// after giving every resumed directory back the schedule it was already
// running. A hot reload is a handover: choosing again would re-ask an agent
// (and the user) with --suggest, or reopen the launcher for a run it composed.
func needPlanning(runs []*dirRun, prior handoff, resumed bool) []*dirRun {
	out := runs[:0:0]
	for _, d := range runs {
		if carried := prior.Dir(d.dir); resumed && len(carried.Reviews) > 0 {
			d.reviews = carried.Reviews
			continue
		}
		out = append(out, d)
	}
	return out
}

// commitFirst offers the one thing that turns a refused --jobs run into a
// running one: the uncommitted work is the obstacle, and gauntlet already has
// an agent that writes commit messages. It reports whether the tree is clean
// afterwards, so the caller can simply try again.
//
// It asks first, because committing someone's working tree is not a step to
// take on a guess. --yes and --yolo are that consent, and a run with no
// terminal keeps the plain error rather than committing unattended.
func commitFirst(ctx context.Context, dir string, agents []agent.Spec,
	opts *options, out io.Writer, pal report.Palette, now func() time.Time,
	after runner.TimerFn, runTokens ...*runner.Tokens) (committed, refused bool) {

	// The run's own agent, never --suggest-agent: that one was asked which
	// reviews apply, which says nothing about who should write commits, and a
	// run with `--agents opencode --suggest-agent claude` means opencode.
	spec := agents[0]
	fmt.Fprintf(out, "\n%s has uncommitted changes, and --jobs %d needs a clean tree.\n",
		dir, opts.jobs)
	if !confirmCommit(out, opts, spec) {
		return false, true
	}
	fmt.Fprintf(out, "Running the commit step with %s...\n", spec.Label())
	var tally *runner.Tokens
	if len(runTokens) > 0 {
		tally = runTokens[0]
	}
	err := runner.CommitNow(ctx, runner.CommitOpts{
		NoSandbox: opts.noSandbox, SandboxWrite: opts.sandboxWrite,
		Dir: dir, Agent: spec, Bin: opts.bin, Push: opts.push, Yolo: opts.yolo,
		Timeout: opts.timeout, TokenBudget: opts.tokenBudget, RunTokens: tally, Stream: opts.stream,
		Out: func(line string) { fmt.Fprintln(out, pal.Dim("  "+line)) },
		Now: now, After: after,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return false, false
	}
	fmt.Fprintln(out, "Committed. Continuing.")
	return true, false
}

// assumeFlag names the flag that already answered a prompt on the run's
// behalf, for the message that says so. --yes outranks --yolo, which is the
// order the two are checked in everywhere else.
func assumeFlag(opts *options) string {
	switch {
	case opts.yes:
		return "--yes"
	case opts.yolo:
		return "--yolo"
	}
	return ""
}

// confirmCommit asks whether to hand the tree to an agent. Unattended runs
// keep the error: this writes a commit, which is not something to do to a
// tree nobody is watching unless the flags already said to. term.IsTerminal,
// like confirm's: /dev/null is a character device, and prompting there would
// only read EOF.
func confirmCommit(out io.Writer, opts *options, spec agent.Spec) bool {
	if flag := assumeFlag(opts); flag != "" {
		fmt.Fprintf(out, "Committing with %s first (%s).\n", spec.Label(), flag)
		return true
	}
	if !stdinIsTerminal() {
		return false
	}
	fmt.Fprintf(out, "Commit them with %s first? [y/N] ", spec.Label())
	yes, ok := answeredYes(stdin, false)
	if !ok {
		fmt.Fprintln(out)
	}
	return yes
}

// allReviews is the union of every directory's schedule, for the dashboard's
// review grid.
func allReviews(runs []*dirRun) []string {
	var all []string
	for _, d := range runs {
		all = append(all, d.reviews...)
	}
	return uniq(all)
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
