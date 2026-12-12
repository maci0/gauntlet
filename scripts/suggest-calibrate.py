# Copyright (C) 2026 Marcel W. Wysocki
# SPDX-License-Identifier: AGPL-3.0-or-later

# /// script
# requires-python = "==3.11.16"
# dependencies = []
# ///
"""Score the file-signal suggester against what agents actually picked.

Past runs are the only labelled data this project has: a `--suggest` run
records the schedule its triage step produced, per directory. This replays
`--suggest-agent gauntlet` over those same directories and reports how much of
the agent's pick it reproduces (recall) and how much of its own proposal the
agent shared (precision).

The agent is a reference, not ground truth: it picks differently on different
days, and some of this suggester's rules (missing documentation, a review that
never changes anything here) are meant to diverge from it. Read the numbers as
movement between runs of this script, not as a grade.

    uv run --isolated scripts/suggest-calibrate.py            # build and score
    uv run --isolated scripts/suggest-calibrate.py --detail   # per directory, with misses
"""

import argparse
import concurrent.futures
import json
import os
import pathlib
import shutil
import subprocess

# A suggest run that scheduled nearly the whole catalog is a fallback, not a
# pick: the triage step failed and the run went ahead with everything.
# PICK_MAX is not a count the suggester or the agent is held to (the catalog
# holds more reviews than it, and the triage prompt says to include a review
# when unsure), so a directory over it must not vanish from the score
# silently: it is excluded from the headline numbers but named with its
# count, so a suggester regression on large-pick directories cannot pass by
# leaving the denominator.
PICK_MIN = 3
PICK_MAX = 30


def module_root() -> pathlib.Path:
    """Find the repository root by walking up for go.mod.

    Returns:
        The first parent directory containing a `go.mod` file.

    Raises:
        SystemExit: If no `go.mod` is found from this file's directory.

    """
    here = pathlib.Path(__file__).resolve()
    for d in here.parents:
        if (d / "go.mod").is_file():
            return d
    msg = f"cannot find the module root from {here}"
    raise SystemExit(msg)


def gauntlet_home() -> pathlib.Path:
    """Locate the run journal, honoring GAUNTLET_HOME when it is set.

    The same precedence and the same expansions as internal/gauntlethome:
    ~ and $VAR both expand, a value that is empty is the variable unset, and
    a path naming something that is not a directory is refused at startup by
    the CLI, so it is refused here too rather than read. Without the variable
    the root is the XDG state directory, and a tree the CLI has not yet moved
    from ~/.gauntlet is read where it is.

    Returns:
        The directory holding the run journal.

    Raises:
        SystemExit: If `GAUNTLET_HOME` names a path that is not a directory.

    """
    raw = os.environ.get("GAUNTLET_HOME")
    if raw is not None and raw.strip():
        path = pathlib.Path(os.path.expandvars(raw.strip())).expanduser()
        if path.exists() and not path.is_dir():
            msg = f"GAUNTLET_HOME {path}: not a directory"
            raise SystemExit(msg)
        return path
    home = pathlib.Path.home()
    xdg = pathlib.Path(os.environ.get("XDG_STATE_HOME", ""))
    root = (xdg if xdg.is_absolute() else home / ".local" / "state") / "gauntlet"
    legacy = home / ".gauntlet"
    if legacy.is_dir() and not legacy.is_symlink() and not os.path.lexists(root):
        return legacy
    return root


def run_picks(run: pathlib.Path) -> tuple[str, set[str]]:
    """Read one recorded run: its directory and the reviews it started in loop 1.

    Returns:
        The run's directory (empty when the journal names none) and the
        review names started in loop 1.

    """
    directory: str = ""
    loop = 0
    reviews: set[str] = set()
    # Streamed line by line: a long run's journal is the largest file this
    # script reads, and holding it whole (plus its splitlines copy) to walk
    # it once buys nothing.
    with run.open(encoding="utf-8", errors="replace") as journal:
        for entry in journal:
            try:
                event = json.loads(entry)
            except json.JSONDecodeError:
                continue
            # A journal line that is valid JSON but not an object (123,
            # "x", null) has no fields to read: skip it like an
            # undecodable line instead of crashing the whole scoring.
            if not isinstance(event, dict):
                continue
            match event.get("ev"):
                case "run_start":
                    # A journal is read, not trusted: a non-string `dir` is
                    # skipped rather than carried into the typed result.
                    picked_dir = event.get("dir")
                    if isinstance(picked_dir, str):
                        directory = picked_dir
                case "loop_start":
                    # Exact int only: True == 1 and 1.0 == 1 in Python, so a
                    # corrupt or foreign journal naming loop:true or 1.0
                    # would count its reviews as loop 1 picks and inflate
                    # the recall denominator for a loop never scored.
                    # type() rather than isinstance() keeps bool out (bool
                    # is an int subclass); the Go writer emits a JSON int.
                    picked_loop = event.get("loop", 0)
                    loop = picked_loop if type(picked_loop) is int else 0
                case "review_start" if loop == 1:
                    review = event.get("review")
                    if isinstance(review, str):
                        reviews.add(review)
    return directory, reviews


