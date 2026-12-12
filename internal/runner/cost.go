// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/normalize"
)

const costRatePrefix = "cost-rate:"

var errCostAdmission = errors.New("cost budget blocks new launches")

// Rates use nanodollars per million tokens, or nanodollars per launch.
type costRate struct {
	Input  int64  `json:"input,omitempty"`
	Output int64  `json:"output,omitempty"`
	Flat   int64  `json:"flat,omitempty"`
	Mode   string `json:"mode"`
}

type unpricedUsage struct {
	Input   int64 `json:"input,omitempty"`
	Output  int64 `json:"output,omitempty"`
	Count   int64 `json:"count,omitempty"`
	Missing int64 `json:"missing,omitempty"`
}

// String renders the rate in the costRatePrefix wire form: tokens:I,O, flat:F, or off.
func (q costRate) String() string {
	switch q.Mode {
	case "tokens":
		return "tokens:" + costString(q.Input) + "," + costString(q.Output)
	case "flat":
		return "flat:" + costString(q.Flat)
	}
	return "off"
}

func (q costRate) valid() bool {
	return q.Mode == "tokens" && q.Input >= 0 && q.Output >= 0 && q.Flat == 0 ||
		q.Mode == "flat" && q.Flat >= 0 && q.Input == 0 && q.Output == 0
}

