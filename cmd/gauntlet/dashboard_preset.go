// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/runx"
	"github.com/maci0/gauntlet/internal/safefile"
)

const maxPresetBytes = 256 << 10

func presetPath(name string) (string, error) {
	if !presetName().MatchString(name) {
		return "", errors.New("preset name must be 1 to 64 letters, digits, underscores or hyphens, starting with a letter or digit")
	}
	root, ok := gauntlethome.Dir()
	if !ok {
		return "", errors.New("preset needs a usable state directory")
	}
	return filepath.Join(root, "presets", name+".json"), nil
}

func privatePresetInfo(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0o077 == 0
}

func checkPresetDir(dir string) error {
	if err := gauntlethome.CheckChain(dir); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !privatePresetInfo(info) {
		return errors.New("the preset directory must be private and owned by the current user")
	}
	return nil
}

// presetsOnDisk counts the preset files under dir, the number a restore
// compares across two trees. It reads the archived tree the caller names
// rather than this process's own state root, for the same reason
// agent.DefinitionsOnDisk takes a path: the count is about the copy, not
// what this process resolved at startup. A missing directory is zero, not
// an error, mirroring a missing agents.json; a directory that cannot be
// read is an error, because it is not a tree that held no presets. Only
// regular files with the preset suffix count: a stale atomic-write temp
// or a stray entry in the directory is not a definition a restore can
// lose, and counting it would make a clean restore read as short. Whether
// each file parses is loadDashboardPreset's question, not this count's,
// exactly as DefinitionsOnDisk counts entries without expanding them.
func presetsOnDisk(dir string) (int, error) {
	names, err := presetNames(dir)
	return len(names), err
}

func presetNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".json"); ok && entry.Type().IsRegular() {
			names = append(names, name)
		}
	}
	return names, nil
}

// noPreset is the error for a name no preset has. Nothing else lists the names
// --preset takes, so it does. A file whose name --preset would refuse is left
// out, which also keeps a planted one off the terminal.
func noPreset(dir, name string) error {
	names, _ := presetNames(dir)
	names = slices.DeleteFunc(names, func(n string) bool { return !presetName().MatchString(n) })
	saved := "none saved; the dashboard's Settings tab saves one"
	if len(names) > 0 {
		saved = "saved: " + strings.Join(names, ", ")
	}
	return fmt.Errorf("no saved preset named %q%s (%s): %w", name, closestHint(name, names), saved, os.ErrNotExist)
}

func loadDashboardPreset(name string) (dashboardPreset, error) {
	var preset dashboardPreset
	path, err := presetPath(name)
	if err != nil {
		return preset, err
	}
	if err := checkPresetDir(filepath.Dir(path)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return preset, noPreset(filepath.Dir(path), name)
		}
		return preset, err
	}
	f, info, err := safefile.OpenRead(path)
	if errors.Is(err, os.ErrNotExist) {
		return preset, noPreset(filepath.Dir(path), name)
	}
	if err != nil {
		return preset, err
	}
	defer f.Close()
	if !privatePresetInfo(info) {
		return preset, errors.New("the preset file must be private and owned by the current user")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPresetBytes+1))
	if err != nil {
		return preset, err
	}
	if len(data) > maxPresetBytes || !utf8.Valid(data) {
		return preset, errors.New("the preset is too large or is invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&preset); err != nil || dec.Decode(new(any)) != io.EOF {
		return dashboardPreset{}, errors.New("invalid preset JSON")
	}
	return preset, preset.validate()
}

func (p dashboardPreset) validate() error {
	if !filepath.IsAbs(p.Cwd) || !safePresetText(p.Cwd) {
		return errors.New("invalid preset working directory")
	}
	required := map[string]bool{"dir": false, "agents": false, "reviews": false}
	for _, arg := range p.Argv {
		key, value, assigned := strings.Cut(arg, "=")
		if !safePresetText(arg) {
			return errors.New("the preset contains credentials or invalid characters")
		}
		switch key {
		case "--dir":
			if !assigned || !filepath.IsAbs(value) || strings.TrimSpace(value) != value ||
				strings.Contains(value, "$") || isGlob(value) {
				return errors.New("the preset needs a literal absolute --dir")
			}
			required["dir"] = true
		case "--reviews":
			for name := range strings.SplitSeq(value, ",") {
				if !strings.HasSuffix(name, "-review") {
					return errors.New("the preset must name individual reviews")
				}
			}
			required["reviews"] = true
		case "--agents":
			for label := range strings.SplitSeq(value, ",") {
				tool, _, _ := strings.Cut(label, ":")
				tool, _, _ = strings.Cut(tool, "@")
				if !slices.Contains(agent.Valid, tool) {
					return errors.New("the preset must name built-in agents")
				}
			}
			if _, err := agent.ParseSpecs(value); err != nil {
				return errors.New("invalid preset agent selection")
			}
			required["agents"] = true
		case "--paths", "--split", "--jobs", "--max-loops", "--max-reviews", "--max-fixes", "--max-fix-lines", "--timeout",
			"--runtime", "--retries", "--token-budget", "--seed":
			if !assigned {
				return errors.New("preset values must use --flag=value syntax")
			}
		case "--once", "--commit", "--tui", "--quiet", "--raw", "--no-color", "--stream", "--hot-reload":
			// Parsed as booleans by the normal flag parser.
		default:
			return errors.New("the preset contains an unsupported flag")
		}
	}
	if !required["dir"] || !required["agents"] || !required["reviews"] {
		return errors.New("the preset must specify a directory, agents and reviews")
	}
	return validateDashboardArgs(p.Argv)
}

func safePresetText(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl) &&
		runx.RedactSecrets(value) == value && runx.RedactUserinfo(value) == value
}

// presetRunArgs accepts only explicit startup switches alongside the preset.
func presetRunArgs(opts *options, fs *flag.FlagSet) ([]string, error) {
	if fs.NArg() != 0 {
		return nil, errors.New("--preset does not accept positional arguments")
	}
	name := strings.TrimSpace(opts.preset)
	if name == "" {
		return nil, errors.New("--preset is empty")
	}
	var overrides []string
	var conflict string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "preset", "yes", "y", "output", "o":
		case "dry-run", "tui", "no-color", "json":
			overrides = append(overrides, spellFlag(f.Name)+"="+f.Value.String())
		default:
			conflict = spellFlag(f.Name)
		}
	})
	if conflict != "" {
		return nil, fmt.Errorf("--preset cannot be combined with %s", conflict)
	}
	if isFlagSet(fs, "yes", "y") && opts.yes {
		overrides = append(overrides, "--yes")
	}
	if isFlagSet(fs, "output", "o") {
		overrides = append(overrides, "--output="+opts.output)
	}
	if opts.dryRun && !isFlagSet(fs, "tui") {
		overrides = append(overrides, "--tui=false")
	}
	preset, err := loadDashboardPreset(name)
	if err != nil {
		return nil, fmt.Errorf("--preset: %w", err)
	}
	return append(preset.Argv, overrides...), nil
}
