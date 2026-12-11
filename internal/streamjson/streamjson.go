// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package streamjson reads the machine-readable output modes agent CLIs offer.
//
// Most agents can emit JSONL instead of prose (`--output-format stream-json`
// and its variants). That stream carries three things gauntlet wants and the
// text mode hides: token usage as it accrues, the split between reasoning and
// visible output, and clean text free of spinners and escape codes.
//
// The envelopes differ per agent and change between releases, so this does not
// model any one of them. It walks the decoded JSON and picks up values by key,
// which means an agent that renames its wrapper keeps working and an agent
// that renames its usage fields degrades to "no numbers" instead of to wrong
// numbers. Nothing here guesses: a key that is not recognized contributes
// nothing.
package streamjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"
)

// Event is what one JSON line contributed.
type Event struct {
	// Text is visible assistant output, already concatenated.
	Text string
	// Thinking is reasoning output, which agents mark separately.
	Thinking string
	// Fragment says Text is one piece of a longer run of output, not whole
	// lines.
	Fragment bool
	// FragmentThinking says the same of Thinking.
	FragmentThinking bool
	// Usage is any token counters found on the line. A counter the line did
	// not carry stays at zero, which is also what a zero counter reports:
	// "none found" and "found, and it was nothing" are the same answer here.
	// The caller also treats zero as unknown (runner's pick maps it onto
	// agent.Usage's -1), though that is not the whole story: a line carrying
	// only a thinking counter still reports output zero, and merging such a
	// line field-wise with maxUsage keeps the earlier output while taking the
	// thinking.
	Usage Usage
}

// Usage holds token counters found on one line. Agents report a mix of
// per-message and cumulative values; the caller decides which to trust by
// taking the maximum it has seen.
type Usage struct {
	Output   int
	Thinking int
	Total    int
}

// Keys recognized as token counters, mapped onto the fields above. These are
// the names used by the Anthropic, OpenAI, and Gemini shaped APIs, which every
// supported agent's output follows in one dialect or another. "output" among
// the output keys matches an agent that reports a bare `output` count; a
// string value under any counter key is not a count (see extractObject).
//
// The sets are switches, not maps: Parse runs once per output line and
// consults them per key, and a string switch compares length and bytes
// instead of hashing per key. Any speed claim for this shape needs an
// interleaved benchstat run in the shipped mode (make bench) naming
// base, hardware and noise floor; BenchmarkParseMetadata, which pays
// the lookup 1000 times per parse, is the workload that would show a
// lookup-cost difference, while BenchmarkParse's short line is
// decoder-dominated. TestFoldHelpersMatchStdlib pins every alias
// against the stdlib form, so the switch cannot silently drop one.
func outputKey(k string) bool {
	switch k {
	case "output_tokens", "outputtokens", "completion_tokens", "completiontokens",
		"candidatestokencount", "output", "outputtokencount":
		return true
	}
	return false
}

func thinkingKey(k string) bool {
	switch k {
	case "thinking_tokens", "thinkingtokens", "reasoning_tokens", "reasoning_output_tokens",
		"thoughtstokencount", "reasoningtokens", "reasoning", "thinking":
		return true
	}
	return false
}

func totalKey(k string) bool {
	switch k {
	case "total_tokens", "totaltokens", "totaltokencount":
		return true
	}
	return false
}

// textKey reports whether a string value under k is visible assistant text.
func textKey(k string) bool {
	switch k {
	case "text", "content", "delta", "message":
		return true
	}
	return false
}

// containsThinkingWord reports whether s names a reasoning stream:
// 'thinking' or 'reasoning', already lower-cased by lowerKey. One scan
// when 'thinking' hits (the common name); two only on a miss.
func containsThinkingWord(s string) bool {
	return strings.Contains(s, "thinking") || strings.Contains(s, "reasoning")
}

// thinkingTextKey reports whether a string value under k is reasoning output.
func thinkingTextKey(k string) bool {
	switch k {
	case "thinking", "reasoning", "thought", "reasoning_content":
		return true
	}
	return false
}

