// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unsafe"
)

type billingReport struct {
	Attempted     bool
	USD           *int64
	Input, Output int64
	Known         bool
}

// Only terminal envelopes describe a whole turn. Interim token counters can
// be per-message and assistant or tool text can quote usage from other runs.
type streamBilling struct {
	final, turn    billingReport
	results, turns int
}

func (b *streamBilling) read(tool, line string) {
	if !mightBeTerminalEnvelope(line) {
		return
	}
	b.parse(tool, []byte(line))
}

func (b *streamBilling) readBytes(tool string, line []byte) {
	if !mightBeTerminalEnvelopeBytes(line) {
		return
	}
	b.parse(tool, line)
}

func (b *streamBilling) parse(tool string, line []byte) {
	var event struct {
		Type     string          `json:"type"`
		USD      json.RawMessage `json:"total_cost_usd"`
		Usage    json.RawMessage `json:"usage"`
		Metadata json.RawMessage `json:"usageMetadata"`
		Payload  struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	raw := event.Usage
	if len(raw) == 0 {
		raw = event.Payload.Usage
	}
	gemini := len(raw) == 0 && len(event.Metadata) > 0
	if gemini {
		raw = event.Metadata
	}
	switch event.Type {
	case "result":
		b.results++
		b.final = tokenBilling(raw, tool == "claude", false, gemini)
		b.final.USD = measuredCost(event.USD)
	case "turn.completed":
		b.turns++
		b.turn = tokenBilling(raw, false, false, gemini)
	}
}

// mightBeTerminalEnvelope rejects prose and non-terminal JSON lines before
// copying into []byte and calling json.Unmarshal, while accepting any JSON
// object carrying a "type" key (case-insensitively, with optional JSON
// whitespace around ':') whose value is "result" or "turn.completed".
func mightBeTerminalEnvelope(line string) bool {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == '\r' || line[i] == '\n') {
		i++
	}
	if i >= len(line) || line[i] != '{' {
		return false
	}
	return hasTypeValue(line[i:])
}

func mightBeTerminalEnvelopeBytes(line []byte) bool {
	if len(line) == 0 {
		return false
	}
	return mightBeTerminalEnvelope(unsafe.String(unsafe.SliceData(line), len(line)))
}

// hasTypeValue reports whether line holds "result" or "turn.completed" as the
// value of a "type" key (case-insensitively, with optional JSON whitespace
// around ':').
func hasTypeValue(line string) bool {
	const space, key = " \t\r\n", `"type"`
	const valResult, valTurn = `"result"`, `"turn.completed"`
	for off := 0; off < len(line); {
		colon := strings.IndexByte(line[off:], ':')
		if colon < 0 {
			return false
		}
		colon += off
		head := strings.TrimRight(line[:colon], space)
		if n := len(head) - len(key); n >= 0 && head[n] == '"' && head[len(head)-1] == '"' && strings.EqualFold(head[n:], key) {
			tail := strings.TrimLeft(line[colon+1:], space)
			if strings.HasPrefix(tail, valResult) || strings.HasPrefix(tail, valTurn) {
				return true
			}
		}
		off = colon + 1
	}
	return false
}

func (b streamBilling) report() billingReport {
	if b.results == 1 && (b.final.USD != nil || b.final.Known) {
		return b.final
	}
	if b.results <= 1 && b.turns == 1 {
		return b.turn
	}
	return billingReport{}
}

