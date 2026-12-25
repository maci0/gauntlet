// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ui renders the live gauntlet dashboard, and the pick launcher.
//
// It follows one set of instrument rules on both screens: the screen
// is a cockpit, not a report. Live data is the brightest thing on it, chrome
// and grids stay dim, one hue means one agent everywhere, meters show their
// unlit remainder, and nothing is interpolated or faked when data is missing.
package ui

import (
	"cmp"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/termbg"
)

func init() { termbg.Restore() }

// SetMonochrome strips color from every style this package renders.
//
// lipgloss honors NO_COLOR and TERM=dumb on its own, but a command-line flag
// is invisible to that detection, so the command hands --no-color over here
// before either the launcher or the dashboard draws. Without it the flag
// would silence the plain reporter yet leave the TUI fully colored.
func SetMonochrome() {
	lipgloss.SetColorProfile(termenv.Ascii)
}

// Carried is what earlier processes of a run did in one directory.
type Carried struct {
	Loops   int // finished; the runner numbers its own from 1 again
	Results []runner.Result
	// Tokens and Thinking are the spend no result accounts for: commit and
	// conflict steps, and attempts that a retry replaced.
	Tokens, Thinking int
}

// Config describes the run the dashboard is watching.
type Config struct {
	Controls   func(dir string) ControlState
	Control    func(dir string, cmd runner.ControlCommand) error
	Version    string
	RunID      string
	Dirs       []string
	Agents     []string
	Reviews    []string
	Jobs       int
	StackedPRs bool
	Timeout    time.Duration
	Budget     time.Duration
	Started    time.Time
	// Carried is what earlier processes of this run did, by directory. A hot
	// reload or a resume continues one run, and the screen counts all of it, as
	// the summary does.
	Carried map[string]Carried

	// Now is the dashboard's clock: the model's first reading and the
	// end-of-run stamp come from it, while the redraw ticks carry their own
	// instant. Nil means time.Now. It is the same handle the runner and the
	// journal get, so one run reads one clock and a replay of a seeded run
	// draws the same frames.
	Now func() time.Time

	// OnFinish is the graceful quit: stop starting reviews, let the ones
	// running land their work, then end the run. Nil disables the key.
	OnFinish func()

	// OnRerun is called when the operator confirms a rerun. The dashboard
	// then closes, and the caller starts this process over with the same
	// arguments once the run has stopped. Nil disables the key.
	OnRerun func()
}

// now is the configured clock, or wall time, so every read in this package
// goes through one call site.
func (c Config) now() func() time.Time {
	if c.Now != nil {
		return c.Now
	}
	return time.Now
}

// New builds a dashboard fed by one subscription to the run's event bus.
func New(cfg Config, events <-chan runner.Event) *Dashboard {
	return newDashboard(events, newScreen(newPaced(newModel(cfg))))
}

// answerWait is how long after asking for the background a screen that closes
// still waits for the answer. One that came later would be typed at the shell.
const answerWait = 500 * time.Millisecond

// darkMsg redraws a screen whose background is known now.
type darkMsg struct{}

// newScreen is the program either screen runs in. It draws at once in the
// colors the environment suggests and asks the terminal which ones fit, so a
// terminal that never answers holds nothing up. The caller owns the signals:
// Bubble Tea's own handler would close the screen on a SIGINT that asks a run
// to finish.
func newScreen(m tea.Model, opts ...tea.ProgramOption) *tea.Program {
	opts = append(opts, tea.WithAltScreen(), tea.WithFPS(screenFPS), tea.WithoutSignalHandler())
	term := os.Getenv("TERM")
	lipgloss.SetHasDarkBackground(darkByEnv(os.Getenv("COLORFGBG")))
	// A multiplexer may be attached to several terminals or none, and without
	// color there is nothing to choose.
	if strings.HasPrefix(term, "screen") || strings.HasPrefix(term, "tmux") || lipgloss.ColorProfile() == termenv.Ascii {
		return tea.NewProgram(m, opts...)
	}
	var prog *tea.Program
	var asked time.Time
	answered := make(chan struct{})
	opts = append(opts, tea.WithInput(&termbg.Input{File: os.Stdin, Answer: func(dark bool) {
		lipgloss.SetHasDarkBackground(dark)
		close(answered)
		prog.Send(darkMsg{})
	}}), tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		if asked.IsZero() {
			// The first message: the terminal is in raw mode, so the answer
			// is not echoed.
			asked = time.Now()
			_, _ = os.Stdout.WriteString(termbg.Question)
		}
		if _, quit := msg.(tea.QuitMsg); quit {
			select {
			case <-answered:
			default:
				if left := answerWait - time.Since(asked); left > 0 {
					go func() {
						select {
						case <-answered:
						case <-time.After(left):
						}
						prog.Quit()
					}()
					return nil
				}
			}
		}
		return msg
	}))
	prog = tea.NewProgram(m, opts...)
	return prog
}

// darkByEnv reads the background from COLORFGBG, which some terminals set to
// the numbers of their colors, the background last. Dark without one.
func darkByEnv(colors string) bool {
	n, err := strconv.Atoi(colors[strings.LastIndexByte(colors, ';')+1:])
	if err != nil || n < 0 || n > 15 {
		return true
	}
	_, _, lightness := termenv.ConvertToRGB(termenv.ANSIColor(n)).Hsl()
	return lightness < 0.5
}

// screenFPS is how often the renderer wakes to look for a new frame, which it
// does whether or not there is one, on both screens. The dashboard's frames come
// at tickEvery and the launcher's from the keyboard, so this only bounds how
// long a keypress waits to show.
const screenFPS = 20

// paced is the model the program runs. Bubble Tea calls View after every
// message, so each line of a burst of agent output would draw a frame the next
// one replaces before it is shown. Here an event only marks the frame stale and
// the tick draws it; every other message (a key, a resize, the end of the run)
// draws at once.
type paced struct {
	*model
	frame string
	stale bool // an event arrived after frame was drawn
	armed bool // a frameMsg is on its way
}

// frameMsg draws a stale frame where no tick is due soon: a still screen ticks
// twice a minute, and a finished run not at all.
type frameMsg struct{}

func newPaced(m *model) *paced { return &paced{model: m, frame: m.View()} }

func (p *paced) View() string { return p.frame }

func (p *paced) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	sampled := p.lastSample
	_, cmd := p.model.Update(msg)
	switch msg.(type) {
	case eventMsg:
		p.stale = true
		if !p.armed && (p.done || motionStillNow()) {
			p.armed = true
			cmd = tea.Batch(cmd, tea.Tick(tickEvery, func(time.Time) tea.Msg { return frameMsg{} }))
		}
		return p, cmd
	case frameMsg:
		p.armed = false
		if !p.stale {
			return p, cmd
		}
	case tickMsg:
		// The meters, the chart and the clock move with the sample. A tick
		// between two samples has nothing new to draw.
		if !p.stale && p.lastSample.Equal(sampled) {
			return p, cmd
		}
	}
	p.frame, p.stale = p.model.View(), false
	return p, cmd
}

