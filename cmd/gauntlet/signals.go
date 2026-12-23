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
// Ctrl-C (SIGINT) is staged. The first is the graceful quit, as SIGQUIT, `s`
// on the dashboard, and a tripped usage limit are: the review in flight
// finishes and lands its work. The second terminates the running reviews,
// and the third force-kills the process. Agents run in process groups of
// their own and never see the terminal's SIGINT, so its meaning is decided
// here. SIGTERM is not staged: a supervisor or a kill means "stop now", and
// may escalate to SIGKILL.
//
// SIGHUP is a closed terminal. The agents do not get it either, so they are
// killed here and the process ends at once, for `gauntlet resume` to
// continue. A process started with SIGHUP ignored, as by nohup, keeps
// ignoring it.
//
// The dashboard installs no handler, so the same rules hold with one on
// screen.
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

// exitOnInterrupt ends the process on the first SIGINT or SIGTERM, for the
// commands that only read and print. stop waits for the watch to end, so
// afterwards no signal can add an exit envelope to the one run writes.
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

// watchInterrupts is watchSignals' stage machine for SIGINT, SIGTERM, and
// SIGHUP, split out so that a test can drive it through a channel.
//
// kill runs before exit because os.Exit runs no deferred function, and an
// agent left without a parent would still hold its worktree.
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

// asking reports whether a graceful quit was requested. Arming the runners
// does not count as asking.
func (g *gracefulStop) asking() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.asked
}

// stagesInterrupts reports whether command runs reviews in this process, and
// so answers the first Ctrl-C with a graceful finish. `pick` calls runArgs again
// and `resume` re-execs, so the run they start stages its own.
func stagesInterrupts(command string) bool {
	switch command {
	case "", "review":
		return true
	}
	return false
}
