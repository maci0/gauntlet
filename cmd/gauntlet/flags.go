// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/runx"
	"github.com/maci0/gauntlet/internal/selfupdate"
	"github.com/maci0/gauntlet/internal/ui"
	"golang.org/x/term"
)

// errHelp means help was requested; run prints it on stdout and exits 0.
var errHelp = errors.New("help requested")

// parseError marks a failure whose message and --help pointer have already been
// written to stderr by reportUsage. run must not print either again. kind and
// hint are copied onto the JSON error envelope when the caller asked for JSON.
type parseError struct {
	err  error
	kind string
	hint string
}

func (e parseError) Error() string { return e.err.Error() }
func (e parseError) Unwrap() error { return e.err }

type options struct {
	preset     string
	presetArgv []string

	command string // "", help, review, pick, doctor, update, runs, show, resume, schema, version, web

	// selection
	reviews    string
	reviewsSet bool // an explicit (possibly empty) --reviews was given
	// suggest runs the triage step. It composes with --reviews rather than
	// replacing it: what an agent picks and what a person named are one
	// schedule, and a review named on both sides is scheduled twice, which is
	// how this tool has always spelled "weight this more".
	suggest           bool
	exclude           string
	suggestAgent      *agent.Spec
	suggestTimeout    time.Duration
	promptDir         string
	appendInstruction string
	// paths scopes review prompts to these files/dirs/globs, relative to the
	// reviewed directory. Prompt-enforced: the agent keeps the whole tree.
	paths []string
	// split runs each pass of a named review as that many copies at once,
	// each scoped to its own part of the tree. Names are resolved per
	// directory (splitIn).
	split map[string]int

	// agents
	agents []agent.Spec
	bin    map[string]string

	// execution
	dir  string
	dirs []string
	// resolvedDirs is dirs (or the single dir) after expansion and
	// validation, absolute and deduplicated. It is filled while parsing so a
	// path that is not there is reported like every other bad flag value,
	// rather than from the run path with no --help pointer beside it.
	resolvedDirs []string
	timeout      time.Duration
	runtime      time.Duration
	tokenBudget  int
	// runTokens is the run-wide tally set by main before planning, so
	// helper launches (suggest, standalone commit) count against the
	// same --token-budget ceiling reviews do. Nil outside a run.
	runTokens        *runner.Tokens
	usageCmd         string
	usageArgv        []string
	usageLimit       float64
	usageLimitSet    bool
	jobs             int
	retries          int
	mergeInto        string
	jobsTarget       string
	resolveConflicts bool
	maxLoops         int
	maxReviews       int
	seed             uint64
	commit           bool
	push             bool
	stackedPRs       bool
	prBase           string
	pushRemote       string
	noSandbox        bool
	sandboxWrite     []string
	yolo             bool
	fixLimits        prompt.FixLimits
	yes              bool
	semcode          bool
	continueSessions bool

	// output and modes
	list       bool
	dryRun     bool
	showPrompt string
	logFile    string
	quiet      bool
	raw        bool
	stream     bool
	tui        bool
	noColor    bool
	width      int
	// output is auto, text, or json. auto stays text, including when piped.
	output string

	// opencode is the one agent that neither prints counters nor keeps a
	// JSONL transcript, so its tokens are only visible in its database.
	openCodeDB bool

	// updates
	hotReload  bool
	autoUpdate bool
	updateRepo string
	checkOnly  bool

	// history
	runsLimit  int
	runsOffset int
	keepRuns   int
	showRun    string
	resumeRun  string // resume: the run to continue, "" to list them
	restoreRun string
	fields     []string
	schemaArgs []string
	json       bool
	// web
	webPort   int
	webHost   string
	webNoOpen bool
	// skipAgentConfigure makes parseFlags validate without mutating the
	// global agent registry. The web server validates argv on every form
	// change; a preview must not redefine the agents a live run resolves.
	skipAgentConfigure bool
	// peeledWord is the one bare word show, resume, or schema peeled off
	// argv (the run id, or the schema path), and peeledExtra any further
	// bare words after it. finishFlags holds them to the same rules the
	// non-peeling commands hold their leftovers to: a help topic under
	// --help, and a stray argument under --version.
	peeledWord  string
	peeledExtra []string
}

// printHelpScreen renders the help screen to stdout and, when --log was
// given, to the log file too: --log promises all output, and the screen is
// output the one path that skipped it. The path is validated here because
// finishFlags returns before the validation every other command reaches;
// an unwritable --log is refused rather than silently dropped, the way
// --version refuses it. A log that cannot be opened fails the screen the
// same way a stdout write does, so neither sink reports success alone.
func printHelpScreen(o *options, fs *flag.FlagSet) error {
	if err := validateLog(o, fs); err != nil {
		return err
	}
	pal := report.Palette{On: report.ColorEnabled(os.Stdout) && !o.noColor}
	if o.logFile == "" {
		return printHelp(os.Stdout, pal, o.width, helpCommand(o, fs))
	}
	f, err := openLogFile(o.logFile)
	if err != nil {
		return fmt.Errorf("cannot write the help screen: %w", err)
	}
	tee := &teeWriter{first: os.Stdout, second: f}
	werr := printHelp(tee, pal, o.width, helpCommand(o, fs))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if tee.err != nil && werr == nil {
		werr = tee.err
	}
	return werr
}

// reportUsage writes a usage error and a pointer to command's --help to stderr
// and returns the error marked as reported. The help screen itself would scroll
// the cause off the terminal. Every rejection from parsing goes through this,
// so any bad invocation reads the same way.
func reportUsage(command string, err error) error {
	fmt.Fprintln(os.Stderr, err)
	screen := "gauntlet --help"
	if hasOwnHelp(command) {
		screen = "gauntlet " + command + " --help"
	}
	fmt.Fprintf(os.Stderr, "Run '%s' for usage.\n", screen)
	pe := parseError{err: err, kind: "usage"}
	if flagged, ok := errors.AsType[flaggedError](err); ok {
		if flagged.kind != "" {
			pe.kind = flagged.kind
		}
		pe.hint = flagged.hint
	}
	return pe
}

// listFlag collects a repeatable, comma-separated flag.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	*l = append(*l, splitNames(v)...)
	return nil
}

// durationFlag accepts the CLI's duration syntax (90s, 30m, 1h30m, 2d). Flags
// with allowZero also take 0, where the runner reads it as "unlimited".
type durationFlag struct {
	d         *time.Duration
	allowZero bool
}

func (f durationFlag) String() string {
	if f.d == nil {
		return ""
	}
	return humanize.Duration(*f.d)
}

func (f durationFlag) Set(v string) error {
	// The flag package already prints the value and the flag name.
	d, err := humanize.ParseDuration(v)
	if err != nil {
		return err
	}
	if !f.allowZero && d <= 0 {
		return errors.New("duration must be positive")
	}
	*f.d = d
	return nil
}

// intFlag is a decimal integer flag. The flag package's own int value
// parses with base 0, so a leading zero reads as octal (--jobs 010 is 8,
// and --jobs 08 is refused outright) and a 0x prefix reads as hex: a
// different count than typed, with no error to show for it. parseDuration
// and parseSeed already refuse base 0 for the same reason; this is that
// refusal for the plain integer flags, which feed counts, budgets, and
// pagination the rest of the run is judged against.
type intFlag struct{ dst *int }

func (f intFlag) String() string {
	if f.dst == nil {
		return ""
	}
	return strconv.Itoa(*f.dst)
}

func (f intFlag) Set(v string) error {
	n, err := strconv.ParseInt(v, 10, strconv.IntSize)
	if errors.Is(err, strconv.ErrRange) {
		return errors.New("number out of range")
	}
	if err != nil {
		return errors.New("want a whole number")
	}
	*f.dst = int(n)
	return nil
}

// intVar registers an intFlag under name, writing def through first the
// way flag.IntVar does: Var never calls Set at registration, so without
// the write a bare options value reads 0 where the flag's default says
// otherwise, and DefValue (taken from String below) would spell 0.
func intVar(fs *flag.FlagSet, dst *int, name string, def int, usage string) {
	*dst = def
	fs.Var(intFlag{dst: dst}, name, usage)
}

// parseDuration is humanize.ParseDuration with the value named in the error,
// for callers that do not print it themselves.
func parseDuration(s string) (time.Duration, error) {
	d, err := humanize.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", s, err)
	}
	return d, nil
}

// parseSeed reads a --seed value as the help states it: decimal, or a 0x hex
// literal, with the underscores a Go literal allows between digits. Base 0 is
// not what the flag means, because it reads a leading zero as octal: --seed 010
// ran as 8, and --seed 08 was refused with a syntax error rather than the
// message the flag promises. The seed is the run's replay value, so a number
// that reads as something else is written to the journal and reproduced by
// every later rerun.
func parseSeed(v string) (uint64, error) {
	digits, base := v, 10
	if len(v) > 2 && (v[:2] == "0x" || v[:2] == "0X") {
		digits, base = v[2:], 16
	}
	// ParseUint takes underscores only with base 0, and a missing one there
	// would come back as a syntax error; stripping them keeps 1_000 working
	// and leaves a malformed placement to the same message.
	if !strings.HasPrefix(digits, "_") && !strings.HasSuffix(digits, "_") &&
		!strings.Contains(digits, "__") && !strings.Contains(digits, "_x") &&
		!strings.Contains(digits, "_X") {
		digits = strings.ReplaceAll(digits, "_", "")
	}
	return strconv.ParseUint(digits, base, 64)
}

// parseUsageLimit reads a --usage-limit value as a decimal percentage. The
// flag package's float parser would take a hex float ("0x1p5" as 32) and
// underscores ("1_0" as 10), neither of which the help documents and both of
// which read as a different percentage than typed; a value that underflows
// to 0 ("2e-324") would then trip the pairing check in resolveUsage as
// "alone" rather than as a limit. ParseFloat on a value with both refused
// keeps the documented decimal and exponent forms, and resolveUsage then
// judges presence by whether the flag was set, not by whether the parsed
// float is 0, so an explicit 0 stays paired and means unlimited at the
// runner, exactly as the help states.
func parseUsageLimit(v string) (float64, error) {
	trimmed := strings.TrimSpace(v)
	lowered := strings.ToLower(trimmed)
	if !strings.Contains(v, "_") &&
		!strings.HasPrefix(lowered, "0x") && !strings.HasPrefix(lowered, "+0x") && !strings.HasPrefix(lowered, "-0x") {
		n, err := strconv.ParseFloat(trimmed, 64)
		// A range error still yields a value (0 or ±Inf); the range check
		// in resolveUsage judges it, so only a syntax error is refused here.
		if err == nil || errors.Is(err, strconv.ErrRange) {
			return n, nil
		}
	}
	return 0, fmt.Errorf("want a percentage between 0 and %d", maxUsageLimit)
}