// tickEvery drives the redraw. Ten frames a second is enough to feel alive
// and cheap enough that the dashboard never competes with the agents for CPU.
const tickEvery = 100 * time.Millisecond

// motionTickEvery is the redraw gap under a motion accommodation: the frame
// then changes when a review event lands or a key is pressed, and this slow
// heartbeat keeps the elapsed clock and the timeout meters honest in between.
// Ten frames a second is the screen moving for as long as the run lasts, so
// the accommodation slows the repaint (space pauses the feed, not the frame).
// Half a minute is far below the rate at which the eye reads a screen as
// moving, and a run that prints nothing for that long has nothing new to
// show anyway.
const motionTickEvery = 30 * time.Second

// redrawEvery is the gap between unsolicited redraws. The accommodation is
// read (motionStillNow: the variables plus the m key's session override)
// each time a tick is armed rather than once at startup, so a variable
// exported after the run began still takes effect on the next tick, and
// pressing m on the moving screen itself, the one route a reader who
// exported nothing can take (WCAG 2.2.2), slows the repaint it asked to
// stop, not only the glyph. The override only ever holds true, so reading
// it here can never speed a screen the variables already stilled.
func redrawEvery() time.Duration {
	if motionStillNow() {
		return motionTickEvery
	}
	return tickEvery
}

// feedMax bounds the retained output feed. Memory stays proportional to what
// can be drawn and scrolled, not to what an agent printed.
const feedMax = 2000

// activitySamples is the width of the activity history ring, and
// laneSamples the width of the per-lane one drawn in a lane's own row.
const (
	activitySamples = 600
	laneSamples     = 120
)

// maxConflicts bounds the unmerged branches the dashboard keeps. A conflict is
// a branch that will not merge and stays on disk until a human takes it, so
// the list only grows, and a run left going with --max-loops 0 has no bound
// of its own: it grew for the life of the process, and the help overlay spent
// a screen of its fixed height on one line per conflict, pushing the key
// bindings it exists to document below the fold. The newest are kept, because
// they are the ones just produced and least likely to have been dealt with,
// and the count the bound dropped is stated wherever the list is drawn, so a
// short list never reads as the whole run. Every conflict is in the journal
// regardless.
const maxConflicts = 16

// activityRateFull is the lines/s that reads as the top of the heat ramp on
// the activity marker, so the color means the same thing every frame.
const activityRateFull = 50

// These dashboard states describe scheduling independently of an outcome.
const (
	statusPending     runner.Status = "pending"
	statusRunning     runner.Status = "running"
	statusDisabled    runner.Status = "disabled"
	statusPaused      runner.Status = "paused"
	statusUnscheduled runner.Status = "unscheduled"
)

type reviewState struct {
	status   runner.Status
	schedule runner.Status // from controls; status and runs come from events
	agentLbl string
	elapsed  time.Duration
	runs     int // finished runs of this review in this run, any status
}

func (r *reviewState) gridStatus() runner.Status {
	if r.schedule != "" && r.status != statusRunning {
		return r.schedule
	}
	return r.status
}

type laneState struct {
	label   string // the lane's key as drawn
	done    int
	failed  int
	tokens  int       // finished attempts only
	lines   []float64 // output lines per second, newest last
	pending float64
	// lineRate is the last sampled output rate, the figure the lane's
	// sparkline draws. A sparkline is a shape, so the number beside it is
	// what says the same thing in text (SC 1.1.1); it stays zero for a lane
	// that has printed nothing since the last sample, and a lane with no
	// samples yet shows neither.
	lineRate float64

	thinkTokens int       // finished attempts' reasoning share
	lastThinkAt time.Time // when the reasoning share last grew

	// runs are the reviews in flight, longest-running first: --jobs gives one
	// agent one per worker. fold derives the figures below from them.
	runs []laneRun

	// review, start, timeout and attempt are the longest-running review's, and
	// more counts the others beside it. With step set they are a step's.
	review  string
	step    bool
	start   time.Time
	timeout time.Duration
	attempt int // 1, or which retry of this review is running
	more    int
	// liveTokens is what the running reviews have reported so far, and
	// tokenRate is the measured throughput. Both are zero for agents that
	// only report usage when they exit: no rate is shown rather than a
	// made-up one.
	liveTokens   int
	liveReported bool // a running review has reported usage; until then a count is not a reading
	liveThinking int
	tokenRate    float64
}

// laneRun is one review in flight on an agent's row, or a step that is none
// (see runner.EvStepStart), which review then names. Its counts are the
// review's own running totals, so two of them must never share a baseline: the
// difference between two reviews' totals is not a rate.
type laneRun struct {
	worker       int // runner.Event.Lane
	agent        string
	review       string
	step         bool
	start        time.Time
	timeout      time.Duration // the attempt's limit, taken when it started
	attempt      int
	liveTokens   int
	liveReported bool
	liveThinking int
	lastTokens   int
	lastAt       time.Time
	tokenRate    float64
}

// run returns the review in flight on the event's worker, opening one for a
// worker that has none.
func (l *laneState) run(ev runner.Event) *laneRun {
	i := slices.IndexFunc(l.runs, func(r laneRun) bool { return r.worker == ev.Lane })
	if i < 0 {
		i = len(l.runs)
		l.runs = append(l.runs, laneRun{worker: ev.Lane, agent: ev.Agent})
	}
	return &l.runs[i]
}

// endRun forgets the agent's run on the event's worker, and any other agent's run
// of the same review there: a retry on another agent starts without an end for
// the first. A step there goes whoever ran it: its own end can be dropped, so the
// events that follow one end it too.
func (m *model) endRun(ev runner.Event) {
	for key, l := range m.lanes {
		l.runs = slices.DeleteFunc(l.runs, func(r laneRun) bool {
			if r.worker != ev.Lane || !r.step && r.agent != ev.Agent && r.review != ev.Review ||
				key != m.laneKey(runner.Event{Agent: r.agent, Dir: ev.Dir}) {
				return false
			}
			if ev.Kind == runner.EvReviewStart && r.review == ev.Review {
				// A retry. No event counts the tokens of the attempt it replaces.
				l.tokens, m.tokens = boundedToken(l.tokens, r.liveTokens), boundedToken(m.tokens, r.liveTokens)
				l.thinkTokens, m.thinking = boundedToken(l.thinkTokens, r.liveThinking), boundedToken(m.thinking, r.liveThinking)
			}
			return true
		})
		l.fold()
	}
}

