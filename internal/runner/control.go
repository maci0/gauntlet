// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

// ControlCommand applies an action to a row or to the run.
type ControlCommand struct {
	Action, Target, Value string
}

// ControlRow describes an item available for live control.
type ControlRow struct {
	ID, Label, State, Detail               string
	Weight, Split, Limit, Busy, OK, Failed int
}

// ControlSnapshot contains the current live controls and their history.
type ControlSnapshot struct {
	Reviews, Agents, Workers, Settings []ControlRow
	History                            []string
}
