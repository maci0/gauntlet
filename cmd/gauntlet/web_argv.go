// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runx"
)

// webState is the Configure form's state, as posted by the web UI. Pointer
// fields distinguish "the form never said" (nil, omit) from an explicit
// value that happens to differ only by spelling. Everything else mirrors
// the picker's state names so the argv rules below stay a transcription of
// internal/ui/pick.go's argv(), reviewArgs(), and pickedAgents().
type webState struct {
	Dir        string   `json:"dir"`
	PromptDir  string   `json:"promptDir"`
	Selected   []string `json:"selectedReviews"`
	Exclude    []string `json:"exclude"`
	Append     string   `json:"append"`
	Paths      []string `json:"paths"`
	MaxReviews int      `json:"maxReviews"`

	SuggestOn        bool          `json:"suggestOn"`
	SuggestAgent     string        `json:"suggestAgent"`
	SuggestTimeout   string        `json:"suggestTimeout"`
	SelectedAgents   []webAgentSel `json:"selectedAgents"`
	BinOverrides     []string      `json:"binOverrides"`
	AgentCmds        []string      `json:"agentCmds"`
	ContinueSessions bool          `json:"continueSessions"`

	Jobs        int      `json:"jobs"`
	JobsTarget  string   `json:"jobsTarget"`
	Timeout     string   `json:"timeout"`
	Runtime     string   `json:"runtime"`
	TokenBudget int      `json:"tokenBudget"`
	UsageCmd    string   `json:"usageCmd"`
	UsageLimit  float64  `json:"usageLimit"`
	Retries     *int     `json:"retries"`
	Once        bool     `json:"once"`
	MaxLoops    int      `json:"maxLoops"`
	Seed        *webSeed `json:"seed"`

	Commit           bool   `json:"commit"`
	Push             bool   `json:"push"`
	MergeInto        string `json:"mergeInto"`
	Stacked          bool   `json:"stacked"`
	PRBase           string `json:"prBase"`
	PushRemote       string `json:"pushRemote"`
	ResolveConflicts *bool  `json:"resolveConflicts"`

	Yolo         bool     `json:"yolo"`
	Yes          bool     `json:"yes"`
	NoSandbox    bool     `json:"noSandbox"`
	SandboxWrite []string `json:"sandboxWrite"`

	LogFile  string `json:"logFile"`
	Quiet    bool   `json:"quiet"`
	Raw      bool   `json:"raw"`
	Stream   *bool  `json:"stream"`
	KeepRuns *int   `json:"keepRuns"`
	Semcode  bool   `json:"semcode"`
}

// webSeed is a --seed value from the page. The flag is a uint64, which a
// JavaScript number cannot carry exactly past 2^53, so the page sends a
// decimal string for a value that large; parseSeed reads either form, the
// same parser the flag uses, so the run gets the seed that was asked for.
type webSeed uint64

func (s *webSeed) UnmarshalJSON(b []byte) error {
	text := string(b)
	if len(text) > 0 && text[0] == '"' {
		if err := json.Unmarshal(b, &text); err != nil {
			return err
		}
	}
	n, err := parseSeed(text)
	if err != nil {
		return err
	}
	*s = webSeed(n)
	return nil
}