// Parse reads one line of an agent's JSON stream. ok is false when the line is
// not JSON at all, which is how a caller knows to treat it as plain text.
//
// This runs once per output line, so nothing here copies the line: TrimSpace
// slices it, and the decoder reads that slice in place. The strings it hands
// back are the only allocations, as they were before.
func Parse(line []byte) (Event, bool) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Event{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var ev Event
	var text, thinking strings.Builder
	if err := extractValue(dec, &ev, &text, &thinking, 0, false); err != nil {
		return Event{}, false
	}
	// Trailing bytes after the value mean the line is not one JSON document,
	// which is the answer json.Unmarshal gave for the same input.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Event{}, false
	}
	ev.Text, ev.Thinking = text.String(), thinking.String()
	if !ev.Fragment {
		ev.Text = strings.TrimRight(ev.Text, "\n")
	}
	if !ev.FragmentThinking {
		ev.Thinking = strings.TrimRight(ev.Thinking, "\n")
	}
	return ev, true
}

// errNotJSON marks input the decoder reached but cannot be a JSON value. It
// never escapes extractValue, which reports the same "not JSON" the caller
// already handles by falling back to text.
var errNotJSON = errors.New("not a JSON value")

// maxDepth bounds the walk. Agent envelopes nest a few levels; anything deeper
// is a tool result payload, whose contents are not this package's business.
const maxDepth = 8

// extractValue reads one JSON value and picks up text and usage as it goes.
// Keys arrive in the order the agent wrote them, so sibling text fields
// concatenate the way they were emitted rather than in a randomized map order.
func extractValue(dec *json.Decoder, ev *Event, text, thinking *strings.Builder, depth int, inThinking bool) error {
	if depth > maxDepth {
		return skipValue(dec)
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	return extractFrom(dec, tok, ev, text, thinking, depth, inThinking)
}

func extractFrom(dec *json.Decoder, tok json.Token, ev *Event, text, thinking *strings.Builder, depth int, inThinking bool) error {
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return nil // string, float64, bool, or nil: not content on its own
	}
	if depth > maxDepth {
		return skipRest(dec, delim)
	}
	switch delim {
	case '{':
		return extractObject(dec, ev, text, thinking, depth, inThinking)
	case '[':
		for dec.More() {
			if err := extractValue(dec, ev, text, thinking, depth+1, inThinking); err != nil {
				return err
			}
		}
		_, err := dec.Token() // the closing bracket
		return err
	}
	return errNotJSON // a closing delimiter where a value belongs
}

// objField is one object member held until the object's type is known, so a
// reasoning block whose "type" arrives after its "text" still classifies the
// text as thinking. Nested containers are extracted as they close, then
// promoted if this object turns out to be a reasoning block.
type objField struct {
	key      string
	str      string
	hasStr   bool
	nested   bool
	text     string
	thinking string
}

func extractObject(dec *json.Decoder, ev *Event, text, thinking *strings.Builder, depth int, inThinking bool) error {
	var fieldsArr [8]objField
	fields := fieldsArr[:0]
	var typeStr, kindStr, role string
	var local Event
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			return errNotJSON
		}
		lower := lowerKey(key)
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if delim, isDelim := tok.(json.Delim); isDelim {
			var nested Event
			var nText, nThink strings.Builder
			if err := extractFrom(dec, delim, &nested, &nText, &nThink, depth+1, inThinking); err != nil {
				return err
			}
			ev.Fragment = ev.Fragment || nested.Fragment
			ev.FragmentThinking = ev.FragmentThinking || nested.FragmentThinking
			if nText.Len() > 0 || nThink.Len() > 0 {
				fields = append(fields, objField{
					key: lower, nested: true,
					text: nText.String(), thinking: nThink.String(),
				})
			}
			local.Usage.Output = max(local.Usage.Output, nested.Usage.Output)
			local.Usage.Thinking = max(local.Usage.Thinking, nested.Usage.Thinking)
			local.Usage.Total = max(local.Usage.Total, nested.Usage.Total)
			continue
		}
		switch v := tok.(type) {
		case string:
			if lower == "type" {
				typeStr = lowerKey(v)
			}
			// A delta stream says what each delta is in a kind field, which
			// is read the way a block's type is.
			if lower == "kind" {
				kindStr = lowerKey(v)
			}
			if lower == "role" {
				role = lowerKey(v)
			}
			// Only text and thinking keys enter fields, so a counter
			// key arriving as a string is no count and needs no drop
			// case at emit time.
			if textKey(lower) || thinkingTextKey(lower) {
				fields = append(fields, objField{key: lower, str: v, hasStr: true})
			}
		case float64:
			if n, ok := asInt(v); ok {
				assign(&local, lower, n)
			}
		}
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return err
	}

	if loweredStatus(role, typeStr, kindStr) {
		return nil
	}
	ev.Usage.Output = max(ev.Usage.Output, local.Usage.Output)
	ev.Usage.Thinking = max(ev.Usage.Thinking, local.Usage.Thinking)
	ev.Usage.Total = max(ev.Usage.Total, local.Usage.Total)

	// typeStr and kindStr arrive already lowered by lowerKey, so the
	// scans below are plain substring and prefix tests, not folds.
	// Short-circuit on inThinking (already true for nested reasoning
	// payloads) and check each string once: 'thinking' before
	// 'reasoning', so a short-circuit miss still costs one scan sweep.
	thinkingHere := inThinking || containsThinkingWord(typeStr) || containsThinkingWord(kindStr)
	kindDelta := strings.HasSuffix(kindStr, "_delta")
	for _, f := range fields {
		switch {
		case f.hasStr && thinkingTextKey(f.key):
			appendText(thinking, f.str)
		case f.hasStr && textKey(f.key):
			if thinkingHere {
				appendText(thinking, f.str)
				ev.FragmentThinking = ev.FragmentThinking || kindDelta
			} else {
				appendText(text, f.str)
				ev.Fragment = ev.Fragment || kindDelta
			}
		case f.nested:
			if thinkingHere && !inThinking {
				appendText(thinking, f.text)
			} else {
				appendText(text, f.text)
			}
			appendText(thinking, f.thinking)
		}
	}
	if thinkingHere {
		// All this object contributed is reasoning, so none of it is a piece
		// of a visible line, whatever a nested object called itself.
		ev.Fragment = false
	}
	return nil
}

