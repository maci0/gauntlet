// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/termbg"
)

const (
	answersLight = "\x1b]11;rgb:ffff/ffff/ffff\x1b\\"
	answersDark  = "\x1b]11;rgb:1e1e/1e1e/2e2e\a"
)

// terminal is a pseudo-terminal a command runs on, and everything the command
// wrote to it.
type terminal struct {
	ptmx, tty *os.File
	before    syscall.Termios

	mu  sync.Mutex
	out bytes.Buffer
}

func ioctl(t *testing.T, f *os.File, req uintptr, arg unsafe.Pointer) {
	t.Helper()
	// Not through Fd, which makes the file blocking: closing it would then
	// wait for the read in progress.
	conn, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var errno syscall.Errno
	err = conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	})
	if err != nil || errno != 0 {
		t.Fatal(err, errno)
	}
}

// openPTY returns both sides of a new pseudo-terminal.
func openPTY(t *testing.T) (ptmx, tty *os.File) {
	t.Helper()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	t.Cleanup(func() { ptmx.Close() })
	var unlock, n uint32
	ioctl(t, ptmx, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
	ioctl(t, ptmx, syscall.TIOCGPTN, unsafe.Pointer(&n))
	tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	return ptmx, tty
}

// newTerminal is a terminal of a usual size. It replies to a question about
// its background with answer, or not at all without one.
func newTerminal(t *testing.T, answer string) *terminal {
	t.Helper()
	term := &terminal{}
	term.ptmx, term.tty = openPTY(t)
	term.resize(t, 40, 140)
	ioctl(t, term.tty, syscall.TCGETS, unsafe.Pointer(&term.before))
	go func() {
		buf := make([]byte, 32<<10)
		for asked := 0; ; {
			n, err := term.ptmx.Read(buf)
			if err != nil {
				return
			}
			term.mu.Lock()
			term.out.Write(buf[:n])
			questions := strings.Count(term.out.String(), termbg.Question)
			term.mu.Unlock()
			for ; asked < questions; asked++ {
				_, _ = term.ptmx.WriteString(answer)
			}
		}
	}()
	return term
}

func (term *terminal) resize(t *testing.T, rows, cols uint16) {
	t.Helper()
	ioctl(t, term.ptmx, syscall.TIOCSWINSZ, unsafe.Pointer(&[4]uint16{rows, cols}))
}

func (term *terminal) output() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return term.out.String()
}

func (term *terminal) press(t *testing.T, keys string) {
	t.Helper()
	if _, err := term.ptmx.WriteString(keys); err != nil {
		t.Fatal(err)
	}
}

// quit presses the second q of a screen that asks for one, and returns the exit
// code.
func (term *terminal) quit(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	waitFor(t, "an answer to the first q", func() bool { return strings.Contains(strings.ToLower(term.output()), "q again") })
	term.press(t, "q")
	return exitWithin(t, cmd, "q was pressed twice")
}

// start runs cmd with the terminal as its own.
func (term *terminal) start(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = term.tty, term.tty, term.tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	env := os.Environ()
	if cmd.Env != nil {
		env = cmd.Env
	}
	for _, name := range []string{"CI", "NO_COLOR", "CLICOLOR_FORCE", "FORCE_COLOR", "COLORFGBG", "GAUNTLET_TUI", "TERM", "COLORTERM"} {
		env = without(env, name+"=")
	}
	cmd.Env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
}

// restored fails the test unless the terminal is as the command found it.
func (term *terminal) restored(t *testing.T) {
	t.Helper()
	var after syscall.Termios
	ioctl(t, term.tty, syscall.TCGETS, unsafe.Pointer(&after))
	if after != term.before {
		t.Errorf("the terminal modes are %+v, want %+v", after, term.before)
	}
	for _, mode := range []struct{ name, on, off string }{
		{"the alternate screen", "\x1b[?1049h", "\x1b[?1049l"},
		{"a hidden cursor", "\x1b[?25l", "\x1b[?25h"},
		{"bracketed paste", "\x1b[?2004h", "\x1b[?2004l"},
	} {
		waitFor(t, "the command to leave "+mode.name, func() bool {
			out := term.output()
			return strings.LastIndex(out, mode.off) > strings.LastIndex(out, mode.on)
		})
	}
}

