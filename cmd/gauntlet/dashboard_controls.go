// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"cmp"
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
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/runx"
	"github.com/maci0/gauntlet/internal/ui"
)

type dashboardControls struct {
	runs        []*dirRun
	argv        []string
	bin         map[string]string
	output      io.Writer
	copyCommand func(string)
}

func (c dashboardControls) target(dir string) *dirRun {
	if i := slices.IndexFunc(c.runs, func(d *dirRun) bool { return d.dir == dir }); i >= 0 {
		return c.runs[i]
	}
	return nil
}

func (c dashboardControls) snapshot(dir string) ui.ControlState {
	d := c.target(dir)
	if d == nil || d.r == nil {
		return ui.ControlState{Finished: true}
	}
	return ui.ControlState{ControlSnapshot: d.r.Controls(), Finished: d.r.ControlsFinished()}
}

func (c dashboardControls) apply(dir string, cmd runner.ControlCommand) error {
	d := c.target(dir)
	if d == nil {
		return errors.New("unknown control directory")
	}
	d.controlMu.Lock()
	defer d.controlMu.Unlock()
	if d.r == nil {
		return errWebControlsStarting
	}
	if d.r.ControlsFinished() {
		return errWebControlsFinished
	}
	switch cmd.Action {
	case "copy-command", "save-preset":
		live, err := d.r.ExportControls()
		if err != nil {
			return err
		}
		preset, err := effectiveDashboardPreset(d, c.argv, c.bin, live, cmd.Action == "save-preset")
		if err != nil {
			return err
		}
		if d.r.ControlsFinished() {
			return errWebControlsFinished
		}
		if cmd.Action == "save-preset" {
			return preset.save(cmd.Value)
		}
		if c.copyCommand != nil {
			c.copyCommand(preset.command())
			return nil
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

// Compiled on first use, like flagSpelling: no other command needs either.
var presetName = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
})

func (p dashboardPreset) save(name string) error {
	if err := p.validate(); err != nil {
		return err
	}
	path, err := presetPath(strings.TrimSpace(name))
	if err != nil {
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(data) > maxPresetBytes {
		return errors.New("the preset is too large")
	}
	dir := filepath.Dir(path)
	if err := gauntlethome.MkdirAllPrivateDurable(dir); err != nil {
		return err
	}
	if err := checkPresetDir(dir); err != nil {
		return err
	}
	return gauntlethome.WriteFileAtomic(dir, ".preset-", path, data)
}

func (p dashboardPreset) command() string {
	words := make([]string, 0, len(p.Argv)+1)
	words = append(words, "gauntlet")
	for _, arg := range p.Argv {
		words = append(words, runx.ShQuote(arg))
	}
	return "(cd " + runx.ShQuote(p.Cwd) + " && " + strings.Join(words, " ") + ")"
}

func (p dashboardPreset) copyTo(w io.Writer) error {
	command := p.command()
	// OSC 52 sends the command to the terminal clipboard without invoking a shell.
	_, err := fmt.Fprintf(w, "\x1b]52;c;%s\x1b\\", base64.StdEncoding.EncodeToString([]byte(command)))
	return err
}

func effectiveDashboardPreset(d *dirRun, argv []string, bin map[string]string, live runner.ControlExport, saving bool) (dashboardPreset, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return dashboardPreset{}, err
	}
	if strings.Contains(d.dir, "$") || isGlob(d.dir) || strings.TrimSpace(d.dir) != d.dir {
		return dashboardPreset{}, errors.New("the resolved directory cannot be expressed as a literal --dir")
	}
	settings := map[string]string{
		"dir": d.dir, "seed": strconv.FormatUint(live.Seed, 10),
		"jobs": strconv.Itoa(live.Jobs), "max-loops": strconv.Itoa(live.MaxLoops),
		"max-reviews": strconv.Itoa(live.MaxReviews), "retries": strconv.Itoa(live.Retries),
		"token-budget": strconv.Itoa(live.TokenBudget),
	}
	if len(live.Reviews) == 0 {
		return dashboardPreset{}, errors.New("select at least one review before exporting the command")
	}
	settings["reviews"] = strings.Join(live.Reviews, ",")
	if expanded, err := d.set.Expand(settings["reviews"], "--reviews", false); err != nil || !slices.Equal(live.Reviews, expanded) {
		return dashboardPreset{}, errors.New("the selected reviews cannot be expressed as --reviews in the discovered catalog")
	}
	var splits []string
	for _, name := range slices.Sorted(maps.Keys(live.Split)) {
		splits = append(splits, name+"="+strconv.Itoa(live.Split[name]))
	}
	settings["split"] = strings.Join(splits, ",")
	if len(live.Agents) == 0 {
		return dashboardPreset{}, errors.New("enable at least one agent before exporting the command")
	}
	agents := agent.Labels(live.Agents)
	for _, label := range agents {
		if err := validateDashboardAgent(label, bin); err != nil {
			return dashboardPreset{}, err
		}
	}
	settings["agents"] = strings.Join(agents, ",")
	for _, limit := range []struct {
		name     string
		duration time.Duration
	}{{"timeout", live.Timeout}, {"runtime", live.Runtime}} {
		if limit.duration < 0 || limit.duration%time.Second != 0 || limit.name == "timeout" && limit.duration == 0 {
			return dashboardPreset{}, fmt.Errorf("the current %s cannot be expressed as --%s", limit.name, limit.name)
		}
		settings[limit.name] = strconv.FormatInt(int64(limit.duration/time.Second), 10) + "s"
	}
	args := dashboardArgs(argv, settings, saving)
	for _, value := range append([]string{cwd}, args...) {
		if !safePresetText(value) {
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

func dashboardArgs(argv []string, settings map[string]string, saving bool) []string {
	fs := schemaFlagSet()
	_, flags := peelSubcommand(fs, argv)
	flags = expandAttachedValues(fs, flags)
	var args []string
	for i := 0; i < len(flags) && flags[i] != "--"; i++ {
		name, value, attached := strings.Cut(strings.TrimLeft(flags[i], "-"), "=")
		if takesNextArg(fs, name, attached) {
			i++
			value, attached = flags[i], true
		}
		name = cmp.Or(flagLongForms[name], name)
		switch name {
		case "dirs", "target-dirs", "exclude", "suggest", "suggest-agent", "suggest-timeout":
			continue
		case "once":
			if _, ok := settings["max-loops"]; ok {
				continue
			}
		case "yes":
			if saving {
				continue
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
	return args
}

func validateDashboardArgs(args []string) error {
	var opts options
	fs, raw := buildFlagSet(&opts)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return errors.New("the effective settings cannot be expressed as CLI flags")
	}
	opts.paths = raw.paths
	if err := parseSplit(&opts, fs, raw.split); err != nil {
		return fmt.Errorf("the configured split cannot be exported: %w", err)
	}
	if opts.jobs < 1 || opts.jobs > maxJobs {
		return errors.New("the current worker count cannot be expressed as --jobs")
	}
	if opts.jobs == 1 && opts.jobsTarget != "" || opts.jobs > 1 && opts.continueSessions {
		return errors.New("the current jobs count conflicts with startup flags")
	}
	return nil
}
