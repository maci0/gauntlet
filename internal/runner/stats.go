// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/fuzzy"
)

// Result is the outcome of one review run.
type Result struct {
	Review   string
	Agent    agent.Spec
	Status   Status
	ExitCode int
	Elapsed  time.Duration

	// Ins/Del are only meaningful when HaveLines is set: git may be absent,
	// or concurrent reviews may make attribution impossible.
	Ins, Del  int
	HaveLines bool

	Tokens int
	// Subject is the commit subject the agent gave for its change, when the
	// review printed one. The runner writes the commit in worktree mode, and
	// this is the only description of the change it has.
	Subject string
	// FileNotes are the per-file "what was done" lines the review printed,
	// the only per-file description of the change that exists anywhere: a
	// stacked layer's PR body combines them into an overview paragraph under
	// Summary for the paths its commit touched.
	FileNotes []agent.FileNote
	// Thinking is the reasoning share of Tokens, 0 when the agent does not
	// report one.
	Thinking int
	Branch   string // set in worktree mode
	Base     string // pull request base in stacked-PR mode
	URL      string // pull request URL in stacked-PR mode
	Detail   string // infrastructure failure detail when no agent exit explains it
	// SpanID is the trace span Config.TraceChild named at review_start,
	// carried so review_end closes the same span instead of the consumer
	// re-deriving it from a key that collides across retries.
	SpanID string
	// unstarted marks a review a stop reached before its first launch. It
	// has no result: nothing was published, and the caller puts it back on
	// the queue the stop hands over, drops, or records as interrupted.
	unstarted bool
}

// maxDetailResults bounds the per-result detail a Stats keeps. A run with
// --max-loops 0 records a result per review per loop for as long as it is left
// going, so the detail has no bound the run itself imposes: it grew for the
// life of the process, and every tally walked it, so a stacked run paid
// O(loops^2) under the mutex every lane contends for, and a hot reload
// serialized the whole slice into a handoff past the 16 MiB read cap, which
// its reader treats as a corrupt blob and the successor exits on.
//
// The cap is on detail only. Every number a run reports is folded in as the
// result arrives and stays exact for all of them. Past the cap, rows are
// dropped oldest-first and detailDropped records how many, so a summary
// listing fewer rows than the run produced says so.
const maxDetailResults = 2000

// MaxDetailResults is the bound maxDetailResults names above, exported so
// the summary can print it next to the number of rows it left out.
const MaxDetailResults = maxDetailResults

// Stats accumulates results across a run. Safe for concurrent use: parallel
// review lanes Add results while the commit step records its runs, and a
// reader may tally at any point in between.
type Stats struct {
	mu sync.Mutex
	// results is a ring, not a window: resultsStart is where the live rows
	// begin, and the rows before it are dropped ones awaiting reclamation.
	// detail is the only reader of the live range.
	results      []Result
	resultsStart int

	// The aggregates below are the running sums of the results, maintained as
	// each one arrives so the readers below cost the same on loop 2 and on
	// loop 2000. They cover every result, including the ones the detail slice
	// has already dropped.
	tokens int
	// helperStart is the run tally when a helper sequence (suggest,
	// standalone commit) began, so its cap reads only what the helpers
	// since spent, not reviews other directories already folded in.
	helperStart int
	counts      Counts
	byAgent     map[string]*AgentSummary
	byReview    map[string]reviewSummary
	ins, del    int
	thinking    int
	// agentTime and timed are summed only over results with a positive
	// Elapsed, and haveLines only over results that reported lines.
	agentTime time.Duration
	// timedTokens is the tokens folded from the same results as agentTime,
	// so a rate divides tokens by the time those tokens were produced in.
	timedTokens int
	timed       int
	haveLines   bool

	// detailDropped is how many results the detail ring has discarded.
	detailDropped int

	commitRuns  int
	commitFails int

	// seeded marks a Seed this Stats already folded, so a second Seed of
	// the same carried rows (a retried handoff read, a resumed process
	// re-applying its checkpoint) converges instead of double-counting.
	// It is a flag, not a ledger: only the first Seed of a Stats counts,
	// and a Stats is seeded once per process by construction.
	seeded bool

	// run counts the same tokens as tokens does, for every directory of a
	// multi-directory run. nil when the run is one directory, in which case
	// the local running total is the whole run and the shared one would
	// double it.
	run *Tokens

	// Start is read by the runtime-limit check on lane goroutines while the
	// Stats itself is otherwise mutex-guarded, and tests hand-build Stats
	// with it set. The field stays exported for those readers; construction
	// writes it before the Stats is shared, and no code writes it after.
	Start time.Time
}

