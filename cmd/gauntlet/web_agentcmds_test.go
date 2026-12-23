// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/runner"
)

// agentCmdPage is a page whose agents each write their name when launched.
type agentCmdPage struct {
	t                *testing.T
	base, token, dir string
	srv              *webServer
	bin, ran         string
}

func newAgentCmdPage(t *testing.T) *agentCmdPage {
	t.Helper()
	freshWebRun(t)
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	p := &agentCmdPage{t: t, bin: t.TempDir(), ran: filepath.Join(t.TempDir(), "ran")}
	p.dir, _ = gitRepo(t, "package main\n")
	p.base, p.token, p.srv = startWebTestServer(t, p.dir)
	t.Cleanup(func() {
		path := filepath.Join(home, "agents.json")
		os.Remove(path)
		if err := agent.LoadCustomFile(path); err != nil {
			t.Error(err)
		}
	})
	return p
}

// script writes the executable name and returns its --agent-cmd value for tool.
func (p *agentCmdPage) script(tool, name string) string {
	path := filepath.Join(p.bin, name)
	writeScript(p.t, path, "#!/bin/sh\necho "+name+" >> '"+p.ran+"'\necho 'RELEVANT: sec-review: weight=1: a parser'\necho 'RESULT: changed=0'")
	return tool + "=" + path + " {prompt}"
}

// define makes agents.json define one agent, tool, that runs name.
func (p *agentCmdPage) define(tool, name string) {
	p.t.Helper()
	argv := strings.Fields(strings.TrimPrefix(p.script(tool, name), tool+"="))
	body, _ := json.Marshal(map[string]any{tool: map[string]any{"argv": argv}})
	if err := os.WriteFile(filepath.Join(os.Getenv("GAUNTLET_HOME"), "agents.json"), body, 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *agentCmdPage) post(route string, body any) (int, webTestEnvelope) {
	p.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		p.t.Fatal(err)
	}
	status, env, _ := webDo(p.t, http.MethodPost, p.base+"/api/v1/runs"+route, p.token, raw)
	return status, env
}

// form is one review by tool, with cmds as the posted agentCmds.
func (p *agentCmdPage) form(tool string, cmds ...string) webState {
	return webState{Dir: p.dir, Once: true, Jobs: 1, Selected: []string{"sec-review"},
		SelectedAgents: []webAgentSel{{Tool: tool}}, AgentCmds: cmds}
}

// launched returns what ran since the last call, once the run is over.
func (p *agentCmdPage) launched(status int, env webTestEnvelope) string {
	p.t.Helper()
	if status != http.StatusAccepted {
		p.t.Fatalf("launch = %d %s, want 202", status, env.Msg)
	}
	waitFor(p.t, "the run's end", func() bool {
		p.srv.mu.Lock()
		defer p.srv.mu.Unlock()
		return !p.srv.running
	})
	return p.spent()
}

func (p *agentCmdPage) spent() string {
	data, _ := os.ReadFile(p.ran)
	os.Remove(p.ran)
	return strings.Join(strings.Fields(string(data)), " ")
}