// fold derives the row's live figures from the reviews in flight.
func (l *laneState) fold() {
	l.review, l.step, l.start, l.timeout, l.attempt, l.more = "", false, time.Time{}, 0, 0, 0
	l.liveTokens, l.liveReported, l.liveThinking, l.tokenRate = 0, false, 0, 0
	for _, r := range l.runs {
		switch {
		case r.review == "": // usage reported ahead of its review_start
		case l.review == "":
			l.review, l.step, l.start, l.timeout, l.attempt = r.review, r.step, r.start, r.timeout, r.attempt
		default:
			l.more++
		}
		l.liveTokens = boundedToken(l.liveTokens, r.liveTokens)
		l.liveReported = l.liveReported || r.liveReported
		l.liveThinking = boundedToken(l.liveThinking, r.liveThinking)
		l.tokenRate += r.tokenRate
	}
}

// feedFilter is how much of the feed is worth the screen right now. Four
// agents narrating at once bury the two lines that matter, so the feed can be
// narrowed without pausing it or losing what it already collected.
type feedFilter int

// feedFilters is the number of states the f key cycles over, not a state of
// its own: the feed toggles between everything and the signal in it.
const (
	feedAll     feedFilter = iota // everything the agents said
	feedSignal                    // errors, results, and diffs
	feedFilters                   // count, for cycling
)

const signalKindMask uint16 = 1<<normalize.Error |
	1<<normalize.Result |
	1<<normalize.DiffAdd |
	1<<normalize.DiffDel |
	1<<normalize.DiffMeta

func isSignalKind(k normalize.Kind) bool {
	return k < 16 && (signalKindMask&(1<<k)) != 0
}

// keep reports whether a line survives the current filter.
func (f feedFilter) keep(k normalize.Kind) bool {
	return f == feedAll || isSignalKind(k)
}

func (f feedFilter) label() string {
	// The label names what keep lets through, diffs included: a narrowed feed
	// that shows hunks under a title saying "results and errors" teaches the
	// reader the label is decorative.
	if f == feedSignal {
		return "results, errors, and diffs"
	}
	return ""
}

type feedLine struct {
	text               string
	kind               normalize.Kind
	agent, review, dir string
	repeat             int
	lane               int
}

type model struct {
	cfg   Config
	hues  *hueMap
	w, h  int
	ready bool

	order []string
	// maxRuns is the largest finish count any review carries, maintained in
	// EvReviewEnd beside r.runs. reviewCellWidth reads it each frame
	// instead of re-scanning every review for the same figure.
	maxRuns int
	reviews map[string]*reviewState
	lanes   map[string]*laneState
	laneOrd []string

	// Everything below is a view of the state above, rebuilt only when that
	// state changes: the frame runs ten times a second, and recomputing
	// constants each frame would buy nothing but jitter.
	sorted     []string       // order, sorted; stale while orderDirty
	orderDirty bool           // order grew and sorted must be rebuilt
	cellWidths map[string]int // review name -> terminal cells, names never change
	cellMax    int            // widest entry in cellWidths (0 = unmeasured); kept in reviewCellWidth so a frame does not re-scan every review for it
	// cellMeasured is how many leading entries of order cellWidths already
	// holds, so reviewCellWidth resumes at the first unmeasured name
	// instead of re-checking every cached name on every frame. Names only
	// append to order, so the measured prefix never shrinks.
	cellMeasured   int
	dirRaw         string // m.cfg.Dirs[0] corresponding to dirShort
	dirShort       string // sanitized, home-shortened dir label cached across frames
	frameMotionOff bool   // motionOff snapshot for the current View call
	frameMotionSet bool
	feedView       []feedLine // feed through the current filter, while feedDirty is false
	feedViewBuf    []feedLine // double-capacity backing buffer for amortized-O(1) feedView eviction
	feedLane       int
	feedDir        string
	feedDirty      bool // the feed or the filter changed; feedView must be rebuilt

	feed    []feedLine
	feedBuf []feedLine // double-capacity backing buffer for amortized-O(1) feed eviction
	// feedViewSeen is how many feed lines the cached feedView already
	// covers, so a push under a stable filter extends or shifts the cache
	// in O(1) instead of invalidating it for a full rebuild. Filter/lane
	// changes set feedDirty, which the next read rebuilds once.
	feedViewSeen int
	scroll       int
	filter       feedFilter
	paused       bool
	finishing    bool // a graceful quit was asked for and is draining
	help         bool
	helpScroll   int
	controls     *controlPanel
	done         bool
	controlIndex int
	controlDirs  map[string]*controlPanel
	dirTags      map[string]string
	laneKeys     map[laneKeyPair]string
	reloading    bool
	quitArmed    bool // q/esc was pressed once; a second press stops the run
	rerunArmed   bool // r was pressed; y starts the same command again, n declines
	// deadMsg answers a press whose handler this run was never given
	// (r with no OnRerun): the footer and help drop such a key, so
	// without a line the press looked dead. Header stateLabel carries
	// it until the next key, the way the launcher's boundMsg does.
	deadMsg string

	loop   int
	counts map[string]int
	// notStarted counts the reviews a stop reached first, which counts omits.
	notStarted int
	tokens     int
	// timedTokens is tokens's share from review ends that carried a usable
	// elapsed: the only tokens agentTime's seconds can faithfully rate.
	timedTokens int
	thinking    int
	agentTime   time.Duration
	ins, del    int
	haveLines   bool
	// outputSeen says an agent has printed something this run. The activity
	// marker draws n/a until the first line, which stands for a rate nothing
	// has been measured against: right for a run that has not started, and a
	// "nothing to read here" where a run that printed lines and then went
	// quiet is saying it sampled zero.
	outputSeen bool
	// conflicts is the unmerged branches this run left for a human, newest
	// last and bounded at maxConflicts, with conflictsDropped counting what
	// the bound left out.
	conflicts        []string
	conflictsDropped int
	activity         []float64
	liveRate         float64 // measured tok/s across the lanes reporting usage
	pendingRate      float64
	lastSample       time.Time
	now              time.Time
	tickOff          *atomic.Bool // drops the armed redraw tick
}

// program is the part of a tea.Program the dashboard drives.
type program interface {
	Send(tea.Msg)
	Run() (tea.Model, error)
	Quit()
	// Kill shuts the program down without waiting for it to drain, so it is
	// safe on a program Run was never entered on.
	Kill()
}

// Dashboard owns the terminal for the duration of a run.
type Dashboard struct {
	prog   program
	events <-chan runner.Event

	// done carries a request to deliver the end-of-run marker. It is a channel
	// rather than a method body because the program takes messages on an
	// unbuffered channel, and two senders into one are unordered: a Finish sent
	// from a second goroutine could overtake the run's last events.
	//
	// forwarded closes when the delivery goroutine returns, which is how a
	// caller that arrives late (or after the bus is closed) learns not to wait
	// for an acknowledgement that will never come.
	done      chan chan struct{}
	forwarded chan struct{}

	// released closes when the caller gives up on the program, and
	// releaseOnce keeps Release idempotent across the paths that both reach it.
	released    chan struct{}
	releaseOnce sync.Once
}

