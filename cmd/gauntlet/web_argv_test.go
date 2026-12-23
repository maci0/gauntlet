// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/prompt"

	"github.com/maci0/gauntlet/internal/agent"
)

// webFixture mirrors demoPicker in internal/ui/pick_test.go: two groups,
// two installed agents, the reserved list pick collapses against.
func webFixture() webBuildCtx {
	return webBuildCtx{
		CPUs:      8,
		Installed: []agent.Spec{{Tool: "claude"}, {Tool: "codex"}},
		Groups: []webReviewGroup{
			{Name: "quick", Reviews: []string{"sec-review", "code-review"}},
			{Name: "frontend", Reviews: []string{"ux-review", "a11y-review"}},
		},
		Reserved: []string{"quick", "frontend", "all", "suggest"},
		Known:    []string{"sec-review", "code-review", "ux-review", "a11y-review"},
	}
}

func webBaseState() webState {
	// demoPicker starts with nothing selected; the all-selected cases tick
	// explicitly. Both installed agents start ticked (auto-detect).
	return webState{
		Dir:            "/home/dev/project",
		Once:           true,
		Jobs:           1,
		SelectedAgents: []webAgentSel{{Tool: "claude"}, {Tool: "codex"}},
	}
}

func webAllReviews() []string {
	return []string{"sec-review", "code-review", "ux-review", "a11y-review"}
}

// TestBuildWebArgvPickParity mirrors TestPickComposesTheCommandItShows in
// internal/ui/pick_test.go case for case. Two deliberate divergences from
// pick's argv: --tui is never emitted (the server owns the terminal), and
// --hot-reload=false is always appended (a re-exec would kill the server
// mid-run).
func TestBuildWebArgvPickParity(t *testing.T) {
	cases := []struct {
		name string
		act  func(*webState)
		want string
	}{
		{"defaults are not spelled out", func(*webState) {},
			"-C /home/dev/project --once --hot-reload=false"},
		{"a whole set is named by its set", func(s *webState) {
			s.Selected = []string{"sec-review", "code-review"}
		}, "-C /home/dev/project -r quick --once --hot-reload=false"},
		{"suggest rides with what is ticked", func(s *webState) {
			s.Selected = []string{"ux-review"}
			s.SuggestOn = true
		}, "-C /home/dev/project --suggest -r ux --once --hot-reload=false"},
		{"suggest alone names no reviews", func(s *webState) {
			s.Selected = nil
			s.SuggestOn = true
		}, "-C /home/dev/project --suggest --once --hot-reload=false"},
		{"a suggest agent is only passed for a suggested run", func(s *webState) {
			s.SuggestAgent = "codex:gpt-5"
		}, "-C /home/dev/project --once --hot-reload=false"},
		{"the suggest agent rides along with suggest", func(s *webState) {
			s.SuggestOn = true
			s.SuggestAgent = "codex:gpt-5"
		}, "-C /home/dev/project --suggest --suggest-agent codex:gpt-5 --once --hot-reload=false"},
		{"gauntlet itself can be the suggester", func(s *webState) {
			s.SuggestOn = true
			s.SuggestAgent = "gauntlet"
		}, "-C /home/dev/project --suggest --suggest-agent gauntlet --once --hot-reload=false"},
		{"a single review is named by its short name", func(s *webState) {
			s.Selected = []string{"ux-review"}
		}, "-C /home/dev/project -r ux --once --hot-reload=false"},
		{"suggest preserves every explicitly selected review", func(s *webState) {
			s.Selected = webAllReviews()
			s.SuggestOn = true
		}, "-C /home/dev/project --suggest -r quick,frontend --once --hot-reload=false"},
		{"push implies commit, so only push is passed", func(s *webState) {
			s.Commit, s.Push = true, true
		}, "-C /home/dev/project --once --push --hot-reload=false"},
		{"a merge target without commits is not passed", func(s *webState) {
			s.MergeInto = "main"
		}, "-C /home/dev/project --once --hot-reload=false"},
		{"a merge target rides with the commits it moves", func(s *webState) {
			s.Commit, s.MergeInto = true, "main"
		}, "-C /home/dev/project --once --commit --merge-into main --hot-reload=false"},
		{"stacked PRs are a flag of their own", func(s *webState) {
			s.Stacked = true
		}, "-C /home/dev/project --once --stacked-prs --hot-reload=false"},
		{"stacked PRs drop commit, push, merge, and jobs", func(s *webState) {
			s.Commit, s.Push, s.MergeInto, s.Jobs, s.Stacked = true, true, "main", 4, true
		}, "-C /home/dev/project --once --stacked-prs --hot-reload=false"},
		{"leaving stacked PRs restores prior choices", func(s *webState) {
			s.Commit, s.MergeInto, s.Jobs = true, "main", 4
		}, "-C /home/dev/project -j 4 --once --commit --merge-into main --hot-reload=false"},
		{"a subset of agents is passed, all of them is not", func(s *webState) {
			s.SelectedAgents = []webAgentSel{{Tool: "claude"}}
		}, "-C /home/dev/project -a claude --once --hot-reload=false"},
		{"every agent means auto-detect", func(*webState) {},
			"-C /home/dev/project --once --hot-reload=false"},
		{"concurrency above one is passed", func(s *webState) {
			s.Jobs = 4
		}, "-C /home/dev/project -j 4 --once --hot-reload=false"},
		{"a seed past 2^53 keeps every digit", func(s *webState) {
			seed := webSeed(1<<63 + 1)
			s.Seed = &seed
		}, "-C /home/dev/project --once --hot-reload=false --seed 9223372036854775809"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := webBaseState()
			c.act(&st)
			argv, blocked := buildWebArgv(st, webFixture())
			if blocked != "" {
				t.Fatalf("blocked = %q, want none", blocked)
			}
			if got := strings.Join(argv, " "); got != c.want {
				t.Fatalf("argv is %q, want %q", got, c.want)
			}
		})
	}
}

