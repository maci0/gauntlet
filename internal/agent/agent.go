// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package agent knows which AI coding CLIs exist, where they are, and how to
// invoke them headlessly with a prompt.
package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/runx"
)

// Spec is one agent, optionally pinned to a model and a reasoning effort.
// The zero value is invalid.
type Spec struct {
	Tool   string
	Model  string // empty means the CLI picks its own default
	Effort string // empty means the CLI picks its own default
}

// Label is the display and map-key form of a spec. It round-trips through
// ParseSpecs: "tool", "tool:model", "tool@effort", "tool:model@effort".
// The tool is rendered folded (foldName), so a Spec built by hand with an
// unfolded spelling ("CLAUDE", "claude ") labels as the same pool entry
// ParseSpecs would fold it to; without this the journal, cost-rate and
// pool keys kept the raw spelling while every text lookup folded.
func (s Spec) Label() string {
	l := foldName(s.Tool)
	if s.Model != "" {
		l += ":" + s.Model
	}
	if s.Effort != "" {
		l += "@" + s.Effort
	}
	return l
}

// Labels renders each spec as its display form.
func Labels(specs []Spec) []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.Label())
	}
	return out
}

// Valid lists the agent CLIs built into the binary. Agents defined at runtime
// through agents.json or --agent-cmd are the rest; AllNames has the full set.
var Valid = []string{
	"claude", "gemini", "qwen", "codex", "grok", "agy", "cursor-agent",
	"kimi", "opencode", "crush", "clanker", "dsh", "microagent", "zcode",
}

// noModel agents pick their model from their own config, not the command line.
// zcode has no model flag at all and exits on an unknown one: the model is the
// default saved in its own provider config.
var noModel = map[string]bool{"agy": true, "clanker": true, "zcode": true}

// optIn agents are usable, but only under conditions the runner cannot check,
// so auto-detection and "mixed" skip them. clanker loads its config from the
// working directory, so it can only review the repository holding that config.
var optIn = map[string]bool{"clanker": true}

// subcommand agents are invoked as "binary subcommand ...": session flags
// belong after the subcommand, not next to the binary.
var subcommand = map[string]string{"codex": "exec", "opencode": "run", "clanker": "run", "crush": "run"}

// continueFlags resume the agent's most recent session in this directory.
// Agents absent here always start fresh: their resume mechanics do not compose
// with one-shot prompt mode.
var continueFlags = map[string][]string{
	"claude":   {"-c"},
	"qwen":     {"-c"},
	"agy":      {"-c"},
	"kimi":     {"-c"},
	"grok":     {"-c"},
	"opencode": {"-c"},
	"crush":    {"-C"},
	"gemini":   {"--resume", "latest"},
	"zcode":    {"-c"},
}

// streamFlags turn on an agent's machine-readable output. Every entry was read
// from that CLI's own --help: gauntlet never guesses a flag, because an
// unknown flag makes the agent exit instead of run.
//
// The stream carries token usage and the reasoning/output split, which text
// mode hides. Agents absent here have no such mode, and keep printing prose.
var streamFlags = map[string][]string{
	"claude":       {"--output-format", "stream-json", "--verbose"},
	"gemini":       {"--output-format", "stream-json"},
	"qwen":         {"--output-format", "stream-json"},
	"kimi":         {"--output-format", "stream-json"},
	"cursor-agent": {"--output-format", "stream-json"},
	"agy":          {"--output-format", "stream-json"},
	"grok":         {"--output-format", "streaming-messages-json"},
	// clanker gained --stream for exactly this: one JSON usage line per model
	// response, printed alongside its ordinary prose.
	"clanker": {"--stream"},
	// zcode's stream is one JSON object per line, ending in a result record
	// that carries the usage. The flag is accepted by its parser but missing
	// from its --help; it was read off the installed CLI (0.18.0).
	"zcode": {"--output-format", "stream-json"},
}

// foldName is the one spelling an agent name is keyed on, at every site that
// stores one or looks one up: fuzzy.FoldKey of the trimmed name. ToLower
// rather than fuzzy.Fold, which would also equate the long s with the s
// and the final sigma with the ordinary one, because this is not only a
// key: it is the name a run selects an agent by, prints in the journal,
// and shows in the launcher. Folding to the smallest rune of each orbit
// turns "işık" into "IŞIK", so the two would have to disagree about what
// the operator wrote.
func foldName(s string) string {
	return fuzzy.FoldKey(strings.TrimSpace(s))
}

// isValid reports whether name is a supported agent CLI, built in or defined.
func isValid(name string) bool {
	if isBuiltinTool(name) {
		return true
	}
	_, ok := CustomDef(name)
	return ok
}

// UnknownToolError is an agent name that is neither built in nor defined.
// Its own type because --suggest-agent takes a different set of names than
// Error lists.
type UnknownToolError struct{ Tool string }

func (e UnknownToolError) Error() string {
	return e.Describe("mixed for all")
}