// newModel builds the dashboard state for one run.
func newModel(cfg Config) *model {
	// One reading for the model's clock, the activity sampler's baseline, and
	// a defaulted run start: three reads would put the run's first elapsed
	// figure and its first activity sample each a few microseconds off the
	// start they are measured from, for no gain.
	now := cfg.now()()
	m := &model{
		cfg: cfg, hues: &hueMap{},
		reviews: map[string]*reviewState{},
		lanes:   map[string]*laneState{},
		counts:  map[string]int{},
		now:     now, lastSample: now,
	}
	m.initControlDirs()
	if cfg.Started.IsZero() {
		m.cfg.Started = now
	}
	for _, r := range cfg.Reviews {
		if _, dup := m.reviews[r]; dup {
			continue // repeats are weight, not extra rows
		}
		m.reviews[r] = &reviewState{status: statusPending}
		m.order = append(m.order, r)
	}
	// Pre-seed the lanes so the panel shows its structure before the first
	// review starts. The keys must match laneKey, or the first event opens a
	// second row for the same agent.
	for _, a := range cfg.Agents {
		if len(cfg.Dirs) > 1 {
			for _, d := range cfg.Dirs {
				m.lane(m.laneKey(runner.Event{Dir: d, Agent: a}))
			}
		} else {
			m.lane(a)
		}
	}
	for _, dir := range cfg.Dirs {
		carried := cfg.Carried[dir]
		m.tokens = boundedToken(m.tokens, carried.Tokens)
		m.thinking = boundedToken(m.thinking, carried.Thinking)
		for _, r := range carried.Results {
			ev := runner.Event{
				Kind: runner.EvReviewEnd, Dir: dir, Review: r.Review, Agent: r.Agent.Label(), Branch: r.Branch,
				Status: r.Status, Tokens: r.Tokens, Thinking: r.Thinking, Elapsed: r.Elapsed.Seconds(),
			}
			if r.Status == runner.StatusConflict { // it passed, and then its branch did not merge
				ev.Status = runner.StatusOK
				m.apply(ev)
				ev.Kind, ev.Status = runner.EvMerge, runner.StatusConflict
			}
			m.apply(ev)
			if r.HaveLines {
				m.ins, m.del, m.haveLines = boundedToken(m.ins, r.Ins), boundedToken(m.del, r.Del), true
			}
		}
	}
	m.orderDirty = len(m.order) > 0 // pre-seeded rows are not in sorted yet
	return m
}

// newDashboard is New with the program supplied, so the message ordering
// between the bus and the end-of-run marker is testable without a terminal.
func newDashboard(events <-chan runner.Event, prog program) *Dashboard {
	d := &Dashboard{
		prog:      prog,
		events:    events,
		done:      make(chan chan struct{}),
		forwarded: make(chan struct{}),
		released:  make(chan struct{}),
	}
	// Started here, not in Run: Finish can be called from another goroutine
	// before Run is entered, and a forwarder that did not exist yet would let
	// the end-of-run marker land ahead of everything the bus had already
	// queued. Send parks on the program's unbuffered channel and returns
	// immediately once the program has shut down, so an early or late send is
	// safe either way. Only Run or Release shuts that program down: a run that
	// returns in between has to call Release, or the forwarder parks for good.
	go d.forward()
	return d
}

// forward hands the program's every message. Run events and the end-of-run
// marker share this one goroutine, so the marker follows the events the bus
// produced before it.
func (d *Dashboard) forward() {
	defer close(d.forwarded)
	for {
		select {
		case ev, ok := <-d.events:
			if !ok {
				return
			}
			d.prog.Send(eventMsg(ev))
		case ack := <-d.done:
			d.drain()
			d.prog.Send(doneMsg{})
			close(ack)
		case <-d.released:
			return
		}
	}
}

// drain moves everything already queued on the event channel into the program
// before a non-event message is delivered. Applied out of order, done stops the
// tick that samples the lanes, so the summary screen freezes one sample short
// and the last interval of agent output never reaches the meters.
func (d *Dashboard) drain() {
	for {
		select {
		case ev, ok := <-d.events:
			if !ok {
				return
			}
			d.prog.Send(eventMsg(ev))
		default:
			return
		}
	}
}

// Run displays the dashboard until the user quits or the run finishes.
func (d *Dashboard) Run() error {
	_, err := d.prog.Run()
	return err
}

// Finish tells the dashboard the run is over. The screen stays up so the final
// state can be read; q closes it. It returns once the marker is in front of the
// program, so the caller may print its summary knowing every event is applied.
func (d *Dashboard) Finish() {
	ack := make(chan struct{})
	select {
	case d.done <- ack:
	case <-d.forwarded:
		return
	}
	select {
	case <-ack:
	case <-d.forwarded:
	}
}

// Finishing shows that the run was asked to finish by something other than a
// key, such as a signal.
func (d *Dashboard) Finishing() { d.prog.Send(finishingMsg{}) }

// Quit closes the dashboard without waiting for a keypress. A hot reload uses
// it: the successor needs the terminal, and nobody is there to press q.
func (d *Dashboard) Quit() { d.prog.Quit() }

// Release shuts the program down and joins the forwarder, for a run that
// returns without ever entering Run. Only Run serves the program's unbuffered
// message channel, so a forwarder parked in Send is released by neither a
// Close on the bus nor Quit: it would hold the bus subscription, and every
// event the channel still carries, for the rest of the process. Release kills
// the program (which is what unparks Send) and then waits, so no message
// arrives after the caller believes the dashboard is gone. It is idempotent,
// and a no-op on a program Run has already shut down.
func (d *Dashboard) Release() {
	d.releaseOnce.Do(func() { close(d.released) })
	d.prog.Kill()
	<-d.forwarded
}

type eventMsg runner.Event
type tickMsg time.Time
type doneMsg struct{}
type finishingMsg struct{}