// A color query that Bubble Tea makes while its package initializes cost every
// command up to five seconds on a terminal that does not answer it. termbg
// prevents it by being initialized first, which an upgrade of a module can
// undo, so this runs the whole program: as built, and as this test binary with
// the suite's build tags.
func TestCommandsAskTheTerminalNothing(t *testing.T) {
	home := t.TempDir()
	repo, _ := gitRepo(t, "package main\n")
	for _, argv := range [][]string{{"version"}, {"--list", "--dir", repo}} {
		built := exec.Command(gauntletBinary(t), argv...)
		built.Env = append(without(os.Environ(), "GAUNTLET_HOME="), "GAUNTLET_HOME="+home)
		for name, cmd := range map[string]*exec.Cmd{"built": built, "suite": childCLI(t, home, argv...)} {
			t.Run(name+" "+argv[0], func(t *testing.T) {
				term := newTerminal(t, "")
				began := time.Now()
				term.start(t, cmd)
				if code := exitWithin(t, cmd, "it started"); code != exitOK {
					t.Errorf("exit code %d\n%s", code, term.output())
				}
				if took := time.Since(began); took > 3*time.Second {
					t.Errorf("took %v on a terminal that answers nothing", took)
				}
				if out := term.output(); strings.Contains(out, "\x1b]") || strings.Contains(out, "\x1b[6n") {
					t.Errorf("asked the terminal something: %q", out)
				}
			})
		}
	}
}

// Either screen takes its colors from the terminal's answer, and draws in the
// dark ones when none comes.
func TestScreensFollowTheTerminalBackground(t *testing.T) {
	// The wordmark's color, from assets/mark.svg.
	const light, dark = "\x1b[1;38;2;11;121;136m", "\x1b[1;38;2;14;150;168m"
	f := newHeldRun(t)
	screens := map[string][]string{
		"launcher":  {"pick", "-C", f.repo},
		"dashboard": append(f.argv(), "--tui"),
	}
	for name, argv := range screens {
		for _, answer := range []struct{ name, text, want string }{
			{"light", answersLight, light},
			{"dark", answersDark, dark},
			{"none", "", dark},
		} {
			t.Run(name+" "+answer.name, func(t *testing.T) {
				term := newTerminal(t, answer.text)
				cmd := childCLI(t, t.TempDir(), argv...)
				term.start(t, cmd)
				waitFor(t, "the screen in the terminal's colors", func() bool {
					return strings.Contains(term.output(), answer.want)
				})
				term.press(t, "q")
				term.quit(t, cmd)
				term.restored(t)
				if out := term.output(); strings.Contains(out, "rgb:") {
					t.Errorf("the answer was echoed: %q", out)
				}
			})
		}
	}
}

// What is typed while a screen opens belongs to the screen.
func TestKeysTypedBeforeTheLauncherOpensReachIt(t *testing.T) {
	repo, _ := gitRepo(t, "package main\n")
	for _, answer := range []string{"", answersDark} {
		term := newTerminal(t, answer)
		term.press(t, "q")
		cmd := childCLI(t, t.TempDir(), "pick", "-C", repo)
		term.start(t, cmd)
		if code := term.quit(t, cmd); code != exitOK {
			t.Errorf("exit code %d, want %d\n%s", code, exitOK, term.output())
		}
		term.restored(t)
	}
}

