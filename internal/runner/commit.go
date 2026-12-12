// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// The commit step: one agent launch that turns whatever the reviews changed
// into a commit, both inside the loop and on its own.

package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
)

// commitTimeout caps the commit and push step; a review's own --timeout may be
// much longer, but writing a commit message is not a long job.
const commitTimeout = 5 * time.Minute

// CommitOpts describes a commit step run on its own, outside a loop: the
// offer gauntlet makes when --jobs needs a clean tree and the only thing in
// the way is uncommitted work.
type CommitOpts struct {
	NoSandbox    bool
	SandboxWrite []string
	Dir          string
	Agent        agent.Spec
	Bin          map[string]string
	Push         bool
	Yolo         bool
	Timeout      time.Duration
	// TokenBudget is the run's --token-budget, and RunTokens its run-wide
	// tally. Zero is unlimited, as before; when set, the standalone commit
	// is capped live like every other launch and its spend joins the tally.
	TokenBudget int
	RunTokens   *Tokens
	// Stream asks for machine-readable output, so the live cap reads the
	// provider's own usage envelope. Production passes the run's setting.
	Stream bool
	// Out receives the agent's normalized output, so a caller with a terminal
	// can show the work rather than a silent pause. Nil discards it.
	Out func(string)
	// Now is the clock the argv's own memos age against. Nil means time.Now.
	Now func() time.Time
	// After is the timer the commit launch timeout fires on. Nil means a
	// real timer. Production passes the run bus's timer (Bus.AfterFn), the
	// same handle Now's clock drives, so the timeout is a function of
	// simulated elapsed time in a replay, not host speed.
	After TimerFn
}

// CommitNow hands the working tree to one agent to commit, returning an
// error if the commit failed or left tracked files dirty. It is the same prompt
// and the same containment as the commit step inside a loop; what differs is that nothing
// else is running, so the caller waits for it. The agent only commits: the
// runner strips AI trailers and pushes, so injected attribution never
// reaches the remote.
func CommitNow(ctx context.Context, o CommitOpts) error {
	timeout := o.Timeout
	if timeout <= 0 || timeout > commitTimeout {
		timeout = commitTimeout
	}
	commitPrompt := prompt.CommitPrompt()
	argv, err := agent.BuildCmd(o.Agent, commitPrompt,
		agent.BuildOpts{Context: ctx, Binary: o.Bin[o.Agent.Tool], Timeout: timeout, Dir: o.Dir, Now: o.Now, Stream: o.Stream})
	if err != nil {
		return fmt.Errorf("cannot build the commit command for %s: %w", o.Agent.Label(), err)
	}
	repo := gitx.Open(o.Dir)
	// The amend StripAITrailers may land carries the run clock in its
	// dates, so a replay mints the same SHA the first pass did; o.Now is
	// nil in production's standalone caller only when no run clock exists,
	// which pins nothing, exactly as gitx documents for a clockless repo.
	repo.Now = o.Now
	// The base tip is what tells the trailer strip whether this step made a
	// commit, so an unreadable HEAD has to stop the step rather than leave it
	// to amend a commit this run did not write.
	before, err := repo.Tip(ctx, "HEAD")
	if err != nil {
		return fmt.Errorf("cannot read HEAD before the commit step: %w", err)
	}
	// The agent's last line is the only statement of why a commit step
	// stopped where it did, and a caller that redirects o.Out (or the TUI,
	// which routes through the bus) never sees the streamed text. Keep a
	// tail of it so the returned error and the exit status carry the cause.
	// agent.TailBytes bounds what the commit step keeps to quote in a failure:
	// a commit step is short, so memory stays flat however much it prints.
	tail := agent.NewTail(agent.TailBytes)
	sink := func(l normalize.Line) {
		tail.WriteLine(l.Text)
		if o.Out != nil {
			o.Out(l.Text)
		}
	}
	helperStats, helperCap := helperTally(o.TokenBudget, o.RunTokens, o.Now)
	pr, overBudget := cappedLaunch(ctx, withACP(ctx, procOpts{
		Tool: o.Agent.Tool, NoSandbox: o.NoSandbox, SandboxWrite: o.SandboxWrite,
		Argv: argv, Dir: o.Dir, Timeout: timeout,
		MaxLinesPerSec: outputRateLimit, Sink: sink, Now: o.Now, After: o.After,
		Stream: o.Stream,
	}, o.Agent, commitPrompt, false, ""), helperCap, helperStats)
	if overBudget {
		pr.OverBudget = true
	}
	tailText := string(tail.Bytes())
	switch {
	case pr.OverBudget:
		spent := helperStats.Tokens() - helperStats.helperStart
		return errors.New(withNote(
			fmt.Sprintf("commit step stopped after spending %d tokens, its token budget", spent), tailText))
	case pr.Err != nil:
		return fmt.Errorf("commit step could not launch %s: %w", o.Agent.Label(), pr.Err)
	case pr.TimedOut:
		return errors.New(withNote(
			fmt.Sprintf("commit step timed out after %s", humanize.Duration(timeout)), tailText))
	case pr.Canceled:
		return context.Canceled
	case pr.StreamErr != nil:
		// Below the timeout and cancel arms: those close the pipes on
		// purpose, which the reader sees as the same broken pipe.
		return errors.New(withNote(
			fmt.Sprintf("commit step output ended early: %v", pr.StreamErr), tailText))
	case pr.ExitCode != 0:
		return errors.New(withNote(
			fmt.Sprintf("commit step failed: %s exited %d", o.Agent.Label(), pr.ExitCode), tailText))
	}
	if err := unfinishedCommit(ctx, repo, nil); err != nil {
		return err
	}
	if _, err := repo.StripAITrailers(ctx, before); err != nil {
		return fmt.Errorf("cannot strip AI trailers after the commit step: %w", err)
	}
	if o.Push {
		if err := pushAfterCommit(ctx, repo, o.Yolo, nil); err != nil {
			return fmt.Errorf("cannot push after the commit step: %w", err)
		}
	}
	return nil
}

