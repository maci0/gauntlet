# Copyright (C) 2026 Marcel W. Wysocki
# SPDX-License-Identifier: AGPL-3.0-or-later

# /// script
# requires-python = "==3.11.16"
# dependencies = []
# ///
"""Measure two revisions against each other: benchmarks, input sweeps, idle cost, profiles.

Both revisions are built the way `make build` and `make bench` build them, and
every sample of one is followed by the same sample of the other, so drift on
the machine lands on both. Results are Go benchmark text, one file per
revision, for benchstat to compare:

    uv run --isolated scripts/bench.py micro BASE CAND --out DIR
    uv run --isolated scripts/bench.py sweep BASE CAND --out DIR
    uv run --isolated scripts/bench.py idle  BASE CAND --out DIR
    uv run --isolated scripts/bench.py profile BASE CAND --out DIR
    go run golang.org/x/perf/cmd/benchstat@latest -ignore commit DIR/idle.*.txt

`sweep` times the built binary on inputs of 10^0 items and up, until one run
passes the time limit or the fixture would pass the size limit. `idle` leaves
each screen alone and counts what the process does. `profile` samples the
stacks of the sweep's largest inputs, for bench-charts.py to draw as flame
graphs; its binaries carry a profiler, so take no timing from them. Linux only,
and it needs GNU time. The agent is a shell script that prints a fixed file: no
model runs.
"""

import argparse
import contextlib
import dataclasses
import json
import os
import pathlib
import platform
import pty
import re
import shutil
import signal
import subprocess
import tempfile
import threading
import time
from collections.abc import Callable, Generator, Iterator

ROOT = pathlib.Path(__file__).resolve().parent.parent
SIDES = ("base", "cand")
POWERS = [10**p for p in range(12)]
# A profile samples 100 times a second, over the first part of a run: the
# process ends without a hook to write the rest.
PROFILED = 0.8
# Frames under this share of a case are too narrow to draw, and are folded into
# their caller.
PROFILE_LEAST = 0.0015
PROFILER = """package main

import (
	"os"
	"runtime/pprof"
	"time"
)

func init() {
	window, err := time.ParseDuration(os.Getenv("BENCH_WINDOW"))
	if err != nil {
		return
	}
	f, err := os.Create(os.Getenv("BENCH_PROFILE"))
	if err != nil {
		panic(err)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		panic(err)
	}
	time.AfterFunc(window, pprof.StopCPUProfile)
}
"""
DAY = "2026-01-02"
STAMP = f"{DAY}T03:04:05Z"
TAGS = "-tags=sqlite"


@dataclasses.dataclass
class Fixture:
    """One prepared command: what to run, where, and under which state root."""

    argv: list[str]
    cwd: pathlib.Path
    home: pathlib.Path
    # Files to delete before every sample, for a case that measures a rebuild.
    reset: list[pathlib.Path] = dataclasses.field(default_factory=list)
    extra: dict[str, str] = dataclasses.field(default_factory=dict)


def sh(argv: list[str], cwd: pathlib.Path, env: dict[str, str] | None = None) -> str:
    """Run a command that has to succeed.

    Returns:
        Its standard output.

    """
    done = subprocess.run(argv, cwd=cwd, env=env, check=True, stdout=subprocess.PIPE, text=True)
    return done.stdout


def environment(home: pathlib.Path) -> dict[str, str]:
    """Build the child's environment: the caller's PATH and nothing else of theirs.

    Returns:
        The variables, with every state directory under home.

    """
    return {
        "PATH": os.environ["PATH"],
        "HOME": str(home),
        "GAUNTLET_HOME": str(home / "state"),
        "TERM": "xterm-256color",
        "LANG": "C.UTF-8",
        "GIT_CONFIG_NOSYSTEM": "1",
    }