// TestWebSeedReadsBothJSONForms pins the two spellings of --seed the page
// sends: a JSON number while it is exact in a JS number, a decimal string
// past 2^53, where a number would round. The string form is what keeps a
// uint64 seed from silently becoming a different one.
func TestWebSeedReadsBothJSONForms(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want uint64
	}{
		{`{"seed":12345}`, 12345},
		{`{"seed":"18446744073709551615"}`, math.MaxUint64},
		{`{"seed":"0x1f"}`, 31},
	} {
		var st webState
		if err := json.Unmarshal([]byte(tc.in), &st); err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		if st.Seed == nil || uint64(*st.Seed) != tc.want {
			t.Fatalf("%s: seed = %v, want %d", tc.in, st.Seed, tc.want)
		}
	}
	var st webState
	if err := json.Unmarshal([]byte(`{"seed":1.5}`), &st); err == nil {
		t.Fatal("a fractional seed decoded, want an error")
	}
}

func TestBuildWebArgvWebOnlyFields(t *testing.T) {
	intp := func(n int) *int { return &n }
	boolp := func(b bool) *bool { return &b }
	cases := []struct {
		name string
		act  func(*webState)
		want []string // substrings that must appear, in order, after --hot-reload=false
	}{
		{"parser defaults stay implicit", func(s *webState) {
			s.Timeout = "30m"
			s.Retries = intp(defaultRetries)
			s.KeepRuns = intp(defaultKeepRuns)
			s.MaxFixes = intp(prompt.DefaultMaxFixes)
			s.MaxFixLines = intp(prompt.DefaultMaxFixLines)
			s.ResolveConflicts = boolp(true)
			s.Stream = boolp(true)
		}, nil},
		{"fix limits are spelled", func(s *webState) {
			s.MaxFixes, s.MaxFixLines = intp(40), intp(0)
		}, []string{"--max-fixes 40", "--max-fix-lines 0"}},
		{"non-defaults are spelled", func(s *webState) {
			s.Timeout = "45m"
			s.Retries = intp(0)
			s.KeepRuns = intp(0)
			s.Stream = boolp(false)
		}, []string{"--timeout", "45m", "--retries", "0", "--keep-runs", "0", "--stream=false"}},
		{"resolve-conflicts off is emitted", func(s *webState) {
			s.ResolveConflicts = boolp(false)
		}, []string{"--resolve-conflicts=false"}},
		{"yolo suppresses resolve-conflicts=false", func(s *webState) {
			s.ResolveConflicts = boolp(false)
			s.Yolo = true
		}, []string{"--yolo"}},
		{"model and effort pins ride the agent label", func(s *webState) {
			s.SelectedAgents = []webAgentSel{{Tool: "codex", Model: "gpt-5", Effort: "high"}}
		}, []string{"-a", "codex:gpt-5@high"}},
		{"a pin forces -a even when every agent is ticked", func(s *webState) {
			s.SelectedAgents = []webAgentSel{
				{Tool: "claude", Model: "opus", Effort: "high"},
				{Tool: "codex"},
			}
		}, []string{"-a", "claude:opus@high,codex"}},
		{"a model pin with @ round-trips when an effort follows", func(s *webState) {
			s.SelectedAgents = []webAgentSel{{Tool: "codex", Model: "gpt-5@2024", Effort: "high"}}
		}, []string{"-a", "codex:gpt-5@2024@high"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := webBaseState()
			c.act(&st)
			argv, blocked := buildWebArgv(st, webFixture())
			if blocked != "" {
				t.Fatalf("blocked = %q, want none", blocked)
			}
			got := strings.Join(argv, " ")
			if strings.Count(got, "--hot-reload=false") != 1 {
				t.Fatalf("argv %q: want exactly one --hot-reload=false", got)
			}
			if c.want == nil {
				for _, f := range []string{"--timeout", "--retries", "--keep-runs", "--max-fixes", "--max-fix-lines", "--resolve-conflicts", "--stream"} {
					if strings.Contains(got, f) {
						t.Fatalf("argv %q: default %s spelled out", got, f)
					}
				}
				return
			}
			at := 0
			for _, w := range c.want {
				i := strings.Index(got[at:], w)
				if i < 0 {
					t.Fatalf("argv %q: missing %q after offset %d", got, w, at)
				}
				at += i + len(w)
			}
		})
	}
}

