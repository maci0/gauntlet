// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// speedFlag is one flag a `go test` command can carry, in the spellings the
// go command accepts: a single dash or two, an optional "test." prefix
// (every test flag also answers to its -test. form), and either "=value" or
// a following argument. Matching on the flag name, not on a substring, is
// what keeps -benchmem from reading as -bench and -test.bench from slipping
// past as neither.
//
// The bool flags judged here are -race, -cover, -asan, -msan, and -short.
// Two spellings carry more than their name. -covermode and -coverpkg set
// -cover (go help testflag), so each implies the instrumentation its bare
// name omits; speedFlags folds both to "cover" rather than judge them
// clean. And a bool flag's space form does not consume the next word
// (-race false still enables -race), so a value never hides the following
// flag; only -flag=value can carry false, and refuses reads that value.
type speedFlag struct {
	name  string // canonical name without dashes: "bench", "race", ...
	value string // attached =value, "" for the space/bare form
	hasEq bool
}

// speedFlags returns the flags in one logical command, blanks standing in
// for quotes, so a quoted '-race' still reads as the flag it is. A flag's
// value rides with it only when written -flag=value: the space form's
// argument is the next token, which the callers that care (benchtime) read
// themselves.
func speedFlags(logical string) []speedFlag {
	fields := strings.FieldsFunc(logical, func(r rune) bool {
		switch r {
		case ' ', '\t', '\'', '"', '`':
			return true
		}
		return false
	})
	var flags []speedFlag
	for _, f := range fields {
		f = speedToken(f)
		name, ok := strings.CutPrefix(f, "-")
		if !ok {
			continue
		}
		name, _ = strings.CutPrefix(name, "-")
		namePart, value, hasEq := strings.Cut(name, "=")
		name = namePart
		if name == "" {
			continue
		}
		canonical := strings.TrimPrefix(name, "test.")
		switch canonical {
		case "covermode", "coverpkg": // each sets -cover (go help testflag)
			canonical = "cover"
		}
		flags = append(flags, speedFlag{canonical, value, hasEq})
	}
	return flags
}

func hasSpeedFlag(flags []speedFlag, name string) bool {
	for _, f := range flags {
		if f.name == name {
			return true
		}
	}
	return false
}

// speedToken cuts trailing shell punctuation from a flag word, keeping
// the word the shell hands go.
//
// Flags are words: the shell ends one at any operator, so a spelling
// glued to an operator is still that flag beside the next command. The
// whitespace-only split read "-race&&..." as a name no flag answers to
// and passed a detector build timed as shipped. Cutting at the first
// operator or quote is what the shell does; '=' stays off the list
// because it carries the value.
func speedToken(word string) string {
	word = strings.TrimLeft(word, "(;")
	if cut := strings.IndexFunc(word, func(r rune) bool {
		switch r {
		case ';', '&', '|', '(', ')', '<', '>', '\'', '"', '`':
			return true
		}
		return false
	}); cut >= 0 {
		return word[:cut]
	}
	return word
}

// speedFlagEnabled reports whether one occurrence enables its flag.
// Only a bool flag can be written off: -race=false (or 0) disables it,
// a bare or -flag=true enables it, and the space form (-race false)
// does not bind a value, so it enables. A non-bool flag's =value is its
// argument, never a switch: -cpuprofile=false names the profile file
// "false" and -bench=0 selects no benchmark, so judging those values
// off passed a profile taken under -race and a figure over zero units
// as a clean shipped run. Any =value on a non-bool flag enables it.
func speedFlagEnabled(f speedFlag) bool {
	if !f.hasEq {
		return true
	}
	switch f.name {
	case "race", "cover", "asan", "msan", "short":
	default:
		return true
	}
	switch strings.ToLower(strings.Trim(f.value, `"'`+"`")) {
	case "false", "0":
		return false
	}
	return true
}

func hasEnabledSpeedFlag(flags []speedFlag, name string) bool {
	for _, f := range flags {
		if f.name == name && speedFlagEnabled(f) {
			return true
		}
	}
	return false
}

// instrumentedSpeedFlags reports whether the list carries an enabled
// instrumentation flag (-race, -cover, -coverprofile) or a build flag
// that is not the shipped mode (-gcflags, -ldflags, -toolexec, -asan,
// -msan). -covermode and -coverpkg already fold to cover in speedFlags.
// -asmflags (assembler arguments: optimization-relevant code generation),
// -pgo (profile-guided optimization, including =off against the shipped
// auto/default.pgo), -overlay (source files replaced at build time, so the
// timed program is not the tree), and -buildmode (pie/c-shared/... against
// the shipped default) change the timed build the same way -gcflags does:
// none instruments, but each moves the figure off the shipped binary while
// reading as its speed. A value of "off" on a non-bool flag such as -pgo is
// its argument, never a switch (speedFlagEnabled), so =off refuses here too:
// the shipped build runs PGO auto, and turning it off times the unoptimized
// fallback as if it were the shipped program. -gccgoflags stays absent:
// with -compiler refused unless =gc (hasNonShippedCompilerFlag below),
// it only reaches gccgo invocations a refused figure never takes, so it
// changes no shipped figure beside the shipped compiler.
// hasNonShippedCompilerFlag reports whether the list carries a
// -compiler that is not the shipped =gc: =gccgo compiles with the other
// Go compiler, whose code generation and optimization differ from the
// shipped gc build while the version line read alike. The space form
// (-compiler gccgo) carries no attached value this read can see, so it
// refuses like the value it would bind; only the exact =gc spellings
// pass, in one or two dashes and with the test. prefix.
func hasNonShippedCompilerFlag(flags []speedFlag) bool {
	for _, f := range flags {
		if f.name != "compiler" {
			continue
		}
		if !f.hasEq || strings.Trim(f.value, "\"'`") != "gc" {
			return true
		}
	}
	return false
}

func instrumentedSpeedFlags(flags []speedFlag) bool {
	return hasEnabledSpeedFlag(flags, "race") || hasEnabledSpeedFlag(flags, "cover") ||
		hasEnabledSpeedFlag(flags, "coverprofile") || hasEnabledSpeedFlag(flags, "gcflags") ||
		hasEnabledSpeedFlag(flags, "ldflags") || hasEnabledSpeedFlag(flags, "toolexec") ||
		hasEnabledSpeedFlag(flags, "asan") || hasEnabledSpeedFlag(flags, "msan") ||
		hasEnabledSpeedFlag(flags, "asmflags") || hasEnabledSpeedFlag(flags, "pgo") ||
		hasEnabledSpeedFlag(flags, "overlay") || hasEnabledSpeedFlag(flags, "buildmode") ||
		hasNonShippedCompilerFlag(flags)
}

// figureChangingSpeedFlags reports whether the list carries an enabled
// flag that changes which program, runner, workload, or parallelism a
// speed figure measures, without instrumenting it: -tags (a different
// program: the sqlite/notoktop tag sets drop a driver or transcript
// reading), -exec (a wrapper runs the test binary), -short (a benchmark
// reading testing.Short() times shortened work), -cpu (a GOMAXPROCS list
// changes the parallelism the figure's -N suffix and any RunParallel
// scaling are taken at), and -fuzz (a fuzz run, not the shipped bench
// workload). -count is absent on purpose: repeats only add samples of
// the same unit, so a -count=N figure still measures the shipped work.
// These stand beside instrumentedSpeedFlags rather than inside it
// because the Makefile's own guard loop refuses only the pairing of a
// figure with instrumentation on the test targets; this predicate is
// the shipped-figure rule the text scans and refuses apply where a
// figure is read as the shipped program's speed.
func figureChangingSpeedFlags(flags []speedFlag) bool {
	for _, name := range []string{"tags", "exec", "short", "cpu", "fuzz"} {
		if hasEnabledSpeedFlag(flags, name) {
			return true
		}
	}
	return false
}

