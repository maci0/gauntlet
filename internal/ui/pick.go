// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// The launcher: the screen `gauntlet pick` opens so a run can be composed
// without knowing the flags first. It decides nothing on its own. What it
// produces is an argv, which the caller runs through the same parser every
// other invocation goes through, and which it shows on screen the whole time
// so the flags are learned rather than hidden.
//
// It is drawn as the dashboard is drawn, with the same instruments: the
// wordmark and a spread header, titled instrument panels, one hue per agent
// everywhere it appears, and meters that show their unlit remainder. The two
// screens are the same cockpit at two moments, so they read the same way.

package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rivo/uniseg"

	"github.com/maci0/gauntlet/internal/fuzzy"
)

// PickConfig is what the launcher needs to know about this machine: what can
// be reviewed, what can review it, and how much of it can run at once.
type PickConfig struct {
	Dir       string      // the directory the composed run will review
	PromptDir string      // custom prompt directory, empty for bundled
	Groups    []PickGroup // review sets, in display order
	Agents    []string    // installed agent labels, empty when none were found
	Branch    string      // the branch the reviews would run on, "" off a branch
	Merge     []string    // other local branches, as merge targets
	Dirty     bool        // tracked files have uncommitted changes, which worktrees refuse
	CPUs      int         // the concurrency meter is drawn against this
	Version   string
	// Reserved are the words --reviews reads as something other than a
	// review name: the set names and the suggest keyword. The launcher
	// abbreviates a selection by dropping the "-review" suffix, and the
	// caller resolves sets before review names, so a stem that lands on one
	// of these has to be written out in full. Passed in rather than looked
	// up here: nothing under internal/ui imports the prompt catalog.
	Reserved []string
	// FastSuggest is the --suggest-agent value that picks reviews from file
	// signals instead of asking a model. Empty omits that choice. Passed in
	// rather than looked up here: pick.go imports neither internal/evidence
	// nor internal/runner.
	FastSuggest string
}

// PickGroup is one collapsible category: a review set and the members of it
// that exist in this prompt directory.
type PickGroup struct {
	Name    string
	Reviews []PickReview
}

// PickReview is one review as the launcher shows it: what it is called, what
// it does, and whether it came from the reviewed tree rather than the
// bundled set.
type PickReview struct {
	Name    string
	Desc    string
	Project bool
}

// Pick runs the launcher. It returns the argv of the composed run, or ok=false
// when the user left without launching anything.
func Pick(cfg PickConfig) (argv []string, ok bool, err error) {
	p := newPicker(cfg)
	out, err := tea.NewProgram(p, tea.WithAltScreen()).Run()
	if err != nil {
		return nil, false, err
	}
	done, _ := out.(*picker)
	if done == nil || !done.launch {
		return nil, false, nil
	}
	return done.argv(), true, nil
}

// pane is which column has the keyboard.
type pane int

const (
	paneReviews pane = iota
	paneAgents
	paneOptions
	paneCount
)

// optKind is how one row of the run pane behaves.
type optKind int

const (
	optToggle optKind = iota // on or off
	optCount                 // a number with a floor of one
	optCycle                 // one of a list of values
)

type option struct {
	kind   optKind
	label  string
	help   string
	flag   string   // what it contributes to the argv
	values []string // optCycle: the choices, values[0] being "unset"
	on     bool
	n      int
	idx    int
}

// rowKind distinguishes the one-off suggest row from the review tree.
type rowKind int

const (
	rowSuggest rowKind = iota
	rowGroup
	rowReview
)

// row is one line of the reviews pane.
type row struct {
	kind   rowKind
	group  int
	review PickReview
}

type picker struct {
	cfg    PickConfig
	hues   *hueMap
	w, h   int
	ready  bool
	launch bool

	focus pane

	// quitArmed is q or esc pressed once: the composed run is discarded on the
	// second press of the same key, and any other key takes it back. The
	// dashboard arms q for the same reason, and here it costs a screenful of
	// picking rather than a run. quitKey is the key that armed it, so the
	// status line and the legend can name the press that is being asked for
	// and the one that takes it back.
	quitArmed bool
	quitKey   string

	// enterBlocked is set when enter is pressed while blocked(): the reason
	// is already on the status line, but a reader who pressed enter without
	// looking there hears nothing at all. The status line then names the
	// press and the fix instead of the cursor row, until any other key
	// takes it back, the way an armed quit is taken back.
	enterBlocked bool

	// boundMsg is set when a press cannot do what it asks: +/- at the
	// concurrency ceiling, where the meter is already full, +/- under
	// stacked PRs, which own the count, a space or arrow on a row that
	// cannot apply yet, or a on the run pane, which holds switches rather
	// than a selection to take. Either press looked dead,
	// indistinguishable from a hung key. The status line names what
	// stopped it, until any other key takes it back, the way
	// enterBlocked is taken back.
	boundMsg string

	suggest  bool            // let an agent pick the reviews instead
	filter   string          // narrows the review tree by name or description
	typing   bool            // keys are going into the filter, not the panes
	open     []bool          // per group
	selected map[string]bool // review name -> chosen
	agents   []bool          // per installed agent
	opts     []option

	cursor     [paneCount]int
	scroll     [paneCount]int
	help       bool
	helpScroll int

	// The config is fixed for the life of a session, so two derived views of
	// it are computed once instead of per render: every distinct review, and
	// the folded form each name and description is matched against.
	knownReviews []string
	folds        map[string]string

	// rowsCache is rows()'s flattened tree, keyed by the filter and a
	// snapshot of open: a frame asks for the rows half a dozen times
	// (pane heights, the panel, the status hint), and rebuilding them
	// re-scans every group's matches each time for the same answer.
	// The key is compared, not invalidated at mutation sites, so a
	// direct write to filter or open in a key handler cannot strand it.
	rowsCache     []row
	rowsKeyFilter string
	rowsKeyOpen   []bool
	// rowsKeyGroups snapshots Names+Reviews so a mutated element (a test
	// rewriting a review) misses the cache, same as a filter edit does.
	rowsKeyGroups []PickGroup
	rowsValid     bool
	// needleFor/needleVal memoize SearchFold(filter): matching() folded
	// the same needle once per group per rebuild. The zero value is the
	// empty filter, which matching never folds (it returns early).
	needleFor string
	needleVal string
	needleOk  bool

	// nameW caches reviewPanel's widest review label over the visible
	// rows, keyed exactly like rowsCache: (filter, open, a by-value
	// groups snapshot). The width is a pure function of that key, so a
	// hit returns the identical column; cursor and window moves keep it.
	nameW       int
	nameWFilter string
	nameWOpen   []bool
	nameWGroups []PickGroup
	nameWCount  int
	nameWValid  bool
}

