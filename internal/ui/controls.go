// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

const (
	controlReviews = iota
	controlAgents
	controlWorkers
	controlSettings
	controlTabCount
)

const controlHistoryPage = "History"

var controlTabs = [controlTabCount]string{"Reviews", "Agents", "Workers", "Settings"}

// ControlState is the snapshot and lifecycle of one directory's runner.
type ControlState struct {
	runner.ControlSnapshot
	Finished bool
}

type controlPanel struct {
	open, refreshing, pending bool
	haveSnapshot, finished    bool
	revision                  uint64
	nextPoll                  time.Time
	jobs                      int
	snapshot                  runner.ControlSnapshot
	tab, cursor               int
	reviewSets                bool
	query, originalQuery      string
	searching                 bool
	menu                      []controlChoice
	menuCursor                int
	menuLabel                 string
	input                     *controlChoice
	value                     string
	page                      string
	pageLines                 []string
	pageScroll                int
	detailRowID               string
	feedback                  string
	// confirm is a destructive action awaiting a second enter: reset and
	// agent-remove discard operator state, so the menu press that would
	// dispatch them only asks, and enter again acts. Any other key
	// declines and says so.
	confirm *controlChoice
}

type controlChoice struct {
	runner.ControlCommand
	prompt, targetPrompt string
}

type controlSnapshotMsg struct {
	dir      string
	state    ControlState
	revision uint64
}

type controlResultMsg struct {
	dir     string
	state   ControlState
	command runner.ControlCommand
	err     error
	// input is the editor a value-taking action was submitted from, kept
	// so a refusal can reopen it with the typed value still on screen.
	input *controlChoice
	value string
}

func (m *model) initControlDirs() {
	m.controlDirs = make(map[string]*controlPanel, max(len(m.cfg.Dirs), 1))
	basenames := make(map[string]bool, len(m.cfg.Dirs))
	duplicateBasenames := false
	for _, dir := range m.cfg.Dirs {
		m.controlDirs[dir] = &controlPanel{}
		base := filepath.Base(dir)
		duplicateBasenames = duplicateBasenames || basenames[base]
		basenames[base] = true
	}
	if duplicateBasenames {
		m.dirTags = make(map[string]string, len(m.cfg.Dirs))
		for i, dir := range m.cfg.Dirs {
			m.dirTags[dir] = "#" + itoa(i+1) + " " + filepath.Base(dir)
		}
	}
	if len(m.cfg.Dirs) == 0 {
		m.controlDirs[""] = &controlPanel{}
	}
	m.controls = m.controlDirs[m.controlDir()]
}

func (m *model) controlDir() string {
	if len(m.cfg.Dirs) == 0 {
		return ""
	}
	return m.cfg.Dirs[m.controlIndex]
}

func (m *model) switchControlDir(step int) tea.Cmd {
	count := len(m.cfg.Dirs)
	if count < 2 {
		// One directory: the [/] keys the title and footer promise switch
		// nothing, so the press answered like a dead key. Say so on the same
		// status line every other refusal uses.
		key := "]"
		if step < 0 {
			key = "["
		}
		m.controls.feedback = key + " switches directory: this run has one directory"
		return nil
	}
	old := m.controls
	old.open, old.searching, old.menu, old.input, old.page = false, false, nil, nil, ""
	m.controlIndex = (m.controlIndex + step + count) % count
	m.controls = m.controlDirs[m.controlDir()]
	m.controls.switchTab(old.tab)
	m.controls.open = true
	return m.refreshControls()
}

func (m *model) refreshControls() tea.Cmd {
	return m.refreshControlDir(m.controlDir())
}

func (m *model) refreshControlDir(dir string) tea.Cmd {
	p := m.controlDirs[dir]
	if m.cfg.Controls == nil || p == nil || p.refreshing || p.pending {
		return nil
	}
	p.refreshing = true
	p.nextPoll = m.now.Add(time.Second)
	read, revision := m.cfg.Controls, p.revision
	return func() tea.Msg { return controlSnapshotMsg{dir, read(dir), revision} }
}

func (m *model) controlsReadOnly() bool {
	return m.done || m.finishing || m.controls.finished || m.cfg.Control == nil
}