// parseCostAmount accepts decimal USD with up to nine fractional digits.
// The whole-part bound is on its significant digits: leading zeros spell
// the same value, and the nanodollar ParseInt below already refuses a
// value past the largest int64 however it is spelled.
func parseCostAmount(s string) (int64, bool) {
	whole, frac, dot := strings.Cut(strings.TrimSpace(s), ".")
	if len(strings.TrimLeft(whole, "0")) > 10 || len(frac) > 9 || (whole == "" && frac == "") || (dot && frac == "") {
		return 0, false
	}
	digits := whole + frac + strings.Repeat("0", 9-len(frac))
	for _, c := range digits {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	return n, err == nil
}

func parseCostRate(value string) (costRate, bool) {
	if value == "off" {
		return costRate{}, true
	}
	mode, body, _ := strings.Cut(value, ":")
	switch mode {
	case "tokens":
		input, output, comma := strings.Cut(body, ",")
		i, inputOK := parseCostAmount(input)
		o, outputOK := parseCostAmount(output)
		return costRate{Mode: mode, Input: i, Output: o}, comma && inputOK && outputOK
	case "flat":
		n, ok := parseCostAmount(body)
		return costRate{Mode: mode, Flat: n}, ok
	}
	return costRate{}, false
}

func costKey(spec agent.Spec) string {
	spec.Effort = ""
	return spec.Label()
}

// Settings handoffs can name tools that are unavailable in the successor.
func validCostKey(key string) bool {
	tool, model, pinned := strings.Cut(key, ":")
	// The cap is in code points: a byte count refused a 206-rune key
	// spelled with three-byte characters (606 bytes) that it admits.
	return tool != "" && !strings.ContainsAny(tool, "=<>[]") && (!pinned || model != "") &&
		utf8.RuneCountInString(key) <= 512 && !strings.ContainsAny(key, "@,") && !strings.ContainsFunc(key, func(c rune) bool { return c <= ' ' || c == 127 }) && normalize.Sanitize(key) == key
}

func (r *Runner) settingCostRate(key, value string) error {
	if !validCostKey(key) {
		return errors.New("cost rates require a canonical agent or agent:model ID")
	}
	spec, err := singleAgentSpec(key)
	rate, ok := parseCostRate(strings.TrimSpace(value))
	if !ok {
		return errors.New("expected tokens:INPUT,OUTPUT in USD per million, flat:USD per launch, or off")
	}
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, priced := s.costRates[key]; !priced {
		if _, historical := s.unpriced[key]; !historical && (err != nil || costKey(spec) != key) {
			return errors.New("cost rates require a canonical agent or agent:model ID")
		}
	}
	if rate.Mode == "" {
		delete(s.costRates, key)
		return nil
	}
	if s.costRates == nil {
		s.costRates = make(map[string]costRate)
	}
	s.costRates[key] = rate
	s.pricePending(key, rate)
	return nil
}

// addCost folds a non-negative charge b into accumulator a, saturating
// at MaxInt64. A negative charge is no spend and changes nothing; a
// negative accumulator is no spend either and reads as zero (as the
// count folds read it), or MaxInt64-a overflows negative and the sum
// saturates a hand-seeded ledger to the largest possible spend.
func addCost(a, b int64) int64 {
	if b < 0 {
		return a
	}
	if a < 0 {
		return b
	}
	return a + min(b, math.MaxInt64-a)
}

func (q costRate) estimate(input, output, count int64) int64 {
	var cost, other big.Int
	if q.Mode == "flat" {
		cost.Mul(big.NewInt(count), big.NewInt(q.Flat))
	} else {
		cost.Mul(big.NewInt(input), big.NewInt(q.Input))
		other.Mul(big.NewInt(output), big.NewInt(q.Output))
		cost.Add(&cost, &other)
		// A fractional nanodollar must still count against the budget.
		cost.Add(&cost, big.NewInt(999_999))
		cost.Quo(&cost, big.NewInt(1_000_000))
	}
	if !cost.IsInt64() {
		return math.MaxInt64
	}
	return cost.Int64()
}

func (s *liveSettings) pricePending(key string, rate costRate) {
	usage := s.unpriced[key]
	count := usage.Count
	if rate.Mode == "flat" {
		count = addCost(count, usage.Missing)
		usage.Missing = 0
	}
	s.estimatedCost = addCost(s.estimatedCost, rate.estimate(usage.Input, usage.Output, count))
	s.estimatedReports = addCost(s.estimatedReports, count)
	if usage.Missing == 0 {
		delete(s.unpriced, key)
	} else {
		s.unpriced[key] = unpricedUsage{Missing: usage.Missing}
	}
}

// recordBilling settles each native launch or ACP prompt independently.
func (r *Runner) recordBilling(key string, report billingReport) {
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	if report.USD != nil && *report.USD >= 0 {
		s.cost = addCost(s.cost, *report.USD)
		s.costReports = addCost(s.costReports, 1)
		return
	}
	quote := s.costRates[key]
	if quote.Mode == "flat" || quote.Mode == "tokens" && report.Known {
		s.estimatedCost = addCost(s.estimatedCost, quote.estimate(report.Input, report.Output, 1))
		s.estimatedReports = addCost(s.estimatedReports, 1)
		return
	}
	if !validCostKey(key) {
		s.missingCosts = addCost(s.missingCosts, 1)
		return
	}
	if s.unpriced == nil {
		s.unpriced = make(map[string]unpricedUsage)
	}
	usage := s.unpriced[key]
	if report.Known && usage.Input <= math.MaxInt64-report.Input && usage.Output <= math.MaxInt64-report.Output {
		usage.Input += report.Input
		usage.Output += report.Output
		usage.Count = addCost(usage.Count, 1)
	} else {
		usage.Missing = addCost(usage.Missing, 1)
	}
	s.unpriced[key] = usage
}

func (s *liveSettings) unpricedCount() int64 {
	count := s.missingCosts
	for _, usage := range s.unpriced {
		count = addCost(count, addCost(usage.Count, usage.Missing))
	}
	return count
}

func (r *Runner) costBudgetStop() string {
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.costBudgetStop(r.limitsLocked().cost)
}

func (s *liveSettings) costBudgetStop(limit int64) string {
	if limit <= 0 {
		return ""
	}
	if s.unpricedCount() > 0 {
		return "Cost (unpriced attempts)"
	}
	if addCost(s.cost, s.estimatedCost) >= limit {
		return "Cost"
	}
	return ""
}

func spentCostString(n int64) string {
	if n == math.MaxInt64 {
		return "at least " + costString(n)
	}
	return costString(n)
}

func (s *liveSettings) costDetail(limit int64) string {
	measured, estimated := "n/a", "n/a"
	if s.costReports > 0 {
		measured = spentCostString(s.cost)
	}
	if s.estimatedReports > 0 {
		estimated = spentCostString(s.estimatedCost)
	}
	detail := fmt.Sprintf("Measured USD: %s | Estimated USD: %s | Unpriced attempts: %d", measured, estimated, s.unpricedCount())
	if s.costBudgetStop(limit) == "Cost (unpriced attempts)" {
		detail += " | Dispatch blocked by unpriced attempts"
	}
	return detail
}

func (s *liveSettings) costRows(keys []string) []ControlRow {
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		seen[key] = true
	}
	for key := range s.costRates {
		seen[key] = true
	}
	for key := range s.unpriced {
		seen[key] = true
	}
	keys = keys[:0]
	for key := range seen {
		if validCostKey(key) {
			keys = append(keys, key)
		}
	}
	// These rows are read in the settings tab, so collation order, as
	// every other reader-facing name list orders (see fuzzy.Sort).
	fuzzy.Sort(keys)
	rows := make([]ControlRow, 0, len(keys))
	for _, key := range keys {
		detail := "tokens:INPUT,OUTPUT USD per million, flat:USD per launch, or off"
		if usage := s.unpriced[key]; usage.Count > 0 || usage.Missing > 0 {
			detail += fmt.Sprintf(" | Unpriced: %d with counters, %d without", usage.Count, usage.Missing)
		}
		rows = append(rows, ControlRow{ID: costRatePrefix + key, Label: "Cost rate " + key,
			State: s.costRates[key].String(), Detail: detail})
	}
	return rows
}

func (r *Runner) runBilledProc(ctx context.Context, spec agent.Spec, o procOpts) procResult {
	key := costKey(spec)
	o.admitCost = func() error {
		if why := r.costBudgetStop(); why != "" {
			return fmt.Errorf("%w (%s)", errCostAdmission, why)
		}
		return nil
	}
	o.settleCost = func(b billingReport) {
		r.recordBilling(key, b)
		r.wakeBudgetWaiters()
	}
	return runProc(ctx, o)
}