// speedLineBuildEnvInstrumented reports whether one logical line
// prefixes the command with an environment assignment that changes
// the timed build: CGO_ENABLED other than 0 (cgo on where the shipped
// bench pins it off; every value but "0" resolves to cgo enabled,
// empty included), a non-empty GOEXPERIMENT (an experiment the shipped
// build does not carry; recorded in the binary, so a figure beside its
// version would name it), GOFIPS140 other than off (the Makefile
// closes it off; a non-off selection is recorded and named beside the
// version, but the shipped off build records no line), a non-empty
// GODEBUG, GOMAXPROCS, GOGC, GOMEMLIMIT, GOTRACEBACK or GORACE
// (runtime settings the test binary reads, so the figure times a
// workload the shipped binary never runs; the Makefile pins each
// empty, as in makefile_test.go's bench scan), GOENV other than off
// (a go env file the shipped bench's
// GOENV=off pin closes; any other value, empty included, reopens
// GOAMD64/GOEXPERIMENT/CGO_ENABLED defaults from that file), or
// GOFLAGS carrying an instrumentation, figure-changing, or
// build flag, or a pinned -benchtime. GOFLAGS arrives through the
// environment, where speedFlags (dash-led words only) never sees it,
// the same door makefile_test.go's bench scan covers; a script or
// workflow line is judged here because no Makefile pin
// (override GOFLAGS := -mod=readonly) covers it. An empty
// GOEXPERIMENT=, an empty GODEBUG=/GOMAXPROCS=/GOGC=/GOMEMLIMIT=/
// GOTRACEBACK=/GORACE=, CGO_ENABLED=0, and GOENV=off stay accepted,
// as there.
//
// The value is read off the raw line, not a quote-split field: the
// shell binds CGO_ENABLED="1" to 1, so a FieldsFunc split on the
// quote read the value as `"1"` and passed a detector build timed
// as shipped. GOFLAGS' value is likewise read to the end of its
// word (or the closing quote), so a quoted "-benchtime 1x" reaches
// the pin check whole instead of arriving as two fragments.
func speedLineBuildEnvInstrumented(line string) bool {
	for _, kv := range []struct{ key, bad string }{
		{"CGO_ENABLED", "!=0"}, // any value but "0" enables cgo, empty included
		{"GOEXPERIMENT", ""},   // any non-empty value is bad; "" is the accept
		{"GOFIPS140", "!=off"},
		{"GODEBUG", ""},     // any non-empty value retimes the workload
		{"GOMAXPROCS", ""},  // any non-empty value pins the pool
		{"GOGC", ""},        // any non-empty value paces the collector the figure runs under
		{"GOMEMLIMIT", ""},  // any non-empty value paces the collector the figure runs under
		{"GOTRACEBACK", ""}, // any non-empty value changes the test binary's runtime reporting
		{"GORACE", ""},      // any non-empty value sets the race detector's reporting
		{"GOENV", "!=off"},  // any value but "off" reopens the env file
	} {
		rest := line
		for {
			_, after, ok := strings.Cut(rest, kv.key)
			if !ok {
				break
			}
			rest = after
			after = strings.TrimLeft(after, " \t\"'`")
			// The shell form (GOEXPERIMENT=simd prefix) and the make
			// forms (:=, ::=, ?=, +=, !=, target-specific
			// "bench: GOEXPERIMENT := simd") name the same level:
			// a target-specific make value beats the Makefile's
			// override-exported empty pin, so "bench: GOEXPERIMENT
			// := simd" times the simd experiment as shipped while a
			// scan keyed on "GOEXPERIMENT=" alone reads it clean.
			// A key followed by neither operator is a use, not an
			// assignment ($(GOEXPERIMENT), prose, a longer name's
			// tail after its operator was already judged).
			switch {
			case strings.HasPrefix(after, "::="):
				after = after[3:]
			case strings.HasPrefix(after, ":="), strings.HasPrefix(after, "!="),
				strings.HasPrefix(after, "?="), strings.HasPrefix(after, "+="):
				after = after[2:]
			case strings.HasPrefix(after, "="):
				after = after[1:]
			default:
				continue
			}
			v := strings.TrimLeft(after, " \t\"'`")
			if end := strings.IndexFunc(v, func(r rune) bool {
				switch r {
				case ' ', '\t', ';', '&', '|', ',', '(', ')', '\'', '"', '`', '#':
					return true
				}
				return false
			}); end >= 0 {
				v = v[:end]
			}
			v = strings.Trim(v, "\"'`")
			// A make expansion names no literal here, and judging
			// "$(" bad would refuse the Makefile's own
			// "override GOEXPERIMENT :=" lines only where
			// they expand another variable: "GOEXPERIMENT :=
			// $(EXP)" with EXP:=simd times simd, but the probe
			// reads the effective value for the global pin and a
			// target-specific expansion is the ISA scan's door
			// for GOAMD64; for GOEXPERIMENT the value "$(...)"
			// never equals a bad literal, so it defers alike.
			if strings.HasPrefix(v, "$") && v != "$" {
				continue
			}
			if v == "$" {
				// "CGO_ENABLED= $(GO) test": the value is empty
				// and the next word is the command, not an
				// expansion of the value. Empty enables cgo, so
				// judge it instead of deferring to the $ check.
				v = ""
			}
			bad := v != kv.bad
			if kv.bad == "!=0" {
				bad = v != "0"
			}
			if kv.bad == "!=off" {
				// GOFIPS140= (empty) is off; GOENV= (empty)
				// reopens the default env file, so only
				// GOFIPS140 defers on empty.
				if kv.key == "GOENV" {
					bad = v != "off"
				} else {
					bad = v != "" && v != "off"
				}
			}
			if bad {
				return true
			}
		}
	}
	for rest := line; ; {
		_, after, ok := strings.Cut(rest, "GOFLAGS=")
		if !ok {
			break
		}
		rest = after
		quoted := strings.HasPrefix(after, "\"") || strings.HasPrefix(after, "'")
		value := strings.TrimLeft(after, "\"'`")
		if quoted {
			if end := strings.IndexAny(value, "\"'"); end >= 0 {
				value = value[:end]
			}
		} else {
			for i := range len(value) {
				if value[i] == ' ' || value[i] == '\t' {
					value = value[:i]
					break
				}
			}
		}
		value = strings.Trim(value, "\"'`")
		flags := speedFlags("-x " + value)
		if instrumentedSpeedFlags(flags) || figureChangingSpeedFlags(flags) || benchtimePinned(value) {
			return true
		}
	}
	return false
}

// hasSpeedFigure reports whether the list carries an enabled speed
// figure flag: a benchmark or a profile a gate could read as the
// program's speed. -trace, -blockprofile, and -mutexprofile time the
// same instrumented code -bench does, so they stand beside it rather
// than beside the instrumentation they must not pair with.
func hasSpeedFigure(flags []speedFlag) bool {
	for _, name := range []string{"bench", "cpuprofile", "memprofile", "trace", "blockprofile", "mutexprofile"} {
		if hasEnabledSpeedFlag(flags, name) {
			return true
		}
	}
	return false
}

