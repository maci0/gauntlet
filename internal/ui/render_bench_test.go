// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// renderModel builds the dashboard a busy run leaves behind: a full review
// grid, every lane working, and a feed the filter has to narrow.
func renderModel(b *testing.B) *model {
	b.Helper()
	dirs := []string{"/w/one", "/w/two"}
	m := &model{
		w: 160, h: 48, ready: true, loop: 2,
		now:        time.Date(2026, 8, 25, 13, 4, 0, 0, time.UTC),
		lastSample: mNow(),
		lanes:      map[string]*laneState{},
		reviews:    map[string]*reviewState{},
		counts:     map[string]int{},
		filter:     feedAll,
		hues:       newHueMap(),
		cfg: Config{
			Version: "0.1.0", RunID: "20260825T130000Z-abcd", Dirs: dirs,
			Started: time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC),
			Jobs:    4, Timeout: 20 * time.Minute, Budget: 2 * time.Hour,
		},
	}
	m.cfg.Dirs = append(m.cfg.Dirs, dirs...)
	agents := []string{"claude", "codex", "gemini", "copilot", "opencode", "crush", "aider", "kilo"}
	for i, a := range agents {
		l := &laneState{
			review: "security-review", start: m.now.Add(-90 * time.Second),
			done: 4 + i, failed: i % 3, tokens: 120000 * (i + 1),
			thinkTokens: 30000 * (i + 1), liveTokens: 4000, liveThinking: 900,
			tokenRate: 12.5 + float64(i), lastAt: m.now, lastThinkAt: m.now,
		}
		m.lanes[a] = l
		m.laneOrd = append(m.laneOrd, a)
		m.hues.get(a)
		for k := range laneSamples {
			l.lines = append(l.lines, 8+math.Sin(float64(k)/3)*6)
		}
	}
	for i := range activitySamples {
		m.activity = append(m.activity, 20+math.Cos(float64(i)/4)*15)
	}
	for i := range 60 {
		m.apply(runner.Event{
			Kind: runner.EvReviewStart, Review: "review-" + strconv.Itoa(i%30),
			Agent: agents[i%len(agents)], Time: m.now, Dir: dirs[i%2],
		})
	}
	m.orderDirty = true
	for i := range feedMax {
		m.pushFeed(feedLine{
			text: "ok  internal/pkg/thing.go:42  a line of agent narration number " + strconv.Itoa(i),
			kind: normalize.Plain, agent: agents[i%len(agents)], review: "review-" + strconv.Itoa(i%30),
		})
	}
	m.filter = feedSignal
	m.feedDirty = true
	return m
}

func mNow() time.Time {
	return time.Date(2026, 8, 25, 13, 3, 0, 0, time.UTC)
}

// BenchmarkView measures one frame of the dashboard at the size a real
// terminal gives it, which is where the render path runs ten times a second
// for the life of a run. Each iteration is the frame a busy run draws: new
// agent output has marked the feed dirty and a newly scheduled review the
// grid order, so both rebuilds run inside the timed frame. Timing the
// frame after the probe instead would time cache hits: the probe's frame
// filled both caches, and a rebuild that grew slower — the sort, the
// filter scan — would never be timed again, passing as no regression on
// the path a busy frame pays for every time.
//
// The seeded state also sets the parts of a frame whose rebuild is gated on
// a dirty flag: a run whose grid order stops being rebuilt, or whose feed
// stops being filtered, would still draw a non-empty frame, so the probe
// checks the caches the first frame fills and leaves set. A change that
// dropped either rebuild would then fail here instead of being timed as a
// faster frame for the occupied size. The probe alone cannot tell a
// skipped rebuild from a correct one after the first frame: both caches
// it fills name the values a later rebuild recomputes, so serving them
// stale still draws the probe frame. The timed setup therefore overwrites
// both caches with values no correct rebuild leaves, untimed and as with
// the cell widths below: only a rebuild that recomputes them restores the
// probe frame. The feed carries only Plain lines and the filter is
// feedSignal, so the narrowed view is empty by construction; rebuilding
// it is the work, and serving a cached view is not. The cell
// widths are the same kind of gated work: names arrive once, so later
// frames legitimately hit the cache and a busy frame pays only the map
// reads in renderGrid. Forcing re-measurement each iteration therefore has
// to drop the entries themselves, not just rewind cellMeasured: with the
// entries kept, reviewCellWidth skips every cached name before it reaches
// StringWidth, so the reset charged only map lookups and a slower width
// measurement passed unseen. Deleting the entries charges the
// re-measurement a new names batch pays, so a regression there fails here
// instead of passing on cache hits; the per-frame check that the cache is
// refilled catches a frame that stopped measuring.
//
// The probe frame is also the timed frame's reference output: dirty flags
// and cache lengths alone pass a frame that cleared its flags without
// drawing — an order left unsorted, a panel dropped, a chart emptied all
// leave the flags clear and the sink non-empty, and would read as a
// speed-up. Comparing each timed frame to the probe, and the grid order
// to an independent sort, fails that change instead. The seeded model is
// fixed (no clock tick or agent turn advances it), so the frame is
// identical across iterations, as the probe verifies before the timer.
//
// The result is kept in a sink read after the loop: an emptiness check
// alone would let the compiler delete a frame whose string nothing reads,
// and the benchmark would time the rebuild setup for a frame it never
// drew. The sink is package-level, as in runx's per-line benchmark, so
// nothing after the loop reads it back into an allocation the timer
// would charge; the post-loop length check reads only its size.
//
// Only the frame is timed. The per-iteration setup (dirty flags, cell
// widths) and the per-iteration verification (frame comparison, cache
// checks) run under StopTimer: charged to the frame, the setup would
// read as frame cost the program never pays (a busy frame arrives with
// its flags already set), and the verification — a whole-frame string
// comparison — would be priced into every figure beside the work it
// checks, so a change to the comparison, not the frame, moved the
// verdict. The checks still run every iteration; only their time is
// excluded, as BenchmarkChart's rotation already is.
var viewSink string

