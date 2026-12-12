// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
)

func TestCostTerminalCounters(t *testing.T) {
	for _, tc := range []struct {
		name, tool, line string
		in, out          int64
		known            bool
	}{
		{"exclusive cache", "claude", `{"type":"result","usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":30,"cache_creation_input_tokens":40}}`, 80, 20, true},
		{"inclusive cache", "codex", `{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":90,"output_tokens":20,"reasoning_tokens":10}}`, 100, 20, true},
		{"inclusive details", "codex", `{"type":"result","usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":90},"output_tokens":20}}`, 100, 20, true},
		{"explicit zero", "claude", `{"type":"result","usage":{"input_tokens":0,"output_tokens":0}}`, 0, 0, true},
		{"output only", "codex", `{"type":"turn.completed","usage":{"output_tokens":20,"total_tokens":25}}`, 0, 0, false},
		{"inconsistent total", "codex", `{"type":"turn.completed","usage":{"input_tokens":40,"output_tokens":20,"total_tokens":25}}`, 0, 0, false},
		{"invalid cache", "codex", `{"type":"turn.completed","usage":{"input_tokens":20,"cached_input_tokens":90,"output_tokens":20}}`, 0, 0, false},
		{"negative", "claude", `{"type":"result","usage":{"input_tokens":-1,"output_tokens":20}}`, 0, 0, false},
		{"overflow", "claude", `{"type":"result","usage":{"input_tokens":1125899906842624,"output_tokens":20}}`, 0, 0, false},
		{"untrusted nested counters", "claude", `{"type":"assistant","message":{"type":"result","total_cost_usd":10,"usage":{"input_tokens":90,"output_tokens":20}}}`, 0, 0, false},
		{"interim metadata", "gemini", `{"type":"assistant","usageMetadata":{"promptTokenCount":40,"candidatesTokenCount":20}}`, 0, 0, false},
		{"terminal metadata", "gemini", `{"type":"result","usageMetadata":{"promptTokenCount":40,"cachedContentTokenCount":30,"candidatesTokenCount":20,"thoughtsTokenCount":5,"toolUsePromptTokenCount":10,"totalTokenCount":75}}`, 50, 25, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stream streamBilling
			stream.read(tc.tool, tc.line)
			got := stream.report()
			if got.Known != tc.known || got.Input != tc.in || got.Output != tc.out || got.USD != nil {
				t.Fatalf("billing = %+v", got)
			}
		})
	}
	usage := tokenBilling(json.RawMessage(`{"inputTokens":100,"outputTokens":40,"thoughtTokens":7,"totalTokens":147}`), false, true, false)
	if !usage.Known || usage.Input != 100 || usage.Output != 47 {
		t.Fatalf("ACP usage = %+v", usage)
	}
}

// The key cap is in code points: a 206-rune key spelled with three-byte
// characters is 606 bytes, and a byte count refused it though the limit
// admits 512 characters.
func TestValidCostKeyCountsCodePoints(t *testing.T) {
	if key := strings.Repeat("界", 200) + ":model"; !validCostKey(key) {
		t.Error("206-rune key refused")
	}
	if key := strings.Repeat("界", 600) + ":model"; validCostKey(key) {
		t.Error("606-rune key admitted past the 512 code-point cap")
	}
}

// Cost rows are read in the settings tab, so they order by collation like
// every other reader-facing name list: byte order put "Zebra" ahead of
// "apple" and every non-ASCII key after every ASCII one.
func TestCostRowsOrderByCollation(t *testing.T) {
	s := &liveSettings{costRates: map[string]costRate{
		"Zebra:model":     {Mode: "flat"},
		"apple:model":     {Mode: "flat"},
		"\u00c4hre:model": {Mode: "flat"},
	}}
	rows := s.costRows(nil)
	if len(rows) != 3 {
		t.Fatalf("costRows = %d rows, want 3", len(rows))
	}
	got := []string{rows[0].ID, rows[1].ID, rows[2].ID}
	want := []string{"cost-rate:\u00c4hre:model", "cost-rate:apple:model", "cost-rate:Zebra:model"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("costRows order = %v, want %v", got, want)
		}
	}
}