// logicalLines joins a Makefile's backslash-continued physical lines into
// the logical commands make actually runs. A recipe is one command however
// many physical lines it wraps over, so a speed flag on the first line and
// -race on the next are one command timed under the detector: scanning
// physical lines judges each half as a command that never ran.
func logicalLines(text string) []string {
	var out []string
	var cur strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		cont := strings.HasSuffix(line, "\\")
		if cont {
			line = strings.TrimSuffix(line, "\\")
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(line)
		if !cont {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// A speed figure (a benchmark, a timing, a profile) is only the program's
// speed in the mode a release ships. The race detector and coverage
// instrumentation change both the code compiled and the time it takes, so
// a figure taken under either cannot stand beside a release number. The
// guard below fails any `go test` command in the Makefile that carries
// a speed figure (-bench, a profile, or a trace) together with -race or
// -cover (or a coverprofile, which is coverage), naming the command, and the dry runs
// below fail the same pairing when it arrives through TESTFLAGS, which no
// Makefile line spells out: `make test TESTFLAGS='-race -bench=.'` once
// expanded to a benchmark timed under the detector while this text scan
// read clean, because the -race sat in a variable, not on the line. Naming
// the sanctioned targets is the Makefile's bench comment, not this test's
// job: this test enforces the instrumentation rule and the bench target's
// plain shape.
func TestMakefileSpeedFiguresRunInShippedMode(t *testing.T) {
	text := makefileText(t)
	// $(TESTFLAGS) carries the instrumentation a recipe never spells out:
	// its default is TESTFLAGS ?= -race -shuffle=on, so a bench recipe that
	// expands it times under the detector while its text names neither. The
	// variable's own assignment is the one place the expansion is read from,
	// so a -race added there is judged with every recipe that expands it.
	testFlags := ""
	for line := range strings.SplitSeq(text, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "TESTFLAGS ?="); ok {
			testFlags = strings.TrimSpace(v)
		}
	}
	testFlagsList := speedFlags(testFlags)
	// Commands apart from the named list: Makefile recipes and comments
	// only, so the guard reads the same commands a reader does. Logical
	// (continued) lines, because make runs the joined command.
	for _, line := range logicalLines(text) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.Contains(line, "go test") && !strings.Contains(line, "$(GO) test") && !strings.Contains(line, "`go test") {
			continue
		}
		// The Makefile's own TESTFLAGS guard echoes the flag names it
		// refuses and expands $(GO) test on the same logical line; it is
		// the refusal, not a timed command, so the scan must not read it
		// as one (as the "echoed bench help" case below pins).
		if strings.Contains(line, "a speed figure (-bench") ||
			strings.Contains(line, "TESTFLAGS carries a flag") ||
			strings.Contains(line, "is not forwarded: make bench") {
			continue
		}
		flags := speedFlags(line)
		if !hasSpeedFigure(flags) {
			continue
		}
		// A bench line naming a non-shipped level times vector code at
		// another level than the one that ships, even with no
		// instrumentation flag beside it; the whole-Makefile allowlist
		// below covers pins, this covers the timed command itself.
		_, isaBad := nonShippedISALevel(line)
		instrumented := isaBad || instrumentedSpeedFlags(flags) || figureChangingSpeedFlags(flags) ||
			speedLineBuildEnvInstrumented(line)
		// A recipe that expands $(TESTFLAGS) runs with whatever the
		// variable holds today, race included, even though the recipe's
		// own text never spells it.
		if strings.Contains(line, "$(TESTFLAGS)") || strings.Contains(line, "${TESTFLAGS}") {
			instrumented = instrumented || instrumentedSpeedFlags(testFlagsList) ||
				figureChangingSpeedFlags(testFlagsList)
			// A pinned benchtime in the variable is the same uncalibrated
			// figure on this line as one spelled here: judge the pin the
			// way the bench expansion below is judged.
			for _, f := range testFlagsList {
				if f.name == "benchtime" && benchtimePinned("-benchtime="+f.value) {
					instrumented = true
				}
			}
		}
		if benchtimePinned(line) {
			instrumented = true
		}
		if instrumented {
			t.Errorf("speed figure taken under instrumentation in the Makefile; benchmarks run in the shipped mode (make bench), instrumented gates claim no speed:\n%s", line)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	// The same rule outside the Makefile: a script or workflow that
	// takes a speed figure (a benchmark, a profile, a trace) under
	// -race or coverage times instrumented work as if it were the
	// program's speed, and a figure a gate or record reads then carries
	// the detector's cost under the program's name. Scripts and
	// workflows are the only other places a go test command can live;
	// scripts/shots.sh renders through make test-fast (pinned in
	// TestShotsPreflightTheFontsItNames), so its render line is a named
	// unoptimized use: it writes pictures, not figures, and the race
	// detector can only change its timing, never its output.
	root := moduleRoot(t)
	for _, f := range []string{
		"scripts/shots.sh",
		".github/workflows/ci.yml",
		".github/workflows/release.yml",
		".github/workflows/vulnscan.yml",
	} {
		body := readRepoFile(t, filepath.Join(root, f))
		for _, line := range logicalLines(body) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if !strings.Contains(line, "go test") && !strings.Contains(line, "$(GO) test") && !strings.Contains(line, "`go test") {
				continue
			}
			if strings.Contains(line, "test-fast PKG=./internal/ui RUN=TestWriteShots") {
				continue // renders pictures, takes no figure; see above
			}
			flags := speedFlags(line)
			_, isaBad := nonShippedISALevel(line)
			if hasSpeedFigure(flags) && (isaBad || instrumentedSpeedFlags(flags) || figureChangingSpeedFlags(flags) ||
				speedLineBuildEnvInstrumented(line)) {
				t.Errorf("%s: speed figure taken under instrumentation outside make bench:\n%s", f, line)
			}
			if hasSpeedFigure(flags) && benchtimePinned(line) {
				t.Errorf("%s: fixed benchtime outside make bench takes an uncalibrated figure:\n%s", f, line)
			}
		}
	}
	dryRun := func(target string, args ...string) string {
		t.Helper()
		argv := append([]string{"--no-print-directory", "--dry-run", target}, args...)
		cmd := exec.CommandContext(ctx, "make", argv...)
		cmd.Dir = root
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make --dry-run %s: %v\n%s", target, err, out)
		}
		return string(out)
	}

	// bench is the shipped-mode runner: no detector, no coverage, the
	// Makefile's tags, and the named package only.
	bench := dryRun("bench", "PKG=./internal/journal")
	benchFlags := speedFlags(bench)
	if !hasSpeedFlag(benchFlags, "bench") {
		t.Fatalf("make bench takes no benchmark:\n%s", bench)
	}
	// figureChangingSpeedFlags is not judged on this expansion: it
	// always names the shipped -tags in GOTAGS, which is the shipped
	// program, not a figure-changing one. The Makefile text scan above
	// judges every -tags assignment the Makefile itself makes.
	if instrumentedSpeedFlags(benchFlags) || speedLineBuildEnvInstrumented(bench) {
		t.Fatalf("make bench instruments the code it times:\n%s", bench)
	}
	if !strings.Contains(bench, "-tags sqlite") {
		t.Fatalf("make bench dropped the build tags, so it times a configuration nothing ships:\n%s", bench)
	}
	if !strings.Contains(bench, "internal/journal") {
		t.Fatalf("make bench ignored PKG:\n%s", bench)
	}
	// Shipped mode is also a shipped instruction-set level. The Makefile
	// exports GOAMD64=v1 and GOARM64=v8.0 (closed against an ambient
	// `go env -w` by GOENV=off), so the bench above compiles at the
	// baseline releases ship. Pin the effective values here: a bench
	// whose recipe or environment carried GOAMD64=native would time
	// vector code the shipped binary never runs while reading as the
	// shipped figure, the same mismatch -race causes by changing the
	// target rather than the code. A command-line override
	// (`make bench GOAMD64=native`) still wins over the := pin by make
	// semantics; that spelling names its own level, so it is the
	// operator's measurement to label, not this target's default.
	for _, want := range []string{"override GOAMD64 := v1\nexport GOAMD64", "override GOARM64 := v8.0\nexport GOARM64"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Makefile missing %q: without the pin a speed figure is taken at whatever level the build machine defaults to:\n%s", want, text)
		}
	}
	// A stub on stdin, not --eval: make 3.81 (macOS) has no --eval.
	probe := exec.CommandContext(ctx, "make", "--no-print-directory", "-s", "-f", "-", "p")
	probe.Stdin = strings.NewReader("include Makefile\np:\n\t@printf 'GOAMD64=%s GOARM64=%s\\n' \"$(GOAMD64)\" \"$(GOARM64)\"\n")
	probe.Dir = root
	probe.Env = cleanMakeEnv()
	if got, err := probe.CombinedOutput(); err != nil || !strings.Contains(string(got), "GOAMD64=v1 GOARM64=v8.0") {
		t.Fatalf("make bench does not run at the shipped level (GOAMD64=v1 GOARM64=v8.0): %v\n%s", err, got)
	}
	// A denylist of the levels known today passes the next one: v4 (and
	// GOARM64=v9.0) exist and time vector code the shipped v1/v8.0 binary
	// never runs. Allowlist instead: every GOAMD64/GOARM64 assignment
	// the bench expansion names must be the shipped level, so a level
	// nobody listed yet fails here rather than slipping past as shipped.
	// A target-specific value (bench: GOAMD64 := v3) never appears in a
	// dry-run expansion, so the expansion reads clean over a bench that
	// compiles at v3; the text scan below is the same check for that
	// form, and the probe above covers the effective values. The scan
	// reads every assignment, not any one spelling of it: a pin at the
	// wrong level, a target-specific pin, or a second assignment on one
	// line (the shell's last wins) each name a level releases never
	// ship. The probe above stays the effective-values check.
	if level, bad := nonShippedISALevel(bench); bad {
		t.Fatalf("make bench names %s, a non-shipped instruction-set level, so its figure times a build nothing ships:\n%s", level, bench)
	}
	if level, bad := nonShippedISALevel(text); bad {
		t.Fatalf("Makefile names %s, a non-shipped instruction-set level, so a timed target can compile at a level the shipped pin never named:\n%s", level, isaBadLine(text, level))
	}
	// A one-iteration bench reports one noisy sample of process-start
	// overhead as ns/op: no warm-up, no calibration, nothing a slower
	// build can be told apart by. The testing package's calibrated count
	// is the unit; pinning -benchtime=1x would silently restore verdicts
	// that pass and fail build noise run to run. Both flag spellings are
	// refused (-benchtime=1x and -benchtime 1x), and so is any other
	// iteration count: a fixed count, however large, stops the testing
	// package calibrating to the machine the figure is taken on.
	if benchtimePinned(bench) {
		t.Fatalf("make bench forces a fixed iteration count, so its figures carry no calibrated verdict:\n%s", bench)
	}
	// A mistyped RUN pattern selects no benchmark and go test still passes;
	// bench must refuse it the way the test targets refuse a mistyped -run,
	// or a typo reads as a green benchmark run that timed nothing. The same
	// holds with RUN unset: a package holding no benchmark at all (or only
	// benchmarks this build tag drops) must not pass as a timed run.
	benchMiss := dryRun("bench", "PKG=./internal/journal", "RUN=NoSuchBenchmarkXyz123")
	if !strings.Contains(benchMiss, "no benchmark ran in") || !strings.Contains(benchMiss, "-list 'Benchmark.*'") {
		t.Fatalf("make bench must refuse a RUN pattern that selects nothing and name how to list candidates:\n%s", benchMiss)
	}
	benchEmpty := dryRun("bench", "PKG=./internal/humanize")
	if !strings.Contains(benchEmpty, "no benchmark ran in") || !strings.Contains(benchEmpty, "-list 'Benchmark.*'") {
		t.Fatalf("make bench must refuse a package with no benchmark to show, not pass with nothing timed:\n%s", benchEmpty)
	}
	// A run naming one root that timed nothing beside a sibling's result
	// must be refused: the at-least-one check above passed over a parent
	// whose sub-benchmark never registered whenever any other line ran,
	// reading a dropped case as a green timed run. The check compares the
	// `-list` roots for the same pattern against the roots in the log.
	// The listing pattern is anchored whole around the root part only:
	// the old `-list "^$pat$"` anchored a slash pattern (`^BenchmarkParse/
	// thinking$`, which `-list` never enumerates) and the default `.`
	// (`^.$`, one-character names), so the check listed nothing and
	// passed vacuously; and the awk that read it took `$(pat)` (make,
	// empty) instead of `$$pat` (the shell pattern), so a slash run
	// accepted any child of the root, including a kept `text` beside a
	// dropped `thinking`. Pin the shell-variable forms the expansion
	// must carry: the anchored root listing (`listpat`, with the bare
	// `^Benchmark.*$` default) and the awk pattern from `$$pat`. The
	// golden-listing half (`-list 'Benchmark.*'`) stays the hint the
	// refusal prints.
	for _, pat := range []string{"BenchmarkParse", "BenchmarkParse/thinking", "BenchmarkParse|BenchmarkDecoderParseString"} {
		got := dryRun("bench", "PKG=./internal/streamjson", "RUN="+pat)
		if !strings.Contains(got, "listpat") || !strings.Contains(got, `-list "$$listpat"`) && !strings.Contains(got, `-list "$listpat"`) {
			t.Fatalf("make bench must enumerate the roots RUN=%q names with the anchored listing, so a root with no result line is refused:\n%s", pat, got)
		}
		if strings.Contains(got, "-list \"^$pat$\"") {
			t.Fatalf("make bench must not anchor the whole RUN pattern for -list: a slash pattern or the default '.' lists nothing there and the missing check passes vacuously (RUN=%q):\n%s", pat, got)
		}
		if !strings.Contains(got, `awk -v pat="$pat"`) {
			t.Fatalf("make bench must pass the shell pattern to the missing awk as $$pat, not the empty make variable (RUN=%q):\n%s", pat, got)
		}
		if !strings.Contains(got, "produced no result line") || !strings.Contains(got, "listed") {
			t.Fatalf("make bench must refuse a matched root that produced no result line (RUN=%q):\n%s", pat, got)
		}
	}
	if got := dryRun("bench", "PKG=./internal/streamjson"); !strings.Contains(got, "listpat='^Benchmark.*$'") {
		t.Fatalf("make bench with no RUN must list every Benchmark root for the missing check, not the one-character names '^.$' names:\n%s", got)
	}
	// The listing and its comparison must fail closed: the listing once
	// ran under `|| true` with stderr dropped and the comparison awk
	// under `2>/dev/null`, so a listing that failed (a broken build
	// config, an unreadable scratch file) read as an empty root set and
	// the missing check passed over nothing beside a kept sibling's
	// figure — the vacuous-pass shape the anchored listing above exists
	// to close, by a second door. An unreadable listing or a failed
	// comparison now refuses by name instead of reading as no roots.
	benchExp := dryRun("bench", "PKG=./internal/streamjson", "RUN=BenchmarkParse")
	if strings.Contains(benchExp, `> "$listed" 2>/dev/null || true`) || strings.Contains(benchExp, `"$$listed" "$$log" 2>/dev/null`) {
		t.Fatalf("make bench swallows a failed benchmark listing or comparison, so the missing check passes vacuously over an unread listing:\n%s", benchExp)
	}
	if !strings.Contains(benchExp, "listing the benchmarks") || !strings.Contains(benchExp, "comparing the listed roots") {
		t.Fatalf("make bench must refuse by name when its listing or its comparison fails, not read either as no roots timed nothing:\n%s", benchExp)
	}

	// The instrumented gates keep their instrumentation; the guard above
	// forbids only speed figures under it.
	if got := dryRun("test-pkg", "PKG=./internal/humanize"); !hasSpeedFlag(speedFlags(got), "race") {
		t.Fatalf("make test-pkg lost -race, so the gate stopped checking for races:\n%s", got)
	}

	// The guard's own parsing is exercised here, because a guard that
	// misreads the spellings it forbids passes every recipe that uses one
	// of them: the continued recipe, the $(TESTFLAGS) expansion, and the
	// -test. flag forms are each a command the old per-line substring scan
	// judged clean. Each case is the planted slowdown this guard exists to
	// refuse; a case that stops refusing is a regression in the gate, not
	// in a benchmark.
	for _, tc := range []struct {
		name    string
		command string
		want    bool // instrumented speed command the guard must refuse
	}{
		{"plain bench, no instrumentation", "\t$(GO) test -bench=. -count=1 ./internal/journal", false},
		{"race on the same line", "$(GO) test -bench=. -race ./...", true},
		{"race on the continued line", "$(GO) test -bench=. \\\n -race ./...", true},
		{"coverprofile on the same line", "$(GO) test -bench=. -coverprofile=c.out ./...", true},
		{"cpuprofile under cover", "$(GO) test -cpuprofile=c.out -cover ./...", true},
		{"trace under race", "$(GO) test -trace=t.out --race ./...", true},
		{"blockprofile under cover", "$(GO) test -blockprofile=b.out -test.cover ./...", true},
		{"mutexprofile under race", "$(GO) test --mutexprofile=m.out -race ./...", true},
		{"test. spellings", "$(GO) test -test.bench=. -test.race=true ./...", true},
		{"double-dash spellings", "$(GO) test --bench=. --race ./...", true},
		{"covermode sets cover", "$(GO) test -bench=. -covermode=count ./...", true},
		{"coverpkg sets cover", "$(GO) test -bench=. -coverpkg=./pkg ./...", true},
		{"race explicitly off", "$(GO) test -bench=. -race=false ./...", false},
		{"cover explicitly off", "$(GO) test -bench=. -cover=false ./...", false},
		{"non-shipped tags beside bench", "$(GO) test -bench=. -tags=notoktop ./...", true},
		{"exec wrapper beside bench", "$(GO) test -bench=. -exec=taskset ./...", true},
		{"short beside bench", "$(GO) test -bench=. -short ./...", true},
		{"short explicitly off beside bench", "$(GO) test -bench=. -short=false ./...", false},
		{"cpu list beside bench", "$(GO) test -bench=. -cpu=1 ./...", true},
		{"fuzz beside bench", "$(GO) test -bench=. -fuzz=FuzzX ./...", true},
		{"cgo on beside bench", "CGO_ENABLED=1 $(GO) test -bench=. ./...", true},
		{"cgo empty beside bench", "CGO_ENABLED= $(GO) test -bench=. ./...", true},
		{"cgo word beside bench", "CGO_ENABLED=true $(GO) test -bench=. ./...", true},
		{"goexperiment beside bench", "GOEXPERIMENT=simd $(GO) test -bench=. ./...", true},
		{"non-shipped ISA beside bench", "GOAMD64=native $(GO) test -bench=. ./...", true},
		{"non-shipped arm ISA beside bench", "GOARM64=v9.0 $(GO) test -bench=. ./...", true},
		{"GOFLAGS carries race beside bench", "GOFLAGS=-race $(GO) test -bench=. ./...", true},
		{"GOFLAGS carries tags beside bench", "GOFLAGS=-tags=notoktop $(GO) test -bench=. ./...", true},
		{"GOFLAGS without a build change beside bench", "GOFLAGS=-mod=readonly $(GO) test -bench=. ./...", false},
		{"cgo off beside bench", "CGO_ENABLED=0 $(GO) test -bench=. ./...", false},
		{"empty goexperiment beside bench", "GOEXPERIMENT= $(GO) test -bench=. ./...", false},
		{"cgo quoted on beside bench", "CGO_ENABLED=\"1\" $(GO) test -bench=. ./...", true},
		{"cgo single-quoted on beside bench", "CGO_ENABLED='1' $(GO) test -bench=. ./...", true},
		{"goexperiment quoted beside bench", "GOEXPERIMENT=\"simd\" $(GO) test -bench=. ./...", true},
		{"gofips beside bench", "GOFIPS140=inprocess $(GO) test -bench=. ./...", true},
		{"gofips off beside bench", "GOFIPS140=off $(GO) test -bench=. ./...", false},
		{"godebug alloc trace beside bench", "GODEBUG=allocfreetrace=1 $(GO) test -bench=. ./...", true},
		{"godebug quoted beside bench", `GODEBUG="http2client=0" $(GO) test -bench=. ./...`, true},
		{"godebug empty beside bench", "GODEBUG= $(GO) test -bench=. ./...", false},
		{"godebug make assignment beside bench", "GODEBUG := allocfreetrace=1 $(GO) test -bench=. ./...", true},
		{"gomaxprocs one beside bench", "GOMAXPROCS=1 $(GO) test -bench=. ./...", true},
		{"gomaxprocs quoted beside bench", `GOMAXPROCS="2" $(GO) test -bench=. ./...`, true},
		{"gomaxprocs empty beside bench", "GOMAXPROCS= $(GO) test -bench=. ./...", false},
		{"gomaxprocs make assignment beside bench", "GOMAXPROCS := 1 $(GO) test -bench=. ./...", true},
		{"gogc off beside bench", "GOGC=off $(GO) test -bench=. ./...", true},
		{"gogc quoted beside bench", `GOGC="off" $(GO) test -bench=. ./...`, true},
		{"gogc empty beside bench", "GOGC= $(GO) test -bench=. ./...", false},
		{"gogc make assignment beside bench", "GOGC := off $(GO) test -bench=. ./...", true},
		{"gomemlimit beside bench", "GOMEMLIMIT=512MiB $(GO) test -bench=. ./...", true},
		{"gomemlimit empty beside bench", "GOMEMLIMIT= $(GO) test -bench=. ./...", false},
		{"gotraceback beside bench", "GOTRACEBACK=all $(GO) test -bench=. ./...", true},
		{"gotraceback empty beside bench", "GOTRACEBACK= $(GO) test -bench=. ./...", false},
		{"gorace beside bench", "GORACE=history_size=1 $(GO) test -bench=. ./...", true},
		{"gorace empty beside bench", "GORACE= $(GO) test -bench=. ./...", false},
		{"goenv file beside bench", "GOENV=/tmp/go/env $(GO) test -bench=. ./...", true},
		{"goenv empty beside bench", "GOENV= $(GO) test -bench=. ./...", true},
		{"goenv off beside bench", "GOENV=off $(GO) test -bench=. ./...", false},
		{"goenv make assignment beside bench", "GOENV := /tmp/go/env $(GO) test -bench=. ./...", true},
		{"goexperiment make assignment beside bench", "GOEXPERIMENT := simd $(GO) test -bench=. ./...", true},
		{"goexperiment make append beside bench", "GOEXPERIMENT += simd $(GO) test -bench=. ./...", true},
		{"cgo make assignment beside bench", "CGO_ENABLED := 1 $(GO) test -bench=. ./...", true},
		{"gofips make assignment beside bench", "GOFIPS140 := inprocess $(GO) test -bench=. ./...", true},
		{"goexperiment make expansion beside bench", "GOEXPERIMENT := $(GOEXPERIMENT) $(GO) test -bench=. ./...", false},
		{"goexperiment make empty beside bench", "GOEXPERIMENT := $(GO) test -bench=. ./...", false},
		{"GOFLAGS benchtime pinned beside bench", "GOFLAGS=-benchtime=1x $(GO) test -bench=. ./...", true},
		{"GOFLAGS benchtime space quoted beside bench", "GOFLAGS=\"-benchtime 1x\" $(GO) test -bench=. ./...", true},
		{"GOFLAGS race quoted beside bench", "GOFLAGS=\"-race\" $(GO) test -bench=. ./...", true},
		{"GOFLAGS calibrated benchtime beside bench", "GOFLAGS=-benchtime=1s $(GO) test -bench=. ./...", false},
		{"count repeats beside bench", "$(GO) test -bench=. -count=3 ./...", false},
		{"cpuprofile=false names a file, not off", "$(GO) test -cpuprofile=false -race ./...", true},
		{"bench=0 beside race still a speed pairing", "$(GO) test -bench=0 -race ./...", true},
		{"coverprofile=false names a file under race", "$(GO) test -bench=. -coverprofile=false -race ./...", true},
		{"gcflags=false is an argument, not off", "$(GO) test -bench=. -gcflags=false ./...", true},
		// Build flags of the same class as -gcflags that the guard
		// previously never named: each changes the timed program or its
		// code generation while leaving no instrumentation mark, so a
		// bench beside any of them read clean as the shipped figure.
		// -pgo=off is an argument, not a switch: the shipped build runs
		// PGO auto, so off times the fallback build as shipped.
		{"asmflags beside bench", "$(GO) test -bench=. -asmflags=all=-lang=go1.27 ./...", true},
		{"pgo beside bench", "$(GO) test -bench=. -pgo=default.pgo ./...", true},
		{"pgo off beside bench", "$(GO) test -bench=. -pgo=off ./...", true},
		{"overlay beside bench", "$(GO) test -bench=. -overlay=overlay.json ./...", true},
		{"buildmode beside bench", "$(GO) test -bench=. -buildmode=pie ./...", true},
		{"GOFLAGS carries pgo beside bench", "GOFLAGS=-pgo=off $(GO) test -bench=. ./...", true},
		{"GOFLAGS carries asmflags beside bench", "GOFLAGS=-asmflags=all=-lang=go1.27 $(GO) test -bench=. ./...", true},
		{"gccgo compiler beside bench", "$(GO) test -bench=. -compiler=gccgo ./...", true},
		{"shipped gc compiler beside bench", "$(GO) test -bench=. -compiler=gc ./...", false},
		{"compiler space form beside bench", "$(GO) test -bench=. -compiler gccgo ./...", true},
		{"GOFLAGS carries gccgo beside bench", "GOFLAGS=-compiler=gccgo $(GO) test -bench=. ./...", true},
		{"GOFLAGS carries shipped gc beside bench", "GOFLAGS=-compiler=gc $(GO) test -bench=. ./...", false},
		{"race space false still on", "$(GO) test -bench=. -race false ./...", true},
		{"race glued to and", "$(GO) test -bench=. -race&&true ./...", true},
		{"bench glued to pipe", "$(GO) test -bench=.|tee log ./...", false},
		{"race in subshell", "$(GO) test -bench=. (-race) ./...", true},
		{"benchmem is not bench", "$(GO) test -benchmem ./...", false},
		{"benchtime pinned is not a figure alone", "$(GO) test -benchtime=1x ./...", false},
		{"benchtime pinned beside bench", "$(GO) test -bench=. -benchtime=1x ./...", true},
		{"benchtime pinned space beside bench", "$(GO) test -bench=. -benchtime 100x ./...", true},
		{"benchtime duration beside bench", "$(GO) test -bench=. -benchtime=1s ./...", false},
		{"race without a speed flag", "$(GO) test -race ./...", false},
		{"echoed bench help", "\techo \"bench: list with: go test $(GOTAGS) -list 'Benchmark.*' $(PKG)\"", false},
	} {
		if got := refuses(tc.command, testFlagsList); got != tc.want {
			t.Errorf("%s: guard refused %v, want %v:\n%s", tc.name, got, tc.want, tc.command)
		}
	}
	// $(TESTFLAGS) expands to its default, which carries -race: a bench
	// recipe through it is instrumented though its text never spells -race.
	if !refuses("$(GO) test $(TESTFLAGS) -bench=. ./...", testFlagsList) {
		t.Error("a bench recipe expanding $(TESTFLAGS) (default -race) must be refused as instrumented")
	}
	// One iteration in either spelling, and any other fixed count. The
	// quoted = forms are the planted cases for the FieldsFunc split: the
	// quote that binds the value there is part of the field, so an
	// unstripped value ends x" and reads as a duration.
	for _, cmd := range []string{
		"$(GO) test -bench=. -benchtime=1x ./...",
		"$(GO) test -bench=. -benchtime 1x ./...",
		"$(GO) test -bench=. --benchtime=100x ./...",
		"$(GO) test -bench=. -test.benchtime=1x ./...",
		`$(GO) test -bench=. -benchtime="1x" ./...`,
		`$(GO) test -bench=. -benchtime='100x' ./...`,
		`$(GO) test -bench=. -test.benchtime="1x" ./...`,
		"$(GO) test -bench=. -benchtime=100X ./...",
	} {
		if !benchtimePinned(cmd) {
			t.Errorf("a fixed benchtime must be refused as uncalibrated:\n%s", cmd)
		}
	}
	for _, cmd := range []string{
		"$(GO) test -bench=. -count=1 ./...",
		"$(GO) test -bench=. -benchtime=1s ./...",
		`$(GO) test -bench=. -benchtime="1s" ./...`,
	} {
		if benchtimePinned(cmd) {
			t.Errorf("a calibrated bench (no iteration count, or a duration) must not be refused:\n%s", cmd)
		}
	}
	// The ISA allowlist's own planted cases: a level nobody listed yet
	// (v4, GOARM64=v9.0) and an inline recipe assignment must fail,
	// while the shipped levels pass. Without these the allowlist reads
	// clean over the next level the way the denylist did over v4.
	for _, tc := range []struct {
		name string
		text string
		want bool
	}{
		{"shipped levels", "GOAMD64=v1 go test -bench=. ./...", false},
		{"v4 not listed yet", "GOAMD64=v4 go test -bench=. ./...", true},
		{"arm v9", "GOARM64=v9.0 go test -bench=. ./...", true},
		{"native", "GOAMD64=native go test -bench=. ./...", true},
		{"inline after semicolon", "go test -bench=. ./...; GOAMD64=v2 go test -bench=. ./...", true},
		{"second assignment on the line wins in the shell", "GOAMD64=v1 GOAMD64=v3 go test -bench=. ./...", true},
		{"make pin at the wrong level", "GOAMD64 := v3", true},
		{"target-specific pin", "bench: GOAMD64 := v3", true},
		{"quoted level", `GOAMD64="v3" go test -bench=. ./...`, true},
		{"make expansion names no level", "GOAMD64=$(GOAMD64) go test -bench=. ./...", false},
		{"expansion of another variable names a level here", "GOAMD64=$(LEVEL) go test -bench=. ./...", true},
		{"target-specific expansion of another variable", "bench: GOAMD64 := $(LEVEL)", true},
		{"comment naming a level", "# a GOAMD64=v3 left behind once would differ", false},
		{"immediate assignment", "GOAMD64 ::= v3", true},
		{"immediate assignment shipped", "GOAMD64 ::= v1", false},
		{"shell assignment", "GOAMD64 != v3", true},
		{"target-specific immediate", "bench: GOAMD64 ::= v3", true},
		{"target-specific shell", "bench: GOAMD64 != v3", true},
		{"quoted level without trailing space", `GOAMD64="v3"`, true},
		{"quoted shipped level without trailing space", `GOAMD64="v1"`, false},
		// A $-value other than the self-expansion names no level on
		// its line, but only the self-expansion defers to the pin the
		// probe reads: a shell prefix expands in the recipe shell to
		// a level no probe sees, so it refuses like the literal it
		// would produce. Without this, GOAMD64=$(shell echo v3)
		// beside a bench timed v3 while reading as shipped.
		{"shell command substitution level", "GOAMD64=$(shell echo v3) go test -bench=. ./...", true},
		{"shell variable level", "GOAMD64=$v3 go test -bench=. ./...", true},
		{"shell braced variable level", "GOAMD64=${LVL} go test -bench=. ./...", true},
		{"plain assignment expansion level", "GOAMD64=$(LEVEL)", true},
		{"plain assignment shell expansion level", "GOAMD64 = $(shell echo v3)", true},
		{"arm shell variable level", "GOARM64=$v9 go test -bench=. ./...", true},
		{"bad level in trailing comment", "GOAMD64 := v1 # GOAMD64=v3", false},
		{"exported shell pin at wrong level", "export GOAMD64=v3 go test -bench=. ./...", true},
		{"env prefix at wrong level", "env GOAMD64=v3 go test -bench=. ./...", true},
		{"go env write at wrong level", "go env -w GOAMD64=v3", true},
		{"no-space immediate pin", "GOAMD64:=v3", true},
		{"append at wrong level", "GOAMD64 += v3", true},
		{"conditional at wrong level", "GOAMD64 ?= v3", true},
		{"single-quoted level", "GOAMD64='v3' go test -bench=. ./...", true},
		{"backquoted level", "GOAMD64=`v3` go test -bench=. ./...", true},
		{"global expansion through another variable", "GOAMD64 := $(LEVEL)", true},
		{"shell expansion naming a level", "GOAMD64 := $(shell echo v3)", true},
		{"shipped levels no-space", "GOAMD64:=v1 GOARM64:=v8.0", false},
	} {
		if _, got := nonShippedISALevel(tc.text); got != tc.want {
			t.Errorf("%s: nonShippedISALevel refused %v, want %v:\n%s", tc.name, got, tc.want, tc.text)
		}
	}
	// A speed flag smuggled in through TESTFLAGS lands on the same
	// expanded line the text scan above reads in the Makefile, so the
	// dry run must refuse the pairing there too. This is the expansion
	// a contributor reaches for to time one package from the test
	// target they already know; the shipped-mode runner is its
	// replacement.
	for _, tc := range []struct {
		target string
		args   []string
	}{
		{"test", []string{"TESTFLAGS=-race -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-race -bench=."}},
		{"test-fast", []string{"PKG=./internal/journal", "TESTFLAGS=-cover -cpuprofile=cpu.out"}},
		{"cover", []string{"TESTFLAGS=-race -bench=."}},
		// Spellings and partners the old word match missed: two dashes,
		// the -test. prefix, -covermode/-coverpkg setting -cover,
		// -gcflags/-asan changing the build, and a profile flag beyond
		// -bench/-cpuprofile/-memprofile. Each ran the pair above past
		// the guard while timing instrumented or unoptimized work as a
		// shipped figure.
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-race --bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=--race --bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-test.bench=. -test.race=true"}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-race -test.trace=trace.out"}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-bench=. -covermode=count"}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-cpuprofile=cpu.out -test.cover"}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-trace=t.out --race"}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-race -blockprofile=block.out"}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-race -mutexprofile=mutex.out"}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-gcflags=all=-N -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-ldflags=-s -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-toolexec=wrapper -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-asan -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-pgo=off -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-asmflags=all=-lang=go1.27 -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-overlay=overlay.json -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-compiler=gccgo -bench=."}},
		{"test-pkg", []string{"PKG=./internal/journal", "TESTFLAGS=-buildmode=pie -bench=."}},
		{"test-fast", []string{"PKG=./internal/journal", "TESTFLAGS=-blockprofile=b.out -race"}},
		{"cover", []string{"TESTFLAGS=-test.bench=."}},
		{"cover", []string{"TESTFLAGS=--bench=."}},
		{"cover", []string{"TESTFLAGS=--cpuprofile=cpu.out"}},
		{"cover", []string{"TESTFLAGS=-test.memprofile=m.out"}},
		{"cover", []string{"TESTFLAGS=-mutexprofile=m.out"}},
	} {
		got := dryRun(tc.target, tc.args...)
		// The refusal text names every speed flag, so the expansion
		// reading clean needs the invocation itself, not the echo, and
		// the parsed flags, not substrings: `-test.trace` carries no
		// `-trace` substring.
		inv := got
		if start := strings.Index(got, "{ TMPDIR="); start >= 0 {
			inv = got[start:]
		}
		if !hasSpeedFigure(speedFlags(inv)) {
			t.Fatalf("make %s TESTFLAGS=%v expansion carries no speed flag, so the guard below tested nothing:\n%s", tc.target, tc.args, got)
		}
		if !strings.Contains(got, "speed figure") {
			t.Fatalf("make %s with a speed figure under -race/-cover via TESTFLAGS must refuse it and name make bench, got:\n%s", tc.target, got)
		}
	}
	// A plain test run through TESTFLAGS keeps working: only the pairing
	// is refused, not the flag variable itself. The dry run prints the
	// guard's own echo text, so compare the expanded `go test` line: it
	// must carry no speed flag for the plain case to pass this check.
	plain := dryRun("test-pkg", "PKG=./internal/journal", "TESTFLAGS=-shuffle=on -v")
	start := strings.Index(plain, "{ TMPDIR=")
	if start < 0 {
		t.Fatalf("plain dry run carries no go test invocation:\n%s", plain)
	}
	invocation := plain[start:]
	if end := strings.Index(invocation, "; echo"); end >= 0 {
		invocation = invocation[:end]
	}
	if strings.Contains(invocation, "-bench") || strings.Contains(invocation, "-cpuprofile") || strings.Contains(invocation, "-memprofile") {
		t.Fatalf("a plain TESTFLAGS expansion carries a speed flag:\n%s", invocation)
	}
}