// The indexes of the run-pane rows that the other panes reach into.
const (
	optConcurrency  = 0
	optSuggestAgent = 1
)

func newPicker(cfg PickConfig) *picker {
	if cfg.CPUs < 1 {
		cfg.CPUs = 1
	}
	seen := map[string]bool{}
	knownReviews := []string{}
	for _, g := range cfg.Groups {
		for _, rev := range g.Reviews {
			if !seen[rev.Name] {
				seen[rev.Name] = true
				knownReviews = append(knownReviews, rev.Name)
			}
		}
	}
	p := &picker{
		cfg:          cfg,
		hues:         newHueMap(),
		open:         make([]bool, len(cfg.Groups)),
		selected:     map[string]bool{},
		agents:       make([]bool, len(cfg.Agents)),
		knownReviews: knownReviews,
		folds:        map[string]string{},
		opts: []option{
			{kind: optCount, label: "concurrency", n: 1,
				help: "parallel lanes (-j), worktree-isolated and merged back"},
			{kind: optCycle, label: "suggest agent", flag: "--suggest-agent",
				// FastSuggest is the suggester that is not an agent: it reads
				// the tree for signals, costs nothing, and answers at once.
				values: suggestAgentValues(cfg),
				help:   "who proposes the reviews for a suggested run"},
			{kind: optToggle, label: "once", flag: "--once", on: true,
				help: "one loop, then stop"},
			{kind: optToggle, label: "dashboard", flag: "--tui", on: true,
				help: "live screen instead of scrolling output"},
			{kind: optToggle, label: "stacked PRs", flag: "--stacked-prs",
				help: "one isolated worktree; each changed review opens a PR on the previous one"},
			{kind: optToggle, label: "commit", flag: "--commit",
				help: "an agent commits what the reviews changed, on this branch"},
			{kind: optToggle, label: "push", flag: "--push",
				help: "commit, then git push to the remote (implies commit)"},
			{kind: optCycle, label: "merge into", flag: "--merge-into",
				values: append([]string{"stay on " + branchLabel(cfg.Branch)}, cfg.Merge...),
				help:   "merge each loop's commits into another branch (needs commit)"},
			{kind: optToggle, label: "yolo", flag: "--yolo",
				help: "drop the caution rules: bigger changes"},
		},
	}
	// One hue per agent, assigned in the order the dashboard would assign it,
	// so an agent keeps its color from this screen into the run.
	for _, a := range cfg.Agents {
		p.hues.get(a)
	}
	return p
}

// suggestAgentValues is the --suggest-agent cycle: CLI default, then the file-signal
// suggester when the caller named one, then every installed agent.
func suggestAgentValues(cfg PickConfig) []string {
	out := make([]string, 0, 2+len(cfg.Agents))
	label := "CLI default"
	if cfg.FastSuggest != "" {
		label = cfg.FastSuggest + " (default)"
	}
	out = append(out, label)
	if cfg.FastSuggest != "" {
		out = append(out, cfg.FastSuggest)
	}
	return append(out, cfg.Agents...)
}

// branchLabel names the branch the run would sit on, for a screen that must
// say something even off a branch.
func branchLabel(b string) string {
	if b == "" {
		return "this checkout"
	}
	return b
}

func (p *picker) Init() tea.Cmd { return nil }

// rowsOpenEqual reports whether the cached rows were built under the
// current open snapshot.
func rowsOpenEqual(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// groupsEqual reports whether two group lists are element-identical:
// same names and equal PickReviews (string == is pointer-fast on the
// shared config text, so this stays cheaper than re-matching).
func groupsEqual(a, b []PickGroup) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || len(a[i].Reviews) != len(b[i].Reviews) {
			return false
		}
		for j := range a[i].Reviews {
			if a[i].Reviews[j] != b[i].Reviews[j] {
				return false
			}
		}
	}
	return true
}