// Flag defaults the documentation quotes. They live here so docs/CLI.md, the
// help table, and the parser cannot drift apart.
const (
	// defaultTimeout bounds one review, and the suggest step that precedes
	// it: long enough for a real review of a large tree, short enough that a
	// wedged agent does not hold a loop for an hour. Derived from
	// runner.DefaultReviewTimeout so the flag default and the runner's
	// zero-Config bound cannot drift apart.
	defaultTimeout = runner.DefaultReviewTimeout
	// defaultRetries reruns a review whose agent failed to launch or exited
	// nonzero, before falling back to another agent.
	defaultRetries = 2
	// defaultRunsLimit is how many past runs `gauntlet runs` prints.
	defaultRunsLimit = 20
	// defaultKeepRuns is how many run journals survive in the state root.
	// Without a bound the state tree keeps one file per run for the life
	// of the install. Far past what a listing or the review-history weights
	// ever read, so the bound costs no history anyone looks at.
	defaultKeepRuns = 200
	// maxUsageLimit is the top of the percentage range --usage-limit accepts;
	// above 100 the provider's window is already past.
	maxUsageLimit = 100
	// maxRetries caps --retries: every retry reruns a whole agent launch on
	// the same model, so past a handful the count is a spend multiplier.
	// Timeout retries are barred already, and the agent fallback still
	// runs after the retries.
	// Derived from the runner's caps so flag and live-control ceilings
	// share one literal: restating 5/64 here let the two drift until a
	// value the parser accepted was refused live (or the reverse).
	maxRetries, maxJobs = runner.MaxRetriesReruns, runner.MaxLiveJobs
	// minTerminalWidth is the narrowest terminal the help screen is laid out
	// for; narrower than that, and the default below, is the assumed width.
	minTerminalWidth = 60
	// defaultTerminalWidth stands in when the real width is unknown.
	defaultTerminalWidth = 100
)

// errUsageCmdBlank is returned for both ways --usage-cmd can come out empty:
// a blank value, and a value that is all whitespace and so splits into no
// argv at all.
var errUsageCmdBlank = errors.New("--usage-cmd is blank: it is split on whitespace " +
	"and executed directly, so it needs a command to run")

// maxTokenBudgetValue is the tally's saturation bound as a value
// (internal/runner maxPlausibleTotal, 1<<40): the run tally folds saturating
// there, so a budget above it can never trip and reads as unlimited while
// the operator believes a ceiling is in force. Compared as an int64 value,
// never an int constant, so it compiles on every word size; where int never
// reaches it the cap is MaxInt instead, which is the same refusal.
var maxTokenBudgetValue int64 = 1 << 40

// maxInt64Value is math.MaxInt widened once, for the budget comparison
// above on a 32-bit target.
var maxInt64Value int64 = math.MaxInt

// maxTokenBudget is the largest --token-budget that can still trip: the
// saturation bound where int reaches it, MaxInt where it does not.
func maxTokenBudget() int {
	if maxInt64Value >= maxTokenBudgetValue {
		return int(maxTokenBudgetValue)
	}
	return math.MaxInt
}

func parseFlags(argv []string) (*options, error) {
	return parseFlagsMode(argv, true)
}

// parseFlagsMode is parseFlags with the agent-registry side effect under
// the caller's control: configure=false validates everything else (the
// same errors a launch would refuse on) without loading or redefining
// any agent definition.
func defaultOptions() *options {
	return &options{
		bin:            map[string]string{},
		timeout:        defaultTimeout,
		suggestTimeout: defaultTimeout,
		jobs:           1,
		retries:        defaultRetries,
		hotReload:      true,
		stream:         true,
		runsLimit:      defaultRunsLimit,
		keepRuns:       defaultKeepRuns,
		fixLimits:      prompt.DefaultFixLimits(),
	}
}

func parseFlagsMode(argv []string, configureAgents bool) (*options, error) {
	o := defaultOptions()
	o.skipAgentConfigure = !configureAgents
	o.width = terminalWidth()

	cmd, argv := peelSubcommand(argv)
	switch {
	case cmd == "":
		// the default run
	case !slices.Contains(commandNames, cmd):
		return nil, reportUsage("", unknownCommand(cmd))
	default:
		o.command = canonicalCommand(cmd)
	}

	fs, raw := buildFlagSet(o)
	// help, schema, show, and resume peel their one optional/required bare
	// word from either side of the flags (`show --no-color RUN` and `show RUN
	// --no-color` mean the same thing; `help runs --no-color` honors
	// --no-color). Extra bare words are held aside so finishFlags checks them
	// before --help or --version wins.
	switch o.command {
	case "help", "schema", "show", "resume":
		id, rest, extra := peelShowRunExtra(fs, argv)
		switch o.command {
		case "schema":
			if id != "" {
				o.schemaArgs = []string{id}
			}
		case "show":
			o.showRun = id
		case "resume":
			o.resumeRun = id
		}
		o.peeledWord = id
		o.peeledExtra = extra
		argv = rest
	}

	// Report unknown flags ourselves so a close miss can carry a "did you
	// mean" hint, the same shape as an unknown command. The flag package
	// would otherwise print the bare message and the usage screen first.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	expanded := expandAttachedValues(fs, argv)
	if err := swallowedFlag(fs, expanded); err != nil {
		return nil, reportUsage(o.command, err)
	}
	if err := fs.Parse(expanded); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if werr := printHelpScreen(o, fs); werr != nil {
				return nil, errHelpWrite{werr}
			}
			return nil, errHelp
		}
		return nil, reportUsage(o.command, enhanceFlagError(err, o, fs, argv))
	}
	if isFlagSet(fs, "preset") && !raw.help && !raw.showVersion && (o.command == "" || o.command == "review") {
		args, err := presetRunArgs(o, fs)
		if err != nil {
			return nil, reportUsage(o.command, err)
		}
		opts, err := parseFlagsMode(args, configureAgents)
		if err == nil {
			opts.presetArgv = args
		}
		return opts, err
	}
	opts, err := finishFlags(o, fs, raw, expanded)
	if err != nil {
		if errors.Is(err, errHelp) {
			return nil, err // already rendered on stdout; nothing to report
		}
		if _, ok := errors.AsType[errHelpWrite](err); ok {
			return nil, err // run() reports it; do not add a usage pointer
		}
		return nil, reportUsage(o.command, err)
	}
	return opts, nil
}

// raw holds the flag values that need post-processing before they become
// options: repeatable lists, and the shorthands that rewrite other fields.
type rawFlags struct {
	reviews, exclude, agents, bins, dirs listFlag
	agentCmds, paths, fields, split      listFlag
	suggestAgent                         string
	restore                              countedString
	suggest, once, showVersion, help     bool
}