// A signal from outside means the same with a dashboard on screen as without
// one: the first SIGINT and SIGQUIT finish the review in flight, the others
// stop it.
func TestSignalsReachARunBehindTheDashboard(t *testing.T) {
	defaultHangup(t)
	for _, tc := range []struct {
		name  string
		sent  []syscall.Signal
		wants int
	}{
		{"interrupt", []syscall.Signal{syscall.SIGINT}, exitOK},
		{"quit", []syscall.Signal{syscall.SIGQUIT}, exitOK},
		{"interrupt twice", []syscall.Signal{syscall.SIGINT, syscall.SIGINT}, exitInterrupted},
		{"terminate", []syscall.Signal{syscall.SIGTERM}, exitInterrupted},
		{"hangup", []syscall.Signal{syscall.SIGHUP}, exitInterrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHeldRun(t)
			term := newTerminal(t, answersDark)
			cmd := childCLI(t, t.TempDir(), append(f.argv(), "--tui")...)
			term.start(t, cmd)
			pid := waitForPid(t, f.pid)
			for i, sig := range tc.sent {
				if err := cmd.Process.Signal(sig); err != nil {
					t.Fatal(err)
				}
				if i == 0 && (sig == syscall.SIGINT || sig == syscall.SIGQUIT) {
					waitFor(t, "the dashboard to say that the run is finishing", func() bool {
						return strings.Contains(term.output(), "FINISHING")
					})
				}
			}
			if tc.wants == exitOK {
				if err := os.WriteFile(f.release, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if code := exitWithin(t, cmd, tc.name); code != tc.wants {
				t.Errorf("exit code %d, want %d", code, tc.wants)
			}
			waitFor(t, "the agent to end", func() bool { return !processAlive(pid) })
			term.restored(t)
			if out := term.output(); strings.Contains(out, "dashboard error") {
				t.Errorf("a signal is not a dashboard error: %q", out)
			}
		})
	}
}

// A run that ignores SIGHUP outlives its terminal. Nobody can close the finished
// dashboard then, and waiting for that would hold the directory's lock for good.
func TestDashboardWithoutItsTerminalEndsWithTheRun(t *testing.T) {
	f := newHeldRun(t)
	term := newTerminal(t, answersDark)
	cmd := childCLI(t, t.TempDir(), append(f.argv(), "--tui")...)
	cmd.Args = append([]string{"sh", "-c", `trap '' HUP; exec "$@"`, "sh", cmd.Path}, cmd.Args[1:]...)
	cmd.Path = "/bin/sh"
	term.start(t, cmd)
	waitForPid(t, f.pid)
	term.ptmx.Close()
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// The run's last line has nowhere to go, which is a failure of its own.
	if code := exitWithin(t, cmd, "its last review was released"); code != exitFail {
		t.Errorf("exit code %d, want %d", code, exitFail)
	}
}

// A run whose journal could not be opened left nothing to replay.
func TestDashboardOffersNoReplayWithoutAJournal(t *testing.T) {
	f := newHeldRun(t)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "runs"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	term := newTerminal(t, answersDark)
	cmd := childCLI(t, home, append(f.argv(), "--tui")...)
	term.start(t, cmd)
	waitForPid(t, f.pid)
	term.press(t, "s")
	waitFor(t, "an answer to the key", func() bool { return strings.Contains(term.output(), "FINISHING") })
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := exitWithin(t, cmd, "its last review was released"); code != exitOK {
		t.Errorf("exit code %d, want %d", code, exitOK)
	}
	waitFor(t, "the warning", func() bool { return strings.Contains(term.output(), "this run leaves no history") })
	if out := term.output(); strings.Contains(out, "Replay it with") {
		t.Errorf("the run named a replay it did not record:\n%q", out[strings.LastIndex(out, "\x1b[?1049l"):])
	}
}

func TestSignalsCloseTheLauncher(t *testing.T) {
	defaultHangup(t)
	repo, _ := gitRepo(t, "package main\n")
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			term := newTerminal(t, answersDark)
			cmd := childCLI(t, t.TempDir(), "pick", "-C", repo)
			term.start(t, cmd)
			waitFor(t, "the launcher", func() bool { return strings.Contains(term.output(), "GAUNTLET") })
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if code := exitWithin(t, cmd, sig.String()); code != exitInterrupted {
				t.Errorf("exit code %d, want %d\n%q", code, exitInterrupted, term.output())
			}
			term.restored(t)
		})
	}
}

// --dir expands a "$" and matches a pattern, so the launcher's command must not
// pass it the name of a directory that holds either: the run failed after it was
// composed, or reviewed a directory beside the one on screen.
func TestPickRunsWhereItWasStarted(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n: > reviewed\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for what, name := range map[string]string{"variable": "$user", "pattern": "[ab]"} {
		t.Run(what, func(t *testing.T) {
			made, _ := gitRepo(t, "package main\n")
			parent := t.TempDir()
			repo := filepath.Join(parent, name)
			if err := errors.Join(os.Rename(made, repo), os.Mkdir(filepath.Join(parent, "a"), 0o755)); err != nil {
				t.Fatal(err)
			}
			term := newTerminal(t, answersDark)
			cmd := childCLI(t, t.TempDir(), "pick")
			cmd.Dir = repo
			cmd.Env = append(without(without(cmd.Env, "user="), "PATH="), "PATH="+bin+":/usr/local/bin:/usr/bin:/bin")
			term.start(t, cmd)
			waitFor(t, "the launcher", func() bool { return strings.Contains(term.output(), "GAUNTLET") })
			term.press(t, "\r")
			waitFor(t, "a review", func() bool {
				started, _ := filepath.Glob(filepath.Join(parent, "*", "reviewed"))
				return len(started) > 0 || strings.Contains(term.output(), "unset or empty")
			})
			if _, err := os.Stat(filepath.Join(repo, "reviewed")); err != nil {
				t.Errorf("no review ran in %s: %v\n%s", repo, err, term.output())
			}
			_ = cmd.Process.Signal(syscall.SIGTERM)
			exitWithin(t, cmd, "it was told to stop")
		})
	}
}