// rows flattens the reviews pane as it currently stands: the suggest choice,
// every group header, and the members of the groups that are open. The
// flattened slice is cached under (filter, open): pure function of those
// two and the fixed config, so a hit returns byte-identical rows.
func (p *picker) rows() []row {
	if p.rowsValid && p.rowsKeyFilter == p.filter && rowsOpenEqual(p.rowsKeyOpen, p.open) && groupsEqual(p.rowsKeyGroups, p.cfg.Groups) {
		return p.rowsCache
	}
	capHint := len(p.cfg.Groups)
	if capHint <= (math.MaxInt-1)/4 {
		capHint = capHint*4 + 1
	} else {
		capHint = math.MaxInt
	}
	out := make([]row, 0, capHint)
	out = append(out, row{kind: rowSuggest})
	for i, g := range p.cfg.Groups {
		matches := p.matching(g)
		// A filter is a search: it opens what it finds, and hides the rest.
		if p.filter != "" && len(matches) == 0 {
			continue
		}
		out = append(out, row{kind: rowGroup, group: i})
		if p.open[i] || p.filter != "" {
			for _, r := range matches {
				out = append(out, row{kind: rowReview, group: i, review: r})
			}
		}
	}
	p.rowsCache = out
	p.rowsKeyFilter = p.filter
	p.rowsKeyOpen = append(p.rowsKeyOpen[:0], p.open...)
	// Snapshot group reviews by value: the caller may rewrite an element
	// in place, and a header-only snapshot would alias that rewrite.
	p.rowsKeyGroups = p.rowsKeyGroups[:0]
	for _, g := range p.cfg.Groups {
		p.rowsKeyGroups = append(p.rowsKeyGroups, PickGroup{Name: g.Name,
			Reviews: append([]PickReview(nil), g.Reviews...)})
	}
	p.rowsValid = true
	return out
}

func (p *picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.w, p.h, p.ready = msg.Width, msg.Height, true
	case tea.KeyMsg:
		return p.key(msg)
	}
	return p, nil
}

func (p *picker) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	p.boundMsg = ""
	if p.help {
		// Same overlay contract as the dashboard: q/esc close help, they do
		// not leave the launcher. h stays a navigation key here.
		switch key {
		case "q", "ctrl+c", "esc", "?":
			p.help = false
		default:
			p.helpScroll = scrollHelp(p.helpScroll, key, p.helpLines(), p.w, p.h)
		}
		return p, nil
	}
	if p.typing {
		// Every key typed is a keypress, and an arm waits out a deliberate
		// second press of one of the two keys that set it, not a search
		// whose letters happen to spell one of them.
		p.disarm()
		return p.filterKey(msg, key)
	}
	switch key {
	case "ctrl+c":
		return p, tea.Quit
	case "q":
		// One press arms, so a slip of the finger does not throw away what
		// was picked; a second one leaves. Any other key takes the arm back,
		// which is what the footer and the status line say is happening.
		if p.quitArmed {
			if p.quitKey == "q" {
				return p, tea.Quit
			}
			p.disarm()
			return p, nil
		}
		p.arm("q")
		return p, nil
	case "esc":
		if p.quitArmed {
			// Only the key that asked confirms it. Esc answering a q's ask by
			// taking it back is the same courtesy q shows an armed esc, and
			// it is what keeps the pair from being two spellings of one
			// destructive key: a press of the other one is a reader changing
			// their mind, not a second one.
			if p.quitKey == "esc" {
				return p, tea.Quit
			}
			p.disarm()
			return p, nil
		}
		if p.filter != "" {
			p.filter = ""
			// Clearing a search restores the full tree. The cursor held a
			// row of the narrowed view; clamp first, then put it on the
			// first review the widened tree shows, so the bar the keys act
			// on is never stranded off the list (or on the suggest row).
			p.clampReviewCursor()
			return p, nil
		}
		// Nothing left for esc to go back from, so it asks the way q does
		// rather than leaving on the first press. Esc is the key a keyboard
		// user reaches for to back out of whatever they are in, and here the
		// one thing it can reach is the whole composed run: a press meant to
		// dismiss something, or a second press of a habit formed on the
		// dashboard, threw the picking away with no way back (WCAG 3.3.4).
		p.arm("esc")
		return p, nil
	case "?":
		p.help = true
		p.helpScroll = 0
		return p, nil
	case "m":
		// The motion stop, reachable from the launcher the dashboard gives
		// it from (SC 2.2.2): the launcher repaints on keys and ticks too,
		// and a reader who needs a still screen before a run starts must
		// not have to start one to earn it. Not while typing: there m is
		// filter text, handled in filterKey above. The press names its
		// result on the status line through boundMsg: the launcher has no
		// moving glyph behind it, so without a line the press changed
		// nothing on screen and read as a dead key. Under a shell that
		// asked for still the toggle cannot turn motion back on, so the
		// line says the screen stays still rather than promising motion.
		if toggleMotionStill() {
			p.boundMsg = "motion still (m toggles it)"
		} else {
			p.boundMsg = "motion on (m toggles it)"
		}
	case "enter":
		if p.blocked() != "" {
			p.enterBlocked = true
			return p, nil // the reason is on screen; nothing to launch yet
		}
		p.launch = true
		return p, tea.Quit
	case "tab":
		p.focus = (p.focus + 1) % paneCount
	case "shift+tab":
		p.focus = (p.focus + paneCount - 1) % paneCount
	case "right", "l":
		p.arrow(+1)
	case "left", "h":
		p.arrow(-1)
	case "down", "j":
		p.move(+1)
	case "up", "k":
		p.move(-1)
	case "pgdown", "pagedown":
		p.pageMove(+1)
	case "pgup", "pageup":
		p.pageMove(-1)
	case "home", "g":
		p.cursor[p.focus] = 0
	case "end", "G":
		if n := p.paneLen(p.focus); n > 0 {
			p.cursor[p.focus] = n - 1
		}
	case " ":
		p.toggle()
	case "a":
		p.toggleAll()
	case "/":
		p.typing, p.focus = true, paneReviews
	case "+", "=":
		if !p.stacked() {
			// The same ceiling every other key gives this row: past the
			// machine's cpus the meter is full and the extra lane has
			// nothing to run on, so + stops where the pane's own toggle
			// stops.
			p.stepConcurrency(+1)
		} else {
			// Stacked PRs own the count, so the legend drops +/- and the
			// row draws dim: a press anyway (the reviews pane taught it)
			// must say whose it is instead of looking dead, the way the
			// web jobs stepper names the same owner on its status line.
			p.boundMsg = "concurrency is off with stacked PRs: turn those off to change it"
		}
	case "-", "_":
		if !p.stacked() {
			p.stepConcurrency(-1)
		} else {
			p.boundMsg = "concurrency is off with stacked PRs: turn those off to change it"
		}
	}
	// A key that is neither of the two the arm waits for takes it back, so an
	// arm set minutes ago cannot turn the next q into a press the reader never
	// saw. The two cases above return first, so they are unaffected.
	p.disarm()
	p.enterBlocked = false
	return p, nil
}