func (m *model) submitControl(cmd runner.ControlCommand) tea.Cmd {
	p := m.controls
	switch {
	case m.controlsReadOnly():
		p.feedback = "Controls are read-only"
	case !p.haveSnapshot:
		p.feedback = "Waiting for directory controls"
	case p.pending:
		p.feedback = "Waiting for the previous action"
	default:
		// A value-taking action keeps its editor aside until the runner
		// answers: on refusal the typed value reopens for correction
		// instead of being lost. An action with no editor is the
		// snapshot round-trip only.
		var input *controlChoice
		value := ""
		if p.input != nil && p.input.Action == cmd.Action && p.input.Target == cmd.Target {
			choice := *p.input
			input, value = &choice, p.value
		}
		p.input, p.menu = nil, nil
		p.revision++
		p.pending = true
		p.feedback = "Applying " + controlActionLabel(cmd.Action) + "…"
		dir, apply, read := m.controlDir(), m.cfg.Control, m.cfg.Controls
		return func() tea.Msg {
			err := apply(dir, cmd)
			return controlResultMsg{dir, read(dir), cmd, err, input, value}
		}
	}
	return nil
}

func (p *controlPanel) rows() []runner.ControlRow {
	rows := [controlTabCount][]runner.ControlRow{
		p.snapshot.Reviews, p.snapshot.Agents, p.snapshot.Workers, p.snapshot.Settings,
	}[p.tab]
	if p.reviewSets {
		rows = p.snapshot.Groups
	}
	if p.query == "" {
		return rows
	}
	needle := []rune(fuzzy.SearchFold(p.query))
	var matches []runner.ControlRow
	for _, row := range rows {
		i := 0
		for _, r := range fuzzy.SearchFold(normalize.Display(row.ID + " " + row.Label + " " + row.State + " " + row.Detail)) {
			if i == len(needle) {
				break
			}
			if r == needle[i] {
				i++
			}
		}
		if i == len(needle) {
			matches = append(matches, row)
		}
	}
	return matches
}

func (p *controlPanel) setSnapshot(s runner.ControlSnapshot) {
	row := p.selected()
	if p.page == controlHistoryPage && !slices.Equal(p.snapshot.History, s.History) {
		scroll := p.pageScroll
		p.showPage(controlHistoryPage, s.History)
		p.pageScroll = scroll
	}
	p.snapshot = s
	p.haveSnapshot = true
	// Keep runner order within each group and leave the snapshot's slice intact.
	p.snapshot.Reviews = make([]runner.ControlRow, 0, len(s.Reviews))
	for _, scheduled := range []bool{true, false} {
		for _, review := range s.Reviews {
			if (review.Busy > 0 || review.Weight > 0 && review.State != "disabled") == scheduled {
				p.snapshot.Reviews = append(p.snapshot.Reviews, review)
			}
		}
	}
	if p.page == "Row details" {
		p.refreshRowDetails()
	}
	rows := p.rows()
	if row.ID != "" {
		if i := slices.IndexFunc(rows, func(r runner.ControlRow) bool { return r.ID == row.ID }); i >= 0 {
			p.cursor = i
			return
		}
	}
	p.cursor = min(p.cursor, max(len(rows)-1, 0))
}

func (m *model) applyControlSnapshot(dir string, state ControlState) {
	p := m.controlDirs[dir]
	p.finished = p.finished || state.Finished
	p.setSnapshot(state.ControlSnapshot)
	multiDir := len(m.cfg.Dirs) > 1
	if !multiDir {
		for _, review := range m.reviews {
			review.schedule = ""
		}
	}
	for _, row := range state.Reviews {
		if row.ID == "" {
			continue
		}
		review := m.reviews[row.ID]
		if review == nil && (row.Busy > 0 || row.Weight > 0 && (row.State == "enabled" || row.State == "paused")) {
			review = m.review(row.ID)
		}
		if review != nil && !multiDir {
			switch state := runner.Status(row.State); state {
			case statusDisabled, statusPaused, statusUnscheduled:
				review.schedule = state
			}
		}
	}
}

func (p *controlPanel) selected() runner.ControlRow {
	rows := p.rows()
	if p.cursor < len(rows) {
		return rows[p.cursor]
	}
	return runner.ControlRow{}
}

func controlMove(cursor, count, page int, key string) int {
	switch key {
	case "j", "down":
		cursor++
	case "k", "up":
		cursor--
	case "pgdown", "pagedown":
		cursor += page
	case "pgup", "pageup":
		cursor -= page
	case "home":
		cursor = 0
	case "end":
		cursor = count - 1
	}
	return clampi(cursor, 0, max(count-1, 0))
}

