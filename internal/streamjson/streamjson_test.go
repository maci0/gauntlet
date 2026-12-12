// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package streamjson

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

// The envelopes below follow the three API dialects the supported agents emit:
// Anthropic-shaped (claude, cursor-agent, kimi), Gemini-shaped (gemini, qwen),
// and OpenAI-shaped. The parser is deliberately envelope-agnostic, so these
// double as a statement of what it must survive.

// usageFound reports whether any counter was found.
func usageFound(u Usage) bool { return u.Output > 0 || u.Total > 0 || u.Thinking > 0 }

// TestLowerKeyMatchesToLower pins the optimized fold against the
// strings.ToLower it replaced, on the shapes that fold differently:
// already-lowercase (no allocation, same string), ASCII uppercase, and a
// mixed uppercase-then-non-ASCII key, where an ASCII-only copy would
// leave the non-ASCII byte unfolded ("AÄ" must become "aä", and the
// Kelvin sign "AK" must become "ak"). A fold that disagrees changes
// which keys and block types Parse recognizes.
func TestLowerKeyMatchesToLower(t *testing.T) {
	for _, in := range []string{"", "text", "TEXT", "Output_Tokens", "AÄ", "AK", "ÄA", "outputÄ", "İ", "K", "already-lower_123", "Text", "aB_cD", "ABC123", "_x", "\x00A", "caf\xc3\xa9", "K", "ı", "ΣΣ", "Ǆ", "ǅ", "ﬀ", "AﬀB", "\xffA", "A\xff", "\xc3A"} {
		if got, want := lowerKey(in), strings.ToLower(in); got != want {
			t.Errorf("lowerKey(%q) = %q, want %q (strings.ToLower)", in, got, want)
		}
	}
}