// arm asks for a second press before the composed run is thrown away. key is
// the key that asked, and the only one whose second press answers: pressing
// the other one takes the arm back rather than confirming it, so a reader who
// reaches for esc after a q hears the same question and can decline it.
func (p *picker) arm(key string) {
	p.quitArmed, p.quitKey = true, key
}

// disarm takes the ask back. It is the only way quitArmed goes false, so
// quitKey is never left naming a key that is no longer asking.
func (p *picker) disarm() {
	p.quitArmed, p.quitKey = false, ""
}

// concurrencyKeys reports whether the +/- keys can change anything here. The
// legend drops them when they cannot, the way it drops every other key the
// focused pane does not act on.
func (p *picker) concurrencyKeys() bool {
	return !p.stacked() && p.cfg.CPUs > 1
}

// filterKey types into the review filter. Everything is a character while it
// is open, so a review named "quick" can be found by typing q-u-i-c-k without
// the q quitting the launcher.
func (p *picker) filterKey(msg tea.KeyMsg, key string) (tea.Model, tea.Cmd) {
	switch key {
	case "ctrl+c":
		// The universal way out, and the one key the help overlay names as
		// closing whatever is on screen. It must not also clear the filter the
		// way esc does: a reader reaching for it to leave would lose their
		// search and stay, and a key that is on screen as "close" and does not
		// close is the one a keyboard user cannot read (WCAG 3.3.2). esc is
		// the key that clears.
		return p, tea.Quit
	case "esc":
		p.filter, p.typing = "", false
		p.clampReviewCursor()
	case "enter":
		p.typing = false // the filter stays, the keys go back to the panes
		p.clampReviewCursor()
	case "tab":
		p.typing = false
		p.focus = (p.focus + 1) % paneCount
	case "shift+tab":
		p.typing = false
		p.focus = (p.focus + paneCount - 1) % paneCount
	case "ctrl+u":
		p.filter = ""
	case "ctrl+w":
		p.filter = trimLastWord(p.filter)
	case "backspace", "delete", "ctrl+h":
		if p.filter != "" {
			p.filter = trimLastCluster(p.filter)
		}
	case "up", "down", "pgup", "pageup", "pgdown", "pagedown", "home", "end":
		// The narrow fallback draws no pane, so the cursor these keys move
		// is on no screen: pressing one there changed a row the reader
		// cannot see and confirmed nothing until a resize or an enter made
		// it land somewhere unexplained. The fallback's legend already
		// declines to name them while typing, so the keys answer nothing
		// at that size either; a known size is required, as on the
		// dashboard's fallback.
		if p.ready && (p.w < minPickerW || p.h < minPickerH) {
			break
		}
		switch key {
		case "up":
			p.move(-1)
		case "down":
			p.move(+1)
		case "pgup", "pageup":
			p.pageMove(-1)
		case "pgdown", "pagedown":
			p.pageMove(+1)
		case "home":
			p.cursor[paneReviews] = 0
		case "end":
			if n := p.paneLen(paneReviews); n > 0 {
				p.cursor[paneReviews] = n - 1
			}
		}
	default:
		if key == " " {
			p.filter += " "
		} else if msg.Type == tea.KeyRunes {
			p.filter += string(msg.Runes)
		}
	}
	// The row set changes with the filter, so every key re-bounds the cursor,
	// not only the ones that close it. Where it lands is a pane decision:
	// home and end go to the ends of the list as-is.
	p.clampCursorRange()
	return p, nil
}

// clampCursorRange restores the reviews cursor to the last row when the list
// it indexes has shrunk under it.
func (p *picker) clampCursorRange() {
	p.cursor[paneReviews] = min(p.cursor[paneReviews], max(len(p.rows())-1, 0))
}