type reviewSummary struct {
	ok, failed int
	last       Status
}

// NewStats is a Stats for a run started at start, counting against the run-wide
// tally run. A nil run is a single-directory run, whose own totals are the
// run's.
func NewStats(start time.Time, run *Tokens) *Stats {
	return &Stats{Start: start, run: run}
}

// Tokens is a run-wide token tally, shared by the runners of a
// multi-directory run. One process runs one runner per directory, each with
// its own Stats, so a ceiling read from that Stats alone is a ceiling per
// directory: a three-directory run under --token-budget 1000000 spends up to
// three million. The tally is what the ceiling is measured against.
//
// Safe for concurrent use: every directory's lanes add to it while every
// other directory's budget reads it.
type Tokens struct {
	mu sync.Mutex
	n  int
}

// maxPlausibleTotal is the bound folded token and line totals saturate at:
// the same 1<<40 ceiling the parsers admit per figure, held on the sum so a
// total can never wrap negative and read as under every budget. A figure past
// the bound is refused outright (see boundedCount), so only saturation of
// many plausible figures reaches it.
const maxPlausibleTotal int64 = 1 << 40

// maxInt64Value is math.MaxInt widened once, so the bound comparison stays a
// value comparison on a 32-bit target (see agent.maxInt64).
var maxInt64Value int64 = math.MaxInt

// maxPlausibleTotalValue is the bound as a value: int(constant) is a
// constant conversion the compiler rejects on a 32-bit target even in a
// dead branch, where converting the variable is a defined conversion
// (see streamjson.maxPlausibleValue).
var maxPlausibleTotalValue int64 = maxPlausibleTotal

// boundedCount reads one figure as a measurement or as zero: negative, and
// past the parser bound, are not counts. It mirrors journal.count so the
// live totals and the journal index refuse the same numbers.
func boundedCount(v int) int {
	if v <= 0 || int64(v) > maxPlausibleTotal {
		return 0
	}
	return v
}

// plausibleTotalValue is maxPlausibleTotal as an int: MaxInt where int never
// reaches the bound, which is the same refusal on that word size. Computed
// once, at init: maxInt64Value never changes, and addBounded folds it per
// added figure.
var plausibleTotalValue = func() int {
	if maxInt64Value >= maxPlausibleTotal {
		return int(maxPlausibleTotalValue)
	}
	return math.MaxInt
}()

// maxDuration is the largest representable elapsed time. Summed elapsed times
// saturate here rather than wrapping: an unwrapped sum goes negative past
// ~292 years, and a negative total reads as no rate at all downstream
// (TokensPerSec, the report's average) for a run that did the most work.
const maxDuration = time.Duration(math.MaxInt64)

// satAdd folds a non-negative b into a, saturating at limit. A non-positive b
// leaves a unchanged; a non-positive accumulator reads as zero and takes
// min(b, limit).
func satAdd[T ~int | ~int64](a, b, limit T) T {
	if b <= 0 {
		return a
	}
	if a <= 0 {
		return min(b, limit)
	}
	if a > limit-b {
		return limit
	}
	return a + b
}

// addElapsed saturates total+d at maxDuration. d is assumed positive; a
// non-positive d leaves total unchanged. A negative total is no duration
// either — it reads as zero and takes d, as report's
// addSaturatingDuration reads the same pair — rather than staying
// negative on the first timed result folded into a hand-seeded Stats.
func addElapsed(total, d time.Duration) time.Duration {
	return satAdd(total, d, maxDuration)
}

// addSaturating folds add into *total, ignoring a negative add and holding
// the sum at MaxInt rather than wrapping negative. For counters (commit
// runs, dropped rows) whose plausible magnitude is a count of events, not
// the 1<<40 token bound addBounded enforces. A negative accumulator is no
// count either — Counts has exported buckets a caller can seed negative —
// so it reads as zero and takes the addend: the reading report's
// addSaturating gives the same pair, and Counts.Total already ignores a
// negative bucket rather than subtracting it.
func addSaturating(total *int, add int) {
	*total = satAdd(*total, add, math.MaxInt)
}

// AddSaturating is addSaturating for a caller outside this package folding
// the same pair (the CLI summary tally).
func AddSaturating(total *int, add int) { addSaturating(total, add) }