func BenchmarkView(b *testing.B) {
	m := renderModel(b)
	wantFrame := m.View()
	if wantFrame == "" {
		b.Fatal("empty frame")
	}
	if m.orderDirty || len(m.sorted) != len(m.order) {
		b.Fatalf("first frame left the grid order unbuilt: dirty=%v sorted=%d order=%d", m.orderDirty, len(m.sorted), len(m.order))
	}
	// The grid order must be the collation sort of the seeded order, not
	// merely the right length: a rebuild that copied without sorting
	// clears orderDirty and keeps the length, so only the values tell.
	wantOrder := append([]string(nil), m.order...)
	fuzzy.Sort(wantOrder)
	if !slices.Equal(m.sorted, wantOrder) {
		b.Fatalf("first frame left the grid order unsorted: sorted=%v, want %v", m.sorted, wantOrder)
	}
	if m.feedDirty || len(m.feedView) != 0 {
		b.Fatalf("first frame left the filtered feed unbuilt: dirty=%v view=%d feed=%d", m.feedDirty, len(m.feedView), len(m.feed))
	}
	if len(m.feed) == 0 {
		b.Fatal("seeded feed is empty: the filter scan the frame pays for never runs")
	}
	if len(m.cellWidths) == 0 {
		b.Fatal("first frame measured no review cell: the grid width path never ran")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		m.orderDirty = true
		m.feedDirty = true
		for name := range m.cellWidths {
			delete(m.cellWidths, name)
		}
		m.cellMeasured, m.cellMax = 0, 0
		// Poison both dirty caches, as the cell widths above are dropped:
		// a rebuild skipped after the first frame would serve these
		// values, and only a frame that recomputes them matches the probe.
		m.sorted[0], m.sorted[1] = m.sorted[1], m.sorted[0]
		m.feedView = append(m.feedView[:0], feedLine{text: "stale cached line\n", kind: normalize.Error})
		b.StartTimer()
		viewSink = m.View()
		b.StopTimer()
		if viewSink == "" {
			b.Fatal("empty frame")
		}
		if viewSink != wantFrame {
			b.Fatal("frame differs from the probe frame: a rebuild stopped drawing what the probe drew")
		}
		// The dirty flags are the work: a frame that stopped rebuilding
		// either cache would leave its flag set and time a cache hit as a
		// faster rebuild. The probe above only covers the first frame.
		if m.orderDirty || m.feedDirty {
			b.Fatalf("frame left a rebuild dirty: order=%v feed=%v", m.orderDirty, m.feedDirty)
		}
		if len(m.feedView) != 0 {
			b.Fatalf("filtered feed grew %d lines: the Plain seed must stay filtered out", len(m.feedView))
		}
		if m.cellMeasured != len(m.order) {
			b.Fatalf("frame left cell widths unmeasured: measured=%d order=%d", m.cellMeasured, len(m.order))
		}
		b.StartTimer()
	}
	if len(viewSink) == 0 {
		b.Fatal("empty frame")
	}
}