// The dry runs above only expand the guard; the shell loop in RUN_TESTS
// (and cover's copy) is what refuses at run time, and it once read
// `=false`/`=0` as off for every flag, so `-cpuprofile=false` (a profile
// file named "false") and `-bench=0` ran under -race while the model
// above refused them. Each pairing below is executed, not expanded, and
// must be refused before anything compiles; the benign control (a bool
// actually written off) still runs its one test.
func TestMakefileGuardRefusesValueFlagOffSpellingsAtRunTime(t *testing.T) {
	root := moduleRoot(t)
	// Shell-guard census: which figure-changing flags the Makefile
	// shell loops actually name (a case alternative, not echo text).
	// Each held flag has an executed beside-bench case below; dropping
	// it from a shell loop fails both checks.
	shellText := makefileText(t)
	for _, held := range []string{"gcflags", "ldflags", "toolexec", "asmflags", "pgo", "overlay", "buildmode", "compiler"} {
		found := false
		for line := range strings.SplitSeq(shellText, "\n") {
			if strings.Contains(line, "|") && strings.Contains(line, held) && !strings.Contains(line, "echo") {
				found = true
			}
		}
		if !found {
			t.Errorf("Makefile shell loops no longer name -%s; the executed cases above would fail on the Makefile", held)
		}
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"profile file named false under race", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-race -cpuprofile=false", "RUN=TestDuration"}},
		{"bench equals zero under race", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-race -bench=0", "RUN=TestDuration"}},
		{"bench equals false under race", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-race -bench=false", "RUN=TestDuration"}},
		{"gcflags false beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-gcflags=false -bench=.", "RUN=TestDuration"}},
		{"ldflags beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-ldflags=-s -bench=.", "RUN=TestDuration"}},
		{"toolexec beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-toolexec=wrapper -bench=.", "RUN=TestDuration"}},
		{"asmflags beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-asmflags=all=-lang=go1.27 -bench=NoSuchBench", "RUN=TestDuration"}},
		{"pgo off beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-pgo=off -bench=NoSuchBench", "RUN=TestDuration"}},
		{"overlay beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-overlay=overlay.json -bench=NoSuchBench", "RUN=TestDuration"}},
		{"buildmode beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-buildmode=pie -bench=NoSuchBench", "RUN=TestDuration"}},
		{"gccgo compiler beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-compiler=gccgo -bench=.", "RUN=TestDuration"}},
		// Figure-changing flags the text model refused but the shell
		// loop did not: each times a different program, runner,
		// workload, or parallelism while reading as the shipped figure.
		{"tags beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-tags=notoktop -bench=NoSuchBench", "RUN=TestDuration"}},
		{"exec beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-exec=taskset -bench=NoSuchBench", "RUN=TestDuration"}},
		{"short beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-short -bench=NoSuchBench", "RUN=TestDuration"}},
		{"cpu beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-cpu=1 -bench=NoSuchBench", "RUN=TestDuration"}},
		{"fuzz beside bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-fuzz=FuzzX -bench=NoSuchBench", "RUN=TestDuration"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make",
				append([]string{"--no-print-directory", "test-pkg"}, tc.args...)...)
			cmd.Dir = root
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make test-pkg %v reported success; the pairing must be refused:\n%s", tc.args, out)
			}
			if !strings.Contains(string(out), "speed figure") {
				t.Fatalf("make test-pkg %v must refuse the pairing and name it, got:\n%s", tc.args, out)
			}
		})
	}
	// make bench never forwards TESTFLAGS (its target-specific default is
	// empty, the global default's -race aside): a caller flag that changes
	// the timed build, a second speed figure, or any other caller flag
	// beside the shipped bench line must refuse its own name rather than
	// pass as the shipped figure or vanish in silence.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"ldflags under bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-ldflags=-s"}},
		{"toolexec under bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-toolexec=wrapper"}},
		{"fuzz under bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-fuzz=FuzzX"}},
		{"pgo off under bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-pgo=off"}},
		{"asmflags under bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-asmflags=all=-lang=go1.27"}},
		{"cpuprofile under bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-cpuprofile=cpu.out"}},
		{"plain flag under bench", []string{
			"PKG=./internal/humanize", "TESTFLAGS=-v"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make",
				append([]string{"--no-print-directory", "bench"}, tc.args...)...)
			cmd.Dir = moduleRoot(t)
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make bench %v reported success; the caller build must be refused:\n%s", tc.args, out)
			}
			if !strings.Contains(string(out), "bench:") || !strings.Contains(string(out), "TESTFLAGS") {
				t.Fatalf("make bench %v must refuse and name TESTFLAGS, got:\n%s", tc.args, out)
			}
		})
	}
	// cover carries a second copy of the guard loop; executed check below.
	t.Run("bench equals zero under cover", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "cover",
			"TESTFLAGS=-bench=0", "RUN=TestDuration")
		cmd.Dir = root
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("make cover TESTFLAGS=-bench=0 reported success; the pairing must be refused:\n%s", out)
		}
		if !strings.Contains(string(out), "speed figure") {
			t.Fatalf("make cover must refuse a speed figure under -coverprofile, got:\n%s", out)
		}
	})
	t.Run("gccgo compiler under cover", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "cover",
			"TESTFLAGS=-compiler=gccgo", "RUN=TestDuration")
		cmd.Dir = moduleRoot(t)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("make cover TESTFLAGS=-compiler=gccgo reported success; the compiler change must be refused:\n%s", out)
		}
		if !strings.Contains(string(out), "cover:") || !strings.Contains(string(out), "-compiler") {
			t.Fatalf("make cover must refuse -compiler beside -coverprofile and name it, got:\n%s", out)
		}
	})
	t.Run("ldflags under cover", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "cover",
			"TESTFLAGS=-ldflags=-s")
		cmd.Dir = moduleRoot(t)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("make cover TESTFLAGS=-ldflags=-s reported success; the build change must be refused:\n%s", out)
		}
		if !strings.Contains(string(out), "cover:") || !strings.Contains(string(out), "-ldflags") {
			t.Fatalf("make cover must refuse -ldflags beside -coverprofile and name it, got:\n%s", out)
		}
	})
	t.Run("tags under cover", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "cover",
			"TESTFLAGS=-tags=notoktop")
		cmd.Dir = moduleRoot(t)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("make cover TESTFLAGS=-tags=notoktop reported success; the program change must be refused:\n%s", out)
		}
		if !strings.Contains(string(out), "cover:") || !strings.Contains(string(out), "-tags") {
			t.Fatalf("make cover must refuse -tags beside -coverprofile and name it, got:\n%s", out)
		}
	})
	// A bool genuinely written off keeps the loop working: only the
	// pairing is refused, never the flag alone.
	t.Run("race written off still runs", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-pkg",
			"PKG=./internal/humanize", "TESTFLAGS=-race=FALSE -bench=0", "RUN=TestDuration")
		cmd.Dir = root
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			if strings.Contains(string(out), "speed figure") {
				t.Fatalf("a -race=FALSE build takes no instrumented figure, so the guard must not refuse it:\n%s", out)
			}
			t.Fatalf("make test-pkg with -race=FALSE: %v\n%s", err, out)
		}
	})
}