def agent_picks() -> dict[str, set[str]]:
    """Collect what the triage step scheduled, per directory, across recorded runs.

    Returns:
        A mapping from each directory to the reviews its triage step
        scheduled across recorded runs.

    Raises:
        SystemExit: If the run index is missing.

    """
    index = gauntlet_home() / "index.jsonl"
    if not index.is_file():
        msg = f"no runs to calibrate against: {index} is missing"
        raise SystemExit(msg)
    picks: dict[str, set[str]] = {}
    # Streamed like run_picks: the index is append-only across a machine's
    # whole history, so it only ever grows.
    with index.open(encoding="utf-8", errors="replace") as lines:
        for line in lines:
            try:
                summary = json.loads(line)
            except json.JSONDecodeError:
                continue
            if not isinstance(summary, dict):
                continue
            if not any(a in {"--suggest", "-s"} for a in summary.get("args") or []):
                continue
            # A non-string path cannot name a journal: skip the row rather
            # than crash the scoring on a corrupt index line.
            picked_path = summary.get("path", "")
            if not isinstance(picked_path, str):
                continue
            run = pathlib.Path(picked_path)
            if not run.is_file():
                continue
            directory, reviews = run_picks(run)
            add_pick(picks, directory, reviews)
    # The union over runs can itself pass the cap: a directory whose runs
    # each picked within it but whose merged picks exceed it is excluded
    # here, by the same report, rather than scoring over a denominator the
    # filter was meant to bound.
    for directory in [d for d, r in picks.items() if len(r) > PICK_MAX]:
        print(
            f"excluded {directory}: {len(picks[directory])} merged agent "
            f"picks, over PICK_MAX={PICK_MAX} (fallback-sized runs)",
        )
        del picks[directory]
    return picks


def add_pick(
    picks: dict[str, set[str]],
    directory: str,
    reviews: set[str],
) -> None:
    """Merge one run's picks into the per-directory union, reporting over-cap runs.

    A run over PICK_MAX is reported and not merged: it would otherwise
    drop out of every figure the caller prints with no line saying so,
    letting a suggester regression on large-pick directories pass by
    leaving the denominator.
    """
    if directory and PICK_MIN <= len(reviews) <= PICK_MAX:
        picks.setdefault(directory, set()).update(reviews)
    elif directory and len(reviews) > PICK_MAX:
        print(
            f"excluded {directory}: {len(reviews)} agent picks, "
            f"over PICK_MAX={PICK_MAX} (fallback-sized run)",
        )


def fast_picks(binary: pathlib.Path, directory: str) -> set[str]:
    """List what --suggest-agent gauntlet proposes for one directory today.

    Returns:
        The review names the suggester proposes for the directory.

    Raises:
        SystemExit: If the suggester run times out or exits nonzero.

    """
    # The binary writes UTF-8; text=True alone would decode with the locale
    # encoding, which under a C/POSIX locale is ASCII and raises on the first
    # non-ASCII review name instead of scoring it.
    # A run that failed proposed nothing, and an empty proposal set reads as a
    # complete miss: the directory keeps its place in the recall denominator
    # while nothing was actually compared. Refuse it instead of scoring it,
    # naming the tree and what the binary said. A timed-out run refuses the
    # same way: subprocess.TimeoutExpired carries no returncode, so without
    # this branch the kill propagates as an uncaught traceback naming the
    # harness instead of the tree, and no score is printed either way.
    try:
        proc = subprocess.run(
            [
                str(binary),
                "-C",
                directory,
                "--suggest",
                "--suggest-agent",
                "gauntlet",
                "--dry-run",
            ],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
            timeout=120,
        )
    except subprocess.TimeoutExpired:
        msg = f"--suggest-agent gauntlet timed out in {directory} after 120s: nothing was compared"
        raise SystemExit(msg) from None
    if proc.returncode != 0:
        said = proc.stderr.strip() or proc.stdout.strip() or "no output"
        msg = f"--suggest-agent gauntlet failed in {directory} (exit {proc.returncode}): {said}"
        raise SystemExit(msg)
    claimed, listed = parse_suggest_output(proc.stdout)
    # The header states how many reviews were picked; any other count
    # listed means the output was truncated or the format moved, and
    # scoring what survived reads a partial run as a complete miss (or a
    # complete agreement), while extra listed names score picks the
    # header never claimed. Refuse the run whole, the way a failed run
    # is refused above, naming the tree. A missing header is the format
    # move itself: None must refuse too, because len(listed) < None
    # cannot hold and a partial listing would score.
    if claimed is None or len(listed) != claimed:
        msg = (
            f"--suggest-agent gauntlet listed {len(listed)} of {claimed} "
            f"claimed reviews in {directory}: nothing was compared"
        )
        raise SystemExit(msg)
    return listed


