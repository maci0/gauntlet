// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/runx"
)

type dashboardControls struct {
	runs   []*dirRun
	argv   []string
	bin    map[string]string
	output io.Writer
}

func (c dashboardControls) target() (*dirRun, error) {
	if len(c.runs) != 1 {
		return nil, errors.New("live controls require a single directory")
	}
	if c.runs[0].r == nil {
		return nil, errors.New("this directory has already finished")
	}
	return c.runs[0], nil
}

func (c dashboardControls) snapshot() runner.ControlSnapshot {
	d, err := c.target()
	if err != nil {
		return runner.ControlSnapshot{Settings: []runner.ControlRow{{Label: err.Error(), State: "unavailable"}}}
	}
	return d.r.Controls()
}

func (c dashboardControls) apply(cmd runner.ControlCommand) error {
	d, err := c.target()
	if err != nil {
		return err
	}
	switch cmd.Action {
	case "copy-command", "save-preset":
		preset, err := effectiveDashboardPreset(d, c.argv, c.bin, d.r.Controls(), cmd.Action == "save-preset")
		if err != nil {
			return err
		}
		if cmd.Action == "save-preset" {
			return preset.save(cmd.Value)
		}
		return preset.copyTo(c.output)
	case "review-enable":
		if _, ok := d.set.Get(cmd.Target); !ok {
			return errors.New("the review is missing from the discovered catalog")
		}
	case "agent-enable", "agent-resume":
		for _, row := range d.r.Controls().Agents {
			if row.ID == cmd.Target {
				if err := validateDashboardAgent(row.Label, c.bin); err != nil {
					return err
				}
				break
			}
		}
	}
	return d.r.Control(cmd)
}

type dashboardPreset struct {
	Cwd  string   `json:"cwd"`
	Argv []string `json:"argv"`
}

var presetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func (p dashboardPreset) save(name string) error {
	name = strings.TrimSpace(name)
	if !presetName.MatchString(name) {
		return errors.New("preset name must be 1 to 64 letters, digits, underscores or hyphens, starting with a letter or digit")
	}
	root, ok := gauntlethome.Dir()
	if !ok {
		return errors.New("preset needs a usable state directory")
	}
	dir := filepath.Join(root, "presets")
	if err := gauntlethome.MkdirAllPrivateDurable(dir); err != nil {
		return err
	}
	return gauntlethome.WriteStreamAtomic(dir, ".preset-", filepath.Join(dir, name+".json"), 0o600,
		func(w io.Writer) error { return json.NewEncoder(w).Encode(p) })
}

func (p dashboardPreset) copyTo(w io.Writer) error {
	words := make([]string, 0, len(p.Argv)+1)
	words = append(words, "gauntlet")
	for _, arg := range p.Argv {
		words = append(words, runx.ShQuote(arg))
	}
	command := "(cd " + runx.ShQuote(p.Cwd) + " && " + strings.Join(words, " ") + ")"
	// OSC 52 sends the command to the terminal clipboard without invoking a shell.
	_, err := fmt.Fprintf(w, "\x1b]52;c;%s\x1b\\", base64.StdEncoding.EncodeToString([]byte(command)))
	return err
}