func TestCostQuoteValidationAndOverflow(t *testing.T) {
	for _, value := range []string{"flat:-0.1", "flat:NaN", "flat:1e-3", "flat:9223372036.854775808", "tokens:1", "tokens:1,2,3", "tokens:,0", "tokens:0,0.0000000001"} {
		if _, ok := parseCostRate(value); ok {
			t.Errorf("accepted %q", value)
		}
	}
	q, ok := parseCostRate("tokens:9223372036.854775807,9223372036.854775807")
	if !ok || q.estimate(maxPlausibleTotal, maxPlausibleTotal, 1) != math.MaxInt64 {
		t.Fatalf("overflow quote = %+v", q)
	}
	for _, raw := range []string{"0.07", "7e-2", "0.070000000000"} {
		if got := measuredCost(json.RawMessage(raw)); got == nil || *got != 70_000_000 {
			t.Fatalf("measured cost %q = %v", raw, got)
		}
	}
	if got := measuredCost(json.RawMessage("1e99999999")); got == nil || *got != math.MaxInt64 {
		t.Fatalf("oversized provider charge = %v", got)
	}
	if got := measuredCost(json.RawMessage("0.00000000001")); got == nil || *got != 1 {
		t.Fatalf("positive sub-nanodollar charge = %v", got)
	}
}

func TestCostHistoryRepricesAndSurvivesHandoffAndReset(t *testing.T) {
	r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude", Model: "model"}}}}
	key := "claude:model"
	action := costRatePrefix + key
	r.recordBilling(key, billingReport{Input: 500_000, Output: 100_000, Known: true})
	r.recordBilling(key, billingReport{})
	r.recordBilling(key, billingReport{USD: new(int64(50_000_000))})
	applySetting(t, r, "cost-budget", "5")
	if why := r.costBudgetStop(); why != "Cost (unpriced attempts)" {
		t.Fatalf("unknown stop = %q", why)
	}
	if _, err := r.ExportControls(); err == nil {
		t.Fatal("export lost cost policy")
	}

	encoded, err := json.Marshal(r.settingsHandoff())
	if err != nil {
		t.Fatal(err)
	}
	var handoff settingsHandoff
	if err := json.Unmarshal(encoded, &handoff); err != nil {
		t.Fatal(err)
	}
	next := &Runner{cfg: r.cfg}
	next.restoreSettings(ControlHandoff{Settings: handoff})
	applySetting(t, next, action, "tokens:2,5")
	h := next.settingsHandoff()
	if h.EstimatedCost != 1_500_000_000 || h.EstimatedReports != 1 || h.Unpriced[key].Missing != 1 {
		t.Fatalf("after token quote: %+v", h)
	}
	applySetting(t, next, action, "flat:0.75")
	if why := next.costBudgetStop(); why != "" {
		t.Fatalf("price recovery left budget blocked: %q", why)
	}
	next.recordBilling("codex", billingReport{})
	applySetting(t, next, "reset", "")
	h = next.settingsHandoff()
	if h.Cost != 50_000_000 || h.CostReports != 1 || h.EstimatedCost != 2_250_000_000 ||
		h.EstimatedReports != 2 || len(h.Unpriced) != 1 || h.Unpriced["codex"].Missing != 1 ||
		h.CostRates[key].String() != "flat:0.75" || h.Limits != nil {
		t.Fatalf("reset changed cost history or rates: %+v", h)
	}
	if _, err := next.ExportControls(); err == nil || !strings.Contains(err.Error(), "cost rates") {
		t.Fatal("export lost the rate preserved by reset")
	}
	applySetting(t, next, action, "off")
	if _, err := next.ExportControls(); err != nil {
		t.Fatalf("export still blocked by history after clearing the rate: %v", err)
	}
}