// Describe is Error with the caller's own last alternative.
func (e UnknownToolError) Describe(also string) string {
	return fmt.Sprintf("unknown tool: %q%s (valid: %s, or %s)",
		e.Tool, didYouMean(e.Tool), strings.Join(AllNames(), ", "), also)
}

// didYouMean names the agent closest to an unrecognized one, as a suffix for
// the error that rejects it, or "" when nothing is near enough to guess.
func didYouMean(tool string) string {
	c := fuzzy.Suggest(tool, AllNames())
	if c == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", c)
}

// AllNames lists every usable agent name, built in and defined, in order.
func AllNames() []string {
	out := append([]string(nil), Valid...)
	out = append(out, CustomNames()...)
	fuzzy.Sort(out)
	return out
}

// takesModel reports whether the agent accepts a model on the command line.
func takesModel(tool string) bool {
	d, custom := CustomDef(tool)
	return takesModelDef(tool, d, custom)
}

func takesModelDef(tool string, d Custom, custom bool) bool {
	if custom {
		return len(d.Model) > 0 || containsPlaceholder(d.Argv, modelPlaceholder)
	}
	return !noModel[foldName(tool)]
}

// effortFlags is the per-CLI flag that pins a reasoning effort. Every entry
// was read from that CLI's own --help, like streamFlags: an unverified flag
// makes the agent exit instead of run, so CLIs that could not be checked on a
// real installation have no entry and refuse @effort at parse time.
var effortFlags = map[string]string{
	"claude":     "--effort",           // low, medium, high, xhigh, max
	"codex":      "-c",                 // model_reasoning_effort TOML override
	"opencode":   "--variant",          // provider-specific: high, max, minimal, ...
	"microagent": "--reasoning-effort", // minimal, low, medium, high, none
}

// takesEffort reports whether the agent accepts a reasoning effort on the
// command line.
func takesEffort(tool string) bool {
	d, custom := CustomDef(tool)
	return takesEffortDef(tool, d, custom)
}

func takesEffortDef(tool string, d Custom, custom bool) bool {
	if custom {
		return len(d.Effort) > 0 || containsPlaceholder(d.Argv, effortPlaceholder)
	}
	return effortFlags[foldName(tool)] != ""
}

func containsPlaceholder(argv []string, want string) bool {
	return slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, want) })
}

// IsOptIn reports whether the agent must be named explicitly to be used.
func IsOptIn(tool string) bool {
	if optIn[foldName(tool)] {
		return true
	}
	if d, ok := CustomDef(tool); ok {
		return d.OptIn
	}
	return false
}

// isOptInDef is IsOptIn over a definition already fetched, so a caller
// walking every name fetches each definition once (see Installed). The
// builtin optIn table still wins for a tool with no definition, exactly as
// IsOptIn's does.
func isOptInDef(tool string, d Custom, custom bool) bool {
	if optIn[foldName(tool)] {
		return true
	}
	return custom && d.OptIn
}

// binaryOfDef is Binary over a definition already fetched. ok reports a
// custom definition with a non-empty Argv, the only case Binary reads the
// definition for.
func binaryOfDef(tool string, d Custom, custom bool) (bin string, ok bool) {
	if custom && len(d.Argv) > 0 {
		bin = d.Argv[0]
		if needsExpand(bin) {
			if expanded, err := gauntlethome.ExpandPath(bin); err == nil && expanded != "" {
				return expanded, true
			}
		}
		return bin, true
	}
	// Folded, so Binary("CLAUDE") is the executable "claude", not the raw
	// spelling: a hand-built Spec's tool is the same identity ParseSpecs
	// folds (see Label).
	return foldName(tool), false
}

// Empty PATH slots and "." mean cwd, and relative slots mean $CWD/<slot>:
// after a cd into the review target, either one would pick up a planted
// executable with the same name as an agent. runx.AbsPATH drops them (and
// supplies the empty-PATH fallback), so an agent and the git it drives are
// resolved the same way; it also keys the memo below.

// The cache is keyed by the PATH it was filled from, and every entry is looked
// up on that same PATH: a memo that outlives its input answers for a machine
// that no longer exists, and one filled from a PATH other than its key answers
// for one that never was.
var (
	resolveMu    sync.RWMutex
	resolvePath  string
	resolveCache = map[string]string{}
)

// resolveLookup answers from the cache, refilling it when PATH has changed
// since it was built.
func resolveLookup(name, path string) (string, bool) {
	resolveMu.RLock()
	defer resolveMu.RUnlock()
	if resolvePath != path {
		return "", false
	}
	got, ok := resolveCache[name]
	return got, ok
}

func resolveStore(name, path, found string) {
	resolveMu.Lock()
	defer resolveMu.Unlock()
	if resolvePath != path {
		resolvePath, resolveCache = path, map[string]string{}
	}
	resolveCache[name] = found
}

// Resolve returns the absolute path of an executable found on a
// cwd-independent PATH, or "" when it is not installed. Results are memoized:
// doctor and auto-detection probe the same names repeatedly.
//
// The memo and the concurrent fan-out in ResolveMany are the only thing this
// package adds. The rule the answer is computed by, the absolute-only PATH and
// what runs on it, is runx's, so an agent and the git it drives cannot be
// resolved by two walkers that answer differently.
func Resolve(name string) string {
	return resolveIn(name, runx.AbsPATH())
}