func controlText(value string, msg tea.KeyMsg) string {
	switch msg.String() {
	case "ctrl+u":
		return ""
	case "ctrl+w":
		return trimLastWord(value)
	case "backspace", "delete", "ctrl+h":
		return trimLastCluster(value)
	case " ":
		return value + " "
	}
	if msg.Type == tea.KeyRunes {
		return value + string(msg.Runes)
	}
	return value
}

func (m *model) controlKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	p, key := m.controls, msg.String()
	if key == "ctrl+c" {
		p.open, p.searching, p.input, p.menu, p.page = false, false, nil, nil, ""
		return false, nil
	}
	if p.input != nil {
		switch key {
		case "esc":
			p.input = nil
		case "enter":
			if p.input.targetPrompt != "" {
				if strings.TrimSpace(p.value) == "" {
					p.feedback = "Enter a review route"
					return true, nil
				}
				p.input.Target = strings.TrimSpace(p.value)
				p.input.targetPrompt = ""
				p.value = p.input.Value
				p.feedback = ""
				return true, nil
			}
			cmd := p.input.ControlCommand
			cmd.Value = p.value
			return true, m.submitControl(cmd)
		default:
			p.value = controlText(p.value, msg)
		}
		return true, nil
	}
	if p.searching {
		switch key {
		case "esc":
			p.query, p.searching, p.cursor = p.originalQuery, false, 0
		case "enter":
			p.searching = false
		case "up", "down", "pgup", "pageup", "pgdown", "pagedown", "home", "end":
			p.cursor = controlMove(p.cursor, len(p.rows()), m.controlPageSize(), key)
		default:
			p.query = controlText(p.query, msg)
			p.cursor = 0
		}
		return true, nil
	}
	// A pending confirmation owns the next key: enter acts on the
	// stored choice, ctrl+c declines and closes (its usual job), and
	// any other key declines without acting.
	if p.confirm != nil {
		choice := *p.confirm
		p.confirm = nil
		switch key {
		case "enter":
			return true, m.dispatchControl(choice)
		case "ctrl+c":
			p.feedback = controlActionLabel(choice.Action) + " cancelled"
			p.open = false
			return false, nil
		default:
			p.feedback = controlActionLabel(choice.Action) + " cancelled"
			return true, nil
		}
	}
	switch key {
	case "[":
		return true, m.switchControlDir(-1)
	case "]":
		return true, m.switchControlDir(1)
	}
	if p.page != "" {
		switch key {
		case "esc", "q", "?":
			p.page = ""
		default:
			p.pageScroll = scrollHelp(p.pageScroll, key, p.pageLines, m.w, m.h-m.controlExtraRows())
		}
		return true, nil
	}
	if key == "?" {
		p.showPage("Controls help", controlHelp)
		return true, nil
	}
	if p.menu != nil {
		switch key {
		case "esc":
			p.menu = nil
		case "enter":
			return true, m.chooseControl(p.menu[p.menuCursor])
		default:
			p.menuCursor = controlMove(p.menuCursor, len(p.menu), m.controlPageSize(), key)
		}
		return true, nil
	}

	switch key {
	case "q", "r":
		p.open = false
		return false, nil
	case "m":
		toggleMotionStill()
	case "esc", "c":
		if key == "esc" && p.query != "" {
			p.query, p.cursor = "", 0
		} else if key == "esc" && p.reviewSets {
			p.switchTab(controlReviews)
		} else {
			p.open = false
		}
	case "g":
		if p.tab == controlReviews {
			p.reviewSets = !p.reviewSets
			p.cursor, p.query = 0, ""
		} else {
			p.feedback = "g toggles review sets: use the Reviews tab"
		}
	case "tab", "right":
		p.switchTab((p.tab + 1) % controlTabCount)
	case "shift+tab", "backtab", "left":
		p.switchTab((p.tab + controlTabCount - 1) % controlTabCount)
	case "1", "2", "3", "4":
		p.switchTab(int(key[0] - '1'))
	case "/":
		p.originalQuery, p.searching = p.query, true
	case "i":
		if row := p.selected(); row.ID != "" {
			if p.reviewSets {
				p.showPage("Review set", []string{row.ID, row.Detail})
			} else {
				p.detailRowID = row.ID
				p.showPage("Row details", controlDetails(p.tab, row))
			}
		} else {
			p.feedback = "Select a row first"
		}
	case "H":
		p.showPage(controlHistoryPage, p.snapshot.History)
	case "enter":
		row := p.selected()
		if menu := p.choices(row); len(menu) > 0 {
			p.menu, p.menuCursor, p.menuLabel = menu, 0, controlRowLabel(row)
		} else {
			p.feedback = "Select a row first"
		}
	case "f":
		if p.tab == controlWorkers {
			m.selectFeedLane(p.selected())
		} else {
			p.feedback = "f follows a worker's feed: use the Workers tab"
		}
	case " ", "p", "+", "=", "-", "s", "l", "d", "a":
		return true, m.controlShortcut(key)
	default:
		p.cursor = controlMove(p.cursor, len(p.rows()), m.controlPageSize(), key)
	}
	return true, nil
}

