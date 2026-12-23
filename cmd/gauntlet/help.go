// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

// The help screen. Go's flag.PrintDefaults lists every alias as its own entry
// and sorts them alphabetically, which turns the flag set into one unordered
// wall of lines. This renders them grouped, aliased, aligned, and wrapped
// instead. A test
// keeps this table and the registered flags from drifting apart.

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/selfupdate"
)

func crushNote() string {
	if haveSQLite {
		return ", and crush's project database."
	}
	return " (crush reports nothing: its counters live in a SQLite database, build with -tags sqlite)."
}

// flagDoc is one row of the help screen.
type flagDoc struct {
	Short string // without the dash, empty when there is none
	Long  string // without the dashes
	Arg   string // metavar, empty for booleans
	Help  string
}

// left renders the flag column, for example "-r, --reviews LIST".
func (f flagDoc) left() string {
	var b strings.Builder
	if f.Short != "" {
		b.WriteString("-" + f.Short + ", ")
	} else {
		b.WriteString("    ")
	}
	b.WriteString("--" + f.Long)
	if f.Arg != "" {
		b.WriteString(" " + f.Arg)
	}
	return b.String()
}

// leftLen is left()'s length without building the string. It is the same
// count the builder writes: the short column, the long name, and the
// metavar when one is present.
func (f flagDoc) leftLen() int {
	n := 4 + 2 + len(f.Long)
	if f.Short != "" {
		// left writes "-<short>, ": the 4-wide column already holds
		// one short byte, so only the rest is extra.
		n += len(f.Short) - 1
	}
	if f.Arg != "" {
		n += 1 + len(f.Arg)
	}
	return n
}

type flagGroup struct {
	Title string
	Flags []flagDoc
}