def checkout(work: pathlib.Path, revisions: dict[str, str]) -> dict[str, pathlib.Path]:
    """Cut one clean tree per revision.

    Returns:
        The tree of each side.

    """
    trees = {}
    for side, rev in revisions.items():
        trees[side] = work / side
        sh(["git", "clone", "--quiet", "--shared", "--no-checkout", str(ROOT), side], work)
        sh(["git", "checkout", "--quiet", "--detach", rev], trees[side])
    return trees


def header(rev: str) -> str:
    """Describe the machine and revision in benchmark-format keys.

    Returns:
        The lines benchstat reads as configuration.

    """
    info = pathlib.Path("/proc/cpuinfo").read_text(encoding="utf-8")
    cpu = re.search(r"model name\s*: (.*)", info)
    go = sh(["go", "env", "GOVERSION"], ROOT).strip()
    return (
        f"goos: linux\ngoarch: {platform.machine()}\ncpu: {cpu[1] if cpu else 'unknown'}\n"
        f"cores: {os.cpu_count()}\nkernel: {platform.release()}\ntoolchain: {go}\ncommit: {rev}\n"
    )


def line(name: str, values: dict[str, float]) -> str:
    """Format one sample.

    Returns:
        A benchmark result line of one iteration.

    """
    return f"Benchmark{name} 1 " + " ".join(f"{v:.10g} {unit}" for unit, v in values.items()) + "\n"


def order(turn: int) -> tuple[str, ...]:
    """Alternate which side goes first.

    Returns:
        Both sides, in this turn's order.

    """
    return SIDES if turn % 2 == 0 else SIDES[::-1]


# Go benchmarks


def micro(trees: dict[str, pathlib.Path], rounds: int, benchtime: str) -> dict[str, str]:
    """Run every benchmark both revisions have, in turn.

    Returns:
        The result text of each side.

    """
    found: dict[str, set[tuple[str, str]]] = {}
    for side, tree in trees.items():
        listed = sh(["git", "grep", "-E", "^func Benchmark", "--", "*_test.go"], tree)
        pairs = re.findall(r"^(.*)/[^/]+:func (Benchmark\w+)", listed, re.MULTILINE)
        found[side] = {(pkg, name) for pkg, name in pairs}
    shared = found["base"] & found["cand"]
    for side in SIDES:
        for pkg, name in sorted(found[side] - shared):
            print(f"only in {side}: {pkg} {name}")
    packages = sorted({pkg for pkg, _ in shared})
    env = os.environ | {"CGO_ENABLED": "0"}
    for tree in trees.values():
        for pkg in packages:
            sh(["go", "test", "-c", TAGS, "-trimpath", "-o", "bench.test", "."], tree / pkg, env)
    out = dict.fromkeys(SIDES, "")
    for turn in range(rounds):
        for pkg in packages:
            names = "|".join(sorted(n for p, n in shared if p == pkg))
            run = ["./bench.test", "-test.run=^$", f"-test.bench=^({names})$", "-test.benchmem"]
            for side in order(turn):
                out[side] += sh([*run, f"-test.benchtime={benchtime}"], trees[side] / pkg)
        print(f"round {turn + 1} of {rounds}", flush=True)
    return out


# Input sweeps


def repository(at: pathlib.Path) -> None:
    """Commit whatever is under a directory as a new repository."""
    who = ["-c", "user.name=bench", "-c", "user.email=bench@invalid", "-c", "commit.gpgsign=false"]
    sh(["git", "init", "--quiet", "--initial-branch=main"], at)
    # A background repack would run under the first samples.
    sh(["git", "config", "gc.auto", "0"], at)
    sh(["git", "config", "maintenance.auto", "false"], at)
    sh(["git", "add", "--all"], at)
    sh(["git", *who, "commit", "--quiet", "--allow-empty", "--message=fixture"], at)


def agent(at: pathlib.Path, body: str) -> str:
    """Write the stand-in agent.

    Returns:
        Its definition for --agent-cmd.

    """
    script = at / "agent.sh"
    script.write_text(f"#!/bin/sh\n{body}\n", encoding="utf-8")
    script.chmod(0o700)
    return f"stand-in={script} {{prompt}}"


