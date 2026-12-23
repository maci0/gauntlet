// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/prompt"
)

// webConfigDoc is the one document the Configure screen renders from. It
// is pick's input (Discover + pickGroups + treeState + Installed) plus the
// per-review display text pick compresses away: Summary, Desc, origin,
// and set membership, so the Reviews screen can say what each review does.
// A review named by several groups carries its full text only with its
// first occurrence; later occurrences are name-only stubs, because the
// Configure screen folds groups by name and reads the text from the first.
type webConfigDoc struct {
	Dir          string        `json:"dir"`
	PromptDir    string        `json:"promptDir"`
	Warnings     []string      `json:"warnings"`
	Agents       []webAgentDoc `json:"agents"`
	ReviewGroups []webGroupDoc `json:"reviewGroups"`
	Branch       string        `json:"branch"`
	Branches     []string      `json:"branches"`
	Dirty        bool          `json:"dirty"`
	CPUs         int           `json:"cpus"`
	Defaults     webDefaults   `json:"defaults"`
	Suggest      webSuggestDoc `json:"suggest"`
}

type webAgentDoc struct {
	Tool         string   `json:"tool"`
	Label        string   `json:"label"`
	Custom       bool     `json:"custom"`
	ArgvTemplate []string `json:"argvTemplate,omitempty"`
}

type webReviewDoc struct {
	Name     string   `json:"name"`
	Summary  string   `json:"summary"`
	Desc     string   `json:"desc"`
	Origin   string   `json:"origin"`
	Sets     []string `json:"sets"`
	Keywords []string `json:"keywords"`
	Phrases  []string `json:"phrases"`
	Layman   string   `json:"layman"`
}

type webGroupDoc struct {
	Name    string         `json:"name"`
	Reviews []webReviewDoc `json:"reviews"`
}

type webDefaults struct {
	Timeout        string `json:"timeout"`
	SuggestTimeout string `json:"suggestTimeout"`
	Retries        int    `json:"retries"`
	KeepRuns       int    `json:"keepRuns"`
	MaxFixes       int    `json:"maxFixes"`
	MaxFixLines    int    `json:"maxFixLines"`
}

type webSuggestDoc struct {
	FileSignalName string   `json:"fileSignalName"`
	Agents         []string `json:"agents"`
}

