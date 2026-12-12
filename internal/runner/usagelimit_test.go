// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestProbeUsageKillsRemainingGroupMembers(t *testing.T) {
	for _, ending := range []string{"echo 42", "kill -TERM $$"} {
		t.Run(ending, func(t *testing.T) {
			dir := t.TempDir()
			pidPath := filepath.Join(dir, "pid")
			releasePath := filepath.Join(dir, "release")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			probeDone := make(chan error, 1)
			go func() {
				_, err := probeUsage(ctx, []string{"/bin/sh", "-c",
					`echo $$ > "$1"; while [ ! -e "$2" ]; do sleep 0.01; done; ` + ending,
					"probe", pidPath, releasePath})
				probeDone <- err
				close(probeDone)
			}()
			defer func() {
				cancel()
				for range probeDone {
				}
			}()
			var pid int
			for pid == 0 {
				data, _ := os.ReadFile(pidPath)
				pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
				if ctx.Err() != nil {
					t.Fatal("probe did not start")
				}
				time.Sleep(time.Millisecond)
			}
			child := exec.Command("sleep", "30")
			child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pid}
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			childDone := make(chan struct{})
			go func() {
				_ = child.Wait()
				close(childDone)
			}()
			defer func() {
				_ = child.Process.Kill()
				<-childDone
			}()
			if err := os.WriteFile(releasePath, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := <-probeDone; (err != nil) != (ending != "echo 42") {
				t.Errorf("probe error = %v for %q", err, ending)
			}
			// Generous for the same reason TestBusDropsUsageWhenFull is:
			// 1s is a scheduling delay under load, not a survivor.
			select {
			case <-childDone:
			case <-time.After(10 * time.Second):
				t.Fatal("process-group member survived probe completion")
			}
		})
	}
}