def journal(run: str, events: int) -> Iterator[str]:
    """Write one finished run that logged a number of lines.

    Yields:
        The journal's records.

    """
    at = {"ts": STAMP, "dir": "/w"}
    review = at | {"review": "sec-review", "agent": "claude", "loop": 1, "lane": 1}
    yield json.dumps({"ev": "run_start", **at, "agents": ["claude"], "total": 1, "seed": 1}) + "\n"
    yield json.dumps({"ev": "review_start", **review, "attempt": 1}) + "\n"
    for i in range(events):
        text = f"internal/{run}/file{i}.go:{i}: checked the bounds before the copy"
        yield json.dumps({"ev": "log", **review, "text": text}) + "\n"
    end = {"attempt": 1, "status": "ok", "exit_code": 0, "elapsed_s": 60.5, "ins": 4, "del": 2}
    yield json.dumps({"ev": "review_end", **review, **end}) + "\n"
    yield json.dumps({"ev": "run_end", **at, "loop": 1}) + "\n"


def fill(home: pathlib.Path, runs: int, events: int) -> str:
    """File finished runs under a state root.

    Returns:
        The last run's id.

    """
    day = home / "state" / "runs" / DAY
    day.mkdir(parents=True)
    run = ""
    for i in range(runs):
        # Runs of one second are told apart by a slower comparison.
        run = f"{DAY.replace('-', '')}T{time.strftime('%H%M%S', time.gmtime(i))}Z-{i:06x}"
        with (day / f"{run}.jsonl").open("w", encoding="utf-8") as f:
            f.writelines(journal(run, events))
    return run


def case_version(_n: int, _at: pathlib.Path) -> list[str]:
    """Start and exit.

    Returns:
        The arguments.

    """
    return ["version"]


def case_agent_lines(n: int, at: pathlib.Path) -> list[str]:
    """Run one review whose agent prints n lines.

    Returns:
        The arguments.

    """
    with (at / "lines.txt").open("w", encoding="utf-8") as f:
        f.writelines(
            f"internal/pkg/file{i}.go: checked the bounds before copy {i}\n" for i in range(n)
        )
    repository(at / "repo")
    stand_in = agent(at, f"exec cat {at / 'lines.txt'}")
    run = ["--once", "--reviews=sec", "--retries=0", "--hot-reload=false", "--seed=1"]
    return [*run, f"--agent-cmd={stand_in}", "--agents=stand-in"]


def case_show(n: int, at: pathlib.Path) -> list[str]:
    """Replay a journal of n logged lines.

    Returns:
        The arguments.

    """
    return ["show", fill(at / "home", 1, n)]


def case_runs(n: int, at: pathlib.Path) -> list[str]:
    """List n finished runs.

    Returns:
        The arguments.

    """
    fill(at / "home", n, 3)
    return ["runs", "--limit=20"]


def case_list(n: int, at: pathlib.Path) -> list[str]:
    """List the reviews of a repository that brings n of its own.

    Returns:
        The arguments.

    """
    for i in range(n):
        text = (
            f"# Review {i}\n\nSummary: checks area {i}.\n\nRead area {i} and fix what is wrong.\n"
        )
        (at / "repo" / f"area{i}-review.md").write_text(text, encoding="utf-8")
    repository(at / "repo")
    return ["--list"]


def case_suggest(n: int, at: pathlib.Path) -> list[str]:
    """Plan a run from the signals in n source files.

    Returns:
        The arguments.

    """
    for i in range(n):
        d = at / "repo" / f"p{i // 100}"
        d.mkdir(exist_ok=True)
        body = f'package p\n\nimport "os"\n\nfunc F{i}() string {{ return os.Getenv("A{i}") }}\n'
        (d / f"f{i}.go").write_text(body, encoding="utf-8")
    repository(at / "repo")
    plan = ["--suggest", "--suggest-agent=gauntlet", "--dry-run", "--seed=1"]
    return [*plan, f"--agent-cmd={agent(at, 'exit 0')}", "--agents=stand-in"]