// clampReviewCursor restores the reviews cursor into range and onto the first
// review row if it was stranded off the list or on a non-review row.
func (p *picker) clampReviewCursor() {
	p.clampCursorRange()
	if r := p.rowAt(p.cursor[paneReviews]); r.kind != rowReview {
		for i, cand := range p.rows() {
			if cand.kind == rowReview {
				p.cursor[paneReviews] = i
				break
			}
		}
	}
}

// trimLastWord removes the trailing word and any whitespace following it,
// matching the standard terminal Ctrl-W editing shortcut.
func trimLastWord(s string) string {
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	if idx := strings.LastIndexFunc(s, unicode.IsSpace); idx >= 0 {
		_, size := utf8.DecodeRuneInString(s[idx:])
		return s[:idx+size]
	}
	return ""
}

// trimLastCluster removes the final grapheme cluster of s. One backspace is
// one keystroke's worth of text: a dead-key accent, an emoji sequence, or a
// flag arrives as several code points and must leave as one, or deleting a
// decomposed é would first peel the accent off and leave the letter behind.
func trimLastCluster(s string) string {
	rest := s
	for len(rest) > 0 {
		var cluster string
		cluster, rest, _, _ = uniseg.FirstGraphemeClusterInString(rest, -1)
		if len(rest) == 0 {
			return s[:len(s)-len(cluster)]
		}
	}
	return s
}

// concurrency is the run pane's job-count row, which +/- reach from any pane:
// it is the choice with a cost attached, so it should never need hunting for.
// It is the first row, and the only one of its kind, so the row is named by
// its position rather than found by scanning.
func (p *picker) concurrency() *option {
	return &p.opts[optConcurrency]
}

// paneLen is how many rows the given pane has, for cursor bounds.
func (p *picker) paneLen(which pane) int {
	switch which {
	case paneReviews:
		return len(p.rows())
	case paneAgents:
		return len(p.cfg.Agents)
	default:
		return len(p.opts)
	}
}

func (p *picker) move(d int) {
	n := p.paneLen(p.focus)
	if n == 0 {
		return
	}
	p.cursor[p.focus] = min(max(p.cursor[p.focus]+d, 0), n-1)
}

// viewChrome is the rows the launcher spends outside the panels: the header,
// the command, the status line, and the key line. What is left is what the
// panes divide between them.
const viewChrome = 4

// panelChrome is the border and padding one titled panel costs, and the right
// column stacks two of them.
const panelChrome = 3

// paneHeight returns the visible content height of the given pane.
//
// The tree stands beside the two stacked panes, so the tallest of the three
// sets the pane row and the others are padded to it: the frame is the chrome,
// one pane row, and the three lines under it, and a tree budgeted the whole
// free height drew a frame taller than the terminal, where the rows that did
// not fit came off the top and took the wordmark, the titles, and the frames
// with them. The right column is capped at half of what is free so the tree
// keeps the rest: both of its panes scroll and say how much they are holding,
// while a tree at one row is a picker showing nothing to pick.
func (p *picker) paneHeight(which pane) int {
	free := max(4, p.h-viewChrome)
	tree := len(p.rows())
	// The right column splits what is left between its two panes, and what is
	// left is what the tree does not use: the agent list takes what it needs
	// up to half of the column, the run pane keeps the rest, so a long option
	// list costs the list rows rather than the pane a reader composes the run
	// in. The tree is the pane the run is composed in, so it is the one that
	// keeps its rows when the frame is short: a settings list scrolls and its
	// title says how much of it is held back, while a tree at one row is a
	// picker showing nothing to pick.
	//
	// Without the cap the tree took the whole free height and drew a frame
	// taller than the terminal, and the rows that did not fit came off the
	// top, where they took the wordmark, the pane titles, and the frames.
	column := max(free-tree-2*panelChrome, 2)
	agents := clampi(len(p.cfg.Agents), 1, max(column/2, 1))
	run := clampi(len(p.opts), 1, max(column-agents, 1))
	switch which {
	case paneReviews:
		// The fruitless-filter notice is a row of the tree, but only when the
		// budget has a row to spare: a terminal already down to one row clips
		// the notice out of the panel, and counting it before the budget is
		// known shrinks the right column by a row the tree never draws.
		budget := max(free-agents-run-2*panelChrome, 1)
		h := min(tree, budget)
		if p.filterMissed(p.rows()) && h < budget {
			h++
		}
		return h
	case paneAgents:
		return agents
	case paneOptions:
		return run
	default:
		return 1
	}
}

// pageMove steps the focused pane's cursor by one visible page.
func (p *picker) pageMove(d int) {
	step := max(p.paneHeight(p.focus)-1, 1)
	p.move(d * step)
}

func (p *picker) rowAt(i int) row {
	rows := p.rows()
	return rows[min(max(i, 0), len(rows)-1)]
}

// arrow is what the left and right keys do, by pane: they fold a set in the
// reviews tree, change a value in the run pane, and step to the neighboring
// pane everywhere else. The suggest row is the one row of the tree with no
// fold, so there the arrows step panes too, which is what the legend promises
// while the cursor is on it. Keying them to nothing instead left a key the
// legend advertised doing nothing on the one row it named it for.
func (p *picker) arrow(d int) {
	switch p.focus {
	case paneReviews:
		// A filter holds every set open, so the tree has no fold left to
		// make: right on a review row changed nothing, and left on a set
		// header moved the cursor without folding anything. The arrows step
		// panes there, the way they do on the suggest row, so the key the
		// legend names is the key that acts.
		if p.filter != "" || p.rowAt(p.cursor[paneReviews]).kind == rowSuggest {
			p.focus = p.sidePane(d)
			return
		}
		p.expand(d > 0)
	case paneOptions:
		p.adjust(d)
	default:
		p.focus = p.sidePane(d)
	}
}