// buildFlagSet registers every flag. It is separate from parsing so a test can
// enumerate the flags and compare them against the help screen.
func buildFlagSet(o *options) (*flag.FlagSet, *rawFlags) {
	raw := &rawFlags{}

	fs := flag.NewFlagSet("gauntlet", flag.ContinueOnError)

	alias := func(short, long string, register func(name string)) {
		register(long)
		if short != "" {
			register(short)
		}
	}

	alias("r", "reviews", func(n string) {
		fs.Var(&raw.reviews, n, "reviews and/or sets to run (comma-separated, repeatable); "+
			"repeats add weight, 'suggest' adds suggested picks")
	})
	alias("x", "exclude", func(n string) { fs.Var(&raw.exclude, n, "reviews and/or sets to skip") })
	fs.Var(&raw.paths, "paths", "scope reviews to these files, directories, or globs, "+
		"relative to the reviewed directory (comma-separated, repeatable)")
	fs.Var(&raw.split, "split", "run each pass of a review as N copies at once, each on its own part of "+
		"the tree: REVIEW=N (comma-separated, repeatable)")
	alias("s", "suggest", func(n string) {
		fs.BoolVar(&raw.suggest, n, false, "pick relevant reviews, beside any named with --reviews")
	})
	fs.StringVar(&raw.suggestAgent, "suggest-agent", evidence.AgentName,
		"agent to run the suggest step, or 'gauntlet' to pick from file signals instead")
	fs.Var(durationFlag{d: &o.suggestTimeout}, "suggest-timeout",
		fmt.Sprintf("timeout for the suggest step (default %dm)", int(defaultTimeout/time.Minute)))
	fs.StringVar(&o.appendInstruction, "append", "", "append an instruction to every review prompt")
	fs.StringVar(&o.promptDir, "prompt-dir", "", "directory of *-review.md files (default: the bundled set)")

	alias("a", "agents", func(n string) {
		fs.Var(&raw.agents, n, "agent CLIs, optionally agent:model@effort; 'mixed' (also 'all' or 'random') means installed agents eligible for auto-detection")
	})
	fs.Var(&raw.bins, "bin", "run an agent from a specific executable, TOOL=PATH (repeatable)")
	fs.Var(&raw.agentCmds, "agent-cmd", "define an agent: NAME=ARGV with a {prompt} placeholder (repeatable)")

	fs.StringVar(&o.preset, "preset", "", "start from a saved dashboard preset")
	alias("C", "dir", func(n string) { fs.StringVar(&o.dir, n, ".", "directory to review") })
	fs.Var(&raw.dirs, "dirs", "review several directories in parallel, each with its own --jobs pool (repeatable, comma-separated)")
	// The name the Python tool used. Scripts that pass it keep working, but it
	// takes a comma-separated list here rather than space-separated arguments.
	fs.Var(&raw.dirs, "target-dirs", "alias of --dirs")
	alias("t", "timeout", func(n string) {
		fs.Var(durationFlag{d: &o.timeout}, n,
			fmt.Sprintf("per-review timeout (default %dm)", int(defaultTimeout/time.Minute)))
	})
	fs.Var(durationFlag{d: &o.runtime, allowZero: true}, "runtime", "elapsed-time budget for the whole run (0 = unlimited)")
	intVar(fs, &o.tokenBudget, "token-budget", 0,
		"stop starting reviews once the run's agents have reported this many tokens in total (0 = unlimited)")
	fs.StringVar(&o.usageCmd, "usage-cmd", "",
		"command printing the percentage of the provider's usage window already spent, for --usage-limit")
	fs.Func("usage-limit", "stop starting reviews at this percentage of the provider's usage window, per --usage-cmd (0 = unlimited)", func(v string) error {
		n, err := parseUsageLimit(v)
		if err != nil {
			return err
		}
		o.usageLimit = n
		o.usageLimitSet = true
		return nil
	})
	alias("j", "jobs", func(n string) {
		intVar(fs, &o.jobs, n, 1, "reviews to run at once per directory; >1 gives each its own git worktree and merges back")
	})
	intVar(fs, &o.retries, "retries", defaultRetries, "reruns of a failed review on the same agent from the same tree, waiting longer each time (0 = none)")
	alias("n", "max-loops", func(n string) { intVar(fs, &o.maxLoops, n, 0, "stop after N loops (0 = unlimited)") })
	intVar(fs, &o.maxReviews, "max-reviews", 0, "cap reviews per loop, cut after the seeded shuffle; "+
		"a repeated review fills one slot per listing (0 = unlimited)")
	fs.Func("seed", "RNG seed for review order and agent picks; recorded in the journal (0 = random)", func(v string) error {
		n, err := parseSeed(v)
		if err != nil {
			return errors.New("must be a nonnegative integer (decimal or 0x hex)")
		}
		o.seed = n
		return nil
	})
	alias("1", "once", func(n string) { fs.BoolVar(&raw.once, n, false, "run a single loop and exit") })
	alias("c", "commit", func(n string) {
		fs.BoolVar(&o.commit, n, false, "commit after each sequential review or after parallel lanes drain")
	})
	alias("p", "push", func(n string) {
		fs.BoolVar(&o.push, n, false, "commit and push after each sequential review or after parallel lanes drain")
	})
	fs.StringVar(&o.jobsTarget, "jobs-target", "", "land parallel reviews on BRANCH (HEAD pins the starting branch)")
	fs.StringVar(&o.mergeInto, "merge-into", "",
		"after each loop, merge this branch's committed work into BRANCH")
	fs.BoolVar(&o.stackedPRs, "stacked-prs", false,
		"run reviews sequentially in an isolated worktree and open a linear PR stack; -n starts a new stack from the previous tip")
	fs.StringVar(&o.prBase, "pr-base", "",
		"remote base branch fetched for --stacked-prs (default: current branch name)")
	fs.StringVar(&o.pushRemote, "push-remote", "origin",
		"Git remote that receives --stacked-prs branches")
	fs.BoolVar(&o.resolveConflicts, "resolve-conflicts", true,
		"hand a review branch that will not merge, or an upstream a --yolo push cannot rebase onto, to an agent to resolve "+
			"(--resolve-conflicts=false keeps it for a human; --yolo forces it on)")
	fs.BoolVar(&o.noSandbox, "no-sandbox", false, "disable kernel filesystem write confinement for trusted runs")
	fs.Func("sandbox-write", "allow writes under an additional existing directory (repeatable)", func(v string) error {
		if strings.TrimSpace(v) == "" {
			return errors.New("directory must not be empty")
		}
		o.sandboxWrite = append(o.sandboxWrite, v)
		return nil
	})
	fs.BoolVar(&o.yolo, "yolo", false, "drop the caution rules: bigger, more ambitious changes")
	intVar(fs, &o.fixLimits.Fixes, "max-fixes", prompt.DefaultMaxFixes, "distinct issues one review may fix (0 = unlimited)")
	intVar(fs, &o.fixLimits.Lines, "max-fix-lines", prompt.DefaultMaxFixLines, "skip a fix that would change more than N lines in one file (0 = unlimited)")
	alias("y", "yes", func(n string) { fs.BoolVar(&o.yes, n, false, "answer yes to confirmation prompts") })
	fs.BoolVar(&o.semcode, "semcode", false, "build a semcode index before the loop")
	fs.BoolVar(&o.continueSessions, "continue-sessions", false, "resume each agent's session between reviews")
	intVar(fs, &o.keepRuns, "keep-runs", defaultKeepRuns,
		"how many run journals to keep in the state root; older ones move to pruned/ at the end of a run (0 = keep all)")

	alias("l", "list", func(n string) { fs.BoolVar(&o.list, n, false, "list available reviews and sets, then exit") })
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the planned schedule, then exit")
	fs.StringVar(&o.showPrompt, "show-prompt", "", "print the composed prompt for one review, then exit")
	fs.StringVar(&o.logFile, "log", "", "also write all output to FILE")
	alias("q", "quiet", func(n string) { fs.BoolVar(&o.quiet, n, false, "discard agent output") })
	fs.BoolVar(&o.raw, "raw", false, "echo agent output without normalization; keep sanitization, truncation, and secret redaction")
	fs.BoolVar(&o.openCodeDB, "opencode-db", false, "read opencode's SQLite session store for its token counts (the driver is in a default build)")
	fs.BoolVar(&o.stream, "stream", true, "ask agents for machine-readable output where supported: live token counts and reasoning (--stream=false to disable)")
	fs.BoolVar(&o.tui, "tui", false, "live dashboard")
	fs.BoolVar(&o.noColor, "no-color", false, "disable color")

	fs.BoolVar(&o.hotReload, "hot-reload", true, "reload automatically when this binary is replaced")
	fs.BoolVar(&o.autoUpdate, "auto-update", false, "check for new releases during the run and install them")
	fs.StringVar(&o.updateRepo, "update-repo", selfupdate.DefaultRepo, "GitHub repo to fetch releases from")
	fs.BoolVar(&o.checkOnly, "check", false, "update: report the latest release without installing")
	alias("V", "version", func(n string) { fs.BoolVar(&raw.showVersion, n, false, "print the version and exit") })
	alias("h", "help", func(n string) { fs.BoolVar(&raw.help, n, false, "show this help and exit") })
	alias("o", "output", func(n string) {
		fs.StringVar(&o.output, n, "auto",
			"output format: auto, text, or json (auto stays text, including when piped)")
	})
	fs.BoolVar(&o.json, "json", false, "alias of --output json")
	intVar(fs, &o.runsLimit, "limit", defaultRunsLimit, "runs: how many entries to list")
	intVar(fs, &o.runsOffset, "offset", 0, "runs: skip this many newest entries before the page")
	raw.restore.dst = &o.restoreRun
	fs.Var(&raw.restore, "restore", "runs: put a pruned run back in the listing by run id")
	fs.Var(&raw.fields, "fields", "runs: keep these fields of each run when the output is JSON")
	intVar(fs, &o.webPort, "port", 0, "web: listen port (0 = pick a free port)")
	fs.StringVar(&o.webHost, "host", "127.0.0.1", "web: bind address, one concrete IP")
	fs.BoolVar(&o.webNoOpen, "no-open", false, "web: do not open the browser on startup")

	return fs, raw
}

// configureAgents loads the agent definitions for a run: the user's file
// first, then the --agent-cmd definitions on the command line, which win.
func configureAgents(o *options, fs *flag.FlagSet, agentCmds listFlag) error {
	if path := agent.CustomFilePath(); path != "" {
		if err := agent.LoadCustomFile(path); err != nil {
			return err
		}
	}
	// A repeated --agent-cmd with a different definition is a typo, not a
	// choice: the last one would silently win, which is how --bin came to
	// refuse its own duplicates. The file loaded above is still overridden on
	// purpose (the command line wins for its run), so this counts only what
	// the command line itself said. Checking every entry before registering
	// any also keeps a bad list from half-defining agents.
	type namedDef struct {
		raw  string
		def  agent.Custom
		name string
	}
	if isFlagSet(fs, "agent-cmd") && len(agentCmds) == 0 {
		return errors.New("--agent-cmd is empty: want NAME=ARGV")
	}
	defs := make([]namedDef, 0, len(agentCmds))
	cmdDefs := map[string]string{}
	for _, c := range agentCmds {
		name, def, err := agent.ParseAgentCmd(c)
		if err != nil {
			return fmt.Errorf("--agent-cmd %s: %w", c, err)
		}
		// The duplicate key is agent.foldName's spelling (NFC, lowercase,
		// NFC again; ParseAgentCmd already composed the name). Bare
		// ToLower keyed "T" plus a combining diaeresis apart from the
		// composed lowercase "ẗ", so one name given twice slipped past
		// and the last definition silently won.
		key := fuzzy.NFC(strings.ToLower(name))
		if prev, dup := cmdDefs[key]; dup && prev != c {
			return fmt.Errorf("--agent-cmd given twice for %s: %s and %s", name, prev, c)
		}
		cmdDefs[key] = c
		defs = append(defs, namedDef{raw: c, def: def, name: name})
	}
	for _, d := range defs {
		// Whatever the file and the shipped definitions already say about this
		// name, the command line says something else and that is what runs.
		// Replace is one locked assignment: a concurrent lookup sees the old
		// definition or the new one, never a gap between unregister and
		// register. A built-in tool is not a definition and is not in the
		// registry, so Replace still refuses to rename it.
		if err := agent.ReplaceCustom(d.name, d.def); err != nil {
			return fmt.Errorf("--agent-cmd %s: %w", d.raw, err)
		}
	}
	// The flag gates the reader, not only its capability check: without it
	// the store stays closed and opencode reports no tokens, exactly as a
	// build without the sqlite tag refuses the flag instead of measuring
	// nothing.
	if !enableOpenCodeDB(o.openCodeDB) && o.openCodeDB {
		return errors.New("--opencode-db needs a build with -tags sqlite")
	}
	// A definition may say where its agent keeps transcripts, which is what
	// gives a non-built-in agent live token counts.
	for _, name := range agent.CustomNames() {
		def, ok := agent.CustomDef(name)
		if !ok || def.Usage == nil {
			continue
		}
		if err := registerTranscript(name, def.Usage); err != nil {
			return err
		}
	}
	return nil
}