@dataclasses.dataclass
class Case:
    """One sweep: how to build its input, and the largest size worth writing."""

    build: Callable[[int, pathlib.Path], list[str]]
    most: int
    # Delete the run index before each sample.
    cold: bool = False


CASES = {
    "startup/op": Case(case_version, 1),
    "agent-output/lines": Case(case_agent_lines, 10**7),
    "show/events": Case(case_show, 10**7),
    "runs-indexed/runs": Case(case_runs, 10**5),
    "runs-rebuild/runs": Case(case_runs, 10**5, cold=True),
    "list/prompts": Case(case_list, 10**5),
    "suggest/files": Case(case_suggest, 10**5),
}


def sample(binary: pathlib.Path, fix: Fixture) -> dict[str, float]:
    """Run a command once.

    Peak memory comes from GNU time, whose own fork starts small: a child of
    this process would report the interpreter's peak as its own.

    Returns:
        Elapsed and CPU time, peak memory, faults, context switches, and writes.

    Raises:
        SystemExit: If the command fails.

    """
    for path in fix.reset:
        path.unlink(missing_ok=True)
    rss = fix.home / "peak"
    argv = ["/usr/bin/time", "-f", "%M", "-o", str(rss), str(binary), *fix.argv]
    begin = time.perf_counter_ns()
    child = subprocess.Popen(
        argv,
        cwd=fix.cwd,
        env=environment(fix.home) | fix.extra,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.PIPE,
    )
    err = child.stderr.read() if child.stderr else b""
    _, status, use = os.wait4(child.pid, 0)
    wall = time.perf_counter_ns() - begin
    child.returncode = os.waitstatus_to_exitcode(status)
    if child.returncode != 0:
        tail = err.decode(errors="replace")[-2000:]
        msg = f"{' '.join(fix.argv)} exited {child.returncode}: {tail}"
        raise SystemExit(msg)
    return {
        "ns/op": wall,
        "cpu-ns/op": (use.ru_utime + use.ru_stime) * 1e9,
        "peak-RSS-bytes": int(rss.read_text(encoding="utf-8").split()[-1]) * 1024,
        "faults/op": use.ru_minflt + use.ru_majflt,
        "switches/op": use.ru_nvcsw + use.ru_nivcsw,
        "written-B/op": use.ru_oublock * 512,
    }


def prepare(case: Case, n: int, at: pathlib.Path) -> Fixture:
    """Write the input for one size.

    Returns:
        The command over it.

    """
    (at / "home").mkdir(parents=True)
    (at / "repo").mkdir()
    argv = case.build(n, at)
    state = at / "home" / "state"
    reset = [state / "index.jsonl"] if case.cold else []
    return Fixture(argv, at / "repo", at / "home", reset)


def sweep(
    binaries: dict[str, pathlib.Path],
    work: pathlib.Path,
    rounds: int,
    limit: float,
    only: str,
) -> dict[str, str]:
    """Time every case at growing sizes.

    Returns:
        The result text of each side.

    """
    out = dict.fromkeys(SIDES, "")
    for name, case in CASES.items():
        if not re.search(only, name):
            continue
        for n in (p for p in POWERS if p <= case.most):
            at = work / "fixture"
            # One state root per side: a run appends to its history, and the
            # sides must not read each other's.
            fixes = {side: prepare(case, n, at / side) for side in SIDES}
            slowest = 0.0
            for side in SIDES:
                slowest = max(slowest, sample(binaries[side], fixes[side])["ns/op"] / 1e9)
            turns = max(3, min(rounds, int(limit * 2 / max(slowest, 1e-3))))
            for turn in range(turns):
                for side in order(turn):
                    out[side] += line(f"{name}={n}", sample(binaries[side], fixes[side]))
            print(f"{name}={n}: {slowest:.3f} s, {turns} samples a side", flush=True)
            shutil.rmtree(at)
            if slowest > limit:
                break
    return out