func (p *controlPanel) switchTab(tab int) {
	p.tab, p.cursor, p.query, p.reviewSets = tab, 0, "", false
}

func (p *controlPanel) showPage(title string, lines []string) {
	p.page, p.pageScroll = title, 0
	p.pageLines = []string{title}
	for _, line := range lines {
		p.pageLines = append(p.pageLines, strings.Split(normalize.Document(line), "\n")...)
	}
	if len(lines) == 0 {
		p.pageLines = append(p.pageLines, "No entries")
	}
}

func (p *controlPanel) refreshRowDetails() {
	rows := [controlTabCount][]runner.ControlRow{
		p.snapshot.Reviews, p.snapshot.Agents, p.snapshot.Workers, p.snapshot.Settings,
	}[p.tab]
	i := slices.IndexFunc(rows, func(row runner.ControlRow) bool { return row.ID == p.detailRowID })
	if i < 0 {
		p.showPage("Row details", []string{"Row no longer available"})
		return
	}
	scroll := p.pageScroll
	p.showPage("Row details", controlDetails(p.tab, rows[i]))
	p.pageScroll = scroll
}

// controlConfirmable reports whether an action discards operator
// state and so asks before it acts: reset restores every setting and
// pool to its starting state, agent-remove drops the agent for good.
// Dispatching either on the same enter that opens a harmless action
// loses work to one stray press; the second enter is the click's
// confirmation.
func controlConfirmable(action string) bool {
	return action == "reset" || action == "agent-remove"
}

func (m *model) chooseControl(choice controlChoice) tea.Cmd {
	if controlConfirmable(choice.Action) {
		m.controls.confirm = &choice
		m.controls.menu = nil
		m.controls.feedback = controlActionLabel(choice.Action) + ": press enter again to confirm, any other key cancels"
		return nil
	}
	return m.dispatchControl(choice)
}

func (m *model) dispatchControl(choice controlChoice) tea.Cmd {
	if choice.prompt != "" {
		m.controls.input = &choice
		m.controls.value = choice.Value
		if choice.targetPrompt != "" {
			m.controls.value = ""
		}
		m.controls.feedback = ""
		return nil
	}
	return m.submitControl(choice.ControlCommand)
}