// lowerKey folds key to lowercase without allocating when it is already
// lowercase, which almost every agent key is. strings.ToLower allocated a
// fresh string per upper-case key, and nearly every key only needed the
// comparison, so the hot path reads the key itself when it is already
// folded. TestLowerKeyMatchesToLower pins this fold against
// strings.ToLower, including the non-ASCII shapes.
func lowerKey(key string) string {
	for i := 0; i < len(key); i++ {
		// Non-ASCII folds the Unicode way (Kelvin sign, dotted I), which
		// only strings.ToLower knows; agent keys are ASCII, so this is
		// the rare path. It is checked before the ASCII fast path runs
		// to completion: an uppercase ASCII letter ahead of a non-ASCII
		// byte ("AÄ") takes the copy path below, which folds ASCII
		// only, so the scan must not stop at that first uppercase.
		if key[i] >= utf8.RuneSelf {
			return strings.ToLower(key)
		}
		if c := key[i]; c >= 'A' && c <= 'Z' {
			b := []byte(key)
			for ; i < len(b); i++ {
				if b[i] >= utf8.RuneSelf {
					return strings.ToLower(key)
				}
				if c = b[i]; c >= 'A' && c <= 'Z' {
					b[i] = c + ('a' - 'A')
				}
			}
			return string(b)
		}
	}
	return key
}