// resolveUsage checks the --usage-cmd/--usage-limit pair and splits the
// command into the argv the probe runs.
func resolveUsage(o *options, fs *flag.FlagSet) error {
	if isFlagSet(fs, "usage-cmd") && strings.TrimSpace(o.usageCmd) == "" {
		return errUsageCmdBlank
	}
	// ParseFloat accepts "NaN" and the infinities as valid floats. Every
	// comparison against NaN is false, so the range check below cannot see
	// it, and neither can the runner's `pct < limit`: a NaN limit reads as
	// "at or past" on the first check and ends the run. The probe already
	// rejects these; the flag has to as well. Checked before the pairing rule
	// so an out-of-range value is reported on its own.
	if o.usageLimitSet && (math.IsNaN(o.usageLimit) || math.IsInf(o.usageLimit, 0) ||
		o.usageLimit < 0 || o.usageLimit > maxUsageLimit) {
		return fmt.Errorf("--usage-limit %g: want a percentage between 0 and %d", o.usageLimit, maxUsageLimit)
	}
	// Either flag alone is a misconfiguration worth refusing rather than
	// silently ignoring: a limit with no probe never trips, and a probe with
	// no limit spawns a process per review to no effect. Presence is whether
	// the flag was set, not whether the parsed float is 0: an explicit
	// --usage-limit 0 is paired and unlimited at the runner, as the help
	// states, and a value that underflows to 0 in float64 (2e-324) is still
	// the limit the operator wrote.
	if (o.usageCmd == "") != !o.usageLimitSet {
		if o.usageCmd == "" {
			return errors.New("--usage-limit requires --usage-cmd: the two are used together")
		}
		return errors.New("--usage-cmd requires --usage-limit: the two are used together")
	}
	if o.usageCmd != "" {
		// The command is split on whitespace and executed directly, so a
		// value made only of whitespace splits into no argv at all. The
		// pairing check above compares the raw string and cannot see that:
		// `--usage-cmd " " --usage-limit 80` passed it and left the run with
		// a limit that could never trip, because there was no probe to run,
		// the exact half-configured state that check exists to refuse.
		o.usageArgv = strings.Fields(o.usageCmd)
		if len(o.usageArgv) == 0 {
			return errUsageCmdBlank
		}
		// The probe's first word has to name something runnable, checked here
		// with the same resolution the probe itself gets at run time
		// (runx.LookPath over the absolute-only PATH), so this cannot disagree
		// with it. The runner fails open on a probe that will not run, which is
		// right for a probe that breaks mid-run and wrong for one that never
		// could: a typo there left the run enforcing no limit at all, reported
		// by a single line that scrolls past under the agent output, while the
		// operator believed the ceiling was in force. --bin refuses an
		// unresolvable path for the same reason.
		if runx.LookPath(o.usageArgv[0]) == "" {
			return fmt.Errorf("--usage-cmd: not an executable: %s", o.usageArgv[0])
		}
	}
	return nil
}

// validateOutput resolves --output and --json. An explicit format wins.
// auto stays text, including when the output is a pipe. --json is the json
// value of --output, and the two disagree only when both name a format.
func validateOutput(o *options, fs *flag.FlagSet) error {
	switch o.output {
	case "auto", "text", "json":
	default:
		return fmt.Errorf("--output %q: want auto, text, or json", o.output)
	}
	if o.json && isFlagSet(fs, "output", "o") && o.output != "json" {
		return fmt.Errorf("--json conflicts with --output %s", o.output)
	}
	if o.json || o.output == "json" {
		o.output = "json"
		o.json = true
	}
	return nil
}

