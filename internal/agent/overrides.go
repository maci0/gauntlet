// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"fmt"

	"github.com/maci0/gauntlet/internal/fuzzy"
)

// Overrides are the agents one command line defines with --agent-cmd, by
// folded name. They win over agents.json and the shipped definitions without
// touching them, so they end with the run that gave them. Its methods answer
// for that command line before anything runs; the package functions of the same
// names answer for the run in progress. A nil Overrides defines nothing.
type Overrides map[string]override

type override struct {
	name string
	def  Custom
}

// active is what SetOverrides installed. Guarded by customMu; the map itself
// never changes once parsed.
var active Overrides

// ParseAgentCmds parses every --agent-cmd of one command line. A name given two
// definitions is a typo, not a choice: the last one would win in silence.
func ParseAgentCmds(cmds []string) (Overrides, error) {
	defs := make(Overrides, len(cmds))
	given := make(map[string]string, len(cmds))
	var refused error
	for _, c := range cmds {
		name, def, err := ParseAgentCmd(c)
		if err != nil {
			return nil, fmt.Errorf("--agent-cmd %s: %w", c, err)
		}
		key := foldName(name)
		if prev, dup := given[key]; dup && prev != c {
			return nil, fmt.Errorf("--agent-cmd given twice for %s: %s and %s", name, prev, c)
		}
		if refused == nil && isBuiltinTool(name) {
			refused = fmt.Errorf("--agent-cmd %s: %w", c, builtinError(name))
		}
		given[key] = c
		defs[key] = override{name, def}
	}
	if refused != nil {
		return nil, refused
	}
	return defs, nil
}

// SetOverrides makes defs the definitions of the run that starts, in place of
// all those of the run before it.
func SetOverrides(defs Overrides) {
	customMu.Lock()
	defer customMu.Unlock()
	active = defs
}

func current() Overrides {
	customMu.RLock()
	defer customMu.RUnlock()
	return active
}

// Overridden reports whether the run in progress defines name itself.
func Overridden(name string) bool {
	_, ok := current()[foldName(name)]
	return ok
}

// CustomDef is the package function for this command line.
func (o Overrides) CustomDef(name string) (Custom, bool) {
	if len(o) > 0 {
		if d, ok := o[foldName(name)]; ok {
			return cloneCustom(d.def), true
		}
	}
	customMu.RLock()
	defer customMu.RUnlock()
	if key, ok := lookupCustom(fuzzy.NFC(name)); ok {
		return cloneCustom(custom[key]), true
	}
	def, ok := optionalCustom[foldName(name)]
	return cloneCustom(def), ok
}

func (o Overrides) customNames() []string {
	customMu.RLock()
	defer customMu.RUnlock()
	out := make([]string, 0, len(o)+len(custom)+len(optionalCustom))
	for _, d := range o {
		out = append(out, d.name)
	}
	for n := range custom {
		if _, ok := o[foldName(n)]; !ok {
			out = append(out, n)
		}
	}
	for n := range optionalCustom {
		if _, ok := o[n]; !ok {
			if _, exists := lookupCustom(n); !exists {
				out = append(out, n)
			}
		}
	}
	fuzzy.Sort(out)
	return out
}