// tick arms the next redraw and drops the one already armed. The m key calls
// it too: a screen set moving again would otherwise sit out the rest of the
// still screen's half minute first.
func (m *model) tick() tea.Cmd {
	if m.tickOff != nil {
		m.tickOff.Store(true)
	}
	off := new(atomic.Bool)
	m.tickOff = off
	return tea.Tick(redrawEvery(), func(t time.Time) tea.Msg {
		if off.Load() {
			return nil
		}
		return tickMsg(t)
	})
}

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.tick()}
	for dir := range m.controlDirs {
		cmds = append(cmds, m.refreshControlDir(dir))
	}
	return tea.Batch(cmds...)
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h, m.ready = msg.Width, msg.Height, true
		return m, nil

	case tickMsg:
		if m.done {
			return m, nil
		}
		m.now = time.Time(msg)
		m.sampleActivity()
		if !m.now.Before(m.controls.nextPoll) {
			return m, tea.Batch(m.tick(), m.refreshControls())
		}
		return m, m.tick()

	case doneMsg:
		if !m.done {
			m.now = m.cfg.now()()
			m.sampleActivity()
			for _, l := range m.lanes {
				l.lineRate = 0 // the frame stays, and nothing prints any more
			}
			m.done, m.quitArmed = true, false // nothing is left to stop
			return m, m.refreshControls()
		}
		return m, nil

	case finishingMsg:
		m.finishing = true
		return m, nil

	case eventMsg:
		ev := runner.Event(msg)
		if motionStillNow() {
			// The still screen's clock stands for up to motionTickEvery, and
			// apply reads a review's start and every token rate from it.
			m.now = m.cfg.now()()
		}
		m.apply(ev)
		if p := m.controlDirs[ev.Dir]; p != nil {
			if ev.Kind == runner.EvRunEnd {
				p.finished = true
			}
			if ev.Control != nil || ev.Kind == runner.EvRunEnd {
				return m, m.refreshControlDir(ev.Dir)
			}
		}
		return m, nil

	case controlSnapshotMsg:
		p := m.controlDirs[msg.dir]
		if p == nil {
			return m, nil
		}
		p.refreshing = false
		if msg.revision == p.revision {
			m.applyControlSnapshot(msg.dir, msg.state)
		}
		return m, nil

	case controlResultMsg:
		p := m.controlDirs[msg.dir]
		if p == nil {
			return m, nil
		}
		p.pending = false
		m.applyControlSnapshot(msg.dir, msg.state)
		if msg.err != nil {
			p.feedback = "Error: " + normalize.Display(msg.err.Error())
			// A refused editor value reopens with what was typed still
			// in it, so correcting it is an edit, not a retype. A panel
			// the reader left (another directory, closed controls)
			// keeps the refusal in its feedback only.
			if msg.input != nil && p == m.controls && p.open && p.input == nil {
				p.input, p.value = msg.input, msg.value
			}
		} else {
			p.feedback = controlActionLabel(msg.command.Action) + " applied"
			if msg.command.Action == "jobs" {
				p.jobs, _ = strconv.Atoi(msg.command.Value)
			}
		}
		return m, nil

	case tea.KeyMsg:
		if m.controls.open {
			if handled, cmd := m.controlKey(msg); handled {
				return m, cmd
			}
		}
		if m.help {
			// The overlay owns the screen: a keypress acting on the hidden
			// dashboard changes state nobody can see, so it answers only its
			// closing keys. q here closes the overlay; it does not stop the run.
			// m is the exception: it acts on the overlay the reader is looking
			// at (the glyph freezes behind it), so the stop stays reachable
			// from the help that names it.
			switch msg.String() {
			case "q", "ctrl+c", "esc", "?", "h":
				m.help = false
			case "m":
				toggleMotionStill()
				return m, m.tick()
			default:
				m.helpScroll = scrollHelp(m.helpScroll, msg.String(), m.helpLines(), m.w, m.h)
			}
			return m, nil
		}
		key := msg.String()
		// Any other key takes a dead-key answer back, the way the
		// launcher's boundMsg goes: the line answers its own press only.
		m.deadMsg = ""
		// The rerun ask owns the screen the way the help overlay does: a key
		// that also pauses or stops would answer a question the reader has
		// not decided. y starts the same command again, n and esc decline,
		// and ctrl+c declines too so it cannot begin a finish by accident.
		if m.rerunArmed {
			switch key {
			case "y", "Y":
				if m.cfg.OnRerun != nil {
					m.cfg.OnRerun()
				}
				return m, tea.Quit
			case "n", "N", "esc", "ctrl+c":
				m.rerunArmed = false
			}
			return m, nil
		}
		if key != "q" && key != "esc" {
			m.quitArmed = false
		}
		// Keys that work at every terminal size, including the narrow fallback.
		switch key {
		case "q":
			// q while the run is live is a hard stop. One press arms it so an
			// accidental tap does not kill reviews; a second press, or q
			// after the run has finished or is already draining, closes.
			if m.done || m.finishing || m.quitArmed {
				return m, tea.Quit
			}
			m.quitArmed = true
			return m, nil
		case "esc":
			switch {
			case m.quitArmed:
				m.quitArmed = false
			case m.paused:
				m.paused, m.scroll = false, 0
			case m.scroll > 0:
				m.scroll = 0
			case m.feedLane != 0:
				m.filterFeedLane(0, "")
			case m.done || m.finishing:
				return m, tea.Quit
			}
			return m, nil
		case "enter":
			if m.done {
				return m, tea.Quit
			}
			return m, nil
		case "ctrl+c":
			if m.done {
				return m, tea.Quit
			}
			// Staged like the terminal's Ctrl-C: the first asks for the
			// graceful quit the `s` key makes, the second closes the
			// dashboard, which stops the run.
			if m.cfg.OnFinish != nil && !m.finishing {
				m.finishing = true
				m.cfg.OnFinish()
				return m, nil
			}
			return m, tea.Quit
		case "c":
			if m.cfg.Controls != nil {
				m.controls.open = true
				return m, m.refreshControls()
			}
		case "s":
			// Asking twice changes nothing, so the screen says it once and
			// keeps saying it in the header until the run ends.
			if m.cfg.OnFinish != nil && !m.finishing && !m.done {
				m.finishing = true
				m.cfg.OnFinish()
			}
			return m, nil
		case "m":
			// Stopping the motion from the screen that is moving (SC 2.2.2):
			// the glyph holds one frame from this press on. toggleMotionStill
			// never forces motion on a run whose shell asked for still, so a
			// second press clears only the session override.
			toggleMotionStill()
			return m, m.tick()
		case "?", "h":
			m.help, m.helpScroll = !m.help, 0
			return m, nil
		case "r":
			// One press asks. The same command starts again only on y, so a
			// stray r cannot stop the reviews that are running. With no
			// rerun wired the press answers why on the header instead of
			// looking dead: the footer and help already drop the key.
			if m.cfg.OnRerun != nil {
				m.rerunArmed = true
			} else {
				m.deadMsg = "r: this run cannot be run again"
			}
			return m, nil
		}
		// Below the full frame's size the fallback draws no feed, so the keys
		// that act only on it (pause, scroll, filter) have nothing on screen
		// to show their effect on; a pause or scroll taken at full size still
		// clears with esc, which the fallback names.
		if m.ready && (m.w < minDashboardW || m.h < minDashboardH) {
			return m, nil
		}
		switch key {
		case " ":
			if !m.done {
				m.paused = !m.paused
				if !m.paused {
					m.scroll = 0
				}
			}
		case "j", "down":
			m.scroll = max(0, m.scroll-1)
		case "k", "up":
			m.scroll = min(m.scroll+1, max(0, m.feedViewLen()-1))
		case "pgdown", "pagedown":
			_, _, _, feedH := m.sectionHeights()
			m.scroll = max(0, m.scroll-max(feedH-1, 1))
		case "pgup", "pageup":
			_, _, _, feedH := m.sectionHeights()
			m.scroll = min(m.scroll+max(feedH-1, 1), max(0, m.feedViewLen()-1))
		case "g", "home":
			m.scroll = max(0, m.feedViewLen()-1)
		case "G", "end":
			m.scroll = 0
		case "f":
			m.filter = (m.filter + 1) % feedFilters
			m.feedDirty = true // the line count changed under the scrollback
			m.scroll = 0
		}
	}
	return m, nil
}