func (p *controlPanel) choices(row runner.ControlRow) []controlChoice {
	if p.reviewSets {
		if row.ID == "" {
			return nil
		}
		return []controlChoice{
			controlOption("group-enable", row.ID, ""), controlOption("group-disable", row.ID, ""),
			controlOption("group-pause", row.ID, "Duration (blank for indefinite)"),
			controlOption("group-resume", row.ID, ""), controlOption("group-skip", row.ID, ""),
		}
	}
	if p.tab == controlSettings {
		global := []controlChoice{
			controlOption("pause", "", ""), controlOption("resume", "", ""),
			controlOption("finish-loop", "", ""), controlOption("save-preset", "", "Preset name"),
			controlOption("copy-command", "", ""), controlOption("reset", "", ""),
		}
		if row.ID == "" {
			return global
		}
		for i, choice := range global {
			if choice.Action == row.ID {
				return append([]controlChoice{choice}, slices.Delete(global, i, i+1)...)
			}
		}
		prompt := "New value"
		switch row.ID {
		case "jobs-for":
			prompt = "N@duration (e.g. 3@15m) or 0"
		case "resume-at":
			prompt = "RFC3339 timestamp or 0"
		case "extend":
			prompt = "Loops to add"
		}
		choice := controlOption(row.ID, row.ID, prompt)
		choice.Value = settingValue(row)
		return append([]controlChoice{choice}, global...)
	}
	option := func(action, prompt string) controlChoice { return controlOption(action, row.ID, prompt) }
	switch p.tab {
	case controlReviews:
		if row.ID == "" {
			return nil
		}
		return []controlChoice{
			option("review-enable", ""), option("review-disable", ""),
			option("review-pause", "Duration (blank for indefinite)"),
			option("review-resume", ""), option("review-weight", "Weight"), option("review-once", ""),
			option("review-next", ""), option("review-skip", ""), option("review-retry", ""),
			option("review-split", "Split count"), option("review-paths", "Paths (comma-separated)"),
		}
	case controlAgents:
		choices := []controlChoice{controlOption("agent-add", "", "Agent spec")}
		if row.ID != "" {
			choices = append([]controlChoice{
				option("agent-enable", ""), option("agent-disable", ""),
				option("agent-pause", "Duration (blank for indefinite)"), option("agent-resume", ""),
				option("agent-remove", ""), option("agent-drain", ""),
				option("agent-weight", "Weight"), option("agent-limit", "Limit"), option("agent-model", "Model"),
				option("agent-effort", "Effort"), option("agent-retry", ""), option("agent-budget", "Token budget"),
				option("agent-failure-threshold", "Consecutive failures (0 disables)"),
			}, choices...)
		}
		for _, action := range []string{"agent-prefer", "agent-pin", "agent-exclude", "agent-fallback"} {
			prompt := "Agent ID (blank clears)"
			if action == "agent-exclude" || action == "agent-fallback" {
				prompt = "Agent IDs, comma-separated (blank clears)"
			}
			choice := controlOption(action, "", prompt)
			choice.targetPrompt = "Review ID, commit or conflict"
			choice.Value = row.ID
			choices = append(choices, choice)
		}
		return choices
	default:
		jobs := controlOption("jobs", "", "Worker count")
		if row.ID == "" {
			return []controlChoice{jobs}
		}
		return []controlChoice{
			option("worker-pause", ""), option("worker-resume", ""),
			option("worker-drain", ""), jobs,
		}
	}
}

func settingValue(row runner.ControlRow) string {
	switch row.ID {
	case "max-loops", "max-reviews":
		return strconv.Itoa(row.Limit)
	case "jobs":
		if row.State == "" {
			return strconv.Itoa(row.Limit)
		}
	}
	return row.State
}

func (p *controlPanel) setting(id string) runner.ControlRow {
	if p == nil {
		return runner.ControlRow{}
	}
	for _, row := range p.snapshot.Settings {
		if row.ID == id {
			return row
		}
	}
	return runner.ControlRow{}
}

func (p *controlPanel) globalPaused() bool {
	return p.setting("pause").State == "paused"
}

func (p *controlPanel) workerCount() (int, bool) {
	row := p.setting("jobs")
	if row.ID == "" {
		return 0, false
	}
	n, err := strconv.Atoi(settingValue(row))
	return n, err == nil && n >= 0
}

func controlOption(action, target, prompt string) controlChoice {
	return controlChoice{Action: action, Target: target, prompt: prompt}
}