// addBounded folds add into *total, holding the sum at the bound rather than
// letting it wrap into a negative a budget check would read as headroom. A
// negative accumulator reads as zero, as addSaturating reads it, or a
// budget check would take the wrapped sum as headroom.
func addBounded(total *int, add int) {
	*total = satAdd(*total, boundedCount(add), plausibleTotalValue)
}

// Add records what one review reported.
func (t *Tokens) Add(n int) {
	if t == nil || n <= 0 {
		return
	}
	t.mu.Lock()
	addBounded(&t.n, n)
	t.mu.Unlock()
}

// Total is every token every directory of the run has recorded so far.
func (t *Tokens) Total() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.n
}

// CommitRuns is how many commit steps ran.
func (s *Stats) CommitRuns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitRuns
}

// CommitFails is how many commit steps failed, including launches that never
// reached an agent.
func (s *Stats) CommitFails() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitFails
}

func (s *Stats) addCommitRun() {
	s.mu.Lock()
	addSaturating(&s.commitRuns, 1)
	s.mu.Unlock()
}

func (s *Stats) addCommitFail() {
	s.mu.Lock()
	addSaturating(&s.commitFails, 1)
	s.mu.Unlock()
}

// addTokens records one non-review launch's spend (a commit step, a
// conflict resolution) in the run tally the token budget reads. It is the
// tally half of Add without the result: those launches have no review row,
// so nothing joins Counts or ByAgent, but the ceiling is one for the run
// and their tokens spend against it exactly as a review's do.
func (s *Stats) addTokens(tokens, thinking int) {
	if tokens <= 0 && thinking <= 0 {
		return
	}
	s.mu.Lock()
	addBounded(&s.tokens, tokens)
	addBounded(&s.thinking, thinking)
	s.mu.Unlock()
	s.run.Add(tokens)
}

// fold adds one result to the running aggregates. The caller holds s.mu.
func (s *Stats) fold(r Result) {
	addBounded(&s.tokens, r.Tokens)
	addBounded(&s.thinking, r.Thinking)
	if r.HaveLines {
		addBounded(&s.ins, r.Ins)
		addBounded(&s.del, r.Del)
		s.haveLines = true
	}
	if r.Elapsed > 0 {
		s.agentTime = addElapsed(s.agentTime, r.Elapsed)
		addBounded(&s.timedTokens, r.Tokens)
		addSaturating(&s.timed, 1)
	}
	// An empty status is publication metadata recovered without launching an
	// agent. Counts and ByAgent have always skipped those, and skipping them
	// here too is what keeps the two agreeing with a walk over the slice.
	if r.Status == "" {
		return
	}
	s.counts.tally(r.Status)
	if s.byReview == nil {
		s.byReview = make(map[string]reviewSummary)
	}
	review := s.byReview[r.Review]
	review.last = r.Status
	if r.Status == StatusOK {
		addSaturating(&review.ok, 1)
	} else if r.Status.Failed() {
		addSaturating(&review.failed, 1)
	}
	s.byReview[r.Review] = review
	if s.byAgent == nil {
		s.byAgent = map[string]*AgentSummary{}
	}
	label := r.Agent.Label()
	a, ok := s.byAgent[label]
	if !ok {
		a = &AgentSummary{Label: label}
		s.byAgent[label] = a
	}
	a.Counts.tally(r.Status)
	addBounded(&a.Tokens, r.Tokens)
	addBounded(&a.Thinking, r.Thinking)
	if r.Elapsed > 0 {
		a.HasTimed = true
		a.Elapsed = addElapsed(a.Elapsed, r.Elapsed)
		addBounded(&a.TimedTokens, r.Tokens)
	}
}

// detail is the results still held, oldest first. The caller holds s.mu.
func (s *Stats) detail() []Result { return s.results[s.resultsStart:] }

// detailReclaim is how many dropped rows have to pile up at the front of the
// ring before they are moved out of the way. Reclaiming on every drop would
// shift maxDetailResults wide Results per Add, under the mutex every lane
// contends for; waiting for a fraction of the cap makes the cost amortized
// constant, at the price of a buffer up to 1.5x the cap.
const detailReclaim = maxDetailResults / 2

// keepDetail appends to the capped detail ring, dropping the oldest result
// once it is full. The caller holds s.mu.
func (s *Stats) keepDetail(r Result) {
	if s.resultsStart >= detailReclaim {
		oldLen := len(s.results)
		n := copy(s.results, s.results[s.resultsStart:])
		clear(s.results[n:oldLen])
		s.results = s.results[:n]
		s.resultsStart = 0
	}
	s.results = append(s.results, r)
	if n := len(s.results) - s.resultsStart; n > maxDetailResults {
		drop := n - maxDetailResults
		clear(s.results[s.resultsStart : s.resultsStart+drop])
		s.resultsStart += drop
		addSaturating(&s.detailDropped, drop)
	}
}