// pushAfterCommit pushes the stripped commit, recovering from a divergent
// remote in yolo mode the way the agent used to: pull --rebase, strip the
// replayed commit, push again. A rebase that fails goes to mergeUpstream when
// the caller has one (--resolve-conflicts); without it the step fails.
//
// A push that lands server-side but whose response is lost reaches here as a
// failure indistinguishable from a rejection. Rebasing then replays commits
// the remote already holds and the trailer strip amends HEAD, so the retry
// diverges from the landed push and fails non-fast-forward over work that
// already published. Asking the remote first makes the retry converge: when
// the remote tip is already HEAD, the push landed and there is nothing to
// recover.
func pushAfterCommit(ctx context.Context, r *gitx.Repo, yolo bool, mergeUpstream func(context.Context) error) error {
	if err := r.Push(ctx); err == nil || !yolo {
		return err
	}
	if landed, err := remoteHoldsHEAD(ctx, r); err == nil && landed {
		return nil
	}
	if err := r.PullRebase(ctx); err != nil {
		if mergeUpstream == nil {
			return err
		}
		if mErr := mergeUpstream(ctx); mErr != nil {
			return fmt.Errorf("%w; merging the upstream instead failed: %w", err, mErr)
		}
		return r.Push(ctx)
	}
	if _, err := r.StripAITrailers(ctx, ""); err != nil {
		return err
	}
	return r.Push(ctx)
}

// remoteHoldsHEAD reports whether the branch's remote tip is already HEAD, which
// is the state a push whose response was lost leaves behind. Any failure to
// ask — no upstream, no current branch, the remote unreachable — is reported
// as not landed, so the caller falls through to the recovery it would have
// run anyway rather than treating an unanswerable question as success.
func remoteHoldsHEAD(ctx context.Context, r *gitx.Repo) (bool, error) {
	branch, err := r.CurrentBranch(ctx)
	if err != nil || branch == "" {
		return false, err
	}
	remote, ref, err := r.BranchUpstream(ctx, branch)
	if err != nil {
		return false, err
	}
	name, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok {
		return false, fmt.Errorf("upstream ref %s is not a branch", ref)
	}
	tip, found, err := r.RemoteBranchTip(ctx, remote, name)
	if err != nil || !found {
		return false, err
	}
	head, err := r.Tip(ctx, "HEAD")
	if err != nil {
		return false, err
	}
	return tip == head, nil
}

// unfinishedCommit reports whether tracked files are still dirty after a
// commit-step agent claimed success. The agent saying so is not the same as
// git saying so: both the in-loop step and the --jobs dirty-tree offer ask
// this, so a liar cannot make --commit look like it landed work.
//
// Untracked files are not the job. The same rule the worktree precondition
// uses: an agent that leaves untracked scratch behind has still committed
// what git tracks.
func unfinishedCommit(ctx context.Context, repo *gitx.Repo, own map[string]bool) error {
	// Open never fails, so git being absent is what the verification
	// actually hits, and saying so beats letting exec.ErrNotFound surface
	// as "cannot read git status".
	if !gitx.Available() {
		return errors.New("commit step finished but git is unavailable, so the commit could not be verified")
	}
	changes, err := repo.Status(ctx, own)
	if err != nil {
		return fmt.Errorf("cannot read git status after the commit step: %w", err)
	}
	if len(changes.Tracked) > 0 {
		return fmt.Errorf("still uncommitted after the commit step: %s",
			safePathList(changes.Tracked, pathListLimit))
	}
	return nil
}