func typeIsThinking(t string) bool {
	if !isASCII(t) {
		t = strings.ToLower(t)
		return strings.Contains(t, "thinking") || strings.Contains(t, "reasoning")
	}
	return containsFold(t, "thinking") || containsFold(t, "reasoning")
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// containsFold reports whether needle (already lower-case ASCII) occurs in s
// under ASCII case folding, without allocating a lowered copy of s. Callers
// only pass ASCII s (see typeIsThinking), so an ASCII fold matches
// strings.ToLower byte for byte.
func containsFold(s, needle string) bool {
	if len(needle) > len(s) {
		return false
	}
	for i := 0; i+len(needle) <= len(s); i++ {
		if matchFoldAt(s[i:], needle) {
			return true
		}
	}
	return false
}

func matchFoldAt(s, needle string) bool {
	for j := range needle {
		c := s[j]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != needle[j] {
			return false
		}
	}
	return true
}

func hasSuffixFold(s, suffix string) bool {
	if !isASCII(s) {
		return strings.HasSuffix(strings.ToLower(s), suffix)
	}
	return len(s) >= len(suffix) && matchFoldAt(s[len(s)-len(suffix):], suffix)
}

// isStatusRecord names the records of a delta stream that report what
// happened rather than repeat what the model said: a tool call and its result
// (a kind starting with tool_, and the tool update that re-sends the call's
// input or the tool's output, both carrying file contents under an ordinary
// text key), and the session update that summarizes a step by repeating the
// text the deltas already delivered. Like a tool or user block, none of them
// contributes text or usage.
func isStatusRecord(typeStr, kindStr string) bool {
	// Callers pass lowerKey results, so the prefix test needs no fold;
	// EqualFold stays for the two dotted names either way. extractObject's
	// gate is loweredStatus, which inlines these lowered tests.
	return strings.HasPrefix(kindStr, "tool_") || strings.EqualFold(typeStr, "tool.updated") || strings.EqualFold(typeStr, "session.updated")
}

// loweredStatus is extractObject's status gate on values lowerKey already
// folded. Plain == and HasPrefix are the EqualFold tests verbatim while
// every value is ASCII; a non-ASCII value keeps the EqualFold form, since
// Unicode folding (long s fold-equals s, which ToLower leaves alone) can
// reach a match plain == cannot. TestFoldHelpersMatchStdlib pins
// isStatusRecord on the lowered forms; the gate here adds role.
func loweredStatus(role, typeStr, kindStr string) bool {
	if isASCII(role) && isASCII(typeStr) && isASCII(kindStr) {
		return role == "tool" || role == "user" || typeStr == "user" ||
			typeStr == "tool_use" || typeStr == "tool_result" ||
			strings.HasPrefix(kindStr, "tool_") || typeStr == "tool.updated" || typeStr == "session.updated"
	}
	return strings.EqualFold(role, "tool") || strings.EqualFold(role, "user") || strings.EqualFold(typeStr, "user") ||
		strings.EqualFold(typeStr, "tool_use") || strings.EqualFold(typeStr, "tool_result") || isStatusRecord(typeStr, kindStr)
}

func hasPrefixFold(s, prefix string) bool {
	if !isASCII(s) {
		return strings.HasPrefix(strings.ToLower(s), prefix)
	}
	return len(s) >= len(prefix) && matchFoldAt(s[:len(prefix)], prefix)
}

// skipValue consumes one value without extracting, counting delimiters
// rather than recursing: what it is called on is arbitrarily deep by
// definition, so it must not add a stack frame per level. The decoder's
// input is the line, so Token eventually EOFs; a closer with no matching
// opener is not a value, the same answer extractValue gives at shallower
// depths.
func skipValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); ok {
		return skipRest(dec, d)
	}
	return nil
}

func skipRest(dec *json.Decoder, first json.Delim) error {
	if first != '{' && first != '[' {
		return errNotJSON
	}
	open := 1
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := tok.(json.Delim)
		if !ok {
			continue
		}
		if d == '{' || d == '[' {
			open++
		} else {
			open--
		}
		if open == 0 {
			return nil
		}
	}
}

// assign records a counter, keeping the largest value seen for that field on
// this line: agents sometimes repeat a total in a nested summary.
func assign(ev *Event, lower string, n int) {
	switch {
	case thinkingKey(lower):
		ev.Usage.Thinking = max(ev.Usage.Thinking, n)
	case outputKey(lower):
		ev.Usage.Output = max(ev.Usage.Output, n)
	case totalKey(lower):
		ev.Usage.Total = max(ev.Usage.Total, n)
	}
}

func appendText(into *strings.Builder, s string) {
	if s == "" {
		return
	}
	if into.Len() > 0 {
		into.WriteString("\n")
	}
	into.WriteString(s)
}

// maxPlausible is the largest token counter accepted, the same trillion-token
// cap agent.ParseUsage uses. A 2^62 counter fits in int and then overflows
// the run total when two of them are added, or wraps 100*thinking/tokens to
// a negative percentage. No review generates that many tokens. It is an
// int64 so the constant fits every word size: as a plain 1<<40 in a float
// comparison it still compiles on 32-bit, but maxPlausibleValue below is
// the bound as a value, because int(constant) is rejected there even in a
// dead branch. The cap callers can hold is maxInt64 where int is narrower.
const maxPlausible int64 = 1 << 40

// maxInt64 is math.MaxInt widened once, so bound comparisons stay value
// comparisons on every word size.
var maxInt64 int64 = math.MaxInt

// maxPlausibleValue is the bound as a value: int(constant) is a constant
// conversion the compiler rejects on a 32-bit target even in a dead branch,
// where converting the variable is a defined value conversion. Where int
// never reaches the bound the accepted cap is MaxInt, which is the same
// refusal: nothing past it is a counter a 32-bit int could hold anyway.
var maxPlausibleValue int64 = maxPlausible

func plausibleMax() int {
	if maxInt64 >= maxPlausible {
		return int(maxPlausibleValue)
	}
	return math.MaxInt
}