var helpGroups = []flagGroup{
	{"Reviews", []flagDoc{
		{"r", "reviews", "LIST", "reviews and/or sets to run; the -review suffix is optional, repeats add weight, 'suggest' adds suggested picks to the list (repeatable)"},
		{"x", "exclude", "LIST", "reviews and/or sets to skip (repeatable)"},
		{"", "append", "TEXT", "append an instruction to every review prompt (4 KiB cap)"},
		{"", "paths", "LIST", "scope reviews to these files, directories, or globs, relative to the reviewed directory; prompt-enforced, the agent keeps the whole tree (repeatable)"},
		{"", "split", "REVIEW=N", "run each pass of REVIEW (or each review in a set) as N copies at once, each told to edit only its own part of the source; needs --jobs N or more, not with --paths or --stacked-prs (repeatable)"},
		{"", "max-reviews", "N", "cap reviews per loop, cut after the seeded shuffle so --seed replays which N ran; a repeated review fills one slot per listing (0 = unlimited)"},
		{"s", "suggest", "", "pick and weight reviews (1-3 passes); default: file signals; use --suggest-agent for a model; named reviews are scheduled as well"},
		{"", "suggest-agent", "AGENT", "agent to run the suggest step (default: gauntlet, choosing from file signals with no model)"},
		{"", "suggest-timeout", "DUR", fmt.Sprintf("timeout for the suggest step (default %dm); needs --suggest", int(defaultTimeout/time.Minute))},
		{"", "prompt-dir", "DIR", "use *-review.md files from DIR instead of the embedded set"},
	}},
	{"Agents", []flagDoc{
		{"a", "agents", "LIST", "agent CLIs, optionally agent:model@effort; 'mixed' (also 'all' or 'random') means installed agents eligible for auto-detection (repeatable, default: auto-detect)"},
		{"", "bin", "TOOL=PATH", "run an agent from a specific executable (repeatable)"},
		{"", "agent-cmd", "NAME=ARGV", "define an agent gauntlet does not know, for example pi='pi -p {prompt}' (repeatable)"},
		{"", "continue-sessions", "", "resume each agent's session between reviews (conflicts with --jobs > 1 and --stacked-prs)"},
	}},
	{"Execution", []flagDoc{
		{"", "preset", "NAME", "start from a saved dashboard preset"},
		{"C", "dir", "DIR", "directory to review (default: the current one)"},
		{"", "dirs", "LIST", "review several directories in parallel, each with its own --jobs pool; comma-separated, and a quoted glob is expanded (repeatable)"},
		{"", "target-dirs", "LIST", "alias of --dirs, kept for scripts from the Python tool; takes a comma-separated list"},
		{"j", "jobs", "N", fmt.Sprintf("parallel lanes per directory, at most %d (default 1); above 1, each runs in its own worktree and is merged back", maxJobs)},
		{"", "jobs-target", "BRANCH", "land parallel reviews on BRANCH (HEAD pins the starting branch)"},
		{"t", "timeout", "DUR", fmt.Sprintf("per-review timeout: 90s, 30m, 1h30m, 2d (default %dm)", int(defaultTimeout/time.Minute))},
		{"", "merge-into", "BRANCH", "after each loop, merge this branch's committed work into BRANCH"},
		{"", "resolve-conflicts", "", "have an agent resolve a review branch that will not merge, and under --yolo an upstream the push cannot rebase onto (default true; --resolve-conflicts=false to disable; --yolo forces it on)"},
		{"", "stacked-prs", "", "isolated worktree; each changed review opens a PR on the previous one; -n starts a new stack from the last tip"},
		{"", "pr-base", "BRANCH", "remote base fetched for --stacked-prs (default: current branch name)"},
		{"", "push-remote", "REMOTE", "remote receiving stacked PR branches (default: origin)"},
		{"", "retries", "N", fmt.Sprintf("reruns of a failed review on the same agent from the same tree, waiting longer each time, at most %d (default %d)", maxRetries, defaultRetries)},
		{"", "runtime", "DUR", "elapsed-time budget for the whole run, unaffected by clock changes (0 = unlimited)"},
		{"", "token-budget", "N", "stop at N reported tokens for the run, and stop the review that reaches it (0 = unlimited)"},
		{"", "usage-cmd", "CMD", "command printing the percent of the provider's usage window already spent; must resolve to an executable, and is used with --usage-limit or not at all"},
		{"", "usage-limit", "PCT", "stop starting reviews at this percent of that window (0 = unlimited); needs --usage-cmd"},
		{"1", "once", "", "run a single loop and exit"},
		{"n", "max-loops", "N", "stop after N loops (0 = unlimited, the default; default 1 with --stacked-prs)"},
		{"", "seed", "N", "RNG seed for review order and agent picks, recorded in the journal (default: random)"},
		{"c", "commit", "", "an agent commits changes after each sequential review or after parallel lanes drain"},
		{"p", "push", "", "like --commit, and pushes"},
		{"", "no-sandbox", "", "disable kernel filesystem write confinement for trusted runs"},
		{"", "sandbox-write", "DIR", "allow writes under an additional existing directory (repeatable; conflicts with --no-sandbox)"},
		{"", "max-fixes", "N", fmt.Sprintf("distinct issues one review may fix, told to the agent (0 = unlimited; default %d); raise --timeout with it; conflicts with --yolo", prompt.DefaultMaxFixes)},
		{"", "max-fix-lines", "N", fmt.Sprintf("skip a fix that would change more than N lines in one file, told to the agent (0 = unlimited; default %d); conflicts with --yolo", prompt.DefaultMaxFixLines)},
		{"", "yolo", "", "drop the caution rules: bigger, more ambitious changes"},
		{"y", "yes", "", "answer yes to confirmation prompts"},
		{"", "semcode", "", "build a semcode index before the loop; needs semcode-index in PATH"},
		{"", "keep-runs", "N", fmt.Sprintf("run journals kept in the state root (GAUNTLET_HOME, else ~/.local/state/gauntlet); older ones move to pruned/ at the end of a run, 0 keeps all (default %d)", defaultKeepRuns)},
	}},
	{"Modes", []flagDoc{
		{"l", "list", "", "list available reviews and sets, then exit"},
		{"", "dry-run", "", "print the planned schedule, then exit"},
		{"", "show-prompt", "REVIEW", "print the exact prompt an agent would receive, then exit"},
		{"V", "version", "", "print the version and exit"},
		{"h", "help", "", "show this help and exit"},
	}},
	{"Output", []flagDoc{
		{"o", "output", "FORMAT", "output format: auto, text, or json; auto stays text, including when piped"},
		{"", "json", "", "alias of --output json"},
		{"", "tui", "", "live dashboard: lanes, activity chart, review grid, feed"},
		{"q", "quiet", "", "discard agent output (conflicts with --raw)"},
		{"", "raw", "", "echo agent output without normalization; keep sanitization, truncation, and secret redaction (conflicts with --quiet)"},
		{"", "stream", "", "machine-readable agent output where supported: live token counts and reasoning (default true; --stream=false to disable)"},
		{"", "opencode-db", "", "read OpenCode's session database for token counts; reads both OpenCode 1 and 2 schemas and honors OPENCODE_DB and XDG_DATA_HOME"},
		{"", "log", "FILE", "also write all output to FILE"},
		{"", "no-color", "", "disable color"},
	}},
	{"Updates", []flagDoc{
		{"", "hot-reload", "", "reload when this binary is replaced (default true; --hot-reload=false to disable)"},
		{"", "auto-update", "", "install new releases during the run"},
		{"", "update-repo", "REPO", "GitHub repo to fetch releases from; needs --auto-update or the update command (default " + selfupdate.DefaultRepo + ")"},
		{"", "check", "", "update: report the latest release without installing"},
	}},
	{"History", []flagDoc{
		{"", "limit", "N", fmt.Sprintf("runs: how many entries to list, at least 1 (default %d)", defaultRunsLimit)},
		{"", "offset", "N", "runs: skip this many newest entries before the page (default 0)"},
		{"", "restore", "RUN-ID", "runs: put a pruned run back in the listing"},
		{"", "fields", "LIST", "runs: keep these fields of each run when the output is JSON"},
	}},
	{"Web", []flagDoc{
		{"", "port", "N", "web: listen port (0 = pick a free port)"},
		{"", "host", "IP", "web: bind address, one concrete IP (default 127.0.0.1, loopback only)"},
		{"", "no-open", "", "web: do not open the browser on startup"},
	}},
}