func TestBuildWebArgvBlocksRefusedFixLimits(t *testing.T) {
	negative, custom := -1, 40
	for _, tc := range []struct {
		fixes, lines *int
		yolo         bool
		want         string
	}{
		{&negative, nil, false, "--max-fixes must be >= 0"},
		{nil, &negative, false, "--max-fix-lines must be >= 0"},
		{&custom, nil, true, "conflict with --yolo"},
	} {
		st := webBaseState()
		st.MaxFixes, st.MaxFixLines, st.Yolo = tc.fixes, tc.lines, tc.yolo
		if _, blocked := buildWebArgv(st, webFixture()); !strings.Contains(blocked, tc.want) {
			t.Errorf("blocked = %q, want %q", blocked, tc.want)
		}
	}
}

func TestBuildWebArgvBlockedReasons(t *testing.T) {
	st := webBaseState()

	ctx := webFixture()
	ctx.Installed = nil
	if _, blocked := buildWebArgv(st, ctx); blocked != "no agent CLI is installed: install one (see: gauntlet doctor)" {
		t.Fatalf("no-agents blocked = %q", blocked)
	}

	st.Jobs = 4
	ctx = webFixture()
	ctx.Dirty = true
	if _, blocked := buildWebArgv(st, ctx); !strings.HasPrefix(blocked, "concurrency above 1 needs a clean tree") {
		t.Fatalf("dirty blocked = %q", blocked)
	}
	st.Stacked = true
	if _, blocked := buildWebArgv(st, ctx); blocked != "" {
		t.Fatalf("stacked on dirty tree blocked = %q, want none (stacked isolates)", blocked)
	}
}