// webAgentSel is one ticked agent row: the installed tool and the form's
// model/effort pins for it.
type webAgentSel struct {
	Tool   string `json:"tool"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// webBuildCtx is everything buildWebArgv needs from the directory that
// --pick would have read: the installed agents in Installed() order, the
// review groups in pickGroups order (names only), the reserved-word list
// pick collapses against, the distinct review universe in first-seen
// order, and the tree probe. Tests build it from fixtures; the server
// builds it from Discover/pickGroups/treeState.
type webBuildCtx struct {
	Installed []agent.Spec
	Groups    []webReviewGroup
	Reserved  []string
	Known     []string
	Dirty     bool
	CPUs      int
}

type webReviewGroup struct {
	Name    string
	Reviews []string
}

// buildWebArgv renders the form state to argv and reports pick's blocked
// reasons verbatim. The argv is always returned (Launch refuses while
// blocked is non-empty, the preview shows both). Emission rules are
// pick's: internal/ui/pick.go argv() (order and suppressions),
// reviewArgs()/abbreviate(), pickedAgents(). Two deliberate divergences:
// --tui is never emitted, and --hot-reload=false is (below). Fields pick
// cannot express follow the same omit-on-default rule against the parser
// defaults.
func buildWebArgv(st webState, ctx webBuildCtx) (argv []string, blocked string) {
	// Server-side clamp, as pick clamps its stepper: the form's client-side
	// limit is not a boundary a direct API caller respects. The parser's
	// maxJobs ceiling bounds it too, so a CPU count above it (or none
	// advertised) never emits a --jobs the parser refuses.
	jobs := min(max(st.Jobs, 1), maxJobs)
	if ctx.CPUs > 0 && jobs > ctx.CPUs {
		jobs = ctx.CPUs
	}
	if len(ctx.Installed) == 0 {
		blocked = "no agent CLI is installed: install one (see: gauntlet doctor)"
	} else if ctx.Dirty && jobs > 1 && !st.Stacked {
		blocked = "concurrency above 1 needs a clean tree: commit or stash first, or set it back to 1"
	} else if reason := webComboBlocked(st, jobs); reason != "" {
		blocked = reason
	}

	add := func(v ...string) { argv = append(argv, v...) }

	if st.Dir != "" {
		add("-C", st.Dir)
	}
	if st.PromptDir != "" {
		add("--prompt-dir", st.PromptDir)
	}
	if st.SuggestOn {
		add("--suggest")
		if st.SuggestAgent != "" {
			add("--suggest-agent", st.SuggestAgent)
		}
		if !durIs(st.SuggestTimeout, defaultTimeout) && st.SuggestTimeout != "" {
			add("--suggest-timeout", st.SuggestTimeout)
		}
	}
	if r := webReviewArgs(st, ctx); r != "" {
		add("-r", r)
	}
	if a := webAgentArgs(st, ctx); a != "" {
		add("-a", a)
	}

	stacked := st.Stacked
	committing := !stacked && (st.Push || st.Commit)
	if jobs > 1 && !stacked {
		add("-j", strconv.Itoa(jobs))
	}
	if st.Once {
		add("--once")
	}
	if stacked {
		add("--stacked-prs")
	}
	if st.Commit && !st.Push && !stacked {
		add("--commit")
	}
	if st.Push && !stacked {
		add("--push")
	}
	if st.MergeInto != "" && committing {
		add("--merge-into", st.MergeInto)
	}
	if st.Yolo {
		add("--yolo")
	}

	// The launched run shares this process with the server. Hot reload
	// re-execs the process on a binary change, which would take the server
	// with it mid-run, so a web launch always opts out (the CLI default is
	// on). This is the second deliberate divergence from pick's argv.
	add("--hot-reload=false")

	// Fields with no picker row: omit-on-default against the parser's.
	if st.Timeout != "" && !durIs(st.Timeout, defaultTimeout) {
		add("--timeout", st.Timeout)
	}
	if st.Runtime != "" && !durIs(st.Runtime, 0) {
		add("--runtime", st.Runtime)
	}
	if st.TokenBudget != 0 {
		add("--token-budget", strconv.Itoa(st.TokenBudget))
	}
	if st.Retries != nil && *st.Retries != defaultRetries {
		add("--retries", strconv.Itoa(*st.Retries))
	}
	if st.MaxLoops != 0 {
		add("--max-loops", strconv.Itoa(st.MaxLoops))
	}
	if st.Seed != nil && *st.Seed != 0 {
		add("--seed", strconv.FormatUint(uint64(*st.Seed), 10))
	}
	if st.JobsTarget != "" {
		add("--jobs-target", st.JobsTarget)
	}
	if stacked && st.PRBase != "" {
		add("--pr-base", st.PRBase)
	}
	if stacked && st.PushRemote != "" && st.PushRemote != "origin" {
		add("--push-remote", st.PushRemote)
	}
	if len(st.Exclude) > 0 {
		add("-x", strings.Join(st.Exclude, ","))
	}
	if st.Append != "" {
		add("--append", st.Append)
	}
	if len(st.Paths) > 0 {
		add("--paths", strings.Join(st.Paths, ","))
	}
	if st.MaxReviews != 0 {
		add("--max-reviews", strconv.Itoa(st.MaxReviews))
	}
	for _, b := range st.BinOverrides {
		if b != "" {
			add("--bin", b)
		}
	}
	for _, c := range st.AgentCmds {
		if c != "" {
			add("--agent-cmd", c)
		}
	}
	if st.ContinueSessions {
		add("--continue-sessions")
	}
	if st.ResolveConflicts != nil && !*st.ResolveConflicts && !st.Yolo {
		add("--resolve-conflicts=false")
	}
	if st.NoSandbox {
		add("--no-sandbox")
	}
	for _, d := range st.SandboxWrite {
		if d != "" {
			add("--sandbox-write", d)
		}
	}
	if st.Yes {
		add("--yes")
	}
	if st.Semcode {
		add("--semcode")
	}
	if st.UsageCmd != "" {
		add("--usage-cmd", st.UsageCmd)
	}
	if st.UsageLimit != 0 {
		add("--usage-limit", strconv.FormatFloat(st.UsageLimit, 'f', -1, 64))
	}
	if st.KeepRuns != nil && *st.KeepRuns != defaultKeepRuns {
		add("--keep-runs", strconv.Itoa(*st.KeepRuns))
	}
	if st.LogFile != "" {
		add("--log", st.LogFile)
	}
	if st.Quiet {
		add("--quiet")
	}
	if st.Raw {
		add("--raw")
	}
	if st.Stream != nil && !*st.Stream {
		add("--stream=false")
	}
	return argv, blocked
}

// durIs reports whether raw parses (by the flag parser's own rules) to
// want. An unparseable value is never the default: it is emitted verbatim
// and the parser refuses it at launch with the real error.
func durIs(raw string, want time.Duration) bool {
	d, err := parseDuration(raw)
	return err == nil && d == want
}

// webReviewArgs transcribes pick's reviewArgs(): no -r when nothing is
// chosen, or everything is chosen without suggest; whole reserved groups
// collapse to the set name; the rest are abbreviated per review.
func webReviewArgs(st webState, ctx webBuildCtx) string {
	selected := map[string]bool{}
	for _, n := range st.Selected {
		selected[n] = true
	}
	chosen := 0
	for _, n := range ctx.Known {
		if selected[n] {
			chosen++
		}
	}
	if chosen == 0 || (!st.SuggestOn && chosen == len(ctx.Known)) {
		return ""
	}
	var parts []string
	covered := map[string]bool{}
	for _, g := range ctx.Groups {
		if len(g.Reviews) == 0 {
			continue
		}
		all := true
		for _, n := range g.Reviews {
			if !selected[n] {
				all = false
				break
			}
		}
		if !all || !slices.Contains(ctx.Reserved, g.Name) {
			continue
		}
		parts = append(parts, g.Name)
		for _, n := range g.Reviews {
			covered[n] = true
		}
	}
	for _, n := range ctx.Known {
		if selected[n] && !covered[n] {
			parts = append(parts, webAbbreviate(n, ctx.Reserved))
		}
	}
	return strings.Join(parts, ",")
}

// webAbbreviate is pick's abbreviate(): the stem without "-review",
// unless it has no suffix to drop or the stem is itself a reserved word.
func webAbbreviate(name string, reserved []string) string {
	short := strings.TrimSuffix(name, "-review")
	if short == name || slices.Contains(reserved, short) {
		return name
	}
	return short
}

// webAgentArgs transcribes pick's pickedAgents() + emission: the ticked
// installed agents in Installed() order, omitted when all or none are
// ticked (all means auto-detect) — unless a ticked agent carries a
// model/effort pin, which auto-detect cannot express, so the pin forces
// an explicit -a naming every ticked agent.
func webAgentArgs(st webState, ctx webBuildCtx) string {
	byTool := map[string]webAgentSel{}
	for _, s := range st.SelectedAgents {
		byTool[s.Tool] = s
	}
	var out []string
	pinned := false
	for _, spec := range ctx.Installed {
		if s, ok := byTool[spec.Tool]; ok {
			if s.Model != "" || s.Effort != "" {
				pinned = true
			}
			out = append(out, (agent.Spec{Tool: s.Tool, Model: s.Model, Effort: s.Effort}).Label())
		}
	}
	if len(out) == 0 || (len(out) == len(ctx.Installed) && !pinned) {
		return ""
	}
	return strings.Join(out, ",")
}

// webComboBlocked names the combinations the flag parser refuses, in
// builder terms, so the preview blocks Launch with the field to fix
// named instead of a parser error from another panel. jobs is the
// already-clamped count.
func webComboBlocked(st webState, jobs int) string {
	if st.Once && st.MaxLoops != 0 {
		return "--once conflicts with --max-loops: set one of them"
	}
	if st.ContinueSessions && (jobs > 1 || st.Stacked) {
		return "--continue-sessions conflicts with --jobs above 1 and --stacked-prs"
	}
	if st.JobsTarget != "" && (jobs <= 1 || st.Stacked || st.MergeInto != "") {
		return "--jobs-target needs --jobs above 1, no --stacked-prs, and no --merge-into"
	}
	if !st.Stacked && (st.PRBase != "" || (st.PushRemote != "" && st.PushRemote != "origin")) {
		return "--pr-base and --push-remote need --stacked-prs"
	}
	if (st.UsageCmd == "") != (st.UsageLimit == 0) {
		return "--usage-cmd and --usage-limit must be set together"
	}
	// The parser refuses negative counts and an out-of-range usage limit;
	// name them here so Launch is blocked with the field to fix, not a
	// parser error after the preview promised a run. Above-cap values the
	// parser clamps (retries, token budget) stay unblocked, as there.
	if st.TokenBudget < 0 {
		return "--token-budget must be >= 0"
	}
	if st.MaxLoops < 0 {
		return "--max-loops must be >= 0"
	}
	if st.MaxReviews < 0 {
		return "--max-reviews must be >= 0"
	}
	if st.Retries != nil && *st.Retries < 0 {
		return "--retries must be >= 0"
	}
	if st.KeepRuns != nil && *st.KeepRuns < 0 {
		return "--keep-runs must be >= 0"
	}
	if math.IsNaN(st.UsageLimit) || math.IsInf(st.UsageLimit, 0) ||
		st.UsageLimit < 0 || st.UsageLimit > maxUsageLimit {
		return "--usage-limit: want a percentage between 0 and 100"
	}
	if st.UsageCmd != "" {
		if fields := strings.Fields(st.UsageCmd); len(fields) == 0 {
			return "--usage-cmd is blank"
		} else if runx.LookPath(fields[0]) == "" {
			return "--usage-cmd: not an executable: " + fields[0]
		}
	}
	for _, b := range st.BinOverrides {
		if b == "" {
			continue
		}
		if _, _, err := agent.ParseBin(b); err != nil {
			return "--bin " + b + ": " + err.Error()
		}
	}
	// One copy for the loop: AllNames rebuilds and re-sorts the registry
	// per call, and this preview runs per form change.
	allNames := agent.AllNames()
	for _, c := range st.AgentCmds {
		if c == "" {
			continue
		}
		name, _, err := agent.ParseAgentCmd(c)
		if err != nil {
			return "--agent-cmd " + c + ": " + err.Error()
		}
		if slices.Contains(allNames, name) {
			return "--agent-cmd " + c + ": " + name + " is a built-in agent and cannot be redefined"
		}
	}
	for _, d := range st.SandboxWrite {
		if d == "" {
			return "--sandbox-write: directory must not be empty"
		}
		p, err := gauntlethome.ExpandPath(d)
		if err != nil {
			return "--sandbox-write " + d + ": " + err.Error()
		}
		if filepath.IsAbs(p) {
			info, err := os.Stat(p)
			if err != nil {
				return "--sandbox-write " + p + ": " + err.Error()
			}
			if !info.IsDir() {
				return "--sandbox-write: not a directory: " + p
			}
		}
	}
	if st.LogFile != "" {
		if strings.TrimSpace(st.LogFile) == "" {
			return "--log is empty"
		}
		expanded, err := gauntlethome.ExpandPath(strings.TrimSpace(st.LogFile))
		if err != nil {
			return "--log: " + err.Error()
		}
		if fi, err := os.Lstat(expanded); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return "--log " + expanded + ": is a symlink"
			}
			if fi.IsDir() {
				return "--log " + expanded + ": is a directory"
			}
			if !fi.Mode().IsRegular() {
				return "--log " + expanded + ": not a regular file"
			}
		} else if !os.IsNotExist(err) {
			return "--log " + expanded + ": " + err.Error()
		} else if fi, err := os.Stat(filepath.Dir(expanded)); err != nil || !fi.IsDir() {
			return "--log " + expanded + ": parent is not a directory"
		}
	}
	// Comma-joined emission would smuggle a second agent/path past the
	// form's intent (the parser re-splits on commas): refuse the entries
	// that would split.
	for _, s := range st.SelectedAgents {
		if strings.ContainsAny(s.Model+s.Effort, ", \t") {
			return "agent model/effort must not contain commas or spaces"
		}
		// The agent list reads the part after the last @ as the reasoning
		// effort, so a model pin carrying one is only expressible when an
		// effort follows it, and an effort can never contain one.
		if strings.Contains(s.Effort, "@") {
			return "agent effort must not contain @: it is the model@effort separator"
		}
		if s.Effort == "" && strings.Contains(s.Model, "@") {
			return "agent model containing @ needs a reasoning effort: the agent list reads the last @ as the effort"
		}
	}
	for _, e := range st.Exclude {
		if strings.Contains(e, ",") {
			return "--exclude entries must not contain commas"
		}
		if e == "" {
			return "--exclude entries must not be empty"
		}
	}
	for _, p := range st.Paths {
		if strings.Contains(p, ",") {
			return "--paths entries must not contain commas"
		}
		if !prompt.PathEntrySafe(p) {
			return "--paths entry is not a safe in-tree path: " + p
		}
	}
	if len(st.Append) > prompt.AppendInstructionMax {
		return "--append is over the cap: shorten it"
	}
	return ""
}