// resolveIn is Resolve against one AbsPATH snapshot. ResolveMany takes the
// snapshot once for the whole fan-out: calling AbsPATH per name re-read the
// environment and re-compared the memo key per probe, and -- the point the
// snapshot matters for -- a PATH change mid-fan-out would file answers for
// two different PATHs in one result map. One snapshot makes the fan-out one
// PATH's answers, and each probe still memoizes under that PATH.
func resolveIn(name, path string) string {
	if got, ok := resolveLookup(name, path); ok {
		return got
	}
	found := runx.LookPathIn(path, name)
	resolveStore(name, path, found)
	return found
}

// resolveProbeLimit caps the concurrent stat walk ResolveMany fans out over.
// The pool bounds the open descriptors, not the goroutine count.
const resolveProbeLimit = 32

// ResolveMany probes names concurrently and returns the installed subset as a
// name -> absolute path map. Doctor asks about every bundled review's tools,
// which is well over a hundred names, and one pool of goroutines beats a
// serial stat walk over all of them.
func ResolveMany(names []string) map[string]string {
	// One probe per distinct name: a duplicate pays no second goroutine,
	// semaphore slot, or Resolve lookup for an answer already in flight.
	// First-seen order is kept so the fan-out names are the caller's names.
	seen := make(map[string]bool, len(names))
	uniq := make([]string, 0, len(names))
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			uniq = append(uniq, n)
		}
	}
	out := make(map[string]string, len(uniq))
	path := runx.AbsPATH()
	// Names already memoized for this PATH need no probe at all: answer
	// them inline, verbatim from the memo Resolve would read, and fan out
	// only over true misses. Repeated batches (Installed, doctor, then
	// tools) are then mostly table lookups instead of a goroutine and
	// semaphore slot per name.
	var misses []string
	resolveMu.RLock()
	if resolvePath == path {
		for _, n := range uniq {
			if p, ok := resolveCache[n]; ok {
				if p != "" {
					out[n] = p
				}
			} else {
				misses = append(misses, n)
			}
		}
	} else {
		misses = uniq
	}
	resolveMu.RUnlock()
	if len(misses) == 0 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, resolveProbeLimit)
	for _, n := range misses {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			if p := resolveIn(n, path); p != "" {
				mu.Lock()
				out[n] = p
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return out
}

// needsExpand reports whether an executable names something ExpandPath has to
// resolve: a home-relative path, or one carrying an environment reference.
func needsExpand(p string) bool {
	return strings.HasPrefix(p, "~") || strings.Contains(p, "$")
}

// Binary returns the executable name or path for an agent tool.
// For built-in agents, this is the tool name itself.
// For custom agents, it is the first argument of the agent's Argv definition.
func Binary(tool string) string {
	def, custom := CustomDef(tool)
	bin, _ := binaryOfDef(tool, def, custom)
	return bin
}

// BinaryError reports why Binary's answer for a custom agent is not usable:
// an executable naming a variable the operator has not exported, which the
// launch path refuses and detection cannot. The reason is kept rather than
// dropped, because detection has to answer before anything can be refused,
// and an unexpanded "$AGENT_ROOT/bin/agent" resolves against the working
// directory to nothing. Without this the agent is reported as an uninstalled
// CLI, and the operator is told to install one whose real problem is one
// unset variable. A built-in tool, a name needing no expansion, and one that
// expanded all report nil.
func BinaryError(tool string) error {
	def, ok := CustomDef(tool)
	if !ok || len(def.Argv) == 0 || !needsExpand(def.Argv[0]) {
		return nil
	}
	expanded, err := gauntlethome.ExpandPath(def.Argv[0])
	if err != nil {
		return err
	}
	if expanded == "" {
		return fmt.Errorf("executable %q expanded to nothing", def.Argv[0])
	}
	return nil
}

// Installed lists agents eligible for auto-detection and "mixed", in name
// order. Discovery is PATH-based: an agent whose binary is not on PATH under
// its own name must be named explicitly (see --bin).
func Installed() []Spec {
	all := AllNames()
	// One definition fetch per name serves both questions (opt-in and
	// executable): CustomDef clones a custom definition's slices, so
	// IsOptIn+Binary per name paid that clone plus a locked registry scan
	// and three foldName normalizations twice.
	names := make([]string, 0, len(all))
	bins := make([]string, 0, len(all))
	for _, t := range all {
		def, custom := CustomDef(t)
		if isOptInDef(t, def, custom) {
			continue
		}
		names = append(names, t)
		bin, _ := binaryOfDef(t, def, custom)
		bins = append(bins, bin)
	}
	found := ResolveMany(bins)
	specs := make([]Spec, 0, len(names))
	for i, t := range names {
		// bins[i] already holds Binary(t) from the pass above, so the
		// lookup does not expand a custom agent's executable a second time.
		if found[bins[i]] != "" {
			specs = append(specs, Spec{Tool: t})
		}
	}
	return specs
}

var dshModelRe = regexp.MustCompile(`^[A-Za-z0-9._/:-]+$`)

// effortRe bounds what an @effort may look like. Values are not enumerated,
// levels are provider-specific (opencode's "minimal" is not in Anthropic's
// set), so like a model id the value travels verbatim and the CLI rejects
// what it does not serve, but the charset is pinned because the value lands
// on an argv in a flag value position, where no shell can read it as
// anything else, so the bound is about whitespace and separators. The first
// character is alphanumeric for the other half of that: a leading dash
// would read as the next flag to the CLI (`--effort -x`), the same refusal
// validateModel makes for a model.
var effortRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ParseSpecs parses a comma-separated agent list ("claude", "mixed",
// "claude:opus,codex:gpt-5-codex,claude:opus@xhigh"), preserving order and
// dropping duplicates. The part after the last "@" is a reasoning effort;
// ":" and "/" both occur inside model ids, so "@" is the one separator left.
func ParseSpecs(s string) ([]Spec, error) {
	var specs []Spec
	seen := map[Spec]bool{}
	add := func(sp Spec) {
		if !seen[sp] {
			seen[sp] = true
			specs = append(specs, sp)
		}
	}
	for raw := range strings.SplitSeq(s, ",") {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if err := parseEntry(entry, add); err != nil {
			return nil, err
		}
	}
	if len(specs) == 0 {
		return nil, errors.New("no agents specified")
	}
	return specs, nil
}

// parseEntry resolves one comma-separated entry and hands every spec it names
// to add: one for a named tool, every installed agent for a set keyword.
func parseEntry(entry string, add func(Spec)) error {
	tool, model, hasModel := strings.Cut(entry, ":")
	var effort string
	if hasModel {
		model, effort = cutEffort(model)
	} else {
		tool, effort = cutEffort(tool)
	}
	// NFC before the case fold, the order every other name lookup uses: a
	// terminal may hand over the decomposed spelling of a name a definition
	// stored composed, and without this the two never meet. The Spec is the
	// name everything downstream keys on, so an unnormalized one turns one
	// agent into two pool entries and a --bin override into a miss.
	tool = foldName(tool)
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	if tool == "mixed" || tool == "random" || tool == "all" {
		// The keyword names a set, not one CLI: there is nothing to pin a
		// model or effort on, and falling through to the unknown-tool error
		// would call "mixed" unknown and valid in the same sentence.
		if hasModel || strings.Contains(entry, "@") {
			return fmt.Errorf("%q selects every installed agent and cannot pin a model or effort: %q", tool, entry)
		}
		inst := Installed()
		if len(inst) == 0 {
			return fmt.Errorf("%q matched no installed tools (supported: %s)",
				entry, strings.Join(sortedValid(), ", "))
		}
		for _, sp := range inst {
			add(sp)
		}
		return nil
	}
	// One definition fetch serves the validity, model and effort checks:
	// CustomDef clones a custom definition's slices, so isValid+takesModel+
	// takesEffort paid that clone thrice per entry. Error precedence is
	// unchanged (valid, then model support, then the checks below).
	def, custom := CustomDef(tool)
	if !isBuiltinTool(tool) && !custom {
		return UnknownToolError{tool}
	}
	if !takesModelDef(tool, def, custom) && (model != "" || hasModel) {
		return fmt.Errorf("%s does not support specifying a model: %q", tool, entry)
	}
	if hasModel && model == "" {
		return fmt.Errorf("empty model after %q in %q", ":", entry)
	}
	if model != "" {
		if err := validateModel(model); err != nil {
			return fmt.Errorf("invalid model in %q: %w", entry, err)
		}
	}
	if effort != "" {
		if err := validateEffort(tool, entry, effort, def, custom); err != nil {
			return err
		}
	} else if strings.Contains(entry, "@") {
		return fmt.Errorf("empty effort after %q in %q", "@", entry)
	}
	// The dsh model is spliced into a generated YAML overlay; keep the
	// charset too narrow to escape the quoted scalar.
	if tool == "dsh" && model != "" && !dshModelRe.MatchString(model) {
		return fmt.Errorf("invalid dsh model name: %q (letters, digits, . _ / : -)", model)
	}
	add(Spec{Tool: tool, Model: model, Effort: effort})
	return nil
}

func validateEffort(tool, label, effort string, def Custom, custom bool) error {
	if !takesEffortDef(tool, def, custom) {
		return fmt.Errorf("%s does not support specifying a reasoning effort: %q", tool, label)
	}
	if !effortRe.MatchString(effort) {
		return fmt.Errorf("invalid effort in %q: %q (letters, digits, . _ -)", label, effort)
	}
	return nil
}

// cutEffort splits "model@effort" (or "tool@effort") on the last "@". Model
// ids can carry "@" themselves (Vertex-style version pins), which is why the
// last one wins: the effort level itself never contains one.
func cutEffort(s string) (base, effort string) {
	base, effort, ok := strings.CutLast(s, "@")
	if !ok {
		return s, ""
	}
	return base, effort
}

func sortedValid() []string {
	out := append([]string(nil), Valid...)
	fuzzy.Sort(out)
	return out
}

// BuildOpts tunes one command line.
type BuildOpts struct {
	Continue bool            // resume this agent's most recent session in this directory
	Binary   string          // --bin override: same argv, different executable
	Context  context.Context // cancellation for executable capability probes; nil uses Background
	// Stream asks for machine-readable output where the agent has it. Agents
	// without one are unaffected, so a caller can set this unconditionally.
	Stream bool
	// Timeout is the bound the caller will wait. agy exits on its own
	// --print-timeout (default 5m0s) unless this is forwarded; other agents
	// ignore it. Zero leaves the CLI default.
	Timeout time.Duration
	// Dir is the absolute path of the working directory the agent will run
	// in. Most CLIs derive their workspace from the process cwd, so it is
	// only the process Dir. agy needs --add-dir to know which tree it
	// operates on; without it the model hallucinates paths. Empty leaves the
	// flag out, which is fine only when Dir matches a directory agy already
	// knows (the user's checkout, not a worktree cut for this review).
	Dir string
	// Now is the clock the argv's own memos age against: whether a failed dsh
	// provider probe is retried, and which overlay files the cache sweep
	// removes. Nil means time.Now. It is the run's clock, so the argv a
	// replay builds does not depend on how long an earlier attempt took.
	Now func() time.Time
}

// maxPromptArg bounds one exec argument. A composed prompt travels as a
// single argv element, and Linux refuses the whole exec with E2BIG once one
// argument passes MAX_ARG_STRLEN (32 pages, about 128 KiB). Prompt files are
// accepted well past that, so without this check an oversized review would
// fail at launch on every agent instead of failing here, once, by name.
// The margin below MAX_ARG_STRLEN leaves room for the flags around it.
const maxPromptArg = 120 << 10

// validateSpec is the Spec invariant every entry point shares. ParseSpecs
// enforces it for text it parses; BuildCmd enforces it again because a Spec
// is a plain struct a caller can build directly (the runner's Config.Agents
// is one), and a builder that silently dropped an unsupported pin or spliced
// a leading-dash model in as the next flag would run a different agent than
// the label every log line names.
//
// validateSpecDef is validateSpec over a definition already fetched, so
// BuildCmd's one fetch serves validation and the argv build instead of
// re-fetching (and re-cloning) per check.
func validateSpecDef(spec Spec, def Custom, custom bool) error {
	if !isBuiltinTool(spec.Tool) && !custom {
		return fmt.Errorf("unknown tool: %s", spec.Tool)
	}
	if spec.Model != "" {
		if !takesModelDef(spec.Tool, def, custom) {
			return fmt.Errorf("%s does not support specifying a model: %q", spec.Tool, spec.Label())
		}
		if err := validateModel(spec.Model); err != nil {
			return err
		}
		if spec.Tool == "dsh" && !dshModelRe.MatchString(spec.Model) {
			return fmt.Errorf("invalid dsh model name: %q (letters, digits, . _ / : -)", spec.Model)
		}
	}
	if spec.Effort != "" {
		return validateEffort(spec.Tool, spec.Label(), spec.Effort, def, custom)
	}
	return nil
}

// BuildCmd returns the argv that runs one prompt headlessly through spec.
func BuildCmd(spec Spec, prompt string, opts BuildOpts) ([]string, error) {
	// Canonicalize the tool the way ParseSpecs does (foldName: trim, NFC,
	// lowercase, NFC). A Spec is a plain struct a caller can build directly
	// (the runner's Config.Agents is one); without this a hand-built
	// Spec{Tool: "CLAUDE"} passed CustomDef's folded lookup, then missed
	// every raw-keyed table below (noModel, effortFlags, streamFlags,
	// subcommand, and buildBuiltin's switch) and was refused as unknown,
	// while the same name parsed from text launched fine.
	spec.Tool = foldName(spec.Tool)
	def, custom := CustomDef(spec.Tool)
	if err := validateSpecDef(spec, def, custom); err != nil {
		return nil, err
	}
	var (
		cmd []string
		err error
	)
	if custom {
		cmd = buildCustom(def, spec, prompt, opts)
	} else if cmd, err = buildBuiltin(spec, prompt, opts); err != nil {
		return nil, err
	}
	if opts.Stream {
		if flags, ok := streamFlags[spec.Tool]; ok {
			cmd = splice(cmd, flagInsertAt(spec.Tool), flags)
		}
	}
	if opts.Continue {
		if flags, ok := continueFlags[spec.Tool]; ok {
			cmd = splice(cmd, flagInsertAt(spec.Tool), flags)
		}
	}
	// agy is the one CLI that is told the run's bound and the tree it works
	// in rather than deriving either from the process. Both flags land in the
	// same place, so one test for the tool carries them: a second spelling of
	// "is this agy" is one a flag added later forgets.
	if spec.Tool == "agy" {
		if opts.Timeout > 0 {
			cmd = splice(cmd, flagInsertAt(spec.Tool),
				[]string{"--print-timeout", opts.Timeout.String()})
		}
		if opts.Dir != "" {
			cmd = splice(cmd, flagInsertAt(spec.Tool),
				[]string{"--add-dir", opts.Dir})
		}
	}
	if opts.Binary != "" && len(cmd) > 0 {
		cmd[0] = opts.Binary
	} else if len(cmd) > 0 && needsExpand(cmd[0]) {
		expanded, err := gauntlethome.ExpandPath(cmd[0])
		if err != nil {
			return nil, fmt.Errorf("custom agent %q executable %s: %w", spec.Tool, cmd[0], err)
		}
		cmd[0] = expanded
	}
	// A path-form executable that is still relative after expansion would
	// resolve against the child's working directory (the reviewed tree) at
	// exec. Registration refuses one written relative; this is the same
	// refusal at launch, where a $VAR that expands to a relative path lands.
	if len(cmd) > 0 && opts.Binary == "" && strings.ContainsRune(cmd[0], filepath.Separator) && !filepath.IsAbs(cmd[0]) {
		return nil, fmt.Errorf("custom agent %q executable %q is relative; use an absolute path or a bare name resolved on PATH", spec.Tool, cmd[0])
	}
	for _, a := range cmd {
		if len(a) > maxPromptArg {
			return nil, fmt.Errorf("an argument is %d bytes, over the %d-byte "+
				"single-argument exec limit: the composed prompt cannot be dispatched, "+
				"shorten or split it", len(a), maxPromptArg)
		}
	}
	return cmd, nil
}

type builtinCmd struct {
	base         []string
	modelFlag    string
	effortFlag   string
	effortFormat string
	promptFlag   string
}

var builtinCmds = map[string]builtinCmd{
	"claude":       {base: []string{"claude", "--dangerously-skip-permissions"}, modelFlag: "--model", effortFlag: effortFlags["claude"], promptFlag: "-p"},
	"gemini":       {base: []string{"gemini", "-y"}, modelFlag: "-m", promptFlag: "-p"},
	"qwen":         {base: []string{"qwen", "-y"}, modelFlag: "-m", promptFlag: "-p"},
	"codex":        {base: []string{"codex", "exec", "--dangerously-bypass-approvals-and-sandbox"}, modelFlag: "-m", effortFlag: effortFlags["codex"], effortFormat: "model_reasoning_effort=%q"},
	"grok":         {base: []string{"grok", "--permission-mode", "bypassPermissions"}, modelFlag: "-m", promptFlag: "-p"},
	"agy":          {base: []string{"agy", "--dangerously-skip-permissions"}, promptFlag: "-p"},
	"cursor-agent": {base: []string{"cursor-agent", "--print", "-f"}, modelFlag: "--model"},
	// Model and permissions come from clanker's own config; resuming needs
	// an explicit session id, so it stays out of continueFlags.
	"clanker": {base: []string{"clanker", "run"}},
	// `crush run` is the non-interactive mode, and it auto-approves the
	// session's tool permissions itself (app.RunNonInteractive calls
	// AutoApproveSession); the interactive --yolo flag is not accepted
	// here and would make it exit instead of run. --quiet drops the
	// spinner, whose repaints are noise in a captured stream.
	"crush": {base: []string{"crush", "run", "--quiet"}, modelFlag: "-m"},
	// -p refuses --auto/--yolo; prompt mode is already non-interactive and
	// auto-approves tool calls.
	"kimi": {base: []string{"kimi"}, modelFlag: "-m", promptFlag: "-p"},
	// No approval flag and no resume: the binary has neither, and every
	// tool it calls is already non-interactive. It prints one JSON usage
	// line per response on stdout by itself, so there is no stream flag to
	// inject either; -p keeps a prompt that starts with "-" from being
	// read as a flag.
	"microagent": {base: []string{"microagent"}, modelFlag: "--model", effortFlag: effortFlags["microagent"], promptFlag: "-p"},
	// -p is the one-shot prompt mode, which never opens the TUI. Its
	// documented permission default is yolo; pinning it keeps a changed
	// default from pausing on an approval that closed stdin cannot give.
	// No model flag exists: the model is the default zcode saves itself.
	"zcode": {base: []string{"zcode", "--mode", "yolo"}, promptFlag: "-p"},
}

func buildBuiltin(spec Spec, prompt string, opts BuildOpts) ([]string, error) {
	if tmpl, ok := builtinCmds[spec.Tool]; ok {
		cmd := make([]string, 0, len(tmpl.base)+6)
		cmd = append(cmd, tmpl.base...)
		if spec.Model != "" && tmpl.modelFlag != "" {
			cmd = append(cmd, tmpl.modelFlag, spec.Model)
		}
		if spec.Effort != "" && tmpl.effortFlag != "" {
			val := spec.Effort
			if tmpl.effortFormat != "" {
				val = fmt.Sprintf(tmpl.effortFormat, val)
			}
			cmd = append(cmd, tmpl.effortFlag, val)
		}
		if tmpl.promptFlag != "" {
			cmd = append(cmd, tmpl.promptFlag)
		}
		return append(cmd, prompt), nil
	}
	var cmd []string
	switch spec.Tool {
	case "dsh":
		// Permissions come from the headless profile's config; dsh:model pins
		// the model via a generated --patch overlay. When the launcher is not
		// on PATH, fall back to bunx, which fetches the pinned package spec on
		// first use; that network fetch is why auto-detection ignores the
		// fallback.
		base := []string{"dsh"}
		if opts.Binary == "" && Resolve("dsh") == "" {
			bunx := Resolve("bunx")
			if bunx == "" {
				bunx = "bunx"
			}
			base = []string{bunx, dshBunxFetchFlag, DshNpmContentAgeFlag, DshNpmPackage}
		} else if opts.Binary != "" {
			// The override replaces cmd[0] after this returns, so the probe
			// has to run it too: reading the provider off whatever dsh is on
			// PATH pins a model against a config the review never loads.
			base[0] = opts.Binary
		}
		cmd = append(append([]string{}, base...), "--profile", "headless")
		if spec.Model != "" {
			provider, model := splitProvider(spec.Model)
			if provider == "" {
				// One probe keeps the provider and its failure together:
				// re-invoking to recover a dropped error is only safe while
				// the memo holds, and pairs two outcomes with one condition.
				p, perr := dshDefaultProvider(base, opts.Now)
				if perr != nil {
					return nil, fmt.Errorf("cannot determine the dsh provider for model %q: %w; "+
						"use dsh:<provider>/<model>", spec.Model, perr)
				}
				provider = p
			}
			if provider == "" {
				return nil, fmt.Errorf("cannot determine the dsh provider for model %q; use dsh:<provider>/<model>", spec.Model)
			}
			patch, err := dshModelPatch(provider, model, opts.Now)
			if err != nil {
				return nil, err
			}
			cmd = append(cmd, "--patch", patch)
		}
		cmd = append(cmd, prompt)
	case "opencode":
		cmd = []string{"opencode", "run", "--auto"}
		model := spec.Model
		v2, err := openCodeV2(opts.Context, opts.Binary, opts.Dir)
		if err != nil {
			return nil, err
		}
		if v2 {
			cmd = append(cmd, "--standalone")
			if model != "" {
				provider, rest, ok := strings.Cut(model, "/")
				id, variant, hasVariant := strings.Cut(rest, "#")
				if !ok || provider == "" || strings.Contains(provider, "#") || id == "" || (hasVariant && (variant == "" || strings.Contains(variant, "#"))) {
					return nil, errors.New("opencode 2 model must use provider/model[#variant]")
				}
			}
		}
		if v2 && spec.Effort != "" {
			if model == "" {
				return nil, errors.New("opencode 2 requires an explicit model when selecting a variant")
			}
			if strings.Contains(model, "#") {
				return nil, errors.New("opencode 2 variant must be specified either in the model or as effort, not both")
			}
			if strings.Contains(spec.Effort, "#") {
				return nil, errors.New("opencode 2 variant cannot contain #")
			}
			model += "#" + spec.Effort
		}
		if model != "" {
			cmd = append(cmd, "-m", model)
		}
		if spec.Effort != "" && !v2 {
			// opencode calls it a model variant; it is the same knob.
			cmd = append(cmd, effortFlags["opencode"], spec.Effort)
		}
		cmd = append(cmd, prompt)
	default:
		return nil, fmt.Errorf("unknown tool: %s", spec.Tool)
	}
	return cmd, nil
}

// opencodeV2Memo caches one successful help probe per executable. The probe
// is a subprocess per BuildCmd otherwise — once per review attempt, and again
// for a commit or suggest launch — while its answer is a property of the
// binary, like the dsh provider probe's. The key is the resolved path with
// the file's size and mtime beside it: a binary replaced mid-run (the tests
// rewrite one in place) must not keep being answered for from before the
// swap, and a bare name has more than one file it could resolve to, so the
// probe resolves it through Resolve first. A failed probe is never cached:
// a missing or hung binary is evidence about a moment, not about the install,
// and the next launch must get its own chance to say so.
var opencodeV2Memo = struct {
	sync.Mutex
	vals map[opencodeV2Key]bool
}{vals: map[opencodeV2Key]bool{}}

type opencodeV2Key struct {
	path  string
	size  int64
	mtime time.Time // the executable's ModTime, compared as a time
}

// openCodeV2Key names the executable binary as it stands now, resolved the
// way a launch resolves it. ok=false leaves the probe uncached and keyless:
// an unresolvable name still runs (and fails) on its own, and a stat failure
// must not turn a would-be answer into a different error.
func openCodeV2Key(binary string) (opencodeV2Key, bool) {
	path := binary
	if !filepath.IsAbs(path) && !strings.ContainsRune(path, filepath.Separator) {
		if resolved := Resolve(path); resolved != "" {
			path = resolved
		}
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return opencodeV2Key{}, false
	}
	// ModTime as a time, not UnixNano: UnixNano overflows outside
	// 1678-2262, so a binary stamped before 1678 (or past 2262, where the
	// filesystem may hand back a clamped pre-epoch time) keyed on a
	// wrapped value another file's stamp can share.
	return opencodeV2Key{path: path, size: fi.Size(), mtime: fi.ModTime()}, true
}

// openCodeV2 detects the run command's model selector without assuming a
// version string, which may identify a development or custom build.
func openCodeV2(parent context.Context, binary, dir string) (bool, error) {
	if binary == "" {
		binary = "opencode"
	}
	key, keyed := openCodeV2Key(binary)
	if keyed {
		opencodeV2Memo.Lock()
		v2, cached := opencodeV2Memo.vals[key]
		opencodeV2Memo.Unlock()
		if cached {
			return v2, nil
		}
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "run", "--help")
	cmd.Dir = dir
	cmd.Env = runx.EnvIn(dir)
	out, errOut := runx.Bound(cmd, 64<<10, runx.WaitGrace)
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	if err := runx.Outcome(ctx, cmd.Run()); err != nil {
		return false, fmt.Errorf("cannot determine opencode variant syntax: %w: %s", err, runx.FirstLine(errOut.String()))
	}
	help := out.String() + "\n" + errOut.String()
	var v2 bool
	switch {
	case strings.Contains(help, "provider/model#variant"):
		v2 = true
	case strings.Contains(help, "--variant"):
	default:
		return false, errors.New("cannot determine opencode variant syntax from run --help")
	}
	if keyed {
		// Re-stat under the lock: the binary may have been replaced while
		// the probe ran, and caching its old answer under the new file's
		// key would pin the wrong syntax to it for the rest of the run.
		if now, ok := openCodeV2Key(binary); ok && now == key {
			opencodeV2Memo.Lock()
			if len(opencodeV2Memo.vals) >= 64 {
				clear(opencodeV2Memo.vals)
			}
			opencodeV2Memo.vals[key] = v2
			opencodeV2Memo.Unlock()
		}
	}
	return v2, nil
}

// flagInsertAt is where output and session flags go: directly after the
// executable, or after its subcommand when the CLI takes one.
func flagInsertAt(tool string) int {
	if _, sub := subcommand[foldName(tool)]; sub {
		return 2
	}
	return 1
}

// splice inserts flags after the first at elements of cmd, returning a fresh
// slice so the caller's argv is never aliased or overwritten in place. An at
// past the end (a subcommand tool whose argv somehow lacks the subcommand)
// clamps to the end instead of panicking the launch: the flags still land,
// after everything the builder produced.
func splice(cmd []string, at int, flags []string) []string {
	at = min(max(at, 0), len(cmd))
	out := make([]string, 0, len(cmd)+len(flags))
	out = append(out, cmd[:at]...)
	out = append(out, flags...)
	return append(out, cmd[at:]...)
}

var modelRe = regexp.MustCompile(`^[A-Za-z0-9._/:@#!+-]+$`)

func validateModel(model string) error {
	if model == "" {
		return errors.New("empty model")
	}
	if strings.HasPrefix(model, "-") {
		return fmt.Errorf("invalid model %q: must not start with '-'", model)
	}
	if !modelRe.MatchString(model) {
		return fmt.Errorf("invalid model %q: letters, digits, . _ / : @ # ! + - only", model)
	}
	return nil
}

func splitProvider(model string) (provider, name string) {
	provider, name, ok := strings.CutLast(model, "/")
	if !ok {
		return "", model
	}
	return provider, name
}

// ParseBin parses a TOOL=PATH override into (tool, absolute executable).
func ParseBin(s string) (string, string, error) {
	tool, path, ok := strings.Cut(s, "=")
	tool, path = strings.TrimSpace(tool), strings.TrimSpace(path)
	if !ok || tool == "" || path == "" {
		return "", "", errors.New("expected TOOL=PATH")
	}
	// The map the runner reads is keyed by the name ParseSpecs produces, so
	// the override is stored in that spelling and not the one typed here.
	tool = foldName(tool)
	if !isValid(tool) {
		return "", "", fmt.Errorf("unknown agent: %q%s (valid: %s)", tool, didYouMean(tool),
			strings.Join(AllNames(), ", "))
	}
	expanded, err := gauntlethome.ExpandPath(path)
	if err != nil {
		return "", "", err
	}
	// A path with a directory component is used as is; a bare name searches
	// PATH without cwd-relative entries. Either way the result is absolute
	// before any chdir, so a relative --bin cannot retarget into the tree.
	var resolved string
	if strings.ContainsRune(expanded, os.PathSeparator) {
		if p, err := exec.LookPath(expanded); err == nil {
			abs, absErr := filepath.Abs(p)
			if absErr != nil {
				return "", "", fmt.Errorf("cannot resolve %s: %w", p, absErr)
			}
			resolved = abs
		}
	} else {
		resolved = Resolve(expanded)
	}
	if resolved == "" {
		extra := ""
		if expanded != path {
			extra = fmt.Sprintf(" (expanded to %s)", expanded)
		}
		return "", "", fmt.Errorf("not an executable: %s%s", path, extra)
	}
	return tool, resolved, nil
}