func effectiveDashboardPreset(d *dirRun, argv []string, bin map[string]string, snapshot runner.ControlSnapshot, saving bool) (dashboardPreset, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return dashboardPreset{}, err
	}
	if strings.Contains(d.dir, "$") || isGlob(d.dir) || strings.TrimSpace(d.dir) != d.dir {
		return dashboardPreset{}, errors.New("the resolved directory cannot be expressed as a literal --dir")
	}
	settings := map[string]string{"dir": d.dir}
	var reviewNames, splits, agents []string
	weights := make(map[string]int)
	for _, row := range snapshot.Reviews {
		if row.Weight <= 0 || row.State != "enabled" {
			continue
		}
		if _, ok := d.set.Get(row.ID); !ok {
			return dashboardPreset{}, errors.New("a selected review is missing from the discovered catalog")
		}
		weights[row.ID] = row.Weight
		if row.Split > 1 {
			splits = append(splits, row.ID+"="+strconv.Itoa(row.Split))
		}
	}
	// Preserve the startup order for seeded shuffles, then add new weight.
	for _, name := range d.reviews {
		if weights[name] > 0 {
			reviewNames = append(reviewNames, name)
			weights[name]--
		}
	}
	for _, row := range snapshot.Reviews {
		for range weights[row.ID] {
			reviewNames = append(reviewNames, row.ID)
		}
	}
	if len(reviewNames) == 0 {
		return dashboardPreset{}, errors.New("select at least one review before exporting the command")
	}
	settings["reviews"] = strings.Join(reviewNames, ",")
	if expanded, err := d.set.Expand(settings["reviews"], "--reviews", false); err != nil || !slices.Equal(reviewNames, expanded) {
		return dashboardPreset{}, errors.New("the selected reviews cannot be expressed as --reviews")
	}
	settings["split"] = strings.Join(splits, ",")
	for _, row := range snapshot.Agents {
		switch row.State {
		case "removed", "disabled", "draining", "paused", "zero weight":
			continue
		}
		// Agent IDs stay stable when a model or effort is edited.
		if err := validateDashboardAgent(row.Label, bin); err != nil {
			return dashboardPreset{}, err
		}
		if slices.Contains(agents, row.Label) {
			return dashboardPreset{}, errors.New("multiple enabled agents have the same effective spec")
		}
		agents = append(agents, row.Label)
	}
	if len(agents) == 0 {
		return dashboardPreset{}, errors.New("enable at least one agent before exporting the command")
	}
	settings["agents"] = strings.Join(agents, ",")

	for _, row := range snapshot.Settings {
		switch row.ID {
		case "max-loops", "max-reviews":
			settings[row.ID] = strconv.Itoa(row.Limit)
		case "jobs":
			for _, value := range []string{row.State, row.Detail, strconv.Itoa(row.Limit)} {
				if n, err := strconv.Atoi(value); err == nil && n > 0 {
					settings["jobs"] = strconv.Itoa(n)
					break
				}
			}
		case "retries", "token-budget":
			settings[row.ID] = row.State
		case "timeout", "time-budget":
			name := row.ID
			if name == "time-budget" {
				name = "runtime"
			}
			duration, err := time.ParseDuration(row.State)
			if err != nil || duration < 0 || duration%time.Second != 0 || name == "timeout" && duration == 0 {
				return dashboardPreset{}, fmt.Errorf("the current %s cannot be expressed as --%s", row.Label, name)
			}
			settings[name] = strconv.FormatInt(int64(duration/time.Second), 10) + "s"
		}
	}
	args, err := dashboardArgs(argv, settings, saving)
	if err != nil {
		return dashboardPreset{}, err
	}
	for _, value := range append([]string{cwd}, args...) {
		if !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) ||
			runx.RedactSecrets(value) != value || runx.RedactUserinfo(value) != value {
			return dashboardPreset{}, errors.New("the command contains credentials or characters that cannot be exported safely")
		}
	}
	if err := validateDashboardArgs(args); err != nil {
		return dashboardPreset{}, err
	}
	return dashboardPreset{Cwd: cwd, Argv: args}, nil
}

func validateDashboardAgent(label string, bin map[string]string) error {
	specs, err := agent.ParseSpecs(label)
	if err != nil || len(specs) != 1 || specs[0].Label() != label {
		return errors.New("the agent cannot be expressed as --agents")
	}
	tool := specs[0].Tool
	path := runx.AbsPATH()
	if b := bin[tool]; b != "" {
		if runx.LookPathIn(path, b) == "" {
			return errors.New("the agent's executable override is unavailable")
		}
	} else if runx.LookPathIn(path, agent.Binary(tool)) == "" &&
		(tool != "dsh" || runx.LookPathIn(path, "bunx") == "") {
		return errors.New("the agent is unavailable")
	}
	return nil
}

func dashboardArgs(argv []string, settings map[string]string, saving bool) ([]string, error) {
	_, flags := peelSubcommand(argv)
	fs := sharedPeelFlagSet()
	flags = expandAttachedValues(fs, flags)
	var args []string
	for i := 0; i < len(flags) && flags[i] != "--"; i++ {
		name, value, attached := strings.Cut(strings.TrimLeft(flags[i], "-"), "=")
		if takesNextArg(fs, name, attached) {
			i++
			value, attached = flags[i], true
		}
		if long, ok := strings.CutPrefix(flagLongForms[name], "/--"); ok {
			name = long
		}
		switch name {
		case "dirs", "target-dirs", "exclude", "suggest", "suggest-agent", "suggest-timeout":
			continue
		case "once":
			if _, ok := settings["max-loops"]; ok {
				continue
			}
		case "append", "agent-cmd", "usage-cmd":
			if saving {
				return nil, fmt.Errorf("cannot save a preset containing --%s", name)
			}
		}
		if _, replaced := settings[name]; replaced {
			continue
		}
		arg := spellFlag(name)
		if attached {
			arg += "=" + value
		}
		args = append(args, arg)
	}
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		if value := settings[name]; value != "" {
			args = append(args, "--"+name+"="+value)
		}
	}
	return args, nil
}

func validateDashboardArgs(args []string) error {
	var opts options
	fs, raw := buildFlagSet(&opts)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return errors.New("the effective settings cannot be expressed as CLI flags")
	}
	opts.paths = raw.paths
	if err := parseSplit(&opts, raw.split); err != nil {
		return fmt.Errorf("the configured split cannot be exported: %w", err)
	}
	if opts.jobs == 1 && opts.jobsTarget != "" || opts.jobs > 1 && opts.continueSessions {
		return errors.New("the current jobs count conflicts with startup flags")
	}
	return nil
}