// cloneResult copies the one slice a Result carries, so a kept row never
// aliases the caller's backing array. Exec fills FileNotes after Add returns
// (a late parse of the agent's final block), so without the copy that fill
// raced with every reader of the stored row.
func cloneResult(r Result) Result {
	if r.FileNotes != nil {
		r.FileNotes = append([]agent.FileNote(nil), r.FileNotes...)
	}
	return r
}

// Add records one result.
func (s *Stats) Add(r Result) {
	s.mu.Lock()
	s.fold(r)
	s.keepDetail(cloneResult(r))
	s.mu.Unlock()
	s.run.Add(r.Tokens)
}

// Seed pre-loads results carried over from an earlier process. A hot reload
// continues the same run, so its successor must report the whole run, not just
// what happened after the swap. A second Seed of an already-seeded Stats is
// a no-op: the callers seed once per process, and a repeat converges on the
// first call's state rather than folding the carried rows again.
func (s *Stats) Seed(results []Result, commitRuns, commitFails int) {
	s.mu.Lock()
	if s.seeded {
		s.mu.Unlock()
		return
	}
	s.seeded = true
	carried := 0
	previous := maps.Clone(s.byReview)
	kept := make([]Result, 0, min(len(results), maxDetailResults))
	// Oldest first, so the detail kept is the most recent work, the same end
	// of the run the cap keeps when results arrive one at a time.
	for i, r := range results {
		s.fold(r)
		addBounded(&carried, r.Tokens)
		// Clone only a row the cap can keep (see the trim below): cloning
		// every carried row first allocates a FileNotes copy for each row
		// the trim then discards unseen.
		if i >= len(results)-maxDetailResults {
			kept = append(kept, cloneResult(r))
		}
	}
	for name, review := range previous {
		summary := s.byReview[name]
		summary.last = review.last
		s.byReview[name] = summary
	}
	// Rows the cap never held are dropped too, and counted here rather than
	// at the trim: the count is what a short listing reports against.
	if dropped := len(results) - len(kept); dropped > 0 {
		addSaturating(&s.detailDropped, dropped)
	}
	merged := append(kept, s.detail()...)
	if n := len(merged) - maxDetailResults; n > 0 {
		merged = append([]Result(nil), merged[len(merged)-maxDetailResults:]...)
		addSaturating(&s.detailDropped, n)
	}
	s.results = merged
	s.resultsStart = 0
	// A handoff is a file an older or newer binary wrote, so its counters
	// are untrusted like any other figure it carries: a negative would
	// subtract from the live tally, and a sum past MaxInt would wrap to a
	// negative the summary reads as fewer runs than happened. Hold both
	// at zero-below and saturated-above, as addBounded holds tokens.
	addSaturating(&s.commitRuns, commitRuns)
	addSaturating(&s.commitFails, commitFails)
	s.mu.Unlock()
	// Carried tokens go on the shared tally too: the ceiling is a run budget,
	// and a reload's successor must continue the run it inherited rather than
	// hand the run a fresh allowance for the part already spent.
	s.run.Add(carried)
}

// DetailDropped is how many results the detail ring has discarded. It is
// nonzero only on a run long enough to pass MaxDetailResults, and it is
// reported so a summary that lists fewer rows than the run ran says why.
func (s *Stats) DetailDropped() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.detailDropped
}

// Results returns a copy of the results still held, in review-name order. The
// slice is bounded at maxDetailResults; a result older than the bound is
// counted everywhere but not listed here, and DetailDropped reports how many.
//
// Lanes finish in whatever order the OS scheduler picks, so insertion order
// would make a --jobs > 1 run report its reviews, and any list built from
// them, differently on every replay of the same seed. Two rows can carry one
// name, from a review weighted twice in a loop or run once per loop, and the
// second of them is the lane that happened to finish first, so byReviewName
// breaks that tie on the branch rather than leaving it to the scheduler.
//
// Name order is the collation every other list of names the tool prints uses,
// not byte order: a review named by the reviewed tree in its own script or with
// an accent reads in the letter a reader looks for it under instead of at the
// end of the list.
func (s *Stats) Results() []Result {
	s.mu.Lock()
	out := append([]Result(nil), s.detail()...)
	for i := range out {
		out[i] = cloneResult(out[i])
	}
	s.mu.Unlock()
	slices.SortStableFunc(out, reviewNameComparator)
	return out
}

