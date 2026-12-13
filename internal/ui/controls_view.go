// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

var controlHelp = []string{
	"1 Reviews   2 Agents   3 Workers   4 Settings",
	"Tab / Shift+Tab: next / previous tab",
	"[ / ]: previous / next directory",
	"j/k or arrows: move   PgUp/PgDn: page   Home/End: first/last",
	"/: fuzzy search   Enter: keep search or open actions   Esc: back",
	"g: switch between Reviews and Review sets   i: details   H: history",
	"Space: toggle enabled, paused, or a boolean setting",
	"p: pause/resume   Enter lists timed pauses where available",
	"+/-: adjust weight or worker count   s: split a review",
	"l: agent limit   d: drain an agent or worker   a: add an agent",
	"f: show selected worker's feed   Dashboard Esc at live edge: all lanes",
	"Settings actions include finish loop, save preset, copy command and reset.",
	"Reset and remove agent ask first: press enter again to confirm.",
	"Ctrl+C: dashboard stop   q/r from the list: dashboard quit/rerun",
}

func (m *model) controlExtraRows() int {
	if len(m.cfg.Dirs) > 1 {
		return 1
	}
	return 0
}

func (m *model) controlPageSize() int {
	return max(m.h-4-m.controlExtraRows(), 1)
}

func (m *model) renderControls() string {
	if m.w <= 0 || m.h <= 0 {
		return ""
	}
	if m.controlExtraRows() == 0 {
		return m.renderControlBody(m.h)
	}
	p := m.controls
	status := "Running"
	switch {
	case p.finished || m.done:
		status = "Finished"
	case m.finishing:
		status = "Finishing"
	case !p.haveSnapshot:
		status = "Loading"
	case p.globalPaused():
		status = "Paused"
	}
	heading := fmt.Sprintf("[%d/%d] %s  ", m.controlIndex+1, len(m.cfg.Dirs), status)
	heading = clip(heading+dirLabel(m.controlDir(), m.w-cellWidth(heading)), m.w)
	if m.h == 1 {
		return heading
	}
	return heading + "\n" + m.renderControlBody(m.h-1)
}

func (m *model) renderControlBody(h int) string {
	p := m.controls
	if p.page != "" {
		rows := helpRows(p.pageLines, m.w)
		size := max(h-1, 1)
		start := clampi(p.pageScroll, 0, max(len(rows)-size, 0))
		lines := append([]string{}, rows[start:min(start+size, len(rows))]...)
		lines = append(lines, "Esc back  ↑/↓ scroll")
		return clipBlock(lines, m.w, h)
	}
	status := p.feedback
	if status == "" && m.controlsReadOnly() {
		status = "Read-only"
	}
	if p.input != nil {
		return m.renderControlInput(status, h)
	}

	title := m.controlTabTitle()
	footer := "? help  Esc back  Enter actions  / search"
	if p.reviewSets {
		footer = "g reviews  " + footer
	} else if p.tab == controlReviews {
		footer = "g sets  " + footer
	}
	var body []string
	cursor := p.cursor
	if p.menu != nil {
		title = "Actions"
		if p.menuLabel != "" {
			title += " | " + p.menuLabel
		}
		cursor = p.menuCursor
		for _, choice := range p.menu {
			body = append(body, controlActionLabel(choice.Action))
		}
		footer = "Enter select  Esc back  ? help"
	} else {
		for _, row := range p.rows() {
			if p.reviewSets {
				body = append(body, controlRowLabel(row))
			} else {
				body = append(body, controlSummary(p.tab, row))
			}
		}
		if p.searching {
			title = controlInputTail("/ ", p.query, m.w)
			footer = "Enter keep search  Esc cancel"
		} else if p.query != "" {
			title += " / " + normalize.Display(p.query)
		}
		if len(body) == 0 {
			switch {
			case p.refreshing && !p.haveSnapshot && p.query == "":
				body = []string{"Loading…"}
			case p.query != "":
				body = []string{"No matches (esc clears search)"}
			case p.tab == controlWorkers:
				empty := "No worker rows"
				if target, known := p.workerCount(); known && !m.cfg.StackedPRs {
					if target == 1 && m.cfg.Jobs <= 1 {
						empty = "Sequential · target 1"
					} else {
						empty = "Target " + itoa(target) + " · no worker rows"
					}
					if !m.controlsReadOnly() && !p.searching {
						footer = "Enter jobs menu  +/- resize  Esc back  ? help"
					}
				}
				body = []string{empty}
			default:
				body = []string{"No rows yet (tab or 1-4 switches tab)"}
			}
			cursor = -1
		}
	}
	lines := []string{title}
	if h == 2 && status != "" && !p.searching {
		lines[0] = status
		status = ""
	}
	cursor = min(cursor, len(body)-1)
	size := m.controlPageSize()
	start := max(0, cursor-size+1)
	for i, line := range body[start:min(start+size, len(body))] {
		switch {
		case cursor < 0:
			lines = append(lines, line)
		case start+i == cursor:
			// The cursor bar names itself, as the picker's does: a bare
			// ">" is a shape a screen reader has to guess at (SC 1.3.3).
			lines = append(lines, renderPalette(paletteInfo, "cursor:> ")+line)
		default:
			lines = append(lines, "  "+line)
		}
	}
	if h == 1 && !p.searching {
		if status != "" {
			return trim(status, m.w)
		}
		return trim(lines[1], m.w)
	}
	if status != "" {
		lines = append(lines, status)
	}
	if m.controlExtraRows() > 0 && p.menu == nil && !p.searching {
		footer = "[/] directory  " + footer
	}
	return clipBlock(append(lines, footer), m.w, h)
}