// The server outlives its runs, so an agent one launch defines must not be the
// agent of that name in the next.
func TestWebAgentCmdsEndWithTheirLaunch(t *testing.T) {
	p := newAgentCmdPage(t)
	p.define("mine", "filed")
	first, second := p.script("mine", "first"), p.script("mine", "second")
	launch := func(st webState) string {
		t.Helper()
		return p.launched(p.post("", map[string]any{"state": st}))
	}
	for _, step := range []struct {
		name, want string
		cmds       []string
	}{
		{"an override", "first", []string{first}},
		{"another override", "second", []string{second}},
		{"no override", "filed", nil},
	} {
		if got := launch(p.form("mine", step.cmds...)); got != step.want {
			t.Errorf("%s ran %q, want %q", step.name, got, step.want)
		}
	}

	p.define("mine", "edited")
	if got := launch(p.form("mine")); got != "edited" {
		t.Errorf("after an edit of agents.json the run used %q", got)
	}

	// A launch that never starts its reviews takes its definitions with it.
	lock, err := runner.Acquire(runner.LockPath(p.dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := launch(p.form("mine", first)); got != "" || *webRun.lastCode != exitLocked {
		t.Errorf("beside another run %q ran, exit %d; want nothing and %d", got, *webRun.lastCode, exitLocked)
	}
	lock.Release()
	if got := launch(p.form("mine")); got != "edited" {
		t.Errorf("after a launch that failed the run used %q, want agents.json's", got)
	}
}

// Run again repeats the argv, and so the agents it defines.
func TestWebRelaunchRepeatsItsAgentCmds(t *testing.T) {
	p := newAgentCmdPage(t)
	p.define("mine", "filed")
	for _, st := range []webState{
		p.form("mine", p.script("mine", "first")),
		p.form("extra", p.script("extra", "posted")),
	} {
		status, env := p.post("", map[string]any{"state": st})
		want := p.launched(status, env)
		var accepted struct{ Argv []string }
		if err := json.Unmarshal(env.Data, &accepted); err != nil {
			t.Fatal(err)
		}
		if got := p.launched(p.post("/current/again", accepted)); got != want || want == "" {
			t.Errorf("%q ran %q first and %q again", accepted.Argv, want, got)
		}
	}
}

// An agent only agentCmds defines read "unknown agent" in the preview, the dry
// run, and the launch.
func TestWebAgentOnlyAgentCmdsDefines(t *testing.T) {
	p := newAgentCmdPage(t)
	p.define("mine", "filed")
	extra := p.script("extra", "posted")
	st := p.form("extra", extra)
	st.SuggestOn, st.SuggestAgent = true, "extra"
	st.BinOverrides = []string{"extra=" + filepath.Join(p.bin, "posted")}

	preview := func(st webState) (argv []string, blocked string) {
		t.Helper()
		status, env := p.post("/argv", map[string]any{"state": st})
		var data struct {
			Argv    []string
			Blocked string
		}
		if err := json.Unmarshal(env.Data, &data); err != nil || status != http.StatusOK {
			t.Fatalf("argv = %d %s, %v", status, env.Msg, err)
		}
		return data.Argv, data.Blocked
	}
	argv, blocked := preview(st)
	if i := slices.Index(argv, "-a"); blocked != "" || i < 0 || argv[i+1] != "extra" {
		t.Errorf("preview %q, blocked %q; want -a extra and no reason", argv, blocked)
	}
	if status, env := p.post("/dry-run", map[string]any{"state": st}); status != http.StatusOK || p.spent() != "posted" {
		t.Errorf("dry run = %d %s, want 200 and one launch of the suggester", status, env.Msg)
	}

	st.AgentCmds = nil
	if _, blocked := preview(st); !strings.Contains(blocked, "unknown") {
		t.Errorf("the agent outlived the dry run that defined it: blocked %q", blocked)
	}
	if status, env := p.post("/dry-run", map[string]any{"state": st}); status != http.StatusBadRequest {
		t.Errorf("a dry run without the definition = %d %s, want 400", status, env.Msg)
	}
}

// The page listed, and a launch accepted, the agents agents.json held when the
// server started.
func TestWebReadsTheAgentFileAgain(t *testing.T) {
	p := newAgentCmdPage(t)
	listed := func() []string {
		t.Helper()
		status, env, _ := webDo(t, http.MethodGet, p.base+"/api/v1/config", p.token, nil)
		var doc struct{ Agents []struct{ Tool string } }
		if err := json.Unmarshal(env.Data, &doc); err != nil || status != http.StatusOK {
			t.Fatalf("config = %d %s, %v", status, env.Msg, err)
		}
		var tools []string
		for _, a := range doc.Agents {
			tools = append(tools, a.Tool)
		}
		return tools
	}
	p.define("mine", "filed")
	if got := listed(); !slices.Contains(got, "mine") {
		t.Errorf("the page lists %q, want the agent just defined", got)
	}

	// Not beside a run: its reviews still resolve the name.
	p.srv.mu.Lock()
	p.srv.running = true
	p.srv.mu.Unlock()
	p.define("other", "filed")
	if got := listed(); !slices.Contains(got, "mine") || slices.Contains(got, "other") {
		t.Errorf("beside a run the page lists %q, want its agents unchanged", got)
	}
	p.srv.mu.Lock()
	p.srv.running = false
	p.srv.mu.Unlock()

	st := p.form("mine")
	st.SuggestOn, st.SuggestAgent = true, "mine"
	if status, env := p.post("", map[string]any{"state": st}); status != http.StatusBadRequest || !strings.Contains(env.Msg, "mine") {
		t.Errorf("a launch of an agent the file dropped = %d %s, want 400", status, env.Msg)
	}
}