def claimed_count(line: str) -> int | None:
    """Read the claimed pick count from one `--suggest` header line.

    Returns:
        The count after `suggests`, or None when the line is not a header
        or the count does not parse as a non-negative integer.

    """
    if " suggests " not in line or " of " not in line:
        return None
    parts = line.split()
    for i, word in enumerate(parts[:-1]):
        if word != "suggests":
            continue
        # int() alone accepts spellings the %d header never prints (1_0,
        # +5): read as a count of 10, 1_0 refuses a listing that printed
        # every pick, scoring nothing either way.
        token = parts[i + 1]
        if not token.isascii() or not token.isdigit():
            return None
        try:
            claimed = int(token)
        except ValueError:
            return None
        # A negative count is a format move, not a claim: len(listed) <
        # claimed can never hold for one, so the truncation check would
        # silently pass and score a partial listing as a complete miss.
        return claimed if claimed >= 0 else None
    return None


def parse_suggest_output(stdout: str) -> tuple[int | None, set[str]]:
    """Split one `--suggest` listing into its claimed count and review names.

    Returns:
        The claimed count from the header line (None when absent or
        unparsable) and the review names the listing named.

    """
    claimed: int | None = None
    listed: set[str] = set()
    for line in stdout.splitlines():
        # Only the first header counts: the writer prints one unindented
        # header (modes.go prints "%s suggests %d of %d reviews") and every
        # later line is a pick whose reason is free text, so a reason
        # carrying " suggests <n> of " must not overwrite the count and
        # let a truncated listing pass len(listed) < claimed. Indented
        # lines are picks, never headers.
        if claimed is None and not line.startswith("  "):
            claimed = claimed_count(line)
        if line.startswith("  ") and "-review" in line:
            listed.add(line.strip().split()[0])
    return claimed, listed