// sampleActivity folds the lines seen since the last tick into the history
// ring, as a per-second rate.
func (m *model) sampleActivity() {
	elapsed := m.now.Sub(m.lastSample).Seconds()
	if elapsed < 0 {
		m.lastSample = m.now
		return
	}
	if elapsed < 0.2 {
		return
	}
	m.lastSample = m.now
	m.activity = appendRing(m.activity, m.pendingRate/elapsed, activitySamples)
	m.pendingRate = 0
	for _, l := range m.lanes {
		l.lineRate = l.pending / elapsed
		l.lines = appendRing(l.lines, l.lineRate, laneSamples)
		l.pending = 0
	}
}

// boundedToken folds one reported figure into a dashboard total. A figure
// past the parsers' 1<<40 bound is no measurement (an agent's prose, a
// replayed journal row), and the sum saturates at the bound rather than
// wrapping negative: the journal index refuses the same figures, so the
// dashboard and the index must not disagree about one row. A hostile total
// past the bound saturates to it rather than folding through int64: total
// is only ever a prior boundedToken result, but a total at int64's edge
// would overflow the sum to a negative that min then kept.
func boundedToken(total, add int) int {
	if total < 0 {
		total = 0
	}
	if int64(total) >= maxTokenFigure {
		return maxTokenFigureValue
	}
	if add <= 0 || int64(add) > maxTokenFigure {
		return total
	}
	sum := min(int64(total)+int64(add), maxTokenFigure)
	if sum > int64(math.MaxInt) {
		return math.MaxInt
	}
	return int(sum)
}

// maxTokenFigure is the parsers' per-figure bound as a value, so the
// comparison and the saturation stay int64 on every word size. A const,
// not a var, so nothing can move the bound under two dashboards in one process.
const maxTokenFigure int64 = 1 << 40

// maxTokenFigureValue is the bound as an int value: int(constant) is a
// constant conversion the compiler rejects on a 32-bit target even in a
// dead branch, where converting the variable is a defined conversion.
// Where int never reaches the bound the saturated total is MaxInt, the
// same refusal: no dashboard total a 32-bit int could hold is past it.
var maxTokenFigureValue = func() int {
	bound := maxTokenFigure
	if int64(math.MaxInt) >= bound {
		return int(bound)
	}
	return math.MaxInt
}()

func appendRing(vals []float64, v float64, maxLen int) []float64 {
	if maxLen <= 0 {
		return vals[:0]
	}
	if len(vals) >= maxLen {
		// Shift in place: appending past the cap and reslicing left the
		// backing array drifting forward and regrowing, where the retained
		// samples are the ring's whole content.
		copy(vals, vals[1:])
		vals[len(vals)-1] = v
		return vals
	}
	return append(vals, v)
}

// runningOn names an agent the review is still running on, or "": another
// directory or worker can hold the same review when one of them ends.
func (m *model) runningOn(review string) string {
	for _, key := range m.laneOrd {
		for _, r := range m.lanes[key].runs {
			if r.review == review {
				return r.agent
			}
		}
	}
	return ""
}