// nonShippedISALevel lists each GOAMD64/GOARM64 assignment in text and
// judges it against the shipped level: an allowlist, not a denylist of
// levels known today (v4 and GOARM64=v9.0 already exist), so a level
// nobody listed yet fails here rather than timing vector code the
// shipped binary never runs while reading as the shipped figure.
//
// Every assignment on a line is read, not the first per key: the shell
// takes the last word, so GOAMD64=v1 GOAMD64=v3 times v3 while a
// first-only scan reads the shipped v1 and passes. The make forms
// (:=, ?=, ::=, !=, target-specific "bench: GOAMD64 := v3") count beside
// the shell form (GOAMD64=v3 prefix), because each names the level a
// timed target compiles at. A value that is a make expansion ($(GOAMD64))
// names no level here; its effective value is the probe's job. A
// target-specific expansion names one it wherever the expansion's
// variable is defined ("bench: GOAMD64 := $(LEVEL)" with LEVEL := v3
// times v3), so it counts here even though the probe never sees it.
// Every other $-value counts beside it: a global expansion of
// another variable, a shell "$v3", and a command substitution each
// expand to a level no probe reads on the line that carries them
// (a recipe or script prefix is never the probe's effective value),
// so deferring them read a non-shipped level as shipped; only the
// self-expansion defers, to the pin the probe reads.
// Comment lines name no assignment either: the Makefile explains
// GOAMD64=v3 in one, and a scan that judged prose would fail the tree
// it guards. The scan skips a comment's tail of a live line too: a
// comment marker behind the first assignment is where a planted bad
// level would hide while the prose that names the shipped level reads
// clean.
func nonShippedISALevel(text string) (string, bool) {
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		line, _, _ = strings.Cut(line, "#")
		for _, kv := range []struct{ key, want string }{
			{"GOAMD64", "v1"},
			{"GOARM64", "v8.0"},
		} {
			for rest := line; ; {
				_, after, ok := strings.Cut(rest, kv.key)
				if !ok {
					break
				}
				rest = after
				after = strings.TrimLeft(after, " \t\"'`")
				var value string
				switch {
				case strings.HasPrefix(after, "::="):
					value = strings.TrimLeft(after[3:], " \t\"'`")
				case strings.HasPrefix(after, ":="), strings.HasPrefix(after, "!="):
					value = strings.TrimLeft(after[2:], " \t\"'`")
				case strings.HasPrefix(after, "?="), strings.HasPrefix(after, "+="):
					value = strings.TrimLeft(after[2:], " \t\"'`")
				case strings.HasPrefix(after, "="):
					value = strings.TrimLeft(after[1:], " \t\"'`")
				default:
					continue // a use ($(GOAMD64), $$GOAMD64), not an assignment
				}
				end := strings.IndexFunc(value, func(r rune) bool {
					switch r {
					case ' ', '\t', '\'', '"', '`', ';', '&', '|', ')', ',', '#':
						return true
					}
					return false
				})
				if end >= 0 {
					value = value[:end]
				}
				value = strings.Trim(value, "\"'`")
				if strings.HasPrefix(value, "$") {
					// A $-value names no level this line can read,
					// except the self-expansion ("GOAMD64=$(GOAMD64)",
					// the Makefile's kv line), whose effective value
					// is the pin the probe reads. Every other $-value
					// refuses: a target-specific make value ("bench:
					// GOAMD64 := $(LEVEL)" times whatever LEVEL
					// holds) never reaches the probe, and a shell
					// prefix ("GOAMD64=$(shell echo v3) ...",
					// "GOAMD64=$v3 ...") expands in the recipe shell
					// to a level no probe reads either, so deferring
					// them read a non-shipped level as shipped. The
					// self-expansion is the only deferral a line in
					// this tree needs.
					// The value cut above stops at ')', so the
					// self-expansion arrives as "$(GOAMD64" with
					// its close paren gone; match that truncated
					// form exactly, or $(GOAMD64X) would pass on
					// the prefix alike.
					if value == "$("+kv.key || value == "$"+kv.key || value == "${"+kv.key+"}" {
						continue
					}
					return kv.key + "=" + value, true
				}
				if value != kv.want {
					return kv.key + "=" + value, true
				}
			}
		}
	}
	return "", false
}

