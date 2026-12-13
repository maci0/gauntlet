// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/prompt"
)

// ErrNoSuggestion is an empty suggestion: the suggester ran and picked
// nothing. Distinct from a launch or read failure, which named reviews
// cannot paper over.
var ErrNoSuggestion = errors.New("no suggestion")

// SuggestConfig asks which reviews apply to a repository, either by an agent
// or, with Only naming internal/evidence, off the tree's own files.
type SuggestConfig struct {
	NoSandbox    bool
	SandboxWrite []string
	Dir          string
	Set          prompt.Set
	Pool         []string     // review names the agent may choose from
	Agents       []agent.Spec // sampled in random order until one answers
	Only         *agent.Spec  // --suggest-agent: try just this one
	Bin          map[string]string
	Timeout      time.Duration
	// TokenBudget is the run's --token-budget. Zero means unlimited: the
	// triage is then capped only by its timeout, as before. When set, one
	// shared helper ceiling covers every agent tried, so the triage cannot
	// spend the run's whole budget agent by agent.
	TokenBudget int
	// RunTokens is the run-wide tally the triage's spend joins, shared
	// across directories. Nil keeps the tally inside the step; the caller
	// cannot read it back, so production passes the run's tally.
	RunTokens *Tokens
	// Stream asks agents for machine-readable output, so the live cap reads
	// the provider's own usage envelope. Production passes the run's
	// --stream setting, the same one reviews use.
	Stream bool
	Log    func(string, ...any)
	// Seed shuffles the agent try order. The caller resolves the run's
	// effective seed once (SeedOrClock) and passes the same number to the
	// schedule, so the seed the journal records replays this step too; zero
	// here still derives one from Now, for a caller with no run seed.
	Seed uint64
	// Now is the clock a zero Seed derives from. Nil means time.Now. The run
	// passes its bus clock, so the fallback reads the run's clock.
	Now func() time.Time
	// After is the timer the suggest launch timeout fires on. Nil means a
	// real timer. Production passes the run bus's timer (Bus.AfterFn), the
	// same handle Now's clock drives, so whether the suggest step times out
	// is a function of simulated elapsed time in a replay, not host speed:
	// the same pairing attempt/conflict/commit launches already use.
	After TimerFn
}