// Measured USD is converted exactly before rounding up to nanodollars.
func measuredCost(raw json.RawMessage) *int64 {
	if len(raw) == 0 || len(raw) > 64 || raw[0] < '0' || raw[0] > '9' {
		return nil
	}
	amount := string(raw)
	if i := strings.IndexAny(amount, "eE"); i >= 0 {
		exponent := amount[i+1:]
		n, err := strconv.Atoi(exponent)
		if err != nil || n < -100 || n > 100 {
			// A JSON number can name an exponent far larger than an int.
			if strings.Trim(amount[:i], "0.") == "" {
				return new(int64(0))
			}
			if strings.HasPrefix(exponent, "-") {
				return new(int64(1))
			}
			return new(int64(math.MaxInt64))
		}
	}
	var usd big.Rat
	if _, ok := usd.SetString(amount); !ok {
		return nil
	}
	usd.Mul(&usd, big.NewRat(nanosPerDollar, 1))
	var nanos, remainder big.Int
	nanos.QuoRem(usd.Num(), usd.Denom(), &remainder)
	if remainder.Sign() > 0 {
		nanos.Add(&nanos, big.NewInt(1))
	}
	if !nanos.IsInt64() {
		return new(int64(math.MaxInt64))
	}
	return new(nanos.Int64())
}

// Anthropic input excludes separately stated cache reads and writes. The
// inclusive cached-input fields in other envelopes are checked as subsets.
func tokenBilling(raw json.RawMessage, anthropic, acp, gemini bool) billingReport {
	var u struct {
		Input, Output, Total *int64
		InputSnake           *int64 `json:"input_tokens"`
		OutputSnake          *int64 `json:"output_tokens"`
		TotalSnake           *int64 `json:"total_tokens"`
		InputCamel           *int64 `json:"inputTokens"`
		OutputCamel          *int64 `json:"outputTokens"`
		TotalCamel           *int64 `json:"totalTokens"`
		CachedCamel          *int64 `json:"cachedInputTokens"`
		Cached               *int64 `json:"cached_input_tokens"`
		CacheRead            *int64 `json:"cache_read_input_tokens"`
		CacheWrite           *int64 `json:"cache_creation_input_tokens"`
		InputDetails         struct {
			Cached *int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		Thoughts       *int64 `json:"thoughtTokens"`
		Prompt         *int64 `json:"promptTokenCount"`
		Candidates     *int64 `json:"candidatesTokenCount"`
		GeminiTotal    *int64 `json:"totalTokenCount"`
		GeminiCache    *int64 `json:"cachedContentTokenCount"`
		GeminiTools    *int64 `json:"toolUsePromptTokenCount"`
		GeminiThoughts *int64 `json:"thoughtsTokenCount"`
	}
	if json.Unmarshal(raw, &u) != nil {
		return billingReport{}
	}
	var in, out, total, cached, read, write, thought, tools *int64
	switch {
	case gemini:
		in, out, total, cached, thought, tools = u.Prompt, u.Candidates, u.GeminiTotal, u.GeminiCache, u.GeminiThoughts, u.GeminiTools
	case acp || u.InputCamel != nil || u.OutputCamel != nil:
		in, out, total, cached = u.InputCamel, u.OutputCamel, u.TotalCamel, u.CachedCamel
		if acp {
			thought = u.Thoughts
		}
	case u.InputSnake != nil || u.OutputSnake != nil:
		in, out, total, cached = u.InputSnake, u.OutputSnake, u.TotalSnake, u.Cached
		if u.InputDetails.Cached != nil {
			if cached != nil && *cached != *u.InputDetails.Cached {
				return billingReport{}
			}
			cached = u.InputDetails.Cached
		}
		read, write = u.CacheRead, u.CacheWrite
		if !anthropic && (read != nil || write != nil) {
			return billingReport{}
		}
	default:
		in, out, total = u.Input, u.Output, u.Total
	}
	if in == nil || out == nil {
		return billingReport{}
	}
	for _, n := range []*int64{in, out, total, cached, read, write, thought, tools} {
		if n != nil && (*n < 0 || *n > maxPlausibleTotal) {
			return billingReport{}
		}
	}
	if cached != nil && *cached > *in {
		return billingReport{}
	}
	input := *in + billingCount(read) + billingCount(write) + billingCount(tools)
	output := *out + billingCount(thought)
	if acp && thought != nil && *thought > 0 {
		if total == nil {
			return billingReport{}
		}
		if *total == input+*out && *thought <= *out {
			output = *out
		}
	}
	if total != nil && *total != input+output {
		return billingReport{}
	}
	return billingReport{Input: input, Output: output, Known: true}
}

func billingCount(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}