func TestParseUsagePercent(t *testing.T) {
	// The probe's answer decides whether a run keeps spending. Reading a bad
	// answer as a low number would spend the rest of the window; reading it as
	// a high one would end the run for nothing. So anything that is not a
	// single number in range is an error, not a guess.
	for _, tc := range []struct {
		in   string
		want float64
		bad  bool
	}{
		{in: "42", want: 42},
		{in: "  85.5\n", want: 85.5},
		{in: "91%", want: 91},
		{in: "0", want: 0},
		{in: "100", want: 100},
		{in: "100.0", want: 100},
		// A probe is the operator's own command and runs under the ambient
		// locale, so its answer arrives in the host's number format. de_DE
		// and fr_FR write the decimal point as a comma and put the percent
		// sign after a space; reading those as English is what made every
		// probe fail there and left the run with no limit at all.
		{in: "85,5", want: 85.5},
		{in: "85,5 %", want: 85.5},
		{in: "85,5\u202f%", want: 85.5}, // fr_FR: narrow no-break space
		{in: "85,5\u00a0%", want: 85.5}, // de_DE: no-break space
		{in: "100,0", want: 100},
		// Locales that do not write ASCII digits at all: ar_EG writes
		// Arabic-Indic digits with U+066B as the decimal separator and
		// U+066A for percent, fa writes Extended Arabic-Indic digits,
		// and hi_IN writes Devanagari digits. Refusing those left a run
		// on such a host with no limit at all, as with de_DE above.
		{in: "٨٥٫٥", want: 85.5},
		{in: "٨٥٫٥٪", want: 85.5},
		{in: "٨٥٪", want: 85},
		{in: "۸۵٫۵", want: 85.5},
		{in: "८५.५", want: 85.5},
		{in: "٨٥", want: 85},
		// A single mark followed by three digits is read as a decimal
		// separator, so a de_DE "1.500" is 1.5% rather than 1500%. Both
		// readings are figures no run acts on differently, and the narrow one
		// is the safe one: it leaves the review going instead of ending it.
		{in: "1.500", want: 1.5},
		{in: "1,500", want: 1.5},
		// Still not a single number, however it is punctuated.
		{in: "1,2,3", bad: true},
		// Mathematical digits sit back to back with an earlier decimal
		// run, so walking down to a zero overshoots into that run and
		// wrote ':' for 𝟚 before this pinned the within-run offset.
		{in: "𝟙𝟚", want: 12},
		{in: "85,5%er", bad: true},
		// A pipeline that narrates before printing the figure: the answer is
		// the last line, not the first.
		{in: "probing...\n77\n", want: 77},
		{in: "", bad: true},
		{in: "\n \n", bad: true},
		{in: "unknown", bad: true},
		{in: "usage: 42", bad: true},
		{in: "-1", bad: true},
		{in: "100.1", bad: true},
		{in: "101", bad: true},
		// ParseFloat takes these, and a range check cannot reject NaN: every
		// comparison against it is false, so it would pass as a percentage
		// and then read as "at or past the limit" at the call site.
		{in: "NaN", bad: true},
		{in: "nan", bad: true},
		{in: "Inf", bad: true},
		{in: "+Inf", bad: true},
		{in: "-Inf", bad: true},
		// ParseFloat also takes Go literal forms: a hex float is a half
		// percent and a grouped underscore a ten, neither of which a
		// probe prints as a percentage.
		{in: "0x1p-1", bad: true},
		{in: "0x1.8p1", bad: true},
		{in: "1_0", bad: true},
		{in: "85_5", bad: true},
	} {
		got, err := parseUsagePercent(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("parseUsagePercent(%q) = %v, want an error", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("parseUsagePercent(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}

// FuzzParseUsagePercent tests the provider usage probe output parser against
// arbitrary process output. It must never panic, must reject non-finite or
// out-of-range floats, and must strictly bound accepted percentages to [0, 100].
func FuzzParseUsagePercent(f *testing.F) {
	seeds := []string{
		"42",
		"  85.5\n",
		"91%",
		"0",
		"100",
		"100.0",
		"probing...\n77\n",
		"",
		"\n \n",
		"unknown",
		"usage: 42",
		"-1",
		"100.1",
		"101",
		"NaN",
		"nan",
		"Inf",
		"+Inf",
		"-Inf",
		"0%",
		"100%",
		"-0",
		"+0",
		"1e-5",
		"1e2",
		"1e3",
		"0x10",
		"99.9999999999999",
		"line1\nline2\n50%",
		"line1\nline2\n",
		"50%\n\n\n",
		"\x00",
		"\xff\xfe",
		"99.9 %",
		"%50",
		"50 %%",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		pct, err := parseUsagePercent(s)
		if err != nil {
			if pct != 0 {
				t.Fatalf("parseUsagePercent(%q) returned non-zero pct %v on error: %v", s, pct, err)
			}
			if err.Error() == "" {
				t.Fatalf("parseUsagePercent(%q) returned empty error message", s)
			}
			return
		}
		if math.IsNaN(pct) || math.IsInf(pct, 0) {
			t.Fatalf("parseUsagePercent(%q) = %v, must not be NaN or Inf", s, pct)
		}
		if pct < 0 || pct > 100 {
			t.Fatalf("parseUsagePercent(%q) = %v, outside valid percentage range [0, 100]", s, pct)
		}
		pct2, err2 := parseUsagePercent(s)
		if err2 != nil || pct2 != pct {
			t.Fatalf("parseUsagePercent(%q) non-deterministic: (%v, %v) vs (%v, %v)", s, pct, err, pct2, err2)
		}
	})
}

// probeScript writes a probe that prints the given answers in order, one per
// invocation, repeating the last one once it runs out. A counter on disk is
// what makes "under the limit, then over it" expressible in a shell script.
func probeScript(t *testing.T, answers ...string) []string {
	t.Helper()
	dir := t.TempDir()
	counter := filepath.Join(dir, "n")
	var cases strings.Builder
	for i, a := range answers {
		cases.WriteString("  " + strconv.Itoa(i) + ") printf '" + a + "\\n' ;;\n")
	}
	body := "n=0\n" +
		"[ -f " + counter + " ] && n=$(cat " + counter + ")\n" +
		"expr $n + 1 > " + counter + "\n" +
		"case $n in\n" + cases.String() +
		"  *) printf '" + answers[len(answers)-1] + "\\n' ;;\n" +
		"esac\n"
	return []string{fakeAgent(t, dir, "probe", body)}
}

func TestUsageLimitFinishesTheReviewInFlight(t *testing.T) {
	// The point of the feature: the review that is running is not interrupted,
	// and no further review starts. A hard stop here would leave the tree with
	// uncommitted agent edits, which is the thing the graceful stop exists to
	// avoid.
	repo := testRepo(t)
	set, _ := promptSet(t, "first-review", "second-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "true")
	cfg := baseConfig(t, repo, set, []string{"first-review", "second-review"}, bin)
	// Under the limit for the first review, at the limit before the second:
	// at-or-past is the documented stop, so answering exactly 80 must not
	// keep spending.
	cfg.UsageCmd = probeScript(t, "10", "80")
	cfg.UsageLimit = 80

	r := runQuiet(t, cfg)
	got := r.Stats().Counts()
	if got.OK != 1 {
		t.Fatalf("ran %d reviews, want exactly the one that was already in flight: %+v", got.OK, got)
	}
	if pending := r.pendingQueue(); len(pending) != 0 {
		t.Fatalf("a graceful stop must drop what it never started, still queued: %v", pending)
	}
}

func TestUsageLimitUnderThresholdRunsEverything(t *testing.T) {
	// The control: the same wiring with the probe answering below the limit
	// must not change the run at all. Without this, a test that only checks
	// the stop cannot tell a working threshold from one stuck at "stop".
	repo := testRepo(t)
	set, _ := promptSet(t, "first-review", "second-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "true")
	cfg := baseConfig(t, repo, set, []string{"first-review", "second-review"}, bin)
	cfg.UsageCmd = probeScript(t, "10")
	cfg.UsageLimit = 80

	if got := runQuiet(t, cfg).Stats().Counts(); got.OK != 2 {
		t.Fatalf("ran %d reviews, want 2: %+v", got.OK, got)
	}
}

func TestUsageLimitStopsARetry(t *testing.T) {
	// A retry takes no review off the queue, so the queue-side check never
	// sees it: the review in hand is relaunched up to --retries times and then
	// once per remaining agent. That chain is the part of a run that spends the
	// most of a shared provider window in the least wall time, so the window is
	// asked again before each relaunch. Under the limit for the first attempt,
	// at the limit by the time the retry would start: the retry must not run.
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	marker := filepath.Join(t.TempDir(), "attempts")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo x >> `+marker+`
echo "overloaded_error" >&2
exit 1`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Retries = 2
	cfg.UsageCmd = probeScript(t, "10", "80")
	cfg.UsageLimit = 80
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	r := runQuiet(t, cfg)

	body, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), "x"); n != 1 {
		t.Fatalf("agent ran %d times, want 1: the retry started after the window was spent", n)
	}
	if pending := r.pendingQueue(); len(pending) != 0 {
		t.Fatalf("the window stopping a retry must drop what never started: %v", pending)
	}
}

func TestUsageLimitUnderThresholdStillRetries(t *testing.T) {
	// The control for the stop above: a probe that stays under the limit must
	// leave the retry chain alone. Without it, a retry check stuck at "stop"
	// would pass that test.
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	marker := filepath.Join(t.TempDir(), "attempts")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo x >> `+marker+`
attempts=$(wc -l < `+marker+`)
if [ "$attempts" -lt 3 ]; then
	echo "overloaded_error" >&2
	exit 1
fi
echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Retries = 2
	cfg.UsageCmd = probeScript(t, "10")
	cfg.UsageLimit = 80
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	r := runQuiet(t, cfg)

	body, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), "x"); n != 3 {
		t.Fatalf("agent ran %d times, want 3 (first try plus two retries)", n)
	}
	if c := r.Stats().Counts(); c.OK != 1 {
		t.Fatalf("the third attempt succeeded, so the review did: %+v", c)
	}
}

func TestUsageLimitNaNIgnored(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "first-review", "second-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "true")
	cfg := baseConfig(t, repo, set, []string{"first-review", "second-review"}, bin)
	cfg.UsageCmd = probeScript(t, "10")
	cfg.UsageLimit = math.NaN()

	if got := runQuiet(t, cfg).Stats().Counts(); got.OK != 2 {
		t.Fatalf("ran %d reviews, want 2 with NaN limit: %+v", got.OK, got)
	}
}

// An infinite limit is no ceiling either: pct < +Inf holds for every probe
// answer, so the check would spend a process per review to learn nothing.
func TestUsageLimitInfIgnored(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "first-review", "second-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "true")
	cfg := baseConfig(t, repo, set, []string{"first-review", "second-review"}, bin)
	cfg.UsageCmd = probeScript(t, "100")
	cfg.UsageLimit = math.Inf(1)

	if got := runQuiet(t, cfg).Stats().Counts(); got.OK != 2 {
		t.Fatalf("ran %d reviews, want 2 with infinite limit: %+v", got.OK, got)
	}
}

func TestBrokenUsageProbeCannotEndTheRun(t *testing.T) {
	// Failing open is deliberate. A probe that exits nonzero, or answers with
	// something that is not a percentage, must be reported and ignored. It
	// must not be read as a reason to stop. That would let a typo in the
	// command quietly truncate every run.
	for name, probe := range map[string][]string{
		"exits nonzero":       {"/bin/sh", "-c", "exit 3"},
		"prints no number":    {"/bin/sh", "-c", "echo unavailable"},
		"does not exist":      {filepath.Join(t.TempDir(), "absent")},
		"prints out of range": {"/bin/sh", "-c", "echo 4000"},
		// NaN is the one bad answer a range check cannot see: it compares
		// false against every bound, so it used to pass validation and then
		// end the run on the first check.
		"prints NaN":      {"/bin/sh", "-c", "echo NaN"},
		"prints infinity": {"/bin/sh", "-c", "echo Inf"},
		// A probe that dumps until the timeout used to fill RAM once per
		// review. The cap fails it open, like any other broken probe.
		"prints too much": {"/bin/sh", "-c", "printf '%8192s\\n' x; echo 10"},
	} {
		t.Run(name, func(t *testing.T) {
			set, _ := promptSet(t, "first-review", "second-review")
			bin := fakeAgent(t, t.TempDir(), "claude", "true")
			cfg := baseConfig(t, testRepo(t), set,
				[]string{"first-review", "second-review"}, bin)
			cfg.UsageCmd = probe
			cfg.UsageLimit = 80
			if got := runQuiet(t, cfg).Stats().Counts(); got.OK != 2 {
				t.Fatalf("a broken probe stopped the run: %+v", got)
			}
		})
	}
}

func TestProbeUsageIsolatedFromRepo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	// The probe must run with cmd.Dir isolated to os.TempDir(), not the caller's working directory.
	got, err := probeUsage(ctx, []string{"/bin/sh", "-c", `[ "$PWD" != "$1" ] && echo 42 || echo 0`, "probe", cwd})
	if err != nil {
		t.Fatalf("probeUsage failed: %v", err)
	}
	if got != 42 {
		t.Fatalf("probeUsage ran inside caller working directory %s", cwd)
	}
}

// TestStackLayerIndex pins the position parse the recovery probe groups
// by: pass-1 and multi-pass names, and the names with no position that
// must never group.
func TestStackLayerIndex(t *testing.T) {
	cases := []struct {
		name string
		want int
		ok   bool
	}{
		{"review/01-alpha-review", 1, true},
		{"review/07-alpha-review-topic", 7, true},
		{"review/02-07-alpha-review", 7, true},
		{"review/12-34-x-review", 34, true},
		{"review/alpha", 0, false},
		{"review/-1-x", 0, false},
		{"review/0-x", 0, false},
		{"other/01-x", 0, false},
		{"review/999999999999-x", 0, false},
	}
	for _, c := range cases {
		got, ok := stackLayerIndex(c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("stackLayerIndex(%q) = %d, %v; want %d, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// TestSafeTagFastPath pins safeTag's no-copy path and its filtering path
// to the same answers the builder version gave.
// TestLowerPathMatchesToLower pins subject.go's fast path to its reference:
// lowerPath returns strings.ToLower(s) verbatim whenever a byte can fold,
// and the input untouched only when none can. The classification tables
// subjectType and subjectScope consult are lowercase, so a fast path that
// skipped a foldable byte would retype a subject (a TEST path read as
// chore) while cases carrying a later uppercase byte still passed.
func TestLowerPathMatchesToLower(t *testing.T) {
	for _, s := range []string{
		"", "parse.go", "ABC.GO", "A", "aBc", "FOO_TEST.GO",
		"Docs/CLI.MD", "É.go", "é.go", "İ", "ΣΣ.go", "ÄÖÜ",
		"123-_.", "a/b/c.go", "\xff.go",
	} {
		if got, want := lowerPath(s), strings.ToLower(s); got != want {
			t.Errorf("lowerPath(%q) = %q, want strings.ToLower %q", s, got, want)
		}
	}
}

// A probe cap past MaxInt must not truncate to a non-positive int at the
// Bound call, where a non-positive limit reads as unlimited: the cap
// holds at MaxInt, the largest value the conversion still reads positive,
// on every word size.
func TestUsageProbeLimitHoldsAtMaxInt(t *testing.T) {
	usageProbeMaxBytes.Store(math.MaxInt64)
	defer usageProbeMaxBytes.Store(0)
	if got := usageProbeLimit(); got != math.MaxInt {
		t.Fatalf("usageProbeLimit() = %d, want MaxInt %d", got, math.MaxInt)
	}
	if got := int(usageProbeLimit()); got <= 0 {
		t.Fatalf("int(usageProbeLimit()) = %d, want positive (an unlimited cap)", got)
	}
}

func TestSafeTagFastPath(t *testing.T) {
	cases := map[string]string{
		"20260825T130000Z-abcd": "20260825T130000Z-abcd",
		"":                      "run",
		"!!!":                   "run",
		"a/b c":                 "abc",
		"café":                  "caf",
	}
	for in, want := range cases {
		if got := safeTag(in); got != want {
			t.Errorf("safeTag(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestUnreadableTranscriptIsNotTheOptedOutReader pins the distinction the
// review cap relies on: a supported build with no readable transcript for
// an agent returns unreadableReader, not the nopReader of a `-tags
// notoktop` build. Both read nothing, so a zero from either is "not read",
// but only the first is a per-agent fallback that decides nothing about
// token use; conflating them let the silent zero pass as a measurement.
func TestUnreadableTranscriptIsNotTheOptedOutReader(t *testing.T) {
	if transcriptSource == "" {
		t.Skip("notoktop build: every reader is the opted-out nopReader")
	}
	r := newTranscriptReader("no-such-tool", t.TempDir(), time.Now())
	if _, ok := r.(unreadableReader); !ok {
		t.Fatalf("newTranscriptReader(no transcript) = %T, want unreadableReader", r)
	}
	if _, ok := r.(nopReader); ok {
		t.Fatal("unreadable fallback must not be the opted-out nopReader")
	}
	if out, think := r.Final(); out != 0 || think != 0 {
		t.Fatalf("Final() = %d, %d, want 0, 0 (not read, never spent nothing)", out, think)
	}
	r.Run(context.Background(), func(int, int) { t.Fatal("unreadable reader must not report") })
}

// TestSandboxRootsKeyNamesTheExpandedWrite pins the cache-key contract: a
// --sandbox-write entry is expanded by sandboxRoots (ExpandPath resolves
// $VAR and ~/), so the roots cache must key on the expanded form. Keying
// on the raw spelling served one derivation under a changed variable.
// Two variables naming two directories, switched between calls, must
// derive two different root sets.
func TestSandboxRootsKeyNamesTheExpandedWrite(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	first := t.TempDir()
	second := t.TempDir()
	t.Setenv("SANDBOX_KEY_TEST_DIR", first)
	o := procOpts{Dir: dir, Tool: "sandbox-key-test-tool", SandboxWrite: []string{"$SANDBOX_KEY_TEST_DIR"}}
	roots1, err := sandboxRootsCached(o)
	if err != nil {
		t.Fatal(err)
	}
	want1, _ := filepath.EvalSymlinks(first)
	found1 := false
	for _, r := range roots1 {
		if r == want1 {
			found1 = true
		}
	}
	if !found1 {
		t.Fatalf("first roots %q do not grant the expanded first dir %q", roots1, first)
	}
	t.Setenv("SANDBOX_KEY_TEST_DIR", second)
	roots2, err := sandboxRootsCached(o)
	if err != nil {
		t.Fatal(err)
	}
	equal := len(roots1) == len(roots2)
	if equal {
		for i := range roots1 {
			if roots1[i] != roots2[i] {
				equal = false
			}
		}
	}
	if equal {
		t.Fatalf("changed variable served cached roots %q: the key names the raw spelling", roots2)
	}
	want2, _ := filepath.EvalSymlinks(second)
	found2 := false
	for _, r := range roots2 {
		if r == want2 {
			found2 = true
		}
	}
	if !found2 {
		t.Fatalf("second roots %q do not grant the expanded second dir %q", roots2, second)
	}
}