// asInt converts a decoded JSON number to a token count, or reports that it
// is not one. The decoder runs without UseNumber, so a float64 is the only
// numeric type that reaches here.
//
// The conversion is only defined within the range of int, and out-of-range
// results differ by platform (amd64 gives the minimum, arm64 saturates to the
// maximum), so a counter outside that range is reported as nothing rather than
// as a platform-dependent lie. MaxInt sits beside maxPlausible because a
// 32-bit int fills first. A fractional count would otherwise truncate
// (1.9 -> 1). !(n >= 1) is what rejects NaN: n < 1 does not.
func asInt(v any) (int, bool) {
	n, ok := v.(float64)
	if !ok || !(n >= 1) || n != math.Trunc(n) || n > float64(maxPlausible) || n > float64(math.MaxInt) {
		return 0, false
	}
	return int(n), true
}

// Decoder reads a stream one record at a time and hands back whole lines.
//
// A stream may deliver its text or its reasoning a few tokens per record, with
// one line spanning several: a short prompt has produced 727 reasoning
// records. Emitted per record, the feed shows a single word on every line,
// and the readers of the answer's text anchor on line starts. A fragment is
// held until a line break completes a line, or until the run of fragments of
// its kind ends: the next record that is not a fragment of it, or Flush. The
// two kinds are held apart, since reasoning and text alternate within a turn.
// Records that are not fragments pass through unchanged. The zero value is
// ready to use, and one Decoder belongs to one stream. mu serializes Parse
// and Flush so two goroutines feeding one stream cannot tear a held line.
type Decoder struct {
	mu             sync.Mutex
	text, thinking held
}

// held is the unfinished line of one kind of output.
type held struct {
	pending strings.Builder
}

const maxFragmentLine = 4 << 20

// take emits complete lines and splits oversized lines at rune boundaries.
// Scan only incoming bytes so a long line made of tiny deltas stays linear.
func (h *held) take(fragment string) string {
	var out strings.Builder
	for fragment != "" {
		room := maxFragmentLine - h.pending.Len()
		n := min(room, len(fragment))
		if i := strings.IndexByte(fragment[:n], '\n'); i >= 0 {
			out.WriteString(h.rest())
			out.WriteString(fragment[:i+1])
			fragment = fragment[i+1:]
			continue
		}
		if n == len(fragment) {
			h.pending.WriteString(fragment)
			break
		}
		for n > 0 && !utf8.RuneStart(fragment[n]) {
			n--
		}
		out.WriteString(h.rest())
		out.WriteString(fragment[:n])
		fragment = fragment[n:]
		if after, ok := strings.CutPrefix(fragment, "\n"); ok {
			fragment = after
		}
		out.WriteByte('\n')
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// rest hands over the unfinished line and holds nothing after.
func (h *held) rest() string {
	s := h.pending.String()
	h.pending.Reset()
	return s
}

func joinLines(head, tail string) string {
	switch {
	case head == "":
		return tail
	case tail == "":
		return head
	}
	return head + "\n" + tail
}

// ParseString is Parse for a line the caller already holds as a string, as
// the output pump does: converting it to []byte copied every streamed line
// once before the decoder read it. The string view is borrowed only for the
// call, which copies what it keeps into the returned Event's strings, so the
// caller may reuse or drop its line immediately.
func (d *Decoder) ParseString(line string) (Event, bool) {
	if len(line) == 0 {
		return Event{}, false
	}
	return d.Parse(unsafe.Slice(unsafe.StringData(line), len(line)))
}

// Parse reads one record. ok is false when the line is not JSON at all, which
// is how a caller knows to treat it as plain text.
func (d *Decoder) Parse(line []byte) (Event, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ev, ok := Parse(line)
	if !ok {
		return Event{}, false
	}
	// A fragment is one piece of its own kind. The other kind, if held, is a
	// whole line now: the two never share a line.
	switch {
	case ev.Fragment:
		ev.Text = d.text.take(ev.Text)
		ev.Thinking = joinLines(d.thinking.rest(), ev.Thinking)
	case ev.FragmentThinking:
		ev.Thinking = d.thinking.take(ev.Thinking)
		ev.Text = joinLines(d.text.rest(), ev.Text)
	default:
		ev.Text = joinLines(d.text.rest(), ev.Text)
		ev.Thinking = joinLines(d.thinking.rest(), ev.Thinking)
	}
	return ev, true
}

// Flush hands over the lines a stream left unfinished at its end. A second
// Flush hands over nothing.
func (d *Decoder) Flush() Event {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Event{Text: d.text.rest(), Thinking: d.thinking.rest()}
}