var helpCommands = []struct{ Cmd, Help string }{
	{"gauntlet [flags]", "review the current directory, looping until stopped"},
	{"gauntlet review", "named form of a bare gauntlet"},
	{"gauntlet pick", "compose a run on screen: reviews, agents, concurrency"},
	{"gauntlet doctor", "report which agent CLIs and helper tools are installed"},
	{"gauntlet update [--check]", "replace this binary with the latest verified release"},
	{"gauntlet upgrade [--check]", "alias for update"},
	{"gauntlet runs [--limit N] [--json]", "list recent runs; rebuilds a missing index from the journals"},
	{"gauntlet show <run-id>", "replay one run's journal"},
	{"gauntlet resume [<run-id>]", "list runs a crash cut off, or continue one where it stopped"},
	{"gauntlet web [--port N] [--json]", "serve the browser UI on loopback: configure, launch, dry-run"},
	{"gauntlet schema [command]", "print the clispec description of this command"},
	{"gauntlet version", "print the version and exit"},
	{"gauntlet help", "show this help and exit"},
}

// commandNames is the subcommand surface, including help. peelSubcommand and
// the unknown-command hint both read this list, so a new word cannot land in
// one place and not the other.
var commandNames = []string{
	"help", "review", "pick", "doctor", "update", "upgrade", "runs", "show", "resume", "schema", "version", "web",
}

func canonicalCommand(name string) string {
	if name == "upgrade" {
		return "update"
	}
	return name
}

var helpExamples = []struct{ Cmd, Help string }{
	{"gauntlet --agents claude --once", "one pass over every review, then stop"},
	{"gauntlet --reviews quick --exclude test-review", "a named set, minus one review"},
	{"gauntlet --jobs 4 --agents mixed", "four in parallel, worktree-isolated"},
	{"gauntlet --reviews quick --stacked-prs --pr-base main", "selected reviews as an unmerged PR stack"},
	{"gauntlet --dirs '~/src/*'", "every repo under ~/src, in parallel"},
	{"gauntlet --suggest --yes --tui", "agent-picked reviews, live dashboard"},
	{"gauntlet --agent-cmd pi='pi -p {prompt}' --agents pi", "run an agent gauntlet does not ship"},
	{"gauntlet runs --restore <run-id>", "put a pruned run back in the listing"},
	{"gauntlet runs --json | jq '.runs[].run_id'", "the run index, for a script"},
}

var helpExitCodes = []struct{ Code, Meaning string }{
	{"0", "the command did what it was asked: every review ran and passed, or the listing, replay, or report was printed"},
	{"1", "a review failed, timed out, never launched, would not merge, or ended in a status this build does not recognize; a commit step failed; doctor found no agent to launch or an unusable state root; update failed; the run listing could not be read in full; output to stdout could not be written (including a closed pipe, and a help screen nobody received)"},
	{"2", "usage error; a run id that names no run; a restore of a run held in both the listing and the quarantine"},
	{"75", "another instance holds the lock for that directory"},
	{"130", "interrupted"},
}

// helpEnvVar is one row of the environment section. Secret marks a variable
// whose value must never be printed; `gauntlet doctor` reports it as present
// and never as a value, so the marking has one home rather than one here and
// one there.
type helpEnvVar struct {
	Name, Help string
	Secret     bool
}

