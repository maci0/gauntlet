# gauntlet design

The Go implementation of gauntlet: run 74 specialized review prompts through installed
AI coding agents, which apply fixes directly to the working tree.

Reviews run sequentially in place, in parallel lane worktrees with serialized
merges, or in an isolated worktree that publishes a linear PR stack. Structured
events drive the dashboard, plain reporter, and run journal. Self-update and
hot reload let a long-running loop adopt a new binary at a review boundary.
See [CLI.md](CLI.md) for flags and [RUNS.md](RUNS.md) for operating guidance.

## Goals

1. Consistent review semantics across execution modes: composed prompts,
   injected rules, containment, and exit codes.
2. Parallel where it is safe: across directories always, and inside one
   directory only with isolated lane worktrees and a merge step.
3. A dashboard that reads like an instrument, not a log tail.
4. Fast: sub-100ms to first useful output, no measurable runner overhead
   against agent wall time.
5. One binary that can update and reload itself.

## Non-goals

- Restricting agent reads, network access, or resource usage. The default
  kernel sandbox confines filesystem writes; hostile repositories still need
  a container for confidentiality and stronger isolation.
- Reimplementing agent CLIs. The runner is a scheduler and a screen.

## Package layout

| Package | Responsibility |
|---|---|
| `cmd/gauntlet` | flags, mode dispatch, preflights, help, and exit codes; the composition root |
| `cmd/sbom` | release-time CycloneDX inventory command |
| `internal/agent` | built-in and custom agent definitions, executable inventory, command construction, usage counters, and output protocol |
| `internal/prompt` | embedded prompts, project discovery, sets, composition, and fingerprints |
| `internal/evidence` | file-signal review suggestions from the tree, changelog, and run history |
| `internal/normalize` | output classification, deduplication, sanitization, home redaction, and clipping |
| `internal/gitx` | hardened git invocation, snapshots, status, line stats, branches, worktrees, and trailer cleanup |
| `internal/ghx` | bounded, argv-only GitHub PR lookup and creation through `gh` |
| `internal/runx` | child process groups, cancellation, bounded output and pipe waits, and absolute-only PATH resolution |
| `internal/runner` | scheduling, attempts, lanes, stacking, locks, commits, conflicts, sandboxing, events, and usage limits |
| `internal/journal` | JSONL journals, derived index, retention quarantine, restore, and history inspection |
| `internal/gauntlethome` | state-root resolution, the one-rename move of a pre-XDG `~/.gauntlet` tree, path expansion, atomic writes, directory sync, and stale-temp cleanup |
| `internal/streamjson` | envelope-agnostic parsing of machine-readable agent output |
| `internal/telemetry` | the loopback Prometheus scrape endpoint and OTLP/HTTP JSON export of spans and metrics from the event stream, and the W3C trace context each review agent inherits ([TOKEN_TELEMETRY.md](TOKEN_TELEMETRY.md#metrics-and-spans)) |
| `internal/ui` | dashboard and `pick` launcher |
| `internal/termbg` | keeps Bubble Tea from asking the terminal for its background color as the process starts, which held every command up to five seconds on a terminal that does not answer, and takes the answer out of the keys once a screen has asked |
| `internal/report` | plain event reporter, summaries, catalog columns, and terminal color policy |
| `internal/selfupdate` | release checks, verified download, atomic replacement, reload detection, and handoff |
| `internal/sbom` | release inventory from binary build info and module licenses |
| `internal/humanize` | duration and count parsing and formatting |
| `internal/envx` | shared interpretation of boolean environment variables |
| `internal/fuzzy` | NFC normalization, case folding, accent-insensitive search folding, name suggestions, and collation |
| `internal/safefile` | guarded reads and appends: `O_NOFOLLOW`, regular-file checks, and nonblocking open to reject planted FIFOs, and the directory sync that records a create or rename |
| `internal/contracttest` | test-only surface assertion shared by the contract snapshots; no production importers |

`site/public` is a static project site, outside the Go build. Its inline CSS
shares the dashboard palette; `_headers` supplies its security policy and
`site/wrangler.jsonc` its deployment configuration. `cmd/gauntlet/site_test.go`
checks markup and color contrast, and `cmd/gauntlet/siteassets_test.go` checks
what a deploy publishes: every copy under `site/public` is byte-identical to
the asset it comes from, the screenshot's declared size is the PNG's own, and
every asset has a cache block in `_headers`. The deploy itself runs through
`make site-deploy` (and `make site-check` for a dry run), which fetches the
pinned wrangler (`WRANGLER_VERSION`) with `npx` and names the config by
absolute path, because the assets directory is relative to the config file:
an unpinned `wrangler deploy` from whatever directory made the published
bytes depend on the operator rather than on a version this tree chose.

The dependency graph is acyclic. `cmd/gauntlet` may compose any internal
package; no internal package imports `ui`. `TestInternalImportGraph` in
`cmd/gauntlet/layout_test.go` pins the following edges, including test imports:

| Package | Internal dependencies |
|---|---|
| `agent` | `fuzzy`, `gauntlethome`, `normalize`, `runx`, `safefile` |
| `evidence` | `fuzzy`, `gitx`, `journal`, `prompt` |
| `gauntlethome` | `safefile` |
| `ghx` | `runx` |
| `gitx` | `runx`, `safefile` |
| `journal` | `gauntlethome`, `humanize`, `safefile` |
| `contracttest` | (none; test-only surface assertion shared by the two contract snapshots) |
| `normalize` | `fuzzy` (test only) |
| `prompt` | `contracttest` (test only), `fuzzy`, `gitx`, `humanize`, `normalize`, `safefile` |
| `report` | `agent` (test only), `envx`, `fuzzy`, `humanize`, `normalize`, `prompt`, `runner` |
| `runner` | `agent`, `evidence`, `fuzzy`, `gauntlethome`, `ghx`, `gitx`, `humanize`, `normalize`, `prompt`, `runx`, `streamjson` |
| `selfupdate` | `gauntlethome`, `runx`, `safefile` |
| `sbom` | `runx` |
| `telemetry` | `humanize` (test only), `normalize`, `runner` |
| `ui` | `agent` (test only), `envx`, `fuzzy`, `humanize`, `normalize`, `prompt` (test only), `runner` |

The remaining packages have no internal dependencies. Shared process, display,
path, and file-open helpers keep their safety rules consistent across callers.
The picker receives the built-in suggester name through `PickConfig` rather
than importing `evidence`. The dashboard reads review sets from runner snapshots.
UI tests use `agent` and `prompt` to configure real runners.

## External dependencies

Eight direct modules, with import sites constrained by tests:

| Module | Why it exists | Contained by |
|---|---|---|
| `charmbracelet/bubbletea` | dashboard event loop | imported by `internal/ui` only |
| `charmbracelet/lipgloss` | dashboard styling and adaptive color pairs | imported by `internal/ui` only |
| `muesli/termenv` | color-profile control for `--no-color`; lipgloss v1's profile API takes a termenv profile, so setting it means importing the type. The light or dark guess before the terminal answers | `internal/ui` only |
| `maci0/toktop` | transcript token counts for agents that print none | `usage_toktop.go` in `internal/runner` and `transcript_toktop.go` in `cmd/gauntlet` only; build tag `-tags notoktop` drops both |
| `rivo/uniseg` | grapheme-cluster width, truncation, and segmentation so CJK and emoji remain intact and aligned | display paths in `internal/ui`, the plain reporter in `internal/report`, text truncation in `internal/normalize` (the prompt append cap composes through it), and the cell widths the CLI tests measure in `cmd/gauntlet` |
| `golang.org/x/text` | NFC normalization under fuzzy matching, the picker's filter, git ref and branch slugs, and the journal's directory match across normalization forms. Prompt names and the file-signal suggester compose through `internal/fuzzy` rather than importing it themselves; their tests still import it to build the decomposed spellings they assert against | `internal/agent` (test only), `internal/evidence`, `internal/fuzzy`, `internal/gitx`, `internal/journal`, `internal/prompt`, `internal/runner` |
| `golang.org/x/sys` | Landlock syscalls and ABI constants for filesystem write confinement; the macOS memory-pressure sysctl for timed settings; the bounded wait for the rest of a terminal's answer | `internal/runner`, `internal/termbg` |
| `golang.org/x/term` | terminal detection and size before the TUI starts | `cmd/gauntlet` only |

No direct module is imported outside the column above, and no module is
imported without a row: `TestDirectModuleImportSites` and
`TestDesignDocumentsLinkedModules` hold both halves. The tables below are
the rest of what a release links in, none of it adopted and none of it
imported by name here. `TestLinkedModuleLicenses` reads the LICENSE file of
every row, so an upgrade that changes a license fails before it ships.

| Module | Why it links | Reached through |
|---|---|---|
| `charmbracelet/colorprofile` | maps a terminal profile onto lipgloss's renderer | `lipgloss`, `termenv` |
| `charmbracelet/x/ansi` | ANSI and SGR parsing for the styled dashboard output | `lipgloss`, `bubbletea` |
| `charmbracelet/x/cellbuf` | screen buffer and damage tracking behind `bubbletea`'s renderer | `bubbletea` |
| `charmbracelet/x/term` | terminal queries and raw-mode handling for the TUI | `bubbletea`, `colorprofile`, `x/cellbuf` |
| `aymanbagabas/go-osc52/v2` | writes the OSC 52 clipboard sequence termenv emits | `termenv` |
| `lucasb-eyer/go-colorful` | color-space conversion for lipgloss's adaptive pairs | `lipgloss` |
| `mattn/go-runewidth` | column width for the dashboard's tables | `bubbletea` |
| `mattn/go-isatty` | is-this-a-terminal checks behind the raw-mode switch | `termenv` |
| `muesli/ansi` | ANSI writer the standard renderer emits its updates through | `bubbletea` |
| `muesli/cancelreader` | interruptible reads so a repaint never eats a keystroke | `bubbletea` |
| `xo/terminfo` | terminal capability database behind colorprofile's profiles | `charmbracelet/colorprofile` |
| `klauspost/compress` | zstd decoder for dsh concatenated session logs | `toktop/agentusage`; `-tags notoktop` drops it |
| `modernc.org/sqlite` | crush/opencode keep counters in databases, not transcripts | `toktop`; `TAGS=` builds drop it; pure Go, so `CGO_ENABLED=0` cross-compilation is unaffected |
| `modernc.org/libc` | the cgo-free libc the pure-Go SQLite driver is built on | `modernc.org/sqlite` |
| `modernc.org/memory` | the allocator `libc` hands out | `modernc.org/libc` |
| `modernc.org/mathutil` | bit helpers for the big-integer arithmetic in `libc` | `modernc.org/libc` |
| `remyoudompheng/bigfft` | the transform behind the arbitrary-precision math in `libc` | `modernc.org/mathutil` |
| `ncruces/go-strftime` | the strftime the pure-Go `libc` provides itself where it cannot call the platform's C library, so the darwin build links it | `modernc.org/libc` |
| `dustin/go-humanize` | byte and time formatting inside the cgo-free libc | `modernc.org/libc`; `TAGS=` builds drop it |
| `google/uuid` | identifiers the cgo-free libc generates | `modernc.org/libc`; `TAGS=` builds drop it |

`go.mod` also requires `erikgeiser/coninput` and `mattn/go-localereader`, and
no shipped build links them: both are imported by bubbletea's
`key_windows.go`, and no release target is Windows. `go mod tidy` resolves
imports for every build configuration, including GOOS=windows, so a POSIX-only
release keeps two requires and compiles neither. They stay pinned and hashed
in `go.sum`, and no package in a released binary comes from them. The
inventory is the union over the platforms a release ships, not over the host
that reads it: `ncruces/go-strftime` links in the darwin build and not in the
Linux one, so `cmd/gauntlet/deps_test.go` resolves every target the dist
target publishes, and a row for either platform is never read as stale on the
other.

What the hand-rolled packages replace: `humanize`, `streamjson`, and `fuzzy`
exist because a general library for each would cost more in weight and
supply-chain surface than the few hundred lines they stand in for.

Supply-chain posture, and what any new dependency inherits as obligations:

- Every module is pinned to an exact version and verified against `go.sum`
  at build time. GitHub Actions are pinned by commit SHA, not tag.
  Runner images are pinned (`ubuntu-24.04`, `macos-15`), not `-latest`.
- Each release ships `checksums.txt` (the contract `gauntlet update` verifies
  downloads against), `sbom.json`, and `LICENSE`. The first two are what a
  consumer verifies the download against and what a scanner reads; the third
  is the text of the grant the binaries are offered under, which the AGPL
  asks a distributed work to carry and which a consumer who installed the
  binary alone has nowhere else to read. It is a copy of this repository's
  `LICENSE`, made by `make artifacts` and outside `checksums.txt` and the
  attestations, which cover the binaries.
- `sbom.json` is a CycloneDX 1.5 inventory of the
  modules the released binaries link, each with its `go.sum` hash and the
  SPDX identifier of every license its license file carries (that of
  `klauspost/compress` adds Apache-2.0 for `gzhttp`, which no build links),
  under a subject component that carries this repository's
  (`AGPL-3.0-or-later`) and the released version. It is generated by `cmd/sbom`
  with the standard library alone, from the build info already inside each
  binary and the grant files in the module cache the build just filled, so
  the artifact describing the dependency surface adds nothing to it. The
  serial number is derived from the contents rather than drawn at random, so
  a rebuild produces the same document. A module whose license is not
  resolved, or whose `go.sum` hash the binary did not record, is named
  rather than guessed at or silently carried without its hash, and `cmd/sbom`
  fails the run before writing the document: `make artifacts` and the
  release that calls it stop, so no release ships an inventory that says
  nothing about the terms of a module it links, or lists a component a
  scanner has no hash to check it against. The hash half is what the
  `go:go.sum` property exists for: `buildinfo` records no hash for a
  module reached through a local-path or directory `replace`, so that is
  the case the check refuses.
- Every release also publishes a build-provenance attestation per entry in
  `checksums.txt`: the binaries and `sbom.json`, whose hash `make artifacts`
  appends after generating it (`actions/attest-build-provenance`, pinned by
  commit SHA). A consumer can check with `gh attestation verify`
  which workflow and commit built what they downloaded, inventory included.
  `gauntlet update` does not read it, which is R2 in `docs/THREAT_MODEL.md`.
- `go mod tidy -diff` runs as part of `make check`: a module left behind by
  a replacement is still downloaded and still hashed on every build, and
  nothing else notices one.
- A scheduled `govulncheck` job, plus one on every change to an input the
  scan reads: `go.mod`, `go.sum`, and the Go source, because reachability of
  a vulnerable symbol is decided by the calls the tree makes. It reports
  vulnerabilities reachable from this code; dependabot owns version
  bumps, the scan owns advisories. Dependabot groups minor and patch bumps
  into one pull request and leaves a major version in its own, for the
  modules and for the actions alike, so neither pass is ever riding along
  with a routine bump. Tool versions inside `run:` steps are maintained
  separately, by hand: dependabot sees no `run:` step, and the `uvx`/`npx`/
  `go run` fetches have no manifest of their own for it to read (no Python
  or npm project dependencies exist to track). The Makefile owns their pins
  (exact versions, fetched from the index each recipe names); workflow
  steps that repeat a pin are checked against it, and
  `TestRunStepToolPinsStayExact` holds every fetch site unnamed in the
  Makefile register to the same exactness, so a new floating fetch fails
  the suite until it is pinned in one change.
- Licenses of every linked module are MIT or BSD-3-Clause, compatible with
  this repo's AGPL-3.0-or-later. `TestLinkedModuleLicenses` reads the grant
  of every module a shipped build links, transitive ones included, so a
  version bump that changes a license fails the suite. It reads it from
  `sbom.LicenseFileNames()`, the same names the inventory reads, so a grant
  filed under a name this gate did not know passed here and stopped the
  release instead.
- One third-party package is fetched and executed without being linked, so
  it is in no module table and in no `sbom.json`: naming `dsh` with no
  launcher on `PATH` runs `bunx` against `agent.DshNpmPackage`, an exact
  version of the npm package the registry serves, with `--ignore-scripts`
  and `agent.DshNpmContentAgeFlag` ahead of the spec so no install-time
  lifecycle script runs at fetch time and no version younger than a day
  executes. The version is pinned in
  the source rather than resolved at fetch time, and the same constant is
  what `gauntlet doctor` prints, so there is one spelling of it; a `dsh:<model>`
  pin runs that argv as `--dump-config` before the review. What is not
  verified is the publisher, which is R5 in `docs/THREAT_MODEL.md`.
- `webassets/win2kcss/` holds `tokens.css`, `core.css` and `LICENSE` (MIT) from
  the win2kcss 0.11.0 release, unchanged and all embedded, so the binary carries
  the grant. To update, copy the three files from a release and set their
  digests in `TestWin2kcssIsTheReleasedCopy`.
- Vendored third-party code not linked as a module: `webassets/logos.js`
  embeds SVG text from `@lobehub/icons-static-svg` 1.107.0 under MIT; the
  copyright and permission notice travels in that file's header, so a
  redistributed binary carries the grant with the code it covers. No
  NOTICE file is shipped for it: the header is the only copy a consumer
  of the binary alone can reach, which is why it is there rather than in
  this table or in `sbom.json` (which inventories linked modules only).
- The sqlite driver tracks upstream SQLite closely; when auditing, read the
  `SQLITE_VERSION` constant in its `lib/sqlite.go`. Gauntlet only runs
  self-constructed queries against agent-owned database files, never SQL
  from untrusted input.
- Major-version dependency upgrades require a dedicated migration and checks
  against the APIs this tree uses.

## Concurrency model

Two agents editing one working tree corrupt each other's work: one rewrites a
file the other is mid-way through fixing, one's verification run sees the
other's half-applied change, and neither diff is attributable afterwards. So
the unit of safe parallelism is **the directory**, not the agent.

```
--dirs ~/a,~/b,~/c
    ┌─ worker(~/a) ─ lock ─ sequential loop over reviews ─┐
    ├─ worker(~/b) ─ lock ─ sequential loop over reviews ─┼─► events
    └─ worker(~/c) ─ lock ─ sequential loop over reviews ─┘
```

- One worker per target directory, each with its own `.gauntlet.lock`, git
  baseline, review queue, and lane of the event stream. This is where the
  parallelism lives; runs targeting the same tree are refused by the lock.
- Inside one directory, reviews run **one at a time** by default, editing the
  working tree in place.
- `--jobs N` (N > 1) turns on **isolated parallel reviews**, described below.
- `--split REVIEW=N` (needs `--jobs N` or more) runs each pass of a review
  as N lane copies at once, each scoped by `--paths` to one part of a
  tree cut into N similar-sized parts at loop start, so the copies edit
  disjoint files. A set name splits each review in the set, and only
  source files are divided. It is refused with `--paths` and with
  `--stacked-prs`.
- `--stacked-prs` turns on an **isolated sequential stack**, described below.
- A review that fails to launch or exits non-zero is retried on the same
  agent (`--retries`, default 2), then on further agents until the pool is
  exhausted. Timeouts are not retried. Each retry starts from the files
  the failed attempt launched from: an isolated review resets its worktree
  to the base commit, an in-place review restores a snapshot of the working
  tree (including the user's uncommitted files), the index, and a merge in
  progress, taken as the attempt launched, after any wait for an agent or a
  pause. The restore also undoes what anyone else wrote or committed since
  then: the log names the tree and the commit that still hold it.
  A missing snapshot or failed restoration blocks both retries and agent
  fallback rather than applying another attempt to unknown state. So does an
  in-place checkout that is on another branch by then: the user can be at work
  there.
  The run's budgets, the failed attempt's tokens included, are checked before
  retry or fallback and again after backoff, before restoring the tree for
  another attempt.
- Cancellation is a `context.Context` per review, plus process-group kill
  (SIGTERM, then SIGKILL after 10s).
- One event bus fans out to a buffered channel per subscriber: the logger,
  the journal, and the TUI. Output, live usage ticks, and the start and end of
  a commit or conflict step may be dropped when a subscriber's buffer is full;
  all other events block until delivered, so subscribers must keep draining
  until the bus closes.
- The event bus carries an injectable clock (`Bus.SetClock`) and backoff wait
  (`Bus.SetSleep`). Production derives elapsed time from a monotonic source, so
  wall-clock corrections cannot extend or expire `--runtime`. Event stamps,
  scheduling, stats sampling, display, checkpoints, reload handoffs, agent
  probes, cache sweeps, and the suggester's absolute churn cutoff use that
  clock. Tests can replace it and the wait without sleeping in real time.
  The effective seed is resolved once by `runner.SeedOrClock`, shared by
  suggestion and scheduling, recorded in the journal, and carried on reload.
  Shuffles, agent choices, and backoff jitter use keyed draws rather than a
  shared random stream. Lane assignment is deterministic; concurrent event
  arrival and merge completion order are not. Review events carry the review
  and 1-based lane number, and results print in review-name order. Git runs
  with `LC_ALL=C` to keep its diagnostics independent of the operator's locale.
  `internal/runner/seed_test.go` checks seeded replay.

### Isolated parallel reviews (`--jobs N`)

Concurrent agents in one working tree corrupt each other, so the runner does
not allow it. Parallelism inside a directory is granted only with isolation:
N persistent lane worktrees receive fixed portions of the schedule up front.
Each review still gets its own branch; the lane directory stays put so later
reviews in that lane can reuse the agent's prompt cache (see below).

```
baseline commit
   ├── git worktree add  lane-0   .gauntlet/worktrees/<run>-l1-lane-0
   ├── git worktree add  lane-1   .gauntlet/worktrees/<run>-l1-lane-1
   └── git worktree add  lane-2   .gauntlet/worktrees/<run>-l1-lane-2
         N agents run concurrently, each in a stable checkout
         scheduled review i runs in lane i%N
   ↓
   one runner-authored commit per review
   ↓
   serialized merge --squash into the landing branch
   ↓
   the lane advances to the new tip and starts the next review
```

Rules the runner enforces:

1. **Git required, tree clean of tracked changes.** A branch is cut from a
   commit, so uncommitted edits to files git knows about would be invisible
   to every review and then collide with the merges. Untracked files do not
   block the run. The runner returns `ErrDirtyTree`; the CLI may offer to
   commit first rather than only naming the error. With `--jobs-target`,
   the target's commits supply the baseline and the launch tree may be dirty.
2. **N persistent lane worktrees**, under `.gauntlet/worktrees/`, added to
   `.git/info/exclude` so the checkouts never appear as untracked files.
   The loop's schedule is split across the lanes when it is built: review `i`
   of the schedule runs in lane `i%N`, so which lane a review lands in (and
   therefore its branch name and worktree path) is a function of the seed
   rather than of which lane's goroutine the OS scheduler woke first. Each
   review still gets its own branch; a lane that finishes one starts the
   next one assigned to it, from the current tip. A lane with one slow
   review cannot take the tail of another lane's list. **Loops overlap**: a
   lane that has run its share of one loop opens the next and carries on, so
   no lane idles until the slowest one is done. A loop starts when the first
   lane takes a review from it and ends when its last review has a result,
   and loops end in order, because every lane runs its share of a loop before
   its share of the next. A review never runs twice at once across loops: a
   lane whose next review is still running in an earlier loop waits for that
   pass. That wait is what bounds how far a fast lane runs ahead of a slow
   review. The lanes are created once per run (`runLanes`,
   `internal/runner/rolling.go`). A live control can add, pause, or drain one
   (`coordinateLanes`, `internal/runner/workers.go`); from then on any lane
   takes the next review. A hot reload or a resume hands over the oldest
   unfinished loop's queue only, so reviews that ran ahead in later loops run
   again.
3. **The runner commits, not the agent.** Agents remain forbidden to run git
   (unchanged containment). After a review, the runner stages and commits its
   worktree in one commit. Nothing to commit means nothing merged. Only edits
   on top of the review's base are certain to be its work, so if HEAD or the
   review's branch has other commits, none of it lands or is published: it
   stays on a branch under `gauntlet/` for a human, and the review fails.
   The same holds for a review with work no commit of the checkout can take, a
   path git cannot add or an edit inside a submodule: the rest is on that
   branch, and the checkout's files stay in a directory the error names
   (`Worktree.SetAside`) until a later run sweeps it. What an agent did to the
   checkout's own git files is undone once it ends (`Worktree.Repair`,
   `internal/gitx/worktree.go`): a `.git` it removed or replaced, a lock, an
   unfinished rebase. A checkout it replaced with a link is dropped, and the
   review fails. While it runs,
   `GIT_CEILING_DIRECTORIES` keeps git, the agent's and the runner's, from
   finding the user's repository around a checkout without one.
4. **Merges are serialized** in completion order. By default they land in
   the launch checkout, and only while it is on the branch the run started on
   (`strayed`, `internal/runner/loop.go`): a squash onto another branch would
   carry the run's whole branch there. That checkout is only fast-forwarded to
   a merge made outside it (git 2.38 or later): a conflict never shows in the
   user's files, and a file git ignores or was told to take for unchanged is
   not overwritten. With `--jobs-target`, Git squashes in
   a detached scratch checkout of the target tip. The local branch moves to
   the result only when no checkout, the launch one or a linked worktree, is on
   it or in a rebase of it, and the branch is still an ancestor of the landed
   commit; otherwise the result waits on `refs/gauntlet/jobs-target/<branch>`.
   A checkout that is on the branch keeps its HEAD, index, and files. A
   concurrent ref change that the landed commit does not contain leaves the
   local branch unmoved. A conflicting merge goes to the conflict step (below)
   and, if that does not land it, is aborted with its branch kept, named after
   the review, so the work can be inspected or merged by hand. Conflicts are
   reported as their own outcome in the summary and the journal, never silently
   dropped. The lock covers git, not the reporting: the merge step holds its log
   lines back and publishes them once the lock is free, because a log line is a
   blocking publish and a stalled subscriber would otherwise park every lane.
5. **Cleanup on the way out**: lane worktrees and git's records of them
   removed, merged review branches deleted. Unmerged branches survive on
   purpose. The runner deletes the records itself and turns automatic `gc` off
   in its own git calls: `git worktree prune`, `git worktree remove`, and the
   prune in a `gc` delete whatever is behind a link in `.git/worktrees`, where
   an agent confined to its checkout and `.git` can plant one.
   A run also sweeps the worktree root at startup, while it holds the run
   lock for that directory: the lane checkouts are full copies of the tree,
   and a run killed before this step skipped its own, which
   `CleanWorktreeRoot`'s `os.Remove` then refuses to clear.
6. Per-review line stats come from the review's own commit, so they stay
   exact under parallelism (unlike a shared-tree diff, which cannot be
   attributed).
7. The loop-end steps (the `--commit`/`--push` commit step and the
   `--merge-into` merge) run when a loop ends, holding the merge lock: lanes
   keep reviewing, and their landings wait until the step is done, so it
   sees a launch checkout nothing else is writing. Pinned runs skip that
   launch-checkout step. With `--push` they publish the target ref to its
   configured upstream using an explicit refspec after each landing.
8. **Each review's branch is cut from the current tip**, not from the loop's
   starting commit: after a merge the lane advances to that tip, and a stale
   base would turn every later merge in a loop into a conflict.
9. **The conflict step** (`--resolve-conflicts`, on by default) replays a
   refused branch into a scratch checkout of the tip, hands the marked files
   to one agent launch, and merges what comes back. It runs under the merge
   lock, so the tip is fixed for its duration; it commits nothing that still
   carries conflict markers, nor a conflicted file without markers (a binary
   one, or one a side deleted) that the agent left as it was; and every failure
   path leaves exactly what a plain conflict leaves. The marker scan covers
   every path the commit would contain, which `git add -A` makes the whole
   checkout, not only the files git reported as conflicted. It leaves out what
   git merged by itself and the agent did not change. The prompt names only the
   conflicted files and forbids git, like every other agent this tool launches.
   A conflict with more files than the prompt will name, or with no path safe to
   put in the prompt, is left for a human instead of launching. The lane then
   advances without deleting the kept branch.

### Isolated stacked pull requests (`--stacked-prs`)

Stack mode separates three decisions that parallel mode couples: reviews are
sequential, execution is isolated from the original checkout, and publication
opens PRs instead of merging branches. One worktree advances through the
selected review order for a pass. A changed review contributes exactly one
commit and becomes the base of the next changed review. `--max-loops` (default
1; 0 is unlimited) continues each later pass from the last pushed tip, reusing
a retained checkout or creating a new worktree after a fully published pass.
Already-applied fixes stay in the tree.
In stack mode an explicit `-n 0` asks for unlimited passes.

```mermaid
flowchart LR
    M[main] --> B1[review 1 branch]
    B1 --> B2[review 2 branch]
    B2 --> B3[review 3 branch]
    B1 -. PR .-> M
    B2 -. PR .-> B1
    B3 -. PR .-> B2
    classDef tree fill:#e0f1f4,stroke:#0e96a8,color:#0b4a55
    classDef work fill:#fdf3d9,stroke:#b8891b,color:#5c4210
    class M tree
    class B1,B2,B3 work
```

The invariants are:

1. The initial commit is fetched directly from the selected remote base,
   once per logical run: a hot reload hands the pinned commit to its
   successor rather than fetching a tip that may have advanced. Every later
   branch is a direct, one-commit child of the preceding changed layer. No
   local branch needs to point at that commit.
2. The original worktree is read only to surface files the stack will exclude.
   Dirty files require interactive consent or `--yes` before the fetch;
   prompt discovery and suggestion signals read a snapshot of the fetched
   base; agents, staging, commits, and retry resets operate inside the
   scratch worktree.
3. A layer becomes the next base once its push succeeds. The pass keeps
   scheduling when that push fails, and when the head/base lookup cannot
   see the pull request. A failed push leaves the commit on its branch,
   records the layer as failed, and later reviews branch from the last
   base that did push. A push that landed whose pull request the lookup
   cannot see stays in the chain, so later reviews stack on that commit,
   and the scratch checkout is kept until a lookup confirms the pull request.
   When that commit's tip cannot be read, the pass stops and the checkout
   stays: later reviews are not branched from the previous base.
4. No-change and exhausted agent failures reset and delete their unpublished
   layer, leaving the preceding successful layer as the next base.
5. A published branch name derives from the review position, the review name,
   (after the first `--max-loops` pass) the pass number, and a topic slug taken
   from the layer's commit subject. Both slugs keep a letter or a digit in
   any script and replace what is left with a hyphen, because a git ref is
   UTF-8 and `check-ref-format` forbids a fixed set of ASCII metacharacters
   rather than non-ASCII text: erasing a review named in the reviewed
   repository's own script would have given unrelated reviews one branch, one
   worktree, and one merge scratch directory. They compose to NFC first, so
   the decomposed spelling a macOS filesystem hands out names one branch
   rather than two, and the topic's byte budget is charged per byte written,
   so a two-byte letter cannot carry the fragment past its limit. The
   provisional `-wip-` branch a layer
   starts on carries a fragment of the base object id, and a published name
   that is already taken locally or on the remote gets the same fragment
   appended, so a rename never lands on a branch that is not its own.
   Existing branches and PRs are checked before an agent starts, which makes
   hot reload and repeated invocation convergent. The runner's own commit
   carries a reflog reason of its own (`CommitAll`, `CommittedHere`): an
   unpushed branch without one holds commits an agent made before anything
   checked them, so recovery sets it aside. The rename to that published
   name converges on its own too: a source branch that is gone with the target
   in its place is a rename that already landed. A `gh pr create` that fails
   after GitHub accepted it is recovered by that same head/base lookup, so a
   lost response does not open a second PR or stop a published layer.
6. The scratch worktree is removed only after the pass has pushed every
   changed layer and a head/base lookup has confirmed each pull request.
   A pass that pushed nothing, that has an unpushed commit, or that has a
   pull request the lookup cannot see, leaves the checkout where it is and
   logs the path. A later pass of the same run reuses that checkout and
   branches from the last published tip. When every changed layer was
   confirmed, a later pass cuts a new worktree from that tip rather than
   re-fetching `--pr-base`. A later run sweeps scratch at startup, while it
   holds the lock, the same as any other leftover checkout. Local and remote
   branches stay either way, because they are the graph open PRs refer to.
   Nothing in this mode calls merge.
7. A review that exits cleanly with nothing to commit is a layer that
   changed nothing only when the launch checkout is unchanged and the review
   did not report a file edit. A change to the launch checkout, or a file
   note the scratch worktree cannot commit, fails that layer. A commit it did
   make moves to a `gauntlet/` branch, which no later run publishes. Later
   reviews in the pass still run, unless discarding the empty branch fails: the
   pass then stops and the checkout stays. The launch checkout is left as the
   review wrote it.
8. After `gh pr create`, the same head/base lookup that recovers a lost
   create response has to see the pull request. A URL on stdout that the
   lookup cannot find fails the layer and keeps the commit. The pass
   continues, and the scratch checkout stays until the lookup succeeds.

### API-level cache reuse across reviews

Agent CLIs may include the working directory and project instructions in
provider requests. Changing directories between reviews can therefore change a
cacheable prefix. Persistent lanes keep each lane's path stable for the loop;
in-place runs keep the original path, and stacked runs reuse one checkout
through the pass.

This layout permits cache reuse but does not guarantee it. Agent configuration,
changed project instructions, provider policy, and time between requests all
affect cache hits. More lanes mean more distinct directory contexts. The runner
controls directory layout and launch ordering; it does not call model APIs,
set cache-control breakpoints, or send warmup requests.

## Speed

Agent wall time dominates by three orders of magnitude, so "fast" means the
runner never adds to it and never makes the user wait to see state.

- **Prompts are embedded** (`go:embed`), so the bundled set costs no syscalls
  and no prompt directory has to exist. Project prompt discovery asks git for
  `*-review.md` by basename glob rather than walking the tree, leaving out what
  git ignores and the generated and hidden directories the walk skips. The walk
  is the fallback when git is missing or the listing fails; one batched
  `check-ignore` then refuses ignored files.
- **PATH resolution is memoized** per process. The original ran `shutil.which`
  repeatedly; `doctor` alone did hundreds of stat calls serially. Here the
  inventory probes every candidate binary in parallel with a bounded pool.
  One function states the rule every executable is resolved under
  (`runx.AbsPATH`): relative and cwd-relative entries are dropped, and a
  process handed no `PATH` at all (launchd, systemd, `env -i`) searches
  `$HOME/.local/bin` and the fixed system prefixes instead. Agents, git, `gh`,
  and the usage probe go through it, so a box that finds its agent CLI also
  finds the git that drives it.
- **Git stats are sampled, not polled per review.** One `git diff --shortstat`
  and one `ls-files -o` per sample, run together, shared by all lanes behind a
  mutex, with a minimum interval between samples. The one that ends an
  in-place review also opens the next, unless a commit step or a retry's
  restore ran in between or the interval passed. The file-signal scan stops
  listing at a hundred thousand paths so a larger tree does not stay in memory.
- **Output is streamed, never buffered whole.** Each lane reads into a fixed
  ring (64 KiB tail for token parsing) and pushes normalized lines onward.
  Nothing accumulates per-review output in memory.
- **The TUI redraws on a fixed tick**, 10 fps, and renders only the rows
  that fit. A braille chart writes each cell's escape sequence itself: the
  glyph table is rendered once per colour profile (and dropped when
  `--no-color` changes it) rather than asked of lipgloss per cell, and a
  column's fraction, level and ramp step are derived once per column rather
  than once per cell. `TestChartMatchesTheCellByCellForm` holds that form to
  a plain cell-by-cell walk of the same series.
- Startup does no network I/O. Update checks are explicit or run in the
  background, never on the critical path to the first review.

## Output normalization

Agent CLIs are chatty and terminal-oriented. The original stripped ANSI codes,
dropped spinner frames, and collapsed repeated progress verbs. This port keeps
that and adds what a dashboard needs:

1. Strip CSI/OSC/DEC escapes and control characters; honor `\r` by keeping
   only the last segment of a rewritten line (that is what the terminal would
   have shown).
2. Drop lines that carry no information: empty, spinner-only, box-drawing-only.
3. Collapse consecutive duplicates into one line with a repeat count. The last
   line waits for a duplicate, but under half a second once the agent pauses,
   and not past reasoning or a `--raw` line, which never wait.
4. Collapse consecutive progress lines of the same verb, as the original did.
5. Rate-limit per lane. A burst beyond the cap is summarized
   (`… N lines suppressed`) rather than flooding the feed.
6. Strip the decorative left gutter agents draw down their tool output
   (`|` for opencode, `⏺`/`⎿` for claude, `•` for codex) and judge what is
   left, so a gutter line with nothing after it disappears while its content
   survives. A pipe inside a command is not a gutter and is left alone.
7. Classify each surviving line as `plain`, `tool`, `error`, `progress`,
   `result`, a unified-diff line, or model reasoning, so the dashboard can
   color it and the summary can pick out `RESULT:` lines without a second
   pass.
8. Read token counters out of the stream as they go, and publish a usage event
   whenever the number grows. That is what makes the dashboard's tok/s a
   measurement rather than an average computed at the end. Agents that report
   nothing produce no rate, never a guess.

Normalization is pure and table-tested. `--raw` bypasses the classification,
collapsing, and rate limiting, but not the safety floor: every line that
reaches a terminal or log passes through `normalize.Display`, which strips
escapes and control characters while leaving visible text alone. Agent output
is untrusted, so no mode echoes it byte-for-byte. Reasoning lines get the same
treatment. The length cap holds for both.

## Self-update and hot reload

Two separate mechanisms that compose:

**Self-update** (`gauntlet update`, or `--auto-update` checking in the
background during a long run) fetches the latest release for this `GOOS/GOARCH`,
verifies its SHA-256 against the release's `checksums.txt`, writes it next to
the current binary, and renames it into place atomically. A failed
verification leaves the running binary untouched. The binary the rename
replaces is copied to `<binary>.previous` first, atomically and with its mode
and directory entry made durable, so the one step an update cannot undo has a
way back: renaming that copy over the new binary restores the version before
it. A copy that cannot be written aborts the update instead. Nothing is
executed from
the download before verification. Every release also ships `sbom.json`, a
CycloneDX inventory produced by `cmd/sbom` over each built binary's own build
info: anyone auditing a release can read which module versions, hashes, and
licenses shipped without rebuilding it, and a vulnerability scanner can read
the file
without a tool from this repository. The binaries themselves are
bit-reproducible: `-trimpath`
strips build paths, `-buildvcs=false` keeps git metadata (revision, commit
time, dirty flag) out, and nothing embeds a timestamp, so the same source
built from a clone, a source tarball, or a dirty tree (in a different
directory, under a different locale and timezone) yields identical bytes.
Builds pass `-mod=readonly`, so a missing or extra module fails the command
instead of rewriting go.mod or go.sum, make exports `GOWORK=off`, so an
ambient go.work above the checkout cannot add its modules or replace
directives to the build, and `GOTOOLCHAIN=local` pins compilation to the
installed toolchain rather than downloading compiler releases from the network.
Make also exports `GOAMD64=v1` and `GOARM64=v8.0`, so ambient CPU settings
cannot raise the minimum processor requirements of release binaries, and it
overrides `GOFLAGS` rather than appending to it, so an ambient one carrying
`-tags` or `-ldflags` cannot compile a different program under the same name.
Every pin is an `override` plus an `export` line (make 3.81 misreads
the one-line `override export` form), so a command-line assignment
(`make build GOEXPERIMENT=loopvar`) loses the same way an ambient one does;
`GOOS`/`GOARCH` are unexported and cleared in `make build`'s own command
line, since no `override unexport` spelling exists, so neither can stamp a
foreign binary under the host name. `GO111MODULE=on` and the toolchain's
own `GOROOT` (resolved from the go binary with both cleared) close the two
settings that relocate the build itself. The pinned fetches close the same
ambient state: `UV_PYTHON` empty for `uvx`, `NODE_OPTIONS` empty for the
pinned wrangler. `GOEXPERIMENT` is exported empty and `GOFIPS140=off`, closing the two
toolchain settings that change the bytes; the experiment set is recorded in
every binary and `make dist` checks it against what the build was told to
use, beside `GOOS`, `GOARCH`, and the microarchitecture level. The builds
pass a per-platform build mode: Darwin links `-buildmode=pie` (loads at a
random base with full RELRO; its default link already records PIE), while
Linux links `-buildmode=exe`, fully static. A Linux PIE names a glibc
loader (`/lib64/ld-linux-x86-64.so.2`, `/lib/ld-linux-aarch64.so.1`) in
`PT_INTERP` and will not exec on musl (Alpine) systems, whose loader
differs (the kernel reports the missing interpreter as "No such file or
directory"), though it calls no library through it; the static link runs
on glibc and musl alike, at the price of ASLR and full RELRO. The
non-executable stack (`GNU_STACK` RW) holds either way. `make dist` reads
the recorded mode back out of every asset, per GOOS. Recipes that format
a date read `SOURCE_DATE_EPOCH`, which make
exports as 0 unless the caller sets it.
The one input that cannot be normalized is the toolchain: a binary records
the compiler version, and the `go` line in `go.mod` is a language minimum, not
the release that ships. So the exact Go release is pinned once, in the
Makefile (`GO_VERSION`), every workflow installs exactly that one instead of
resolving the `go` line, and the targets whose bytes ship (`make dist`, and
`make repro` with it) refuse a toolchain the pin does not name. Rebuilding a
release byte-for-byte means the tag, a clean tree, and that Go release.
`make repro` proves the rest on every CI run by building twice and
comparing, for each platform in `PLATFORMS`; the second build strips the
locale the Makefile pins, so it runs under the host's ambient one. It compares
`checksums.txt` and `sbom.json` as well, since those two are the files a
release builds out of the binaries and the license text beside them is copied
from the tree rather than compiled.

`PLATFORMS` is four targets and the suite runs on two of them. The `test` job
is a matrix over `ubuntu-24.04` and `macos-15`, so `linux/arm64` and
`darwin/amd64` are built and byte-compared by the `dist` and `repro` jobs and
never executed. A release ships those two beside the tested pair, and that is
the edge of the claim: a link error on either is caught before the tag, a
fault that appears only when the binary runs is not. Only a runner of that
architecture closes it.

The clean tree in that sentence is checked, not assumed: `make release`
refuses a working tree with an uncommitted or untracked change before it
builds anything, because `-buildvcs=false` leaves no revision and no dirty
flag in the bytes, so a release built from a modified tree would be
indistinguishable from the tag and would ship source no reviewer read. The
tagged release workflow writes its extracted notes under `dist/`, which is
gitignored, so the check does not trip on the job's own scratch file.
The version is claimed the same way: the tag names it, the workflow hands it
to `make release` as `VERSION`, and `make release` refuses the `dev` default a
local build uses, because a release built on that default would be complete
and self-consistent at a version no tag names (assets `gauntlet_dev_*`, a
binary reporting `gauntlet dev`, and a `make smoke` that compares the stamp
against the same placeholder).

**Hot reload** watches the running executable's inode, size, and mtime every
five seconds and requires two immediately consecutive identical readings
before acting (`internal/selfupdate/reload.go`, `Watcher.run`). Those readings
do not prove a write is complete: safe replacement depends on the writer
renaming a complete binary into place atomically, as self-update does.
When a replacement is detected, the swap proceeds like this:

1. Every runner is asked to stop softly. A soft stop never signals an agent:
   reviews in flight run to completion, including their commit, publication,
   and merge work. A review claimed but not launched, because it waits for an
   agent or a pause, returns to the queue.
2. Each directory's unfinished queue, live controls, results, loop count, and
   commit tallies, and the tokens no result accounts for, are written to
   `state/<run-id>.json` under the state root, which is
   `~/.local/state/gauntlet` unless `GAUNTLET_HOME` says otherwise.
3. The journal is flushed and closed **without** an index row, and the
   directory locks are released.
4. `execve` replaces the process with the new binary, same pid and terminal,
   plus `GAUNTLET_STATE`. It receives the effective run arguments, not
   necessarily the original argv, so a launcher-composed run does not reopen
   the launcher and a suggested run does not repeat selection.
5. The successor seeds its stats from the handoff, resumes the interrupted
   loop from its remaining reviews, subtracts finished loops from
   `--max-loops`, keeps the original start time for `--runtime` and the
   run's RNG seed, and appends
   to the same journal file. An unreadable handoff is a hard failure: the
   successor exits rather than starting a fresh run that would repeat work.

The result is one run, one run id, one index row, one summary, spanning both
binaries. What a reload costs is latency: it waits for the reviews in flight,
which can take up to `--timeout`.

**Resume after a crash** reuses steps 4 and 5. A process killed without a
word never reaches step 1, so every recorded result and every finished loop
rewrites `state/checkpoints/<run-id>.json` (`writeCheckpoints` in
`cmd/gauntlet/main.go`): the same handoff, with the reviews whose agents are
running counted unfinished (through `ControlHandoff`), plus the argv and working
directory. Results are recorded before a review leaves the in-flight list and
the checkpoint reads that list before the results, so a review is never in
neither. The checkpoint then waits for the journal consumer to drain and flush
everything enqueued before that read before it saves, so a result the
checkpoint retires is journaled first; the runner publishes each outcome
before the record that retires it, and each loop end before the progress
report that cites its count. The checkpoint stamp and carried elapsed time use one reading of
the run clock. `gauntlet resume <run-id>` refuses a directory whose lock is
held, changes to the recorded directory, saves the handoff with its process
count raised, and execs this binary. The count becomes the runner's `Generation`, which names lane and
review branches `<run-id>-g<N>-l<loop>` so a successor never reuses a branch
its killed predecessor left. A `--jobs` successor without a pinned target
deletes leftovers that HEAD already contains (`DeleteMergedBranchesMatching`,
`git branch -d`) and keeps any with a commit HEAD lacks. With
`--jobs-target`, the handoff carries the resolved branch and leaves old
branches available for inspection. Checkpoints sit in their own directory
because the handoff writer sweeps every day-old file in `state/`.

## The optional semantic index

Some reviews answer call-graph and type questions that a plain text search
cannot. For those, `--semcode` builds a semantic index with the `semcode-index`
helper before the loop starts. It is a precondition of the run rather than a
review of its own: it runs once per directory ahead of every review, and a build
that fails the run instead of quietly degrading the reviews that asked for
the index.

`cmd/gauntlet/semcode.go` names the helper once (`semcodeIndexer`), so the
preflight in `main.go`, the one build the run reaches, and the dry-run warning
cannot each go looking for a different binary. The preflight only resolves it,
and only for a run that would build one, which is why a machine without the
helper is refused with a usage error before any lock is taken; the build itself
runs after the locks, because a reload inherits the index its predecessor built
rather than spending another half hour on the same tree. That build is capped by
a timeout of its own rather than by the run's `--timeout`: the indexer walks
the whole tree before the first review starts, so it is not one review's budget.
Its output is not parsed or stored, only filtered for the terminal through the
same display pass as every other child, because it reports the reviewed tree's
own file names. A dry run launches nothing that could fail, so
`--dry-run --semcode` warns beside the schedule instead.

## Agent-assigned review weights

The suggest step asks an agent for expected review value as well as relevance:
1 schedules a useful pass, 2 an important second pass, and 3 three passes for a
critical area. These are repeat counts per loop, the same weights manual
repetition already uses. They are not confidence scores. The output protocol is
`RELEVANT: sec-review: weight=3: critical authentication path`.

The parser accepts only discovered names and integer weights 0–3. Zero skips
the review, malformed weights are ignored, and the first valid mention of a
name wins, including zero. Older output without a weight defaults to one pass.
The preview reports weights before confirmation, then expands them into the
existing schedule. Manual entries add to that schedule; `--max-reviews` limits
it with the existing shuffle and truncation rules. The file-signal suggester uses the same repeat counts, derived from evidence
rather than a model judgement.

## Choosing reviews without an agent

`--suggest` defaults to `--suggest-agent gauntlet`, answering the triage question from evidence on disk,
in milliseconds and for no tokens. An explicit `--suggest-agent AGENT` uses a coding agent instead. The launcher leaves this default in effect unless a suggester is chosen. What the built-in step collects in one pass:

Selected reviews receive 1–3 passes from the final evidence score: below 3
is one, 3 to below 8 is two, and 8 or more is three. These fixed cutoffs were
calibrated on training-project ordinal reference weights and checked against
held-out weight labels; they are repeat-priority heuristics, not confidence or
proof of critical consequences. Capability markers contribute once per rule, rather than once per matching
file. Churn and
productive history affect the existing score. A review that has finished at
least three times without changes is capped at one pass; any scan or journal
read failure also caps repeats at one. Selection and ranking retain the
existing scores and thresholds. The preview, additive manual repeats and
`--max-reviews` use the same schedule as model suggestions.

- **What the tree is made of**, by count rather than presence. A language earns
  its reviews at three files or a twentieth of the tree, so one stray
  stylesheet in a Go repository is not a frontend.
- **What the files say inside.** Source and selected package/build manifest
  heads share a budget of 2000 files × 4 KB. Built-in markers respect identifier
  boundaries, so `plugin.` is not Gin and "rediscover" is not Redis; known API
  families such as `CreateWindowA` and `psycopg2` keep their prefix matches.
  Review-declared `mark:` values remain literal substrings. Markers hint at capabilities:
  HTTP handlers are separate from clients, CLI argument parsing from visual
  interfaces, and runtime configuration from package metadata. More source
  languages, native windows, browser DOM code, parsing, file mutation, resource
  acquisition, and package/version declarations are recognized. Markers can also
  occur in comments or examples; they are evidence, not semantic proof.
  Reading a file line or printing with Rich Console alone does not establish
  an interactive terminal UI; dedicated editors and Rich Live/Layout do.
  Go import declarations use the standard parser on bounded heads; Python,
  JavaScript/TypeScript, Rust, and Zig use bounded declaration recognition which
  skips standalone block comments and docstrings. An import remains a hint of
  usage, not proof of a reachable call. Complete JSON package heads are decoded
  for dependency maps, executable entries, versions, files, and public exports;
  private exports do not establish a public SDK. TOML/INI metadata is recognized
  by section and key. Description strings and manifest dependencies alone never
  establish an implemented server, model client, cache, or UI. A truncated JSON
  object remains unknown. Go root packages with exported functions or types are
  library evidence, while main packages and tests are excluded. Explicit module
  version declarations contribute release evidence; local variables do not.
  DDD has its own implementation signals: aggregate roots, value objects,
  domain events/services, and bounded contexts, including tactical file naming
  conventions. Guarded operations on business concepts and constrained value
  construction also justify `ddd-review` without prescribed DDD names. A
  bounded lexical pass masks common comments and quoted text, excludes tests,
  fixtures, and examples, and requires corroborating behavior for a generic
  `domain` directory. CRUD models, DNS names, repository classes, manifest
  descriptions, and generic state machines alone do not establish the subject.
  These are hints of domain behavior, not proof of a business invariant.
  TDD selection requires production source, documentation or test contract
  evidence, and an existing runner. Go modules and Rust crates supply native
  runners; test-framework imports, configured package test scripts, pytest
  sections, Deno test tasks, and recognized Makefile/justfile commands supply
  other evidence. Comments, quoted examples, fixture trees, dependency names,
  and echoed commands cannot establish this subject. The same bounded head
  budget and rooted file opens apply, and commands are inspected, never run.
  A suggestion does not prove a runner is installed or that a bug exists; the
  review checks both before attempting a fix.
  Literal declared marks use a separate namespace, so
  derived capabilities cannot satisfy them.
- **Which subject exists.** Tests, skills, review prompts, agent instructions,
  decision documents, libraries, and packaging each have independent predicates.
  C/C++ alone does not establish fuzzing or numerics; Dockerfiles establish image
  packaging and build/deployment wiring, while Kubernetes needs its own files.
  Multi-file source justifies architecture and implementation design. Source
  justifies the general code-quality reviews; prose justifies slop-review.
- **Perceived performance.** UI components, terminal and desktop frameworks,
  browser DOM code, native views and game input give strong evidence for
  responsiveness. Client routing and UI query hooks also suggest prefetching.
  Explicit prefetch APIs carry strong weight even in a shared data module.
  Fetch, paging and local storage calls need an interactive surface in the
  same tree. Requests and mock routes in tests do not count. Static markup,
  generic cache clients and release downloads alone establish neither
  review. These signals reuse the bounded file scan. The review checks
  whether preparing data early reduces the wait.
- **Power and battery efficiency.** Explicit OS or web power, wake-lock,
  thermal, and timer-resolution APIs give strong evidence for `power-review`.
  Periodic timers or animation loops (`time.NewTicker`, `tokio::time::interval`,
  `setInterval`, `requestAnimationFrame`, `QTimer`, `NSTimer`, `timerfd_create`,
  `dispatch_source_set_timer`) alongside an interactive, concurrent, server, or
  windowed surface also suggest it. Signals in tests and fixtures do not count.
- **Games, graphics, and machine-level performance.** These reviews have a
  subject only some trees hold, so none follows from source files. Every rule
  for them is one specific piece of evidence, or an ordinary piece together
  with a second, independent one; weight orders them and never stands in for
  that condition, since a weak rule alone still clears the floor.
  - *File names, counted by name only.* Shader sources (`.glsl`, `.hlsl`,
    `.hlsli`, `.wgsl`, `.metal`, `.vert`, `.tesc`, `.tese`, `.slang`, and
    `.frag` in a tree that holds a `.vert`) count as a language, at three
    files or a twentieth of the tree; `.comp`, `.fx`, `.spv`, `.vs`, `.fs`,
    `.geom`, `.vsh`, `.fsh`, and a `.frag` with no `.vert` also name other
    formats and do not count. Shader, texture, and art files under a test,
    fixture, or carried tree (below) do not count either, so a shader
    parser's or a linter's test inputs are not the repository's shaders. GPU
    texture containers (`.ktx`, `.ktx2`, `.dds`,
    `.basis`) count only beside something that draws frames, because a game
    mod's `.dds` files and a chemistry tool's `.basis` basis sets come with no
    program of their own that draws them. Native art sources (`.blend`,
    `.aseprite`, `.kra`, `.ldtk`) count in a tree with source code, at three
    files or one beside something that draws frames or an export script; with
    no code beside them they are an art repository. Sprite and skeletal
    animation files (`.aseprite`, `.spine`) count at three files or one beside
    something that draws frames, and `*_ske.json` by presence. Something that
    draws frames is drawing code, a drawing library, shader sources, an engine
    project, or game engine or framework code. Engine shaders (`.gdshader`,
    `.shader`, `.usf`, `.ush`) count beside an engine project or engine code;
    `.ispc` files and a `simd` directory count by presence. An engine project
    is a root marker (`project.godot`, `game.project`, Unity's
    `ProjectSettings/ProjectVersion.txt`, or a `.uproject`, `.uplugin`, or
    `.yyp` file), or three scene and content files (`.tscn`, `.uasset`,
    `.umap`, `.unity`). Either is left out under a test or fixture directory
    and in a carried tree: an `examples`, `sample`, `samples`, Unity's
    `Samples~`, `demo`, `demos`, `template`, `templates`, `external`, or
    `extern` directory. A tool's fixtures, a library's bundled demo, and a
    project template a tool copies out are not the repository's project.
  - *File heads.* Graphics API draw, swapchain, present, and pipeline calls
    and the loader and context headers only drawing code includes (OpenGL,
    Direct3D 11 and 12, Metal, WebGPU); GPU timestamp and counter queries;
    texture creation calls; 3D and 2D drawing libraries (SDL's and SFML's 2D
    renderers, the three.js renderer, PixiJS, Babylon.js); block-compressed
    texture formats (BC formats in Vulkan, DXGI, and Metal, compressed GL
    uploads, libktx); engine and game-framework names, including raylib's C
    header and its Go, Rust, Python, Zig, and C# bindings; fixed-step and
    frame-loop calls; multiplayer transport, replication, and rollback
    libraries; animation runtimes; asset loaders, export scripts, converters,
    and import hooks; SIMD intrinsics, vector types, runtime CPU feature checks
    (Go's `cpuid` and `x/sys/cpu` packages included), and the SSE and AVX
    load, store, and shuffle instructions in assembly, Go's assembler spellings
    (`MOVOU`, `PSHUFB`) included; window libraries and their event pumps;
    audio-callback libraries; benchmark and load-test harnesses. Every needle
    is an API, header, engine, or tool name: SSE intrinsics are found by their
    operation (`_mm_loadu_`, `_mm_add_`, and four more), never by the bare
    `_mm_` prefix a private attribute also carries, and hyperfine by its
    command line, never by the physics term. Engine and game-framework code
    counts when three files spell it in their heads, or a twentieth of the
    source files, so one stray script kept as evidence in a host of many files
    is not the repository's game. Needles that other code also spells count
    only beside a second, independent piece of evidence:
    save-game names (`save_game`, `load_game`, `savegame`, `loadgame`) beside
    game code, a frame loop, a window library, or an engine project; sockets
    and RPCs (`socket.io`, WebSockets, UDP sockets, `sendto(`, `@rpc`) beside
    game code, a frame loop, or an engine project; graphics API headers that
    GPU compute and video code include as well (`vulkan/vulkan.h`, `d3d11.h`,
    `d3d12.h`, LWJGL's Vulkan, `ash`) beside a window library; a pygame window
    or clock (also under the `pg` alias) beside pygame input, sprites, loaded
    images, sound, or a joystick, since a reinforcement-learning environment
    renders with the same window and clock calls; Unity's type names
    (`MonoBehaviour`, `ScriptableObject`, `DontDestroyOnLoad`, `PlayerPrefs`)
    beside three C# files, since every Unity asset reader and ripper spells
    them in its own language. Words that web and backend code
    also use (`render(`, `canvas`, `frame`, `tick`, `player`, `snapshot`,
    `animation`, `skeleton`, a type named `Spine`, a thread pool) are not
    needles. WebGL support detection is not drawing; a WebGL program is found
    by its `createShader` call. Of the needles these reviews read, only
    benchmark harnesses and GPU timing count in a fixture tree (`testdata`,
    `fixtures`), a carried tree, or a file in a test directory that is not a
    test by its own name: what else such a file holds is code the repository
    checks, reads, or carries, such as a GDScript linter's game-script
    fixtures, not the program it ships. Every other needle these reviews read
    (drawing, engine, loop, network, animation, asset, SIMD, window, and audio
    callback) is left out there. A test by its own name (`test_*.py`,
    `*_test.go`, `*.spec.ts`) counts wherever it sits, since it exercises the
    repository's own code, and so does a production file named for what it
    does (`DepthTest.cpp`) outside a test directory. When every source file of
    a tree sits in carried trees, those trees are its program and count, so a
    repository of games under `examples/` is a game repository.
  - *What each review needs.* An engine project proposes the
    game-architecture, loop, animation, asset-pipeline, and render reviews,
    but not `gpuperf-review`, `gpubench-review`, or `hotpath-review`: the
    engine owns the frame and its loops, so those need the project's own
    shaders, drawing calls, timing code, or loops. Game engine or framework
    code proposes `gamearch-review` and `gameloop-review`, and at normal
    weight `render-review` and `gfxassets-review`, since the framework draws
    the frame and loads its textures. A drawing library proposes
    `render-review` alone. A block-compressed texture format proposes
    `gfxassets-review`, and with nothing beside it that draws frames also
    `assetpipe-review` at normal weight, since GPU compute does not use those
    formats and a tree that names them without drawing is a texture encoder.
    A multiplayer library beside a fixed-step or frame loop proposes
    `gamearch-review` at normal weight: a game server with a transport and a
    fixed step names no engine. Drawing calls are evidence and GPU compute alone is
    not, so a CUDA or `torch.cuda` repository proposes none of these reviews
    unless it times its kernels with GPU events (`cudaEventElapsedTime`,
    `torch.cuda.Event(enable_timing=True)`, and the like), which is
    `gpubench-review`'s subject; drawing code or shaders beside a benchmark
    suite also propose `gpubench-review`. A window library beside drawing
    code, shaders, or a frame loop proposes `gameloop-review`; a 2D drawing
    library is not that evidence, since an image viewer on SDL's renderer
    presents frames too. An image, font, or model loader (`stb_image.h`,
    FreeType, glTF, FBX, and Assimp loaders) and a texture creation call count
    for `gfxassets-review` only beside something that draws frames, so a
    document tool, an image viewer with no drawing call in its heads, or a
    Vulkan compute library does not qualify; such a loader also proposes
    `assetpipe-review`. `netcode-review` follows a multiplayer library, or
    game code beside sockets or RPCs, so a chat app on socket.io does not
    qualify. `hotpath-review` follows a fixed-step or frame loop, an
    audio-callback library alone, or a window library beside native sources
    and a frame loop, drawing calls, shaders, or SIMD; an SDL or GLFW tool
    with nothing else, or with only SDL's 2D renderer, is not proposed, and a
    benchmark directory is no evidence of a per-frame loop. Threads are not
    SIMD: OpenMP's `parallel for`, `rayon`, and thread pools do not propose
    `simd-review`; `#pragma omp simd` does. `buildspeed-review` needs at least
    thirty compiled source files (C, C++, Rust, Zig, Swift, Objective-C++,
    Java, Kotlin, Scala, C#, and Objective-C beside an Xcode project) or two
    hundred Go files, with a build system (Make, CMake, Meson, Ninja,
    `build.zig`, Cargo, SwiftPM, Bazel's `BUILD.bazel`, `MODULE.bazel`,
    `WORKSPACE.bazel`, or a `BUILD` beside a `WORKSPACE`, Gradle, Maven, sbt,
    an Xcode project, `go.mod`, or a Visual Studio or MSBuild project). A
    small program builds in seconds whatever its build system or release
    profile, and a Go module of a few dozen files does too, so Go's floor is
    higher. `.m` counts only beside an Xcode project because MATLAB uses it,
    and F#'s `.fs` only beside an F# project (`.fsproj`, which also counts as
    a build system) because `.fs` also names a GLSL fragment shader.
    `cispeed-review` needs CI definitions (GitHub Actions, GitLab CI, Jenkins,
    Drone, Travis CI, Azure Pipelines, Bitbucket Pipelines, Cirrus CI,
    AppVeyor, Woodpecker, Forgejo and Gitea Actions, CircleCI, Buildkite) or a
    tracked hook (pre-commit, lefthook, a `.husky` or `.githooks` directory, a
    `pre-push` script) beside a test suite; that says a gate exists, not that
    it is slow, so the rule is weak, ranks last, and is dropped by the history
    penalty once the review has finished here three times without a change.
    `bench-review` shares the benchmark predicate with `perf-review`: a
    `bench`, `benches`, `benchmark`, or `benchmarks` directory, a benchmark
    file name (`bench_test.go`, `benchmark_test.go`, `benchmarks_test.go`,
    `*_bench_test.go`, `*_benchmark_test.go`, `locustfile.py`, and the like,
    but not `workbench_test.go`), or a harness in source (Criterion, Google
    Benchmark, JMH, BenchmarkDotNet, pytest-benchmark, k6, Locust, nanobench,
    mitata, tinybench, a hyperfine command line). That predicate also widens `perf-review`'s rule,
    including a machine-learning repository's `benchmark/` directory of
    accuracy evaluations.
  - *Limits.* Only the first 4 KB of a source file is read, so a renderer
    whose drawing calls sit below its includes is found by its shaders or by a
    graphics API header beside a window library, and a Go benchmark below the
    head of a `_test.go` file not named for benchmarks is not found. A shader
    written only in a short extension is not counted; a GPU compute project
    that ships its own Metal, WGSL, or GLSL kernels matches the shader rule
    and leaves the decision to the review's gate. A game server with its own
    protocol and no game framework, loop, or engine project in its heads
    proposes no game review, and a web game on three.js or PixiJS proposes
    `render-review` but no game review unless its heads name a game framework
    or loop. A game whose heads hold a window library and its event pump and
    nothing else (no drawing call, drawing library, shader, frame loop, or
    save code) proposes nothing, the same as an image viewer. A game on SDL's
    or SFML's 2D renderer with no frame-loop, save, or game-framework name in
    its heads gets `render-review` and no game review; an image viewer on
    SDL's renderer that loads its images with `stb_image.h` gets
    `render-review`, `gfxassets-review`, and `assetpipe-review`, the same
    evidence a 2D game holds, and no `gameloop-review`. Engine or framework
    code in fewer than three files and under a twentieth of the source files
    is not counted: a Unity mod whose `using UnityEngine` sits in two heads of
    176 source files proposes no game review from it, and an engine's own
    module that names `UCLASS(` in one head of hundreds is not proposed
    `render-review` from it. A game under `examples/` or another carried tree
    beside any source file outside such trees (a root `build.zig` or
    `setup.py` counts) is not counted; nor is an engine project in a carried
    tree, even when the whole repository sits there. A test by its own name
    counts in a test directory, so a linter whose `test_*.py` files hold game
    code in their first 4 KB is proposed what that code names. pygame games
    are found under the `pygame` and `pg` names only, and a Unity project with
    fewer than three C# files is found by `using UnityEngine` or its engine
    files, not by Unity's type names. A model
    converter with no drawing code (a Rust glTF converter) proposes no asset
    review. GDScript (`.gd`) heads are read, but a GDScript add-on with no
    `project.godot` is found only by the netcode, loop, and import-hook names
    it spells. pytest-benchmark is found by its fixture parameter, marker, or
    plugin name in a source head, not by a `pyproject.toml` dependency list.
- **What is missing.** Missing documentation in a source tree can justify
  doc-review. A source tree without tests still justifies test-coverage work, preserving the
  published behavior. Missing tests or CI do not establish parsing, specification,
  or release-contract subjects.
- **What is alive.** A 90-day `git log --name-only` window weights a
  language by whether anyone is still editing it. The window is an absolute
  cutoff measured back from the run's clock (`evidence.Reviews`' `now`), not
  git's relative `"90 days ago"`: git resolves a relative phrase against its
  own wall clock, which would make the pick a function of the date the run
  happened on instead of depending on the tree and the seed. Without commit history the
  weighting is skipped rather than guessed.
- **What happened here before.** The journal already records each review's outcome
  per directory. A review that has finished here three times without changing
  a line is demoted; one that keeps landing changes is promoted. It is the only
  signal that improves with use.
- **What a prompt declares.** A `Signals:` line in a project's own review makes
  it reachable at all (see [project review metadata](RUNS.md#project-review-metadata));
  the built-in rules only know built-in names.

Each rule contributes weight rather than a yes, the reviews are ranked by the
total, and what does not clear the floor is not proposed. The tree is listed by
`git ls-files --cached --others --exclude-standard` when there is a repository,
so tracked and allowed untracked files both contribute evidence. Dependency,
build, scratch, and versioned MSVC installation directories are excluded in both
the git listing and the fallback walk. File-content opens remain rooted at the
reviewed directory and refuse non-regular files.

`scripts/suggest-calibrate.py` scores the result against what the agents named
with `--suggest-agent` picked in past runs. It is a reference, not ground truth: several of these rules are
meant to diverge from a model's opinion.

## Run journal

Every run writes JSONL under `~/.local/state/gauntlet` (`GAUNTLET_HOME` overrides):

```
runs/YYYY-MM-DD/<run-id>.jsonl   the event stream, one JSON object per line
index.jsonl                      one summary line per finished run
pruned/YYYY-MM-DD/<run-id>.jsonl journals the --keep-runs bound moved out
.index.lock                      serializes index rebuilds and Close
state/<run-id>.json              hot-reload handoff, removed after pickup
state/checkpoints/<run-id>.json  crash checkpoint, removed when the run ends on its own
```

The journal subscribes to the same event bus as the dashboard. It omits what
the bus may drop, retaining outcomes and narration. An open failure
warns and leaves the review running; journaling is not a prerequisite for edits.
A reload or resume appends to the same stream, and its final process writes the
summary for the whole logical run.

The journals are authoritative; `index.jsonl` is a derived listing cache.
Missing or empty indexes are rebuilt, newer unindexed journals are appended,
and holes behind a later closed run are reconstructed for the listing without
reordering persisted summary rows. Reconstructed rows omit `args`, `exit_code`,
and `elapsed_s`, which only a clean close records. Missing exit codes are not
successes, missing line measurements display `n/a`, and unknown or missing
terminal statuses count as `other`. Recorded monotonic `elapsed_s` takes
precedence over the difference between wall-clock timestamps.

Date shards bound individual directory listings. Generated ids encode UTC
start time and PID; ordering compares the PID numerically, not lexically.
Duplicate ids count once, preferring the shard encoded in the id. Index
rebuilds, appends, retention, and restore serialize through `.index.lock`.
`lockIndex` accepts a clock and pause for bounded, testable contention handling:
it polls `LOCK_EX|LOCK_NB` for up to 30s of elapsed time (monotonic, so an
NTP step cannot extend or shorten it) and then fails naming the lock file
rather than parking `gauntlet runs`, `gauntlet show`, and the exit-time
prune behind a peer that never releases it.

At close, the journal is fsync'd before the summary is written. Index renames
and creation also sync the containing directory. A buffer flush protects
against process death; durable writes are needed for power loss.

Retention moves runs beyond `--keep-runs` (default 200) into `pruned/`, with
an equally bounded quarantine. `0` keeps everything. `gauntlet runs --restore`
moves a quarantined run back; eviction from quarantine unlinks it and is
reported. The index rows are read before journals move and the index is
compacted after the moves, so a journal whose rename failed keeps its row
(its Close-only fields survive); the same compaction drops rows naming no
journal under runs/ and id-less rows, even when the bound moves nothing.
Ordering uses start time, so a long run can fall outside the newest N when
it closes.

Open journals are protected regardless of age: writers hold shared `flock`s,
and pruning requires an exclusive lock. A process-local registry also protects
streams on macOS, where another descriptor in the same process could convert
its own lock. A protected journal keeps its index row in the same retention
pass. A failed idle check keeps the journal and reports the error.

`Inspect`, used by doctor and structured history output, compares journals and
index rows and counts quarantined runs and truncated JSONL tails. A partial
last line needs its own count because a replay can otherwise look complete
while silently missing events. Backup, restore, event fields, and retention
operations are documented in [RUNS.md](RUNS.md#run-journal).

## Dashboard

The dashboard presents measured state on one screen.

- The whole state fits one screen: lanes, review grid, throughput, feed.
- Live data is bright; grid, borders, panel names, and chrome stay dim.
- The wordmark is the path-arrow teal of the mark (`#0e96a8` on dark
  terminals, a darker pull of the same hue on light), one hue, distinct
  from the Catppuccin teal in the heat ramp and agent rotation.
- One hue per agent, used for its lane, its rows, and its trace everywhere.
- Every color on screen is a token in `internal/ui/theme.go`. A view that
  builds a style at its call site has forked the design system, which is how
  two views end up drawing the same idea differently.
- The docs draw the same way: a diagram colors its nodes from this palette
  (the mark teal for the tree, amber for work in flight, green for a commit
  or merge, red for a kept branch), never from the Mermaid default theme. A
  page of unstyled boxes is the one surface where the product has no look.
- The project site (`site/public`) is the same palette in a browser:
  `--accent` is the mark's arrow teal pulled one step per surface until it
  clears the 4.5:1 text floor on the page, on the panel, and inverted as the
  primary button's fill, and the neutrals are the mark's chevron slate. It is
  not a second palette chosen next to this one: it is this one, in CSS, and
  `cmd/gauntlet/site_test.go` pins the mark, `cMark`, and `--accent` together so
  a hue edited in one of the three fails the suite instead of drifting.
- Colors adapt to the terminal's background: Catppuccin Latte on light
  terminals, Mocha on dark ones. The pairs are pinned by test to WCAG 2.2 AA:
  text at 4.5:1 (SC 1.4.3) and instrument strokes such as unlit meter
  segments and the chart baseline at 3:1 (SC 1.4.11). Borders are decorative
  and exempt. Keys, panel names, and other chrome stay at the dim/body
  styles; magenta is for diff hunk headers, lavender for reasoning, and the
  heat ramp for magnitude.
- Meters are quantized segments with a visible unlit remainder.
- A feed line says what it is in its own text wherever its text can: a diff
  carries the sign it was added or removed with, a result line carries
  `RESULT:`, reasoning is the thinking token (lavender and italic) wherever
  it appears, in the feed and in a lane's share counter alike. An error the
  agent reported is the one
  kind its text does not identify, so it carries a `!` in the line's own
  style, named in the help overlay beside the review glyphs. The plain
  reporter carries the same mark, because it is the path `--tui` exists to
  avoid: a screen reader, a monochrome terminal, and a copied transcript all
  read it. Nothing the
  feed or the grid says depends on hue alone, which is what `--no-color`
  and a monochrome terminal leave behind.
- A meter has a number to place it against. The footer prints the share of
  the budget a run has spent beside the bar, and the agents panel names the
  review timeout its lane meters are drawn against (a run with no timeout
  draws no meter and names no limit). A bar whose ceiling is nowhere on the
  screen is a shape, not a reading.
- The throughput chart is braille (2x4 dots per cell) and hugs the right
  edge, with a current-value marker at the live end.
- Missing data shows as missing (`~`, `n/a`), never as zero or an interpolation.
- The browser surface (`gauntlet web`, `docs/WEB.md`) renders this same
  state and drives `--pick`'s argv from a form. Its header pairs the
  wordmark with the blade mark (`mark.svg`, the favicon it already serves),
  every status glyph reads the one `--radius` corner, and an agent with no
  vendor logo falls back to the mark's own blade-and-arrow artwork, so the
  browser surface carries the same motif and corner decision as the
  terminal and the site rather than bare text, a round dot, or a stock
  placeholder glyph. Configure section heads are set in the wordmark's
  monospace, as the site's are; the Run title keeps the sans display face. It is server code in
  `cmd/gauntlet`, stdlib-only and loopback-first, so the layering above does
  not change: no package in `internal/` learns HTTP. At bus creation
  `run()` taps one subscription into the server's SSE fan-out and
  registers the run's finish/cancel controls and id there; pausing is a
  `PauseGate` on `runner.Config` (nil on the CLI) waited on at each
  attempt launch, released by finish/stop so neither can hang behind it.
  Per-review semantic search vocabulary lives in `internal/prompt`
  beside the prompts it describes.

## Trust model

Prompt reads, PATH stripping, display sanitization, and the directory lock are
the original's. Git invocation is stricter: a reviewed repository's config can
name programs, so the port blanks every execution-bearing key it can reach.

- Prompts are read with `O_NOFOLLOW`, size-capped, regular files only.
- Agent binaries resolve on a PATH with cwd-relative entries removed.
- Git runs with `core.fsmonitor`, `diff.external`, and `core.gitProxy` forced
  empty, `core.hooksPath=/dev/null`, `core.pager=cat`, `protocol.ext.allow=never`,
  `attr.tree` pointed at the empty tree so in-tree `.gitattributes` cannot
  select a smudge filter or merge driver, and the `filter.*`/`merge.*`/`diff.*`
  commands plus `core.editor`, `core.askpass`, and peers that the repository's
  own configuration sets, included files too, blanked (`inertValues`,
  `internal/gitx/config.go`). `GIT_SSH_COMMAND=ssh` unless the operator already
  set it, so a hostile repo's config cannot execute code. Git's PATH is the same
  absolute-only list.
- Untrusted text (prompt names, descriptions, agent output) is sanitized of
  control and bidi-formatting characters before display. A prompt name is
  also refused outright when it carries a character that renders as nothing
  but is not one of those (a variation selector and its default-ignorable
  peers): a name that displays as another review's name would be a second
  key only one of the two answers to.
- A `flock` on `.gauntlet.lock`, at the root of the checkout or in the
  directory itself outside git, prevents concurrent runs in one checkout,
  whichever of its directories each started in. The process also records the
  paths it holds, because `flock` alone does not refuse a second lock in one
  process on every platform: Linux ties a lock to the open file description and
  macOS to the process. Release clears the holder note but keeps the inode:
  unlinking it could leave an opener locking the old inode while another run
  locks a newly created one. Do not remove the file while runs can start.

## Agent filesystem sandbox

Every agent launch (review, suggestion, commit, and conflict resolution) is
confined by default, using the same native mechanisms as microagent: Linux
Landlock and macOS Seatbelt. The scheduler stays unrestricted. Linux re-execs
the running binary (`/proc/self/exe`, so an upgrade during a run does not stop
its launches) into an internal launcher, locks its OS thread, applies
Landlock and `PR_SET_NO_NEW_PRIVS`, then execs the agent on that thread. macOS
uses the system `/usr/bin/sandbox-exec` launcher for Seatbelt, retaining cgo-free
cross-compilation. Agent children inherit the policy. Failure never silently
launches an unrestricted agent; `--no-sandbox` is an explicit opt-out.

Writes are allowed beneath the active worktree, its shared `.git` metadata, the
platform's temporary directory (`os.TempDir`: `TMPDIR` when set, `/tmp`
otherwise; skipped when it is relative or absent rather than failing the
launch), the selected built-in agent's state directories, and repeatable
`--sandbox-write DIR` grants. Every other root is resolved through symlinks on
each launch and must be an existing directory. Standard agent state directories
are created before confinement. Custom agents and build tools needing external
cache directories need explicit grants. Nonstandard Git metadata directories
need a grant too. Reads and network operations remain allowed. Like microagent,
Linux handles filesystem rights introduced in ABIs 1, 2, 3, 5 and 9 only when
the kernel supports them (`landlockAccess`, `internal/runner/sandbox_linux.go`);
older kernels do not enforce newer rights such as truncation or device ioctls.
Device exceptions allow stdio (`/dev/null` on Linux; `/dev/null`, `/dev/tty`,
`/dev/dtracehelper` on macOS); the separate
session still detaches the agent from the operator's terminal.