# Profiles


def profiled(tree: pathlib.Path, work: pathlib.Path) -> pathlib.Path:
    """Build a revision with a profiler that starts before main.

    Returns:
        The binary.

    """
    source, overlay = work / "profiler.go", work / f"{tree.name}.json"
    source.write_text(PROFILER, encoding="utf-8")
    added = {str(tree / "cmd" / "gauntlet" / "zz_profiler.go"): str(source)}
    overlay.write_text(json.dumps({"Replace": added}), encoding="utf-8")
    binary = work / f"{tree.name}.profiled"
    build = ["go", "build", TAGS, "-trimpath", f"-overlay={overlay}", "-o", str(binary)]
    sh([*build, "./cmd/gauntlet"], tree, os.environ | {"CGO_ENABLED": "0"})
    return binary


def stacks(binary: pathlib.Path, profiles: list[pathlib.Path]) -> dict[str, float]:
    """Add up the samples of several profiles.

    Returns:
        CPU milliseconds a run for each stack, outermost function first.

    """
    show = ["go", "tool", "pprof", "-traces", "-unit=ms", str(binary), *map(str, profiles)]
    found: dict[str, float] = {}
    for block in sh(show, ROOT).split("-----------+")[1:]:
        rows = [text.split(None, 1) for text in block.splitlines()[1:] if text.strip()]
        if not rows or not (cost := re.fullmatch(r"([\d.]+)ms", rows[0][0])):
            continue
        frames = [rows[0][1], *(" ".join(row) for row in rows[1:])]
        stack = ";".join(f.removesuffix(" (inline)").replace(";", ",") for f in reversed(frames))
        found[stack] = found.get(stack, 0) + float(cost[1]) / len(profiles)
    return found


def pruned(found: dict[str, float]) -> dict[str, float]:
    """Fold the frames that cost next to nothing into their callers.

    Returns:
        The same total over fewer stacks.

    """
    under: dict[tuple[str, ...], float] = {}
    for stack, cost in found.items():
        frames = tuple(stack.split(";"))
        for depth in range(1, len(frames) + 1):
            under[frames[:depth]] = under.get(frames[:depth], 0) + cost
    least = sum(found.values()) * PROFILE_LEAST
    kept: dict[str, float] = {}
    for stack, cost in found.items():
        frames = tuple(stack.split(";"))
        while len(frames) > 1 and under[frames] < least:
            frames = frames[:-1]
        kept[";".join(frames)] = kept.get(";".join(frames), 0) + cost
    return kept


def profile(
    binaries: dict[str, pathlib.Path],
    work: pathlib.Path,
    rounds: int,
    only: str,
) -> dict[str, str]:
    """Sample every sweep case at one large size.

    Returns:
        Each side's folded stacks, the case in front.

    Raises:
        SystemExit: If every run ended before its profile was written.

    """
    out = dict.fromkeys(SIDES, "")
    for name, case in CASES.items():
        n = min(case.most, 10**6)
        if n == 1 or not re.search(only, name):
            continue
        for side in SIDES:
            at = work / "fixture"
            fix = prepare(case, n, at)
            # The first run also builds what the later ones find in place.
            window = min(sample(binaries[side], fix)["ns/op"] for _ in range(2)) * PROFILED
            kept = []
            for turn in range(rounds):
                path = at / f"{turn}.pprof"
                fix.extra = {"BENCH_WINDOW": f"{window:.0f}ns", "BENCH_PROFILE": str(path)}
                sample(binaries[side], fix)
                if path.stat().st_size:
                    kept.append(path)
            if not kept:
                msg = f"{side} {name}: no run lasted long enough to profile"
                raise SystemExit(msg)
            for stack, cost in sorted(pruned(stacks(binaries[side], kept)).items()):
                out[side] += f"{name}={n};{stack} {cost:.6g}\n"
            print(f"{side} {name}={n}: {len(kept)} profiles", flush=True)
            shutil.rmtree(at)
    return out