// A composed run that fails ends pick with the error object JSON output
// promises, naming one of the errors the schema lists for pick.
func TestPickReportsTheErrorOfTheRunItStarted(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo, _ := gitRepo(t, "package main\n")
	lock, err := runner.Acquire(runner.LockPath(repo))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	term := newTerminal(t, answersDark)
	cmd := childCLI(t, t.TempDir(), "--json", "pick")
	cmd.Dir = repo
	cmd.Env = append(without(cmd.Env, "PATH="), "PATH="+bin+":/usr/local/bin:/usr/bin:/bin")
	term.start(t, cmd)
	waitFor(t, "the launcher", func() bool { return strings.Contains(term.output(), "GAUNTLET") })
	term.press(t, "\r")
	if code := exitWithin(t, cmd, "its checkout was locked"); code != exitLocked {
		t.Errorf("exit code %d, want %d", code, exitLocked)
	}
	waitFor(t, "the error object", func() bool { return strings.Contains(term.output(), `{"error":{"kind":"locked",`) })
	if n := strings.Count(term.output(), `{"error":`); n != 1 {
		t.Errorf("%d error objects, want 1:\n%s", n, term.output())
	}
}

// The dashboard redraws at a new size, and goes on after it was stopped and
// continued.
func TestDashboardSurvivesResizeAndStop(t *testing.T) {
	f := newHeldRun(t)
	term := newTerminal(t, answersDark)
	cmd := childCLI(t, t.TempDir(), append(f.argv(), "--tui")...)
	term.start(t, cmd)
	waitForPid(t, f.pid)

	term.resize(t, 8, 30)
	waitFor(t, "the narrow screen", func() bool { return strings.Contains(term.output(), "pass 1  fail 0") })
	term.resize(t, 40, 140)
	for _, sig := range []syscall.Signal{syscall.SIGTSTP, syscall.SIGCONT} {
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
	}
	term.press(t, "s")
	waitFor(t, "an answer to the key", func() bool { return strings.Contains(term.output(), "FINISHING") })
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := exitWithin(t, cmd, "its last review was released"); code != exitOK {
		t.Errorf("exit code %d, want %d", code, exitOK)
	}
	term.restored(t)
	if left, _ := filepath.Glob(filepath.Join(f.repo, ".gauntlet", "worktrees", "*")); len(left) > 0 {
		t.Errorf("worktrees left behind: %v", left)
	}
}

// A rerun was asked for and did not start, which is a failure whatever the
// finished run did.
func TestRerunThatCannotStartFailsTheCommand(t *testing.T) {
	f := newHeldRun(t)
	term := newTerminal(t, answersDark)
	cmd := childCLI(t, t.TempDir(), append(f.argv(), "--tui")...)
	gone := cmd.Path + ".gone"
	if err := os.Link(cmd.Path, gone); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(gone) })
	cmd.Path = gone
	term.start(t, cmd)
	waitForPid(t, f.pid)
	if err := errors.Join(os.Remove(gone), os.WriteFile(f.release, nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the run to finish", func() bool { return strings.Contains(term.output(), "DONE") })
	term.press(t, "r")
	waitFor(t, "the question", func() bool { return strings.Contains(term.output(), "RUN THIS AGAIN?") })
	term.press(t, "y")
	if code := exitWithin(t, cmd, "the rerun was asked for"); code != exitFail {
		t.Errorf("exit code %d, want %d", code, exitFail)
	}
	waitFor(t, "the reason", func() bool { return strings.Contains(term.output(), "Rerun failed: ") })
}