// extractObject classifies type/kind/role on lowerKey output:
// containsThinkingWord for reasoning streams, the "_delta" suffix for
// fragments, the "tool_" prefix for status records. A broken fold or
// test would read a non-ASCII "_delta" kind wrong, file a "tool_..."
// record as text, or misfile reasoning deltas as visible output.
func TestFoldHelpersMatchUnicodeFold(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{"thinking", true}, {"THINKING", true}, {"xThinkingy", true},
		{"reasoning_delta", true}, {"REASONING", true}, {"think", false}, {"", false},
		// İ lowercases to i under strings.ToLower, so the shipped
		// composition still counts these as thinking.
		{"THİNKİNG", true}, {"thİnkİng", true}, {"reasonİng", true},
	} {
		if got := containsThinkingWord(lowerKey(c.in)); got != c.want {
			t.Errorf("containsThinkingWord(lowerKey(%q)) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, c := range []struct {
		s, suffix string
		want      bool
	}{
		{"text_delta", "_delta", true}, {"TEXT_DELTA", "_delta", true},
		{"delta", "_delta", false}, {"", "_delta", false},
		{"text_deltÄ", "_delta", false}, {"TEXT_ΔELTA", "_delta", false},
	} {
		if got := strings.HasSuffix(lowerKey(c.s), c.suffix); got != c.want {
			t.Errorf("HasSuffix(lowerKey(%q), %q) = %v, want %v", c.s, c.suffix, got, c.want)
		}
	}
	for _, c := range []struct {
		s, prefix string
		want      bool
	}{
		{"tool_call", "tool_", true}, {"TOOL_CALL", "tool_", true},
		{"tool", "tool_", false}, {"", "tool_", false},
		{"tool_K", "tool_", true}, {"tΩol_x", "tool_", false},
	} {
		if got := strings.HasPrefix(lowerKey(c.s), c.prefix); got != c.want {
			t.Errorf("HasPrefix(lowerKey(%q), %q) = %v, want %v", c.s, c.prefix, got, c.want)
		}
	}
}

// TestLoweredStatusMatchesStdlibGate pins loweredStatus, the shipped
// status gate extractObject runs on lowerKey-folded role/type/kind, to
// the EqualFold/HasPrefix form it replaced. The test above pins the
// reasoning/fragment classification on raw values; this gate itself was pinned
// only through isStatusRecord, which the shipped gate calls only off
// its ASCII arm. The non-ASCII shapes below (Kelvin sign, long s,
// dotted I) are where plain == and EqualFold part, so a broken ASCII
// arm would file tool/user traffic as assistant text, or drop a whole
// record's usage, while every isStatusRecord pin still passed.
func TestLoweredStatusMatchesStdlibGate(t *testing.T) {
	ref := func(role, typ, kind string) bool {
		lower := func(s string) string { return strings.ToLower(s) }
		return strings.EqualFold(role, "tool") || strings.EqualFold(role, "user") ||
			strings.EqualFold(typ, "user") || strings.EqualFold(typ, "tool_use") ||
			strings.EqualFold(typ, "tool_result") ||
			strings.HasPrefix(lower(kind), "tool_") ||
			strings.EqualFold(typ, "tool.updated") || strings.EqualFold(typ, "session.updated")
	}
	for _, c := range []struct{ role, typ, kind string }{
		{"", "", ""},
		{"tool", "", ""}, {"TOOL", "", ""}, {"user", "", ""}, {"USER", "", ""},
		{"", "user", ""}, {"", "USER", ""}, {"", "tool_use", ""}, {"", "TOOL_USE", ""},
		{"", "tool_result", ""}, {"", "TOOL_RESULT", ""},
		{"", "tool.updated", ""}, {"", "TOOL.UPDATED", ""},
		{"", "session.updated", ""}, {"", "SESSION.UPDATED", ""},
		{"", "", "tool_call"}, {"", "", "TOOL_CALL"}, {"", "", "tool_input_delta"},
		{"", "assistant", ""}, {"assistant", "assistant", "text_delta"},
		{"", "tool.updated", "anything"}, {"user", "assistant", "text_delta"},
		{"", "tool_ſse", ""}, {"", "TOOL_UK", ""}, {"", "ſession.updated", ""},
		{"tΩol", "", ""}, {"", "tool_Kesult", ""}, {"", "İser", ""},
		{"", "", "tool_Kall"}, {"", "", "TOOL_KALL"},
	} {
		role, typ, kind := lowerKey(c.role), lowerKey(c.typ), lowerKey(c.kind)
		if got, want := loweredStatus(role, typ, kind), ref(role, typ, kind); got != want {
			t.Errorf("loweredStatus(%q,%q,%q) = %v, want %v", role, typ, kind, got, want)
		}
	}
}

func TestParseJSONCompatibility(t *testing.T) {
	ev, ok := Parse([]byte("{\"text\":\"first\",\"text\":\"second\xff\"}"))
	if !ok || ev.Text != "first\nsecond\ufffd" {
		t.Fatalf("duplicate text and invalid UTF-8: got text %q, ok %v", ev.Text, ok)
	}
}

func TestAnthropicShapedLine(t *testing.T) {
	line := `{"type":"assistant","message":{"role":"assistant","content":[
		{"type":"text","text":"Fixed the leak in pool.go"}],
		"usage":{"input_tokens":900,"output_tokens":120,
		"output_tokens_details":{"thinking_tokens":40}}}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Text != "Fixed the leak in pool.go" {
		t.Fatalf("text: %q", ev.Text)
	}
	if ev.Usage.Output != 120 || ev.Usage.Thinking != 40 {
		t.Fatalf("usage: %+v", ev.Usage)
	}
}

func TestUsageKeepsMaximumRegardlessOfFieldOrder(t *testing.T) {
	for _, line := range []string{
		`{"output_tokens":12,"nested":{"output_tokens":7,"thinking_tokens":4,"total_tokens":20},"output_tokens":9,"text":"considering","type":"reasoning"}`,
		`{"type":"reasoning","text":"considering","output_tokens":9,"nested":{"total_tokens":20,"thinking_tokens":4,"output_tokens":7},"output_tokens":12}`,
		`{"output_tokens":7,"nested":{"output_tokens":12,"thinking_tokens":4,"total_tokens":20},"output_tokens":9,"text":"considering","type":"reasoning"}`,
		`{"output_tokens":12,"nested":{"output_tokens":7,"thinking_tokens":4,"total_tokens":20},"output_tokens":1.5,"text":"considering","type":"reasoning"}`,
	} {
		ev, ok := Parse([]byte(line))
		if !ok {
			t.Fatalf("valid JSON was rejected: %s", line)
		}
		want := Event{
			Thinking: "considering",
			Usage:    Usage{Output: 12, Thinking: 4, Total: 20},
		}
		if ev != want {
			t.Errorf("Parse(%s) = %+v, want %+v", line, ev, want)
		}
	}
}

func TestGeminiShapedLine(t *testing.T) {
	line := `{"type":"assistant","content":{"parts":[{"text":"done"}]},
		"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":17,
		"thoughtsTokenCount":9,"totalTokenCount":76}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Usage.Output != 17 || ev.Usage.Thinking != 9 || ev.Usage.Total != 76 {
		t.Fatalf("usage: %+v", ev.Usage)
	}
	if ev.Text != "done" {
		t.Fatalf("text = %q, want %q", ev.Text, "done")
	}
}

func TestOpenAIShapedLine(t *testing.T) {
	line := `{"choices":[{"delta":{"content":"partial output"}}],
		"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Usage.Output != 5 || ev.Usage.Total != 15 {
		t.Fatalf("usage: %+v", ev.Usage)
	}
	if ev.Text != "partial output" {
		t.Fatalf("text: %q", ev.Text)
	}
}

func TestToolPayloadsDoNotContributeAssistantOutput(t *testing.T) {
	for _, payload := range []string{
		`{"type":"tool_use","input":{"text":"fixture text","output_tokens":999}}`,
		`{"content":[{"text":"fixture text","output_tokens":999}],"type":"tool_result"}`,
		`{"content":"fixture text","role":"tool","usage":{"output_tokens":999}}`,
		`{"message":{"content":"fixture text","role":"user"},"type":"user"}`,
		`{"content":"fixture text","role":"USER","usage":{"output_tokens":999}}`,
		`{"content":"fixture text","role":"TOOL","usage":{"output_tokens":999}}`,
		`{"type":"TOOL_USE","input":{"text":"fixture text","output_tokens":999}}`,
		`{"content":[{"text":"fixture text","output_tokens":999}],"type":"TOOL_RESULT"}`,
	} {
		line := `{"type":"assistant","message":{"content":[{"type":"text","text":"done"},` + payload + `],"usage":{"output_tokens":12}}}`
		ev, ok := Parse([]byte(line))
		want := Event{Text: "done", Usage: Usage{Output: 12}}
		if !ok || ev != want {
			t.Errorf("Parse(%s) = %+v, %v; want %+v, true", line, ev, ok, want)
		}
	}
}

func TestThinkingBlocksAreSeparatedFromOutput(t *testing.T) {
	line := `{"type":"assistant","message":{"content":[
		{"type":"thinking","thinking":"the caller already checks nil"},
		{"type":"text","text":"No change needed."}]}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Thinking != "the caller already checks nil" {
		t.Fatalf("thinking: %q", ev.Thinking)
	}
	if ev.Text != "No change needed." {
		t.Fatalf("text: %q", ev.Text)
	}
}

func TestThinkingBlockWithPlainTextField(t *testing.T) {
	// grok emits reasoning deltas as a typed block whose payload is "text".
	line := `{"type":"stream_event","event":{"type":"reasoning_delta","text":"weighing options"}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Thinking != "weighing options" {
		t.Fatalf("thinking: %q, text: %q", ev.Thinking, ev.Text)
	}
	if ev.Text != "" {
		t.Fatalf("reasoning leaked into visible output: %q", ev.Text)
	}
}

func TestPlainTextIsNotJSON(t *testing.T) {
	for _, line := range []string{
		"Reading src/main.go",
		"",
		"[1, 2, 3]",   // an array is not an event envelope
		`{"broken": `, // truncated
		"⏺ Bash(go test ./...)",
	} {
		if _, ok := Parse([]byte(line)); ok {
			t.Errorf("%q should not parse as an event", line)
		}
	}
}

func TestMetadataDoesNotAffectTextClassification(t *testing.T) {
	line := `{"text":"first",` + strings.Repeat(`"metadata":"ignored",`, 1000) +
		`"empty":{},"usage":{"output_tokens":12},"nested":{"text":"second"},` +
		`"OUTPUT_TOKENS":"99","THINKING":"third","CONTENT":"fourth","type":"reasoning"}`
	ev, ok := Parse([]byte(line))
	want := Event{Thinking: "first\nsecond\nthird\nfourth", Usage: Usage{Output: 12}}
	if !ok || ev != want {
		t.Fatalf("Parse with metadata = %+v, %v; want %+v, true", ev, ok, want)
	}
}

// parseSink is package-level, as in runx's per-line benchmark, so the
// timed loop's result is read and checked every iteration and cannot
// be deleted as dead work; a local sink the compiler can see only
// this check reads proves nothing about the calls inside the timer,
// and a package-level sink read only after the loop proves only the
// last call. The loop overwrites the same sink every iteration rather
// than accumulating, so a reused package-level sink cannot hide a
// Parse that quietly stops returning the seeded event.
var parseSink Event

func BenchmarkParseMetadata(b *testing.B) {
	line := []byte(`{"text":"first",` + strings.Repeat(`"metadata":"ignored",`, 1000) +
		`"usage":{"output_tokens":12},"nested":{"text":"second"},"type":"reasoning"}`)
	if ev, ok := Parse(line); !ok || ev.Thinking != "first\nsecond" || ev.Usage.Output != 12 {
		b.Fatalf("seeded line parsed to %+v, %v: the timed loop would discard the work it names", ev, ok)
	}
	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ev, ok := Parse(line)
		if !ok {
			b.Fatal("valid JSON was rejected")
		}
		parseSink = ev
		if parseSink.Thinking != "first\nsecond" || parseSink.Usage.Output != 12 {
			b.Fatalf("ParseMetadata sink = %+v, want the seeded event", parseSink)
		}
	}
}

func TestUnknownEnvelopeContributesNothingRatherThanGarbage(t *testing.T) {
	// A shape nobody anticipated must not invent numbers or text.
	line := `{"kind":"progress","phase":"indexing","files":420}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Text != "" || ev.Thinking != "" || usageFound(ev.Usage) {
		t.Fatalf("invented content: %+v", ev)
	}
}

func TestDeeplyNestedPayloadDoesNotRunAway(t *testing.T) {
	// Tool result payloads nest arbitrarily; the walk must stop and stay quiet.
	// "text" is a recognized key at every level, so maxDepth is the only thing
	// keeping the payload out of the visible text: the same shape a few levels
	// down does report it.
	shallow := `{"text":` + strings.Repeat(`{"text":`, 2) + `"deep"` + strings.Repeat(`}`, 2) + `}`
	ev, ok := Parse([]byte(shallow))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Text != "deep" {
		t.Fatalf("text within the depth limit = %q, want %q", ev.Text, "deep")
	}
	line := strings.Repeat(`{"text":`, 40) + `"deep"` + strings.Repeat(`}`, 40)
	ev, ok = Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Text != "" {
		t.Fatalf("walked past the depth limit: text = %q, want empty", ev.Text)
	}
}

func TestResultLineCarriesFinalUsage(t *testing.T) {
	line := `{"type":"result","subtype":"success","total_cost_usd":0.03,
		"usage":{"input_tokens":1000,"output_tokens":250,"total_tokens":1250}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Usage.Output != 250 || ev.Usage.Total != 1250 {
		t.Fatalf("usage: %+v", ev.Usage)
	}
}

// The two shapes below were read out of the shipped binaries themselves
// (`strings` on grok and cursor-agent), so they record what those agents
// actually emit rather than what their docs claim.

func TestGrokStreamEventShape(t *testing.T) {
	line := `{"type":"stream_event","event":{"type":"text_delta","text":"patching pool.go"},
		"usage":{"input_tokens":4096,"output_tokens":88,"reasoning_tokens":31,"cached_tokens":2048}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Text != "patching pool.go" {
		t.Fatalf("text: %q", ev.Text)
	}
	if ev.Usage.Output != 88 || ev.Usage.Thinking != 31 {
		t.Fatalf("usage: %+v", ev.Usage)
	}
}

func TestCursorAgentResultShape(t *testing.T) {
	line := `{"type":"result","subtype":"success","is_error":false,
		"usage":{"input_tokens":9000,"output_tokens":410}}`
	ev, ok := Parse([]byte(line))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Usage.Output != 410 {
		t.Fatalf("usage: %+v", ev.Usage)
	}
}

func TestDshSessionRecordsCarryUsage(t *testing.T) {
	// dsh writes session records whose usage comes straight from the provider
	// response.
	event := `{"type":"assistant-message","usage":{"prompt_tokens":1200,"completion_tokens":260,` +
		`"reasoning_tokens":90,"cached_tokens":800}}`
	ev, ok := Parse([]byte(event))
	if !ok {
		t.Fatal("valid JSON was rejected")
	}
	if ev.Usage.Output != 260 || ev.Usage.Thinking != 90 {
		t.Fatalf("usage: %+v", ev.Usage)
	}
}

func TestAbsurdCountersReportNothing(t *testing.T) {
	// A float outside the range of int is not a measurement, and what a
	// conversion does with one differs by platform. It must read as absent.
	for _, line := range []string{
		`{"usage":{"output_tokens":1e30}}`,
		`{"usage":{"output_tokens":-5}}`,
		`{"usage":{"total_tokens":9223372036854775807}}`,
		// JSON numbers decode as float64; a fractional counter must not
		// truncate to an integer count (1.9 would have become 1).
		`{"usage":{"output_tokens":1.5}}`,
		`{"usage":{"output_tokens":1.9}}`,
	} {
		ev, ok := Parse([]byte(line))
		if !ok {
			t.Fatalf("%s should parse as JSON", line)
		}
		if usageFound(ev.Usage) {
			t.Fatalf("%s invented usage %+v", line, ev.Usage)
		}
	}
	// Sane large counters still count.
	ev, ok := Parse([]byte(`{"usage":{"output_tokens":1e6}}`))
	if !ok || ev.Usage.Output != 1000000 {
		t.Fatalf("large counter lost: ok=%v usage=%+v", ok, ev.Usage)
	}
}

func TestFloatCountersAreIntegersInRange(t *testing.T) {
	// Parse's path: encoding/json yields float64.
	// pow31 is 2^31 as a value, so converting it to int on a 32-bit target
	// is a value conversion the compiler accepts (see plausibleMax).
	var pow31 int64 = int64(1) << 31
	for _, c := range []struct {
		in   float64
		want int
		ok   bool
	}{
		{120, 120, true},
		{1e6, 1_000_000, true},
		// 1<<40 itself only fits where int reaches it; on a 32-bit target
		// the cap is MaxInt and the figure is refused as out of range.
		{float64(maxPlausible), func() int {
			if maxInt64 >= maxPlausible {
				return plausibleMax()
			}
			return 0
		}(), maxInt64 >= maxPlausible},
		// 2^31 fits int only where int is wider than 32 bits; where it is
		// 32 bits the value is past MaxInt and refused, so want is 0 there.
		{float64(pow31), func() int {
			if maxInt64 >= pow31 {
				return int(pow31)
			}
			return 0
		}(), maxInt64 >= pow31},
		{0, 0, false},
		{-5, 0, false},
		{1.5, 0, false},
		{1.9, 0, false},
		{math.NaN(), 0, false},
		{math.Inf(1), 0, false},
		{math.Inf(-1), 0, false},
		{1e30, 0, false},
		{1<<40 + 1, 0, false},
		{1 << 62, 0, false},
	} {
		got, ok := asInt(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("asInt(%v) = %d, %v; want %d, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// The text an agent wrote comes out in the order it wrote it. Decoding into
// map[string]any could not promise that: Go randomizes map iteration, so two
// text-bearing keys, or two sibling blocks each holding text, swapped places
// from one parse to the next.
//
// Parsed many times on purpose. A map-ordered decode would agree with the
// document order only about nine times in ten for the two-key cases, so a
// single assertion would usually pass and fail in someone else's run
// instead.
func TestTextKeepsTheOrderTheAgentWroteIt(t *testing.T) {
	for _, c := range []struct{ name, line, text, thinking string }{
		{"two text keys in one record", `{"text":"FIRST","content":"SECOND"}`,
			"FIRST\nSECOND", ""},
		{"reversed", `{"content":"FIRST","text":"SECOND"}`, "FIRST\nSECOND", ""},
		{"two sibling records", `{"a":{"text":"FIRST"},"b":{"text":"SECOND"}}`,
			"FIRST\nSECOND", ""},
		{"reasoning beside output", `{"thinking":"THINK","text":"SAY"}`, "SAY", "THINK"},
		// Repeating a key is malformed, and encoding/json would have kept only
		// the last value. Both are text the agent emitted, so both are kept.
		{"a repeated key keeps both", `{"text":"ONE","text":"TWO"}`, "ONE\nTWO", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			for range 200 {
				ev, ok := Parse([]byte(c.line))
				if !ok {
					t.Fatalf("%s should parse as JSON", c.line)
				}
				if ev.Text != c.text || ev.Thinking != c.thinking {
					t.Fatalf("out of order: text=%q thinking=%q, want text=%q thinking=%q",
						ev.Text, ev.Thinking, c.text, c.thinking)
				}
			}
		})
	}
}

// A line is JSON or it is not, and that answer decides whether the caller
// shows it as text. Depth is not part of it: an agent that embeds a deeply
// nested tool result still emitted one JSON line, and the decoder stops
// building past its own bound without changing that answer. Trailing bytes
// are the case that really is not one document.
func TestDecoderAcceptsDepthAndRejectsTrailingBytes(t *testing.T) {
	// The buried record is a recognized text key the walk would report if it
	// went past maxDepth, so this checks the limit rather than only the length.
	deep := `{"tool":` + strings.Repeat("[", 300) + `{"text":"buried"}` + strings.Repeat("]", 300) + `,"text":"visible"}`
	ev, ok := Parse([]byte(deep))
	if !ok {
		t.Fatal("a deeply nested payload stopped the line from reading as JSON")
	}
	if ev.Text != "visible" {
		t.Fatalf("text = %q, want %q: either the deep payload leaked or the text beside it was lost", ev.Text, "visible")
	}
	for _, line := range []string{`{"text":"x"} trailing`, `{"text":"x"}{"text":"y"}`} {
		if _, ok := Parse([]byte(line)); ok {
			t.Errorf("%q is not one JSON document and should not read as one", line)
		}
	}
}

// A closer is not a JSON value. skipValue is what extractValue calls past
// maxDepth, so a `}` where a value belongs has to fail, not walk until
// EOF hoping a matching opener appears. encoding/json reports that closer
// itself; skipValue's own nesting count refuses one that arrives as a token.
func TestSkipValueRejectsACloser(t *testing.T) {
	for _, in := range []string{"}", "]", "}{"} {
		dec := json.NewDecoder(strings.NewReader(in))
		if err := skipValue(dec); err == nil {
			t.Errorf("skipValue(%q) succeeded, want an error", in)
		}
	}
	dec := json.NewDecoder(strings.NewReader(`{"a":1}`))
	if err := skipValue(dec); err != nil {
		t.Fatalf("skipValue of one object: %v", err)
	}
}

// BenchmarkParse measures the per-line cost every stream-mode output line and
// every transcript record pays. The shipped stream path pays more than
// this: runner feeds each line through Decoder.ParseString, which adds the
// mutex, the held-line joins and the unsafe string view to Parse, so a
// change that only moves Parse (or only moves those joins) reads green
// here while the shipped cost moved the other way. BenchmarkDecoderParseString
// times that shipped entry point on the same line, with the same sink and
// checks, so a reader comparing base and candidate sees both units.
// The result is kept in a sink rather than
// discarded and checked every iteration: a call whose answer is thrown
// away is one the compiler may delete outright, and a sink overwritten
// each iteration proves only the last call (see BenchmarkClosest's
// sink note). The figure holds for the shipped GOAMD64=v1/GOARM64=v8.0
// build (make bench) and the Go version running it; other levels or
// flags are a different build and a different verdict.
func BenchmarkParse(b *testing.B) {
	// The two blocks are cost classes, timed as sub-benchmarks and never
	// pooled into one ns/op: the thinking block is counted, not shipped
	// as Event text, and the text block ships. They do different work
	// per byte, so a pooled figure is the blend at this line's mix: a
	// slower thinking fold (or text extract) moves it by a fraction of
	// its own regression and reads as noise. Each class line is probed
	// for the exact event it names before its timer.
	thought := []byte(`{"type":"assistant","message":{"role":"assistant","content":[
		{"type":"thinking","thinking":"Fixed the leak in pool.go by bounding the ring buffer."}],
		"usage":{"input_tokens":900,"output_tokens":120,
		"output_tokens_details":{"thinking_tokens":40}}}}`)
	text := []byte(`{"type":"assistant","message":{"role":"assistant","content":[
		{"type":"text","text":"Fixed the leak in pool.go by bounding the ring buffer."}],
		"usage":{"input_tokens":900,"output_tokens":120,
		"output_tokens_details":{"thinking_tokens":40}}}}`)
	for _, tc := range []struct {
		name string
		line []byte
		want Event
	}{
		{"thinking", thought, Event{Thinking: "Fixed the leak in pool.go by bounding the ring buffer.", Usage: Usage{Output: 120, Thinking: 40}}},
		{"text", text, Event{Text: "Fixed the leak in pool.go by bounding the ring buffer.", Usage: Usage{Output: 120, Thinking: 40}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			if ev, ok := Parse(tc.line); !ok || ev != tc.want {
				b.Fatalf("seeded line parsed to %+v, %v: the timed loop would discard the work it names", ev, ok)
			}
			parseSink = tc.want
			b.SetBytes(int64(len(tc.line)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				ev, ok := Parse(tc.line)
				if !ok {
					b.Fatal("valid JSON was rejected")
				}
				parseSink = ev
				if parseSink != tc.want {
					b.Fatalf("Parse sink = %+v, want the seeded event", parseSink)
				}
			}
		})
	}
}

// BenchmarkDecoderParseString times the entry point the shipped stream
// pump uses (runner/exec.go feeds Decoder.ParseString), on the same seeded
// lines as BenchmarkParse, which keeps its thinking/text classes timed
// separately; pooling them here would re-blend what BenchmarkParse
// separates. A fresh Decoder per iteration would time
// construction instead of the steady per-line cost; one Decoder reused
// across iterations is the shipped shape, and this seeded line is a whole
// (non-fragment) record, so no held line accumulates between iterations
// and every iteration does the same work. The sink and per-iteration
// checks match BenchmarkParse's: a discarded result could be deleted.
func BenchmarkDecoderParseString(b *testing.B) {
	thought := `{"type":"assistant","message":{"role":"assistant","content":[
		{"type":"thinking","thinking":"Fixed the leak in pool.go by bounding the ring buffer."}],
		"usage":{"input_tokens":900,"output_tokens":120,
		"output_tokens_details":{"thinking_tokens":40}}}}`
	text := `{"type":"assistant","message":{"role":"assistant","content":[
		{"type":"text","text":"Fixed the leak in pool.go by bounding the ring buffer."}],
		"usage":{"input_tokens":900,"output_tokens":120,
		"output_tokens_details":{"thinking_tokens":40}}}}`
	for _, tc := range []struct {
		name string
		line string
		want Event
	}{
		{"thinking", thought, Event{Thinking: "Fixed the leak in pool.go by bounding the ring buffer.", Usage: Usage{Output: 120, Thinking: 40}}},
		{"text", text, Event{Text: "Fixed the leak in pool.go by bounding the ring buffer.", Usage: Usage{Output: 120, Thinking: 40}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var dec Decoder
			if ev, ok := dec.ParseString(tc.line); !ok || ev != tc.want {
				b.Fatalf("seeded line parsed to %+v, %v: the timed loop would discard the work it names", ev, ok)
			}
			parseSink = tc.want
			b.SetBytes(int64(len(tc.line)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				ev, ok := dec.ParseString(tc.line)
				if !ok {
					b.Fatal("valid JSON was rejected")
				}
				parseSink = ev
				if parseSink != tc.want {
					b.Fatalf("DecoderParseString sink = %+v, want the seeded event", parseSink)
				}
			}
		})
	}
}

// FuzzParse feeds the parser arbitrary agent output. It pins the invariants
// every caller relies on: a rejected line contributes nothing, no counter is
// ever negative, out of range, or platform-dependent, parsing is deterministic,
// anything encoding/json accepts as an object is accepted as an event, and the
// text reported is text the line carried rather than text the parser composed.
func FuzzParse(f *testing.F) {
	seeds := []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":10,"output_tokens":2}}}`,
		`{"choices":[{"delta":{"content":"partial"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`,
		`{"content":{"parts":[{"text":"done"}]},"usageMetadata":{"candidatesTokenCount":3}}`,
		`{"type":"tool_result","content":` + strings.Repeat(`{"a":`, 40) + `"deep"` + strings.Repeat(`}`, 40) + `}`,
		`{"usage":{"output_tokens":1e30,"reasoning_tokens":0.5}}`,
		`{"text":"\u0000\u001b[32m","cwd":"/tmp/x","type":"t"}`,
		"{\"broken\": ", ``, `[1,2,3]`, `{"a":`, "null", "42",
		`{"type":"x","message":{"message":{"message":{"text":"nested"}}}}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		ev, ok := Parse(line)
		if !ok && ev != (Event{}) {
			t.Fatalf("rejected line contributed content: %q -> %+v", line, ev)
		}
		if ev.Usage.Output < 0 || ev.Usage.Thinking < 0 || ev.Usage.Total < 0 {
			t.Fatalf("negative counter: %q -> %+v", line, ev.Usage)
		}
		// The upper bound matters as much as the lower one. asInt refuses a
		// counter past maxPlausible (1<<40, the same cap agent.maxMatch
		// enforces) so two accepted counters cannot overflow a run total when
		// added, and 100*thinking cannot wrap a percentage negative. Nothing
		// above the walk can add to the per-line counters, so a counter past
		// the cap means the guard stopped applying somewhere.
		if ev.Usage.Output > plausibleMax() || ev.Usage.Thinking > plausibleMax() ||
			ev.Usage.Total > plausibleMax() {
			t.Fatalf("counter past maxPlausible: %q -> %+v", line, ev.Usage)
		}
		if ev2, ok2 := Parse(line); ok2 != ok || ev2 != ev {
			t.Fatalf("Parse is not deterministic for %q", line)
		}
		if ok {
			// Parse concatenates and reclassifies; it never authors. Every
			// segment it reports has to be a string the line actually carried,
			// because the dashboard shows it as the agent's own words.
			source := carriedStrings(line)
			for _, s := range []string{ev.Text, ev.Thinking} {
				for seg := range strings.SplitSeq(s, "\n") {
					if seg != "" && !strings.Contains(source, seg) {
						t.Fatalf("emitted %q, which %q never carried", seg, line)
					}
				}
			}
			// Concatenation leaves no dangling separator: the caller writes
			// each line straight into a feed.
			if strings.HasSuffix(ev.Text, "\n") || strings.HasSuffix(ev.Thinking, "\n") {
				t.Fatalf("left a trailing separator: %q -> %+v", line, ev)
			}
			return
		}
		trimmed := strings.TrimSpace(string(line))
		if strings.HasPrefix(trimmed, "{") {
			var doc any
			if json.Unmarshal([]byte(trimmed), &doc) == nil {
				t.Fatalf("rejected a JSON object encoding/json accepts: %q", trimmed)
			}
		}
	})
}

// carriedStrings joins every string value the line carries, so a segment of
// extracted text can be traced back to the input it came from. It walks the
// decoded document rather than the raw bytes, so an escape in the input is
// compared as the character it decodes to.
func carriedStrings(line []byte) string {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(line)))
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return b.String()
		}
		if s, ok := tok.(string); ok {
			b.WriteString(s)
			b.WriteByte('\n')
		}
	}
}