# Idle cost


@dataclasses.dataclass
class Counters:
    """What a process has done so far, summed over its threads."""

    switches: int = 0
    cpu_ns: int = 0
    reads: int = 0
    writes: int = 0
    written: int = 0


def counters(pid: int) -> Counters:
    """Read a process's counters.

    Returns:
        The totals up to now.

    """
    now = Counters()
    for task in pathlib.Path(f"/proc/{pid}/task").iterdir():
        status = (task / "status").read_text(encoding="utf-8")
        now.switches += sum(int(v) for v in re.findall(r"ctxt_switches:\s*(\d+)", status))
        now.cpu_ns += int((task / "schedstat").read_text(encoding="utf-8").split()[0])
    io = dict(
        entry.split(": ")
        for entry in pathlib.Path(f"/proc/{pid}/io").read_text(encoding="utf-8").splitlines()
    )
    now.reads, now.writes = int(io["syscr"]), int(io["syscw"])
    now.written = int(io["wchar"])
    return now


def idle_cases() -> dict[str, tuple[list[str], dict[str, str]]]:
    """Name the screens to leave alone.

    Returns:
        Each one's arguments and extra environment.

    """
    run = ["--once", "--reviews=sec", "--retries=0", "--seed=1", "--agents=stand-in"]
    return {
        "plain-run": (run, {}),
        "dashboard": ([*run, "--tui"], {}),
        "dashboard-still": ([*run, "--tui"], {"GAUNTLET_NO_ANIMATION": "1"}),
        "launcher": (["pick"], {}),
        "web": (["web", "--no-open", "--port=0"], {}),
    }


@contextlib.contextmanager
def terminal() -> Generator[int]:
    """Open a pseudo-terminal whose output is read and dropped.

    Yields:
        The side to hand a child.

    """
    main, child = pty.openpty()
    os.set_blocking(main, True)

    def drain() -> None:
        with contextlib.suppress(OSError):
            while os.read(main, 1 << 16):
                pass

    reader = threading.Thread(target=drain, daemon=True)
    reader.start()
    try:
        yield child
    finally:
        os.close(child)
        reader.join(5)
        os.close(main)


def watch(
    binary: pathlib.Path,
    at: pathlib.Path,
    name: str,
    settle: float,
    window: float,
) -> dict[str, float]:
    """Leave one screen alone for a window and count what it does.

    Returns:
        Rates per second.

    Raises:
        SystemExit: If the process ends before the window does.

    """
    argv, extra = idle_cases()[name]
    (at / "home").mkdir(parents=True)
    (at / "repo").mkdir()
    repository(at / "repo")
    if "--agents=stand-in" in argv:
        argv = [*argv, f"--agent-cmd={agent(at, 'exec sleep 3600')}"]
    with terminal() as tty, (at / "log").open("wb") as log:
        stdio = log if name in {"plain-run", "web"} else tty
        child = subprocess.Popen(
            [binary, *argv],
            cwd=at / "repo",
            env=environment(at / "home") | extra,
            stdin=tty,
            stdout=stdio,
            stderr=stdio,
            start_new_session=True,
        )
        try:
            time.sleep(settle)
            begin, first = time.monotonic(), counters(child.pid)
            time.sleep(window)
            took, last = time.monotonic() - begin, counters(child.pid)
            if child.poll() is not None:
                msg = f"{name} ended early with {child.returncode}"
                raise SystemExit(msg)
        finally:
            # On SIGTERM the run stops its own agent.
            with contextlib.suppress(ProcessLookupError):
                os.killpg(child.pid, signal.SIGTERM)
            try:
                child.wait(20)
            except subprocess.TimeoutExpired:
                os.killpg(child.pid, signal.SIGKILL)
                child.wait()
    return {
        "switches/s": (last.switches - first.switches) / took,
        "cpu-us/s": (last.cpu_ns - first.cpu_ns) / 1e3 / took,
        "reads/s": (last.reads - first.reads) / took,
        "writes/s": (last.writes - first.writes) / took,
        "written-B/s": (last.written - first.written) / took,
    }