// finishFlags turns parsed values into validated options.
func finishFlags(o *options, fs *flag.FlagSet, raw *rawFlags, expanded []string) (*options, error) {
	reviews, exclude, agents := raw.reviews, raw.exclude, raw.agents
	bins, dirs, agentCmds := raw.bins, raw.dirs, raw.agentCmds
	suggestAgent, suggest, once, showVersion := raw.suggestAgent, raw.suggest, raw.once, raw.showVersion
	// --yolo always resolves conflicts: it already answers yes for the
	// operator, and a run that cannot push piles up work nobody sees.
	forcedResolve := o.yolo && !o.resolveConflicts
	o.resolveConflicts = o.resolveConflicts || o.yolo

	// Help wins over every other flag and validation: an explicitly requested
	// screen belongs on stdout, where redirection and pipes can capture it.
	// The `help` word is the same request, and is parsed rather than handled
	// before flags so `gauntlet --no-color help` still honors --no-color.
	//
	// A word after it names the topic, whose own short screen is printed
	// (see helpCommand). An unknown one is refused rather than swallowed: reading
	// `gauntlet helo runs` as a plain `gauntlet help` exits 0 over a page of
	// flags and reports success for a request it never answered.
	//
	// The leftovers are walked as flags, not read as topic words. The flag
	// package stops at the first positional, so `help runs --limit 5` leaves
	// ["--limit" "5"] behind it, and both the flag and its value were parsed
	// and honored before the screen was asked for. Reading them as topics
	// refused a request the screen answers -- "no help topic: \"--limit\"",
	// then "no help topic: \"5\"" -- and made --help the one flag whose
	// presence turned a trailing flag into an error.
	//
	// show, resume, and schema peel their one word before Parse, so a word
	// typed before --help (the run id) is not in those leftovers, and an
	// extra word after it is held aside too. Both were positionals on the
	// command line, so both get the topic rule the leftovers get.
	if raw.help || o.command == "help" {
		if err := checkHelpTopics(fs); err != nil {
			return nil, err
		}
		if o.peeledWord != "" {
			if err := helpTopic(o.peeledWord); err != nil {
				return nil, err
			}
		}
		if len(o.peeledExtra) > 0 {
			if err := helpTopic(o.peeledExtra[0]); err != nil {
				return nil, err
			}
			if o.command == "help" {
				return nil, fmt.Errorf("unexpected argument: %q (help takes at most one topic)", o.peeledExtra[0])
			}
		}
		if werr := printHelpScreen(o, fs); werr != nil {
			return nil, errHelpWrite{werr}
		}
		return nil, errHelp
	}

	// schema takes one optional command path. Every other command takes none:
	// a leftover word is the subcommand that a non-global flag hid.
	// show, resume, and schema peel their word and any extra before Parse,
	// so a leftover the flag package never saw is held aside instead; a
	// --version deep in the same argv is held to the same rule, which is
	// why this runs before it wins below.
	if len(o.peeledExtra) > 0 {
		return nil, misplacedArgument(o, fs, o.peeledExtra[0], "")
	}
	if fs.NArg() > 0 {
		return nil, misplacedArgument(o, fs, fs.Arg(0), precedingBoolFlag(fs, expanded))
	}
	if showVersion {
		// The peeled word was a positional before --version too:
		// `show RUN --version` carries the same stray argument a
		// non-peeling command refuses, and `--version RUN` reaches
		// here with it as the peeled word of show. Only --version
		// with no peeled word (or the version word itself) prints.
		if o.peeledWord != "" {
			return nil, misplacedArgument(o, fs, o.peeledWord, "")
		}
		o.command = "version"
	}
	if err := validateOutput(o, fs); err != nil {
		return nil, err
	}

	// Version and schema win over scoping, as help does above: neither reads
	// the state root. Otherwise a flag that belongs to one subcommand must
	// not be swallowed silently by another: `gauntlet --limit 5` would
	// otherwise start an unlimited run while pretending to honor it.
	if o.command != "version" && o.command != "schema" {
		for _, req := range []struct{ flag, cmd string }{
			{"check", "update"},
			{"limit", "runs"},
			{"offset", "runs"},
			{"restore", "runs"},
			{"fields", "runs"},
			{"port", "web"},
			{"host", "web"},
			{"no-open", "web"},
		} {
			if isFlagSet(fs, req.flag) && o.command != req.cmd {
				return nil, fmt.Errorf("--%s requires 'gauntlet %s'", req.flag, req.cmd)
			}
		}
		if o.command == "runs" {
			// A second --restore is a mistake, not a choice: the last one would win
			// and the id the first named would be restored by nobody. The rule
			// --bin and --agent-cmd hold themselves to, for the same reason.
			if raw.restore.n > 1 {
				return nil, errors.New("--restore given more than once: want one run id")
			}
			// An empty --restore is a named restore of nothing: cmdRuns dispatches
			// on restoreRun != "", so --restore= would silently list instead of
			// restoring, the opposite of what was asked for.
			// --restore replaces the listing, so a page or a field projection has
			// nothing to apply to. Leaving them set would validate the names and
			// then print the restore document as if the projection had happened.
			if isFlagSet(fs, "restore") {
				o.restoreRun = strings.TrimSpace(o.restoreRun)
				if o.restoreRun == "" {
					return nil, errors.New("--restore is empty: want one run id")
				}
				for _, f := range []string{"fields", "offset", "limit"} {
					if isFlagSet(fs, f) {
						return nil, fmt.Errorf("--%s does not apply with --restore", f)
					}
				}
			}
			if isFlagSet(fs, "fields") {
				if !o.wantsJSON() {
					return nil, errors.New("--fields requires --json or --output json")
				}
				if len(raw.fields) == 0 {
					return nil, errors.New("--fields is empty")
				}
				if err := checkSummaryFields(raw.fields); err != nil {
					return nil, err
				}
				o.fields = append([]string(nil), raw.fields...)
			}
		}
	}
	if err := rejectStrayFlags(o, fs, raw.showVersion); err != nil {
		return nil, err
	}
	// Last, so every flag still has its own say: an unknown one has already
	// been reported by Parse, and one that belongs to another subcommand by
	// the checks above. What is left is the flagless request itself.
	if o.command == "show" && o.showRun == "" {
		return nil, errors.New("show needs a run id (see: gauntlet runs)")
	}
	if o.command == "version" || o.command == "schema" {
		if err := validateLog(o, fs); err != nil {
			return nil, err
		}
		return o, nil
	}

	// The state root, validated by the resolver every later read goes
	// through rather than by a second copy of the rule here. gauntlethome
	// already knows what "usable" means (GAUNTLET_HOME expanding to a real or
	// not-yet-existing directory), so asking it is the only way the refusal
	// below and the root a run then writes to are the same question. A value
	// the resolver cannot use is a usage error: it names the directory
	// refusing it, because a mistyped variable must not read as a working
	// setup that quietly journals somewhere else.
	if err := checkStateHome(); err != nil {
		return nil, err
	}

	if o.usesAgents() && !o.skipAgentConfigure {
		if err := configureAgents(o, fs, agentCmds); err != nil {
			return nil, err
		}
	}

	if err := resolveUsage(o, fs); err != nil {
		return nil, err
	}

	if isFlagSet(fs, "bin") && len(bins) == 0 {
		return nil, errors.New("--bin is empty: want TOOL=PATH")
	}
	for _, b := range bins {
		tool, path, err := agent.ParseBin(b)
		if err != nil {
			return nil, fmt.Errorf("--bin %s: %w", b, err)
		}
		if prev, dup := o.bin[tool]; dup && prev != path {
			return nil, fmt.Errorf("--bin given twice for %s: %s and %s", tool, prev, path)
		}
		o.bin[tool] = path
	}
	if isFlagSet(fs, "agents", "a") && len(agents) == 0 {
		return nil, errors.New("--agents is empty")
	}
	if len(agents) > 0 {
		specs, err := agent.ParseSpecs(strings.Join(agents, ","))
		if err != nil {
			return nil, fmt.Errorf("--agents: %w", err)
		}
		o.agents = specs
	}
	suggestAgent = strings.TrimSpace(suggestAgent)
	if isFlagSet(fs, "suggest-agent") && suggestAgent == "" {
		return nil, errors.New("--suggest-agent is empty")
	}
	if fuzzy.FoldKey(suggestAgent) == evidence.AgentName {
		// Not an agent: gauntlet itself, reading the tree for signals.
		o.suggestAgent = &agent.Spec{Tool: evidence.AgentName}
	} else if suggestAgent != "" {
		specs, err := agent.ParseSpecs(suggestAgent)
		if unknown, ok := errors.AsType[agent.UnknownToolError](err); ok {
			return nil, fmt.Errorf("--suggest-agent: %s", unknown.Describe(evidence.AgentName+" for file signals with no agent"))
		}
		if err != nil {
			return nil, fmt.Errorf("--suggest-agent: %w", err)
		}
		if len(specs) != 1 {
			return nil, errors.New("--suggest-agent takes exactly one agent (tool, tool:model, or tool:model@effort)")
		}
		o.suggestAgent = &specs[0]
	}

	// An omitted --reviews means all. An explicit empty value (--reviews '')
	// must not silently expand to everything: that is how a script wipes a
	// repo by accident.
	o.reviewsSet = isFlagSet(fs, "reviews", "r")
	o.reviews = strings.Join(reviews, ",")
	if isFlagSet(fs, "exclude", "x") && len(exclude) == 0 {
		return nil, errors.New("--exclude is empty")
	}
	o.exclude = strings.Join(exclude, ",")
	o.dirs = dirs

	// An omitted --paths means the whole tree. An explicit empty one would
	// silently mean the same thing, the opposite of the narrowing whoever
	// typed it asked for: refuse it, in the spirit of --reviews ''.
	if isFlagSet(fs, "paths") && len(raw.paths) == 0 {
		return nil, errors.New("--paths is empty: name at least one file, directory, or glob, or drop the flag")
	}
	// Each entry is pasted into the review prompt as an instruction, so one
	// carrying a line break or a backtick is prompt text, not a path. Refuse it
	// here, where the operator can see which entry it was, rather than
	// rewriting it into the prompt behind a scope block that reads narrower
	// than what was asked for.
	for _, p := range raw.paths {
		if !prompt.PathEntrySafe(p) {
			return nil, fmt.Errorf("invalid --paths entry %q: name a file, directory, or glob "+
				"inside the reviewed directory, with no line break, no backtick, and at most %d characters",
				p, prompt.PathEntryMax)
		}
	}
	o.paths = raw.paths

	// --append is pasted into every review prompt, so an unbounded value is an
	// unbounded prompt resent once per review. Refuse it here, where the
	// operator can shorten it, rather than dispatching it.
	if isFlagSet(fs, "append") && strings.TrimSpace(o.appendInstruction) == "" {
		return nil, errors.New("--append is empty")
	}
	if len(o.appendInstruction) > prompt.AppendInstructionMax {
		return nil, fmt.Errorf("--append is %d bytes, over the %d-byte cap: "+
			"shorten it, or put a longer brief in a project prompt",
			len(o.appendInstruction), prompt.AppendInstructionMax)
	}

	// "suggest" is a request, not a review name: it can arrive as --suggest or
	// inside --reviews, and either way the rest of the list survives it.
	o.suggest = suggest
	declined := isFlagSet(fs, "suggest", "s") && !suggest
	if named := splitNames(o.reviews); slices.Contains(named, prompt.Suggest) {
		if declined {
			return nil, errors.New("--reviews suggest conflicts with --suggest=false")
		}
		o.suggest = true
		kept := make([]string, 0, len(named))
		for _, n := range named {
			if n != prompt.Suggest {
				kept = append(kept, n)
			}
		}
		o.reviews = strings.Join(kept, ",")
		o.reviewsSet = len(kept) > 0
	}
	// Naming who suggests also asks for a suggestion: alone it did nothing, and a run silently kept the full schedule.
	if isFlagSet(fs, "suggest-agent") {
		if declined {
			return nil, errors.New("--suggest-agent conflicts with --suggest=false")
		}
		o.suggest = true
	}
	if isFlagSet(fs, "suggest-timeout") && !o.suggest {
		return nil, errors.New("--suggest-timeout requires --suggest")
	}
	if slices.Contains(splitNames(o.exclude), prompt.Suggest) {
		return nil, fmt.Errorf("%q is not a review name; it cannot be excluded", prompt.Suggest)
	}

	if once {
		if isFlagSet(fs, "max-loops", "n") {
			return nil, errors.New("--once conflicts with --max-loops")
		}
		o.maxLoops = 1
	}
	for _, bound := range []struct {
		name string
		val  int
	}{
		{"--max-loops", o.maxLoops},
		{"--max-reviews", o.maxReviews},
		{"--max-fixes", o.fixLimits.Fixes},
		{"--max-fix-lines", o.fixLimits.Lines},
		{"--keep-runs", o.keepRuns},
		{"--token-budget", o.tokenBudget},
	} {
		if bound.val < 0 {
			return nil, fmt.Errorf("%s must be >= 0", bound.name)
		}
	}
	if o.yolo && isFlagSet(fs, "max-fixes", "max-fix-lines") {
		return nil, errors.New("--max-fixes and --max-fix-lines conflict with --yolo, which drops both limits")
	}
	if o.quiet && o.raw {
		return nil, errors.New("--quiet conflicts with --raw")
	}
	if o.noSandbox && len(o.sandboxWrite) > 0 {
		return nil, errors.New("--sandbox-write conflicts with --no-sandbox")
	}
	if cap := maxTokenBudget(); o.tokenBudget > cap {
		fmt.Fprintf(os.Stderr, "Warning: --token-budget %d is above the cap; using %d\n", o.tokenBudget, cap)
		o.tokenBudget = cap
	}
	if o.push {
		if isFlagSet(fs, "commit", "c") && !o.commit {
			return nil, errors.New("--push conflicts with --commit=false: only committed work is pushed")
		}
		o.commit = true
	}
	if forcedResolve {
		fmt.Fprintln(os.Stderr, "Warning: --yolo always resolves conflicts; ignoring --resolve-conflicts=false")
	}
	if o.jobs < 1 {
		return nil, errors.New("--jobs must be >= 1")
	}
	if o.jobs > maxJobs {
		return nil, fmt.Errorf("--jobs %d exceeds the maximum of %d lanes", o.jobs, maxJobs)
	}
	if o.retries < 0 {
		return nil, errors.New("--retries must be >= 0")
	}
	if o.retries > maxRetries {
		// Clamped, not refused: a larger historic count keeps running, at the bound.
		fmt.Fprintf(os.Stderr, "Warning: --retries %d is above the cap; using %d\n", o.retries, maxRetries)
		o.retries = maxRetries
	}
	if err := parseSplit(o, fs, raw.split); err != nil {
		return nil, err
	}
	if o.continueSessions && (o.jobs > 1 || o.stackedPRs) {
		return nil, errors.New("--continue-sessions cannot be used with --jobs > 1 or --stacked-prs: isolated reviews require fresh agent sessions")
	}
	if err := trimFlag(fs, &o.dir, "dir", "C"); err != nil {
		return nil, err
	}
	if err := trimFlag(fs, &o.pushRemote, "push-remote"); err != nil {
		return nil, err
	}
	if isFlagSet(fs, "update-repo") && strings.TrimSpace(o.updateRepo) == "" {
		return nil, errors.New("--update-repo is empty: want owner/repo")
	}
	repo, err := selfupdate.ParseRepo(o.updateRepo)
	if err != nil {
		return nil, fmt.Errorf("--update-repo: %w", err)
	}
	o.updateRepo = repo
	if isFlagSet(fs, "update-repo") && o.command != "update" && !o.autoUpdate {
		return nil, errors.New("--update-repo requires --auto-update, or 'gauntlet update'")
	}
	if isFlagSet(fs, "dirs", "target-dirs") && len(dirs) == 0 {
		return nil, errors.New("--dirs is empty")
	}
	for _, tf := range []struct {
		dst  *string
		name string
	}{
		{&o.mergeInto, "merge-into"},
		{&o.prBase, "pr-base"},
		{&o.showPrompt, "show-prompt"},
		{&o.jobsTarget, "jobs-target"},
	} {
		if err := trimFlag(fs, tf.dst, tf.name); err != nil {
			return nil, err
		}
	}
	if o.jobsTarget != "" {
		if o.jobs <= 1 || o.stackedPRs {
			return nil, errors.New("--jobs-target requires --jobs > 1 without --stacked-prs")
		}
		if o.mergeInto != "" {
			return nil, errors.New("--jobs-target conflicts with --merge-into")
		}
	}
	if o.stackedPRs {
		if o.commit || o.push {
			return nil, errors.New("--stacked-prs owns its commits and pushes; drop --commit/--push")
		}
		if o.mergeInto != "" {
			return nil, errors.New("--stacked-prs creates unmerged PRs and conflicts with --merge-into")
		}
		if o.jobs > 1 {
			fmt.Fprintf(os.Stderr, "Warning: --stacked-prs runs one review at a time; ignoring --jobs %d\n", o.jobs)
		}
		o.jobs = 1
		// Default stacked is one pass. An explicit --max-loops (0 = unlimited)
		// continues from the last pushed tip, reusing a retained checkout or
		// cutting a new worktree after a fully published pass.
		if !isFlagSet(fs, "max-loops", "n") && !once {
			o.maxLoops = 1
		}
		if !gitx.Available() {
			return nil, errors.New("--stacked-prs needs git")
		}
	} else {
		if isFlagSet(fs, "pr-base") {
			return nil, errors.New("--pr-base requires --stacked-prs")
		}
		if isFlagSet(fs, "push-remote") {
			return nil, errors.New("--push-remote requires --stacked-prs")
		}
	}
	if o.mergeInto != "" {
		// Only committed work can be merged, so the flag that produces the
		// commits is not optional here: without it the merge would report a
		// success that moved nothing the reviews wrote.
		if !o.commit {
			return nil, errors.New("--merge-into needs --commit (or --push): only committed work merges")
		}
		if !gitx.Available() {
			return nil, errors.New("--merge-into needs git")
		}
	}
	if o.jobs > 1 && !gitx.Available() {
		return nil, errors.New("--jobs > 1 needs git: each review runs in its own worktree")
	}
	if len(o.dirs) > 0 && isFlagSet(fs, "dir", "C") {
		return nil, errors.New("--dirs conflicts with --dir")
	}
	// Zero or negative would crash the index reader or report runs that exist
	// as absent. The offset is added to the limit before the index is read,
	// so a sum that does not fit in an int is a bad flag rather than a wrap.
	if o.runsLimit < 1 {
		return nil, errors.New("--limit must be >= 1")
	}
	if o.runsOffset < 0 {
		return nil, errors.New("--offset must be >= 0")
	}
	if o.runsOffset > math.MaxInt-o.runsLimit {
		return nil, errors.New("--offset is too large")
	}
	if o.webPort < 0 || o.webPort > 65535 {
		return nil, errors.New("--port must be between 0 and 65535")
	}
	// One concrete loopback address, never a wildcard, a name, or a LAN
	// address: the web server launches runs, and its documented surface is
	// this machine only. Widening the bind is a reviewed change, not a flag.
	o.webHost = strings.TrimSpace(o.webHost)
	if ip := net.ParseIP(o.webHost); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("--host must be one concrete IP address (loopback only: 127.0.0.1 or ::1)")
	}

	// Checked in declaration order, not map order, so the error names the
	// conflicting modes the same way every time.
	modes := []struct {
		name string
		on   bool
	}{
		{"--list", o.list},
		{"--dry-run", o.dryRun},
		{"--show-prompt", o.showPrompt != ""},
	}
	var active []string
	for _, m := range modes {
		if m.on {
			active = append(active, m.name)
		}
	}
	if len(active) > 1 {
		return nil, fmt.Errorf("%s are mutually exclusive", strings.Join(active, " and "))
	}
	if o.tui && len(active) > 0 {
		return nil, fmt.Errorf("--tui conflicts with %s", active[0])
	}
	if o.tui && o.wantsJSON() {
		return nil, errors.New("--tui conflicts with --output json")
	}
	if o.tui && ui.NoTUI() {
		return nil, flaggedError{
			error: errors.New("--tui was asked for, but GAUNTLET_TUI turns the alt-screen dashboard off: a screen reader reads a repainted grid as fragments, not a document. Drop --tui (or unset GAUNTLET_TUI) for plain log output"),
			kind:  "tty_required",
			hint:  "Drop --tui for plain log output, or unset GAUNTLET_TUI.",
		}
	}
	if o.tui && (!term.IsTerminal(int(os.Stdout.Fd())) || !stdinIsTerminal()) {
		// Both, the same gate cmdPick applies. A dashboard reads keys from
		// stdin, so a redirected one hands it EOF and the run quits on the
		// first tick: the reviews in flight die with nothing said on the way
		// out, which is the opposite of what --tui was asked for.
		return nil, flaggedError{
			error: errors.New("--tui needs a terminal on stdin and stdout; drop it to get plain log output"),
			kind:  "tty_required",
			hint:  "Drop --tui for plain log output.",
		}
	}
	if o.list {
		// Nothing is executed in list mode, so a commit step would be a lie.
		o.commit, o.push = false, false
	}
	if err := resolveSandboxWrites(o); err != nil {
		return nil, err
	}
	if isFlagSet(fs, "prompt-dir") {
		if err := trimFlag(fs, &o.promptDir, "prompt-dir"); err != nil {
			return nil, err
		}
		expanded, err := gauntlethome.ExpandPath(o.promptDir)
		if err != nil {
			return nil, fmt.Errorf("--prompt-dir: %w", err)
		}
		// A path that is not there is as much a bad flag value as one that is
		// there and is a file, so the missing half gets the same usage report
		// as the wrong-type half. Letting discovery find it instead would
		// report the two mistakes a user can make with one flag differently,
		// and the missing one without one.
		fi, err := os.Stat(expanded)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("--prompt-dir %s: no such directory", expanded)
		case err != nil:
			return nil, fmt.Errorf("--prompt-dir %s: %w", expanded, err)
		case !fi.IsDir():
			return nil, fmt.Errorf("--prompt-dir %s: not a directory", expanded)
		}
		o.promptDir = expanded
	}
	// Same reasoning for --dir and --dirs: a path that is not a directory is
	// a flag value the parser refuses, so it is reported here rather than
	// from the run path, which prints the message without the pointer.
	resolved, err := resolveDirs(o)
	if err != nil {
		return nil, err
	}
	o.resolvedDirs = resolved
	if err := validateLog(o, fs); err != nil {
		return nil, err
	}
	return o, nil
}

