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
		hues:       &hueMap{},
		cfg: Config{
			Version: "0.1.0", RunID: "20260825T130000Z-abcd", Dirs: dirs,
			Started: time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC),
			Jobs:    4, Timeout: 20 * time.Minute, Budget: 2 * time.Hour,
		},
	}
	m.cfg.Dirs = append(m.cfg.Dirs, dirs...)
	agents := []string{"claude", "codex", "gemini", "copilot", "opencode", "crush", "aider", "kilo"}
	for i, a := range agents {
		// As apply keys the reviews below, so the rows drawn are at work.
		key := m.laneKey(runner.Event{Agent: a, Dir: dirs[i%2]})
		l := &laneState{
			label: key, review: "security-review", start: m.now.Add(-90 * time.Second),
			done: 4 + i, failed: i % 3, tokens: 120000 * (i + 1),
			thinkTokens: 30000 * (i + 1), liveTokens: 4000, liveThinking: 900,
			tokenRate: 12.5 + float64(i), lastThinkAt: m.now,
			lineRate: 2 + float64(i%3),
		}
		m.lanes[key] = l
		m.laneOrd = append(m.laneOrd, key)
		m.hues.slot(key)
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
		// Every 64th line is an error, so the signal filter keeps a
		// minority slice by kind, not an empty view by construction: a
		// rebuild that appended the whole feed would still draw lines,
		// and only the kept count tells it from the filter scan.
		kind := normalize.Plain
		if i%64 == 0 {
			kind = normalize.Error
		}
		m.pushFeed(feedLine{
			text: "ok  internal/pkg/thing.go:42  a line of agent narration number " + strconv.Itoa(i),
			kind: kind, agent: agents[i%len(agents)], review: "review-" + strconv.Itoa(i%30),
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
// probe frame. The feed is mostly Plain lines with every 64th an error,
// and the filter is feedSignal, so the narrowed view keeps that
// minority by kind; rebuilding it is the work, and serving a cached
// view is not. The cell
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
// fixed except for one harness rotation: after each timed frame the
// per-lane and activity histories rotate by one sample untimed and the
// frame is re-drawn untimed as the new reference (the rotation must
// change it), so a chart memoized on its series fails here instead of
// timing hits. That untimed draw is the measuring tool's own frame,
// excluded by StopTimer; the timed figure is one frame.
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
	// The kept slice is counted independently, by kind, not by the
	// filter under test: a rebuild that kept everything would leave
	// feedView at feed length and still draw, so only this count tells
	// the scan from an append-all.
	wantKept := 0
	for _, l := range m.feed {
		if l.kind == normalize.Error {
			wantKept++
		}
	}
	if wantKept == 0 || wantKept == len(m.feed) {
		b.Fatalf("seeded feed keeps %d of %d lines: the filter scan needs a minority kept slice", wantKept, len(m.feed))
	}
	if m.feedDirty || len(m.feedView) != wantKept {
		b.Fatalf("first frame left the filtered feed unbuilt: dirty=%v view=%d want %d feed=%d", m.feedDirty, len(m.feedView), wantKept, len(m.feed))
	}
	if len(m.feed) == 0 {
		b.Fatal("seeded feed is empty: the filter scan the frame pays for never runs")
	}
	// The per-lane sparklines are the timed frame's own chart call:
	// renderLanes draws one only past a surviving counter column
	// (sparkW > 4) and laneStats drops its last segment whole on a
	// narrow pane. Probe it on the seeded model itself rather than
	// re-deriving renderLanes' tier constants here (a second copy
	// drifts): renderLanes at the frame's inner width must differ
	// from the same lanes with empty histories, or the sparkline
	// branch never ran and a regression in that one-row form passes
	// unseen while the tall BenchmarkChart verdict is read as
	// covering it.
	{
		inner := m.w - 4
		lanes := m.renderLanes(inner, 8)
		if lanes == "" {
			b.Fatal("probe lanes panel is empty: no sparkline can have drawn")
		}
		empty := make(map[string]*laneState, len(m.lanes))
		for label, l := range m.lanes {
			cp := *l
			cp.lines = nil
			empty[label] = &cp
		}
		saved := m.lanes
		m.lanes = empty
		blank := m.renderLanes(inner, 8)
		m.lanes = saved
		if lanes == blank {
			b.Fatal("probe lanes panel ignored lane histories: the per-lane sparkline branch never ran")
		}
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
		// Poison every gated cache the frame rebuilds, as the cell
		// widths above are dropped: a rebuild skipped after the first
		// frame would serve these values, and only a frame that
		// recomputes them matches the probe. The feed poison keeps one
		// stale error line (the kind the filter keeps), so a frame that
		// served the cache would draw it beside the real slice.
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
		// A chart memoized on its series would serve the probe drawing
		// while the histories moved under it. Rotate every history by
		// one sample and re-draw untimed: the next timed frame must
		// match the rotated draw, and the rotated draw must differ
		// from the probe, or a memo timed cache hits. The rotation is
		// the harness's own shift under StopTimer, never charged.
		for _, l := range m.lanes {
			if len(l.lines) > 1 {
				head := l.lines[0]
				copy(l.lines, l.lines[1:])
				l.lines[len(l.lines)-1] = head
				l.lineRate++
			}
		}
		if len(m.activity) > 1 {
			head := m.activity[0]
			copy(m.activity, m.activity[1:])
			m.activity[len(m.activity)-1] = head
		}
		rotated := m.View()
		if rotated == "" || rotated == wantFrame {
			b.Fatal("rotating the histories left the frame unchanged: a chart served its memoized drawing")
		}
		wantFrame = rotated
		// The dirty flags are the work: a frame that stopped rebuilding
		// either cache would leave its flag set and time a cache hit as a
		// faster rebuild. The probe above only covers the first frame.
		if m.orderDirty || m.feedDirty {
			b.Fatalf("frame left a rebuild dirty: order=%v feed=%v", m.orderDirty, m.feedDirty)
		}
		if len(m.feedView) != wantKept {
			b.Fatalf("filtered feed kept %d lines, want the seeded error slice of %d", len(m.feedView), wantKept)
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
// with: one chart at the lane history ring's width (120 columns) and eight
// rows, the activity panel's tallest height. The per-lane sparklines draw
// at the width the counter column leaves (view.go: sparkW when it exceeds
// four, one row), inside BenchmarkView's timed frame, so a regression in
// that call form is charged there; this benchmark times the tall form
// alone, and a verdict on it must not be read as a verdict on sparklines.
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
// again from rotation w on. Each full cycle therefore regenerates the
// series at a fresh phase, so a whole-series memo misses on every
// rotation: the per-iteration check below only proves the drawing
// changed from the previous round, which a repeat after w rounds
// passes while timing hits for every later round. The regeneration is
// progressive — the phase advances by a fraction of a radian per
// cycle, not by whole cycles — because chart quantizes the series to
// cells (peak scaling, dot rows, heat steps): a whole-radian phase
// shift re-quantizes to nearly the same drawing, and a memo keyed on
// it would hit again. The timed inputs are checked distinct not only
// in the probe below (first phase, first rotation, next phase) but
// every iteration against the drawing w+1 rounds ago, so a cycle that
// re-quantizes to a drawing already timed fails here instead of
// timing cache hits. The rotation runs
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
	// regeneration below is not changing the timed input. The phase
	// advances by 0.37 rad per cycle, a fraction no whole number of
	// cycles returns to: chart quantizes a whole-radian shift back to
	// nearly the same drawing (peak, dot rows, heat steps), so a
	// whole-cycle phase repeats its drawing within a few cycles and a
	// whole-series memo hits again. The probe checks the first step;
	// the loop below checks every cycle against the drawing w rounds
	// ago, so a later step that re-quantizes fails there instead.
	phase := func(cycle int) []float64 {
		out := make([]float64, w)
		for i := range out {
			out[i] = math.Sin(float64(i)/5+0.37*float64(cycle))*20 + 20
		}
		return out
	}
	if chart(phase(1), w, h) == chart(vals, w, h) {
		b.Fatal("chart ignored a regenerated series: the probe phase never changes the drawing past one cycle")
	}
	prev := chart(vals, w, h)
	// recent is a ring of the last w drawings, indexed by round: the
	// slot a round overwrites holds the drawing from exactly w rounds
	// ago, the repeat a full rotation cycle would serve. Holding the
	// sinks costs string comparisons under StopTimer, never a second
	// chart call.
	recent := make([]string, w)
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
		// The drawing w rounds ago is the repeat a whole-cycle memo
		// would serve: comparing only with prev passes it, since each
		// round differs from its predecessor while the cycle repeats.
		if ago := recent[(iter-1)%w]; ago != "" && chartSink == ago {
			b.Fatal("chart repeated the drawing from a full rotation ago: a whole-series memo would time cache hits from here")
		}
		recent[(iter-1)%w] = chartSink
		prev = chartSink
		b.StartTimer()
	}
	if len(chartSink) == 0 {
		b.Fatal("empty chart")
	}
}