func (m *model) apply(ev runner.Event) {
	switch ev.Kind {
	case runner.EvLoopStart, runner.EvLoopEnd:
		ev.Loop += m.cfg.Carried[ev.Dir].Loops
	}
	switch ev.Kind {
	case runner.EvLoopStart:
		if len(m.cfg.Dirs) > 1 {
			m.loop = max(m.loop, ev.Loop)
			break
		}
		// A new loop resets the grid: pending again, results kept in counters.
		// The first one may continue a loop in which reviews already ended.
		first := m.loop == 0
		m.loop = ev.Loop
		for _, r := range m.reviews {
			if r.status != statusRunning && (!first || r.runs < ev.Loop) {
				r.status = statusPending
			}
		}
	case runner.EvLoopEnd:
		// A --jobs run starts a later loop before an earlier one ends.
		m.loop = max(m.loop, ev.Loop)
		if ev.Ins != nil && ev.Del != nil {
			m.ins = boundedToken(m.ins, *ev.Ins)
			m.del = boundedToken(m.del, *ev.Del)
			m.haveLines = true
		}
	case runner.EvReviewStart:
		r := m.review(ev.Review)
		r.status, r.agentLbl = statusRunning, ev.Agent
		m.endRun(ev)
		if l := m.lane(m.laneKey(ev)); l != nil {
			// m.now, not ev.Time: the elapsed column and the timeout meter mirror a
			// monotonic timer, and a journal's stamp steps with the wall clock.
			// sampleRate reads the same clock, and treats a zero one as no
			// measurement.
			if len(l.runs) == 0 {
				l.lastThinkAt = time.Time{}
			}
			*l.run(ev) = laneRun{worker: ev.Lane, agent: ev.Agent, review: ev.Review, start: m.now, attempt: ev.Attempt, lastAt: m.now,
				timeout: m.controlDirs[ev.Dir].limit("timeout", m.cfg.Timeout)}
			l.fold()
			m.liveRate = m.aggregateRate()
		}

	case runner.EvStepStart:
		m.endRun(ev)
		if l := m.lane(m.laneKey(ev)); l != nil {
			name := ev.Text
			if ev.Review != "" {
				name += ": " + ev.Review
			}
			*l.run(ev) = laneRun{worker: ev.Lane, agent: ev.Agent, review: name, step: true, start: m.now}
			l.fold()
		}
	case runner.EvStepEnd, runner.EvCommit:
		m.endRun(ev)
		if l := m.lane(m.laneKey(ev)); l != nil && ev.Kind == runner.EvStepEnd {
			l.tokens, m.tokens = boundedToken(l.tokens, ev.Tokens), boundedToken(m.tokens, ev.Tokens)
			l.thinkTokens, m.thinking = boundedToken(l.thinkTokens, ev.Thinking), boundedToken(m.thinking, ev.Thinking)
		}

	case runner.EvUsage:
		if l := m.lane(m.laneKey(ev)); l != nil {
			// The rate window runs on the model's clock at arrival, for the
			// same reason lane.start does: ev.Time is a wall stamp off the
			// run clock, and a step in it (an NTP correction, a DST offset
			// change, a stamp against m.now's zone) stretches or rewinds
			// the denominator the rate divides by. m.now is refreshed by
			// the tick at most one redraw stale, which bounds the window
			// error the way it bounds lane.start's.
			at := m.now
			if at.IsZero() {
				at = ev.Time
			}
			r := l.run(ev)
			// A figure past the parser bound is no measurement: storing it
			// would make the next delta overflow into a phantom rate.
			if ev.Thinking > r.liveThinking && boundedToken(0, ev.Thinking) == ev.Thinking {
				r.liveThinking = ev.Thinking
				l.lastThinkAt = at
			}
			tokens := ev.Tokens
			if boundedToken(0, tokens) != tokens {
				tokens = r.lastTokens
			}
			r.liveTokens = tokens
			r.liveReported = true
			r.sampleRate(tokens, at)
			l.fold()
			m.liveRate = m.aggregateRate()
		}
	case runner.EvReviewEnd:
		if ev.NeverStarted() {
			m.notStarted++
			break // its cell keeps what it said, pending or an earlier loop's outcome
		}
		r := m.review(ev.Review)
		// An empty status is publication metadata recovered without launching
		// an agent, not an outcome: runner.Stats.fold and the journal index
		// skip it in their tallies, so the dashboard must not count it, grow
		// the review's run count, or overwrite its grid status (which would
		// read as pending). Tokens and elapsed below still fold: fold adds
		// those before its empty-status return.
		if ev.Status != "" {
			r.status = ev.Status
			r.runs++
			m.maxRuns = max(m.maxRuns, r.runs)
		}
		// Cleared first, so a run that reports no usable duration (zero, a
		// NaN, a value past the nanosecond range) does not leave the previous
		// run of the same name standing: agentTime would then carry that
		// duration a second time and the average tok/s would divide a
		// whole run's tokens by a time it never took.
		r.elapsed = 0
		if d, ok := humanize.Seconds(ev.Elapsed); ok {
			r.elapsed = d
		}
		if ev.Status != "" {
			m.counts[string(ev.Status)]++
		}
		m.tokens = boundedToken(m.tokens, ev.Tokens)
		m.thinking = boundedToken(m.thinking, ev.Thinking)
		// Saturate like runner.addElapsed: two near-maximum durations from a
		// replayed journal wrap a plain sum negative, and the footer then
		// reads the longest run as no rate at all. A negative accumulator
		// is no duration either: it reads as zero and takes this run's
		// duration, as addElapsed reads the pair.
		if r.elapsed > 0 {
			if m.agentTime <= 0 {
				m.agentTime = r.elapsed
			} else if m.agentTime > time.Duration(math.MaxInt64)-r.elapsed {
				m.agentTime = time.Duration(math.MaxInt64)
			} else {
				m.agentTime += r.elapsed
			}
			m.timedTokens = boundedToken(m.timedTokens, ev.Tokens)
		}
		m.endRun(ev)
		if l := m.lane(m.laneKey(ev)); l != nil {
			if ev.Status != "" && ev.Status != runner.StatusInterrupted {
				l.done++
			}
			l.tokens = boundedToken(l.tokens, ev.Tokens)
			l.thinkTokens = boundedToken(l.thinkTokens, ev.Thinking)
			if ev.Status.Failed() {
				l.failed++
			}
			m.liveRate = m.aggregateRate()
		}
		if agent := m.runningOn(ev.Review); agent != "" {
			r.status, r.agentLbl = statusRunning, agent
		}
	case runner.EvMerge, runner.EvPullRequest:
		if ev.NotLanded() {
			m.counts[string(runner.StatusOK)]--
			m.counts[string(ev.Status)]++
			if r := m.review(ev.Review); r.status == runner.StatusOK {
				r.status = ev.Status // else it runs again, or a new loop has reset it
			}
			if l := m.lane(m.laneKey(ev)); l != nil {
				if ev.Status == runner.StatusInterrupted {
					l.done--
				} else {
					l.failed++
				}
			}
		}
		if ev.Kind == runner.EvPullRequest {
			break
		}
		m.endRun(ev)
		if ev.Status == runner.StatusConflict {
			entry := reviewShort(ev.Review) + " (" + ev.Branch + ")"
			if !strings.HasPrefix(ev.Branch, "gauntlet/") {
				// The --merge-into step: the work is on the first branch.
				entry = ev.Review + " into " + ev.Branch
			}
			if len(m.cfg.Dirs) > 1 {
				// The run cuts the same branch names in every directory.
				entry += " @" + m.directoryTag(ev.Dir)
			}
			if entry = normalize.Display(entry); !slices.Contains(m.conflicts, entry) {
				m.conflicts = append(m.conflicts, entry)
				if len(m.conflicts) > maxConflicts {
					m.conflicts = slices.Delete(m.conflicts, 0, 1)
					m.conflictsDropped++
				}
			}
		}
	case runner.EvReload:
		m.reloading = true
		m.pushFeed(feedLine{text: ev.Text, kind: normalize.Result})
	case runner.EvLog:
		m.pushFeed(feedLine{text: ev.Text, kind: LogKind(ev.Text), review: "runner", lane: ev.Lane, dir: ev.Dir})
	case runner.EvOutput:
		m.outputSeen = true
		m.pendingRate++
		if l := m.lane(m.laneKey(ev)); l != nil {
			l.pending++
		}
		m.pushFeed(feedLine{
			text: ev.Text, kind: ev.LineKind, agent: ev.Agent,
			review: ev.Review, repeat: ev.Repeat, lane: ev.Lane, dir: ev.Dir,
		})
	}
}

// rateWindow is the shortest gap between two usage reports that can produce a
// rate. Shorter than that is the same burst of tokens, not a new one.
const rateWindow = 500 * time.Millisecond

// The weights of the throughput average: how much of the reading shown so far
// carries over, and how much of the reading just taken is new. They sum to 1,
// so the number stays in the range of rates actually measured.
const (
	rateWeightPrev = 0.6
	rateWeightNew  = 0.4
)