func TestBuildWebArgvComboBlocked(t *testing.T) {
	cases := []struct {
		name string
		act  func(*webState)
		want string
	}{
		{"once with max-loops", func(s *webState) { s.MaxLoops = 3 }, "--once conflicts with --max-loops"},
		{"continue-sessions with jobs", func(s *webState) {
			s.ContinueSessions, s.Jobs = true, 4
		}, "--continue-sessions conflicts"},
		{"continue-sessions stacked", func(s *webState) {
			s.ContinueSessions, s.Stacked = true, true
		}, "--continue-sessions conflicts"},
		{"jobs-target at one job", func(s *webState) { s.JobsTarget = "HEAD" }, "--jobs-target needs"},
		{"jobs-target with merge-into", func(s *webState) {
			s.Jobs, s.JobsTarget, s.Commit, s.MergeInto = 2, "HEAD", true, "main"
		}, "--jobs-target needs"},
		{"pr-base without stacked", func(s *webState) { s.PRBase = "main" }, "need --stacked-prs"},
		{"usage cmd without limit", func(s *webState) { s.UsageCmd = "probe" }, "must be set together"},
		{"usage limit without cmd", func(s *webState) { s.UsageLimit = 80 }, "must be set together"},
		{"comma in model pin", func(s *webState) {
			s.SelectedAgents = []webAgentSel{{Tool: "claude", Model: "a,b"}}
		}, "must not contain commas"},
		{"@ in model pin without effort", func(s *webState) {
			s.SelectedAgents = []webAgentSel{{Tool: "claude", Model: "sonnet@20240620"}}
		}, "needs a reasoning effort"},
		{"@ in effort pin", func(s *webState) {
			s.SelectedAgents = []webAgentSel{{Tool: "claude", Model: "sonnet", Effort: "high@x"}}
		}, "must not contain @"},
		{"comma in paths entry", func(s *webState) {
			s.Paths = []string{"a,b"}
		}, "must not contain commas"},
		{"negative token budget", func(s *webState) {
			s.TokenBudget = -1
		}, "--token-budget must be >= 0"},
		{"negative max loops", func(s *webState) {
			s.Once = false
			s.MaxLoops = -1
		}, "--max-loops must be >= 0"},
		{"negative max reviews", func(s *webState) {
			s.MaxReviews = -1
		}, "--max-reviews must be >= 0"},
		{"negative retries", func(s *webState) {
			n := -1
			s.Retries = &n
		}, "--retries must be >= 0"},
		{"negative keep runs", func(s *webState) {
			n := -1
			s.KeepRuns = &n
		}, "--keep-runs must be >= 0"},
		{"usage limit over 100", func(s *webState) {
			s.UsageCmd = "/bin/true"
			s.UsageLimit = 101
		}, "percentage between 0 and 100"},
		{"blank usage cmd", func(s *webState) {
			s.UsageCmd = "   "
			s.UsageLimit = 80
		}, "--usage-cmd is blank"},
		{"missing usage cmd", func(s *webState) {
			s.UsageCmd = "/nonexistent-gauntlet-probe"
			s.UsageLimit = 80
		}, "not an executable"},
		{"missing bin path", func(s *webState) {
			s.BinOverrides = []string{"claude=/nonexistent-gauntlet-bin"}
		}, "not an executable"},
		{"unknown bin tool", func(s *webState) {
			s.BinOverrides = []string{"bogus=/bin/true"}
		}, "unknown agent"},
		{"agent-cmd redefines builtin", func(s *webState) {
			s.AgentCmds = []string{"claude=foo {prompt}"}
		}, "cannot be redefined"},
		{"second agent-cmd redefines builtin", func(s *webState) {
			s.AgentCmds = []string{"mine=foo {prompt},claude=foo {prompt}"}
		}, "cannot be redefined"},
		{"agent-cmd redefines builtin in another case", func(s *webState) {
			s.AgentCmds = []string{"Claude=foo {prompt}"}
		}, "cannot be redefined"},
		{"unknown second bin tool", func(s *webState) {
			s.BinOverrides = []string{"claude=/bin/sh,bogus=/bin/true"}
		}, "unknown agent"},
		{"agent-cmd without prompt", func(s *webState) {
			s.AgentCmds = []string{"myagent=foo"}
		}, "must contain {prompt}"},
		{"missing sandbox-write dir", func(s *webState) {
			s.SandboxWrite = []string{"/nonexistent-gauntlet-sandbox"}
		}, "--sandbox-write"},
		{"log parent missing", func(s *webState) {
			s.LogFile = "/nonexistent-gauntlet-dir/x.log"
		}, "--log"},
		{"escaping paths entry", func(s *webState) {
			s.Paths = []string{"../outside"}
		}, "--paths entry is not a safe"},
		{"append over cap", func(s *webState) {
			s.Append = strings.Repeat("x", 4097)
		}, "--append is over the cap"},
		{"append whitespace only", func(s *webState) {
			s.Append = "   "
		}, "--append is empty"},
		{"quiet with raw", func(s *webState) {
			s.Quiet = true
			s.Raw = true
		}, "--quiet conflicts with --raw"},
		{"sandbox-write with no-sandbox", func(s *webState) {
			s.NoSandbox = true
			s.SandboxWrite = []string{"."}
		}, "--sandbox-write conflicts with --no-sandbox"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := webBaseState()
			c.act(&st)
			_, blocked := buildWebArgv(st, webFixture())
			if !strings.Contains(blocked, c.want) {
				t.Fatalf("blocked = %q, want containing %q", blocked, c.want)
			}
		})
	}
}