// sidePane is the pane d steps to: one forward for the right key, one back for
// the left, wrapping at either end.
func (p *picker) sidePane(d int) pane {
	if d > 0 {
		return (p.focus + 1) % paneCount
	}
	return (p.focus + paneCount - 1) % paneCount
}

// expand opens or closes the group the cursor is in. Closing from a member
// moves the cursor up to its header, so the cursor never lands off-screen.
// Opening an already-expanded group steps into its first review.
func (p *picker) expand(open bool) {
	r := p.rowAt(p.cursor[paneReviews])
	if r.kind == rowSuggest {
		return
	}
	if open && r.kind == rowGroup && (p.open[r.group] || p.filter != "") {
		rows := p.rows()
		if cur := p.cursor[paneReviews]; cur+1 < len(rows) && rows[cur+1].kind == rowReview {
			p.cursor[paneReviews] = cur + 1
			return
		}
	}
	p.open[r.group] = open
	if !open {
		for i, cand := range p.rows() {
			if cand.kind == rowGroup && cand.group == r.group {
				p.cursor[paneReviews] = i
				break
			}
		}
	}
}

// stepConcurrency moves the job count by d and holds it inside 1..the
// machine's cpu count. The run pane draws the count against those cpus and
// the summary reads "N of M cpus", so M is the ceiling: past it a lane has
// nothing to run on, and the row is what composes --jobs. Every key that
// moves the count comes through here, so none of them can step past M.
func (p *picker) stepConcurrency(d int) {
	o := p.concurrency()
	next := min(max(1, o.n+d), max(p.cfg.CPUs, 1))
	if next == o.n {
		p.boundMsg = fmt.Sprintf("concurrency already at %d", o.n)
		return
	}
	o.n = next
}

func (p *picker) adjust(d int) {
	o := &p.opts[p.cursor[paneOptions]]
	if p.optionDisabled(o) {
		// The arrow is the run pane's change key, so a press on a row
		// that cannot apply yet must name why, not answer nothing: the
		// hint line already says it for the cursor row, and this is the
		// press that asked. boundMsg outranks the hint until the next
		// key, the way a +/- at its bound does.
		p.boundMsg = p.inertReason(o)
		return
	}
	switch o.kind {
	case optCount:
		p.stepConcurrency(d)
	case optCycle:
		if n := len(o.values); n > 0 {
			o.idx = ((o.idx+d)%n + n) % n
		}
	default:
		o.on = d > 0
	}
}

func (p *picker) toggle() {
	switch p.focus {
	case paneReviews:
		r := p.rowAt(p.cursor[paneReviews])
		switch r.kind {
		case rowSuggest:
			p.suggest = !p.suggest
			if p.suggest {
				// The next question a suggested run raises is who suggests,
				// and that lives in the run pane. Move the keyboard there as
				// well as the cursor: a pane draws its cursor bar only where
				// the keys act, so pointing the cursor without the focus left
				// the row it pointed at looking like any other, and the toggle
				// that just happened went unmarked on screen.
				p.focus, p.cursor[paneOptions] = paneOptions, optSuggestAgent
			}
		case rowReview:
			p.selected[r.review.Name] = !p.selected[r.review.Name]
		case rowGroup:
			// A filter hides the rest, so those stay put.
			p.fill(p.matching(p.cfg.Groups[r.group]))
			p.open[r.group] = true
		}
	case paneAgents:
		if len(p.agents) > 0 {
			i := p.cursor[paneAgents]
			p.agents[i] = !p.agents[i]
		}
	case paneOptions:
		o := &p.opts[p.cursor[paneOptions]]
		if p.optionDisabled(o) {
			p.boundMsg = p.inertReason(o)
			return
		}
		switch o.kind {
		case optCount:
			// Space wraps rather than stops: at the ceiling it returns to
			// one lane, so the key is a two-position dial.
			if o.n >= max(p.cfg.CPUs, 1) {
				o.n = 1
			} else {
				p.stepConcurrency(+1)
			}
		case optToggle:
			o.on = !o.on
		case optCycle:
			p.adjust(+1)
		}
	}
}

// fill takes a set of reviews when they are not all chosen, and empties them
// only when they already all are. A set with one member ticked is not "all
// chosen": space on its header, or a on the pane, completes it instead of
// clearing the one tick the reader made.
func (p *picker) fill(revs []PickReview) {
	// Take unless every review is already selected; an empty set writes
	// nothing either way.
	all := len(revs) > 0
	for _, rev := range revs {
		if !p.selected[rev.Name] {
			all = false
			break
		}
	}
	for _, rev := range revs {
		p.selected[rev.Name] = !all
	}
}

// toggleAll clears the focused pane when it is already full, and fills it
// otherwise, the way fill does for a set.
// A filter bounds the reviews pane: hidden rows are not selected by accident.
func (p *picker) toggleAll() {
	switch p.focus {
	case paneReviews:
		p.fill(p.visibleReviews())
	case paneAgents:
		want := !slices.Contains(p.agents, true)
		for i := range p.agents {
			p.agents[i] = want
		}
	case paneOptions:
		// The legend drops a here rather than advertising it, and the help
		// words the same limit, but a reader who presses it anyway (the
		// reviews pane taught the key) got silence: the run pane holds
		// switches, not a selection to take. Say so until the next key,
		// the way boundMsg already answers a +/- at its bound.
		p.boundMsg = "a: not switches (reviews/agents)"
	}
}