// runCommitStep asks an agent to commit whatever the reviews changed, then
// strips AI trailers and pushes from the runner. The agent never pushes:
// anything it pushed would reach the remote with trailers still attached.
func (r *Runner) runCommitStep(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	dirty, err := r.repo.DirtyPaths(ctx, r.cfg.OwnArtifacts)
	if err == nil && len(dirty) == 0 {
		return // nothing to commit
	}
	if err != nil {
		r.log("Warning: could not check git status before the commit step: %v", err)
	}

	// Commit launches follow each sequential review or wait for parallel lanes
	// to drain. A stable pseudo-name separates their selection from review names.
	lease, err := r.acquireAgent(ctx, "commit", nil, "", false)
	if err != nil {
		r.log("Cannot select an agent for the commit step: %v", err)
		r.st.addCommitFail()
		return
	}
	defer r.releaseAgent(&lease, procResult{Canceled: true}, 0, false)
	spec := lease.spec
	action := "commit"
	if r.cfg.Push {
		action = "commit+push"
	}
	before, err := r.repo.Tip(ctx, "HEAD")
	if err != nil {
		// The tip before this step's commit is what tells the trailer strip
		// whether this step wrote a commit at all. Without it the strip runs
		// in its "clean HEAD whatever it is" mode and amends a commit this
		// run never made: the user's own last commit is rewritten under a
		// step that was only asked to commit uncommitted work, and nothing
		// reports that history moved. The launch still runs, so the work the
		// reviews produced is committed either way; only the amend, which
		// edits existing history rather than adding to it, is skipped.
		r.log("Cannot read HEAD before the commit step, so its commit will keep "+
			"whatever attribution the agent wrote: %v", err)
	}
	timeout := r.liveLimits().timeout
	if timeout <= 0 || timeout > commitTimeout {
		timeout = commitTimeout
	}
	commitPrompt := prompt.CommitPrompt()
	argv, err := agent.BuildCmd(spec, commitPrompt,
		agent.BuildOpts{Context: ctx, Binary: lease.bin, Stream: r.cfg.Stream, Timeout: timeout, Dir: r.cfg.Dir,
			Now: r.bus.Clock()})
	if err != nil {
		r.releaseAgent(&lease, procResult{Err: err}, 0, false)
		r.log("Cannot build %s command for %s: %v", action, spec.Label(), err)
		r.st.addCommitFail()
		return
	}

	// This launch becomes the CLI's most recent session in this directory,
	// which is what the resume flags target. Resuming it from the next review
	// would continue the commit conversation, so start that review fresh.
	r.forgetToolSessions(spec.Tool)

	r.log("Running %s step with %s", action, spec.Label())
	r.st.addCommitRun()
	pr, overBudget := r.boundedLaunch(ctx, &lease, fmt.Sprintf("%s step with %s", action, spec.Label()), withACP(ctx, procOpts{
		Tool: spec.Tool, NoSandbox: r.cfg.NoSandbox, SandboxWrite: r.cfg.SandboxWrite,
		Argv: argv, Dir: r.cfg.Dir, Timeout: timeout,
		Raw: r.cfg.Raw, MaxLinesPerSec: outputRateLimit, Now: r.now, After: r.bus.AfterFn(),
		Stream: r.cfg.Stream,
		Sink:   r.outputSink("commit", spec.Label(), 0, noLane),
	}, spec, commitPrompt, false, ""))

	status := StatusOK
	switch {
	case overBudget:
		// The launch was stopped for spending the run's whole budget on its
		// own. Whatever it managed to commit before the stop is not read off
		// the stream, exactly as for a stopped review.
		status = StatusFail
	case pr.Err != nil:
		r.log("%s step FAILED to launch (%s): %v", action, spec.Label(), pr.Err)
		status = StatusFail
	case pr.TimedOut:
		r.log("TIMEOUT: %s step (%s) after %s", action, spec.Label(), humanize.Duration(timeout))
		status = StatusTimeout
	case pr.Canceled:
		status = StatusInterrupted
	case pr.StreamErr != nil:
		// The agent exited on its own terms but its output was cut short, so
		// the commit it claims to have made cannot be read off the stream.
		// Below the timeout and cancel arms, which close the pipes on purpose
		// and which a reader sees as the same broken pipe.
		r.log("LOST OUTPUT: %s step (%s): %v", action, spec.Label(), pr.StreamErr)
		status = StatusFail
	case pr.ExitCode != 0:
		r.log("%s step FAILED (%s), exit %d", action, spec.Label(), pr.ExitCode)
		status = StatusFail
	default:
		r.log("%s step done (%s)", action, spec.Label())
	}
	if status == StatusOK {
		if err := unfinishedCommit(ctx, r.repo, r.cfg.OwnArtifacts); err != nil {
			r.log("%v", err)
			status = StatusFail
		} else if before != "" {
			if _, err := r.repo.StripAITrailers(ctx, before); err != nil {
				r.log("Cannot strip AI trailers after the commit step: %v", err)
				status = StatusFail
			} else if r.cfg.Push {
				if err := pushAfterCommit(ctx, r.repo, r.cfg.Yolo, r.upstreamMerger(r.log)); err != nil {
					r.log("Push after the commit step failed: %v", err)
					status = StatusFail
				}
			}
		} else if r.cfg.Push {
			// The push is not skipped with the strip: it publishes the work
			// this step did land, and refusing to publish it would leave a
			// review's output on this machine with the operator having asked
			// for it on the remote.
			if err := r.repo.Push(ctx); err != nil {
				r.log("Push after the commit step failed: %v", err)
				status = StatusFail
			}
		}
	}
	if status.Failed() {
		r.st.addCommitFail()
	}
	r.bus.Publish(Event{
		Kind: EvCommit, Dir: r.cfg.Dir, Agent: spec.Label(),
		Status: status, Text: action,
	})
}