// A comma ends a definition only before another NAME=, so one in an agent's
// arguments stays there and one entry can still define two agents.
func TestWebDryRunSplitsAgentCmdsLikeTheFlag(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	// A name agents.json defines is not a built-in: this run's entry replaces it.
	if err := agent.ReplaceCustom("webtwo", agent.Custom{Argv: []string{"/bin/echo", "{prompt}"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.Unregister("webtwo") })
	st := webBaseState()
	st.AgentCmds = []string{"", "webone=/bin/true --tags a,b {prompt},webtwo=/bin/false {prompt}"}
	if _, blocked := buildWebArgv(st, webFixture()); blocked != "" {
		t.Fatalf("blocked = %q, want none", blocked)
	}
	restore, err := (&webServer{}).configureDryRunAgents(webPairs(st.AgentCmds))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	runs := func(name string) string {
		def, _ := agent.CustomDef(name)
		return strings.Join(def.Argv, " ")
	}
	for name, want := range map[string]string{
		"webone": "/bin/true --tags a,b {prompt}",
		"webtwo": "/bin/false {prompt}",
	} {
		if got := runs(name); got != want {
			t.Errorf("%s runs %q, want %q", name, got, want)
		}
	}
	restore()
	if one, two := runs("webone"), runs("webtwo"); one != "" || two != "/bin/echo {prompt}" {
		t.Errorf("after the dry run webone runs %q and webtwo %q, want nothing and the file's command", one, two)
	}
}

func TestBuildWebArgvClampsJobsToCPUs(t *testing.T) {
	st := webBaseState()
	st.Jobs = 1000
	argv, blocked := buildWebArgv(st, webFixture())
	if blocked != "" {
		t.Fatalf("blocked = %q, want none after clamp", blocked)
	}
	if got := strings.Join(argv, " "); !strings.Contains(got, "-j 8 ") && !strings.HasSuffix(got, "-j 8") {
		t.Fatalf("argv %q: want clamped -j 8", got)
	}
}

func TestBuildWebArgvReviewStemCollision(t *testing.T) {
	// A review whose stem is a reserved word keeps its full name, exactly
	// as pick's abbreviate() does (internal/ui/pick_test.go collision pin).
	ctx := webBuildCtx{
		Installed: []agent.Spec{{Tool: "claude"}},
		Groups:    []webReviewGroup{{Name: "other", Reviews: []string{"security-review"}}},
		Reserved:  []string{"quick", "security", "suggest"},
		Known:     []string{"security-review"},
	}
	st := webState{
		Dir:            "/home/dev/project",
		Once:           true,
		Jobs:           1,
		Selected:       []string{"security-review"},
		SuggestOn:      true, // all-on omits -r without suggest
		SelectedAgents: []webAgentSel{{Tool: "claude"}},
	}
	argv, _ := buildWebArgv(st, ctx)
	if got := strings.Join(argv, " "); !strings.Contains(got, "-r security-review") {
		t.Fatalf("argv %q: want full colliding name in -r", got)
	}
}