// checkStateHome refuses a GAUNTLET_HOME the state root cannot be built from.
//
// gauntlethome.Dir is the resolver every reader of the root goes through, so
// the check is made by asking it rather than by re-deriving the rule: a second
// copy of "what counts as usable" is one that answers differently the moment
// either is edited, and a startup that accepts a value the resolver then
// refuses is a mistyped variable that reads as a working setup and journals
// into a fallback directory instead. An unset or whitespace-only value is the
// variable unset and costs nothing to leave to $HOME; anything set is either
// usable now or is a usage error naming what it resolved to.
func checkStateHome() error {
	h := strings.TrimSpace(os.Getenv("GAUNTLET_HOME"))
	if h == "" {
		return nil
	}
	exp, err := gauntlethome.ExpandPath(h)
	if err != nil {
		return fmt.Errorf("GAUNTLET_HOME: %w", err)
	}
	root, ok := gauntlethome.Dir()
	if ok {
		return nil
	}
	if strings.HasPrefix(exp, "~") {
		// ExpandPath expands only "~/..." on purpose, leaving a bare "~" (and
		// another account's "~user") as it was written rather than guessing
		// whose home was meant. The state root has no reading of that: it
		// would resolve to a directory literally named "~" beside the tree
		// under review, so the answer names the spelling that does work.
		return fmt.Errorf("GAUNTLET_HOME %s: write ~%s to mean your home directory, not a directory called %q",
			exp, string(os.PathSeparator), exp)
	}
	// A root that exists and is not a directory is the common mistype, so it
	// gets its own message rather than the catch-all.
	if fi, err := os.Stat(exp); err == nil && !fi.IsDir() {
		return fmt.Errorf("GAUNTLET_HOME %s: not a directory", exp)
	}
	return fmt.Errorf("GAUNTLET_HOME %s: no usable state root; gauntlet would fall back to .gauntlet in the working directory", root)
}

func validateLogPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("--log is empty")
	}
	expanded, err := gauntlethome.ExpandPath(trimmed)
	if err != nil {
		return "", fmt.Errorf("--log: %w", err)
	}
	if fi, err := os.Lstat(expanded); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("--log %s: is a symlink", expanded)
		}
		if fi.IsDir() {
			return "", fmt.Errorf("--log %s: is a directory", expanded)
		}
		if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("--log %s: not a regular file", expanded)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("--log %s: %w", expanded, err)
	} else if fi, err := os.Stat(filepath.Dir(expanded)); errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("--log %s: no such directory: %s", expanded, filepath.Dir(expanded))
	} else if err != nil || !fi.IsDir() {
		// The file not existing yet is the normal case and openLogFile creates
		// it. Its parent existing is not, and the open is the only thing that
		// says so: without this the one --log value no other rejection covers
		// failed after the run had started, as a bare syscall message rather
		// than the usage error every other --log mistake gets.
		if err != nil {
			return "", fmt.Errorf("--log %s: %w", expanded, err)
		}
		return "", fmt.Errorf("--log %s: %s is not a directory", expanded, filepath.Dir(expanded))
	}
	return expanded, nil
}

func validateLog(o *options, fs *flag.FlagSet) error {
	if !isFlagSet(fs, "log") {
		return nil
	}
	expanded, err := validateLogPath(o.logFile)
	if err != nil {
		return err
	}
	o.logFile = expanded
	return nil
}

// usesAgents reports whether this command can launch or inspect agent definitions.
func (o *options) usesAgents() bool {
	return o.command == "" || o.command == "review" || o.command == "pick" || o.command == "doctor"
}

// needsAgents reports whether this invocation has to find a launchable agent
// CLI. --list and --show-prompt only read prompts, so they must work on a
// machine that has not installed one yet; doctor is how you find that out.
// --list --suggest uses the built-in file-signal suggester by default and
// needs a CLI only when an external suggestion agent is explicitly named.
func (o *options) needsAgents() bool {
	if o.showPrompt != "" {
		return false
	}
	return !o.list || (o.suggest && (o.suggestAgent == nil || o.suggestAgent.Tool != evidence.AgentName))
}

// subcommandFlags names the flags each subcommand actually reads, on top of
// the global ones. The default run (no subcommand) is not listed: it reads
// them all.
var subcommandFlags = map[string][]string{
	"pick":   {"C", "dir", "dirs", "target-dirs", "prompt-dir"},
	"doctor": {"agent-cmd", "bin"},
	"update": {"check", "update-repo"},
	"runs":   {"limit", "offset", "restore", "fields"},
	"web":    {"C", "dir", "port", "host", "no-open"},
	"show":   {},
	"resume": {},
	"schema": {},
	// help is handled in finishFlags before stray-flag checks, so extra
	// flags are ignored the way they are after --help. The entry exists so
	// a later check cannot treat `help` as the default run.
	"help": {},
	// The -V flag form keeps its "wins over scoping" reading below; the
	// subcommand word is held to the same discipline as the rest.
	"version": {},
}

// globalFlags are honored no matter the command: help, version, color, the
// output format, and the output tee, which run() wires up before dispatching.
var globalFlags = []string{"h", "help", "V", "version", "log", "no-color", "o", "output", "json"}

// rejectStrayFlags refuses a flag a named subcommand would parse and then
// drop: `gauntlet runs --jobs 4` must fail loudly rather than print its
// table while ignoring the concurrency it was given. The flag is named the
// way it was spelled, so `-j 4` reads as -j.
//
// The -V flag form is exempt: it means "print the version and exit" and wins
// over scoping the way help does, so `gauntlet -V --limit 5` still prints the
// version. The `version` subcommand word gets no such pass.
func rejectStrayFlags(o *options, fs *flag.FlagSet, showVersion bool) error {
	if showVersion {
		return nil
	}
	allowed, known := subcommandFlags[o.command]
	if !known {
		return nil // the default run path reads every flag
	}
	stray := ""
	fs.Visit(func(f *flag.Flag) {
		if stray != "" || slices.Contains(globalFlags, f.Name) || slices.Contains(allowed, f.Name) {
			return
		}
		stray = f.Name
	})
	if stray == "" {
		return nil
	}
	takes := spellFlags(allowed)
	if takes == "" {
		takes = "no flags of its own"
	}
	return fmt.Errorf("%s does not apply to 'gauntlet %s', which takes %s",
		spellFlag(stray), o.command, takes)
}

// trimFlag trims a string flag's value in place and refuses an explicitly
// empty one, so `--dir " "` cannot pass as a directory. Every registered name
// for the flag goes in names, shorthand included, since an explicit value is
// what makes it a request rather than the default.
func trimFlag(fs *flag.FlagSet, dst *string, names ...string) error {
	v := strings.TrimSpace(*dst)
	if v == "" {
		if isFlagSet(fs, names...) {
			return fmt.Errorf("%s is empty", spellFlag(names[0]))
		}
		return nil
	}
	*dst = v
	return nil
}