// helpEnvVars is the environment section: the variables a consumer can set to
// change gauntlet's behavior. GAUNTLET_HOME and GH_TOKEN/GITHUB_TOKEN are
// read by internal packages (gauntlethome, selfupdate); the color names are
// report.go's consts, so this table cannot drift from colorEnabled.
var helpEnvVars = []helpEnvVar{
	{"TMPDIR", "absolute temporary directory added to sandbox writable roots alongside /tmp; relative values and a directory that does not exist grant nothing (make test ignores exported TMPDIR)", false},
	{"XDG_DATA_HOME", "absolute XDG data root; its opencode subdirectory is writable by OpenCode in the sandbox", false},
	{"XDG_STATE_HOME", "absolute XDG state root; its gauntlet subdirectory is the state tree unless GAUNTLET_HOME is set, and its opencode subdirectory is writable by OpenCode in the sandbox", false},
	{"XDG_CACHE_HOME", "absolute XDG cache root; its opencode subdirectory is writable by OpenCode in the sandbox", false},
	{"XDG_CONFIG_HOME", "absolute OpenCode config root; its opencode directory is prepared before sandboxing (relative ignored)", false},
	{"OPENCODE_CONFIG_DIR", "absolute OpenCode config directory override; prepared before sandboxing (relative ignored)", false},
	{"GAUNTLET_HOME", "root of the state tree: journals, reload handoff, agents.json; ~ and $VAR expand, an empty value is the variable unset, and one naming something that is not a directory -- or a tilde left unexpanded -- is refused (default $XDG_STATE_HOME/gauntlet, else ~/.local/state/gauntlet; a tree left at ~/.gauntlet is moved there)", false},
	{"GAUNTLET_NO_ANIMATION", "stop the dashboard moving (reduced motion): the reasoning glyph holds one frame and the screen stops redrawing ten times a second; read first, so set to 0 or false it outranks the two below", false},
	{"NO_MOTION", "same as GAUNTLET_NO_ANIMATION; read in order, the first non-blank name decides: an explicit false here outranks REDUCED_MOTION, a blank one defers to it", false},
	{"REDUCED_MOTION", "same as GAUNTLET_NO_ANIMATION; read in order, the first non-blank name decides: an explicit false in either name above outranks it, a blank one defers", false},
	{"GAUNTLET_TUI", "anything but empty, 0, false, no, or off: refuse the alt-screen dashboard and picker (screen-reader path): --tui is refused and pick exits with the flags to compose instead; the web UI is unaffected", false},
	{report.EnvNoColor, "disable color, at any value but empty after trimming", false},
	{report.EnvCLIColorForce, "keep color when the output is piped", false},
	{report.EnvForceColor, "same as CLICOLOR_FORCE, which is read first: an explicit false there outranks FORCE_COLOR, a blank one defers to it", false},
	{report.EnvTerm, "\"dumb\" in any case disables color, even with the two above", false},
	{"GITHUB_TOKEN", "used for GitHub release lookups and downloads", true},
	{"GH_TOKEN", "same as GITHUB_TOKEN; wins when both carry a token, an empty one is ignored", true},
	{"GIT_SSH_COMMAND", "command git uses for SSH; defaults to ssh, so repository-local config cannot replace it", false},
	{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTLP/HTTP base URL; set, the run pushes spans and metrics to its /v1/traces and /v1/metrics (unset: no push). Other OTEL_EXPORTER_OTLP_* variables and the unread OTEL_TRACES_SAMPLER/OTEL_BSP_*/OTEL_METRICS_EXPORT_INTERVAL knobs are refused at startup, except the _LOGS_ ones and OTEL_PROPAGATORS, which only agents read", false},
	{"OTEL_EXPORTER_OTLP_HEADERS", "comma-separated key=value request headers, values percent-decoded; never printed, and refused with a plain http endpoint that is not loopback", true},
	{"OTEL_EXPORTER_OTLP_PROTOCOL", "only http/json is accepted; any other value is refused at startup", false},
	{"OTEL_SERVICE_NAME", "resource service.name (default gauntlet)", false},
	{"OTEL_RESOURCE_ATTRIBUTES", "comma-separated key=value resource attributes, values percent-decoded", false},
	{"OTEL_SDK_DISABLED", "true turns the metrics endpoint and the OTLP push off; any other value but false/0/no/off is a startup error", false},
	{"OTEL_METRICS_EXPORTER", "comma-separated: prometheus serves metrics on 127.0.0.1:9464/metrics, otlp pushes them to the endpoint, none alone turns both off (default: both). Anything else is refused", false},
	{"OTEL_TRACES_EXPORTER", "otlp (default) pushes spans to the endpoint; none turns spans and the agents' TRACEPARENT off. Anything else is refused", false},
	{"OTEL_EXPORTER_PROMETHEUS_PORT", "loopback port of the metrics endpoint, 1 to 65535 (default 9464); one already taken is a warning and the run goes on without it. Agents inherit it, so an agent serving Prometheus itself needs its own port", false},
	{"OTEL_EXPORTER_PROMETHEUS_HOST", "127.0.0.1 only: that value (or empty) is accepted, any other non-empty value is refused at startup", false},
	{"OTEL_PROMETHEUS_TOKEN", "bearer token a scraper sends (Authorization: Bearer …); unset, loopback needs none. Never printed", true},
	{"OTEL_METRIC_EXPORT_INTERVAL", "milliseconds between metric exports (default 60000)", false},
	{"TRACEPARENT", "W3C trace context: a valid value parents the run span; invalid is ignored. Each review agent gets its own, naming its review span", false},
	{"TRACESTATE", "W3C trace state, kept with a valid TRACEPARENT and passed to review agents", false},
}

// exitCodeIndent is where a wrapped exit-code meaning starts: the two leading
// spaces, the four-character code column, and the space after it.
const exitCodeIndent = 2 + 4 + 1

// printUsage renders the help screen. It returns the first write failure:
// a caller that exits 0 over a help screen nobody received reports success
// for a request it never answered.
func printUsage(out io.Writer, pal report.Palette, width int) error {
	w := &captureWriter{dst: out}
	renderUsage(w, pal, width)
	return w.err
}

// printHelp prints command's own screen, or the full one when command is "".
func printHelp(out io.Writer, pal report.Palette, width int, command string) error {
	if command == "" {
		return printUsage(out, pal, width)
	}
	w := &captureWriter{dst: out}
	renderCommandHelp(w, pal, max(width, minTerminalWidth), command)
	return w.err
}

// renderCommandHelp prints one subcommand's usage line and the flags it reads,
// from the tables the full screen is built from.
func renderCommandHelp(out io.Writer, pal report.Palette, width int, command string) {
	fmt.Fprintln(out, pal.Bold("USAGE"))
	for _, c := range helpCommands {
		if words := strings.Fields(c.Cmd); len(words) > 1 && canonicalCommand(words[1]) == command {
			fmt.Fprintf(out, "  %s\n      %s\n", c.Cmd, pal.Dim(report.WrapIndent(c.Help, width, 6)))
		}
	}
	own := subcommandFlags[command]
	var flags, globals []flagDoc
	col := 0
	for _, g := range helpGroups {
		for _, f := range g.Flags {
			switch {
			case slices.Contains(globalFlags, f.Long):
				globals = append(globals, f)
			case slices.Contains(own, f.Long):
				f.Help = strings.TrimPrefix(f.Help, command+": ")
				flags = append(flags, f)
			default:
				continue
			}
			col = max(col, f.leftLen())
		}
	}
	for _, section := range []struct {
		title string
		flags []flagDoc
	}{{"FLAGS", flags}, {"GLOBAL FLAGS", globals}} {
		if len(section.flags) == 0 {
			continue
		}
		fmt.Fprintf(out, "\n%s\n", pal.Bold(section.title))
		for _, f := range section.flags {
			fmt.Fprintf(out, "  %-*s  %s\n", col, f.left(), pal.Dim(report.WrapIndent(f.Help, width, col+4)))
		}
	}
	fmt.Fprintf(out, "\nRun 'gauntlet --help' for every command, exit code, and environment variable.\n")
}

type captureWriter struct {
	dst io.Writer
	err error
}

func (c *captureWriter) Write(p []byte) (int, error) {
	n, err := c.dst.Write(p)
	if err != nil && c.err == nil {
		c.err = err
	}
	return n, err
}

func renderUsage(out io.Writer, pal report.Palette, width int) {
	if width < minTerminalWidth {
		width = minTerminalWidth
	}
	head := func(s string) { fmt.Fprintf(out, "\n%s\n", pal.Bold(strings.ToUpper(s))) }

	fmt.Fprintf(out, "%s %s\n%s\n",
		pal.Bold("gauntlet"), pal.Dim(version),
		pal.Dim(fmt.Sprintf("Run your codebase through %d specialized review prompts, dispatched to",
			len(prompt.BundledNames()))))
	fmt.Fprintln(out, pal.Dim("the AI coding agents you have installed. Fixes land in the working tree."))

	head("usage")
	col := 0
	for _, c := range helpCommands {
		col = max(col, len(c.Cmd))
	}
	for _, c := range helpCommands {
		fmt.Fprintf(out, "  %-*s  %s\n", col, c.Cmd, pal.Dim(c.Help))
	}

	head("examples")
	col = 0
	for _, e := range helpExamples {
		col = max(col, len(e.Cmd))
	}
	for _, e := range helpExamples {
		fmt.Fprintf(out, "  %-*s  %s\n", col, e.Cmd, pal.Dim(e.Help))
	}

	// A subcommand reads its own flags and refuses the rest, so the screen
	// says which are its own. The list is the one rejectStrayFlags checks, so
	// the screen and the refusal cannot name different flags.
	head("subcommand flags")
	subCol := 0
	takes := make(map[string][]string, len(commandNames))
	for _, name := range commandNames {
		if name == "help" {
			continue
		}
		takes[name] = subcommandFlags[canonicalCommand(name)]
		subCol = max(subCol, len(name))
	}
	for _, name := range commandNames {
		if name == "help" {
			continue
		}
		own := spellFlags(takes[name])
		if name == "review" {
			own = "same flags as gauntlet with no subcommand"
		} else if own == "" {
			own = "none"
		}
		fmt.Fprintf(out, "  %-*s  %s\n", subCol, name, pal.Dim(own))
	}
	// One sentence carries the rule both ways: the globals may lead, and a
	// subcommand's own flags follow it. Wrapped like the rest, so it stays
	// readable on a narrow terminal.
	fmt.Fprintf(out, "  %s\n", pal.Dim(report.WrapIndent(
		"--output, --json, --log, and --no-color work with every command, and may precede it; "+
			"every other flag belongs after the subcommand it is for", width, 2)))

	// One column width across every group, so the help text lines up down the
	// whole screen rather than jumping per section.
	flagCol := 0
	for _, g := range helpGroups {
		for _, f := range g.Flags {
			flagCol = max(flagCol, f.leftLen())
		}
	}
	indent := flagCol + 4
	for _, g := range helpGroups {
		head(g.Title)
		for _, f := range g.Flags {
			left := f.left()
			fmt.Fprintf(out, "  %-*s  %s\n", flagCol, left,
				pal.Dim(report.WrapIndent(f.Help, width, indent)))
		}
	}

	head("exit codes")
	for _, c := range helpExitCodes {
		fmt.Fprintf(out, "  %-4s %s\n", c.Code,
			pal.Dim(report.WrapIndent(c.Meaning, width, exitCodeIndent)))
	}

	head("environment")
	envCol := 0
	for _, e := range helpEnvVars {
		envCol = max(envCol, len(e.Name))
	}
	envIndent := envCol + 4
	for _, e := range helpEnvVars {
		fmt.Fprintf(out, "  %-*s  %s\n", envCol, e.Name,
			pal.Dim(report.WrapIndent(e.Help, width, envIndent)))
	}

	head("see also")
	fmt.Fprintf(out, "  docs    https://github.com/%s/blob/main/docs/CLI.md\n", selfupdate.DefaultRepo)
	fmt.Fprintf(out, "  issues  https://github.com/%s/issues\n", selfupdate.DefaultRepo)
	fmt.Fprintln(out)
}

// errHelpWrite wraps a help-screen write failure so run reports it as
// failed/exit 1, not as help/exit 0.
type errHelpWrite struct{ err error }

func (e errHelpWrite) Error() string { return fmt.Sprintf("cannot write the help screen: %v", e.err) }
func (e errHelpWrite) Unwrap() error { return e.err }

// teeWriter mirrors each write to a second sink. The help screen uses it for
// the log file: the screen renders once, to stdout and to the log --log
// promises, and a failure on either sink is the printUsage error. Each sink
// sees the same bytes; the second write runs even when the first failed, so
// a broken pipe does not starve the log.
type teeWriter struct {
	first, second io.Writer
	err           error
}

func (t *teeWriter) Write(p []byte) (int, error) {
	n1, err1 := t.first.Write(p)
	_, err2 := t.second.Write(p)
	if err1 != nil && t.err == nil {
		t.err = err1
	}
	if err2 != nil && t.err == nil {
		t.err = err2
	}
	if err1 != nil {
		return n1, err1
	}
	return n1, nil
}