// reviewNameComparator is the one collation every result sort shares, built
// once: fuzzy.Comparator is pure in the language argument (see
// internal/fuzzy), so a Results or Failures call need not rebuild the
// closure. The collator's own mutex, held in fuzzy, keeps it safe.
var reviewNameComparator = byReviewName()

// labelComparator is fuzzy.Comparator hoisted the same way for ByAgent.
var labelComparator = fuzzy.Comparator()

// byReviewName orders results by review name, then by the branch the review
// ran on. The branch is a function of the seed rather than of the run: a lane's
// reviews are assigned to it when the queue is built, so a weighted review in
// a --jobs run gets the same branch on every replay. Where a run records no
// branch the two rows compare equal and the stable sort keeps them in the
// order they were added, which is the order a sequential run added them in.
func byReviewName() func(a, b Result) int {
	byName := fuzzy.Comparator()
	return func(a, b Result) int {
		if c := byName(a.Review, b.Review); c != 0 {
			return c
		}
		return strings.Compare(a.Branch, b.Branch)
	}
}

// Counts tallies results by status.
type Counts struct {
	OK, Fail, Timeout, Skipped, Interrupted, Conflict int
	// Other counts results whose status this build does not recognize. A
	// hot reload continues the same run from a handoff the predecessor
	// wrote, so a status a newer build named reaches an older one, and a
	// status no switch case claims has to land in a bucket: dropped, it
	// makes the journal's row count reviews its own buckets do not add up
	// to, and the reporter's total disagree with the dashboard's. journal
	// carries the same bucket for the same reason.
	Other int
}

func (c *Counts) tally(s Status) {
	// Saturating, like Add: a bucket Seed or Add has already held at
	// MaxInt from a handoff must not wrap negative on the next result,
	// or the largest run would report fewer failures than it ran.
	switch s {
	case StatusOK:
		addSaturating(&c.OK, 1)
	case StatusFail:
		addSaturating(&c.Fail, 1)
	case StatusTimeout:
		addSaturating(&c.Timeout, 1)
	case StatusSkipped:
		addSaturating(&c.Skipped, 1)
	case StatusInterrupted:
		addSaturating(&c.Interrupted, 1)
	case StatusConflict:
		addSaturating(&c.Conflict, 1)
	default:
		addSaturating(&c.Other, 1)
	}
}

// Add merges another tally into this one. Each bucket saturates rather
// than wrapping: a tally seeded from a handoff, or merged across
// directories here, is untrusted arithmetic like the counters Seed
// already holds, and a wrapped-negative bucket would read as fewer
// failures than the run had.
func (c *Counts) Add(o Counts) {
	addSaturating(&c.OK, o.OK)
	addSaturating(&c.Fail, o.Fail)
	addSaturating(&c.Timeout, o.Timeout)
	addSaturating(&c.Skipped, o.Skipped)
	addSaturating(&c.Interrupted, o.Interrupted)
	addSaturating(&c.Conflict, o.Conflict)
	addSaturating(&c.Other, o.Other)
}

func sumSaturating(ns ...int) int {
	total := 0
	for _, n := range ns {
		addSaturating(&total, n)
	}
	return total
}

// Total is every recorded result. It folds saturating like Counts.Add
// holds its buckets: a tally seeded from a handoff at the ceiling in two
// buckets wraps a plain sum negative (MaxInt+MaxInt reads -2), and a
// negative bucket subtracts from it, so the largest run would report
// fewer reviews than it ran. A negative bucket contributes nothing.
func (c Counts) Total() int {
	return sumSaturating(c.OK, c.Fail, c.Timeout, c.Skipped, c.Interrupted, c.Conflict, c.Other)
}

// Failures counts results that make the run exit nonzero. The named
// statuses follow Status.Failed; Other counts too, though no Status value
// names it: Failed() true is the default for a status this build does not
// name, and Other is where tally put those, so it fails the run exactly as
// the journal index's FAILED column counts it.
func (c Counts) Failures() int {
	return sumSaturating(c.Fail, c.Timeout, c.Conflict, c.Other)
}

// Counts tallies the recorded results. The tally is exact for every result,
// including the ones the detail slice has dropped.
func (s *Stats) Counts() Counts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts
}