// buildWebConfig discovers reviews for dir and assembles both the doc the
// browser renders and the webBuildCtx the argv builder consumes. The two
// are built from the same pickGroups output so they cannot disagree about
// grouping or order.
func (s *webServer) buildWebConfig(ctx context.Context, dir, promptDir string) (webConfigDoc, webBuildCtx, prompt.Set, error) {
	if dir == "" {
		dir = s.defaultDir
	}
	// Expand ~ and $VAR exactly as the parser expands --dir/--prompt-dir
	// at launch, so Configure previews the tree a launch would run.
	expanded, err := gauntlethome.ExpandPath(dir)
	if err != nil {
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, fmt.Errorf("dir %q: %v", dir, err)
	}
	dir = expanded
	if promptDir != "" {
		expanded, err := gauntlethome.ExpandPath(promptDir)
		if err != nil {
			return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, fmt.Errorf("prompt-dir %q: %v", promptDir, err)
		}
		promptDir = expanded
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, fmt.Errorf("dir %q: %v", dir, err)
	}
	dir = abs
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, fmt.Errorf("dir %s does not exist", dir)
	case err != nil:
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, fmt.Errorf("dir %s: %w", dir, err)
	case !info.IsDir():
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, fmt.Errorf("dir %s is not a directory", dir)
	}
	// treeStateRepo carries the repository verdict its CurrentBranch
	// probe already reached, so no second git call answers it here.
	branch, targets, dirty, isRepo, err := treeStateRepo(ctx, dir)
	if err != nil {
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, err
	}
	// Outside a git repository, Discover falls back to walking the whole
	// filesystem tree: minutes on a directory like $HOME, which is
	// exactly where a bare `gauntlet web` may have been started. Preview
	// the bundled set there instead of walking; a launch from such a
	// directory still runs the full Discover. Repo dirs take the
	// git-listing path, with the timeout as a bound on the no-git walk
	// fallback.
	var set prompt.Set
	var warnings []string
	if !isRepo && promptDir == "" {
		set, warnings, err = prompt.DiscoverBundled(promptDir)
		if err == nil {
			warnings = append(warnings, "not a git repository: showing bundled reviews; project prompts are listed from git in repositories")
		}
	} else {
		scanCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		set, warnings, err = prompt.Discover(scanCtx, promptDir, dir)
		if err != nil && scanCtx.Err() != nil {
			set, warnings, err = prompt.DiscoverBundled(promptDir)
			if err == nil {
				warnings = append(warnings, "project prompt scan timed out; showing bundled reviews only for this directory")
			}
		}
	}
	if err != nil {
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, err
	}
	if set.Len() == 0 {
		return webConfigDoc{}, webBuildCtx{}, prompt.Set{}, fmt.Errorf("no reviews found for %s", dir)
	}
	warnings = nonNil(warnings)
	targets = nonNil(targets)

	// Set membership per review, static sets only (dynamic all/project
	// would decorate every row identically).
	memberOf := map[string][]string{}
	for _, setName := range prompt.SetNames() {
		for _, member := range prompt.Sets[setName] {
			memberOf[member] = append(memberOf[member], setName)
		}
	}
	reviewDoc := func(name string) webReviewDoc {
		rev, _ := set.Get(name)
		// One Metadata call derives both fields from one body read: a
		// project or prompt-dir review otherwise pays a read per
		// accessor, per review, per config request.
		desc, summary, _ := rev.Metadata()
		// List fields are [] in every state, never null: a review with
		// no semantic vocabulary (project/prompt-dir origin) reads the
		// same shape as a bundled one, as snapshot's argv does.
		return webReviewDoc{
			Name:     name,
			Summary:  summary,
			Desc:     desc,
			Origin:   webOriginString(rev.Origin),
			Sets:     nonNil(memberOf[name]),
			Keywords: nonNil(rev.Keywords()),
			Phrases:  nonNil(rev.Phrases()),
			Layman:   rev.Layman(),
		}
	}

	groups := pickGroups(set)
	docGroups := make([]webGroupDoc, 0, len(groups))
	bctx := webBuildCtx{Reserved: append(prompt.SetNames(), prompt.Suggest), Dirty: dirty, CPUs: availableCPUs()}
	seen := map[string]bool{}
	for _, g := range groups {
		dg := webGroupDoc{Name: g.Name}
		bg := webReviewGroup{Name: g.Name}
		for _, r := range g.Reviews {
			if seen[r.Name] {
				// Name-only stub: the list fields are [] in every state,
				// never null, as reviewDoc guarantees for a first
				// occurrence (see the note there).
				dg.Reviews = append(dg.Reviews, webReviewDoc{Name: r.Name, Sets: []string{}, Keywords: []string{}, Phrases: []string{}})
			} else {
				dg.Reviews = append(dg.Reviews, reviewDoc(r.Name))
				seen[r.Name] = true
				bctx.Known = append(bctx.Known, r.Name)
			}
			bg.Reviews = append(bg.Reviews, r.Name)
		}
		docGroups = append(docGroups, dg)
		bctx.Groups = append(bctx.Groups, bg)
	}

	// A nil set, and not the one of a run in progress: the agents that run
	// defines with --agent-cmd end with it.
	var defs agent.Overrides
	installed := defs.Installed()
	bctx.Installed = installed
	agentDocs := make([]webAgentDoc, 0, len(installed))
	for _, spec := range installed {
		doc := webAgentDoc{Tool: spec.Tool, Label: spec.Label()}
		if def, ok := defs.CustomDef(spec.Tool); ok {
			doc.Custom = true
			doc.ArgvTemplate = def.Argv
		}
		agentDocs = append(agentDocs, doc)
	}

	doc := webConfigDoc{
		Dir:          dir,
		PromptDir:    promptDir,
		Warnings:     warnings,
		Agents:       agentDocs,
		ReviewGroups: docGroups,
		Branch:       branch,
		Branches:     targets,
		Dirty:        dirty,
		CPUs:         availableCPUs(),
		Defaults: webDefaults{
			Timeout:        webDurString(defaultTimeout),
			SuggestTimeout: webDurString(defaultTimeout),
			Retries:        defaultRetries,
			KeepRuns:       defaultKeepRuns,
			MaxFixes:       prompt.DefaultMaxFixes,
			MaxFixLines:    prompt.DefaultMaxFixLines,
		},
		Suggest: webSuggestDoc{
			FileSignalName: evidence.AgentName,
			Agents:         agent.Labels(installed),
		},
	}
	return doc, bctx, set, nil
}

func webOriginString(origin prompt.Origin) string {
	switch origin {
	case prompt.Project:
		return "project"
	case prompt.Dir:
		return "dir"
	default:
		return "bundled"
	}
}

// webDurString formats a duration in one unit, the spelling the form's
// hints use: whole minutes as "30m", anything else as total seconds. A negative
// duration clamps to "0s", as durationSpelling and humanize.Duration
// clamp theirs: parseDuration refuses negatives, so "-90s" would
// publish a default no consumer can pass back. The figures are int64,
// not int, so a duration past int range on a 32-bit build does not
// truncate: seconds of a MaxInt64 duration fit int64 on every word
// size. Durations are whole seconds by construction where this is
// read (the flag defaults), so the seconds division is exact there;
// a sub-second remainder truncates toward zero, as every other
// whole-second spelling in the CLI does.
func webDurString(d time.Duration) string {
	if d < 0 {
		return "0s"
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int64(d/time.Minute))
	}
	return fmt.Sprintf("%ds", int64(d/time.Second))
}