func (m *model) controlShortcut(key string) tea.Cmd {
	p := m.controls
	if p.reviewSets {
		if row := p.selected(); key == "p" && row.ID != "" {
			return m.chooseControl(controlOption("group-pause", row.ID, "Duration (blank for indefinite)"))
		}
		p.feedback = "Review sets take p only here: enter opens the full menu"
		return nil
	}
	if key == "a" && p.tab == controlAgents {
		return m.chooseControl(controlOption("agent-add", "", "Agent spec"))
	}
	row := p.selected()
	if row.ID == "" && p.tab != controlWorkers && p.tab != controlSettings {
		p.feedback = "Select a row first"
		return nil
	}
	prefix := [controlTabCount]string{"review-", "agent-", "worker-", ""}[p.tab]
	state := strings.Fields(strings.ToLower(row.State))
	hasState := func(s string) bool { return slices.Contains(state, s) }
	switch key {
	case " ":
		switch p.tab {
		case controlReviews, controlAgents:
			action := "disable"
			if hasState("disabled") || hasState("off") || hasState("unscheduled") || hasState("draining") ||
				hasState("zero") || hasState("budget") || hasState("failure") {
				action = "enable"
			}
			return m.submitControl(controlOption(prefix+action, row.ID, "").ControlCommand)
		case controlSettings:
			switch row.State {
			case "true", "false":
				return m.submitControl(runner.ControlCommand{Action: row.ID, Target: row.ID, Value: strconv.FormatBool(row.State == "false")})
			}
			p.feedback = "space toggles a true/false setting: use enter for this one"
			return nil
		case controlWorkers:
			if row.ID != "" {
				p.feedback = "space does nothing for a worker: p pauses or resumes it"
				return nil
			}
			key = "p"
		}
	}
	switch key {
	case "p":
		if p.tab == controlWorkers && row.ID == "" && p.jobs == 0 {
			p.feedback = "Select a row first"
			return nil
		}
		target, action := row.ID, prefix+"pause"
		paused := hasState("paused") || p.tab == controlWorkers &&
			(hasState("drained") || hasState("draining") || hasState("failed"))
		if p.tab == controlSettings {
			target = ""
			paused = p.globalPaused()
		}
		if paused {
			action = prefix + "resume"
		}
		return m.submitControl(runner.ControlCommand{Action: action, Target: target})
	case "s":
		if p.tab == controlReviews && row.ID != "" {
			return m.chooseControl(controlOption("review-split", row.ID, "Split count"))
		}
	case "l":
		if p.tab == controlAgents && row.ID != "" {
			return m.chooseControl(controlOption("agent-limit", row.ID, "Limit"))
		}
	case "d":
		if (p.tab == controlAgents || p.tab == controlWorkers) && row.ID != "" {
			return m.submitControl(controlOption(prefix+"drain", row.ID, "").ControlCommand)
		}
	case "+", "=", "-":
		return m.adjustControl(row, key != "-")
	}
	// A shortcut aimed at another tab's row (l for an agent limit while on
	// Reviews, s off it, d off Agents/Workers) used to answer nothing: the
	// press looked dead. Name the tab the key belongs to, on the same
	// status line every other refusal uses.
	switch key {
	case "s":
		p.feedback = "s splits a review: use the Reviews tab"
	case "l":
		p.feedback = "l sets an agent limit: use the Agents tab"
	case "d":
		p.feedback = "d drains an agent or worker: use the Agents or Workers tab"
	case "+", "=", "-":
		p.feedback = "+/- adjusts weight here; on Settings it adjusts jobs"
	}
	return nil
}

func (m *model) adjustControl(row runner.ControlRow, increase bool) tea.Cmd {
	p := m.controls
	value, minValue := row.Weight, 0
	var cmd runner.ControlCommand
	switch p.tab {
	case controlReviews:
		cmd = controlOption("review-weight", row.ID, "").ControlCommand
	case controlAgents:
		cmd = controlOption("agent-weight", row.ID, "").ControlCommand
	case controlWorkers, controlSettings:
		if p.tab == controlSettings && row.ID != "jobs" {
			p.feedback = "+/- adjusts jobs on Settings: select the jobs row"
			return nil
		}
		var known bool
		value, known = p.workerCount()
		if !known {
			for _, worker := range p.snapshot.Workers {
				if worker.State != "drained" && worker.State != "draining" {
					value++
				}
			}
			if len(p.snapshot.Workers) == 0 {
				value = p.jobs
				if value == 0 {
					value = max(m.cfg.Jobs, 1)
				}
			}
		}
		minValue = 1
		cmd.Action = "jobs"
	}
	switch {
	case increase && value < math.MaxInt:
		value++
	case !increase && value > minValue:
		value--
	default:
		// At the bound the key cannot move: say so instead of looking
		// dead, the way every other refusal reaches this status line.
		if increase {
			p.feedback = "Already at the maximum"
		} else {
			p.feedback = "Already at the minimum (" + strconv.Itoa(minValue) + ")"
		}
		return nil
	}
	cmd.Value = strconv.Itoa(value)
	return m.submitControl(cmd)
}

func (m *model) selectFeedLane(row runner.ControlRow) {
	lane, err := strconv.Atoi(row.ID)
	if err != nil || lane < 1 {
		m.controls.feedback = "Select a numbered worker lane"
		return
	}
	dir := m.controlDir()
	if lane == m.feedLane && dir == m.feedDir {
		m.filterFeedLane(0, "")
	} else {
		m.filterFeedLane(lane, dir)
	}
	m.controls.open = false
}

func (m *model) filterFeedLane(lane int, dir string) {
	m.feedLane, m.feedDir, m.feedDirty, m.scroll = lane, dir, true, 0
}

func (m *model) keepFeedLine(line feedLine) bool {
	return m.keepFeedLinePtr(&line)
}

func (m *model) keepFeedLinePtr(line *feedLine) bool {
	return (m.feedLane == 0 || m.feedLane == line.lane && (m.feedDir == "" || m.feedDir == line.dir)) && m.filter.keepKind(line.kind)
}