// Tokens is every token the run has recorded, including results a predecessor
// process seeded. A token budget reads it before every review, so it reads the
// running total rather than walking results, and a hot reload continues the
// same ceiling instead of handing itself a fresh one.
//
// A multi-directory run reads the shared tally instead of this Stats: the
// ceiling is one for the run, and a per-directory total would multiply it by
// the number of directories.
func (s *Stats) Tokens() int {
	if s.run != nil {
		return s.run.Total()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens
}

// Thinking is every reasoning token the run has recorded, exact for results
// the detail slice has dropped, so a share computed against it does not fall as
// the oldest results are cut.
func (s *Stats) Thinking() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.thinking
}

// Totals sums lines changed, tokens reported, and agent wall time. The sums
// are exact for every result, including the ones the detail slice has dropped.
func (s *Stats) Totals() (ins, del, tokens int, agentTime time.Duration, timed int, haveLines bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ins, s.del, s.tokens, s.agentTime, s.timed, s.haveLines
}

// TimedTokens is the share of Tokens() recorded by results with positive
// Elapsed, the same results agentTime sums. A rate over agentTime divides
// this, never the run total: untimed results (a commit step's tokens, folded
// without a result) have no seconds behind them, and counting them against
// timed seconds alone inflates the rate.
func (s *Stats) TimedTokens() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.timedTokens
}

// TokensPerSec is the run's timed throughput, or 0 under a second of agent
// time. It shares AgentSummary.TokensPerSec's floor and numerator rule.
func (s *Stats) TokensPerSec() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timedTokens <= 0 || s.agentTime < time.Second {
		return 0
	}
	return float64(s.timedTokens) / s.agentTime.Seconds()
}

// AgentSummary is one agent's slice of the run.
type AgentSummary struct {
	Label  string
	Counts Counts
	Tokens int
	// Thinking is the reasoning share of Tokens, 0 when the agent does not
	// report one.
	Thinking int
	Elapsed  time.Duration
	// TimedTokens is the share of Tokens from results with positive
	// Elapsed. HasTimed distinguishes a folded summary whose timed
	// results reported no tokens (TimedTokens 0, no rate) from one built
	// by hand, where TokensPerSec falls back to Tokens, the only
	// numerator such a summary carries.
	TimedTokens int
	HasTimed    bool
}

// TokensPerSec is the agent's throughput, or 0 when there is nothing to divide
// by. Sub-second totals make any rate noise, so they report 0. The numerator
// is the timed share when the summary carries one, so tokens from untimed
// results cannot inflate a rate whose denominator never counted their seconds.
func (a AgentSummary) TokensPerSec() float64 {
	tokens := a.TimedTokens
	if tokens == 0 && !a.HasTimed {
		tokens = a.Tokens
	}
	if tokens <= 0 || a.Elapsed < time.Second {
		return 0
	}
	return float64(tokens) / a.Elapsed.Seconds()
}

// ByAgent breaks the run down per tool:model, in label order. The breakdown
// is exact for every result, including the ones the detail slice has dropped.
// Label order is collation, as the review lists are: an operator's own agent
// name is a label, and one written in another script has to file where they
// look for it.
func (s *Stats) ByAgent() []AgentSummary {
	s.mu.Lock()
	out := make([]AgentSummary, 0, len(s.byAgent))
	for _, a := range s.byAgent {
		out = append(out, *a)
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b AgentSummary) int { return labelComparator(a.Label, b.Label) })
	return out
}

// Failures lists every result that makes the run exit nonzero, by name. A
// review that never launched (unknown name, unreadable prompt) is a failure
// and is listed; one its agent skipped is not. The detailed list must account
// for every nonzero exit the counts report.
//
// Sorted like Results, on the same key: a review that failed twice
// contributes two rows, and the branch is what puts the same pair in the same
// order on every replay of a seeded parallel run.
//
// The list covers the results the detail slice still holds, so a run longer
// than maxDetailResults lists only its recent failures. Every failure is
// still counted in Counts and Failures(), and DetailDropped says how many rows
// the list left out.
//
// A status this build does not recognize is listed here, and counted in
// Other: Failed() fails it by default, so the list must account for the
// nonzero exit it causes, exactly as the journal's FAILED column does.
func (s *Stats) Failures() []Result {
	s.mu.Lock()
	var out []Result
	for _, r := range s.detail() {
		if r.Status.Failed() {
			out = append(out, cloneResult(r))
		}
	}
	s.mu.Unlock()
	slices.SortStableFunc(out, reviewNameComparator)
	return out
}