// resolveSandboxWrites validates a --sandbox-write grant and expands it.
//
// The runner resolves a relative grant against each reviewed worktree, so only
// a path that is already absolute once ~ and $VARIABLES expand can be checked
// here; a relative one is left for the sandbox builder, which knows the
// worktree. But the help screen and docs/CLI.md both promise the directory
// exists, and a grant that does not is otherwise discovered once per review,
// after the lock is taken and the agents have been launched, reported as a
// failed review (exit 1) rather than as the usage error every other path flag
// gets. A mistyped grant is a usage error, and the parse is the only place
// that can still be cheap about it.
//
// Expanding here also means the runner, the per-worktree resolution, and the
// help screen all read the same string.
func validateSandboxWrite(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("--sandbox-write: directory must not be empty")
	}
	p, err := gauntlethome.ExpandPath(raw)
	if err != nil {
		return "", fmt.Errorf("--sandbox-write %s: %w", raw, err)
	}
	if !filepath.IsAbs(p) {
		// Resolved against each worktree at launch; the sandbox builder
		// is the one that can see them.
		return raw, nil
	}
	info, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("--sandbox-write %s: no such directory", p)
	}
	if err != nil {
		return "", fmt.Errorf("--sandbox-write %s: %w", p, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("--sandbox-write %s: not a directory", p)
	}
	return p, nil
}

func resolveSandboxWrites(o *options) error {
	for i, raw := range o.sandboxWrite {
		p, err := validateSandboxWrite(raw)
		if err != nil {
			return err
		}
		o.sandboxWrite[i] = p
	}
	return nil
}

// takesNextArg reports whether the flag called name consumes the following
// argument as its value. An attached value (-j3, --log=FILE) owns nothing
// after it, and so does a boolean.
func takesNextArg(fs *flag.FlagSet, name string, attached bool) bool {
	if attached {
		return false
	}
	f := fs.Lookup(name)
	return f != nil && !isBoolFlag(f)
}

func isFlagSet(fs *flag.FlagSet, names ...string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if set {
			return
		}
		if slices.Contains(names, f.Name) {
			set = true
		}
	})
	return set
}

// countedString is a string flag that remembers how many times it was given.
// The flag package records the last value of a repeated flag and forgets the
// rest, so a flag whose repetition is a mistake rather than a choice needs its
// own count: the value is still the last one, so nothing else changes.
type countedString struct {
	dst *string
	n   int
}

func (c *countedString) String() string {
	if c.dst == nil {
		return ""
	}
	return *c.dst
}

func (c *countedString) Set(v string) error {
	// Saturate: a wrapped count would read as "given once" again.
	if c.n < math.MaxInt {
		c.n++
	}
	*c.dst = v
	return nil
}

func splitNames(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func terminalWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w >= minTerminalWidth {
		return w
	}
	return defaultTerminalWidth
}

// expandAttachedValues rewrites `-j3` into `-j 3`. The flag package takes only
// `-j 3` and `-j=3`, but every tool that has ever had a `-j` also takes it glued
// on, so the habit carried in from make or tar reads as an unknown flag here.
// Only single-letter flags that want a value are split; booleans, long forms,
// and anything past `--` or the first positional arrive as they were typed.
func expandAttachedValues(fs *flag.FlagSet, argv []string) []string {
	out := make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" || len(arg) < 2 || arg[0] != '-' {
			return append(out, argv[i:]...)
		}
		name := strings.TrimLeft(arg, "-")
		if strings.ContainsRune(name, '=') {
			out = append(out, arg)
			continue
		}
		if arg[1] != '-' && len(name) > 1 && name[0] < utf8.RuneSelf {
			if f := fs.Lookup(name[:1]); f != nil && !isBoolFlag(f) {
				out = append(out, arg[:2], arg[2:])
				continue
			}
		}
		out = append(out, arg)
		// A flag that takes a value owns the next argument, whatever it
		// looks like: it is not the positional that ends the flags.
		if takesNextArg(fs, name, false) && i+1 < len(argv) {
			i++
			out = append(out, argv[i])
		}
	}
	return out
}

func isBoolFlag(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// peelSubcommand pulls a subcommand word off argv. It may sit first, or after
// only global flags, so `gauntlet --no-color doctor` is the same command as
// `gauntlet doctor --no-color`. A non-global flag stops the scan: then this
// is the default run, and a later word is an unexpected argument.
func peelSubcommand(argv []string) (cmd string, rest []string) {
	if len(argv) == 0 {
		return "", nil
	}
	if argv[0] != "" && !strings.HasPrefix(argv[0], "-") {
		return argv[0], argv[1:]
	}
	dummy := schemaFlagSet()
	argv = expandAttachedValues(dummy, argv)
	i := 0
	for i < len(argv) {
		a := argv[i]
		if a == "--" || len(a) < 2 || a[0] != '-' {
			break
		}
		name := strings.TrimLeft(a, "-")
		name, _, attached := strings.Cut(name, "=")
		if !slices.Contains(globalFlags, name) {
			break
		}
		i++
		if takesNextArg(dummy, name, attached) && i < len(argv) {
			i++
		}
	}
	if i < len(argv) && argv[i] != "" && !strings.HasPrefix(argv[i], "-") {
		cmd = argv[i]
		rest = make([]string, 0, len(argv)-1)
		rest = append(rest, argv[:i]...)
		rest = append(rest, argv[i+1:]...)
		return cmd, rest
	}
	return "", argv
}

// peelShowRun takes the first non-flag word as the run id and leaves every
// flag, before or after it, for Parse. `gauntlet show --no-color RUN` and
// `gauntlet show RUN --no-color` then mean the same thing. A `--` ends flag
// scanning; the word after it is the id, so `show -- RUN` works the way the
// flag package reads it.
func peelShowRun(fs *flag.FlagSet, argv []string) (id string, rest []string) {
	id, rest, _ = peelShowRunExtra(fs, argv)
	return id, rest
}

// peelShowRunExtra is peelShowRun plus the second bare word, if any. The
// id is still removed and every flag is kept, but an extra word is held
// aside (and dropped from rest) so finishFlags can refuse it before help
// or --version wins: left in rest it is a positional the flag package
// stops at, and the checks past the help screen never see the words
// behind it.
func peelShowRunExtra(fs *flag.FlagSet, argv []string) (id string, rest, extra []string) {
	argv = expandAttachedValues(fs, argv)
	rest = make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			if id == "" && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				id = argv[i+1]
				// Words behind the id are positionals, not flags; only
				// flag-shaped tail words remain for Parse.
				for _, w := range argv[i+2:] {
					if strings.HasPrefix(w, "-") {
						rest = append(rest, w)
					} else {
						extra = append(extra, w)
					}
				}
				return id, rest, extra
			}
			rest = append(rest, argv[i:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			rest = append(rest, a)
			name := strings.TrimLeft(a, "-")
			name, _, attached := strings.Cut(name, "=")
			if takesNextArg(fs, name, attached) && i+1 < len(argv) {
				i++
				rest = append(rest, argv[i])
			}
			continue
		}
		if id == "" {
			id = a
			continue
		}
		extra = append(extra, a)
	}
	return id, rest, extra
}

// closestHint returns a " (did you mean ...?)" suffix when word is a typo of a
// candidate or its beginning.
func closestHint(word string, candidates []string) string {
	if c := fuzzy.Suggest(word, candidates); c != "" {
		return fmt.Sprintf(" (did you mean %q?)", c)
	}
	return ""
}

func unknownCommand(name string) error {
	hint := runWordHint(name)
	if hint == "" {
		hint = closestHint(name, commandNames)
	}
	return fmt.Errorf("unknown command: %q%s (try: %s)", name, hint, strings.Join(commandNames, ", "))
}

// runWordHint names the flag a bare word belongs to when it is a directory, a
// review or set, or a run flag typed without its dashes, else "".
func runWordHint(word string) string {
	if word == "." || word == ".." || strings.ContainsRune(word, '/') {
		return " (to review a directory, use -C/--dir)"
	}
	if slices.Contains(prompt.SetNames(), word) ||
		slices.Contains(prompt.BundledNames(), strings.TrimSuffix(word, "-review")+"-review") {
		return " (to choose reviews, use --reviews with a comma-separated list)"
	}
	if utf8.RuneCountInString(word) > 1 && !schemaSkip[word] && schemaFlagSet().Lookup(word) != nil {
		return fmt.Sprintf(" (did you mean --%s?)", word)
	}
	return ""
}

// checkHelpTopics refuses a leftover word after `help` or -h that names no
// topic, reading the leftovers the way the parser reads argv: a token that is
// a flag is one, and a flag that wants a value owns the token after it. Every
// other word is a topic, and a misspelled one is refused.
//
// A flag left without its value (`help --log`) never arrives: the flag package
// reports it from Parse, the way it does for every other command. What reaches
// here is a flag parsed to its end and the words after it.
func checkHelpTopics(fs *flag.FlagSet) error {
	args := fs.Args()
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || len(arg) < 2 || arg[0] != '-' {
			if err := helpTopic(arg); err != nil {
				return err
			}
			continue
		}
		name := strings.TrimLeft(arg, "-")
		name, _, attached := strings.Cut(name, "=")
		if takesNextArg(fs, name, attached) {
			i++
		}
	}
	return nil
}

// helpTopic refuses a word after `help` or -h that names nothing, with the
// same shape the first-word unknown command has.
func helpTopic(word string) error {
	if slices.Contains(commandNames, word) {
		return nil
	}
	return fmt.Errorf("no help topic: %q%s (topics: %s)",
		word, closestHint(word, commandNames), strings.Join(commandNames, ", "))
}

// helpCommand is the subcommand whose own screen a help request asks for, or
// "" for the full one: the command itself (`runs --help`), else the first
// topic after `help` or --help. Topics are already checked by checkHelpTopics.
func helpCommand(o *options, fs *flag.FlagSet) string {
	name := o.command
	if name == "" || name == "help" {
		name = ""
		if o.peeledWord != "" {
			name = canonicalCommand(o.peeledWord)
		} else if args := fs.Args(); len(args) > 0 {
			name = canonicalCommand(args[0])
		}
	}
	if !hasOwnHelp(name) {
		return ""
	}
	return name
}

// hasOwnHelp reports whether command has a short screen of its own. review
// takes every flag, so it gets the full screen.
func hasOwnHelp(command string) bool {
	_, ok := subcommandFlags[command]
	return ok && command != "help"
}

// flagSpelling matches the flag name in each message the flag package writes
// when a flag is unknown, missing its value, or given a value it cannot parse.
// The bool shape ends "for -json:" (no "flag" word), the value shapes end
// "for flag -jobs:", and the missing-value shape ends "argument: -jobs".
var flagSpelling = regexp.MustCompile(`(defined: |argument: |for flag |for )-([A-Za-z0-9][A-Za-z0-9-]*)`)

