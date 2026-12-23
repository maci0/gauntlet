// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/ui"
)

// watchSignals maps process signals onto the two kinds of stop.
//
// Ctrl-C (SIGINT) is staged. The first is the graceful quit: the review in
// flight finishes and lands its work, commit, push, PR and merge included,
// exactly as SIGQUIT, `s` on the dashboard, and a tripped usage limit stop a
// run. The second terminates the running reviews, and the third force-kills
// the process. An agent mid-review never sees the terminal's SIGINT at all
// (every agent runs in its own process group, whichever CLI it is), so what
// Ctrl-C means is decided entirely here, and a review that is seconds from
// committing is worth one more Ctrl-C to kill. SIGTERM is not staged: it
// comes from a supervisor or a kill, both of which mean "stop now", and a
// service manager that escalates to SIGKILL on its own schedule must not be
// met with a run that decided to finish an agent launch first.
//
// SIGHUP is a closed terminal. The agents are in sessions of their own and do
// not get it, so they are killed here, and the process ends at once: what is
// left is the state `gauntlet resume` continues. A process started with SIGHUP
// ignored, as nohup does, keeps ignoring it.
//
// The dashboard installs no handler of its own, so the same rules hold with
// one on screen.
func watchSignals(ctx context.Context, stop context.CancelFunc, out io.Writer, graceful *gracefulStop) {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGQUIT)
	go func() {
		defer signal.Stop(quit)
		for {
			select {
			case _, ok := <-quit:
				if !ok {
					return
				}
				graceful.request(out)
			case <-ctx.Done():
				return
			}
		}
	}()

	ch := make(chan os.Signal, 3)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(ch, syscall.SIGHUP)
	}
	go func() {
		defer signal.Stop(ch)
		watchInterrupts(ctx, ch, stop, out, graceful, func() {
			runner.KillAgents()
			graceful.closeScreen()
		}, exitNow)
	}()
}

// exitOnInterrupt ends the process on the first SIGINT or SIGTERM. It is for
// the commands that only read and print, which take no context. stop ends the
// watch and waits for it, so once it returned no signal can end the process
// with an exit envelope beside the one run writes.
func exitOnInterrupt() (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		select {
		case <-ch:
			exitNow(exitInterrupted)
		case <-done:
		}
	}()
	return func() {
		signal.Stop(ch)
		close(done)
		<-ended
	}
}

// exitNow ends the process from outside run, whose deferred functions os.Exit
// skips: the exit envelope is written here instead. It names what ended the
// process, not a failure noted earlier.
func exitNow(code int) {
	replaceExit(kindForCode(code))
	writeExitEnvelope(code)
	os.Exit(code)
}

// watchInterrupts is watchSignals' Interrupt/SIGTERM/SIGHUP stage machine, split out
// so a test can drive it through an ordinary channel: signal.Notify fans every
// delivery out to all registered channels, so a test that signals the process
// would leave handlers behind for the next one. watchSignals unregisters on
// ctx.Done via its goroutines' deferred signal.Stop; a force-kill exits the
// process first, so that unregister never runs on that path (and need not).
//
// kill runs before exit because os.Exit runs no deferred function: the group
// kill every agent launch defers on its own return is the one release the
// force-kill would otherwise skip, and an agent left with no parent still holds
// the worktree it was reviewing.
func watchInterrupts(ctx context.Context, ch <-chan os.Signal, stop context.CancelFunc,
	out io.Writer, graceful *gracefulStop, kill func(), exit func(int)) {
	for {
		var sig os.Signal
		var ok bool
		select {
		case sig, ok = <-ch:
			if !ok {
				return
			}
		case <-ctx.Done():
			return
		}
		if sig == syscall.SIGHUP {
			kill()
			exit(exitInterrupted)
			return
		}
		// The first Ctrl-C asks for the graceful quit, unless one was
		// already asked for by any path: the operator has then seen the
		// "finishing" message, and this press means "stop now".
		if sig == os.Interrupt && !graceful.asking() {
			graceful.request(out)
			continue
		}
		fmt.Fprintf(out, "\nSignal received (%s), terminating running reviews. Again to force-kill.\n", sig)
		stop()
		if _, ok := <-ch; !ok {
			return
		}
		fmt.Fprintln(out, "\nForce-killing.")
		kill()
		exit(exitInterrupted)
		return
	}
}

// gracefulStop carries the "finish and quit" request from whoever asks for it
// (a signal, a key in the dashboard) to the runners, which may not exist yet
// when the signal handler is installed.
type gracefulStop struct {
	mu    sync.Mutex
	runs  []*dirRun
	asked bool
	out   io.Writer
	dash  *ui.Dashboard   // nil without one
	gone  <-chan struct{} // closed when the dashboard has left the screen
}

// show gives the request a dashboard to appear on, and closeScreen one to
// close. gone is closed once it has given the terminal back.
func (g *gracefulStop) show(dash *ui.Dashboard, gone <-chan struct{}) {
	g.mu.Lock()
	g.dash, g.gone = dash, gone
	asked := g.asked
	g.mu.Unlock()
	if asked {
		go dash.Finishing()
	}
}

// screenWait bounds closeScreen: the terminal may be gone, or not reading.
const screenWait = time.Second

// closeScreen gives the terminal back before the process ends from outside
// run. Without it the shell is left on the alternate screen in raw mode.
func (g *gracefulStop) closeScreen() {
	g.mu.Lock()
	dash, gone := g.dash, g.gone
	g.mu.Unlock()
	if dash == nil {
		return
	}
	go dash.Quit()
	select {
	case <-gone:
	case <-time.After(screenWait):
	}
}

// arm gives the request somewhere to land. A request that arrived before the
// runners existed is applied now.
func (g *gracefulStop) arm(runs []*dirRun, out io.Writer) {
	g.mu.Lock()
	g.runs, g.out = runs, out
	asked := g.asked
	g.mu.Unlock()
	if asked {
		g.request(out)
	}
}

// request asks every runner to finish what it started and stop. Repeating it
// is harmless, and says so once rather than twice.
func (g *gracefulStop) request(out io.Writer) {
	g.mu.Lock()
	first, runs := !g.asked, g.runs
	g.asked = true
	if g.out != nil {
		out = g.out
	}
	dash := g.dash
	g.mu.Unlock()
	if first && dash != nil {
		go dash.Finishing() // the s key asks from the loop that reads this
	}
	for _, d := range runs {
		if d.r != nil {
			d.r.RequestFinish()
		}
	}
	if first && out != nil {
		fmt.Fprintln(out, "\nFinishing: no new reviews will start. "+
			"The ones running will end, commit, publish or merge as configured. Ctrl-C to stop now.")
	}
}

// asking reports whether a graceful quit was requested, by a signal, the
// dashboard finish key, or another caller of request. It reads the request
// flag itself, so arming the runners without asking reports false until a
// request arrives; TestArmedRequestLandsOnTheRunStream pins that.
func (g *gracefulStop) asking() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.asked
}

// stagesInterrupts reports whether command runs reviews in this process, and
// so answers the first Ctrl-C with a graceful finish rather than stopping.
// `pick` only composes a run and then calls run again, and `resume` only
// re-execs into a review run, so neither stages its own interrupts: the
// successor process installs the staged handler for the reviews it runs.
func stagesInterrupts(command string) bool {
	switch command {
	case "", "review":
		return true
	}
	return false
}