// isaBadLine returns the first line naming level ("GOAMD64=v3"), for the
// whole-Makefile scan's message.
func isaBadLine(text, level string) string {
	key, value, ok := strings.Cut(level, "=")
	if !ok {
		return level
	}
	for line := range strings.SplitSeq(text, "\n") {
		if strings.Contains(line, key) && strings.Contains(line, value) {
			return line
		}
	}
	return level
}

// refuses reports whether the guard refuses one logical command as an
// instrumented speed figure, expanding $(TESTFLAGS) the way make does.
// A non-shipped instruction-set level on the line refuses it too: a
// benchmark compiled for GOAMD64=native times vector code the shipped
// v1/v8.0 binary never runs, which is the same mismatched-level fault
// the Makefile-wide allowlist below refuses for the shipped targets.
// A fixed -benchtime Nx beside a speed figure refuses it too, whether
// it arrives on the line or through $(TESTFLAGS): -benchtime=1x on the
// test targets ran one uncalibrated iteration through make test-pkg
// (verified: 1 iter, rc=0) while this model read it clean, because only
// the bench expansion and the script/workflow scan judged the pin.
func refuses(command string, testFlagsList []speedFlag) bool {
	flags := speedFlags(command)
	if !hasSpeedFigure(flags) {
		return false
	}
	if _, bad := nonShippedISALevel(command); bad {
		return true
	}
	if benchtimePinned(command) {
		return true
	}
	if instrumentedSpeedFlags(flags) || figureChangingSpeedFlags(flags) ||
		speedLineBuildEnvInstrumented(command) {
		return true
	}
	if strings.Contains(command, "$(TESTFLAGS)") || strings.Contains(command, "${TESTFLAGS}") {
		if instrumentedSpeedFlags(testFlagsList) || figureChangingSpeedFlags(testFlagsList) {
			return true
		}
		// The pin can ride in TESTFLAGS alone: the line spells only
		// $(TESTFLAGS), so judge the expansion's own text.
		for _, f := range testFlagsList {
			if f.name == "benchtime" && benchtimePinned("-benchtime="+f.value) {
				return true
			}
		}
	}
	return false
}