// spellFlag names a flag the way the help screen and every message of this
// CLI's own do: two dashes for a long form, one for a shorthand.
func spellFlag(name string) string {
	if utf8.RuneCountInString(name) == 1 {
		return "-" + name
	}
	return "--" + name
}

// flagLongForms maps each shorthand in the help table to its "/--long"
// suffix, built once at package init. spellFlags used to rebuild it (plus
// two membership maps) on every call — once per subcommand row on the help
// screen and once per stray-flag refusal — for a table that never changes.
var flagLongForms = func() map[string]string {
	longForms := map[string]string{}
	for _, g := range helpGroups {
		for _, f := range g.Flags {
			if f.Short != "" {
				longForms[f.Short] = "/--" + f.Long
			}
		}
	}
	return longForms
}()

// spellFlags names a set of flags the same way, each under its own long form
// where it has one, so a reader is never handed `-C` and left guessing that
// `--dir` is the other spelling. It is the list the help screen's subcommand
// section and the stray-flag refusal both print.
func spellFlags(names []string) string {
	// A shorthand and the long name it is registered beside are one flag, so
	// the pair is written as `-C/--dir` and the long name is not repeated.
	// Membership scans names directly: it holds a handful of flags, so a
	// linear slices.Contains beats building a set map per call.
	paired := map[string]bool{}
	for _, g := range helpGroups {
		for _, f := range g.Flags {
			if f.Short != "" && slices.Contains(names, f.Short) && slices.Contains(names, f.Long) {
				paired[f.Long] = true
			}
		}
	}
	spelled := make([]string, 0, len(names))
	for _, n := range names {
		if paired[n] {
			continue
		}
		spelled = append(spelled, spellFlag(n)+longFormOf(flagLongForms, n))
	}
	return strings.Join(spelled, ", ")
}

// longFormOf is the "/--dir" beside a shorthand, empty for a flag registered
// under its long name only. The pairs are the help table's, which a test holds
// against the registered flags, so neither this nor the screen can fall behind
// the parser.
func longFormOf(longForms map[string]string, short string) string {
	if utf8.RuneCountInString(short) != 1 {
		return ""
	}
	return longForms[short]
}

// enhanceFlagError rewrites the flag package's own failure messages. The
// package names every flag with a single dash, whatever length it is, so
// `--timeout` comes back as `-timeout`: a spelling no flag on this CLI has,
// next to messages that write the same flag as `--timeout`. A close miss keeps
// the package's wording, with the spelling fixed, and gains the suggestion
// the unknown-command error has.
//
// The suggestion comes from the flags the command actually reads. Sending a
// `gauntlet runs` typo at --jobs, which rejectStrayFlags then refuses, spends
// two invocations to learn the one thing the first message could have said.
func enhanceFlagError(err error, o *options, fs *flag.FlagSet, argv []string) error {
	// A registered name is rewritten to its long spelling. An unregistered
	// one keeps the dashes the reader typed: the flag package prints one
	// dash for both `-qV` and `--limt`, and rewriting either to the other
	// form invents a spelling the reader never wrote.
	msg := flagSpelling.ReplaceAllStringFunc(err.Error(), func(m string) string {
		// The match arrives whole; its two groups are its own split at the
		// dash, so re-running the search on m only re-parses what
		// ReplaceAllStringFunc already matched.
		dash := strings.IndexByte(m, '-')
		prefix, name := m[:dash], m[dash+1:]
		if fs.Lookup(name) != nil {
			return prefix + spellFlag(name)
		}
		return prefix + typedFlagSpelling(name, argv)
	})
	// The flag package's own wording, restated in this CLI's terms.
	msg = strings.Replace(msg, "flag provided but not defined: ", "unknown flag: ", 1)
	if head, ok := strings.CutSuffix(msg, ": parse error"); ok && strings.HasPrefix(msg, "invalid boolean value ") {
		msg = head + ": want true or false"
	}
	const prefix = "flag provided but not defined: -"
	name, ok := strings.CutPrefix(err.Error(), prefix)
	// A one-letter miss is one substitution from every short flag; guessing
	// `-1` for `-Z` is noise.
	if !ok || utf8.RuneCountInString(name) < 2 {
		return errors.New(msg)
	}
	if sw := clusteredSwitches(fs, typedFlagSpelling(name, argv)); sw != "" {
		return fmt.Errorf("%s (switches do not combine: write %s)", msg, sw)
	}
	c := fuzzy.Suggest(name, readableFlags(o, fs))
	if c == "" {
		return errors.New(msg)
	}
	return fmt.Errorf("%s (did you mean %s?)", msg, spellFlag(c))
}

// clusteredSwitches spells out a run of shorthand switches typed as one word
// ("-cp" as "-c -p"), or "" when token is anything else.
func clusteredSwitches(fs *flag.FlagSet, token string) string {
	letters, ok := strings.CutPrefix(token, "-")
	if !ok || strings.HasPrefix(letters, "-") {
		return ""
	}
	var out []string
	for _, r := range letters {
		f := fs.Lookup(string(r))
		if f == nil || !isBoolFlag(f) {
			return ""
		}
		out = append(out, "-"+string(r))
	}
	return strings.Join(out, " ")
}

// swallowedFlag refuses a flag whose value is the next flag: `--log --once`
// wrote a file named --once and dropped the loop limit. An attached value
// (--log=--once) says it on purpose.
func swallowedFlag(fs *flag.FlagSet, argv []string) error {
	for i := 0; i+1 < len(argv); i++ {
		arg := argv[i]
		if arg == "--" || len(arg) < 2 || arg[0] != '-' {
			return nil
		}
		name, _, attached := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !takesNextArg(fs, name, attached) {
			continue
		}
		i++
		next, _, _ := strings.Cut(argv[i], "=")
		if long, ok := strings.CutPrefix(next, "--"); ok && fs.Lookup(long) != nil {
			return fmt.Errorf("%s needs a value, but %s follows it (if that is the value, write %s=%s)",
				spellFlag(name), next, spellFlag(name), argv[i])
		}
	}
	return nil
}

// typedFlagSpelling names an unregistered flag the way argv spelled it: the
// first token naming it, cut at any "=". A name argv never spells (expanded
// attached shorts, the subcommand leftovers) falls back to spellFlag.
func typedFlagSpelling(name string, argv []string) string {
	for _, a := range argv {
		word, _, _ := strings.Cut(a, "=")
		if word == "-"+name || word == "--"+name {
			return word
		}
	}
	return spellFlag(name)
}

// precedingBoolFlag returns the flag token immediately before the first
// unparsed positional in expanded when that token is a boolean flag without
// an attached value, or "" otherwise.
func precedingBoolFlag(fs *flag.FlagSet, expanded []string) string {
	idx := len(expanded) - fs.NArg() - 1
	if idx < 0 || idx >= len(expanded) {
		return ""
	}
	prev := expanded[idx]
	if len(prev) < 2 || prev[0] != '-' || strings.ContainsRune(prev, '=') {
		return ""
	}
	name := strings.TrimLeft(prev, "-")
	if f := fs.Lookup(name); f != nil && isBoolFlag(f) {
		return spellFlag(name)
	}
	return ""
}

// misplacedArgument explains a stray word left where a subcommand should have
// been read. A subcommand is only one when it is the first word, so a flag
// that is not global ends the search and `gauntlet --limit 3 runs` arrives
// here with "runs" as a leftover. Naming the leftover alone points the reader
// at the wrong end of the line, so the order is what the message says.
//
// Any other leftover of a run is most often a list typed with spaces, or a
// glob the shell expanded, so it gets the hint for the flag it belongs to.
func misplacedArgument(o *options, fs *flag.FlagSet, word, prevBool string) error {
	if (word == "true" || word == "false") && prevBool != "" {
		return fmt.Errorf("unexpected argument: %q (a switch takes its value after an equals sign: %s=%s)", word, prevBool, word)
	}
	if !slices.Contains(commandNames, word) {
		own, known := subcommandFlags[o.command]
		hint := ""
		switch {
		case isFlagSet(fs, "dirs", "target-dirs"):
			hint = " (--dirs takes a comma-separated list, or a quoted glob: --dirs '~/src/*')"
		case !known, slices.Contains(own, "dir") && strings.ContainsRune(word, '/'):
			hint = runWordHint(word)
		}
		return fmt.Errorf("unexpected argument: %q%s", word, hint)
	}
	return fmt.Errorf("unexpected argument: %q (a subcommand's own flags go after "+
		"it: gauntlet %s ...)", word, word)
}

// readableFlags lists the flags a "did you mean" may point at: every one for
// the default run, and for a subcommand the ones it reads itself plus the
// globals it honors anywhere. It is the same list the screen and
// rejectStrayFlags name, so a hint never points outside it.
func readableFlags(o *options, fs *flag.FlagSet) []string {
	allowed, known := subcommandFlags[o.command]
	if !known {
		var names []string
		fs.VisitAll(func(f *flag.Flag) { names = append(names, f.Name) })
		return names
	}
	names := slices.Clone(globalFlags)
	for _, n := range allowed {
		if fs.Lookup(n) != nil {
			names = append(names, n)
		}
	}
	return names
}

// parseSplit reads --split REVIEW=N entries. The copies run side by side in
// lanes, so it needs --jobs of at least N, no --stacked-prs, and no --paths,
// whose scope the parts would replace.
func parseSplit(o *options, fs *flag.FlagSet, entries []string) error {
	if len(entries) == 0 {
		if isFlagSet(fs, "split") {
			return errors.New("--split is empty: want REVIEW=N with N of at least 2")
		}
		return nil
	}
	switch {
	case o.stackedPRs:
		return errors.New("--split cannot be used with --stacked-prs: its copies run side by side in lanes")
	case len(o.paths) > 0:
		return errors.New("--split cannot be used with --paths: each copy's scope is its part of the tree")
	}
	o.split = map[string]int{}
	seen := map[string]bool{}
	for _, e := range entries {
		name, count, ok := strings.Cut(e, "=")
		name, count = strings.TrimSpace(name), strings.TrimSpace(count)
		n, err := strconv.Atoi(count)
		if !ok || name == "" || err != nil || n < 2 {
			return fmt.Errorf("invalid --split entry %q: want REVIEW=N with N of at least 2", e)
		}
		if n > maxJobs {
			return fmt.Errorf("--split %s exceeds the maximum of %d lanes", e, maxJobs)
		}
		if n > o.jobs {
			return fmt.Errorf("--split %s needs --jobs %d or more: its copies run at once, one per lane", e, n)
		}
		key := fuzzy.FoldKey(name)
		if seen[key] {
			return fmt.Errorf("--split names %s twice", name)
		}
		seen[key] = true
		o.split[name] = n
	}
	return nil
}