func (m *model) controlTabTitle() string {
	p := m.controls
	tabs := controlTabs
	if p.reviewSets {
		tabs[controlReviews] = "Review sets"
	}
	for i, name := range tabs {
		tabs[i] = fmt.Sprintf("%d %s", i+1, name)
	}
	active := tabs[p.tab]
	tabs[p.tab] = "[" + active + "]"
	strip := strings.Join(tabs[:], "  ")
	if cellWidth(strip+"  Tab switch") <= m.w {
		return strip + "  Tab switch"
	}
	if cellWidth(strip) <= m.w {
		return strip
	}
	return active + " | Controls"
}

func (m *model) renderControlInput(status string, h int) string {
	p := m.controls
	prompt, enter := p.input.prompt, "apply"
	if p.input.targetPrompt != "" {
		prompt, enter = p.input.targetPrompt, "next"
	}
	value := controlInputTail("> ", p.value, m.w)
	switch {
	case h == 1:
		return value
	case h == 2 && status != "":
		return clipBlock([]string{status, value}, m.w, h)
	case h <= 3:
		return clipBlock([]string{prompt, value, status}, m.w, h)
	}
	title := controlActionLabel(p.input.Action)
	if target := normalize.Display(p.input.Target); target != "" {
		title += " | " + target
	}
	lines := []string{title, prompt, value}
	if status != "" {
		lines = append(lines, status)
	}
	return clipBlock(append(lines, "Enter "+enter+"  Esc back"), m.w, h)
}

func controlInputTail(prefix, value string, width int) string {
	rows := helpRows([]string{normalize.Display(value) + "▏"}, max(width-cellWidth(prefix), 1))
	return clip(prefix+rows[len(rows)-1], width)
}

func controlActionLabel(action string) string {
	if action == "agent-retry" {
		return "clear cooldown"
	}
	for _, prefix := range []string{"review-", "group-", "agent-", "worker-"} {
		action = strings.TrimPrefix(action, prefix)
	}
	return strings.ReplaceAll(normalize.Display(action), "-", " ")
}

func controlRowLabel(row runner.ControlRow) string {
	if label := normalize.Display(row.Label); label != "" {
		return label
	}
	return normalize.Display(row.ID)
}

func controlSummary(tab int, row runner.ControlRow) string {
	label := controlRowLabel(row)
	state := normalize.Display(row.State)
	switch tab {
	case controlSettings:
		state = normalize.Display(settingValue(row))
		if row.ID == "finish-loop" && row.State == "pending" {
			state += " · loop " + itoa(row.Limit)
		}
	case controlReviews, controlAgents:
		state = strings.TrimSpace(state + "  weight " + itoa(row.Weight))
	}
	if state != "" {
		return label + "  " + state
	}
	return label
}

func controlDetails(tab int, row runner.ControlRow) []string {
	lines := []string{controlSummary(tab, row), "ID: " + row.ID}
	switch tab {
	case controlReviews:
		lines = append(lines, fmt.Sprintf("Weight %d   Split %d", row.Weight, row.Split))
	case controlAgents:
		lines = append(lines, fmt.Sprintf("Weight %d   Limit %d", row.Weight, row.Limit))
	}
	if tab != controlSettings {
		lines = append(lines, fmt.Sprintf("Busy %d   OK %d   Failed %d", row.Busy, row.OK, row.Failed))
	}
	if row.Detail != "" {
		lines = append(lines, row.Detail)
	}
	return lines
}

// ControlMenu presents the same rows, actions and editors to browser clients.
type ControlMenu struct {
	Rows     []ControlItem
	Selected string
	Details  []string
	Actions  []ControlAction
}

// ControlItem is one menu row: its stable ID and its one-line summary.
type ControlItem struct{ ID, Summary string }

// ControlAction is one action offered for the selected row. Action names the verb, Label its shown text, Target and Prompt (with TargetPrompt) its operand, and Value its editor value when it takes one.
type ControlAction struct{ Action, Label, Target, Prompt, TargetPrompt, Value string }

// Menu builds the browser menu for section, selecting the row with ID selected. An unknown section falls back to the reviews tab.
func (state ControlState) Menu(section, selected string) ControlMenu {
	p := controlPanel{tab: slices.Index(controlTabs[:], section), reviewSets: section == "Review sets"}
	if p.tab < 0 {
		p.tab = controlReviews
	}
	p.setSnapshot(state.ControlSnapshot)
	var menu ControlMenu
	for i, row := range p.rows() {
		if row.ID == selected {
			p.cursor = i
		}
		label := controlSummary(p.tab, row)
		if p.reviewSets {
			label = controlRowLabel(row)
		}
		menu.Rows = append(menu.Rows, ControlItem{row.ID, label})
	}
	row := p.selected()
	menu.Selected = row.ID
	if row.ID != "" {
		menu.Details = controlDetails(p.tab, row)
		if p.reviewSets {
			menu.Details = []string{row.Detail}
		}
	}
	for _, c := range p.choices(row) {
		menu.Actions = append(menu.Actions, ControlAction{
			c.Action, controlActionLabel(c.Action), c.Target, c.prompt, c.targetPrompt, c.Value,
		})
	}
	return menu
}