// Suggest runs the triage step and returns the reviews it picked: the
// agent's, or the file-signal suggester's when Only names internal/evidence.
//
// An exit code of 0 with unusable output is a failure like a nonzero exit:
// the next agent is tried, because giving up would run the entire review
// set by accident.
func Suggest(ctx context.Context, cfg SuggestConfig) ([]prompt.Suggestion, agent.Spec, error) {
	if cfg.Timeout <= 0 {
		// The launch layer reads zero as no bound, so a programmatic
		// caller that omits Timeout would hang the triage on a wedged
		// agent: Runner.New substitutes defaultReviewTimeout for the
		// same reason (see defaultReviewTimeout), and the CLI's
		// --suggest-timeout default is that same 30m.
		cfg.Timeout = defaultReviewTimeout
	}
	if err := ctx.Err(); err != nil {
		return nil, agent.Spec{}, err
	}
	if len(cfg.Pool) == 0 {
		return nil, agent.Spec{}, errors.New("no reviews remain after filtering")
	}
	logf := cfg.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}

	// The suggester that is not an agent: internal/evidence, no launch, no tokens.
	if cfg.Only != nil && cfg.Only.Tool == evidence.AgentName {
		spec := *cfg.Only
		logf("Reading %s for review signals (no agent)", filepath.Base(cfg.Dir))
		picked, readErr := evidence.Reviews(cfg.Dir, cfg.Pool, cfg.Set, cfg.Now)
		if readErr != nil {
			logf("Cannot read complete review evidence or history, so suggested reviews "+
				"stay at one pass: %v", readErr)
		}
		if len(picked) == 0 {
			return nil, spec, fmt.Errorf("%w: no review matched anything in this tree "+
				"(the file-signal suggester found no signal to go on; name reviews with --reviews, "+
				"or use --suggest-agent to ask a model instead)", ErrNoSuggestion)
		}
		return picked, spec, nil
	}

	order := make([]agent.Spec, 0, len(cfg.Agents))
	if cfg.Only != nil {
		order = append(order, *cfg.Only)
	} else {
		order = append(order, cfg.Agents...)
		// The same keyed-draw shuffle the runner's review schedule uses, so the
		// suggest step is driven by the one seed the journal records and its
		// order is a pure function of seed and pool size, stable across builds
		// (math/rand's Shuffle is not pinned by anything in-tree).
		seed := SeedOrClock(cfg.Seed, cfg.Now)
		// Same key construction as the schedule shuffle in loop.go: the
		// prefix is fixed for the whole shuffle, so it is built once and
		// only the per-step index is formatted, into a reused buffer.
		// fmt.Sprintf per step boxed the int through the format engine
		// per agent; the key bytes fed to drawIndex are identical, so a
		// seeded suggest order replays exactly.
		keyPrefix := "suggest-shuffle\x00"
		keyBuf := make([]byte, 0, len(keyPrefix)+20)
		for i := len(order) - 1; i > 0; i-- {
			key := string(strconv.AppendInt(append(keyBuf[:0], keyPrefix...), int64(i), 10))
			j := drawIndex(seed, key, i+1)
			order[i], order[j] = order[j], order[i]
		}
	}

	// One shared ceiling for every try: five agents in a row must not each
	// get the whole helper budget. With no budget the cap never trips.
	helperStats, helperCap := helperTally(cfg.TokenBudget, cfg.RunTokens, cfg.Now)

	text := prompt.SuggestPrompt(cfg.Set, cfg.Pool)
	var lastErr error
	for _, spec := range order {
		if ctx.Err() != nil {
			return nil, spec, ctx.Err()
		}
		argv, err := agent.BuildCmd(spec, text, agent.BuildOpts{
			Context: ctx,
			Binary:  cfg.Bin[spec.Tool],
			Timeout: cfg.Timeout,
			Dir:     cfg.Dir,
			Now:     cfg.Now,
			Stream:  cfg.Stream,
		})
		if err != nil {
			lastErr = fmt.Errorf("cannot launch %s to suggest reviews: %w", spec.Label(), err)
			logf("%v", lastErr)
			continue
		}
		logf("Asking %s which reviews apply here (timeout %s)", spec.Label(),
			humanize.Duration(cfg.Timeout))

		out, res := cappedCaptureProc(ctx, withACP(ctx, procOpts{Argv: argv, Dir: cfg.Dir, Timeout: cfg.Timeout, Tool: spec.Tool, NoSandbox: cfg.NoSandbox, SandboxWrite: cfg.SandboxWrite, Now: cfg.Now, After: cfg.After, Stream: cfg.Stream}, spec, text, false, ""), helperCap, helperStats)
		switch {
		case res.Err != nil:
			lastErr = fmt.Errorf("cannot launch %s to suggest reviews: %w", spec.Label(), res.Err)
		case res.OverBudget:
			// The triage already spent its whole helper ceiling. Trying the
			// next agent would spend it again, so the step stops here and
			// says why, rather than running every agent to its timeout.
			return nil, spec, fmt.Errorf("%w: %s stopped after spending %d tokens, the %s budget; pick reviews with --reviews if no agent manages", ErrNoSuggestion, spec.Label(), helperStats.Tokens()-helperStats.helperStart, "token")
		case res.Canceled:
			return nil, spec, context.Canceled
		case res.TimedOut:
			lastErr = errors.New(withNote(
				fmt.Sprintf("%s timed out while suggesting reviews", spec.Label()), out))
		case res.StreamErr != nil:
			// A broken pipe leaves a short RELEVANT: list, and a short list
			// is indistinguishable from a considered one, so the next agent
			// gets a turn rather than the schedule being quietly narrowed.
			// Below the cancel and timeout arms: those close the pipes on
			// purpose, which the reader sees as the same broken pipe.
			lastErr = fmt.Errorf("%s suggested reviews from a stream that ended early: %w",
				spec.Label(), res.StreamErr)
		case res.ExitCode != 0:
			lastErr = errors.New(withNote(
				fmt.Sprintf("%s failed while suggesting reviews (exit %d)", spec.Label(), res.ExitCode), out))
		default:
			picked, unknown, dropped := prompt.ParseSuggestions(out, cfg.Pool)
			if len(unknown) > 0 {
				logf("Ignoring unknown suggestions: %v%s", unknown, droppedNote(dropped))
			}
			if len(picked) == 0 {
				lastErr = fmt.Errorf("%w: %s printed no usable 'RELEVANT:' lines; "+
					"pick reviews with --reviews if no agent manages", ErrNoSuggestion, spec.Label())
				break
			}
			return picked, spec, nil
		}
		logf("%v", lastErr)
	}
	if lastErr == nil {
		lastErr = errors.New("no agent could suggest reviews")
	}
	return nil, agent.Spec{}, lastErr
}

// droppedNote says how many unknown names the report left out, so a capped
// list reads as truncated.
func droppedNote(dropped int) string {
	if dropped == 0 {
		return ""
	}
	return fmt.Sprintf(" (and %d more)", dropped)
}