def main() -> None:
    """Build the binary, replay the suggester, and print recall and precision.

    Raises:
        SystemExit: If `make` is not on PATH, the build or scoring run
            fails, or no `--suggest` runs are recorded.

    """
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument(
        "--detail",
        action="store_true",
        help="print each directory and what was missed",
    )
    args = ap.parse_args()

    root = module_root()
    binary = root / ".scratch" / "gauntlet-calibrate"
    binary.parent.mkdir(parents=True, exist_ok=True)
    make = shutil.which("make")
    if make is None:
        msg = "make is not on PATH"
        raise SystemExit(msg)
    # `make build` is the only build of this binary the project maintains, and
    # it owns the tag set, the ldflags, and the environment the go build needs
    # (CGO_ENABLED, GOWORK, GOTOOLCHAIN, -mod=readonly). Spelling the go build
    # out here instead left this scoring a binary no release would ever ship:
    # the Makefile's default TAGS is sqlite, and this one had no tags at all,
    # so a number produced against the wrong flavor of the same source was
    # being compared to the previous run's. `make build` writes ./gauntlet;
    # move it rather than building a second copy of the tree.
    subprocess.run(
        [make, "--no-print-directory", "build"],
        cwd=root,
        check=True,
    )
    shutil.move(root / "gauntlet", binary)

    # Each directory's replay is an independent subprocess run of the
    # suggester against a different tree, so the directories score in
    # parallel: the wall time is the slowest replay times the ceiling on
    # concurrency, not the sum over every recorded directory. The pool
    # yields in submission order, so scores and the --detail rows stay in
    # the sorted-directory order the sequential loop printed, and a
    # SystemExit fast_picks raises in a worker is re-raised here on the
    # main thread when its result is read.
    picks_by_dir = sorted(agent_picks().items())
    # One stat per directory: two is_dir() passes re-stat every recorded
    # directory to partition it.
    skipped: list[tuple[str, set[str]]] = []
    live: list[tuple[str, set[str]]] = []
    for d, p in picks_by_dir:
        (live if pathlib.Path(d).is_dir() else skipped).append((d, p))

    def score_one(item: tuple[str, set[str]]) -> tuple[int, int, int, list[str]]:
        directory, picked = item
        proposed = fast_picks(binary, directory)
        return (
            len(picked),
            len(proposed),
            len(picked & proposed),
            sorted(picked - proposed),
        )

    scores: list[tuple[int, int, int, list[str]]] = []
    if live:
        with concurrent.futures.ThreadPoolExecutor(
            max_workers=min(8, len(live)),
        ) as pool:
            scores = list(pool.map(score_one, live))
    for (directory, _picked), (picked_n, proposed_n, shared, missed) in zip(
        live,
        scores,
        strict=True,
    ):
        if args.detail:
            # Precision is undefined in a directory the suggester proposed
            # nothing in, not zero: 0.00 there reads as "everything proposed
            # was wrong" when nothing was proposed at all. The pooled line
            # below says n/a for the same case. A separate name from the
            # pooled `precision` below, which is a ratio: this is the cell
            # this row prints.
            precision_txt = "n/a" if proposed_n == 0 else f"{shared / proposed_n:.2f}"
            # Recall is undefined where the agent picked nothing, not
            # zero, for the same reason precision is n/a above: 0.00
            # claims a complete miss of picks that never existed.
            # agent_picks filters such directories out today, but the
            # division must not depend on that filter staying.
            recall_txt = "n/a" if picked_n == 0 else f"{shared / picked_n:.2f}"
            print(
                f"{pathlib.Path(directory).name:<16} "
                f"agent={picked_n:>3} fast={proposed_n:>3} "
                f"recall={recall_txt} "
                f"precision={precision_txt}",
            )
            print(f"   missed: {missed}")
    if skipped:
        print(
            f"skipped {len(skipped)} recorded directories no longer on disk: "
            f"{[d for d, _ in skipped]}",
        )
    if not scores:
        msg = "no --suggest runs recorded yet: nothing to calibrate against"
        raise SystemExit(msg)

    # The headline numbers are the pooled counts, not the mean of the
    # per-directory ratios. A directory the agent picked three reviews in and
    # one it picked thirty in are both one directory, so the unweighted mean
    # lets the small one move the score as much as the large one and reports a
    # number no pick actually contributed to. Pooling is also what the two
    # names mean: recall is how much of everything the agent picked came
    # back, precision how much of everything proposed was shared.
    picked_total = sum(p for p, _, _, _ in scores)
    shared_total = sum(s for _, _, s, _ in scores)
    proposed_total = sum(f for _, f, _, _ in scores)
    # agent_picks keeps only directories with PICK_MIN..PICK_MAX picks, so a
    # non-empty scores list has picked_total > 0 today; guard the division
    # anyway, the way precision below is guarded, so a future loosening of
    # that filter cannot turn this into a ZeroDivisionError.
    recall = shared_total / picked_total if picked_total else 0.0
    # Per-directory means divide by the directories they average over, not
    # by the subset that proposed something: a directory where the suggester
    # proposed nothing has recall 0 (it shared nothing of what the agent
    # picked), and dropping it from the recall mean lets that directory's
    # emptiness raise the reported mean. Precision stays undefined there,
    # so its mean averages only the directories that did propose, the way
    # the per-directory line above prints n/a. A directory with no picks
    # (impossible under agent_picks' filter today) has no recall either, so
    # it is excluded from the recall mean on the same terms.
    recall_dirs = [(s / p) for p, _, s, _ in scores if p > 0]
    precision_dirs = [(s / f) for _, f, s, _ in scores if f > 0]
    if proposed_total:
        precision = shared_total / proposed_total
        f1 = 2 * recall * precision / (recall + precision) if recall + precision else 0.0
        macro = (
            sum(recall_dirs) / len(recall_dirs) if recall_dirs else 0.0,
            sum(precision_dirs) / len(precision_dirs) if precision_dirs else 0.0,
        )
        print(
            f"{len(scores)} directories: recall={recall:.2f} "
            f"precision={precision:.2f} f1={f1:.2f}  (pooled over every pick; "
            f"per-directory means recall={macro[0]:.2f} precision={macro[1]:.2f})",
        )
    else:
        # Nothing was proposed anywhere, so no proposal was shared: precision
        # and f1 are undefined rather than zero.
        print(
            f"{len(scores)} directories: recall={recall:.2f} "
            f"precision=n/a f1=n/a  (nothing proposed in any directory)",
        )


if __name__ == "__main__":
    main()