def idle(
    binaries: dict[str, pathlib.Path],
    work: pathlib.Path,
    rounds: int,
    window: float,
) -> dict[str, str]:
    """Watch every screen of both revisions at the same time.

    Returns:
        The result text of each side.

    Raises:
        SystemExit: If a screen gives no result.

    """
    out = dict.fromkeys(SIDES, "")
    results: dict[tuple[str, str], dict[str, float]] = {}

    def one(side: str, name: str, at: pathlib.Path) -> None:
        results[side, name] = watch(binaries[side], at, name, 5, window)

    for turn in range(rounds):
        results.clear()
        threads = [
            threading.Thread(target=one, args=(side, name, work / f"idle{turn}" / side / name))
            for side in SIDES
            for name in idle_cases()
        ]
        for t in threads:
            t.start()
        for t in threads:
            t.join()
        for side in SIDES:
            for name in idle_cases():
                if (side, name) not in results:
                    msg = f"{side} {name} gave no result"
                    raise SystemExit(msg)
                out[side] += line(f"Idle/screen={name}", results[side, name])
        print(f"idle round {turn + 1} of {rounds}", flush=True)
    return out


def main() -> None:
    """Build both revisions, measure, and write one result file for each."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0] if __doc__ else "")
    parser.add_argument("what", choices=["micro", "sweep", "idle", "profile"])
    parser.add_argument("base")
    parser.add_argument("cand")
    parser.add_argument("--out", type=pathlib.Path, required=True)
    parser.add_argument("--rounds", type=int, default=10, help="samples of each side")
    parser.add_argument("--benchtime", default="100ms", help="micro: time for each benchmark")
    parser.add_argument("--limit", type=float, default=5, help="sweep: stop past this many seconds")
    parser.add_argument("--only", default="", help="sweep, profile: matching cases")
    parser.add_argument("--window", type=float, default=30, help="idle: seconds to watch")
    args = parser.parse_args()
    revisions = {
        side: sh(["git", "rev-parse", "--verify", f"{rev}^{{commit}}"], ROOT).strip()
        for side, rev in zip(SIDES, (args.base, args.cand), strict=True)
    }
    args.out.mkdir(parents=True, exist_ok=True)
    # A tmpfs, as /tmp often is, takes writes and flushes for free.
    scratch = pathlib.Path.home() / ".cache" / "gauntlet" / "bench"
    scratch.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=scratch) as tmp:
        work = pathlib.Path(tmp)
        trees = checkout(work, revisions)
        if args.what == "micro":
            out = micro(trees, args.rounds, args.benchtime)
        elif args.what == "profile":
            binaries = {side: profiled(tree, work) for side, tree in trees.items()}
            for side, text in profile(binaries, work, args.rounds, args.only).items():
                (args.out / f"profile.{side}.folded").write_text(text, encoding="utf-8")
            return
        else:
            for tree in trees.values():
                sh(["make", "--no-print-directory", "build"], tree)
            binaries = {side: tree / "gauntlet" for side, tree in trees.items()}
            if args.what == "sweep":
                out = sweep(binaries, work, args.rounds, args.limit, args.only)
                for side, binary in binaries.items():
                    out[side] += line("Binary", {"file-bytes": binary.stat().st_size})
            else:
                out = idle(binaries, work, args.rounds, args.window)
    for side in SIDES:
        path = args.out / f"{args.what}.{side}.txt"
        path.write_text(header(revisions[side]) + out[side], encoding="utf-8")
        print(path)


if __name__ == "__main__":
    main()
