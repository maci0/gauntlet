// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/runx"
)

func TestParseSpecs(t *testing.T) {
	got, err := ParseSpecs("claude:opus, codex:gpt-5-codex ,claude:opus")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("duplicates should collapse, got %v", got)
	}
	if got[0].Label() != "claude:opus" || got[1].Label() != "codex:gpt-5-codex" {
		t.Fatalf("order or labels wrong: %v", got)
	}
}

// A Spec built directly, as Config.Agents allows, must not bypass the
// invariants ParseSpecs enforces on text: an unsupported pin was silently
// dropped by the argv builder (agy:model ran agy with no model, gemini@high
// ran gemini with no effort), and a leading-dash model landed in argv as the
// next flag. The label printed on every run line named a launch that never
// happened.
func TestBuildCmdRefusesInvalidSpec(t *testing.T) {
	// Each case pins why it is refused, not only that it is: a validator
	// that rejected every spec, or rejected agy:model as an unknown tool
	// after agy was dropped from the registry, would pass a bare err check
	// while breaking the valid cases below and every agy launch.
	cases := []struct {
		sp   Spec
		want string
	}{
		{Spec{Tool: "agy", Model: "some-model"}, "agy does not support specifying a model"},
		{Spec{Tool: "clanker", Model: "m"}, "clanker does not support specifying a model"},
		{Spec{Tool: "zcode", Model: "m"}, "zcode does not support specifying a model"},
		{Spec{Tool: "gemini", Effort: "high"}, "gemini does not support specifying a reasoning effort"},
		{Spec{Tool: "claude", Model: "-evil"}, `invalid model "-evil"`},
		{Spec{Tool: "claude", Model: "a,b"}, `invalid model "a,b"`},
		{Spec{Tool: "claude", Effort: "-x"}, `invalid effort in "claude@-x"`},
		{Spec{Tool: "dsh", Model: "bad model!"}, `invalid model "bad model!"`},
		{Spec{Tool: ""}, "unknown tool"},
	}
	for _, c := range cases {
		argv, err := BuildCmd(c.sp, "P", BuildOpts{})
		if err == nil {
			t.Errorf("BuildCmd(%+v) = %v, should be rejected", c.sp, argv)
			continue
		}
		if argv != nil {
			t.Errorf("BuildCmd(%+v) returned argv %v with error %v", c.sp, argv, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("BuildCmd(%+v) error %q, want it to name %q", c.sp, err, c.want)
		}
	}
	for _, sp := range []Spec{
		{Tool: "claude", Model: "opus", Effort: "high"},
		{Tool: "agy"},
		{Tool: "gemini", Model: "flash"},
	} {
		if _, err := BuildCmd(sp, "P", BuildOpts{}); err != nil {
			t.Errorf("BuildCmd(%+v): %v", sp, err)
		}
	}
}

// The name is normalized before the case fold, so the decomposed spelling a
// macOS terminal hands over and the composed one a definition file carries
// name the same agent. Folding first splits them: ToLower of the decomposed
// capital I is "i" plus a combining dot that no composition takes back, so the
// folded key of one spelling is not the folded key of the other and the
// second one is reported as an unknown agent.
func TestParseSpecsNormalizesBeforeFolding(t *testing.T) {
	const name = "İşık"
	// The decomposed spelling of that name, as a macOS filesystem and terminal
	// hand it over: the capital I and its dot as two code points.
	const nfd = "I\u0307şık"
	// The key the folded name lands on: the decomposed capital I lowercases to
	// a bare "i", the cedilla and the dotless i have no uppercase.
	const want = "işık"
	if err := Register(name, Custom{Argv: []string{"isik", "-p", "{prompt}"}}); err != nil {
		t.Fatal(err)
	}
	// Unregister the same spelling the registry holds the name under (the
	// folded want), not the composed input: unregistering by a different
	// spelling would be exactly the fold-key bug this test pins, and a
	// leaked registration would pollute every later test in the package.
	defer Unregister(want)
	for _, spelling := range []string{name, nfd} {
		got, err := ParseSpecs(spelling)
		if err != nil {
			t.Fatalf("ParseSpecs(%q) = %v", spelling, err)
		}
		if len(got) != 1 || got[0].Tool != want {
			t.Fatalf("ParseSpecs(%q) = %v", spelling, got)
		}
		if _, ok := CustomDef(got[0].Tool); !ok {
			t.Fatalf("ParseSpecs(%q) named %q, which the definition is not registered under", spelling, got[0].Tool)
		}
	}
}

func TestLabels(t *testing.T) {
	got := Labels([]Spec{
		{Tool: "claude"},
		{Tool: "codex", Model: "gpt-5"},
		{Tool: "grok", Effort: "high"},
	})
	want := []string{"claude", "codex:gpt-5", "grok@high"}
	if !slices.Equal(got, want) {
		t.Fatalf("Labels() = %v, want %v", got, want)
	}
	if n := len(Labels(nil)); n != 0 {
		t.Fatalf("Labels(nil) length = %d, want 0", n)
	}
}

func TestParseSpecsRejects(t *testing.T) {
	// Pin the reason, not only rejection: "agy:some-model" refused as an
	// unknown tool would mean agy left the registry and bare "agy" breaks
	// too, and "claude:" refused as an unknown tool would hide an
	// empty-model bug behind a name bug. A bare err!=nil passes both.
	cases := []struct {
		in, want string
	}{
		{"claud", "unknown tool"},
		{"agy:some-model", "agy does not support specifying a model"},
		{"agy:", "agy does not support specifying a model"},
		{"claude:", "empty model"},
		{"claude:@high", "empty model"},
		{"dsh:bad model!", `invalid model in "dsh:bad model!"`},
		{"", "no agents specified"},
	}
	for _, c := range cases {
		specs, err := ParseSpecs(c.in)
		if err == nil {
			t.Errorf("%q = %v, should be rejected", c.in, specs)
			continue
		}
		if specs != nil {
			t.Errorf("%q returned specs %v with error %v", c.in, specs, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q error %q, want it to name %q", c.in, err, c.want)
		}
	}
}

func TestParseSpecsEffort(t *testing.T) {
	cases := map[string]Spec{
		"claude:opus-5@xhigh": {Tool: "claude", Model: "opus-5", Effort: "xhigh"},
		"claude@max":          {Tool: "claude", Model: "", Effort: "max"},
		"codex:gpt-sol-6.2@medium": {
			Tool: "codex", Model: "gpt-sol-6.2", Effort: "medium"},
		"codex@high": {Tool: "codex", Effort: "high"},
		"opencode:anthropic/claude-sonnet-5@medium": {
			Tool: "opencode", Model: "anthropic/claude-sonnet-5", Effort: "medium"},
		// The last @ separates: a Vertex-style version pin stays in the model.
		"claude:sonnet@20240620@xhigh": {Tool: "claude", Model: "sonnet@20240620", Effort: "xhigh"},
		"microagent:deepseek/deepseek-v4-flash@low": {
			Tool: "microagent", Model: "deepseek/deepseek-v4-flash", Effort: "low"},
	}
	for in, want := range cases {
		got, err := ParseSpecs(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if len(got) != 1 || got[0] != want {
			t.Errorf("%q: got %+v, want %+v", in, got, want)
		}
		if got[0].Label() != in {
			t.Errorf("%q: label %q should round-trip", in, got[0].Label())
		}
	}
}

func TestParseSpecsEffortRejects(t *testing.T) {
	// Pin the reason: a leading-dash effort refused merely as an unknown
	// tool would still let a regression that drops the charset check pass
	// here while splicing `--help` into the agent's argv.
	cases := []struct {
		in, want string
	}{
		{"gemini:flash@high", "gemini does not support specifying a reasoning effort"},
		{"codex@hi/gh", "invalid effort"},
		{"clanker@high", "clanker does not support specifying a reasoning effort"},
		{"claude@", "empty effort"},
		{"claude:opus@", "empty effort"},
		{"claude@hi/gh", "invalid effort"},
		// A leading dash makes the effort a flag to the agent CLI rather
		// than its value: BuildCmd splices it straight after the effort
		// flag (`--effort -x`), and validateModel refuses the same shape
		// for a model for the same reason.
		{"claude:model@-x", "invalid effort"},
		{"claude@--help", "invalid effort"},
		{"codex:model@-c=evil", "invalid effort"},
	}
	for _, c := range cases {
		specs, err := ParseSpecs(c.in)
		if err == nil {
			t.Errorf("%q = %v, should be rejected", c.in, specs)
			continue
		}
		if specs != nil {
			t.Errorf("%q returned specs %v with error %v", c.in, specs, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q error %q, want it to name %q", c.in, err, c.want)
		}
	}
}

func TestParseSpecsMixedTakesNoPin(t *testing.T) {
	// The keyword names a set, not one CLI; the error must not fall through
	// to "unknown tool", which would call mixed unknown and valid at once.
	for _, in := range []string{"mixed@high", "mixed:opus", "all@x", "mixed@"} {
		_, err := ParseSpecs(in)
		if err == nil {
			t.Errorf("%q should be rejected", in)
			continue
		}
		if strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("%q: want the every-installed-agent error, got %v", in, err)
		}
		// Not-unknown is not enough: any other rejection (an empty-model
		// or matched-no-tools error from a reordered parse) would pass
		// the check above while telling the operator the pin, not the
		// keyword, is the problem. Pin the set-keyword wording.
		if !strings.Contains(err.Error(), "cannot pin a model or effort") {
			t.Errorf("%q: want the cannot-pin error, got %v", in, err)
		}
	}
}

func TestParseSpecsSuggestsClosest(t *testing.T) {
	_, err := ParseSpecs("claud")
	if err == nil || !strings.Contains(err.Error(), "claude") {
		t.Fatalf("want a suggestion for claude, got %v", err)
	}
}

// FuzzParseSpecs feeds arbitrary input strings into ParseSpecs and pins its
// contracts: it must never panic, must return either a non-empty list of valid,
// deduplicated specs or a non-empty error message, must normalize tool names
// to lowercase, and must enforce tool capabilities (models and reasoning effort).
func FuzzParseSpecs(f *testing.F) {
	seeds := []string{
		"claude",
		"claude:opus",
		"claude:opus@high",
		"claude:opus,codex:gpt-5-codex",
		"codex@low",
		"mixed",
		"all",
		"claud",
		"dsh:anthropic/claude-3-5-sonnet:beta@low",
		"",
		",",
		":::",
		"@@@",
		"claude@invalid-effort",
		"mixed@high",
		"claude:opus, claude:opus",
		"inargv@low",
		"noeffort@high",
		"nomodel:m",
		"\x00\x01\x02",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		specs, err := ParseSpecs(s)
		if err != nil {
			if specs != nil {
				t.Fatalf("ParseSpecs(%q) returned specs with error: %v", s, err)
			}
			if err.Error() == "" {
				t.Fatalf("ParseSpecs(%q) returned empty error", s)
			}
			return
		}
		if len(specs) == 0 {
			t.Fatalf("ParseSpecs(%q) returned empty specs without error", s)
		}
		seen := map[Spec]bool{}
		for _, sp := range specs {
			if seen[sp] {
				t.Fatalf("ParseSpecs(%q) returned duplicate spec %+v", s, sp)
			}
			seen[sp] = true
			if !current().isValid(sp.Tool) {
				t.Fatalf("ParseSpecs(%q) returned invalid tool %q", s, sp.Tool)
			}
			if sp.Tool != strings.ToLower(strings.TrimSpace(sp.Tool)) {
				t.Fatalf("ParseSpecs(%q) tool name not normalized: %q", s, sp.Tool)
			}
			def, custom := CustomDef(sp.Tool)
			if !takesModel(sp.Tool, def, custom) && sp.Model != "" {
				t.Fatalf("ParseSpecs(%q) tool %q does not take model but got %q", s, sp.Tool, sp.Model)
			}
			if sp.Effort != "" {
				if !takesEffort(sp.Tool, def, custom) {
					t.Fatalf("ParseSpecs(%q) tool %q does not take effort but got %q", s, sp.Tool, sp.Effort)
				}
				if !effortRe().MatchString(sp.Effort) {
					t.Fatalf("ParseSpecs(%q) invalid effort %q", s, sp.Effort)
				}
			}
			if sp.Tool == "dsh" && sp.Model != "" && !dshModelRe().MatchString(sp.Model) {
				t.Fatalf("ParseSpecs(%q) invalid dsh model %q", s, sp.Model)
			}
		}
	})
}

// Ctrl-C ends a launch that waits for the config dump, its own or another
// lane's, and the next launch probes again.
func TestDshProbeEndsWithTheRun(t *testing.T) {
	isolateDshPatches(t)
	probeDshConfig(t, nil)
	probing := make(chan struct{}, 2)
	hung := dumpDshConfigFunc(func(ctx context.Context, _ []string) (string, error) {
		probing <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	})
	dumpDshConfig.Store(&hung)
	launch := func(ctx context.Context) error {
		_, err := BuildCmd(Spec{Tool: "dsh", Model: "chat"}, "PROMPT", BuildOpts{Context: ctx, Binary: "/opt/dsh"})
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 2)
	for range 2 {
		go func() { ended <- launch(ctx) }()
	}
	<-probing
	cancel()
	for range 2 {
		select {
		case err := <-ended:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled launch = %v, want context.Canceled", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a canceled launch still waits for the config dump")
		}
	}
	found := dumpDshConfigFunc(func(context.Context, []string) (string, error) { return "prov-a", nil })
	dumpDshConfig.Store(&found)
	if err := launch(t.Context()); err != nil {
		t.Fatalf("the launch after a canceled one = %v, want a fresh probe", err)
	}
}

func TestParseBinRejects(t *testing.T) {
	// "nope=/bin/sh" is the unknown-tool case; the colon spelling it
	// replaces ("nope:/bin/sh") never reaches the tool check, because it
	// has no "=" and fails the format check first. Pinning only err!=nil
	// let that mislabelled case pass without ever exercising unknown-agent.
	self, err := os.Executable()
	if err != nil {
		t.Skip("cannot locate this test binary")
	}
	cases := []struct {
		in, want string
	}{
		{"claude", "expected TOOL=PATH"},
		{"=/bin/sh", "expected TOOL=PATH"},
		{"claude=", "expected TOOL=PATH"},
		{"nope=" + self, "unknown agent"},
		{"nope:/bin/sh", "expected TOOL=PATH"},
	}
	for _, c := range cases {
		tool, path, err := current().ParseBin(c.in)
		if err == nil {
			t.Errorf("%q = (%q, %q), should be rejected", c.in, tool, path)
			continue
		}
		if tool != "" || path != "" {
			t.Errorf("%q returned (%q, %q) with error %v", c.in, tool, path, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q error %q, want it to name %q", c.in, err, c.want)
		}
	}
}

func TestParseBinResolvesBeforeAnyChdir(t *testing.T) {
	// The override must come back absolute: a relative --bin that only
	// resolves after the runner chdirs into the reviewed tree would let the
	// tree choose which executable runs with permissions bypassed.
	self, err := os.Executable()
	if err != nil {
		t.Skip("cannot locate this test binary")
	}
	tool, path, err := current().ParseBin("claude=" + self)
	if err != nil || tool != "claude" || !filepath.IsAbs(path) {
		t.Fatalf("got %q %q %v", tool, path, err)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(bin, "fake-agent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, path, err = current().ParseBin("codex=~/bin/fake-agent")
	if err != nil || path != fake {
		t.Fatalf("~ expansion lost: %q %v", path, err)
	}

	if _, _, err := current().ParseBin("kimi=./relative-agent"); err == nil {
		t.Fatal("a relative path must not resolve")
	}

	t.Setenv("GAUNTLET_TEST_MISSING", "x")
	os.Unsetenv("GAUNTLET_TEST_MISSING")
	if _, _, err := current().ParseBin("claude=$GAUNTLET_TEST_MISSING"); err == nil ||
		!strings.Contains(err.Error(), "GAUNTLET_TEST_MISSING") {
		t.Fatalf("unset $VAR must be refused, got %v", err)
	}
}

// crush's non-interactive mode is a subcommand, and its interactive --yolo
// flag is not accepted there: `crush run --yolo` exits with "unknown flag"
// instead of running, and the run itself auto-approves the session anyway.
// The bunx fallback fetches the pinned package from the ambient registry
// unless the launch pins it: the version pin names what runs, this names
// which registry serves it, so neither an ambient BUN_CONFIG_REGISTRY nor
// an npmrc registry entry can substitute a different build of the same
// version. IsDshFetch is the gate: an installed launcher is the
// operator choice and launches unpinned, a bunx argv is this tree fetch
// and launches pinned at both launch sites (runProcOnce and the probe).
func TestDshFallbackFetchesFromThePinnedRegistry(t *testing.T) {
	if DshNpmRegistry != "https://registry.npmjs.org/" {
		t.Fatalf("DshNpmRegistry = %q, want the public npm registry named", DshNpmRegistry)
	}
	env := DshFetchEnv()
	for _, want := range []string{
		"BUN_CONFIG_REGISTRY=https://registry.npmjs.org/",
		"npm_config_registry=https://registry.npmjs.org/",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("DshFetchEnv = %v, want %q; both spellings are pinned so an ambient second source cannot win", env, want)
		}
	}
	fallback := []string{"bunx", dshBunxFetchFlag, DshNpmContentAgeFlag, DshNpmPackage, "--profile", "headless"}
	if !IsDshFetch(fallback) {
		t.Errorf("IsDshFetch(%v) = false, want the bunx fallback recognized", fallback)
	}
	absFallback := []string{"/opt/homebrew/bin/bunx", dshBunxFetchFlag, DshNpmContentAgeFlag, DshNpmPackage, "--profile", "headless"}
	if !IsDshFetch(absFallback) {
		t.Errorf("IsDshFetch(%v) = false, want an absolute bunx path recognized", absFallback)
	}
	installed := []string{"dsh", "--profile", "headless", "prompt"}
	if IsDshFetch(installed) {
		t.Errorf("IsDshFetch(%v) = true, want an installed launcher left unpinned", installed)
	}
	mentionOnly := []string{"myagent", DshNpmPackage}
	if IsDshFetch(mentionOnly) {
		t.Errorf("IsDshFetch(%v) = true, want only a bunx argv recognized as the fetch", mentionOnly)
	}
	if IsDshFetch(nil) || IsDshFetch([]string{"bunx"}) {
		t.Error("IsDshFetch of an empty or package-free argv = true, want false")
	}
}

func TestBuildCmdCrushUsesRunMode(t *testing.T) {
	argv, err := BuildCmd(Spec{Tool: "crush", Model: "openai/gpt-5"}, "P", BuildOpts{Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"crush", "run", "-C", "--quiet", "-m", "openai/gpt-5", "P"}
	if len(argv) != len(want) {
		t.Fatalf("argv %v, want %v", argv, want)
	}
	for i := range want {
		if argv[i] != want[i] {
			t.Fatalf("argv %v, want %v", argv, want)
		}
	}
	for _, a := range argv {
		if a == "--yolo" || a == "-y" {
			t.Fatalf("crush run does not take %q: %v", a, argv)
		}
	}
}

// The runner writes the commit in worktree mode, and only the agent knows
// what its change was: the subject it prints is what the history will say.
// ParseSubject reads agent output, which is untrusted, and what it returns
// goes into a commit message. Whatever it is fed, the result must be one line
// of printable text and nothing longer than a subject line.
func FuzzParseSubject(f *testing.F) {
	f.Add("SUBJECT: fix: guard the nil map write\nRESULT: changed=1")
	f.Add("subject:\tfeat(ui): tighten the lanes\r\n")
	f.Add("SUBJECT: " + strings.Repeat("x", 4096))
	f.Add("SUBJECT: fix\x1b[31m: colored\x00 and \x07 belled")
	f.Add("SUBJECT: fix: \u202Eevil\u202C and \u2028break")
	f.Add("PATH: a.go\nSUBJECT:   \nSUBJECT: chore: the last one wins\n")
	f.Add("SUBJECT: " + strings.Repeat("你", 50) + "\n")
	f.Add("SUBJECT: fix: \u202eevil\u202c\n")
	f.Fuzz(func(t *testing.T, tail string) {
		got := ParseSubject([]byte(tail))
		if n := utf8.RuneCountInString(got); n > subjectMax {
			t.Fatalf("subject is %d runes, want at most %d: %q", n, subjectMax, got)
		}
		if strings.ContainsAny(got, "\n\r") {
			t.Fatalf("a subject spanning lines can forge a commit body: %q", got)
		}
		for _, r := range got {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
				unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
				t.Fatalf("formatting rune %q survived into %q", r, got)
			}
		}
		if got != strings.TrimSpace(got) {
			t.Fatalf("subject keeps outer whitespace: %q", got)
		}
	})
}

// The resolver caches what it found, and PATH decides what there is to find:
// a process that changes PATH (a wrapper adding a directory, a test) must not
// keep being told an agent is missing because it was missing a moment ago.
func TestResolveFollowsPathChanges(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "pretend-agent")

	if got := Resolve("pretend-agent"); got != "" {
		t.Fatalf("nothing is installed yet, got %q", got)
	}
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := Resolve("pretend-agent"); got != stub {
		t.Fatalf("Resolve = %q after PATH gained %s, want %q", got, dir, stub)
	}

	// And the reverse: dropping the directory drops the answer.
	t.Setenv("PATH", "/nonexistent-"+filepath.Base(dir))
	if got := Resolve("pretend-agent"); got != "" {
		t.Fatalf("Resolve = %q after PATH lost the directory, want none", got)
	}
}

// launchd, systemd, and `env -i` all start a program with no PATH. The lookup
// then has to fall back to the host's own absolute prefixes, which on macOS
// are not the Linux ones, or doctor reports no agent on a stocked machine.
// HOME/.local/bin leads the list because that is where this project's own
// install target and the README put the binary.
func TestResolveFindsAgentWithNoPathSet(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(bin, "pretend-agent")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")

	if got := Resolve("pretend-agent"); got != stub {
		t.Fatalf("Resolve = %q with an empty PATH and a stub in %s, want %q", got, bin, stub)
	}
	// The fallback must stay cwd-independent: a relative or empty segment is
	// exactly what AbsPATH exists to keep out.
	for _, dir := range filepath.SplitList(runx.AbsPATH()) {
		if dir == "" || !filepath.IsAbs(dir) {
			t.Fatalf("empty-PATH fallback carries the non-absolute segment %q", dir)
		}
	}
}

// A relative PATH segment is a directory under whatever the run's cwd is when
// the segment is read, so a stub planted there is what a review target would
// execute in place of the agent. Resolve has to drop the segment, and it has
// to drop it the way git's own resolver does, or a run can resolve an agent and
// a git that disagree about which directories are safe.
func TestResolveIgnoresRelativePathSegments(t *testing.T) {
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(work, "bin", "pretend-agent")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	t.Setenv("PATH", "bin")

	if got := Resolve("pretend-agent"); got != "" {
		t.Fatalf("Resolve = %q from the relative PATH segment \"bin\", want none", got)
	}
	if got := runx.LookPath("pretend-agent"); got != Resolve("pretend-agent") {
		t.Fatalf("agent and git resolvers disagree: runx.LookPath = %q, Resolve = %q",
			got, Resolve("pretend-agent"))
	}

	// The absolute form of the same directory is still found, so the segment
	// was dropped rather than the lookup broken.
	t.Setenv("PATH", filepath.Join(work, "bin"))
	if got := Resolve("pretend-agent"); got != stub {
		t.Fatalf("Resolve = %q from the absolute PATH segment, want %q", got, stub)
	}
}

// The memo answers per PATH, and every entry in it is an answer for the PATH
// the memo is currently keyed on. An entry looked up against the ambient PATH
// while a different one supplied the key would file one machine's answer under
// another's, and returning to the first PATH would hand back a path that does
// not exist on it.
func TestResolveMemoAnswersPerPATH(t *testing.T) {
	dirs := []string{t.TempDir(), t.TempDir()}
	stubs := make([]string, len(dirs))
	for i, dir := range dirs {
		stubs[i] = filepath.Join(dir, "memo-agent")
		if err := os.WriteFile(stubs[i], []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, dir := range dirs {
		t.Setenv("PATH", dir)
		if got := Resolve("memo-agent"); got != stubs[i] {
			t.Fatalf("Resolve = %q with PATH %d, want %q", got, i, stubs[i])
		}
		if got, ok := resolveLookup("memo-agent", runx.AbsPATH()); !ok || got != stubs[i] {
			t.Fatalf("memo holds %q (present %v), want the answer for PATH %d (%q)", got, ok, i, stubs[i])
		}
	}
	// Returning to the first PATH has to give that PATH's answer back rather
	// than the one the second PATH produced.
	t.Setenv("PATH", dirs[0])
	if got := Resolve("memo-agent"); got != stubs[0] {
		t.Fatalf("Resolve = %q after returning to PATH 0, want %q", got, stubs[0])
	}
}

func TestParseSubject(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"a plain subject", "PATH: x\nSUBJECT: fix: guard the nil map write\nRESULT: changed=1",
			"fix: guard the nil map write"},
		{"none printed", "PATH: x\nRESULT: changed=1", ""},
		{"the last one wins", "SUBJECT: chore: first\nSUBJECT: feat: second\n", "feat: second"},
		{"empty is no subject", "SUBJECT:   \n", ""},
		{"empty before result", "SUBJECT: \t\nRESULT: changed=1", ""},
		{"empty before prose", "SUBJECT:\n\nnot a subject", ""},
		{"empty after valid", "SUBJECT: fix: keep this\nSUBJECT:\nRESULT: changed=1", "fix: keep this"},
		{"empty before valid", "SUBJECT:\nSUBJECT: fix: keep this\n", "fix: keep this"},
		{"CRLF empty before result", "SUBJECT: \t\r\nRESULT: changed=1\r\n", ""},
		{"CRLF valid", "\tSUBJECT:\tfix: keep this\t\r\n", "fix: keep this"},
		{"leading space is fine", "   SUBJECT: docs: explain the lock\n", "docs: explain the lock"},
	}
	for _, c := range cases {
		if got := ParseSubject([]byte(c.in)); got != c.want {
			t.Errorf("%s: ParseSubject = %q, want %q", c.name, got, c.want)
		}
	}
}

// The subject becomes a commit message, so it is one line of printable text
// and nothing else: a newline in it would forge a body or an author trailer.
func TestParseSubjectRefusesToCarryStructure(t *testing.T) {
	got := ParseSubject([]byte("SUBJECT: fix: thing\x1b[31m\x07 and \x00more\n"))
	if strings.ContainsAny(got, "\x1b\x07\x00\n") {
		t.Fatalf("control bytes survived: %q", got)
	}
	if got != "fix: thing[31m and more" {
		t.Fatalf("printable text did not survive sanitizing: %q", got)
	}
	bidi := ParseSubject([]byte("SUBJECT: fix: \u202Eevil\u202C good\n"))
	if strings.ContainsRune(bidi, '\u202E') || strings.ContainsRune(bidi, '\u202C') {
		t.Fatalf("bidi override survived into a commit subject: %q", bidi)
	}
	if !strings.Contains(bidi, "evil") || !strings.Contains(bidi, "good") {
		t.Fatalf("visible text was lost with the bidi marks: %q", bidi)
	}
	sep := ParseSubject([]byte("SUBJECT: fix: a\u2028b\u2029c\n"))
	if strings.ContainsAny(sep, "\u2028\u2029") {
		t.Fatalf("line/paragraph separator survived into a commit subject: %q", sep)
	}
	got = ParseSubject([]byte("SUBJECT: fix: \u202eevil\u202c\n"))
	if strings.ContainsRune(got, '\u202e') || strings.ContainsRune(got, '\u202c') {
		t.Fatalf("bidi override survived into a commit subject: %q", got)
	}
	if got != "fix: evil" {
		t.Fatalf("visible text did not survive stripping format runes: %q", got)
	}
	long := "SUBJECT: " + strings.Repeat("x", 500) + "\n"
	got = ParseSubject([]byte(long))
	if n := utf8.RuneCountInString(got); n > subjectMax {
		t.Fatalf("subject is %d runes, want at most %d", n, subjectMax)
	}
	if got != strings.Repeat("x", subjectMax) {
		t.Fatalf("truncation dropped the printable prefix: %q", got)
	}
}

// The cap is in runes, matching every other display limit here. A byte
// reading of subjectMax would cut a 40-character CJK subject (120 bytes)
// even though it is well under 100 code points.
func TestParseSubjectLengthIsRunesNotBytes(t *testing.T) {
	subject := strings.Repeat("你", 40)
	if len(subject) <= subjectMax {
		t.Fatalf("fixture is only %d bytes; it no longer exceeds a byte reading of the cap", len(subject))
	}
	got := ParseSubject([]byte("SUBJECT: " + subject + "\n"))
	if got != subject {
		t.Fatalf("a 40-rune CJK subject was mangled: got %q", got)
	}
}

// A byte-counted cut would land mid-rune and put mojibake into git history.
func TestParseSubjectTruncatesOnARuneBoundary(t *testing.T) {
	subject := strings.Repeat("café ", 30)
	if got := len(subject); got <= subjectMax || subjectMax%6 == 0 {
		t.Fatalf("fixture no longer exercises a mid-rune cut: %d bytes", got)
	}
	got := ParseSubject([]byte("SUBJECT: " + subject + "\n"))
	if !utf8.ValidString(got) {
		t.Fatalf("subject truncation produced invalid UTF-8: %q", got)
	}
	if n := utf8.RuneCountInString(got); n > subjectMax {
		t.Fatalf("subject is %d runes, want at most %d", n, subjectMax)
	}
	if !strings.HasPrefix(subject, got) {
		t.Fatalf("truncated subject is not a rune-clean prefix: %q", got)
	}
}

func TestReportedTextTruncationKeepsGraphemes(t *testing.T) {
	parsers := []struct {
		name  string
		limit int
		parse func(*testing.T, string) string
	}{
		{"subject", subjectMax, func(t *testing.T, s string) string {
			return ParseSubject([]byte("SUBJECT: " + s + "\n"))
		}},
		{"note", fileNoteMax, func(t *testing.T, s string) string {
			notes := ParseFileNotes([]byte("PATH: file.go: " + s + "\n"))
			if len(notes) != 1 {
				t.Fatalf("got notes %+v", notes)
			}
			return notes[0].Note
		}},
		{"path", filePathMax, func(t *testing.T, s string) string {
			notes := ParseFileNotes([]byte("PATH: " + s + ": changed\n"))
			if len(notes) != 1 {
				t.Fatalf("got notes %+v", notes)
			}
			return notes[0].Path
		}},
	}
	for _, p := range parsers {
		t.Run(p.name, func(t *testing.T) {
			for _, cluster := range []string{"e\u0301", "q\u0307\u0323", "\U0001f1f5\U0001f1f1", "\u2708\ufe0f"} {
				n := utf8.RuneCountInString(cluster)
				for available := 1; available <= n; available++ {
					prefix := strings.Repeat("x", p.limit-available)
					want := prefix
					if available == n {
						want += cluster
					}
					if got := p.parse(t, prefix+cluster+"Z"); got != want {
						t.Errorf("cluster %q with %d runes available: got %q, want %q", cluster, available, got, want)
					}
				}
			}
		})
	}
}

func TestBuildCmdEffortFlags(t *testing.T) {
	argv, err := BuildCmd(Spec{Tool: "claude", Model: "opus-5", Effort: "xhigh"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	want := "claude --dangerously-skip-permissions --model opus-5 --effort xhigh -p P"
	if strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}

	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho --variant\n"), 0700); err != nil {
		t.Fatal(err)
	}
	argv, err = BuildCmd(Spec{Tool: "opencode", Effort: "minimal"}, "P", BuildOpts{Binary: bin})
	if err != nil {
		t.Fatal(err)
	}
	want = bin + " run --auto --variant minimal P"
	if strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}
}

func TestOpenCodeV2Variant(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'provider/model#variant'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	argv, err := BuildCmd(Spec{Tool: "opencode", Model: "provider/model", Effort: "high"}, "P", BuildOpts{Binary: bin})
	if err != nil || strings.Join(argv, " ") != bin+" run --auto --standalone -m provider/model#high P" {
		t.Fatalf("argv = %v, err = %v", argv, err)
	}
	argv, err = BuildCmd(Spec{Tool: "opencode"}, "P", BuildOpts{Binary: bin})
	if err != nil || strings.Join(argv, " ") != bin+" run --auto --standalone P" {
		t.Fatalf("default argv = %v, err = %v", argv, err)
	}
	if _, err := BuildCmd(Spec{Tool: "opencode", Effort: "high"}, "P", BuildOpts{Binary: bin}); err == nil {
		t.Fatal("variant without a model should fail")
	}
	if _, err := BuildCmd(Spec{Tool: "opencode", Model: "provider/model#low", Effort: "high"}, "P", BuildOpts{Binary: bin}); err == nil {
		t.Fatal("two variants should fail instead of producing an invalid model")
	}
	for _, model := range []string{"model", "/model", "provider/", "provider/model#", "provider/model#a#b", "provider#x/model"} {
		if _, err := BuildCmd(Spec{Tool: "opencode", Model: model}, "P", BuildOpts{Binary: bin}); err == nil {
			t.Errorf("invalid OpenCode 2 model %q accepted", model)
		}
	}
	if _, err := BuildCmd(Spec{Tool: "opencode", Model: "provider/model", Effort: "a#b"}, "P", BuildOpts{Binary: bin}); err == nil {
		t.Fatal("variant containing # should fail")
	}
	if _, err := BuildCmd(Spec{Tool: "opencode", Model: "provider/nested/model#high"}, "P", BuildOpts{Binary: bin}); err != nil {
		t.Fatalf("valid nested model and variant rejected: %v", err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho --variant\n"), 0700); err != nil {
		t.Fatal(err)
	}
	argv, err = BuildCmd(Spec{Tool: "opencode", Effort: "high"}, "P", BuildOpts{Binary: bin})
	if err != nil || strings.Join(argv, " ") != bin+" run --auto --variant high P" {
		t.Fatalf("legacy argv = %v, err = %v", argv, err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildCmd(Spec{Tool: "opencode", Effort: "high"}, "P", BuildOpts{Binary: bin}); err == nil {
		t.Fatal("failed help probe should be reported")
	}
}

func TestOpenCodeProbeStopsOnCancellation(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := BuildCmd(Spec{Tool: "opencode"}, "P", BuildOpts{Context: ctx, Binary: bin})
	// The verdict is the error kind, not how long the host took to deliver
	// it: a wall-clock bound here fails an unchanged build under load and
	// passes a probe that ignored the cancel until its own 5s timeout only
	// on a quiet machine. The test binary's timeout bounds the hang.
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("probe error = %v, want context.DeadlineExceeded", err)
	}
}

func TestOpenCodeProbeReadsStderr(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	for _, tc := range []struct {
		help string
		v2   bool
	}{{"provider/model#variant", true}, {"--variant", false}} {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '"+tc.help+"' >&2\n"), 0700); err != nil {
			t.Fatal(err)
		}
		got, err := openCodeV2(context.Background(), bin, t.TempDir())
		if err != nil || got != tc.v2 {
			t.Errorf("help %q: v2=%v, error=%v", tc.help, got, err)
		}
	}
}

func TestBuildCmdPlacesPromptLast(t *testing.T) {
	cases := map[string]Spec{
		"claude": {Tool: "claude", Model: "opus"},
		"codex":  {Tool: "codex"},
		"kimi":   {Tool: "kimi", Model: "k2"},
		"crush":  {Tool: "crush", Model: "anthropic/claude-sonnet-4"},
	}
	for name, spec := range cases {
		argv, err := BuildCmd(spec, "PROMPT", BuildOpts{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if argv[len(argv)-1] != "PROMPT" {
			t.Errorf("%s: prompt is not the last argument: %v", name, argv)
		}
		if spec.Model != "" && !slices.Contains(argv, spec.Model) {
			t.Errorf("%s: model missing from %v", name, argv)
		}
	}
}

func TestBuildCmdCodexEffort(t *testing.T) {
	for _, tt := range []struct {
		spec Spec
		args []string
	}{
		{Spec{Tool: "codex", Model: "gpt-sol-6.2", Effort: "medium"}, []string{"-m", "gpt-sol-6.2", "-c", `model_reasoning_effort="medium"`}},
		{Spec{Tool: "codex", Effort: "high"}, []string{"-c", `model_reasoning_effort="high"`}},
		{Spec{Tool: "codex", Model: "gpt-sol-6.2"}, []string{"-m", "gpt-sol-6.2"}},
	} {
		got, err := BuildCmd(tt.spec, "P", BuildOpts{})
		want := append([]string{"codex", "exec", "--dangerously-bypass-approvals-and-sandbox"}, tt.args...)
		want = append(want, "P")
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: argv = %q, err = %v, want %q", tt.spec.Label(), got, err, want)
		}
	}
}

func TestBuildCmdContinueFlagPosition(t *testing.T) {
	// A subcommand agent takes session flags after the subcommand.
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho --variant\n"), 0700); err != nil {
		t.Fatal(err)
	}
	argv, err := BuildCmd(Spec{Tool: "opencode"}, "P", BuildOpts{Continue: true, Binary: bin})
	if err != nil {
		t.Fatal(err)
	}
	if argv[0] != bin || argv[1] != "run" || argv[2] != "-c" {
		t.Fatalf("want [opencode run -c ...], got %v", argv)
	}

	argv, err = BuildCmd(Spec{Tool: "claude"}, "P", BuildOpts{Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	if argv[1] != "-c" {
		t.Fatalf("want -c right after the binary, got %v", argv)
	}
}

func TestBuildCmdNoContinueForFreshOnlyAgents(t *testing.T) {
	// cursor-agent has no prompt-mode resume: asking for one must not inject
	// a flag it would reject.
	argv, err := BuildCmd(Spec{Tool: "cursor-agent"}, "P", BuildOpts{Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(argv, "-c") {
		t.Fatalf("unexpected resume flag: %v", argv)
	}
}

// microagent takes no approval flag, has no prompt-mode resume, and prints
// its own machine-readable usage line, so --stream and --continue add nothing
// to its argv.
func TestBuildCmdMicroagent(t *testing.T) {
	argv, err := BuildCmd(
		Spec{Tool: "microagent", Model: "deepseek/deepseek-v4-flash", Effort: "low"}, "P",
		BuildOpts{Stream: true, Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "microagent --model deepseek/deepseek-v4-flash --reasoning-effort low -p P"
	if strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}

	argv, err = BuildCmd(Spec{Tool: "microagent"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "microagent -p P"; strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}
}

// zcode runs one prompt with -p, which is non-interactive, and reads its
// machine-readable mode and its session resume off its own --help. The yolo
// permission mode is its documented default for -p and is pinned anyway: a
// later default that paused for an approval would park every review on a
// prompt that closed stdin can never answer.
func TestBuildCmdZcode(t *testing.T) {
	argv, err := BuildCmd(Spec{Tool: "zcode"}, "P", BuildOpts{Stream: true, Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "zcode -c --output-format stream-json --mode yolo -p P"
	if strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}

	argv, err = BuildCmd(Spec{Tool: "zcode"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "zcode --mode yolo -p P"; strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}
}

// zcode has no --model and no effort flag, and its parser exits on an unknown
// one, so neither can be pinned from the command line.
func TestParseSpecsZcodeTakesNoModelOrEffort(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"zcode:GLM-5.3", "zcode does not support specifying a model"},
		{"zcode@high", "zcode does not support specifying a reasoning effort"},
		{"zcode:GLM-5.3@high", "zcode does not support specifying a model"},
	} {
		specs, err := ParseSpecs(c.in)
		if err == nil {
			t.Errorf("%q = %v, should be rejected", c.in, specs)
			continue
		}
		if specs != nil {
			t.Errorf("%q returned specs %v with error %v", c.in, specs, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q error %q, want it to name %q", c.in, err, c.want)
		}
	}
	got, err := ParseSpecs("zcode")
	if err != nil || len(got) != 1 || got[0] != (Spec{Tool: "zcode"}) {
		t.Fatalf(`ParseSpecs("zcode") = %+v, %v; want one bare spec`, got, err)
	}
}

func TestBuildCmdBinaryOverride(t *testing.T) {
	argv, err := BuildCmd(Spec{Tool: "claude"}, "P", BuildOpts{Binary: "/opt/claude"})
	if err != nil {
		t.Fatal(err)
	}
	if argv[0] != "/opt/claude" {
		t.Fatalf("override ignored: %v", argv)
	}
}

func TestBuildCmdCustomExpandsPath(t *testing.T) {
	t.Cleanup(resetCustom(t))
	binDir := t.TempDir()
	t.Setenv("GAUNTLET_TEST_AGENT_BIN", binDir)
	if err := Register("mytool", Custom{Argv: []string{"$GAUNTLET_TEST_AGENT_BIN/tool", "-p", "{prompt}"}}); err != nil {
		t.Fatal(err)
	}
	argv, err := BuildCmd(Spec{Tool: "mytool"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(binDir, "tool")
	if argv[0] != want {
		t.Fatalf("argv[0] = %q, want %q", argv[0], want)
	}
}

func TestBuildCmdCustomRefusesUnsetEnv(t *testing.T) {
	t.Cleanup(resetCustom(t))
	t.Setenv("GAUNTLET_TEST_UNSET_VAR", "x")
	os.Unsetenv("GAUNTLET_TEST_UNSET_VAR")
	if err := Register("badtool", Custom{Argv: []string{"$GAUNTLET_TEST_UNSET_VAR/tool", "-p", "{prompt}"}}); err != nil {
		t.Fatal(err)
	}
	_, err := BuildCmd(Spec{Tool: "badtool"}, "P", BuildOpts{})
	if err == nil || !strings.Contains(err.Error(), "GAUNTLET_TEST_UNSET_VAR") {
		t.Fatalf("want error mentioning GAUNTLET_TEST_UNSET_VAR, got %v", err)
	}
}

func TestBuildCmdAgyStreamAndPrintTimeout(t *testing.T) {
	// agy --print-timeout defaults to 5m0s; without forwarding the runner's
	// wait bound, a longer review dies inside agy first. stream-json is the
	// same flag the other print-mode CLIs take; it is not guessed.
	plain, err := BuildCmd(Spec{Tool: "agy"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	wantPlain := []string{"agy", "--dangerously-skip-permissions", "-p", "P"}
	if !slices.Equal(plain, wantPlain) {
		t.Fatalf("default argv:\n got %v\nwant %v", plain, wantPlain)
	}

	streamed, err := BuildCmd(Spec{Tool: "agy"}, "P", BuildOpts{Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	// Two independent Contains checks would pass on the wrong value under the
	// wrong flag, so the whole streamed argv is pinned.
	wantStreamed := []string{"agy", "--output-format", "stream-json",
		"--dangerously-skip-permissions", "-p", "P"}
	if !slices.Equal(streamed, wantStreamed) {
		t.Fatalf("streamed argv:\n got %v\nwant %v", streamed, wantStreamed)
	}
	if slices.Contains(streamed, "--print-timeout") {
		t.Fatalf("zero Timeout must leave the CLI default: %v", streamed)
	}

	timeout := 30 * time.Minute
	timed, err := BuildCmd(Spec{Tool: "agy"}, "P", BuildOpts{Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(timed, "--print-timeout")
	if i < 0 || i+1 >= len(timed) || timed[i+1] != timeout.String() {
		t.Fatalf("Timeout must become --print-timeout %s: %v", timeout.String(), timed)
	}

	other, err := BuildCmd(Spec{Tool: "claude"}, "P", BuildOpts{
		Timeout: timeout, Stream: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(other, "--print-timeout") {
		t.Fatalf("non-agy agents must ignore Timeout: %v", other)
	}

	// Dir: agy needs --add-dir so the model knows which tree it reviews.
	withDir, err := BuildCmd(Spec{Tool: "agy"}, "P", BuildOpts{Dir: "/tmp/lane-0"})
	if err != nil {
		t.Fatal(err)
	}
	i = slices.Index(withDir, "--add-dir")
	if i < 0 || i+1 >= len(withDir) || withDir[i+1] != "/tmp/lane-0" {
		t.Fatalf("Dir must become --add-dir: %v", withDir)
	}

	noDir, err := BuildCmd(Spec{Tool: "agy"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(noDir, "--add-dir") {
		t.Fatalf("empty Dir must leave --add-dir out: %v", noDir)
	}

	otherDir, err := BuildCmd(Spec{Tool: "claude"}, "P", BuildOpts{Dir: "/tmp/lane-0"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(otherDir, "--add-dir") {
		t.Fatalf("non-agy agents must ignore Dir: %v", otherDir)
	}
}

func TestBuildCmdRefusesAPromptOverTheArgvLimit(t *testing.T) {
	// Linux fails the whole exec with E2BIG once one argument passes
	// MAX_ARG_STRLEN; a prompt past maxPromptArg must be refused here, once,
	// instead of failing at launch on every agent.
	big := strings.Repeat("a", maxPromptArg+1)
	for _, tool := range []string{"claude", "codex", "opencode"} {
		if _, err := BuildCmd(Spec{Tool: tool}, big, BuildOpts{}); err == nil {
			t.Errorf("%s: accepted a %d-byte argument", tool, len(big))
		}
	}
	// A custom definition splices the prompt into its own argv; the guard must
	// hold there too.
	if _, err := BuildCmd(Spec{Tool: "pi"}, big, BuildOpts{}); err == nil {
		t.Error("custom agent accepted an oversized prompt")
	}
	small, err := BuildCmd(Spec{Tool: "claude"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if small[len(small)-1] != "P" {
		t.Fatalf("normal prompts broken: %v", small)
	}
}

func TestParseUsage(t *testing.T) {
	cases := []struct {
		name         string
		in           string
		wantOut      int
		wantThinking int
		wantTotal    int
	}{
		{"json output", `{"usage":{"output_tokens":1234,"input_tokens":9}}`, 1234, -1, -1},
		{"camel case", `"outputTokens": 7_000`, 7000, -1, -1},
		{"codex summary", "tokens used: 12,345", -1, -1, 12345},
		{"session total json", `{"total_tokens":555}`, -1, -1, 555},
		// microagent's own contract: one cumulative usage line per response.
		{"microagent usage line",
			`{"type":"usage","usage":{"prompt_tokens":910,"completion_tokens":18,"reasoning_tokens":0,"total_tokens":928}}`,
			18, 0, 928},
		{"line form output", "\nOutput tokens: 42\n", 42, -1, -1},
		{"line form total", "\nTotal tokens: 77\n", -1, -1, 77},
		{"sentence punctuation", "tokens used: 12,345.", -1, -1, 12345},
		{"cumulative max wins", `"output_tokens":10 ... "output_tokens":90`, 90, -1, -1},
		// A review reading source or transcripts prints other people's
		// sentinels; taken as a count, one of those overflows the run total.
		{"absurd counter ignored", `{"usage":{"total_tokens":9223372036854775807}}`, -1, -1, -1},
		{"absurd counter does not hide a real one", `"output_tokens":123456789012345 "output_tokens":900`, 900, -1, -1},
		{"fractional output ignored", `{"output_tokens":1.9}`, -1, -1, -1},
		{"exponential output ignored", `{"output_tokens":1e12}`, -1, -1, -1},
		{"hex output ignored", `{"output_tokens":0x10}`, -1, -1, -1},
		{"hex total ignored", "tokens used: 0x10", -1, -1, -1},
		{"scaled output ignored", "Output tokens: 12k", -1, -1, -1},
		{"scaled total ignored", "Total tokens: 3M", -1, -1, -1},
		{"percentage ignored", "context tokens used: 45%", -1, -1, -1},
		// A separator separates: leading, trailing, doubled, or mixed
		// groupings are not a count some agent printed.
		{"mixed separators refused", `"output_tokens":1_2,345`, -1, -1, -1},
		{"trailing separator trimmed", `"output_tokens":12,345,"`, 12345, -1, -1},
		{"doubled comma refused", `"output_tokens":1,,2`, -1, -1, -1},
		{"doubled underscore refused", `"output_tokens":1__2`, -1, -1, -1},
		{"malformed count hides no real one", `"output_tokens":1,,2 "output_tokens":90`, 90, -1, -1},
		{"fractional total ignored", "Total tokens: 12.5", -1, -1, -1},
		{"exponential total ignored", "tokens used: 2E+12", -1, -1, -1},
		{"invalid count does not hide a real one", `"output_tokens":90 "output_tokens":123.5`, 90, -1, -1},
		{"nothing", "no usage here", -1, -1, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := ParseUsage([]byte(c.in))
			if u.Output != c.wantOut || u.Thinking != c.wantThinking || u.Total != c.wantTotal {
				t.Fatalf("got %+v, want output=%d thinking=%d total=%d", u, c.wantOut, c.wantThinking, c.wantTotal)
			}
		})
	}
}

func TestUsageReported(t *testing.T) {
	if got := (Usage{Output: 5, Total: 100}).Reported(); got != 5 {
		t.Fatalf("output tokens should win, got %d", got)
	}
	if got := (Usage{Output: -1, Total: 100}).Reported(); got != 100 {
		t.Fatalf("total should be the fallback, got %d", got)
	}
	if (Usage{Output: -1, Total: -1}).Known() {
		t.Fatal("unknown usage reported as known")
	}
}

// WriteLine is the one locked write the per-line pumps use: a line arriving
// from stdout and stderr at once must not interleave with the newline of
// another line landing between its text and its end. WriteString's ring
// tests cannot pin this: a WriteLine that wrote its two halves under
// separate locks would still pass every WriteString check while handing a
// reader lines joined or split mid-line, which is what Detail then shows.
func TestTailWriteLineKeepsLinesWhole(t *testing.T) {
	var nilTail *Tail
	nilTail.WriteLine("ignored")
	if got := nilTail.Bytes(); got != nil {
		t.Fatalf("nil Tail after WriteLine: got %q, want nil", got)
	}
	tl := NewTail(64)
	tl.WriteLine("one")
	tl.WriteLine("")
	if got := string(tl.Bytes()); got != "one\n\n" {
		t.Fatalf("WriteLine kept %q, want %q", got, "one\n\n")
	}
	ring := NewTail(4096)
	var wg sync.WaitGroup
	const writers, lines = 4, 250
	for w := range writers {
		wg.Go(func() {
			for i := range lines {
				ring.WriteLine(fmt.Sprintf("[w%d] line %d padded", w, i))
			}
		})
	}
	wg.Wait()
	body := string(ring.Bytes())
	if !strings.HasSuffix(body, "\n") {
		t.Fatalf("retained tail does not end with a newline: %q", body)
	}
	parts := strings.Split(body, "\n")
	for _, line := range parts[1 : len(parts)-1] {
		if !tailLineRe.MatchString(line) {
			t.Fatalf("a retained line was split between writers: %q", line)
		}
	}
	// A line at least the window long takes the branch that keeps only
	// the line's tail plus its newline: an off-by-one there drops a
	// character or the newline, and the short-line writes above never
	// reach it. Size 1 keeps just the newline.
	small := NewTail(8)
	small.WriteLine("0123456789")
	if got := string(small.Bytes()); got != "3456789\n" {
		t.Fatalf("oversized WriteLine kept %q, want %q", got, "3456789\n")
	}
	one := NewTail(1)
	one.WriteLine("hello")
	if got := string(one.Bytes()); got != "\n" {
		t.Fatalf("size-1 WriteLine kept %q, want just a newline", got)
	}
	// A zero-value Tail (size never set) writes nothing, like WriteString.
	uninit := &Tail{}
	uninit.WriteLine("dropped")
	if got := uninit.Bytes(); len(got) != 0 {
		t.Fatalf("zero-value Tail WriteLine kept %q, want nothing", got)
	}
}

var tailLineRe = regexp.MustCompile(`^\[w[0-3]\] line \d+ padded$`)

// WriteString appends s without the newline WriteLine adds, to reach ring
// offsets a whole line cannot.
func (t *Tail) WriteString(s string) (int, error) {
	if t == nil || t.size <= 0 {
		return 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writeLocked(s)
	return len(s), nil
}

func TestTailKeepsLastBytes(t *testing.T) {
	tl := NewTail(8)
	tl.WriteString("abcdef")
	tl.WriteString("ghijkl")
	if got := string(tl.Bytes()); got != "efghijkl" {
		t.Fatalf("got %q, want %q", got, "efghijkl")
	}

	tl = NewTail(4)
	tl.WriteString("0123456789")
	if got := string(tl.Bytes()); got != "6789" {
		t.Fatalf("oversized write: got %q", got)
	}

	var nilTail *Tail
	if n, err := nilTail.WriteString("foo"); n != 0 || err != nil {
		t.Fatalf("nil Tail WriteString: %d, %v", n, err)
	}
	if got := nilTail.Bytes(); got != nil {
		t.Fatalf("nil Tail Bytes: got %v, want nil", got)
	}

	zeroTail := NewTail(0)
	zeroTail.WriteString("abc")
	if got := string(zeroTail.Bytes()); got != "c" {
		t.Fatalf("zero-sized Tail clamped to 1: got %q, want %q", got, "c")
	}

	for _, uninit := range []*Tail{{}, {size: -1}} {
		if n, err := uninit.WriteString("abc"); n != 0 || err != nil {
			t.Fatalf("uninitialized Tail WriteString = (%d, %v), want (0, nil)", n, err)
		}
	}
}

// splice clamps an insertion point past the end (a subcommand tool whose
// argv lacks the subcommand) instead of panicking the launch.
func TestSpliceClampsInsertPoint(t *testing.T) {
	if got := splice([]string{"x"}, 2, []string{"-f"}); len(got) != 2 || got[0] != "x" || got[1] != "-f" {
		t.Fatalf("splice past end = %v, want [x -f]", got)
	}
	if got := splice([]string{"x", "y"}, -1, []string{"-f"}); len(got) != 3 || got[0] != "-f" {
		t.Fatalf("splice before start = %v, want [-f x y]", got)
	}
}

// TestTailRingManyWrites drives the tail through hundreds of small writes
// with every chunking a pump might produce, checking it against the same
// reference model as FuzzUsageTail: exactly the last size bytes written.
// Two writes cannot reach steady state, so this is where wrap-around,
// offsets past the end, and repeated oversized writes get pinned.
func TestTailRingManyWrites(t *testing.T) {
	for _, size := range []int{1, 2, 3, 7, 64, 1000} {
		rng := rand.New(rand.NewPCG(uint64(size), uint64(size)))
		data := []rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
		tl := NewTail(size)
		var written []byte
		for range 500 {
			chunk := make([]byte, rng.IntN(3*size+10))
			for i := range chunk {
				chunk[i] = byte(data[rng.IntN(len(data))])
			}
			written = append(written, chunk...)
			if _, err := tl.WriteString(string(chunk)); err != nil {
				t.Fatal(err)
			}
		}
		want := string(written)
		if len(want) > size {
			want = want[len(want)-size:]
		}
		if got := string(tl.Bytes()); got != want {
			t.Fatalf("size %d: tail %q, want last %d bytes %q", size, got, size, want)
		}
	}
}

// A tail window is a byte range, so it can begin inside a multi-byte
// sequence. The fragment decodes to U+FFFD in a raw echo and loses the line it
// belonged to to the anchored line-scrapers, so the head is cut back to the
// next rune boundary. The window may never be longer than it was, only shorter.
func TestTailDropsAPartialRuneAtItsHead(t *testing.T) {
	// "日本語" is three bytes per rune, so an 8-byte window lands inside the
	// second one whichever way it is cut.
	tl := NewTail(8)
	tl.WriteString("日本語")
	got := string(tl.Bytes())
	if !utf8.ValidString(got) {
		t.Fatalf("tail %q is not valid UTF-8", got)
	}
	if want := "本語"; got != want {
		t.Errorf("tail %q, want %q", got, want)
	}

	// Wrapping the ring and landing mid-sequence must do the same thing.
	tl = NewTail(5)
	tl.WriteString("ab日本") // ring now wraps, holding "b日本"
	if got := string(tl.Bytes()); !utf8.ValidString(got) || got != "本" {
		t.Errorf("wrapped tail %q is not a clean cut at a rune boundary", got)
	}

	// A window that starts on a boundary is untouched, and one short enough to
	// be nothing but a fragment comes back empty rather than as U+FFFD.
	tl = NewTail(7)
	tl.WriteString("éclair")
	if got := string(tl.Bytes()); got != "éclair" {
		t.Errorf("boundary-aligned tail %q, want %q", got, "éclair")
	}
	tl = NewTail(1)
	tl.WriteString("日")
	if got := tl.Bytes(); len(got) != 0 {
		t.Errorf("a window holding only half a rune returned %q, want empty", got)
	}
}

// Bytes must not alias the ring: a snapshot taken while another goroutine
// writes has to stay whole, and must not race the write through the shared
// backing array. Tail owns its lock, so the copy is the ownership boundary.
func TestTailBytesDoesNotAliasRing(t *testing.T) {
	tl := NewTail(64)
	tl.WriteString("0123456789abcdef")
	snap := tl.Bytes()
	if string(snap) != "0123456789abcdef" {
		t.Fatalf("snapshot = %q, want the written bytes", snap)
	}
	tl.WriteString(strings.Repeat("x", 64))
	if string(snap) != "0123456789abcdef" {
		t.Fatalf("snapshot mutated by a later write: %q", snap)
	}
	concurrent := NewTail(64)
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 200 {
			concurrent.WriteString(strings.Repeat("y", 32))
		}
	})
	for range 200 {
		got := string(concurrent.Bytes())
		if len(got) > 64 {
			t.Fatalf("snapshot longer than the ring: %d", len(got))
		}
		// Length alone passes on a torn snapshot: every byte ever
		// written here is 'y', so a snapshot holding anything else
		// (a zero, a stale byte from a racing copy) is corrupt however
		// long it is.
		if strings.Trim(got, "y") != "" {
			t.Fatalf("concurrent snapshot holds bytes no write produced: %q", got)
		}
	}
	wg.Wait()
}

// FuzzUsageTail drives the output-tail ring buffer with arbitrary writes in
// arbitrary chunkings and checks it against a reference model: the retained
// bytes are always exactly the last size bytes written, never more, less the
// rune a cut left half of. The retained tail is what ParseUsage reads, so its
// counters are pinned too: absent stays -1, found is positive, and Reported
// follows Output-then-Total.
func FuzzUsageTail(f *testing.F) {
	f.Add([]byte("abcdefghijkl"), 8, 6)
	f.Add([]byte("0123456789"), 4, 10)
	f.Add([]byte(`"output_tokens":1234`), 10, 5)
	f.Add([]byte("tokens used: 12,345"), 32, 1)
	f.Add([]byte("héllo wörld — ünïcode tail"), 12, 3)
	f.Add([]byte{}, 1, 0)
	f.Add([]byte("x"), 4096, 0)
	f.Add([]byte("日本語"), 8, 4)
	f.Fuzz(func(t *testing.T, data []byte, size, split int) {
		if size < 1 {
			size = 1
		} else if size > 4096 {
			size = 4096
		}
		split = min(max(split, 0), len(data))

		tl := NewTail(size)
		if _, err := tl.WriteString(string(data[:split])); err != nil {
			t.Fatal(err)
		}
		if _, err := tl.WriteString(string(data[split:])); err != nil {
			t.Fatal(err)
		}

		got := tl.Bytes()
		if len(got) > size {
			t.Fatalf("ring kept %d bytes under size %d", len(got), size)
		}
		want := string(data)
		if len(want) > size {
			want = want[len(want)-size:]
		}
		want = string(dropLeadingPartialRune([]byte(want)))
		if string(got) != want {
			t.Fatalf("tail %q, want last %d bytes %q", got, size, want)
		}

		u := ParseUsage(got)
		if u.Output < -1 || u.Thinking < -1 || u.Total < -1 {
			t.Fatalf("impossible counters on %q: %+v", got, u)
		}
		reported := u.Reported()
		switch {
		case u.Output >= 0:
			if reported != u.Output {
				t.Fatalf("Reported ignored output: %+v -> %d", u, reported)
			}
		case u.Total >= 0:
			if reported != u.Total {
				t.Fatalf("Reported ignored total: %+v -> %d", u, reported)
			}
		default:
			if reported != 0 || u.Known() {
				t.Fatalf("unknown usage leaked: %+v known=%v reported=%d",
					u, u.Known(), reported)
			}
		}
	})
}

// FuzzParseUsage drives ParseUsage with unbounded raw agent output. Where
// FuzzUsageTail only sees the ring's retained last few kilobytes, this pins
// the extractor's own contracts over the whole stream the pump could hand it:
// a counter is absent (-1) or within [0, maxPlausible], so another agent's
// sentinel can never leak into the run totals; Known and Reported stay
// coherent; and parsing is deterministic. Counters are deliberately not
// monotone under concatenation: a greedy digit run that crosses maxPlausible
// is rejected as one match, so a prefix may parse to a number its whole
// refuses (testdata corpus 561d58e24361a7f0).
func FuzzParseUsage(f *testing.F) {
	seeds := []string{
		`{"type":"assistant","message":{"usage":{"input_tokens":10,"output_tokens":42}}}`,
		`{"usage":{"output_tokens":900,"output_tokens_details":{"thinking_tokens":300}}}`,
		`{"choices":[{"delta":{"content":"partial"}}],"usage":{"prompt_tokens":1,"completion_tokens":2}}`,
		"tokens used: 12,345",
		"\nOutput tokens: 42\nTotal tokens: 77\n",
		// The plausibility boundary itself: 2^40 is a measurement, one more
		// is a misparse, and the int64 max sentinel from someone else's log
		// must never survive either.
		`{"usage":{"total_tokens":1099511627776}}`,
		`{"usage":{"total_tokens":1099511627777}}`,
		`{"usage":{"total_tokens":9223372036854775807}}`,
		`{"output_tokens":"1_000_000","completion_tokens":"12,345"}`,
		`{"outputTokens":` + strings.Repeat("9", 4096) + `}`,
		"OUTPUT TOKENS: 5\nToKeNs used: 6",
		strings.Repeat(`{"output_tokens":1}`, 1000),
		"héllo wörld — ünïcode tail 🐐",
	}
	for _, s := range seeds {
		f.Add([]byte(s), 0)
	}
	f.Fuzz(func(t *testing.T, data []byte, split int) {
		split = min(max(split, 0), len(data))
		for _, in := range [][]byte{data, data[:split], data[split:]} {
			u := ParseUsage(in)
			for _, c := range []struct {
				name string
				n    int
			}{
				{"output", u.Output}, {"thinking", u.Thinking}, {"total", u.Total},
			} {
				if c.n < -1 || int64(c.n) > maxPlausible {
					t.Fatalf("%s counter out of contract on %q: %d", c.name, in, c.n)
				}
			}

			reported := u.Reported()
			switch {
			case u.Output >= 0:
				if reported != u.Output {
					t.Fatalf("Reported ignored output on %q: %+v -> %d", in, u, reported)
				}
			case u.Total >= 0:
				if reported != u.Total {
					t.Fatalf("Reported ignored total on %q: %+v -> %d", in, u, reported)
				}
			default:
				if reported != 0 || u.Known() {
					t.Fatalf("unknown usage leaked on %q: %+v known=%v reported=%d",
						in, u, u.Known(), reported)
				}
			}

			if again := ParseUsage(in); again != u {
				t.Fatalf("ParseUsage is not deterministic on %q", in)
			}
		}
	})
}

func TestParseDshProvider(t *testing.T) {
	dump := `
plugins:
  - id: other-plugin
    provider: 'nope'
  - id: agent-default-model
    provider: "deepseek"
    model: 'chat'
`
	if got := parseDshProvider(dump); got != "deepseek" {
		t.Fatalf("got %q, want deepseek", got)
	}
	if got := parseDshProvider("nothing here"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

// FuzzParseDshProvider drives the dump-config parser with arbitrary CLI
// output. The captured provider is interpolated into a YAML overlay quoted
// scalar, so a value outside the charset the regex admits would break out of
// that quote or become a different file than dshPatchKey names.
func FuzzParseDshProvider(f *testing.F) {
	seeds := []string{
		`
plugins:
  - id: other-plugin
    provider: 'nope'
  - id: agent-default-model
    provider: "deepseek"
    model: 'chat'
`,
		"  - id: agent-default-model\n    provider: openai\n",
		"  - id: agent-default-model\n    provider: 'deep-seek.v1_2'\n",
		"- id: agent-default-model\nprovider: 'nope'\n",
		"  - id: agent-default-model\n    provider: \"x\"\n  - id: other\n    provider: y\n",
		"  - id: agent-default-model\n    model: chat\n",
		"provider: 'openai'\n  - id: agent-default-model\n",
		"  - id: agent-default-model\n    provider: 'o'penai'\n",
		"  - id: agent-default-model\r\n    provider: grok\r\n",
		"  - id: agent-default-model\n    provider: \n",
		"",
		strings.Repeat("  - id: other\n    provider: x\n", 40) +
			"  - id: agent-default-model\n    provider: last\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, dump string) {
		got := parseDshProvider(dump)
		if again := parseDshProvider(dump); again != got {
			t.Fatalf("parseDshProvider is not deterministic for %q: %q vs %q", dump, got, again)
		}
		if got == "" {
			return
		}
		if !dshProviderCharset(got) {
			t.Fatalf("provider %q is outside the overlay charset", got)
		}
		if strings.ContainsAny(got, "'\"\n\r:") {
			t.Fatalf("provider %q would break the YAML overlay quote", got)
		}
		if !strings.Contains(dump, "agent-default-model") {
			t.Fatalf("invented provider %q from a dump with no agent-default-model entry", got)
		}
		if !strings.Contains(dump, got) {
			t.Fatalf("invented provider %q, not present in %q", got, dump)
		}
	})
}

// dshProviderCharset is the capture of dshProviderRe: ASCII word characters,
// dots, and hyphens. The overlay quotes this value, so anything else is a
// parse bug rather than a YAML-injection hole.
func dshProviderCharset(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '_', c == '.', c == '-':
		default:
			return false
		}
	}
	return true
}

func TestParseUsagePicksUpThinkingTokens(t *testing.T) {
	u := ParseUsage([]byte(`{"usage":{"output_tokens":900,"output_tokens_details":{"thinking_tokens":300}}}`))
	if u.Output != 900 || u.Thinking != 300 {
		t.Fatalf("got %+v", u)
	}
	// An agent that reports no reasoning share leaves Thinking at -1, the
	// same "unreported" sentinel Output and Total use: a bare > 0 check
	// would also pass the fabricated 0, and consumers taking
	// max(Thinking, 0) then read "no reasoning reported" as "zero reasoning
	// happened", which the summary prints as a measured 0%.
	if q := ParseUsage([]byte(`{"usage":{"output_tokens":5}}`)); q.Thinking != -1 {
		t.Fatalf("unreported reasoning share = %+v, want Thinking -1 (unreported)", q)
	}
	// A tail with no oken at all takes the gate's early return, which must
	// carry the same sentinel rather than a fabricated 0.
	if q := ParseUsage([]byte("no usage here")); q.Thinking != -1 {
		t.Fatalf("gated-out tail = %+v, want Thinking -1 (unreported)", q)
	}
}

func TestCustomAgentInvocation(t *testing.T) {
	t.Cleanup(resetCustom(t))
	if err := Register("myagent", Custom{
		Argv:     []string{"myagent", "run", "--flag", "{prompt}"},
		Model:    []string{"--model", "{model}"},
		Stream:   []string{"--json"},
		Continue: []string{"--resume"},
	}); err != nil {
		t.Fatal(err)
	}
	if !current().isValid("myagent") {
		t.Fatal("a defined agent should be usable")
	}

	argv, err := BuildCmd(Spec{Tool: "myagent"}, "PROMPT", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(argv, " ") != "myagent run --flag PROMPT" {
		t.Fatalf("argv: %v", argv)
	}

	// Flags land before the prompt, which agents expect last.
	argv, err = BuildCmd(Spec{Tool: "myagent", Model: "big"}, "PROMPT",
		BuildOpts{Stream: true, Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "myagent run --json --resume --model big --flag PROMPT"
	if strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}
}

// An option that takes the prompt as its value reads the next argument, so a
// flag spliced between the two becomes the prompt and the review is lost.
// copilot's -p and feynman's --prompt are such options.
func TestCustomAgentFlagsStayOffThePromptOption(t *testing.T) {
	t.Cleanup(resetCustom(t))
	if err := Register("dashdash", Custom{
		Argv:   []string{"dashdash", "run", "--", "{prompt}"},
		Model:  []string{"--model", "{model}"},
		Stream: []string{"--json"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		spec Spec
		want []string
	}{
		{Spec{Tool: "copilot", Model: "m", Effort: "high"},
			[]string{"copilot", "--allow-all", "--continue", "--model", "m", "--reasoning-effort", "high", "-p", "PROMPT"}},
		{Spec{Tool: "feynman", Model: "m"}, []string{"feynman", "--model", "m", "--prompt", "PROMPT"}},
		{Spec{Tool: "dashdash", Model: "m"}, []string{"dashdash", "run", "--json", "--model", "m", "--", "PROMPT"}},
	} {
		argv, err := BuildCmd(c.spec, "PROMPT", BuildOpts{Stream: true, Continue: true})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(argv, c.want) {
			t.Errorf("BuildCmd(%+v):\n got %q\nwant %q", c.spec, argv, c.want)
		}
	}
}

// A definition can splice the model into its own argv with a {model}
// placeholder instead of a Model flag block. Such an agent accepts a pinned
// model, which lands exactly where the placeholder sits; one with nowhere to
// put a model refuses it instead of dropping it silently.
func TestCustomAgentModelPlaceholderInArgv(t *testing.T) {
	t.Cleanup(resetCustom(t))
	if err := Register("withmodel", Custom{
		Argv: []string{"withmodel", "--model={model}", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := Register("nomodel", Custom{
		Argv: []string{"nomodel", "-p", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}

	specs, err := ParseSpecs("withmodel:m1")
	if err != nil {
		t.Fatalf("an argv placeholder should accept a model: %v", err)
	}
	if len(specs) != 1 || specs[0].Model != "m1" {
		t.Fatalf("parsed specs wrong: %+v", specs)
	}
	argv, err := BuildCmd(Spec{Tool: "withmodel", Model: "m1"}, "PROMPT", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "withmodel --model=m1 PROMPT"; strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}

	if _, err := ParseSpecs("nomodel:m"); err == nil {
		t.Error("an agent with nowhere to put a model should refuse one")
	}
}

// A definition accepts a pinned effort through an Effort flag block or an
// {effort} placeholder in argv, mirroring how Model works; one with neither
// refuses @effort instead of dropping it silently.
func TestCustomAgentEffort(t *testing.T) {
	t.Cleanup(resetCustom(t))
	if err := Register("witheffort", Custom{
		Argv:   []string{"witheffort", "-p", "{prompt}"},
		Model:  []string{"--model", "{model}"},
		Effort: []string{"--reasoning", "{effort}"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := Register("inargv", Custom{
		Argv: []string{"inargv", "--effort={effort}", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := Register("noeffort", Custom{
		Argv: []string{"noeffort", "-p", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}

	specs, err := ParseSpecs("witheffort:m1@high")
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || specs[0].Effort != "high" {
		t.Fatalf("parsed specs wrong: %+v", specs)
	}
	argv, err := BuildCmd(specs[0], "PROMPT", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "witheffort --model m1 --reasoning high -p PROMPT"; strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}

	if _, err := ParseSpecs("inargv@low"); err != nil {
		t.Fatalf("an argv placeholder should accept an effort: %v", err)
	}
	argv, err = BuildCmd(Spec{Tool: "inargv", Effort: "low"}, "PROMPT", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "inargv --effort=low PROMPT"; strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}

	if _, err := ParseSpecs("noeffort@high"); err == nil {
		t.Error("an agent with nowhere to put an effort should refuse one")
	}
}

// An argument may carry more than one placeholder, and every one of them has
// to expand. A definition that packs its settings into a single option had
// only the first kind replaced, so the agent was launched with a literal
// "{effort}" (or "{model}") on its command line.
func TestCustomAgentExpandsEveryPlaceholderInOneArgument(t *testing.T) {
	t.Cleanup(resetCustom(t))
	if err := Register("packed", Custom{
		Argv: []string{"packed", "--opts=model={model},effort={effort}", "-p", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}
	argv, err := BuildCmd(Spec{Tool: "packed", Model: "m1", Effort: "high"}, "PROMPT", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "packed --opts=model=m1,effort=high -p PROMPT"; strings.Join(argv, " ") != want {
		t.Fatalf("argv:\n got %v\nwant %s", argv, want)
	}

	// The prompt is review text, not a template: a placeholder inside it is
	// content the review wrote and must reach the agent unchanged.
	if err := Register("promptfirst", Custom{
		Argv: []string{"promptfirst", "{prompt}", "--model={model}"},
	}); err != nil {
		t.Fatal(err)
	}
	argv, err = BuildCmd(Spec{Tool: "promptfirst", Model: "m1"},
		"describe {model} in the config", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"promptfirst", "describe {model} in the config", "--model=m1"}; !slices.Equal(argv, want) {
		t.Fatalf("argv:\n got %q\nwant %q", argv, want)
	}
}

// A placeholder the spec never pinned must not reach the agent as an empty
// value. The Model and Effort blocks are simply not appended when there is
// nothing to put in them, and an {model} or {effort} written into argv has to
// degrade the same way: "--model=" is not "no model", it is a model named the
// empty string, which the CLI either rejects or takes.
func TestCustomAgentDropsArgumentsWithNothingToPutInThem(t *testing.T) {
	t.Cleanup(resetCustom(t))
	if err := Register("inargv", Custom{
		Argv: []string{"inargv", "--model={model}", "--effort={effort}", "-p", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := Register("blocks", Custom{
		Argv:   []string{"blocks", "-p", "{prompt}"},
		Model:  []string{"--model", "{model}"},
		Effort: []string{"--effort", "{effort}"},
	}); err != nil {
		t.Fatal(err)
	}
	// Two arguments are the one spelling --agent-cmd has for most CLIs, and an
	// option without its value would take the next argument.
	if err := Register("pairs", Custom{
		Argv: []string{"pairs", "--yes", "--model", "{model}", "--at=low", "{effort}", "-p", "{prompt}", "-e", "{effort}"},
	}); err != nil {
		t.Fatal(err)
	}

	// The two spellings agree with each other, pinned or not.
	for _, c := range []struct {
		spec Spec
		want string
	}{
		{Spec{Tool: "inargv"}, "inargv -p PROMPT"},
		{Spec{Tool: "blocks"}, "blocks -p PROMPT"},
		{Spec{Tool: "inargv", Model: "m1"}, "inargv --model=m1 -p PROMPT"},
		{Spec{Tool: "inargv", Model: "m1", Effort: "high"},
			"inargv --model=m1 --effort=high -p PROMPT"},
		{Spec{Tool: "inargv", Effort: "high"}, "inargv --effort=high -p PROMPT"},
		{Spec{Tool: "pairs"}, "pairs --yes --at=low -p PROMPT"},
		{Spec{Tool: "pairs", Model: "m1"}, "pairs --yes --model m1 --at=low -p PROMPT"},
		{Spec{Tool: "pairs", Effort: "high"}, "pairs --yes --at=low high -p PROMPT -e high"},
	} {
		argv, err := BuildCmd(c.spec, "PROMPT", BuildOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(argv, " "); got != c.want {
			t.Errorf("BuildCmd(%+v):\n got %s\nwant %s", c.spec, got, c.want)
		}
	}

	// The argument holding the prompt is the task. Dropping it would launch
	// the agent with nothing to do, which is worse than an unexpanded token,
	// so it survives whatever else it mentions.
	if err := Register("packed", Custom{
		Argv: []string{"packed", "-p", "{prompt} (model {model})"},
	}); err != nil {
		t.Fatal(err)
	}
	argv, err := BuildCmd(Spec{Tool: "packed"}, "PROMPT", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"packed", "-p", "PROMPT (model )"}; !slices.Equal(argv, want) {
		t.Fatalf("the prompt argument was not kept intact:\n got %q\nwant %q", argv, want)
	}
}

func TestCustomAgentRejectsBadDefinitions(t *testing.T) {
	t.Cleanup(resetCustom(t))
	cases := map[string]Custom{
		"no argv":                    {},
		"blank executable":           {Argv: []string{" ", "{prompt}"}},
		"blank argument in argv":     {Argv: []string{"x", " ", "{prompt}"}},
		"blank argument in model":    {Argv: []string{"x", "{prompt}"}, Model: []string{"--m", " ", "{model}"}},
		"blank argument in effort":   {Argv: []string{"x", "{prompt}"}, Effort: []string{"--e", " ", "{effort}"}},
		"blank argument in stream":   {Argv: []string{"x", "{prompt}"}, Stream: []string{" "}},
		"blank argument in continue": {Argv: []string{"x", "{prompt}"}, Continue: []string{""}},
		"blank argument in acp":      {Argv: []string{"x", "{prompt}"}, ACP: []string{""}},
		"placeholder in acp":         {Argv: []string{"x", "{prompt}"}, ACP: []string{"x", "{prompt}"}},
		"no prompt":                  {Argv: []string{"x", "--flag"}},
		"multiple prompts":           {Argv: []string{"x", "{prompt}", "{prompt}"}},
		"model without placeholder":  {Argv: []string{"x", "{prompt}"}, Model: []string{"--m"}},
		"prompt in model":            {Argv: []string{"x", "{prompt}"}, Model: []string{"--m", "{prompt}"}},
		"effort without placeholder": {Argv: []string{"x", "{prompt}"}, Effort: []string{"--e"}},
		"prompt in effort":           {Argv: []string{"x", "{prompt}"}, Effort: []string{"--e", "{prompt}"}},
		"prompt in stream":           {Argv: []string{"x", "{prompt}"}, Stream: []string{"--json", "{prompt}"}},
		"prompt in continue":         {Argv: []string{"x", "{prompt}"}, Continue: []string{"-c", "{prompt}"}},
		"usage without roots":        {Argv: []string{"x", "{prompt}"}, Usage: &UsageSpec{}},
		"usage with blank roots":     {Argv: []string{"x", "{prompt}"}, Usage: &UsageSpec{Roots: []string{"", "  "}}},
		"usage with one blank root":  {Argv: []string{"x", "{prompt}"}, Usage: &UsageSpec{Roots: []string{"/valid", ""}}},
		"usage with blank suffix":    {Argv: []string{"x", "{prompt}"}, Usage: &UsageSpec{Roots: []string{"/valid"}, Suffix: "  "}},
		"note with formatting rune":  {Argv: []string{"x", "{prompt}"}, Note: "two\u200Blines"},
	}
	for name, def := range cases {
		if err := Register("tmp", def); err == nil {
			t.Errorf("%s should be rejected", name)
		}
	}
	if err := Register("bad name", Custom{Argv: []string{"x", "{prompt}"}}); err == nil {
		t.Error("a name with a space should be rejected")
	}
	// A name is drawn as a label in the dashboard and the launcher and is the
	// key every lookup uses, so a control character or a formatting character in
	// one corrupts the frame or makes two names print alike, and bytes that are
	// not valid UTF-8 make every later comparison a byte comparison the reader
	// cannot reproduce.
	for _, name := range []string{
		"two\nlines", "carriage\rreturn", "escape\x1b[31m", "delete\x7f",
		"bidi\u202Eoverride", "zero\u200Bwidth", "line\u2028separator",
		"invalid\xffutf8",
	} {
		if err := Register(name, Custom{Argv: []string{"x", "{prompt}"}}); err == nil {
			t.Errorf("name %q should be rejected", name)
		}
	}
	// Built-ins are not redefinable: a wrong redefinition of claude would be
	// invisible and would run something else entirely.
	if err := Register("claude", Custom{Argv: []string{"x", "{prompt}"}}); err == nil {
		t.Error("redefining a built-in should be rejected")
	}
}

func TestParseAgentCmd(t *testing.T) {
	name, def, err := ParseAgentCmd("pi=pi --agent reviewer -p {prompt}")
	if err != nil {
		t.Fatal(err)
	}
	if name != "pi" {
		t.Fatalf("name: %q", name)
	}
	if strings.Join(def.Argv, " ") != "pi --agent reviewer -p {prompt}" {
		t.Fatalf("argv: %v", def.Argv)
	}
	for _, bad := range []string{"noequals", "=argv", "name=", "name=no-placeholder"} {
		if _, _, err := ParseAgentCmd(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

// TestParseAgentCmdComposesName pins the normalization ParseAgentCmd applies
// before handing a name back.
//
// The caller folds what it gets to notice a duplicate --agent-cmd, and folds
// it as text. A decomposed name folded as text never meets its composed twin,
// so a --agent-cmd written one way and one written the other both survived
// the duplicate check and arrived at Register as two spellings of a single
// name. The loser was refused with "is already defined as X", quoting two
// names that print identically and naming case as the difference, which is
// neither the difference nor actionable.
func TestParseAgentCmdComposesName(t *testing.T) {
	const nfd = "cafe\u0301-agent" // e + COMBINING ACUTE, as a macOS volume spells it
	const nfc = "caf\u00e9-agent"

	decomposed, _, err := ParseAgentCmd(nfd + "=x {prompt}")
	if err != nil {
		t.Fatal(err)
	}
	composed, _, err := ParseAgentCmd(nfc + "=x {prompt}")
	if err != nil {
		t.Fatal(err)
	}
	// Byte equality is the whole of what the caller's fold needs, and it is
	// what this asserts: a text fold of a name that is already byte-equal
	// cannot miss its twin.
	if decomposed != composed {
		t.Fatalf("ParseAgentCmd returned two spellings of one name: %q and %q", decomposed, composed)
	}
}

// FuzzParseAgentCmd tests the --agent-cmd CLI parser against arbitrary input.
// It must never panic, must require NAME=ARGV syntax with valid name characters
// and a {prompt} placeholder, and must round-trip valid definitions.
func FuzzParseAgentCmd(f *testing.F) {
	seeds := []string{
		"pi=pi --agent reviewer -p {prompt}",
		"custom=custom -p {prompt} --model {model}",
		"noequals",
		"=argv",
		"name=",
		"name=no-placeholder",
		"bad name=cmd {prompt}",
		"x=x {prompt} {model} {effort}",
		"",
		"=",
		"===",
		"a=b c {prompt}",
		"name=   \t\n  ",
		"name\t=cmd {prompt}",
		"name:foo=cmd {prompt}",
		"name,foo=cmd {prompt}",
		"name@foo=cmd {prompt}",
		"name=x {prompt}\ny",
		"name=cmd '{prompt}'",
		"\x00=\x00 {prompt}",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		name, def, err := ParseAgentCmd(s)
		if err != nil {
			if name != "" || len(def.Argv) != 0 {
				t.Fatalf("ParseAgentCmd(%q) returned non-empty name=%q def=%+v on error: %v", s, name, def, err)
			}
			if err.Error() == "" {
				t.Fatalf("ParseAgentCmd(%q) returned empty error message", s)
			}
			return
		}
		if name == "" {
			t.Fatalf("ParseAgentCmd(%q) accepted empty name", s)
		}
		if strings.ContainsAny(name, " \t,:=@") {
			t.Fatalf("ParseAgentCmd(%q) accepted name with separator characters: %q", s, name)
		}
		if len(def.Argv) == 0 {
			t.Fatalf("ParseAgentCmd(%q) returned empty Argv", s)
		}
		hasPrompt := false
		for _, arg := range def.Argv {
			if strings.Contains(arg, "{prompt}") {
				hasPrompt = true
				break
			}
		}
		if !hasPrompt {
			t.Fatalf("ParseAgentCmd(%q) accepted Argv without {prompt}: %v", s, def.Argv)
		}

		// Invariant: re-parsing the normalized NAME=ARGV must succeed and match.
		resynthesized := name + "=" + strings.Join(def.Argv, " ")
		name2, def2, err2 := ParseAgentCmd(resynthesized)
		if err2 != nil {
			t.Fatalf("re-parsing synthesized %q failed: %v", resynthesized, err2)
		}
		if name2 != name || !slices.Equal(def2.Argv, def.Argv) {
			t.Fatalf("re-parsing synthesized %q yielded name=%q argv=%v, want name=%q argv=%v",
				resynthesized, name2, def2.Argv, name, def.Argv)
		}
	})
}

func TestPiFamilyDefinitions(t *testing.T) {
	// The pi family ships as definitions rather than code. Each one must
	// produce a runnable argv with the prompt last.
	for _, name := range []string{"pi", "prime-agent", "feynman", "omp"} {
		def, ok := CustomDef(name)
		if !ok {
			t.Fatalf("%s should ship as a definition", name)
		}
		if err := def.validate(name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		argv, err := BuildCmd(Spec{Tool: name}, "PROMPT", BuildOpts{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// Checking only the two ends passes on a dropped one-shot flag, which
		// is the whole point of each definition: pi-family CLIs read the
		// prompt from a flag, not from stdin.
		want := map[string][]string{
			"pi":          {"pi", "-p", "PROMPT"},
			"prime-agent": {"prime-agent", "-p", "PROMPT"},
			"feynman":     {"feynman", "--prompt", "PROMPT"},
			"omp":         {"omp", "-p", "PROMPT"},
		}[name]
		if !slices.Equal(argv, want) {
			t.Errorf("%s: argv\n got %v\nwant %v", name, argv, want)
		}
		if !takesModel(name, def, true) {
			t.Errorf("%s: should accept a model", name)
		}
	}
}

func TestPiFamilyStreamAndTranscripts(t *testing.T) {
	// pi, prime-agent, and omp have a json output mode, so Stream must change
	// their argv; feynman does not, and must not be given a flag it would
	// reject.
	for _, name := range []string{"pi", "prime-agent", "omp"} {
		streamed, err := BuildCmd(Spec{Tool: name}, "PROMPT", BuildOpts{Stream: true})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// "argv changed" is the weakest statement about a flag contract: it
		// passes on a typo. Each of the three is a pi fork, so the machine
		// readable mode is the one read off pi's --help.
		want := map[string][]string{
			"pi":          {"pi", "--mode", "json", "-p", "PROMPT"},
			"prime-agent": {"prime-agent", "--mode", "json", "-p", "PROMPT"},
			"omp":         {"omp", "--mode", "json", "-p", "PROMPT"},
		}[name]
		if !slices.Equal(streamed, want) {
			t.Errorf("%s: streamed argv\n got %v\nwant %v", name, streamed, want)
		}
	}
	plain, err := BuildCmd(Spec{Tool: "feynman"}, "PROMPT", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	streamed, err := BuildCmd(Spec{Tool: "feynman"}, "PROMPT", BuildOpts{Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plain, streamed) {
		t.Error("feynman has no json mode; claiming one would break it")
	}

	// Verified agents are auto-detectable; unverified ones are not.
	if IsOptIn("pi") || IsOptIn("prime-agent") || IsOptIn("feynman") {
		t.Error("verified definitions should be auto-detectable")
	}
	if !IsOptIn("omp") {
		t.Error("an unverified invocation must not be auto-detected")
	}
	// A builtin-table name and an operator-defined name: the hard-coded
	// clanker entry and a custom def's opt_in flag both gate
	// auto-detection, and dropping either branch would let the tool run
	// unnamed. A name with no definition at all is never opt-in.
	if !IsOptIn("clanker") {
		t.Error("the built-in opt-in table must keep clanker named explicitly")
	}
	if IsOptIn("no-such-agent-xyz") {
		t.Error("an unknown tool must not read as opt-in")
	}
	func() {
		t.Cleanup(resetCustom(t))
		if err := Register("optinprobe", Custom{Argv: []string{"optinprobe", "-p", "{prompt}"}}); err != nil {
			t.Fatal(err)
		}
		if IsOptIn("optinprobe") {
			t.Error("a custom definition without opt_in became opt-in")
		}
		Unregister("optinprobe")
		if err := Register("optinprobe", Custom{Argv: []string{"optinprobe", "-p", "{prompt}"}, OptIn: true}); err != nil {
			t.Fatal(err)
		}
		if !IsOptIn("optinprobe") {
			t.Error("a custom opt_in definition lost its opt-in gate")
		}
	}()

	// The three with known session stores can report live tokens.
	for _, name := range []string{"pi", "prime-agent", "feynman"} {
		def, _ := CustomDef(name)
		if def.Usage == nil || len(def.Usage.Roots) == 0 {
			t.Errorf("%s: no transcript location, so no live tokens", name)
		}
	}
}

// Shipped distinguishes the binary's own pi-family definitions from an
// operator's: the notoktop build refuses only the operator's transcript
// roots, so a false negative would refuse every plain --list and a false
// positive would wave an operator root through unmeasured. Redefining a
// shipped name through the registry (the agents.json path) must flip it.
func TestShippedReportsOnlyUnchangedBuiltins(t *testing.T) {
	t.Cleanup(resetCustom(t))
	for _, name := range []string{"pi", "prime-agent", "feynman", "omp"} {
		if !Shipped(name) {
			t.Errorf("Shipped(%q) = false, want the shipped definition", name)
		}
	}
	// copilot is an optional default, not a shipped definition.
	if Shipped("copilot") {
		t.Error("Shipped(copilot) = true, want false for an optional default")
	}
	if Shipped("no-such-agent-xyz") {
		t.Error("Shipped(unknown) = true, want false")
	}
	// Replace pi with a different definition through the registry, the
	// way agents.json does: no longer the shipped one.
	def, _ := CustomDef("pi")
	Unregister("pi")
	changed := def
	changed.Note = "operator override"
	if err := Register("pi", changed); err != nil {
		t.Fatal(err)
	}
	if Shipped("pi") {
		t.Error("Shipped(pi) = true after an operator redefinition, want false")
	}
	// Restore: identical again.
	Unregister("pi")
	if err := Register("pi", def); err != nil {
		t.Fatal(err)
	}
	if !Shipped("pi") {
		t.Error("Shipped(pi) = false after restoring the shipped definition")
	}
}

func TestCustomAgentFileRoundTrip(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	body := `{"piclone":{"argv":["piclone","-p","{prompt}"],"acp":["piclone","acp"],"stream":["--jsonl"],"note":"test"}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Fatal(err)
	}
	argv, err := BuildCmd(Spec{Tool: "piclone"}, "PROMPT", BuildOpts{Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(argv, "--jsonl") {
		t.Fatal("stream flags from the file were lost")
	}
	if def, ok := CustomDef("piclone"); !ok || !slices.Equal(def.ACP, []string{"piclone", "acp"}) {
		t.Fatalf("ACP command from the file was lost: %+v", def)
	}
	// A missing file is normal, not an error.
	if err := LoadCustomFile(filepath.Join(dir, "absent.json")); err != nil {
		t.Fatalf("missing file should be fine: %v", err)
	}
	// A malformed one must refuse rather than run with a half-loaded set.
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(bad); err == nil {
		t.Fatal("malformed definitions should be rejected")
	}
}

// A process that loads definitions more than once (the web server
// validating argv repeatedly) must not clash with itself, and a changed
// file must replace what its last load installed.
func TestLoadCustomFileReloadIsIdempotent(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"piclone":{"argv":["piclone","-p","{prompt}"],"stream":["--jsonl"]}}`)
	if err := LoadCustomFile(path); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Fatalf("reloading the unchanged file: %v", err)
	}
	if def, ok := CustomDef("piclone"); !ok || !slices.Equal(def.Stream, []string{"--jsonl"}) {
		t.Fatalf("definition lost on reload: %+v", def)
	}
	// A changed file replaces its predecessor's definitions.
	write(`{"piclone":{"argv":["piclone","-p","{prompt}"],"stream":["--ndjson"]}}`)
	if err := LoadCustomFile(path); err != nil {
		t.Fatal(err)
	}
	if def, ok := CustomDef("piclone"); !ok || !slices.Equal(def.Stream, []string{"--ndjson"}) {
		t.Fatalf("changed definition not installed: %+v", def)
	}
	// A renamed definition removes the old name.
	write(`{"otherclone":{"argv":["otherclone","-p","{prompt}"]}}`)
	if err := LoadCustomFile(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := CustomDef("piclone"); ok {
		t.Fatal("replaced definition still registered")
	}
	if _, ok := CustomDef("otherclone"); !ok {
		t.Fatal("new definition not registered")
	}
	// And the new content is idempotent in turn.
	if err := LoadCustomFile(path); err != nil {
		t.Fatalf("reloading the replaced file: %v", err)
	}
	// A changed-but-invalid file is refused with the previous definitions
	// still active and usable: the web server validates repeatedly in one
	// process, and a half-saved file must not unregister agents that exist.
	write(`{not json`)
	if err := LoadCustomFile(path); err == nil {
		t.Fatal("malformed changed file should be rejected")
	}
	if _, ok := CustomDef("otherclone"); !ok {
		t.Fatal("rejected malformed file unregistered the previous definitions")
	}
	if argv, err := BuildCmd(Spec{Tool: "otherclone"}, "PROMPT", BuildOpts{}); err != nil || !slices.Equal(argv, []string{"otherclone", "-p", "PROMPT"}) {
		t.Fatalf("previous definition not usable after rejected file: %v, %v", argv, err)
	}
	// The same for a file that decodes but clashes with itself after
	// folding, and for one that clashes with a name from another source:
	// only this path's own previous names may be replaced.
	write(`{"Alpha":{"argv":["x","{prompt}"]},"alpha":{"argv":["y","{prompt}"]}}`)
	if err := LoadCustomFile(path); err == nil {
		t.Fatal("case-clashing changed file should be rejected")
	}
	if _, ok := CustomDef("otherclone"); !ok {
		t.Fatal("rejected case-clashing file unregistered the previous definitions")
	}
	if _, ok := CustomDef("Alpha"); ok {
		t.Fatal("rejected case-clashing file partially registered")
	}
	if err := Register("outsider", Custom{Argv: []string{"outsider", "-p", "{prompt}"}}); err != nil {
		t.Fatal(err)
	}
	write(`{"Outsider":{"argv":["x","{prompt}"]}}`)
	if err := LoadCustomFile(path); err == nil {
		t.Fatal("changed file clashing with another source should be rejected")
	}
	if def, ok := CustomDef("outsider"); !ok || !slices.Equal(def.Argv, []string{"outsider", "-p", "{prompt}"}) {
		t.Fatalf("clashing file replaced another source's definition: %+v", def)
	}
	if _, ok := CustomDef("otherclone"); !ok {
		t.Fatal("rejected clashing file unregistered the previous definitions")
	}
	// Deleting the file revokes what it loaded, in this same process.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Fatalf("loading a deleted file: %v", err)
	}
	if _, ok := CustomDef("otherclone"); ok {
		t.Fatal("deleted file's definitions still registered")
	}
	// A recreated file loads in full again, even with content identical to
	// the last good load: deletion dropped the cache entry with the names.
	write(`{"otherclone":{"argv":["otherclone","-p","{prompt}"]}}`)
	if err := LoadCustomFile(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := CustomDef("otherclone"); !ok {
		t.Fatal("recreated file's definition not registered")
	}
}

// The web server revalidates agents.json while a run it started looks agents
// up. Every version of the file defines aaa, so no lookup may miss it.
func TestLoadCustomFileSwapHasNoGap(t *testing.T) {
	t.Cleanup(resetCustom(t))
	path := filepath.Join(t.TempDir(), "agents.json")
	load := func(version int) {
		t.Helper()
		var b strings.Builder
		b.WriteString(`{"aaa":{"argv":["aaa","{prompt}"]}`)
		for i := range 50 {
			fmt.Fprintf(&b, `,"filler%d":{"argv":["v%d","{prompt}"]}`, i, version)
		}
		b.WriteString("}")
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := LoadCustomFile(path); err != nil {
			t.Fatal(err)
		}
	}
	load(0)
	stop := make(chan struct{})
	misses := make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				misses <- n
				return
			default:
				if _, ok := CustomDef("aaa"); !ok {
					n++
				}
			}
		}
	}()
	for version := range 20 {
		load(version + 1)
	}
	close(stop)
	if n := <-misses; n != 0 {
		t.Fatalf("%d lookups missed an agent every version of the file defines", n)
	}
}

// agents.json may not redefine a shipped name, and the refusal must not claim
// that two identical spellings differ by case.
func TestLoadCustomFileRefusesAShippedName(t *testing.T) {
	t.Cleanup(resetCustom(t))
	path := filepath.Join(t.TempDir(), "agents.json")
	if err := os.WriteFile(path, []byte(`{"pi":{"argv":["my-pi","{prompt}"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	err := LoadCustomFile(path)
	if err == nil || strings.Contains(err.Error(), "case") || !strings.Contains(err.Error(), "--agent-cmd") {
		t.Fatalf("err = %v, want a refusal naming --agent-cmd", err)
	}
	if !Shipped("pi") {
		t.Fatal("the refused file replaced the shipped definition")
	}
}

// One command line's definitions win over the registry's while they are set, and
// leave it as it was.
func TestOverrides(t *testing.T) {
	t.Cleanup(resetCustom(t))
	old := Custom{Argv: []string{"oldtool", "-p", "{prompt}"}, Stream: []string{"--old"}}
	if err := Register("replacedagent", old); err != nil {
		t.Fatal(err)
	}
	before := CustomNames()
	defs, err := ParseAgentCmds([]string{"ReplacedAgent=newtool {prompt}", "onlyhere=newtool {prompt}", "copilot=newtool {prompt}"})
	if err != nil {
		t.Fatal(err)
	}
	argv := func(def Custom, _ bool) string { return strings.Join(def.Argv, " ") }
	specs := func(o Overrides) string {
		got, err := o.ParseSpecs("REPLACEDAGENT,onlyhere,copilot")
		if err != nil {
			return err.Error()
		}
		return strings.Join(Labels(got), " ")
	}

	// Parsed and not set, they answer for their own command line alone.
	if got := argv(defs.CustomDef("replacedagent")); got != "newtool {prompt}" {
		t.Errorf("the command line runs %q, want its own definition", got)
	}
	if got := specs(defs); got != "replacedagent onlyhere copilot" {
		t.Errorf("the command line names %q", got)
	}
	if _, _, err := defs.ParseBin("onlyhere=/bin/sh"); err != nil {
		t.Errorf("--bin for an agent the command line defines: %v", err)
	}
	if def, _ := CustomDef("replacedagent"); !reflect.DeepEqual(def, old) || !slices.Equal(CustomNames(), before) {
		t.Errorf("parsing changed the run in progress: %+v, %q", def, CustomNames())
	}

	SetOverrides(defs)
	if got := argv(CustomDef("replacedAGENT")); got != "newtool {prompt}" || Binary("onlyhere") != "newtool" {
		t.Errorf("the run launches %q and %q", got, Binary("onlyhere"))
	}
	// The replaced name is listed once, as the command line spells it.
	want := append(slices.DeleteFunc(slices.Clone(before), func(n string) bool { return n == "replacedagent" }), "ReplacedAgent", "onlyhere")
	fuzzy.Sort(want)
	if got := CustomNames(); !slices.Equal(got, want) {
		t.Errorf("CustomNames() = %q, want %q", got, want)
	}

	SetOverrides(nil)
	if def, _ := CustomDef("replacedagent"); !reflect.DeepEqual(def, old) || !slices.Equal(CustomNames(), before) {
		t.Errorf("after the run: %+v, %q", def, CustomNames())
	}
	if got := specs(current()); !strings.Contains(got, `unknown tool: "onlyhere"`) || strings.Contains(got, "onlyhere,") {
		t.Errorf("after the run the agent it defined reads %q", got)
	}
	// The optional default is still a default, which agents.json may define.
	path := filepath.Join(t.TempDir(), "agents.json")
	if err := os.WriteFile(path, []byte(`{"copilot":{"argv":["mine","{prompt}"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Error(err)
	}
}

func TestParseAgentCmdsRefusals(t *testing.T) {
	for _, c := range []struct {
		cmds []string
		want string
	}{
		{[]string{"claude=x {prompt}"}, "built-in"},
		{[]string{"mine=x {prompt}", "Claude=x {prompt}"}, "--agent-cmd Claude=x {prompt}: \"Claude\" is a built-in"},
		{[]string{"mine=x {prompt}", "MINE=y {prompt}"}, "given twice"},
		{[]string{"mine=x"}, "--agent-cmd mine=x: "},
	} {
		if defs, err := ParseAgentCmds(c.cmds); defs != nil || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q = %v, %v; want %q", c.cmds, defs, err, c.want)
		}
	}
}

func TestAgentsExampleJsonIsValid(t *testing.T) {
	t.Cleanup(resetCustom(t))
	path := filepath.Join("..", "..", "agents.example.json")
	if err := LoadCustomFile(path); err != nil {
		t.Fatalf("agents.example.json failed to load or validate: %v", err)
	}
	def, ok := CustomDef("myagent")
	if !ok {
		t.Fatal("myagent not defined from agents.example.json")
	}
	if len(def.Argv) == 0 {
		t.Fatal("myagent argv is empty")
	}
	if def.Usage == nil || def.Usage.Suffix != ".jsonl" || def.Usage.Cumulative || def.Usage.HeaderCwd {
		t.Fatalf("myagent usage options unexpected: %+v", def.Usage)
	}
}

func TestCustomAgentMismatchedPlaceholdersRejected(t *testing.T) {
	t.Cleanup(resetCustom(t))
	base := Custom{Argv: []string{"testagent", "-p", "{prompt}"}}

	for _, tc := range []struct {
		name string
		def  Custom
		want string
	}{
		{
			name: "model with effort",
			def:  Custom{Argv: base.Argv, Model: []string{"--model", "{model}", "--effort", "{effort}"}},
			want: "model cannot contain {effort}",
		},
		{
			name: "effort with model",
			def:  Custom{Argv: base.Argv, Effort: []string{"--effort", "{effort}", "--model", "{model}"}},
			want: "effort cannot contain {model}",
		},
		{
			name: "stream with model",
			def:  Custom{Argv: base.Argv, Stream: []string{"--model", "{model}"}},
			want: "stream cannot contain {model}",
		},
		{
			name: "stream with effort",
			def:  Custom{Argv: base.Argv, Stream: []string{"--effort", "{effort}"}},
			want: "stream cannot contain {effort}",
		},
		{
			name: "continue with model",
			def:  Custom{Argv: base.Argv, Continue: []string{"--model", "{model}"}},
			want: "continue cannot contain {model}",
		},
		{
			name: "continue with effort",
			def:  Custom{Argv: base.Argv, Continue: []string{"--effort", "{effort}"}},
			want: "continue cannot contain {effort}",
		},
		{
			name: "executable with prompt",
			def:  Custom{Argv: []string{"{prompt}", "-p", "{prompt}"}},
			want: "argv executable cannot contain {prompt}",
		},
		{
			name: "executable with model",
			def:  Custom{Argv: []string{"agent-{model}", "-p", "{prompt}"}},
			want: "argv executable cannot contain {model}",
		},
		{
			name: "executable with effort",
			def:  Custom{Argv: []string{"agent-{effort}", "-p", "{prompt}"}},
			want: "argv executable cannot contain {effort}",
		},
		{
			name: "model list when argv contains model",
			def:  Custom{Argv: []string{"testagent", "-m", "{model}", "-p", "{prompt}"}, Model: []string{"--model", "{model}"}},
			want: "model cannot be specified when argv contains {model}",
		},
		{
			name: "effort list when argv contains effort",
			def:  Custom{Argv: []string{"testagent", "-e", "{effort}", "-p", "{prompt}"}, Effort: []string{"--effort", "{effort}"}},
			want: "effort cannot be specified when argv contains {effort}",
		},
		{
			name: "usage roots with prompt",
			def:  Custom{Argv: base.Argv, Usage: &UsageSpec{Roots: []string{"~/.sessions/{prompt}"}}},
			want: "usage.roots cannot contain {prompt}",
		},
		{
			name: "usage roots with model",
			def:  Custom{Argv: base.Argv, Usage: &UsageSpec{Roots: []string{"~/.sessions/{model}"}}},
			want: "usage.roots cannot contain {model}",
		},
		{
			name: "usage roots with effort",
			def:  Custom{Argv: base.Argv, Usage: &UsageSpec{Roots: []string{"~/.sessions/{effort}"}}},
			want: "usage.roots cannot contain {effort}",
		},
		{
			name: "usage suffix with prompt",
			def:  Custom{Argv: base.Argv, Usage: &UsageSpec{Roots: []string{"~/.sessions"}, Suffix: ".{prompt}"}},
			want: "usage.suffix cannot contain {prompt}",
		},
		{
			name: "usage suffix with model",
			def:  Custom{Argv: base.Argv, Usage: &UsageSpec{Roots: []string{"~/.sessions"}, Suffix: ".{model}"}},
			want: "usage.suffix cannot contain {model}",
		},
		{
			name: "usage suffix with effort",
			def:  Custom{Argv: base.Argv, Usage: &UsageSpec{Roots: []string{"~/.sessions"}, Suffix: ".{effort}"}},
			want: "usage.suffix cannot contain {effort}",
		},
		{
			name: "note whitespace only",
			def:  Custom{Argv: base.Argv, Note: "   "},
			want: "note cannot be whitespace only",
		},
		// A note is printed beside the agent's name in a doctor row and on
		// the launcher's own line, so it draws on a terminal exactly as
		// written. Refused rather than stripped, the way a name is.
		{
			name: "note with a newline",
			def:  Custom{Argv: base.Argv, Note: "first\nsecond"},
			want: "note cannot hold control or formatting characters",
		},
		{
			name: "note with an escape sequence",
			def:  Custom{Argv: base.Argv, Note: "\x1b[31mred"},
			want: "note cannot hold control or formatting characters",
		},
		{
			name: "note with a bidi override",
			def:  Custom{Argv: base.Argv, Note: "right\u202Eleft"},
			want: "note cannot hold control or formatting characters",
		},
		{
			name: "note with a zero-width joiner",
			def:  Custom{Argv: base.Argv, Note: "tw\u200Bwo"},
			want: "note cannot hold control or formatting characters",
		},
		{
			name: "note that is not valid UTF-8",
			def:  Custom{Argv: base.Argv, Note: "broken\xff"},
			want: "note cannot hold control or formatting characters",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.def.validate("testagent")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestCustomAgentFileBOM(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	body := "\xef\xbb\xbf" + `{"bomagent":{"argv":["mytool","-p","{prompt}"]}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Fatalf("failed to load agents.json with UTF-8 BOM: %v", err)
	}
	if _, ok := CustomDef("bomagent"); !ok {
		t.Fatal("bomagent not registered")
	}
}

// A misspelled key must refuse startup rather than silently change what the
// definition does: an ignored "optin" would auto-detect an agent its author
// had marked opt-in, and a dropped "usage" would quietly lose live tokens.
func TestCustomAgentFileUnknownField(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	body := `{"piclone":{"argv":["piclone","-p","{prompt}"],"optin":true}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	err := LoadCustomFile(path)
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("want an unknown-field rejection naming the key, got %v", err)
	}
}

func TestCustomAgentFileDuplicateKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		key  string
	}{
		{"agent", `{"piclone":{"argv":["first","{prompt}"]},"piclone":{"argv":["second","{prompt}"]}}`, "piclone"},
		{"argv", `{"piclone":{"argv":["first","{prompt}"],"argv":["second","{prompt}"]}}`, "argv"},
		{"opt_in", `{"piclone":{"argv":["x","{prompt}"],"opt_in":true,"opt_in":false}}`, "opt_in"},
		{"case variant", `{"piclone":{"argv":["x","{prompt}"],"opt_in":true,"OPT_IN":false}}`, "OPT_IN"},
		{"case variant reversed", `{"piclone":{"argv":["x","{prompt}"],"OPT_IN":true,"opt_in":false}}`, "opt_in"},
		{"nested case variant", `{"piclone":{"argv":["x","{prompt}"],"usage":{"roots":["/first"],"ROOTS":["/second"]}}}`, "ROOTS"},
		{"case variant", `{"piclone":{"argv":["x","{prompt}"],"stream":["--json"],"STREAM":[]}}`, "STREAM"},
		{"escaped", `{"piclone":{"argv":["x","{prompt}"],"opt_in":true,"opt_\u0069n":false}}`, "opt_in"},
		{"usage", `{"piclone":{"argv":["x","{prompt}"],"usage":{"roots":["/first"],"roots":["/second"]}}}`, "roots"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(resetCustom(t))
			original := Custom{Argv: []string{"original", "{prompt}"}, OptIn: true}
			if err := Register("piclone", original); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "agents.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			err := LoadCustomFile(path)
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "duplicate key "+strconv.Quote(tc.key)) {
				t.Fatalf("want duplicate-key error naming the file and key, got %v", err)
			}
			if got, _ := CustomDef("piclone"); !reflect.DeepEqual(got, original) {
				t.Fatalf("rejected file changed the definition: %+v", got)
			}
		})
	}
}

func TestCustomDefinitionsCaseMatching(t *testing.T) {
	var defs map[string]Custom
	body := `{"X":{"ARGV":["first","{prompt}"],"OPT_IN":true},"x":{"argv":["second","{prompt}"],"usage":{"ROOTS":["/sessions"]}}}`
	if err := unmarshalStrict([]byte(body), &defs); err != nil {
		t.Fatal(err)
	}
	if len(defs) != 2 || !slices.Equal(defs["X"].Argv, []string{"first", "{prompt}"}) || !defs["X"].OptIn {
		t.Fatalf("case-sensitive names or case-insensitive fields changed: %+v", defs)
	}
	if defs["x"].Usage == nil || !slices.Equal(defs["x"].Usage.Roots, []string{"/sessions"}) {
		t.Fatalf("nested case-insensitive field changed: %+v", defs["x"])
	}
}

func TestCustomDefinitionsRejectNFCDuplicateKeys(t *testing.T) {
	var defs map[string]Custom
	// "café" in NFC vs NFD
	body := `{"caf\u00e9":{"argv":["c1","{prompt}"]},"cafe\u0301":{"argv":["c2","{prompt}"]}}`
	if err := unmarshalStrict([]byte(body), &defs); err == nil {
		t.Fatal("expected unmarshalStrict to reject NFC/NFD duplicate keys")
	}
}

func TestCustomAgentFileKeysInSeparateObjects(t *testing.T) {
	t.Cleanup(resetCustom(t))
	path := filepath.Join(t.TempDir(), "agents.json")
	body := `{"first":{"argv":["first","{prompt}"],"usage":{"roots":["/first"]}},"second":{"argv":["second","{prompt}"],"usage":{"roots":["/second"]}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "second"} {
		got, err := BuildCmd(Spec{Tool: name}, "PROMPT", BuildOpts{})
		if err != nil || !slices.Equal(got, []string{name, "PROMPT"}) {
			t.Fatalf("%s: got %v, %v", name, got, err)
		}
	}
}

func TestCustomAgentFileUsageWithoutRoots(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	body := `{"piclone":{"argv":["piclone","-p","{prompt}"],"usage":{}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	err := LoadCustomFile(path)
	if err == nil || !strings.Contains(err.Error(), "usage.roots") {
		t.Fatalf("want usage.roots refusal naming the file, got %v", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error should name %s, got %v", path, err)
	}
}

func TestCustomAgentFileValidationOrder(t *testing.T) {
	t.Cleanup(resetCustom(t))
	path := filepath.Join(t.TempDir(), "agents.json")
	for _, body := range []string{
		`{"beta":{},"alpha":{}}`,
		`{"alpha":{},"beta":{}}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		want := path + `: custom agent "alpha" has no argv`
		for range 100 {
			err := LoadCustomFile(path)
			if err == nil || err.Error() != want {
				t.Fatalf("validation of %s: got %v, want %s", body, err, want)
			}
		}
	}
}

func TestCustomAgentFileNull(t *testing.T) {
	t.Cleanup(resetCustom(t))
	path := filepath.Join(t.TempDir(), "agents.json")
	before := CustomNames()
	for _, body := range []string{"null", " \n null\t"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		err := LoadCustomFile(path)
		if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "must be a JSON object") {
			t.Fatalf("want a configuration object error naming the file, got %v", err)
		}
		if !slices.Equal(CustomNames(), before) {
			t.Fatal("a rejected file changed the agent registry")
		}
	}
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Fatalf("an empty object is valid: %v", err)
	}
}

func TestCustomAgentFileValidationIsAtomic(t *testing.T) {
	t.Cleanup(resetCustom(t))
	path := filepath.Join(t.TempDir(), "agents.json")
	body := `{"valid":{"argv":["valid","{prompt}"]},"invalid":{"argv":[]}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err == nil {
		t.Fatal("invalid definitions should be rejected")
	}
	if _, ok := CustomDef("valid"); ok {
		t.Fatal("a rejected file partially changed the agent registry")
	}
}

func TestCustomAgentFileTrailingData(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	// A second value, and a leftover closer that Decoder.More does not
	// report (FuzzCustomDefinitions/85197b199bd913d6), must both refuse
	// rather than load as an empty definition set.
	for _, body := range []string{
		`{} {"piclone":{"argv":["x","{prompt}"]}}`,
		`{}}`,
		`{}]`,
	} {
		path := filepath.Join(dir, "agents.json")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := LoadCustomFile(path); err == nil {
			t.Fatalf("trailing data %q must be rejected, not half-read", body)
		}
	}
}

// FuzzCustomDefinitions feeds unmarshalStrict the JSON operators put in
// agents.json. A definition that survives decoding is what Register would
// exec, so the contract is: decoding is deterministic, trailing data and
// unknown fields stay errors, a valid definition keeps its {prompt} until
// expansion and never expands to an empty argv, and a name with separators
// never validates.
func FuzzCustomDefinitions(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{}`),
		[]byte(`{"piclone":{"argv":["piclone","-p","{prompt}"],"stream":["--jsonl"],"note":"test"}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"],"model":["--model","{model}"],"effort":["--effort","{effort}"],"opt_in":true}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"],"usage":{"roots":["~/.x"],"suffix":".jsonl","cumulative":true,"header_cwd":true}}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"],"optin":true}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"],"opt_in":true,"opt_in":false}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"],"opt_in":true,"OPT_IN":false}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"],"stream":[],"ſtream":[]}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"],"usage":{"roots":["/first"],"roots":["/second"]}}}`),
		[]byte(`{"x":{"argv":["x","{prompt}"]},"x":{"argv":["y","{prompt}"]}}`),
		[]byte(`{} {"x":{"argv":["x","{prompt}"]}}`),
		[]byte(`{}}`),
		[]byte(`{}]`),
		[]byte(`{"bad name":{"argv":["x","{prompt}"]}}`),
		[]byte(`{"x":{}}`),
		[]byte(`{"x":{"argv":[]}}`),
		[]byte(`{"x":{"argv":["no-placeholder"]}}`),
		[]byte(`[]`),
		[]byte(`null`),
		[]byte(`{not json`),
		[]byte(``),
		[]byte(`{"x":{"argv":["x","{prompt}"],"usage":{}}}`),
		[]byte(`{"packed":{"argv":["packed","-p","{prompt} (model {model})"]}}`),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var defs map[string]Custom
		err := unmarshalStrict(data, &defs)
		var again map[string]Custom
		err2 := unmarshalStrict(data, &again)
		if (err == nil) != (err2 == nil) {
			t.Fatalf("unmarshalStrict is not deterministic about errors on %q: %v vs %v", data, err, err2)
		}
		if err != nil {
			return
		}
		if !reflect.DeepEqual(defs, again) {
			t.Fatalf("unmarshalStrict is not deterministic for %q", data)
		}
		var viaStd map[string]Custom
		if json.Unmarshal(data, &viaStd) != nil {
			t.Fatalf("accepted something encoding/json rejects: %q", data)
		}
		for name, def := range defs {
			if err := def.validate(name); err != nil {
				continue
			}
			if name == "" || strings.ContainsAny(name, " \t,:=@") {
				t.Fatalf("validate accepted a name with separators: %q", name)
			}
			foundPrompt := false
			for _, a := range def.Argv {
				if strings.Contains(a, promptPlaceholder) {
					foundPrompt = true
					break
				}
			}
			if !foundPrompt {
				t.Fatalf("validate accepted %q with no %s in argv %q", name, promptPlaceholder, def.Argv)
			}
			argv := buildCustom(def, Spec{Tool: name, Model: "m", Effort: "high"}, "PROMPT",
				BuildOpts{Stream: true, Continue: true})
			if len(argv) == 0 {
				t.Fatalf("valid definition %q expanded to no argv", name)
			}
			if again := buildCustom(def, Spec{Tool: name, Model: "m", Effort: "high"}, "PROMPT",
				BuildOpts{Stream: true, Continue: true}); !slices.Equal(argv, again) {
				t.Fatalf("buildCustom is not deterministic for %q: %q vs %q", name, argv, again)
			}
			joined := strings.Join(argv, "\x00")
			if strings.Contains(joined, promptPlaceholder) {
				t.Fatalf("prompt placeholder survived expansion of %q: %q", name, argv)
			}
		}
	})
}

// resetCustom restores the definition registry after a test mutates it.
func resetCustom(t *testing.T) func() {
	t.Helper()
	customMu.Lock()
	saved := make(map[string]Custom, len(custom))
	maps.Copy(saved, custom)
	savedLoaded := make(map[string]loadedCustomFile, len(loadedCustomFiles))
	maps.Copy(savedLoaded, loadedCustomFiles)
	savedActive := active
	customMu.Unlock()
	return func() {
		customMu.Lock()
		custom = saved
		loadedCustomFiles = savedLoaded
		active = savedActive
		rebuildCustomFold()
		customMu.Unlock()
	}
}

func TestDshStreamDoesNotPatchCompression(t *testing.T) {
	// toktop reads the default zstd session log, so --stream must not add a
	// compression overlay. A model pin is the only --patch dsh takes.
	plain, err := BuildCmd(Spec{Tool: "dsh"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	streamed, err := BuildCmd(Spec{Tool: "dsh"}, "P", BuildOpts{Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(plain, "--patch") {
		t.Fatalf("no overlay without a model pin: %v", plain)
	}
	if !slices.Equal(plain, streamed) {
		t.Fatalf("--stream changed the argv:\n plain %v\nstream %v", plain, streamed)
	}
}

// isolateDshPatches points UserCacheDir at a fresh tree and empties the
// patched-overlay table, restoring whatever was there when the test ends.
//
// UserCacheDir is $XDG_CACHE_HOME on Linux and $HOME/Library/Caches on
// macOS, so an XDG-only override would skip the overlay tests on Darwin.
// HOME plus XDG_CACHE_HOME covers both: Linux reads the XDG dir, Darwin
// reads $HOME/Library/Caches. Callers use the returned path, not a
// hardcoded suffix.
func isolateDshPatches(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}

	dshPatchMu.Lock()
	saved := maps.Clone(dshPatches)
	clear(dshPatches)
	dshPatchMu.Unlock()
	t.Cleanup(func() {
		dshPatchMu.Lock()
		clear(dshPatches)
		maps.Copy(dshPatches, saved)
		dshPatchMu.Unlock()
	})
	return dir
}

// The isolated cache is where writeDshPatch must land: a temp tree, one
// level under the user cache dir, so a run leaves its overlays out of the
// reviewed repository. The key is memoized, so a second write of the same
// overlay is served from memory.
func TestWriteDshPatchLandsUnderTheIsolatedCache(t *testing.T) {
	cache := isolateDshPatches(t)

	path, err := writeDshPatch("prov-model", "- id: agent-default-model\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cache, "gauntlet", "dsh", "prov-model.yml"); path != want {
		t.Fatalf("writeDshPatch = %q, want %q", path, want)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "- id: agent-default-model\n" {
		t.Fatalf("overlay body = %q", body)
	}

	again, err := writeDshPatch("prov-model", "- id: agent-default-model\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if again != path {
		t.Fatalf("second writeDshPatch = %q, want the memoized %q", again, path)
	}
}

// dsh pins its model through a generated --patch overlay rather than a model
// flag, so a pinned model must produce an overlay file naming both provider
// and model while the prompt stays last. The provider ends at the first slash,
// as the ACP launch reads it: dsh lists the model deepseek/deepseek-chat under
// the provider openrouter, and no provider's name holds a slash.
func TestBuildCmdDshModelPinsAnOverlay(t *testing.T) {
	cache := isolateDshPatches(t)

	modelPatch := func(model string) string {
		t.Helper()
		argv, err := BuildCmd(Spec{Tool: "dsh", Model: model}, "PROMPT", BuildOpts{})
		if err != nil {
			t.Fatalf("%s: %v", model, err)
		}
		if argv[len(argv)-1] != "PROMPT" {
			t.Fatalf("%s: prompt must stay last: %v", model, argv)
		}
		var patch string
		for i, a := range argv {
			if a == "--patch" && i+1 < len(argv) {
				patch = argv[i+1]
			}
		}
		if patch == "" {
			t.Fatalf("%s: no --patch overlay in %v", model, argv)
		}
		return patch
	}

	for _, c := range []struct{ model, key, want string }{
		{"deepseek/chat", "deepseek@chat",
			"- id: agent-default-model\n  config:\n    provider: 'deepseek'\n    model: 'chat'\n"},
		{"openrouter/deepseek/deepseek-chat", "openrouter@deepseek%2Fdeepseek-chat",
			"- id: agent-default-model\n  config:\n    provider: 'openrouter'\n    model: 'deepseek/deepseek-chat'\n"},
	} {
		patch := modelPatch(c.model)
		if want := filepath.Join(cache, "gauntlet", "dsh", c.key+".yml"); patch != want {
			t.Errorf("%s: overlay at %q, want %q", c.model, patch, want)
		}
		body, err := os.ReadFile(patch)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != c.want {
			t.Errorf("%s: overlay does not pin the pair:\n got %q\nwant %q", c.model, body, c.want)
		}
	}
}

// A model with no provider has to ask the launcher which one the headless
// profile uses, so both outcomes have to be reachable without a dsh on PATH.
func TestBareDshModelProbesTheHeadlessProvider(t *testing.T) {
	isolateDshPatches(t)
	const dump = "plugins:\n  - id: agent-default-model\n    provider: 'deepseek'\n"
	calls := 0
	probeDshConfig(t, func([]string) (string, error) {
		calls++
		return parseDshProvider(dump), nil
	})

	for range 2 {
		argv, err := BuildCmd(Spec{Tool: "dsh", Model: "chat"}, "PROMPT", BuildOpts{})
		if err != nil {
			t.Fatalf("a bare dsh:model must resolve: %v", err)
		}
		var patch string
		for i, a := range argv {
			if a == "--patch" && i+1 < len(argv) {
				patch = argv[i+1]
			}
		}
		if patch == "" {
			t.Fatalf("no --patch overlay in %v", argv)
		}
		body, err := os.ReadFile(patch)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "provider: 'deepseek'") {
			t.Errorf("the probed provider is not pinned: %s", body)
		}
	}
	if calls != 1 {
		t.Errorf("the probe ran %d times, want 1 per process", calls)
	}
}

// A failed probe names the launcher and its cause: "use dsh:provider/model" is
// the way out, so the message has to reach the operator through the error.
func TestBareDshModelReportsAFailedProbe(t *testing.T) {
	isolateDshPatches(t)
	probeDshConfig(t, func([]string) (string, error) {
		return "", errors.New("exec: \"dsh\": executable file not found in $PATH")
	})

	_, err := BuildCmd(Spec{Tool: "dsh", Model: "chat"}, "PROMPT", BuildOpts{})
	if err == nil {
		t.Fatal("a failed probe must not produce a command")
	}
	for _, want := range []string{"chat", "use dsh:<provider>/<model>", "not found"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure does not mention %q: %v", want, err)
		}
	}
}

// The bunx fallback fetches and executes an npm package. The spec it fetches
// has to name one version: a bare package name resolves whatever the registry
// serves at the moment of the fetch, so the code a run runs would be a
// property of that moment rather than of this tree.
func TestDshFallbackFetchesOneExactVersion(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	argv, err := BuildCmd(Spec{Tool: "dsh"}, "P", BuildOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(argv) < 2 {
		t.Fatalf("the fallback argv names no package: %v", argv)
	}
	pkgIdx := slices.Index(argv, DshNpmPackage)
	if pkgIdx < 0 {
		t.Fatalf("the fallback argv %v never names the pinned %q", argv, DshNpmPackage)
	}
	if pkgIdx+1 >= len(argv) || argv[pkgIdx+1] != "--profile" {
		t.Errorf("the fallback argv %v does not place %q immediately before --profile", argv, DshNpmPackage)
	}
	for _, flag := range []string{dshBunxFetchFlag, DshNpmContentAgeFlag} {
		if idx := slices.Index(argv, flag); idx < 0 || idx > pkgIdx {
			t.Errorf("the fallback argv %v lacks %q before the package; the fetch must not run install scripts or a fresh publish", argv, flag)
		}
	}
	if slices.Contains(argv, "--trust") {
		t.Errorf("the fallback argv %v trusts install scripts; lifecycle code must not run at fetch time", argv)
	}
	_, version, ok := strings.Cut(DshNpmPackage, "@")
	if !ok || version == "" {
		t.Fatalf("%q names no version", DshNpmPackage)
	}
	for _, floating := range []string{"latest", "*", "^", "~", ">", "<", "=", " "} {
		if strings.Contains(version, floating) {
			t.Errorf("%q is a floating version spec, not an exact one", DshNpmPackage)
		}
	}
}

// A launcher reads its own config, so the memo is keyed by it: a bare
// dsh:model under one --bin must not be pinned to the provider another
// launcher on the same PATH names.
func TestDshProbeIsPerLauncher(t *testing.T) {
	probed := map[string]int{}
	probeDshConfig(t, func(base []string) (string, error) {
		probed[strings.Join(base, " ")]++
		if base[0] == "elsewhere-dsh" {
			return "", errors.New("no agent-default-model provider")
		}
		return "prov-from-" + base[0], nil
	})

	for range 3 {
		p, err := dshDefaultProvider(t.Context(), []string{"dsh"}, nil)
		if err != nil || p != "prov-from-dsh" {
			t.Fatalf("first launcher probed as %q, %v", p, err)
		}
	}
	if probed["dsh"] != 1 {
		t.Errorf("one launcher was probed %d times, want 1", probed["dsh"])
	}

	if _, err := dshDefaultProvider(t.Context(), []string{"elsewhere-dsh"}, nil); err == nil {
		t.Fatal("a second launcher's failure was answered from the first's memo")
	}
	if probed["elsewhere-dsh"] != 1 {
		t.Errorf("the second launcher was probed %d times, want 1", probed["elsewhere-dsh"])
	}

	// The failing launcher must not have displaced the working one.
	p, err := dshDefaultProvider(t.Context(), []string{"dsh"}, nil)
	if err != nil || p != "prov-from-dsh" {
		t.Fatalf("the memo lost the first launcher: %q, %v", p, err)
	}
}

// --bin replaces cmd[0] after the build, so the probe has to run it too:
// reading the provider off a different dsh pins a model against a config the
// review never loads.
func TestDshProbeRunsBinOverride(t *testing.T) {
	isolateDshPatches(t)
	probeDshConfig(t, func(base []string) (string, error) {
		if base[0] != "/opt/dsh/bin/dsh" {
			return "", errors.New("probed " + base[0] + ", want the --bin override")
		}
		return "prov-a", nil
	})

	cmd, err := BuildCmd(Spec{Tool: "dsh", Model: "chat"}, "PROMPT",
		BuildOpts{Binary: "/opt/dsh/bin/dsh"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd[0] != "/opt/dsh/bin/dsh" {
		t.Fatalf("argv starts with %q, want the override", cmd[0])
	}
	if p, err := dshDefaultProvider(t.Context(), []string{"/opt/dsh/bin/dsh"}, nil); err != nil || p != "prov-a" {
		t.Fatalf("the memo does not answer for the override: %q, %v", p, err)
	}
}

func probeDshConfig(t *testing.T, dump func(base []string) (string, error)) {
	t.Helper()
	savedDump := dumpDshConfig.Load()
	stub := dumpDshConfigFunc(func(_ context.Context, base []string) (string, error) { return dump(base) })
	dumpDshConfig.Store(&stub)
	dshProbes.Lock()
	dshProbes.byBase = map[string]dshProviderProbe{}
	dshProbes.Unlock()
	t.Cleanup(func() {
		dumpDshConfig.Store(savedDump)
		dshProbes.Lock()
		dshProbes.byBase = map[string]dshProviderProbe{}
		dshProbes.Unlock()
	})
}

// A probe that failed is evidence about a moment: the bunx fallback's fetch
// failing once must not leave the launcher unresolvable for the rest of the
// run. The error is still kept within the window, so a run does not pay a
// subprocess per launch. The window is measured on the injected clock, so it
// is the run's own timeline and not how long an attempt really took.
func TestDshProbeRetriesAfterAFailure(t *testing.T) {
	probed := 0
	probeDshConfig(t, func(base []string) (string, error) {
		probed++
		if probed == 1 {
			return "", errors.New("no agent-default-model provider")
		}
		return "prov-a", nil
	})

	start := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	now := start
	clock := func() time.Time { return now }

	if _, err := dshDefaultProvider(t.Context(), []string{"dsh"}, clock); err == nil {
		t.Fatal("the first probe failed, so it must report the failure")
	}
	// A clock that does not move is a run that does not move: the failure
	// stays the answer however many launches follow it.
	for range 3 {
		now = start.Add(dshProbeRetry / 2)
		if p, err := dshDefaultProvider(t.Context(), []string{"dsh"}, clock); err == nil || p != "" {
			t.Fatalf("inside %s the failure is still the answer: %q, %v", dshProbeRetry, p, err)
		}
	}
	if probed != 1 {
		t.Fatalf("a kept failure was re-probed %d times inside the window, want 1", probed)
	}

	// Past the window the memo is a statement about a moment, so it is
	// re-probed and the launcher resolves.
	now = start.Add(2 * dshProbeRetry)
	p, err := dshDefaultProvider(t.Context(), []string{"dsh"}, clock)
	if err != nil || p != "prov-a" {
		t.Fatalf("a stale failure was served instead of re-probed: %q, %v", p, err)
	}
	if probed != 2 {
		t.Fatalf("probed %d times, want 2", probed)
	}
}

// A clock stepped backwards leaves the memoized probe in the future, and the
// negative age that follows compares below the retry window forever. The
// failure would then be kept for the life of the process and a bare dsh:model
// would stay unresolvable for the rest of the run.
func TestDshProbeRetriesAfterTheClockStepsBack(t *testing.T) {
	probed := 0
	probeDshConfig(t, func(base []string) (string, error) {
		probed++
		if probed == 1 {
			return "", errors.New("no agent-default-model provider")
		}
		return "prov-a", nil
	})

	start := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	now := start
	clock := func() time.Time { return now }
	if _, err := dshDefaultProvider(t.Context(), []string{"dsh"}, clock); err == nil {
		t.Fatal("the first probe failed, so it must report the failure")
	}

	// An NTP correction or a manual set moves the clock back behind the reading
	// the memo was stamped with. The age is negative, which is not "inside the
	// window" but "the window cannot be measured", so the probe is retaken.
	now = start.Add(-time.Hour)
	p, err := dshDefaultProvider(t.Context(), []string{"dsh"}, clock)
	if err != nil || p != "prov-a" {
		t.Fatalf("a failure kept across a backwards step was served instead of re-probed: %q, %v", p, err)
	}
	if probed != 2 {
		t.Fatalf("probed %d times, want 2", probed)
	}
}

// The probe window and the overlay sweep both read the run's clock, so a
// replay of the same run re-probes and sweeps at the same points no matter
// how long the first pass waited. A nil clock is wall time, so a caller with
// no run clock keeps the old behavior.
func TestDshMemoFollowsTheInjectedClock(t *testing.T) {
	probed := 0
	probeDshConfig(t, func(base []string) (string, error) {
		probed++
		return "", errors.New("no agent-default-model provider")
	})
	start := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	clock := func() time.Time { return start }
	if _, err := dshDefaultProvider(t.Context(), []string{"dsh"}, clock); err == nil {
		t.Fatal("the injected dump failed, so the probe must report it")
	}
	if _, err := dshDefaultProvider(t.Context(), []string{"dsh"}, clock); err == nil {
		t.Fatal("the injected dump still fails, so the probe must report it")
	}
	if probed != 1 {
		t.Fatalf("probed %d times at one instant, want 1", probed)
	}

	// The overlay directory the write sweeps is the run's timeline too: an
	// overlay older than dshPatchAge on the injected clock is gone after the
	// next write, and one inside the age stays.
	cache := isolateDshPatches(t)
	dir := filepath.Join(cache, "gauntlet", "dsh")
	aged := filepath.Join(dir, "gone.yml")
	if _, err := writeDshPatch("gone", "body\n", clock); err != nil {
		t.Fatal(err)
	}
	fresh := start.Add(-dshPatchAge / 2)
	if err := os.Chtimes(aged, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	// A new key, so the memo does not short-circuit the sweep on the one
	// under test.
	if _, err := writeDshPatch("fresh", "body\n", clock); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(aged); err != nil {
		t.Fatalf("an overlay inside dshPatchAge was swept at the injected instant: %v", err)
	}
	if _, err := writeDshPatch("later", "body\n",
		func() time.Time { return start.Add(dshPatchAge) }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(aged); err == nil {
		t.Fatal("an overlay past dshPatchAge survived the injected clock")
	}
}

func TestWriteDshPatchReplacesWholeFile(t *testing.T) {
	cache := isolateDshPatches(t)

	dir := filepath.Join(cache, "gauntlet", "dsh")
	// Callers slug the key first (dshModelPatch), so it is always one path
	// element.
	path, err := writeDshPatch("prov_model", "body-one\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "prov_model.yml") {
		t.Fatalf("patch at %q, want %q", path, filepath.Join(dir, "prov_model.yml"))
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "body-one\n" {
		t.Fatalf("first write wrong: %q, %v", body, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("patch mode %v, want 0600", fi.Mode().Perm())
	}

	// The cache is shared across processes: a rewrite must replace the file
	// whole (rename) rather than truncate it in place, so a concurrent reader
	// never sees a half-written overlay.
	dshPatchMu.Lock()
	delete(dshPatches, "prov_model")
	dshPatchMu.Unlock()
	if _, err := writeDshPatch("prov_model", "body-two\n", nil); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "body-two\n" {
		t.Fatalf("overwrite lost or torn: %q, %v", body, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".prov_model.yml-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

func TestDshPatchKeyDoesNotCollide(t *testing.T) {
	// Flattening "/" and ":" to "_" made these pairs share one overlay, so
	// the second pin launched with the first pair's provider and model. Case
	// is the same bug on a case-insensitive volume (macOS by default): one
	// file, two pins, and whichever ran last wins.
	pairs := [][2]string{
		{"foo_bar", "baz"},
		{"foo", "bar_baz"},
		{"foo/bar", "baz"},
		{"foo", "bar/baz"},
		{"a:b", "c"},
		{"a", "b:c"},
		{"gpt-5", "x"},
		{"GPT-5", "x"},
		{"gpt-5", "X"},
		{"openai", "gpt-5"},
		{"openai", "GPT-5"},
	}
	seen := map[string][2]string{}
	for _, p := range pairs {
		key := dshPatchKey(p[0], p[1])
		if prev, ok := seen[key]; ok {
			t.Errorf("dshPatchKey(%q, %q) = %q, same as (%q, %q)",
				p[0], p[1], key, prev[0], prev[1])
		}
		seen[key] = p
	}

	cache := isolateDshPatches(t)
	path1, err := dshModelPatch("foo_bar", "baz", nil)
	if err != nil {
		t.Fatal(err)
	}
	path2, err := dshModelPatch("foo", "bar_baz", nil)
	if err != nil {
		t.Fatal(err)
	}
	if path1 == path2 {
		t.Fatalf("distinct pairs shared overlay %q", path1)
	}
	body1, err := os.ReadFile(path1)
	if err != nil {
		t.Fatal(err)
	}
	body2, err := os.ReadFile(path2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body1), "provider: 'foo_bar'") || !strings.Contains(string(body1), "model: 'baz'") {
		t.Fatalf("first overlay pinned the wrong pair: %s", body1)
	}
	if !strings.Contains(string(body2), "provider: 'foo'") || !strings.Contains(string(body2), "model: 'bar_baz'") {
		t.Fatalf("second overlay pinned the wrong pair: %s", body2)
	}
	dir := filepath.Join(cache, "gauntlet", "dsh")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("overlay dir has %d files, want 2", len(entries))
	}
}

// macOS volumes are case-insensitive by default, so two overlays whose keys
// differ only in case are one file there. A run pinning gpt-5 must not pick up
// the overlay another spec wrote for GPT-5.
func TestDshPatchKeySeparatesCaseVariants(t *testing.T) {
	isolateDshPatches(t)

	lower, err := dshModelPatch("openai", "gpt-5", nil)
	if err != nil {
		t.Fatal(err)
	}
	upper, err := dshModelPatch("openai", "GPT-5", nil)
	if err != nil {
		t.Fatal(err)
	}
	if lower == upper {
		t.Fatalf("case variants shared overlay %q", lower)
	}
	for path, want := range map[string]string{lower: "model: 'gpt-5'", upper: "model: 'GPT-5'"} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), want) {
			t.Errorf("overlay %s pins the wrong model: %s", path, body)
		}
	}
}

func TestDshModelPatchRejectsInvalidIdentifiers(t *testing.T) {
	isolateDshPatches(t)

	for _, tc := range []struct {
		prov, model string
	}{
		{"prov'evil", "model"},
		{"prov", "model'evil"},
		{"prov\nevil: true", "model"},
		{"prov", "model\nevil: true"},
		{"", "model"},
		{"prov", ""},
		{"prov space", "model"},
		{"prov", "model space"},
	} {
		if _, err := dshModelPatch(tc.prov, tc.model, nil); err == nil {
			t.Errorf("dshModelPatch(%q, %q) succeeded, want rejection", tc.prov, tc.model)
		}
	}
}

func TestWriteDshPatchRewritesAMissingFile(t *testing.T) {
	isolateDshPatches(t)

	path, err := writeDshPatch("gone", "body-one\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// The in-process table still names the path; a cache cleaner (or the
	// user) deleting the file must not keep handing dsh a missing overlay.
	got, err := writeDshPatch("gone", "body-two\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != path {
		t.Fatalf("rewrote at %q, want %q", got, path)
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "body-two\n" {
		t.Fatalf("missing file was not rewritten: %q, %v", body, err)
	}
}

// The overlay directory is shared by every version of the program and the key
// names only the provider and the model, so a file already under a key is not
// this build's file. An overlay another version left behind has to be
// rewritten, not handed to dsh.
func TestWriteDshPatchRewritesAForeignBody(t *testing.T) {
	isolateDshPatches(t)

	path, err := writeDshPatch("prov@model", "body-this-build\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	// What a build that formatted the overlay differently left in the shared
	// directory, written after this process started and outside its memo.
	// Same length on purpose: a length check is not the question either.
	if err := os.WriteFile(path, []byte("body-other-vers\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeDshPatch("prov@model", "body-this-build\n", nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "body-this-build\n" {
		t.Fatalf("a foreign overlay was served instead of rewritten: %q, %v", got, err)
	}
}

// The same body must not be rewritten: the sweep and the rename cost a
// directory walk and a file creation, and a cache that never hits is not one.
func TestWriteDshPatchKeepsAnIdenticalBody(t *testing.T) {
	isolateDshPatches(t)

	path, err := writeDshPatch("prov@model", "body\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	dshPatchMu.Lock()
	delete(dshPatches, "prov@model")
	dshPatchMu.Unlock()
	if _, err := writeDshPatch("prov@model", "body\n", nil); err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// A rewrite renames a new file over the old, so the inode is what tells
	// the two apart; a timestamp is too coarse to promise it.
	if !os.SameFile(first, second) {
		t.Fatal("an overlay that already held this build's body was rewritten")
	}
}

func TestWriteDshPatchCleansStaleTemps(t *testing.T) {
	cache := isolateDshPatches(t)
	dir := filepath.Join(cache, "gauntlet", "dsh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, ".stale-key.yml-12345")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	if _, err := writeDshPatch("stale-key", "body\n", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale dsh temp file %s still exists", stale)
	}
}

// The probe memo's key is the whole launcher argv, and a reviewed
// repository's agent definition names that argv, so a run that kept
// resolving a fresh launcher would otherwise grow the table for the life of
// the process. It is dropped whole past the cap rather than trimmed: an
// entry costs one probe to rebuild, and no entry is worth a policy.
func TestDshProbeMapIsBounded(t *testing.T) {
	probed := 0
	probeDshConfig(t, func(base []string) (string, error) {
		probed++
		return "prov", nil
	})
	// Past the cap by two: the drop happens on the probe that would cross
	// it, and one more probe has to fit inside the cap too.
	for i := range dshProbeMapMax + 2 {
		base := []string{"dsh-" + strconv.Itoa(i)}
		if _, err := dshDefaultProvider(t.Context(), base, nil); err != nil {
			t.Fatal(err)
		}
		dshProbes.Lock()
		n := len(dshProbes.byBase)
		dshProbes.Unlock()
		if n > dshProbeMapMax {
			t.Fatalf("the table holds %d entries after %d probes, over the cap of %d",
				n, i+1, dshProbeMapMax)
		}
	}
	if probed != dshProbeMapMax+2 {
		t.Fatalf("probed %d times, want one probe per launcher", probed)
	}
	// What the drop threw away is rebuilt on the next ask, not lost.
	if p, err := dshDefaultProvider(t.Context(), []string{"dsh-0"}, nil); err != nil || p != "prov" {
		t.Fatalf("a dropped launcher was not re-probed: %q, %v", p, err)
	}
	if probed != dshProbeMapMax+3 {
		t.Fatalf("the dropped launcher was not re-probed: probed %d times, want %d",
			probed, dshProbeMapMax+3)
	}
}

// The overlay directory is shared by every run and nothing ever removed a
// file from it, so a run that kept trying models grew it for good. An overlay
// past the age goes, and a fresh one stays.
func TestWriteDshPatchSweepsOldOverlays(t *testing.T) {
	cache := isolateDshPatches(t)
	dir := filepath.Join(cache, "gauntlet", "dsh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	aged := time.Now().Add(-2 * dshPatchAge)
	old := filepath.Join(dir, "abandoned@model.yml")
	if err := os.WriteFile(old, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, aged, aged); err != nil {
		t.Fatal(err)
	}

	path, err := writeDshPatch("current@model", "body\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("overlay older than %s still exists: %s", dshPatchAge, old)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the overlay just written was swept: %v", err)
	}
}

// The memo is a stat saved, so it is dropped whole past the cap rather than
// trimmed: no entry is worth a policy.
func TestDshPatchMapIsBounded(t *testing.T) {
	isolateDshPatches(t)
	// Past the cap by two: the drop happens on the write that would cross
	// it, and one more write has to fit inside the cap too.
	for i := range dshPatchMapMax + 2 {
		key := "prov" + strconv.Itoa(i) + "@model"
		if _, err := writeDshPatch(key, "body\n", nil); err != nil {
			t.Fatal(err)
		}
		dshPatchMu.Lock()
		n := len(dshPatches)
		dshPatchMu.Unlock()
		if n > dshPatchMapMax {
			t.Fatalf("the table holds %d entries after %d writes, over the cap of %d",
				n, i+1, dshPatchMapMax)
		}
	}
}

func TestToolBins(t *testing.T) {
	got := ToolBins([]string{"rg", "ast-grep|sg", "ast-grep|sg", "shellcheck"})
	want := []string{"rg", "ast-grep", "sg", "shellcheck"}
	if !slices.Equal(got, want) {
		t.Fatalf("ToolBins = %v, want %v", got, want)
	}
	if got := ToolBins(nil); got != nil {
		t.Fatalf("no entries should give no bins, got %v", got)
	}
}

func TestSplitTools(t *testing.T) {
	// The alternative pair counts as present through its second name ("sg"), and is
	// reported by the first, which is what the rules call it.
	foundSecond := map[string]string{"sg": "/usr/bin/sg"}
	have, missing := SplitTools([]string{"rg", "ast-grep|sg"}, foundSecond)
	if !slices.Equal(have, []string{"ast-grep"}) {
		t.Fatalf("have = %v, want [ast-grep]", have)
	}
	if !slices.Equal(missing, []string{"rg"}) {
		t.Fatalf("missing = %v, want [rg]", missing)
	}

	foundFirst := map[string]string{"ast-grep": "/usr/bin/ast-grep"}
	have, missing = SplitTools([]string{"rg", "ast-grep|sg"}, foundFirst)
	if !slices.Equal(have, []string{"ast-grep"}) {
		t.Fatalf("have = %v, want [ast-grep]", have)
	}
	if !slices.Equal(missing, []string{"rg"}) {
		t.Fatalf("missing = %v, want [rg]", missing)
	}
	// An entry present in the map with an empty path counts as absent.
	have, missing = SplitTools([]string{"rg", "patchwork"},
		map[string]string{"rg": "", "patchwork": "/usr/bin/patchwork"})
	if len(have) != 1 || have[0] != "patchwork" || len(missing) != 1 || missing[0] != "rg" {
		t.Fatalf("empty-path resolution must count as missing: have=%v missing=%v", have, missing)
	}
	have, missing = SplitTools(nil, foundSecond)
	if have != nil || missing != nil {
		t.Fatalf("no entries should split to nothing, got %v and %v", have, missing)
	}
}

func TestToolsForOrderAndAlts(t *testing.T) {
	// The core tools come first (git excluded: it is the runner's own tool),
	// then the review's own helpers in catalog order.
	got := ToolsFor("config-review")
	want := []string{"rg", "ast-grep|sg", "patchwork", "semcode",
		"check-jsonschema", "yamllint", "taplo", "dotenv-linter",
		"editorconfig-checker|ec", "shfmt"}
	if !slices.Equal(got, want) {
		t.Fatalf("ToolsFor(config-review) = %v, want %v", got, want)
	}
	if got := ToolsFor("agentrules-review"); slices.Contains(got, "git") {
		t.Fatalf("git must not be offered to agents: %v", got)
	}
}

// ToolsFor concatenates the core tools and a review's own, so the catalog
// must not repeat an entry within a list or reuse a core name. A repeat would
// print the same binary twice in one prompt's "If available, use:" line.
func TestToolsForNeverRepeatsATool(t *testing.T) {
	for _, review := range slices.Sorted(maps.Keys(ReviewTools)) {
		got := ToolsFor(review)
		if dup := firstDuplicate(got); dup != "" {
			t.Errorf("ToolsFor(%q) offers %q twice: %v", review, dup, got)
		}
	}
}

func firstDuplicate(entries []string) string {
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if seen[e] {
			return e
		}
		seen[e] = true
	}
	return ""
}

func TestCustomAgentRelativeExecutableRefused(t *testing.T) {
	t.Cleanup(resetCustom(t))
	// A path-form relative executable resolves against the reviewed tree at
	// exec; registration must refuse it the way ParseBin refuses ./x.
	for _, argv0 := range []string{"./agent", "bin/agent", "../agent"} {
		if err := Register("relbot", Custom{Argv: []string{argv0, "-p", "{prompt}"}}); err == nil {
			t.Fatalf("Register with argv0 %q: want refusal", argv0)
		}
	}
	// A $VAR expanding to a relative path is judged at launch instead.
	t.Setenv("GAUNTLET_RELROOT", "relative-bin")
	def := Custom{Argv: []string{"$GAUNTLET_RELROOT/agent", "-p", "{prompt}"}}
	if err := Register("relbot", def); err != nil {
		t.Fatalf("Register with $VAR argv0: %v", err)
	}
	if _, err := BuildCmd(Spec{Tool: "relbot"}, "P", BuildOpts{}); err == nil {
		t.Fatal("BuildCmd with $VAR expanding relative: want refusal")
	}
}

func TestCustomAgentBinaryResolutionAndInstalled(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	binPath := filepath.Join(dir, "mybin")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := Register("mybot", Custom{
		Argv: []string{"mybin", "-p", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}

	if got := Binary("mybot"); got != "mybin" {
		t.Fatalf("Binary(mybot) = %q, want mybin", got)
	}

	installed := Installed()
	found := false
	for _, sp := range installed {
		if sp.Tool == "mybot" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Installed() did not detect mybot (installed list: %v)", installed)
	}
}

func TestMayCarryUsage(t *testing.T) {
	for _, in := range []string{
		"prompt token count: 50",
		"Total Tokens: 120",
		"output_tokens: 30",
		"THINKING_TOKENS: 10",
		"token",
		"OKEN",
		"ToKeN used: 12",
		"tOkEn count: 3",
	} {
		if !MayCarryUsage(in) {
			t.Errorf("MayCarryUsage(%q) = false, want true", in)
		}
	}
	for _, in := range []string{
		"",
		"running review",
		"checking callers",
		"completed review step",
		"fixed leak in pool.go",
	} {
		if MayCarryUsage(in) {
			t.Errorf("MayCarryUsage(%q) = true, want false", in)
		}
	}
}

var okenRe = regexp.MustCompile(`(?i)oken`)

// MayCarryUsage is a scan standing in for the usage patterns' own case fold:
// it must pass every spelling they equate, the Kelvin sign in the K orbit
// included, and refuse the rest.
func TestMayCarryUsageMatchesFold(t *testing.T) {
	for _, in := range []string{
		"", "x", "oken", "OKEN", "ToKeN used: 12", "tOkEn count: 3",
		"running review", "checking providers", "completed review step",
		"fixed leak in pool.go", "prompt token count: 50",
		"Total Tokens: 120", "output_tokens: 30", "THINKING_TOKENS: 10",
		"token", "TO\u212aEN", "t\u212aen used", "\u212aoken",
		"o\u0308ken", "\u00f6ken", "tok", "oke", "okenx", "xoken",
		"TOKE", "okEN",
	} {
		if got, want := MayCarryUsage(in), okenRe.MatchString(in); got != want {
			t.Errorf("MayCarryUsage(%q) = %v, want %v", in, got, want)
		}
	}
}

// ParseUsage's oken gate must answer exactly MayCarryUsage on bytes,
// Kelvin and decomposed spellings included, and a tail with no folded
// oken must parse to all -1 (no pattern matches without it).
func TestParseUsageGateMatchesMayCarryUsage(t *testing.T) {
	for _, in := range []string{
		"", "x", "oken", "OKEN", "ToKeN used: 12", "tOkEn count: 3",
		"running review", "checking providers", "completed review step",
		"fixed leak in pool.go", "prompt token count: 50",
		"Total Tokens: 120", "output_tokens: 30", "THINKING_TOKENS: 10",
		"token", "TO\u212aEN", "t\u212aen used", "\u212aoken",
		"o\u0308ken", "\u00f6ken", "tok", "oke", "okenx", "xoken",
		"TOKE", "okEN", "tokens used: 12345", "no usage here",
	} {
		if got, want := mayCarryUsage([]byte(in)), MayCarryUsage(in); got != want {
			t.Errorf("mayCarryUsage([]byte(%q)) = %v, MayCarryUsage = %v", in, got, want)
		}
		if !MayCarryUsage(in) {
			if u := ParseUsage([]byte(in)); u.Output != -1 || u.Thinking != -1 || u.Total != -1 {
				t.Errorf("ParseUsage(%q) = %+v, want all -1 without oken", in, u)
			}
		}
	}
}

func TestAllProbeNames(t *testing.T) {
	names := AllProbeNames()
	if len(names) == 0 {
		t.Fatal("AllProbeNames returned empty slice")
	}
	// The order is fuzzy.Sort's collation, not byte order: the two disagree
	// on punctuation ("gltf_validator" collates before "gltf-transform").
	if !slices.IsSortedFunc(names, fuzzy.Comparator()) {
		t.Fatalf("AllProbeNames must be sorted: %v", names)
	}
	for _, want := range []string{"bunx", "git", "rg", "claude", "codex"} {
		if !slices.Contains(names, want) {
			t.Errorf("AllProbeNames missing %q: %v", want, names)
		}
	}
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] {
			t.Errorf("AllProbeNames contains duplicate %q", names[i])
		}
	}
}

func TestAllNamesAndUnregister(t *testing.T) {
	t.Cleanup(resetCustom(t))
	names := AllNames()
	if len(names) == 0 {
		t.Fatal("AllNames returned empty slice")
	}
	if !slices.IsSorted(names) {
		t.Fatalf("AllNames must be sorted: %v", names)
	}
	for _, v := range Valid {
		if !slices.Contains(names, v) {
			t.Errorf("AllNames missing built-in %q", v)
		}
	}

	if err := Register("zzz-agent", Custom{Argv: []string{"zzz", "{prompt}"}}); err != nil {
		t.Fatal(err)
	}
	if err := Register("aaa-agent", Custom{Argv: []string{"aaa", "{prompt}"}}); err != nil {
		t.Fatal(err)
	}

	withCustom := AllNames()
	if !slices.IsSorted(withCustom) {
		t.Fatalf("AllNames with custom agents must be sorted: %v", withCustom)
	}
	if !slices.Contains(withCustom, "zzz-agent") || !slices.Contains(withCustom, "aaa-agent") {
		t.Fatalf("AllNames missing registered custom agents: %v", withCustom)
	}

	Unregister("aaa-agent")
	afterUnregister := AllNames()
	if slices.Contains(afterUnregister, "aaa-agent") {
		t.Fatal("Unregister did not remove aaa-agent from AllNames")
	}
	if _, ok := CustomDef("aaa-agent"); ok {
		t.Fatal("CustomDef still found aaa-agent after Unregister")
	}
	if !slices.Contains(afterUnregister, "zzz-agent") {
		t.Fatal("Unregister removed unrelated zzz-agent")
	}
}

func TestOptionalCopilotDefinitionAllowsUserOverride(t *testing.T) {
	t.Cleanup(resetCustom(t))
	def, ok := CustomDef("copilot")
	if !ok || !def.OptIn || !slices.Contains(CustomNames(), "copilot") {
		t.Fatalf("optional definition = %+v, %v", def, ok)
	}
	argv, err := BuildCmd(Spec{Tool: "copilot", Model: "pinned", Effort: "high"}, "review", BuildOpts{Continue: true})
	if err != nil || !slices.Contains(argv, "--allow-all") || !slices.Contains(argv, "--continue") || !slices.Contains(argv, "--reasoning-effort") || !slices.Contains(argv, "pinned") {
		t.Fatalf("copilot argv = %q, %v", argv, err)
	}
	path := filepath.Join(t.TempDir(), "agents.json")
	if err := os.WriteFile(path, []byte(`{"copilot":{"argv":["my-copilot","{prompt}"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Fatalf("user definition rejected: %v", err)
	}
	def, _ = CustomDef("copilot")
	if len(def.Argv) == 0 || def.Argv[0] != "my-copilot" {
		t.Fatalf("user definition not selected: %+v", def)
	}
	Unregister("copilot")
	def, ok = CustomDef("copilot")
	if !ok || def.Argv[0] != "copilot" {
		t.Fatalf("default not restored: %+v, %v", def, ok)
	}
}

// TestAllNamesCollation pins the order of the agent list an unknown-tool
// error prints. A name is a user's own: it comes from --agent-cmd or from
// ~/.gauntlet/agents.json, so it is as likely to be "Ähre" or "日本語" as
// "claude". Byte order put either after every ASCII name, which reads as the
// list ending there rather than as one name among many.
func TestAllNamesCollation(t *testing.T) {
	t.Cleanup(resetCustom(t))
	for _, n := range []string{"Ähre", "日本語", "Zebra"} {
		if err := Register(n, Custom{Argv: []string{"x", "{prompt}"}}); err != nil {
			t.Fatalf("Register(%q): %v", n, err)
		}
	}
	names := AllNames()
	pos := func(n string) int {
		i := slices.Index(names, n)
		if i < 0 {
			t.Fatalf("AllNames missing %q: %v", n, names)
		}
		return i
	}
	// Ähre files under A, between "agy" and "clanker". Byte order put it
	// after every built-in, at the very end of the list.
	if !(pos("agy") < pos("Ähre") && pos("Ähre") < pos("clanker")) {
		t.Errorf("AllNames = %v, want Ähre between agy and clanker", names)
	}
	// Root collation orders Latin before CJK, so 日本語 lands at the end.
	// It is there, and it is last only because of the script, not because
	// the sort is byte-wise: a second CJK name has to follow it.
	if pos("日本語") != len(names)-1 {
		t.Errorf("AllNames = %v, want 日本語 last under root collation", names)
	}
}

func TestResolveMany(t *testing.T) {
	if got := ResolveMany(nil); len(got) != 0 {
		t.Fatalf("ResolveMany(nil) = %v, want empty map", got)
	}
	if got := ResolveMany([]string{}); len(got) != 0 {
		t.Fatalf("ResolveMany([]) = %v, want empty map", got)
	}

	dir := t.TempDir()
	bin1 := filepath.Join(dir, "mock-agent-1")
	bin2 := filepath.Join(dir, "mock-agent-2")
	if err := os.WriteFile(bin1, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin2, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	names := []string{"mock-agent-1", "mock-agent-2", "definitely-not-installed-binary"}
	for i := range 40 {
		names = append(names, "nonexistent-"+strconv.Itoa(i))
	}

	resolved := ResolveMany(names)
	if p, ok := resolved["mock-agent-1"]; !ok || p != bin1 {
		t.Errorf("ResolveMany missing mock-agent-1: got %q, want %q", p, bin1)
	}
	if p, ok := resolved["mock-agent-2"]; !ok || p != bin2 {
		t.Errorf("ResolveMany missing mock-agent-2: got %q, want %q", p, bin2)
	}
	if _, ok := resolved["definitely-not-installed-binary"]; ok {
		t.Error("ResolveMany resolved nonexistent binary")
	}
}

// A definition whose executable names an unexported variable has to name the
// variable where detection reports the agent: the launch path refuses it, so
// an installed-mark column would send the operator after the wrong thing.
func TestBinaryErrorNamesTheUnsetVariable(t *testing.T) {
	t.Cleanup(resetCustom(t))
	_, def, err := ParseAgentCmd("envagent=$AGENT_ROOT/bin/agent -p {prompt}")
	if err != nil {
		t.Fatal(err)
	}
	if err := Register("envagent", def); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_ROOT", "/opt/agents")
	if err := BinaryError("envagent"); err != nil {
		t.Fatalf("with the variable set: %v", err)
	}
	t.Setenv("AGENT_ROOT", "")
	if err := os.Unsetenv("AGENT_ROOT"); err != nil {
		t.Fatal(err)
	}
	err = BinaryError("envagent")
	if err == nil {
		t.Fatal("an executable naming an unset variable reported no error")
	}
	if !strings.Contains(err.Error(), "AGENT_ROOT") {
		t.Errorf("error %q does not name the variable to export", err)
	}
	if err := BinaryError(Valid[0]); err != nil {
		t.Errorf("a built-in agent reported %v, want no error", err)
	}
}

// agents.json is the one operator-supplied file whose contents are exec'd as
// argv, and CustomFilePath resolves it under GAUNTLET_HOME, which may point
// inside the reviewed tree. A symlink planted there must be refused rather
// than followed, so a repository cannot have its target's argv registered.
func TestCustomFileRefusesASymlink(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside.json")
	body := `{"piclone":{"argv":["piclone","-p","{prompt}"]}}`
	if err := os.WriteFile(outside, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "agents.json")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	err := LoadCustomFile(link)
	if err == nil {
		t.Fatal("a symlinked definitions file was accepted")
	}
	if !strings.Contains(err.Error(), link) {
		t.Errorf("error %q does not name the file it refused", err)
	}
	if _, ok := CustomDef("piclone"); ok {
		t.Error("argv from outside the state root was registered through a symlink")
	}
}

// The definitions file is bounded like every other operator-supplied file the
// tree reads: os.ReadFile sized this process's heap from whatever the path
// held, and the loader runs before the run does any work.
func TestCustomFileIsBounded(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	path := filepath.Join(dir, "big.json")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), maxCustomFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	err := LoadCustomFile(path)
	if err == nil {
		t.Fatalf("a definitions file of %d bytes was accepted", maxCustomFileBytes+1)
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("error %q does not name the bound it refused", err)
	}
	// A file exactly at the bound is still read, so the cap is a bound and not
	// an off-by-one that refuses a file the limit says it accepts: the padding
	// rides in a note, which the schema allows to be any string.
	note := `{"piclone":{"argv":["piclone","-p","{prompt}"],"note":"` +
		strings.Repeat("x", maxCustomFileBytes-len(`{"piclone":{"argv":["piclone","-p","{prompt}"],"note":""}}`)) + `"}}`
	if len(note) != maxCustomFileBytes {
		t.Fatalf("fixture is %d bytes, want exactly %d", len(note), maxCustomFileBytes)
	}
	if err := os.WriteFile(path, []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadCustomFile(path); err != nil {
		t.Errorf("a file exactly at the bound was not read: %v", err)
	}
	if _, ok := CustomDef("piclone"); !ok {
		t.Error("the file at the bound did not load its definition")
	}
}

// A FIFO at the definitions path would block a plain open forever, waiting for
// a writer that never comes. It is refused rather than waited on.
func TestCustomFileRefusesAFIFO(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "agents.json"), 0o600); err != nil {
		t.Skipf("no FIFO on this machine: %v", err)
	}
	if err := LoadCustomFile(filepath.Join(dir, "agents.json")); err == nil {
		t.Error("a FIFO at the definitions path was opened")
	}
}

// A transcript root is an operator-supplied path like any other, and the reader
// it is handed does not expand $VAR: the reader expands a leading ~ and its own
// {dir}, nothing else. A root written "$AGENT_HOME/sessions" therefore reached
// the walk verbatim, named a directory that does not exist, and the agent's
// live token counts stayed at zero with nothing anywhere reporting why. Every
// other path this program takes from an operator expands $VAR through
// ExpandPath, and this is the same rule for the one that did not.
func TestUsageRootsExpandEnvironmentVariables(t *testing.T) {
	t.Setenv("GAUNTLET_TEST_ROOT", "/var/agent")
	home, herr := os.UserHomeDir()
	if herr != nil {
		t.Skipf("no home directory on this machine: %v", herr)
	}
	u := UsageSpec{Roots: []string{
		"$GAUNTLET_TEST_ROOT/sessions",
		"~/.plain/sessions",
		"/absolute/sessions",
		"{dir}/.agent/sessions",
		"$GAUNTLET_TEST_ROOT/{dir}/sessions",
	}}
	got, err := u.ResolvedRoots()
	if err != nil {
		t.Fatalf("ResolvedRoots: %v", err)
	}
	want := []string{
		"/var/agent/sessions",
		home + "/.plain/sessions",
		"/absolute/sessions",
		"{dir}/.agent/sessions", // the reader substitutes {dir} per poll
		"/var/agent/{dir}/sessions",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ResolvedRoots()\n got %q\nwant %q", got, want)
	}
}

// An unset or empty $VAR in a root is refused at load time, the same answer
// ExpandPath gives every other path: dropping the variable silently turns
// "$AGENT_HOME/sessions" into "/sessions", a directory that exists on many
// machines and belongs to nobody. The validator runs before any definition is
// registered, so a definitions file carrying one fails to start rather than
// loading an agent that never reports a token count.
func TestUsageRootWithUnsetVariableIsRefused(t *testing.T) {
	t.Setenv("GAUNTLET_TEST_ROOT", "")
	def := Custom{
		Argv:  []string{"myagent", "-p", "{prompt}"},
		Usage: &UsageSpec{Roots: []string{"$GAUNTLET_TEST_ROOT/sessions"}},
	}
	t.Cleanup(resetCustom(t))
	err := Register("envroot", def)
	if err == nil {
		t.Fatal("a root with an empty $VAR was accepted")
	}
	if !strings.Contains(err.Error(), "GAUNTLET_TEST_ROOT") {
		t.Errorf("error %q does not name the variable it refused", err)
	}
}

// A custom name is printed into prompts and journal rows, so an angle
// bracket in it could close a prompt fence. Refused at validation, the way
// the spec separators already are.
func TestCustomNameRefusesAngleBrackets(t *testing.T) {
	def, ok := CustomDef("pi")
	if !ok {
		t.Fatal("pi should ship as a definition")
	}
	for _, name := range []string{"a</catalog>", "a>b", "a[b", "a]b"} {
		if err := def.validate(name); err == nil {
			t.Errorf("validate(%q) = nil, want angle brackets refused", name)
		}
	}
}

// AllReviews must be a pure function of the catalog: doctor tables it and a
// seeded replay compares it byte-for-byte, while ReviewTools is a map whose
// range order changes every run. Dropping the sort sends each process a
// different listing; dropping an entry silently omits a review from doctor
// while --list still shows it.
func TestAllReviewsIsSortedCompleteAndStable(t *testing.T) {
	got := AllReviews()
	if len(got) != len(ReviewTools)+len(ReviewsWithoutTools) {
		t.Fatalf("AllReviews() has %d entries, want %d tool reviews + %d without tools",
			len(got), len(ReviewTools), len(ReviewsWithoutTools))
	}
	if !slices.IsSorted(got) {
		t.Fatalf("AllReviews() is not sorted: %v", got)
	}
	seen := map[string]bool{}
	for _, r := range got {
		if seen[r] {
			t.Fatalf("AllReviews() repeats %q", r)
		}
		seen[r] = true
	}
	for r := range ReviewTools {
		if !seen[r] {
			t.Errorf("AllReviews() omits tool review %q", r)
		}
	}
	for _, r := range ReviewsWithoutTools {
		if !seen[r] {
			t.Errorf("AllReviews() omits %q", r)
		}
	}
	for i := range 5 {
		if again := AllReviews(); !slices.Equal(again, got) {
			t.Fatalf("AllReviews() call %d differs from the first: %v vs %v", i, again, got)
		}
	}
	// Mutating the result must not poison the catalog for a later caller.
	got[0] = "evil-review"
	if AllReviews()[0] == "evil-review" {
		t.Fatal("mutating an AllReviews result rewrote the catalog")
	}
}

// Every name Valid advertises must build: ParseSpecs accepts it, isBuiltinTool
// claims it, and only buildBuiltin can still refuse it at launch with
// "unknown tool", after the run has started. Pin the two lists together so
// adding a tool to Valid without a buildBuiltin case fails here, not mid-run.
func TestEveryValidToolBuilds(t *testing.T) {
	// opencode probes its own --help for the variant syntax, so it needs a
	// binary that answers; the rest build without probing PATH.
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho --variant\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tool := range Valid {
		if !isBuiltinTool(tool) {
			t.Errorf("Valid lists %q isBuiltinTool does not claim", tool)
		}
		opts := BuildOpts{}
		if tool == "opencode" {
			opts.Binary = bin
		}
		if _, err := BuildCmd(Spec{Tool: tool}, "PROMPT", opts); err != nil {
			t.Errorf("Valid lists %q but BuildCmd refuses it: %v", tool, err)
		}
	}
}

// sortedValid feeds the ParseSpecs error for a keyword that matched no
// installed tool: the operator reads the supported list to pick a working
// name, so it must be every valid name, sorted, and a copy (validating must
// not sort the registry's own slice in place for the next reader).
func TestSortedValidIsSortedCopyOfValid(t *testing.T) {
	orig := slices.Clone(Valid)
	t.Cleanup(func() { Valid = orig })
	got := sortedValid()
	if !slices.Equal(got, orig) && !slices.IsSorted(got) {
		t.Fatalf("sortedValid() = %v, want %v sorted", got, orig)
	}
	if !slices.IsSorted(got) {
		t.Fatalf("sortedValid() is not sorted: %v", got)
	}
	set := map[string]bool{}
	for _, n := range got {
		set[n] = true
	}
	for _, n := range orig {
		if !set[n] {
			t.Errorf("sortedValid() omits %q", n)
		}
	}
	if len(got) != len(orig) {
		t.Fatalf("sortedValid() has %d names, want %d", len(got), len(orig))
	}
	// A copy: scribbling on the result leaves Valid untouched.
	if len(got) > 0 {
		got[0] = "zzz-not-real"
		for _, n := range Valid {
			if n == "zzz-not-real" {
				t.Fatal("mutating sortedValid result rewrote Valid")
			}
		}
	}
}

// DshDefaultProvider is the exported spelling the runner's ACP path calls;
// the probe, memo and retry logic behind it is covered via
// dshDefaultProvider, but this wrapper must forward the binary as the whole
// launcher argv. Forwarding a fixed or empty binary would probe the wrong
// launcher and pin its provider on every launch.
func TestDshDefaultProviderForwardsBinary(t *testing.T) {
	var probed [][]string
	probeDshConfig(t, func(base []string) (string, error) {
		probed = append(probed, append([]string(nil), base...))
		return "prov-wrap", nil
	})
	bin := "dsh-wrap-probe-bin"
	p, err := DshDefaultProvider(t.Context(), bin, nil)
	if err != nil || p != "prov-wrap" {
		t.Fatalf("DshDefaultProvider(%q) = %q, %v; want prov-wrap", bin, p, err)
	}
	if len(probed) != 1 || len(probed[0]) != 1 || probed[0][0] != bin {
		t.Fatalf("probe ran with argvs %v, want exactly [%q]", probed, bin)
	}
}

// CustomFilePath refuses the working-directory fallback: a definitions file
// there could be planted by the reviewed tree to define its own agents.
// With a usable GAUNTLET_HOME it names agents.json under that root; without
// a usable home it must answer "" rather than "./.gauntlet/agents.json".
func TestCustomFilePathRefusesWorkingDirFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	t.Setenv("HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	if got, want := CustomFilePath(), filepath.Join(home, "agents.json"); got != want {
		t.Fatalf("CustomFilePath with GAUNTLET_HOME = %q, want %q", got, want)
	}
	// No usable root: empty HOME, no GAUNTLET_HOME, relative XDG ignored.
	// gauntlethome.Dir degrades to a local .gauntlet with ok=false in this
	// case, and CustomFilePath must surface that as "".
	t.Setenv("GAUNTLET_HOME", "")
	t.Setenv("XDG_STATE_HOME", "relative/state")
	t.Chdir(t.TempDir())
	// os.UserHomeDir may still answer from a passwd entry despite an
	// empty HOME on some platforms, so an absolute answer under a real
	// home is legitimate; a relative .gauntlet path is the planted-tree
	// fallback this test exists to forbid, and an empty answer is the
	// documented refusal. Anything else (an absolute path built from the
	// working directory, which is what a fallback degraded to an absolute
	// cwd would produce) is also a failure: it would read agents.json the
	// reviewed tree planted.
	workDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := CustomFilePath(); got != "" {
		if strings.HasSuffix(got, filepath.Join(".gauntlet", "agents.json")) && !filepath.IsAbs(got) {
			t.Fatalf("CustomFilePath fell back to a working-directory path: %q", got)
		}
		if filepath.IsAbs(got) && strings.HasPrefix(got, workDir+string(os.PathSeparator)) {
			t.Fatalf("CustomFilePath answered inside the working directory %q: %q", workDir, got)
		}
		t.Logf("CustomFilePath without HOME answered %q (passwd home consulted); relative-fallback bug absent", got)
	}
}