func TestCostBudgetStopsAfterUnpricedReview(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo 'input_tokens: 100, output_tokens: 200'`)
	cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
	cfg.NoSandbox, cfg.Stream = true, true
	r := settingsRunner(t, cfg, NewBus())
	applySetting(t, r, "cost-budget", "10")
	r.Run(t.Context())
	if got := r.Stats().Counts().OK; got != 1 {
		t.Fatalf("review launches = %d", got)
	}
	for _, row := range r.settingRows() {
		if row.ID == "cost-budget" && !strings.Contains(row.Detail, "Dispatch blocked by unpriced attempts") {
			t.Fatalf("cost budget row = %+v", row)
		}
	}
	if h := r.settingsHandoff(); h.Unpriced["claude"].Missing != 1 || h.CostReports+h.EstimatedReports != 0 {
		t.Fatalf("prose usage entered the pricing ledger: %+v", h)
	}
}

func TestCostAccountingOnCommitAndConflictLaunches(t *testing.T) {
	bin := fakeAgent(t, t.TempDir(), "claude", `echo '{"type":"result","total_cost_usd":0.03,"usage":{"input_tokens":900,"output_tokens":900}}'`)
	r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}, Bin: map[string]string{"claude": bin}},
		bus: NewBus(), st: NewStats(NewBus().now(), nil)}
	applySetting(t, r, "cost-rate:claude", "flat:0.25")
	applySetting(t, r, "cost-budget", "0.06")
	for _, route := range []string{"commit", "conflict"} {
		lease, err := r.acquireAgent(t.Context(), route, nil, "", false)
		if err != nil {
			t.Fatalf("%s: %v", route, err)
		}
		pr, stopped := r.boundedLaunch(t.Context(), &lease, route, procOpts{Tool: "claude", Stream: true, NoSandbox: true, Argv: []string{bin}})
		if pr.Err != nil || pr.ExitCode != 0 || stopped {
			t.Fatalf("%s: %+v (%v)", route, pr, stopped)
		}
	}
	if h := r.settingsHandoff(); h.Cost != 60_000_000 || h.CostReports != 2 || h.EstimatedReports != 0 {
		t.Fatalf("actual costs did not take precedence: %+v", h)
	}
	if _, err := r.acquireAgent(t.Context(), "commit", nil, "", false); err == nil {
		t.Fatal("cleanup launched after reaching cost budget")
	}
}

func TestCostTokenEstimateDrivesReviewBudget(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo '{"type":"result","usage":{"input_tokens":100000,"cache_read_input_tokens":400000,"output_tokens":100000}}'`)
	cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
	cfg.NoSandbox, cfg.Stream = true, true
	r := settingsRunner(t, cfg, NewBus())
	applySetting(t, r, "cost-rate:claude", "tokens:2,5")
	applySetting(t, r, "cost-budget", "1.5")
	r.Run(t.Context())
	if got := r.Stats().Counts().OK; got != 1 {
		t.Fatalf("review launches = %d", got)
	}
	if h := r.settingsHandoff(); h.EstimatedCost != 1_500_000_000 || h.EstimatedReports != 1 || h.CostReports != 0 {
		t.Fatalf("cost budget did not use the cache-inclusive estimate: %+v", h)
	}
}

func TestCostFlatQuoteWorksWithoutTokens(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "true")
	cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
	cfg.NoSandbox = true
	r := settingsRunner(t, cfg, NewBus())
	applySetting(t, r, "cost-rate:claude", "flat:0.25")
	applySetting(t, r, "cost-budget", "0.5")
	r.Run(t.Context())
	if h := r.settingsHandoff(); h.EstimatedCost != 500_000_000 || h.EstimatedReports != 2 || len(h.Unpriced) > 0 {
		t.Fatalf("flat estimate = %+v", h)
	}
	found := false
	for _, row := range r.settingRows() {
		if row.ID == "cost-rate:claude" {
			found = row.State == "flat:0.25"
		}
	}
	if !found {
		t.Fatal("missing actionable quote row")
	}
}

func TestCostIsPerDirectoryAndTokenBudgetRemainsShared(t *testing.T) {
	shared := &Tokens{}
	a := &Runner{st: NewStats(NewBus().now(), shared)}
	b := &Runner{st: NewStats(NewBus().now(), shared)}
	applySetting(t, a, "cost-budget", "1")
	applySetting(t, b, "cost-budget", "1")
	a.recordBilling("claude", billingReport{})
	if a.budgetExhausted() == "" || b.budgetExhausted() != "" {
		t.Fatal("an unpriced directory affected another cost budget")
	}
	applySetting(t, b, "token-budget", "5")
	a.st.addTokens(5, 0)
	if b.budgetExhausted() != "Token" {
		t.Fatal("token budget no longer sees shared spend")
	}
}

func TestCostACPPromptBilling(t *testing.T) {
	input := strings.Join([]string{
		`{"id":1,"result":{"protocolVersion":1}}`,
		`{"id":2,"result":{"sessionId":"s"}}`,
		`{"id":5,"result":{"stopReason":"end_turn","usage":{"inputTokens":100,"cachedInputTokens":75,"outputTokens":40,"thoughtTokens":7,"totalTokens":147}}}`,
	}, "\n")
	var billed billingReport
	if err := acpSessionWithBilling(strings.NewReader(input), io.Discard, "/work", "review", "", "", "", "",
		true, false, nil, nil, nil, nil, &billed, nil); err != nil {
		t.Fatal(err)
	}
	if !billed.Attempted || !billed.Known || billed.Input != 100 || billed.Output != 47 {
		t.Fatalf("ACP prompt billing = %+v", billed)
	}
	billed = billingReport{}
	blocked := errors.New("unpriced")
	if err := acpSessionWithBilling(strings.NewReader(input), io.Discard, "/work", "review", "", "", "", "",
		true, false, nil, nil, nil, nil, &billed, func() error { return blocked }); !errors.Is(err, blocked) || billed.Attempted {
		t.Fatalf("blocked ACP prompt billed: %+v (%v)", billed, err)
	}
}