// BenchmarkChart isolates the braille panel the activity strip is drawn
// with: one chart at the lane history ring's width (120 columns; the
// activity strip draws at the pane's inner width and the per-lane
// sparklines at the narrower width statW grants them, one row each) and
// eight rows, the activity panel's tallest height.
//
// Every column carries a sample, as one does on a run with any history behind
// it. A series shorter than the width is zero padded on the left, and a
// zero-padded column takes the empty-cell path for every row but the baseline,
// so a short series would time a chart doing a fraction of the work the frame
// asks of the same call. The series is drawn once before the timer starts, so
// the glyph table -- built on the first chart of a process, and not what a
// per-frame draw pays -- is not measured either.
//
// The result is kept in a sink read after the loop for the same reason as
// BenchmarkView's: an emptiness check does not stop the compiler deleting
// a chart whose string nothing reads.
var chartSink string

// The timed series rotates by one sample per iteration: a chart that
// memoized its last drawing and served it without looking at the values
// would time cache hits on the identical series, so the input changes
// each round and the probe below checks the rotation changes the drawing.
// Rotation alone repeats every w iterations (the series returns to its
// start), so a drawing keyed on the whole series would hit its cache
// again from rotation w on and time hits for every later round while
// still differing from the previous round. Each full cycle therefore
// regenerates the series at a new phase, bounded in the same range, so
// no timed input repeats within a run a calibration can pick: the probe
// checks the next phase draws differently from the first. The rotation runs
// under StopTimer, so the harness's own shift is not charged to the
// chart it feeds; a timed math.Sin per iteration would price the
// measuring tool into every figure. The head must be saved before the
// shift: reading vals[0] after the copy duplicates the new head and
// silently discards the rotated-out sample, so the series converges on
// a repeated value instead of rotating — the timed input would no
// longer be the rotation the probe checked. The loop then checks the
// drawing changed from the previous iteration, so a chart that stopped
// looking at the values fails here rather than timing cache hits for
// its remaining iterations.
func BenchmarkChart(b *testing.B) {
	const w, h = laneSamples, 8
	vals := make([]float64, w)
	for i := range vals {
		vals[i] = math.Sin(float64(i)/5)*20 + 20
	}
	// One pre-filled sentinel column: chart writes every cell from vals,
	// so a column changed here must show in the drawn result. A chart
	// that served a cached string would pass the emptiness check below
	// while timing no drawing at all.
	warm := append([]float64(nil), vals...)
	warm[len(warm)-1] = vals[0] + 500
	probe := chart(warm, w, h)
	if probe == "" {
		b.Fatal("empty chart")
	}
	if probe == chart(vals, w, h) {
		b.Fatal("chart ignored a changed column: it served a cached drawing, not the series")
	}
	rotated := append(append([]float64(nil), vals[1:]...), vals[0])
	if chart(rotated, w, h) == chart(vals, w, h) {
		b.Fatal("chart ignored a rotated series: the probe rotation never changes the drawing")
	}
	// A full cycle of rotations returns vals to its start (see the
	// comment above): the next phase must draw differently, or the
	// regeneration below is not changing the timed input.
	phase := func(cycle int) []float64 {
		out := make([]float64, w)
		for i := range out {
			out[i] = math.Sin(float64(i)/5+float64(cycle))*20 + 20
		}
		return out
	}
	if chart(phase(1), w, h) == chart(vals, w, h) {
		b.Fatal("chart ignored a regenerated series: the probe phase never changes the drawing past one cycle")
	}
	prev := chart(vals, w, h)
	iter := 0
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		if iter > 0 && iter%w == 0 {
			vals = phase(iter / w)
		} else {
			head := vals[0]
			copy(vals, vals[1:])
			vals[len(vals)-1] = head
		}
		iter++
		b.StartTimer()
		chartSink = chart(vals, w, h)
		b.StopTimer()
		if chartSink == "" {
			b.Fatal("empty chart")
		}
		if chartSink == prev {
			b.Fatal("chart ignored the rotated series: it served the previous drawing")
		}
		prev = chartSink
		b.StartTimer()
	}
	if len(chartSink) == 0 {
		b.Fatal("empty chart")
	}
}