// visibleReviews is the reviews the tree is showing: the filter's matches,
// or everything when there is no filter. A review in two sets is one review.
func (p *picker) visibleReviews() []PickReview {
	var out []PickReview
	seen := map[string]bool{}
	for _, g := range p.cfg.Groups {
		for _, rev := range p.matching(g) {
			if seen[rev.Name] {
				continue
			}
			seen[rev.Name] = true
			out = append(out, rev)
		}
	}
	return out
}

func (p *picker) groupOn(i int) int {
	n := 0
	for _, rev := range p.cfg.Groups[i].Reviews {
		if p.selected[rev.Name] {
			n++
		}
	}
	return n
}

// matching is the members of a group the current filter keeps: all of them
// under a needle that names the set, otherwise those whose name or description
// carries it.
//
// SearchFold on both sides: discovery stores every name NFC (see
// prompt.Set), but typed text arrives in whatever form the terminal sends,
// and a dead-key or IME spelling of the same word must find the same review
// here that --reviews finds on the command line. Case is folded in
// SearchFold, not lowercased, so one spelling of a letter (final and
// ordinary sigma) finds the other; its diacritic stripping finds "café" by
// "cafe" and back. The "did you mean" hints (see fuzzy.Closest) stay exact:
// a hint is a correction, not a search.
//
// The haystack side never changes during a session, so its folded forms are
// cached: folding walks unicode.SimpleFold orbits per rune, and doing that
// for every review on every keystroke would buy nothing.
func (p *picker) matching(g PickGroup) []PickReview {
	if p.filter == "" {
		return g.Reviews
	}
	// The folded needle is a pure function of the filter text, memoized
	// here: matching runs per group, and folding the same needle per
	// group re-walked its SimpleFold orbits for one answer.
	var needle string
	if p.needleOk && p.needleFor == p.filter {
		needle = p.needleVal
	} else {
		needle = fuzzy.SearchFold(p.filter)
		p.needleFor, p.needleVal, p.needleOk = p.filter, needle, true
	}
	// A set's name is text the reader is looking at, so typing it has to find
	// the set. Answering "no reviews match this filter" to a word standing in
	// the tree teaches the reader that the word is not there, and sends them
	// spelling out a review name they never had to know.
	if strings.Contains(p.fold(g.Name), needle) {
		return g.Reviews
	}
	var out []PickReview
	for _, rev := range g.Reviews {
		if strings.Contains(p.fold(rev.Name), needle) ||
			strings.Contains(p.fold(rev.Desc), needle) {
			out = append(out, rev)
		}
	}
	return out
}

// fold is one string's normalized, case-folded form, cached for the session.
func (p *picker) fold(s string) string {
	if f, ok := p.folds[s]; ok {
		return f
	}
	f := fuzzy.SearchFold(s)
	if p.folds == nil {
		p.folds = map[string]string{}
	}
	p.folds[s] = f
	return f
}

// chosen counts distinct selected reviews: a review in two sets is one review.
func (p *picker) chosen() int {
	n := 0
	for _, name := range p.knownReviews {
		if p.selected[name] {
			n++
		}
	}
	return n
}

// pickedAgents is the agent pool as chosen, empty meaning auto-detect.
func (p *picker) pickedAgents() []string {
	var out []string
	for i, on := range p.agents {
		if on {
			out = append(out, p.cfg.Agents[i])
		}
	}
	if len(out) == len(p.cfg.Agents) {
		return nil // every installed agent is what auto-detection already does
	}
	return out
}

// argv composes the run. Nothing that matches a default is passed: the point
// is a command a person would have typed, not an exhaustive one.
func (p *picker) argv() []string {
	var out []string
	if p.cfg.Dir != "" {
		out = append(out, "-C", p.cfg.Dir)
	}
	if p.cfg.PromptDir != "" {
		out = append(out, "--prompt-dir", p.cfg.PromptDir)
	}
	if p.suggest {
		out = append(out, "--suggest")
		if a := p.suggestAgent(); a != "" {
			out = append(out, p.opts[optSuggestAgent].flag, a)
		}
	}
	// Reviews ticked here ride along with a suggested run: the agent picks,
	// and what is named is scheduled as well, which is how weight is asked
	// for. Only a run picking nothing at all leaves --reviews off entirely.
	if r := p.reviewArgs(); r != "" {
		out = append(out, "-r", r)
	}
	if agents := p.pickedAgents(); len(agents) > 0 {
		out = append(out, "-a", strings.Join(agents, ","))
	}
	for _, o := range p.opts {
		switch {
		case o.kind == optCount && o.n > 1 && !p.stacked():
			out = append(out, "-j", fmt.Sprint(o.n))
		case o.kind == optCycle && o.flag == "--merge-into":
			if o.idx > 0 && p.committing() && !p.stacked() {
				out = append(out, o.flag, o.values[o.idx])
			}
		case o.kind == optCycle:
			// The suggest agent is emitted next to the choice it qualifies.
		case o.kind == optToggle && o.on:
			if o.flag == "--commit" && (p.pushing() || p.stacked()) {
				continue // --push already implies it; the stack owns commits
			}
			if o.flag == "--push" && p.stacked() {
				continue
			}
			out = append(out, o.flag)
		}
	}
	return out
}