// benchtimePinned reports whether a command fixes its iteration count with
// -benchtime Nx, in either the = or the space spelling and either dash form.
// A duration (-benchtime 1s) still calibrates and is not pinned.
//
// FieldsFunc cuts on quotes, so the quoted = spelling
// (-benchtime="1x") fields as -benchtime= followed by 1x: the attached
// value is empty and the count sits in the next field, which the code
// below reads when the attached value is empty. Without that, a quoted
// count read as a duration and passed while the testing package ran
// exactly that many iterations: one noisy sample as ns/op, the verdict
// this guard exists to refuse. The Trim below still strips a quote
// that survives attached (-benchtime=1x" in a spelling FieldsFunc did
// not split).
func benchtimePinned(command string) bool {
	fields := strings.FieldsFunc(command, func(r rune) bool {
		switch r {
		case ' ', '\t', '\'', '"', '`':
			return true
		}
		return false
	})
	for i, f := range fields {
		f = speedToken(f)
		name, value, hasEq := strings.Cut(f, "=")
		trimmed := strings.TrimPrefix(strings.TrimPrefix(name, "-"), "-")
		if strings.TrimPrefix(trimmed, "test.") != "benchtime" {
			continue
		}
		// FieldsFunc cuts on quotes, so the = form's value arrives as
		// the next field with an empty attached value (-benchtime=,
		// "1x"); read that field the way the space form does.
		if value == "" && i+1 < len(fields) {
			value = fields[i+1]
			hasEq = false
		}
		if !hasEq {
			if i+1 < len(fields) {
				value = fields[i+1]
			} else {
				continue
			}
		}
		trimmedValue := strings.Trim(value, "\"'`;")
		// The testing package accepts either case for the count
		// suffix; a capital X read as a duration passed a pinned
		// count while the package ran exactly that many iterations.
		_, pinned := strings.CutSuffix(trimmedValue, "x")
		if pinned || strings.HasSuffix(trimmedValue, "X") {
			return true
		}
	}
	return false
}