// sampleRate folds one usage report into the review's measured throughput. The
// first report, and any report whose clock runs backwards, only moves the
// baseline: there is nothing to measure a rate against. A poisoned seed is
// also cleared on that baseline move, not only on the next positive delta:
// fold and aggregateRate read tokenRate between reports, so a NaN or +Inf
// left standing renders "n/a tok/s live" (or suppresses every other lane's
// live rate) for a lane with nothing to measure.
func (r *laneRun) sampleRate(tokens int, at time.Time) {
	poisoned := r.tokenRate <= 0 || math.IsNaN(r.tokenRate) || math.IsInf(r.tokenRate, 0)
	if poisoned {
		r.tokenRate = 0
	}
	if r.lastAt.IsZero() || at.Before(r.lastAt) {
		r.lastTokens, r.lastAt = tokens, at
		return
	}
	dt := at.Sub(r.lastAt).Seconds()
	if dt < rateWindow.Seconds() {
		return
	}
	// Compare before subtracting: a baseline at MaxInt against a small
	// report wraps the int subtraction positive and reads as phantom
	// growth, and int64 widening wraps at the same corner (MaxInt64+5).
	// The growth arm below then only sees a delta in [1, MaxInt64],
	// whose float conversion cannot overflow.
	if tokens <= r.lastTokens {
		// No growth is no measurement, not a zero: keep the last measured
		// rate standing. A poisoned seed was already cleared above.
		r.lastTokens, r.lastAt = tokens, at
		return
	}
	// Smooth just enough that the number is readable without hiding a
	// real change. The weights say how much of the new reading the
	// number carries.
	rate := float64(int64(tokens)-int64(r.lastTokens)) / dt
	// Reseed rather than smooth on any reading no measurement yields:
	// a non-finite or negative seed would otherwise carry through
	// every later blend, since none of the weights is zero, and the
	// aggregate would report it as a live rate. rate itself is finite
	// here: dt >= rateWindow and the guarded delta is at most
	// MaxInt64, so the quotient stays far below +Inf.
	if poisoned {
		r.tokenRate = rate
	} else {
		r.tokenRate = rateWeightPrev*r.tokenRate + rateWeightNew*rate
	}
	r.lastTokens, r.lastAt = tokens, at
}

// aggregateRate sums the measured throughput of every lane that reports it.
func (m *model) aggregateRate() float64 {
	total := 0.0
	for _, key := range m.laneOrd {
		total += m.lanes[key].tokenRate
	}
	return total
}

func (m *model) review(name string) *reviewState {
	if r, ok := m.reviews[name]; ok {
		return r
	}
	r := &reviewState{status: statusPending}
	m.reviews[name] = r
	m.order = append(m.order, name)
	m.orderDirty = true
	return r
}

func (m *model) directoryTag(dir string) string {
	return cmp.Or(m.dirTags[dir], filepath.Base(dir))
}

type laneKeyPair struct {
	agent, dir string
}

// laneKey identifies the row an event belongs to. One agent working two
// directories is two lanes: sharing a row would make each overwrite the
// other's current review.
func (m *model) laneKey(ev runner.Event) string {
	if len(m.cfg.Dirs) < 2 || ev.Dir == "" {
		return ev.Agent
	}
	k := laneKeyPair{agent: ev.Agent, dir: ev.Dir}
	if key, ok := m.laneKeys[k]; ok {
		return key
	}
	if m.laneKeys == nil {
		m.laneKeys = make(map[laneKeyPair]string, len(m.cfg.Dirs))
	}
	key := ev.Agent + " @" + m.directoryTag(ev.Dir)
	m.laneKeys[k] = key
	return key
}

func (m *model) lane(label string) *laneState {
	if label == "" {
		return nil
	}
	if l, ok := m.lanes[label]; ok {
		return l
	}
	l := &laneState{label: normalize.Sanitize(label)}
	m.lanes[label] = l
	m.laneOrd = append(m.laneOrd, label)
	m.hues.slot(label)
	return l
}

func compactFeed(src []feedLine, buf *[]feedLine, minCap int, l feedLine) []feedLine {
	need := max(minCap, 2*(len(src)+1))
	if cap(*buf) < need {
		*buf = make([]feedLine, need)
	}
	out := (*buf)[:len(src)+1]
	copy(out, src)
	out[len(src)] = l
	clear((*buf)[len(src)+1:])
	return out
}

func (m *model) pushFeed(l feedLine) {
	// The feed mixes pre-normalized agent output with log lines that carry
	// fragments of a possibly hostile repository (git stderr, merge output,
	// prompt names). Every line is sanitized here, once, so nothing reaches
	// the terminal able to drive it; visible text is untouched.
	l.text = normalize.Sanitize(l.text)
	var evicted feedLine
	trimmed := len(m.feed) >= feedMax
	if trimmed {
		evicted = m.feed[0]
		if cap(m.feed) > len(m.feed) {
			// Advance the window in O(1) inside the 2*feedMax backing array;
			// clear the vacated slot so evicted strings are collectable.
			m.feed[0] = feedLine{}
			m.feed = append(m.feed[1:], l)
		} else {
			// Compact once every feedMax pushes: amortized O(1).
			m.feed = compactFeed(m.feed[1:], &m.feedBuf, 2*len(m.feed), l)
		}
	} else {
		m.feed = append(m.feed, l)
	}
	// Maintain the cached filtered view in O(1) when it still covers every
	// prior line: one keep check on the new line (and on the evicted oldest
	// line when full) replaces invalidating the cache and rescanning all
	// feedMax lines on the next frame.
	keepNew := m.keepFeedLine(&l)
	switch {
	case trimmed && !m.feedDirty && m.feedViewSeen == len(m.feed) && (m.filter != feedAll || m.feedLane != 0):
		if m.keepFeedLine(&evicted) {
			if len(m.feedView) == 0 || m.feedView[0] != evicted {
				m.feedDirty, m.feedViewSeen = true, 0
				break
			}
			m.feedView[0] = feedLine{}
			m.feedView = m.feedView[1:]
		}
		if keepNew {
			if cap(m.feedView) == len(m.feedView) && len(m.feedView) > 0 {
				m.feedView = compactFeed(m.feedView, &m.feedViewBuf, 2*feedMax, l)
			} else {
				m.feedView = append(m.feedView, l)
			}
		}
	case trimmed:
		m.feedDirty, m.feedViewSeen = true, 0
	case !m.feedDirty && m.feedViewSeen == len(m.feed)-1:
		if keepNew {
			m.feedView = append(m.feedView, l)
		}
		m.feedViewSeen = len(m.feed)
	default:
		m.feedDirty = true
	}
	// A paused or scrolled-back reader holds their place: the viewport stays
	// anchored to the lines it shows while history grows underneath, and
	// nothing printed during a pause is discarded.
	if (m.paused || m.scroll > 0) && keepNew {
		// A length, not the view: feedViewLen is feedTitle's own count
		// (len(feed) under feedAll, the cached filtered view otherwise), so
		// this and the scroll keys read only the number they need instead of
		// materializing the slice.
		m.scroll = min(m.scroll+1, max(m.feedViewLen()-1, 0))
	}
}