// reviewArgs names the selection as briefly as it can: nothing when
// everything is selected, set names where a set is selected whole, and the
// leftovers by name with the -review suffix dropped, as the flag allows.
func (p *picker) reviewArgs() string {
	all := p.knownReviews
	chosen := p.chosen()
	if chosen == 0 || (!p.suggest && chosen == len(all)) {
		return ""
	}
	var parts []string
	covered := map[string]bool{}
	for i, g := range p.cfg.Groups {
		if len(g.Reviews) == 0 || p.groupOn(i) != len(g.Reviews) {
			continue
		}
		// Only a group named the way --reviews reads a set can be named in
		// one word. The launcher's catch-all group is a heading, not a set,
		// and passing it would compose a command line the parser refuses; its
		// members are named one by one below instead.
		if !slices.Contains(p.cfg.Reserved, g.Name) {
			continue
		}
		parts = append(parts, g.Name)
		for _, rev := range g.Reviews {
			covered[rev.Name] = true
		}
	}
	for _, name := range all {
		if p.selected[name] && !covered[name] {
			parts = append(parts, p.abbreviate(name))
		}
	}
	return strings.Join(parts, ",")
}

// abbreviate drops the "-review" suffix the flag allows to be left off, unless
// what remains is a word --reviews reads as something else.
//
// A tree carrying security-review.md would otherwise be named as "security",
// which the parser resolves as the security set -- eight other reviews, and
// not the one that was ticked. The same applies to "suggest", which would turn
// on the triage agent. Sets and the keyword are resolved before review names,
// so the full name is the only spelling that means what was selected.
func (p *picker) abbreviate(name string) string {
	short := reviewShort(name)
	if short == name {
		return name
	}
	if slices.Contains(p.cfg.Reserved, short) {
		return name
	}
	return short
}

// optByFlag finds a run-pane row by the flag it contributes.
func (p *picker) optByFlag(flag string) *option {
	for i := range p.opts {
		if p.opts[i].flag == flag {
			return &p.opts[i]
		}
	}
	return nil
}

// stacked reports whether the composed run is an unmerged PR stack.
func (p *picker) stacked() bool {
	o := p.optByFlag("--stacked-prs")
	return o != nil && o.on
}

// optionInert reports a run-pane row that cannot apply in the current mode:
// stack mode owns commits, pushes, merge targets, and the job count, so those
// rows are drawn and keyed as inert rather than composed into a command the
// parser would refuse.
func (p *picker) optionInert(o *option) bool {
	if o.flag == "--stacked-prs" {
		return false
	}
	if !p.stacked() {
		return false
	}
	if o.kind == optCount {
		return true
	}
	switch o.flag {
	case "--commit", "--push", "--merge-into":
		return true
	}
	return false
}

// optionDisabled reports an option that is currently inactive: stacked-mode
// overrides, suggest agent when suggest is off, or merge targets when commits are off.
func (p *picker) optionDisabled(o *option) bool {
	return p.optionInert(o) ||
		o.flag == "--suggest-agent" && !p.suggest ||
		o.flag == "--merge-into" && !p.committing()
}

// inertNote is why a run-pane row is drawn dim, in the words the row carries.
// Faintness is a difference in luminance, not in reading: a row whose state
// lives in being dimmer is a state a reader at low vision, on a monochrome
// terminal, or through a screen reader has to guess at (SC 1.4.1), and the
// hint line only names it once the cursor arrives. Every other reading in the
// launcher is part of its label and is cut with a marker rather than
// vanishing, so this one is too. Empty for a row that applies.
func (p *picker) inertNote(o *option) string {
	switch {
	case p.optionInert(o):
		return " (stacked)"
	case o.flag == "--suggest-agent" && !p.suggest:
		return " (suggest off)"
	case o.flag == "--merge-into" && !p.committing():
		return " (commit off)"
	}
	return ""
}

// inertReason is why a disabled run-pane row cannot apply right now, in a
// full sentence for the status line: the same words hint() carries for the
// cursor row, so a press on the row and the row's own hint agree. It is
// only asked of a row optionDisabled already holds, so the fallthrough is
// unreachable; it still answers with the row's label rather than nothing.
func (p *picker) inertReason(o *option) string {
	switch {
	case p.optionInert(o):
		return "stacked PRs own this; turn that off to change it"
	case o.flag == "--suggest-agent" && !p.suggest:
		return "suggest is off; tick suggest in reviews to choose who suggests"
	case o.flag == "--merge-into" && !p.committing():
		return "commits are off; turn on commit or push to choose a merge target"
	default:
		return o.label + " cannot apply right now"
	}
}

// committing reports whether the composed run produces commits at all, which
// is what a merge target needs to mean anything.
func (p *picker) committing() bool {
	if p.stacked() {
		return false
	}
	c := p.optByFlag("--commit")
	return p.pushing() || (c != nil && c.on)
}

// pushing reports whether the composed run ends in a git push.
func (p *picker) pushing() bool {
	o := p.optByFlag("--push")
	return o != nil && o.on
}

// suggestAgent is the explicit label chosen for the suggest step, or "" to
// leave the CLI's default in effect.
func (p *picker) suggestAgent() string {
	o := p.opts[optSuggestAgent]
	if o.idx == 0 {
		return ""
	}
	return o.values[o.idx]
}
