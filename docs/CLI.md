# Command line reference

Every flag, environment variable, and exit code. `gauntlet --help` prints the
same flags from the binary itself, and `gauntlet doctor` reports what is
installed.

## Commands

| Command | What it does |
|---|---|
| `gauntlet [flags]` | review the current directory, looping until stopped |
| `gauntlet review` | named form of a bare `gauntlet`; the same flags and the same run |
| `gauntlet pick` | compose a run on screen, then run it |
| `gauntlet doctor` | report which agent CLIs and helper tools are installed, the git version against the floor every review needs, whether this host can confine an agent's filesystem writes, whether the state root is usable, what the run history holds: journals on disk, whether the index matches them, journals cut mid-line, pruned runs still recoverable, custom agent definitions and saved dashboard presets, and which local `gauntlet/` branches hold a review whose merge did not land |
| `gauntlet update [--check]` | replace this binary with the latest verified release |
| `gauntlet upgrade [--check]` | alias for `gauntlet update` |
| `gauntlet runs [--limit N] [--offset N] [--restore RUN-ID] [--json]` | list recent runs recorded under `~/.local/state/gauntlet`. A run that `index.jsonl` does not name, because it is still going or crashed, is read from its journal, and every such run is then added, so a deleted index is rebuilt. The journal path and the note naming pruned runs still recoverable are printed even when the listing itself is empty. |
| `gauntlet show <run-id>` | replay one run's journal |
| `gauntlet resume [<run-id>]` | with no id, list the runs a crash cut off (an OOM kill, a crashed session, a power cut) and whether each can continue; with one, continue that run where it stopped. See [Resuming after a crash](RUNS.md#resuming-after-a-crash). |
| `gauntlet web [--port N] [--json]` | serve the browser UI on loopback: compose a run with the picker's argv rules, launch it, and dry-run it. See [Web UI](WEB.md). |
| `gauntlet schema [command]` | print the clispec description of this command. No network, no config, and no state root. A command path keeps that command and the top-level fields. The description follows [the CLI Spec](https://clispec.dev) v0.3, which is a candidate and not a conformance badge. |
| `gauntlet version` / `help` | print the version and, in text, the full build mode beside it (`gauntlet <version> (plain+tags=sqlite+linux/amd64+cgo=0+amd64=v1+buildmode=exe)` for a release binary; `race`, `cover`, or `race+cover` in place of `plain` otherwise, with `gcflags=…`, `asmflags=…`, `buildmode=…`, `compiler=…` (a compiler other than `gc`), `coverpkg`/`covermode`/`coverbindir`/`coverprofile`, `asan`, `msan`, `experiments=…`, or `fips140=…` named when recorded) / this help. In JSON the version document carries the same mode as `build_mode`, naming how this binary was compiled |

Each subcommand reads only the flags that mean something to it: `pick` takes
`-C/--dir`, `--dirs` (and its `--target-dirs` alias), and `--prompt-dir`;
`doctor` takes `--bin` and `--agent-cmd`; `update` takes `--check` and
`--update-repo`; `runs` takes `--limit`, `--offset`, `--restore`, and
`--fields`; `web` takes `-C/--dir`, `--port`, `--host`, and `--no-open`; `show`, `resume`, `schema`, `version`, and `help` take none of
their own. `review` takes the same flags as a bare `gauntlet`, which in turn
refuses `--check` and the `runs` flags rather than starting a run that ignores
them. `--output`, `--json`, `--log`, and `--no-color` work on every command and
may precede the subcommand: `gauntlet --json runs` is `runs` with JSON.
`schema` takes a command path; `show`, `resume`, and `schema` take their
one word anywhere among the flags. A second word is a usage error, and so is
any word beside `--version`, or one beside `--help` that names no command.

Any other flag is a usage error (exit 2) rather than parsed and silently
dropped, so `gauntlet runs --jobs 4` fails instead of printing a table that
ignores the concurrency it was given. The error offers a "did you mean" drawn
only from the flags that command takes. `-V` and `--help` are the
exceptions: each prints and exits whatever other known flags are on the line.

A subcommand is only read as one when it is the first word, or after the
global flags above. A flag that is not global ends the search: `gauntlet --limit 3 runs`
leaves `runs` as a stray argument and says so, rather than starting the default run.

`pick` shows review sets and descriptions, installed agents, concurrency, and
run switches, including stacked PRs. `suggest` appears first: it uses the
file-signal suggester by default, or an explicitly selected agent. The run pane
names the suggester, and the line under the panes shows the exact command that
`enter` will run.
Selecting no reviews means every review. Unsupported settings are refused on
screen; concurrency above 1 requires no uncommitted tracked changes.

The launcher needs a terminal on stdin and stdout. It takes `-C/--dir`,
`--dirs`, and `--prompt-dir`; multiple `--dirs` paths are a usage error (exit 2)
because the launcher composes a run for one tree.

| Key | Action |
|---|---|
| `tab` / `shift+tab` | move between reviews, agents, and run options |
| `up`/`down`, `j`/`k` | move within a pane |
| `pgup` / `pgdn` | move by page within a pane |
| `space` | toggle a review, a whole set, an agent, or a switch. A set header toggles the members the filter is showing. |
| `left`/`right`, `h`/`l` | collapse or expand a set; change a run option; from the suggest row, step to the neighboring pane |
| `a` | select all or none of what this pane is showing (the filter, if any, bounds it) |
| `+` / `-` | raise or lower concurrency, from any pane, up to the available CPU count (affinity-aware, capped at 64) |
| `/` | filter reviews by set name, by name, or by what they do; `enter` keeps it, `esc` clears it, `ctrl+u` clears it outright, `ctrl+w` drops the last word, and `backspace` the last character. While typing, the key legend names those keys instead of run/cancel. `ctrl+c` leaves the launcher from here as it does from everywhere else. A filter holds every set open, so the arrow keys step between panes while it is open. |
| `home` / `end`, `g` / `G` | first / last row in the focused pane |
| `m` | hold the dashboard of the run still from its start; see [Dashboard keys](#dashboard-keys) |
| `?` | toggle a help overlay; `q` / `esc` / `ctrl+c` close it. When the terminal is too short for the whole overlay it scrolls: `j` / `k` or the arrow keys by a line, `pgup` / `pgdn` by a page, and `home` / `end` reach the ends. |
| `enter` / `q` / `esc` | run the composed command / leave without running. `q` and `esc` both ask first: a second press of the same key discards the run, the other one keeps it, and any other key takes the ask back. `esc` gets there through its own depths first, cancelling an armed quit, then clearing the filter. |

## Dashboard keys

The keys `--tui` reads while a run is on screen:

| Key | Action |
|---|---|
| `q` | press twice to stop the run, killing what is running; the first press arms it, and any other key disarms. Once the run has finished or is finishing, one press closes the screen. |
| `esc` | cancel an armed `q`; otherwise unpause the feed and scroll to the newest entry, and close the screen once the run has finished or is finishing |
| `enter` | close the screen once the run has finished |
| `s` | finish: no new reviews, then commit, publish or merge as configured, and exit |
| `ctrl+c` | the first press finishes like `s`; the second closes the screen, which stops the run |
| `space` | pause the feed; output keeps collecting and reviews keep running |
| `c` | open [runtime controls](#runtime-controls) |
| `j` / `k`, `down` / `up` | scroll the feed |
| `pgup` / `pgdn` | page the feed and the help overlay (`space` also pages the overlay) |
| `g` / `G`, `home` / `end` | jump to oldest / newest |
| `f` | narrow the feed to results, errors, and diffs, and back |
| `m` | hold the screen still, as `GAUNTLET_NO_ANIMATION` does: the glyph that turns while an agent is thinking holds one frame, and with no event and no key the screen repaints every thirty seconds. A second press clears it, but never turns motion back on for a run started with that variable (or `NO_MOTION` / `REDUCED_MOTION`) set. Works from inside the help overlay. |
| `r` | ask whether to run this same command again: on a finished run `y` starts it over, on a run still going `y` stops it first, and `n` or `esc` declines |
| `?`, `h` | help, with the list of unmerged branches; `q` / `esc` / `ctrl+c` close it |

Review glyphs: `·` pending, `▸` running, `✓` ok, `✗` fail, `⧖` timeout,
`⑂` merge conflict, `–` skipped, `␘` interrupted, `?` other. Runtime controls add
`⊘` disabled, `‖` paused, `○` unscheduled. A review an
immediate stop (`q`, the second `Ctrl-C`) reached before it started keeps its
glyph, and counts as "not started" here and in the end summary, not as
interrupted. One that finishing (`s`) left out is not counted. A review that has
finished at least once carries its count after the name, as in `sec ×3`:
every finish counts, whatever its outcome.

### Runtime controls

Press `c` in a `--tui` run. Use `1` through `4` or `tab` and `shift+tab` to
switch tabs. Move with `up` / `down` or `j` / `k`, filter with `/`, and press
`enter` on a row to open its actions. `i` shows row details, `H` shows the
last 64 recorded control changes, and `?` lists shortcuts. Press `c` from
the row list to return to the dashboard.

In a multi-directory run, use `[` and `]` to cycle through directories. The
panel header shows the selected path and position, with a status of Loading,
Running, Paused, Finishing, or Finished. Each directory has its own review
schedule, agent pool and routes, worker count, settings, and action history.
A finished directory is read-only while others can keep running. A
dashboard-wide finish makes all controls read-only. The main dashboard
continues to show run-wide totals.

| Key | Tab | Scope |
|---|---|---|
| `1` | Reviews | Enable or disable a review, pause or resume it, change its weight, queue it once or next, skip one occurrence, retry its latest failure, or set split count or paths. |
| `2` | Agents | Add, enable, disable, pause, resume, drain, or remove an agent. Set weight, concurrency limit, model, effort, token budget, or failure threshold. Set preferred, pinned, excluded, or fallback agents for a review, commit, or conflict resolution. |
| `3` | Workers | Pause, resume, or drain an isolated worker, change the worker count, or press `f` to show only the selected worker's feed. |
| `4` | Settings | Control dispatch, run limits, and adaptive policies. Reset live overrides or export a command. |

On the dashboard, `space` holds the feed in place while output collects and
reviews keep running. In Settings, `p` pauses or resumes dispatch for the
selected directory, including reviews waiting for an agent. Work already in
flight can finish. To pause one review or agent, choose `pause` from its
actions and enter a duration such as `10m`. Leave it blank to pause until
you resume.

In Reviews, press `g` to switch between individual reviews and sets such as
`all`, `project`, and bundled sets. Press `enter` on a set to enable, disable,
pause, resume, or skip one occurrence of its eligible members. Startup
exclusions still apply.
Disabling a review removes its unstarted occurrences in a non-stacked run.
Stacked runs skip disabled layers in place. Enabling a review or changing its
weight changes the next loop built. Use `next` to move a pending occurrence
forward or queue one if none is pending. Agent eligibility and routing
changes apply to future assignments. Adding an agent requires an installed
executable. Agent types that require startup opt-in still require it.
A failed launch's provider retry delay, including an HTTP `Retry-After` date,
can put the agent on cooldown for up to 24 hours.
Rate-limit errors without a usable delay use the normal backoff, capped at two
minutes. `clear cooldown` clears the timer. The failure threshold counts
consecutive failures. Use `0` to disable it or `resume` to clear both the
cooldown and the failure streak.

Review details show queue positions and wait reasons, agent eligibility,
pending or active merges, retained conflict branches, and up to the five
latest retained results with status, elapsed time, and line counts when
available. Queue, eligibility, and branch lists show up to five entries per
list and count any omitted entries.

In Workers, use `+` / `-` to resize, or choose `jobs` and enter a count from
1 to 64. A worker that is paused or draining can finish its current review.
An in-place run can add workers at the next loop boundary if the checkout
qualifies for isolated worktrees. `--continue-sessions` limits the run to one
worker. Stacked PRs keep their original layer order and reject worker controls.
A worker that cannot be created shows its error and can be resumed; without a
dashboard, a run left with no worker ends with exit code 1.
See [Parallel reviews](RUNS.md#parallel-reviews) and
[Stacked pull requests](RUNS.md#stacked-pull-requests).

Press `f` on a numbered worker to return to the dashboard with the feed
filtered to that directory and lane. Changing the controls selection
leaves the feed filter in place. Press `f` on the same worker again or
`esc` at the dashboard's live edge to restore all lanes.

To finish all directories, return to the dashboard and press `s`. New starts
stop, running reviews finish, and the configured commit, publication, and
merge steps complete before exit.

#### Live settings

Select a Settings row and press `enter` to open its actions.

| Setting | When it applies |
|---|---|
| Attempt timeout, retries | Timeout applies when an attempt starts. The retry limit is checked before retries. Use a positive duration such as `30m` for the timeout (`0` is refused: an attempt always has a cap), and a retry count from 0 to 5. |
| Time, token, and cost budgets | Stop new work when elapsed time, reported tokens, or measured and estimated USD reaches the limit. Set a budget to `0` to disable it. A launch reporting the full token ceiling on its own can be stopped. The USD budget also blocks new work when any attempt remains unpriced. Active work can exceed the remaining budget. |
| Max loops, max reviews, finish loop, extend | Limit future loops or cap reviews when a loop is built. Finish loop allows the open loops to complete. Extend adds to a finite loop limit. |
| Scheduled resume | Resume dispatch at a future RFC 3339 timestamp such as `2027-01-15T09:00:00Z`. Enter `0` or `off` to clear it. |
| Temporary jobs limit | Enter a count and duration such as `2@10m` to cap workers temporarily. Enter `0` or `off` to clear the cap. |
| Adaptive priority | Build non-stacked loops with reviews that recently changed files earlier in the schedule. |
| Reduce frequency on no changes, skip unchanged paths | Run every other loop after a no-change result on the same tree, or skip while relevant paths remain unchanged. Both compare the same prompt and path scope. |
| Reduce jobs under memory pressure | Temporarily halve the worker limit, rounded down to at least one, when the host reports memory pressure. |
| Stop after unchanged loops | Stop after the specified number of consecutive completed loops leave the tree unchanged. Enter `0` to disable it. |

With `--dirs`, each directory checks its own live limits. Elapsed time uses
the shared run start, and the token limit reads the shared token total across
all directories. Editing the token limit changes the selected directory's
threshold against that total. Measured and estimated costs are tallied per
directory.

For USD estimates, select a **Cost rate** row in Settings and press `enter`.
Rates apply to the tool and model on that row. A tool-only row covers its
default model, and effort variants share a rate. Enter one of these values.

- `tokens:3,15` prices input at $3 and output at $15 per million tokens.
  It requires reported input and output counts. Cached input counts once
  at the input rate.
- `flat:0.025` estimates $0.025 per launch or ACP prompt, even without
  token counters.
- `off` removes the rate. Earlier estimates stay recorded.

A launch's reported USD charge takes precedence over a configured rate.
Review, commit, and conflict launches count. Cost details show measured USD,
estimated USD, and the number of unpriced attempts. Setting a rate can price
earlier unpriced launches for that tool and model. A token rate uses available
counters, while a flat rate also prices launches without counters. These totals
rely on what agents report and the rates you enter.

Hot reload and crash resume restore saved live controls and cost accounting
along with the run's queue and results. A restored pause stays in effect until
resumed or its timer expires. Agent routing restrictions survive even when a
saved agent is unavailable. Adaptive review observations rebuild from new
results. Reset restores launch limits, clears live routing and scheduling
overrides, and preserves completed work, cost rates, usage totals, and prior
action history. The live USD budget returns to off.
Occurrences removed from the current queue stay removed.

`copy command` sends a fresh-run command to a terminal that supports OSC 52
clipboard writes. Both it and `save preset` export the selected directory as
a single `--dir` run. They reject recognized credentials, invalid characters,
and live settings the CLI cannot reproduce, including:

- Active run, review, agent, or worker pauses, agent cooldowns, queued
  one-time reviews, pending stacked skips or finish-loop requests, and
  an already exhausted launch loop limit on a resumed run.
- Per-review paths, live agent routing, per-agent limits, budgets, and failure
  thresholds, and non-default weights when multiple agents would be exported.
- A live USD budget, configured cost rates,
  adaptive policies, scheduled resume, or a temporary worker limit.
  A lone isolated worker also cannot export as `--jobs=1`, which starts
  in place.

Export requires at least one selected review and one exportable agent spec
with no duplicate effective specs. Timeout and runtime must use whole
seconds, and the attempt timeout must be positive.

### Saved dashboard presets

Use `save preset` in Settings, then run `gauntlet --preset NAME`. Presets
live under `presets/NAME.json` in the state root. The directory and file must
be private and owned by the current user. Names use 1 to 64 letters, digits,
underscores, or hyphens and must start with a letter or digit.

A preset stores the checkout, reviews, built-in agents, and supported CLI
settings. Custom commands, executable overrides, prompt instructions,
publishing, and sandbox overrides cannot be saved. Startup confirmation
is required for each run. Pass `--yes` explicitly for unattended runs. Use
`--dry-run` to preview the schedule or `--tui=false` to run without the
dashboard. The only other startup overrides are `--no-color`, `--json`,
and `--output`. Presets start a fresh run without live pauses, routing,
cooldowns, queue edits, or usage totals.

## Web UI

`gauntlet web` serves the browser UI on loopback (design and API:
[Web UI](WEB.md)). It prints an address that signs a browser in as long
as the server runs, and opens the browser at a one-time one; `--no-open`
suppresses that, and `--json` never opens it (the ready line is for
scripts). The directory defaults to `-C/--dir`, else where the server was
started; type another path and choose **Reload config** to read it. Outside a git repository the Reviews list shows the bundled reviews
only, with a warning, instead of walking the whole tree.

The page has two modes, **Configure** and **Run**, and a launch bar
that stays at the bottom of Configure.

- **Reviews**: one row per review, in one flat list. A set chip (`quick`,
  `standard`, …) narrows the list to that set, and **Select all shown** /
  **Clear all shown** act on the rows left. The search box is semantic
  over a curated per-review vocabulary (name, summary, goal, sets,
  keywords, natural requests (`ui appearance`, `batch performance`), and
  a layman line). Intent phrases therefore find reviews their names would not.
  Selecting a review opens a detail column: what it checks in plain
  words, its sets, and the exact prompt it would receive.
  **Suggest reviews for this repository** previews the file-signal
  suggester's picks (each with its reason and weight); tick which to
  include and Apply makes them the selection, clearing every other
  review. The default suggester previews for
  free; an agent suggester runs only at launch. **Let the suggester choose
  at launch** is `--suggest`: selected reviews run as well, so turning it on
  clears the selection when every review is selected.
- **Agents**: the installed agents with model/effort pins, and
  `--continue-sessions`.
- **Options**: the same options as the flags below, each with its flag
  name and one sentence on what it does. The options that remove a
  protection (`--no-sandbox`, `--yolo`, `--yes`, `--sandbox-write`) sit
  in a red **Fewer safeguards** box. A **Target branch** selector for a
  branch other than the current checkout shows the `git worktree add` +
  `gauntlet -C` commands to review it (gauntlet reviews the checked-out
  tree; there is no branch-ref mode) and blocks Start run until switched
  back.
- **Launch bar**: one sentence saying what the run will do, the exact
  argv, the reason it cannot start yet when one exists, **Dry run**, and
  **Start run**. Start run asks for confirmation first when more than 30
  reviews are selected, when `--no-sandbox` or `--yolo` is on, or when
  the run pushes or opens pull requests.
- **Run** (after Start run): progress against the scheduled total,
  finished/failed/running counts, an agents table, review outcomes, and
  the feed over SSE, with **Pause** (holds new reviews; running ones
  finish), **Resume**, **Finish current reviews, then stop**, and
  **Stop now** (two-click hard cancel). Failures are red in the state,
  the bar, the lists, and the tab title, which also carries the progress.
  Pause feed is view-only.

Run history stays in the terminal for now: `gauntlet runs` and
`gauntlet show`.

## Options

Path values (`--dir`, `--dirs`, `--log`, `--prompt-dir`, and the path half of
`--bin TOOL=PATH`) expand `$VARIABLES` and a leading `~` before use. A `$VAR`
that is unset or empty is a usage error rather than expanding to nothing.
Directory flags require an existing directory. `--log` may create a file
in an existing parent directory, but refuses symlinks and non-regular files.
Directory and log path errors exit 2, with the flag name and a pointer to `--help`.
An explicit empty `--append`, `--prompt-dir`, `--log`, `--paths`, `--split`, `--preset`, `--show-prompt`, `--merge-into`, `--jobs-target`,
`--pr-base`, `--push-remote`, `--update-repo`, `--suggest-agent`, `--exclude`,
`--agents`, or `--dirs` is refused the same way `--dir` is.
An empty `--reviews` is refused too, and by the run rather than by the parser, so
that it cannot quietly expand to every review: nothing was filtered, and the
message names the flag.

A shorthand takes its value glued on, spaced, or with an equals sign: `-j3`,
`-j 3`, and `-j=3` are the same flag. Switches do not combine: write `-c -p`,
not `-cp`. A flag that needs a value refuses a following `--flag`, so
`--log --once` is a usage error rather than a file named `--once`; write
`--log=--once` when that is the value.

Durations are whole days, hours, minutes, and seconds, largest unit first:
`90s`, `30m`, `1h30m`, `2d`. A bare number is seconds.

### Choosing reviews

| Flag | Default | Purpose |
|---|---|---|
| `-r, --reviews LIST` | all | Reviews and/or set names to run. The `-review` suffix is optional (`sec` means `sec-review`). Naming one twice, also through two sets that share it, runs it twice per loop. Repeatable. |
| `-x, --exclude LIST` | none | Reviews and/or sets to skip. Repeatable. |
| `--append TEXT` | none | Append a custom instruction to every review prompt. It remains subject to the ground rules and containment. Capped at 4 KiB: the text is pasted into every review prompt, so a longer value is refused rather than dispatched. Also shown by `--show-prompt`. |
| `--paths LIST` | whole tree | Scope every review to these paths, relative to the reviewed directory. An entry may be a single file (`scripts/bolide.py`), a directory (everything under it), or a glob; comma-separated and repeatable. The agent still works from the full repository for context (the scope is prompt-enforced, not mechanical) but is told to report findings on and modify only the listed paths. An explicit empty `--paths` is refused, as is an entry that is absolute, climbs out with `..`, names `.` or `~`, carries a line break, a backtick, or more than 200 characters: the entries are pasted into the prompt as instructions, so one that is not a path is refused where the operator can see it. |
| `--split REVIEW=N` | none | Run each pass of REVIEW as N copies at once instead of one. At the start of each loop the runner lists the tree, cuts it into N parts of similar size (whole directories where they fit, their subdirectories where one is too big), and gives each copy one part as its `--paths` scope, so the copies edit disjoint files and their merges do not collide. The cut is logged as `Split: REVIEW part K/N: ...`. A part with no files does not run and is recorded as skipped. Weight still counts passes: `-r sec,sec --split sec=3` is two passes of three copies each. Needs `--jobs N` or more; refused with `--paths`, whose scope the parts replace, and with `--stacked-prs`. The name may omit `-review`; a set name (`--split cpu-performance=3`) splits each review in the set, and a review that a set and its own name both split keeps the larger count. Only source files are divided: config, docs, and other non-code files are in no copy's part unless the tree has no code. A directory too wide to name file by file stays in one part, and the others are still split. Repeatable. |
| `--max-reviews N` | unlimited | Cap on reviews per loop. The cut happens after the seeded per-loop shuffle, so `--seed` replays exactly which N ran and different loops of one run sample different reviews. A review scheduled twice (weighting) fills two of the N slots when the shuffle places both inside the cut. With `--stacked-prs` each ordered pass is truncated to its first N entries, so at most N PRs per loop. A value at or above the schedule length changes nothing. |
| `-s, --suggest` | off | The built-in file-signal suggester picks relevant reviews and assigns 1–3 passes from accumulated evidence and review history. Read failures and repeatedly unproductive reviews retain one pass. An explicit `--suggest-agent AGENT` uses that agent to inspect the repo and assign each a weight of 1–3 passes per loop according to expected review value. Weight 0 skips a review. The preview shows repeats as `(x2)` or `(x3)`. Anything named with `--reviews` is also scheduled: naming a review once adds one pass to its suggested weight. `--reviews suggest,sec` says the same thing. Older agent output without weights schedules one pass per pick. The step runs before the schedule exists, so it runs under `--list` and `--dry-run` too. `--max-reviews` caps the resulting schedule, including repeats. |
| `--suggest-agent AGENT` | `gauntlet` | Agent to run the suggest step, or `gauntlet` to choose from file signals without a model: it costs no tokens and answers in milliseconds. It ranks reviews using source languages, import declarations, capability markers, typed package fields and build metadata, changes in the last 90 days, and past review outcomes. Each specialized review needs its own evidence: agent rules do not imply skills or prompts, a CLI does not imply a visual UI, and a Dockerfile does not imply Kubernetes. DDD selection recognizes model building blocks, guarded domain operations, and constrained value construction in implementation code; a `domain` directory or repository class alone is insufficient, and comments, quoted text, and test fixtures do not establish this subject. The game, graphics, and machine-level performance reviews each need evidence of their own subject (shader sources, graphics API draw calls, GPU timestamp queries, an engine project or engine code, a fixed-step or frame loop, a multiplayer library, SIMD intrinsics, a large compiled source tree with a build system, CI or a pre-push or pre-commit hook beside tests); an ordinary word such as a save-game name, a socket, a window library, or a graphics API header that GPU compute also includes counts only beside a second, independent piece of evidence. Source files alone, a canvas, WebGL detection, images, a thread pool, OpenMP threads, or GPU compute propose none of them, an engine project alone does not propose the GPU cost, GPU timing, or hot-path reviews, and neither an engine file in a test, fixture, example, sample, demo, template, or `external` tree nor game, graphics, or machine-level code in a fixture, example, sample, demo, template, or `external` tree or a test directory counts for any of them, unless that code's file is a test by its own name or every source file sits in such trees. Missing documentation or source-tree tests can justify documentation and test-coverage reviews; missing CI does not imply release contracts. Dependency, build, scratch, and bundled compiler trees are excluded from both git listings and walks. It still cannot judge the consequences of a defect as an agent can. |
| `--suggest-timeout DUR` | `30m` | Timeout for the suggest step. Requires `--suggest` or another way of asking for it (`--suggest-agent`, `--reviews suggest`). |
| `--prompt-dir DIR` | bundled | Use `*-review.md` files from DIR instead of the embedded set. |

Sets: `all`, `project`, `quick`, `standard`, `security`, `frontend`,
`backend`, `agents`, `shipping`, `devops`, `3d-graphics`, `gpu-performance`,
`cpu-performance`, `perceived-performance`, `game-development`, `build-ci-speed`,
`ocd`. A `*-review.md` file
in the reviewed tree is picked up automatically and overrides a bundled prompt
of the same name. A bare word that is a set name selects the set, so a project
review whose stem is a set name (`security-review.md`) is reached by its full
name (`--reviews security-review`); this holds for every set name.

Use `-r perceived-performance` to trace input through visible feedback to the
next usable action, including cold, cached and mispredicted loads. For a
focused pass use `-r responsiveness,prefetch`. Both belong to `frontend` and
`responsiveness` also belongs to `game-development`.

Preview built-in picks with `gauntlet --suggest --list`. Interactive views or
input handling suggest `responsiveness`. Client navigation, UI data hooks,
explicit prefetching or data loading alongside a UI suggest `prefetch`.
A cache or HTTP client alone selects neither. The reviews use existing
traces and flag missing measurements unless a workload is authorized.

Use `-r power` (also in `cpu-performance`, `frontend`, and `game-development`)
to audit CPU C-states, timer wakeups, idle burn, wake locks, radio/storage
power tails, and efficiency-core scheduling. Explicit power/wake-lock APIs or
periodic timers in interactive or concurrent code suggest `power-review`.

TDD suggestions require production source, contract evidence, and an existing
test runner. Native Go/Rust modules, framework imports, and recognized test
configuration or commands can establish the runner; dependency names and
placeholder scripts cannot. The review verifies that the runner actually works
before changing code.

### Choosing agents

| Flag | Default | Purpose |
|---|---|---|
| `-a, --agents LIST` | auto-detect | `tool`, `tool:model`, `tool@effort`, or `tool:model@effort` entries (`claude:opus-5@xhigh`, `codex@medium`); `mixed` (also `all` or `random`) means every installed agent eligible for auto-detection; opt-in agents must be named explicitly. The model id and effort level are passed to the agent verbatim: gauntlet cannot know which pairs a third-party agent serves, so an unserved value fails at launch. The part after the **last** `@` is the effort, since `:` and `/` occur inside model ids; a model id that itself ends in `@something` therefore cannot be written without an effort. Only `claude`, `codex`, `opencode`, `microagent`, and defined agents with an `effort` list (or an `{effort}` placeholder) accept an effort; the rest refuse at startup. OpenCode 2 requires a model when an effort is specified. Repeatable. |
| `--bin TOOL=PATH` | none | Run an agent from a specific executable. Repeatable, or comma-separated: a comma ends an entry only when another `TOOL=` follows it, so a path may hold one. |
| `--agent-cmd NAME=ARGV` | none | Define an agent gauntlet does not ship, for example `myagent='myagent -p {prompt}'`. Repeatable, or comma-separated by the rule `--bin` follows, so an argv may hold commas; `~/.local/state/gauntlet/agents.json` makes it permanent. |
| `--continue-sessions` | off | Resume each agent's session between reviews (reuses context, bleeds context). Conflicts with `--jobs > 1` and `--stacked-prs`, which require fresh agent sessions for isolated reviews. |

#### Selecting the model for `zcode`

`zcode` is the ZCode CLI, run as `zcode --mode yolo -p PROMPT`. It has no flag
for a model or a reasoning effort and exits on an unknown flag, so
`zcode:MODEL` and `zcode@EFFORT` are refused at startup: a review runs on
whatever model ZCode itself starts a new session with. That default is chosen
in ZCode, and there is no per-run override.

- **Pick the model in ZCode.** The default ZCode saves is
  `config.defaultModelSelection` in `~/.zcode/v2/provider_config.json`, the
  field `zcode login zai` (or `bigmodel`) writes, for example
  `{"providerId": "account:zai-individual-coding-plan", "modelId": "GLM-5.3", "options": {"reasoningLevel": "high"}}`.
  The reasoning level has to be one the model offers. Otherwise ZCode ignores
  the entry without a word and takes the first model of the first provider in
  its own registry, which is also what a run gets when no default is saved.
- **Use a terminal API key alongside ZCode Desktop.** A coding plan is offered to a terminal
  session only when the credential store ZCode shares with the desktop app
  carries a terminal sign-in for it: an `account-provider:<plan>:identity`
  entry and an `…:auth-source`. `zcode login zai` (or `bigmodel`) writes them
  through a browser sign-in. It also refreshes the OAuth session the desktop
  app is holding, since both sides read one store. An API key touches no OAuth
  entry. In a build that ships the TUI it is `/login zai-coding-plan-api-key
  <key>`. The desktop app's bundle ships no TUI. `zcode tui` fails because
  the `@zcode/tui` package exists only in ZCode's single-executable packaging,
  which no release asset provides. With that bundle the equivalent is
  writing the three entries the CLI reads: `identity` = `key-` plus the first
  24 hex of SHA-256(key), `auth-source` = `manual`, and the plan's
  `…:account:<identity>:api-key`, sealed with the store's own cipher. The
  terminal then bills the key while the desktop keeps its OAuth session.
- **Swap the executable for one run.** `--bin zcode=PATH` keeps the argv and
  runs another program in its place.

#### Optional macOS launcher for the Desktop-bundled CLI

If `zcode --version` already works on your `PATH`, use that CLI directly.
For a Mac with ZCode installed at `/Applications/ZCode.app` and no terminal
command, the [example launcher and Keychain preload](../examples/zcode/macos/)
run the bundled CLI with the app's embedded Node and provider catalog.
The preload lets it read the configured terminal credentials. Configure the
API key separately as described above.

From the repository root, install both files together and check the launcher:

```sh
mkdir -p "$HOME/.local/bin"
install -m 755 examples/zcode/macos/zcode "$HOME/.local/bin/zcode"
install -m 644 examples/zcode/macos/zcode-keyring.cjs "$HOME/.local/bin/zcode-keyring.cjs"
export PATH="$HOME/.local/bin:$PATH"
zcode --version
```

ZCode keeps its session store, settings, and credentials under `~/.zcode`,
which the sandbox grants, and every review leaves a session in its history.

### ACP sessions

These agents are driven over the Agent Client Protocol (ACP) when the
installed CLI has the entry point: OpenCode 2, Kimi, Gemini, Qwen, Grok Build,
Cursor, Copilot, and dsh, plus Codex and Claude through installed `codex-acp`
and `claude-agent-acp` adapters, which gauntlet never downloads. The ordinary
CLI is used instead for:

- any `--bin` override of Kimi, Gemini, Qwen, Grok, Cursor, Copilot, Codex, or
  Claude;
- an explicit Codex effort, passed to `codex exec` as a
  `model_reasoning_effort` configuration override;
- Claude efforts other than low, medium, high, and max;
- Copilot's `auto` model or an explicit Copilot effort;
- Kimi's legacy ACP with a pinned model, and most servers identifying as `Kimi
  Code CLI`, which have reported failed provider turns as successful ACP
  responses. The verified Python 1.49.0 through 1.51.0 servers are allowed
  when they advertise their matching capabilities. The archived Python
  `kimi-cli` 1.52.0 launcher is rejected: it prints a deprecation notice
  without running prompts.

Copilot must be selected explicitly; an existing custom `copilot` definition
takes precedence.

Cursor's pinned models are passed on its command line, and Gemini, Qwen, and
Grok take theirs through CLI flags; Grok also confirms its selection through
ACP. A model or mode set through ACP that the agent does not confirm fails the
launch. Older adapters can set advertised modes and models through ACP's
legacy methods.

A new session falls back to the ordinary command before the prompt is sent
when the server does not support the protocol version, initialization, or
configuration, when dsh's ACP catalog rejects the selected model, or when a
Kimi server is not one of the verified versions. A continued session never
switches protocols: it fails instead. Under `--continue-sessions` an ACP
server must advertise session resume or load, or the ordinary command is used
from the first review.

If session creation requires authentication and the agent advertises a cached
login without naming a different default, gauntlet requests it once and
retries; it never sends credentials or starts an interactive login. Cursor
loads an existing login when its ACP server starts, so run `cursor-agent
login` beforehand if session creation reports authentication is required. A
new Copilot session that reports authentication required falls back to the
ordinary command before prompting, for older versions whose ACP mode cannot
use a configured provider.

ACP sessions run under the same sandbox, timeout, and process-group cleanup as
other launches, and permission requests are approved once. OpenCode 2 uses a
private server rather than its background service, so its work stays in the
supervised process tree. When an ACP agent reports usage only in its prompt
response, the token budget receives that count when the prompt ends; live
enforcement still depends on any session store the agent writes while it
runs.

### Execution

| Flag | Default | Purpose |
|---|---|---|
| `-C, --dir DIR` | cwd | Directory to review. |
| `--dirs LIST` | none | Review several directories in parallel. Comma-separated and repeatable; quote a glob (`--dirs '~/src/*'`), since one the shell expands arrives as separate words and is refused. The absolute path of an existing directory is taken as written, so its name may hold `$` or pattern characters (`[slug]`); a relative one is, when the pattern matches nothing else. Two directories of one git checkout are refused, because their agents would share its working tree: pass the checkout with `--dir`, and `--paths` for the parts of it. Conflicts with `--dir`. Also accepted as `--target-dirs`, the name the Python tool used. |
| `--preset NAME` | none | Start a fresh run from a [saved dashboard preset](#saved-dashboard-presets). |
| `--retries N` | 2 | Reruns of a failed review on the same agent, waiting longer each time (5s, then doubling, jittered, capped at 2m). A value above 5 is clamped to 5 with a warning. Each retry starts from the same tree the first attempt saw. A run that exhausts them still falls back to another agent. Retries and fallback require a restorable starting tree; unavailable snapshots (including outside Git) or failed restoration stop them. Timeouts are never retried, and neither is a command that would not build: the same argv would fail the same way, so that goes straight to the fallback. Retries and fallback stop when a run budget is exhausted, including during backoff. |
| `-j, --jobs N` | 1 | Parallel lanes **per directory**, capped at 64: a larger value is refused (each lane sizes a slice entry, a goroutine, and an agent process); >1 uses N persistent worktrees and merges back. A lane that has run its reviews of one loop starts its reviews of the next without waiting for the other lanes, so loops overlap; a review never runs twice at once, so a lane whose next review is still running in an earlier loop waits for it. With `--dirs`, the agents running at once are `jobs x directories`. Above 1, without `--jobs-target`, the run needs a repository with at least one commit and no uncommitted changes to tracked files, which it refuses to start without: commit or stash first. Untracked files are fine, and stay out of the review. |
| `-t, --timeout DUR` | `30m` | Per-review timeout (`90s`, `30m`, `1h30m`, `2d`). |
| `--runtime DUR` | unlimited | Elapsed-time budget for the whole run, measured on the monotonic clock so an NTP step or a manual clock change cannot exhaust or extend it. |
| `--token-budget N` | unlimited | Stop starting reviews once reported tokens total N across all loops, lanes, agents, and directories. A launch reaching N on its own is stopped as `OVER BUDGET` and not retried. Other in-flight reviews finish and final commit and merge steps still run. The live cap uses machine-readable usage or transcript counters, including transcripts when `--stream=false` and a reader is available. Commit and conflict launches add their reported tokens to the total. The suggest triage and the standalone commit offered for a dirty tree are capped live as helper launches: one shared ceiling of 250,000 reported tokens per step covers every agent tried, lowered to this budget when it is smaller, and their spend joins the total. Missing counters can undercount, so this is not a hard provider spend quota. |
| `--usage-cmd CMD` | none | Command whose stdout is the percentage of the provider's usage window already spent. Split on whitespace and executed directly, so no shell parses it; a value that splits into nothing is a usage error, and so is a first word that does not resolve to an executable on the absolute-only `PATH`. Used only with `--usage-limit`. A probe that fails once the run is under way is reported and ignored, since a ceiling that ends a run on a transient error is worse than none. The probe runs under the ambient locale, and its answer is read in the host's number format: a comma decimal point (`85,5`), grouped thousands (`1.234,5`), and a percent sign after a space all parse. |
| `--usage-limit PCT` | unlimited | Stop starting reviews once `--usage-cmd` reports this percentage or more. The two are used together or not at all: either alone is a usage error. Running reviews finish, then the configured commit, push, publication, and merge steps complete before exit. |
| `-1, --once` | off | One loop, then stop. Conflicts with `--max-loops`. |
| `-n, --max-loops N` | unlimited (1 with `--stacked-prs`) | Stop after N loops. With `--stacked-prs`, omitting the flag is one pass; an explicit `0` is unlimited passes, each continuing from the previous pass's last pushed tip. |
| `--seed N` | random | RNG seed for review order and agent picks, recorded in the journal so a rerun can replay it. Accepts a nonnegative decimal value or a `0x…` hex literal, with `_` allowed between digits; a leading zero is decimal, not octal, so `--seed 010` is ten. `0` derives one from the clock. A headless run prints the effective seed on a `seed N, rerun with --seed N` line after the `gauntlet <version>, run <id>` banner (and any auto-detect or mode line), so a run started without `--seed` reports the one that replays it, but only an explicit value replays on its own: a derived seed differs every run. One seed drives the whole run, the suggest step's agent order included, and a hot reload carries it across the exec. |
| `-c, --commit` / `-p, --push` | off | In sequential mode, an agent commits after each review on the current branch, optionally pushing it. In parallel mode, the runner commits and merges each review; the optional agent commit step runs when a loop ends, while lanes that have moved on to the next loop keep reviewing. The runner removes the lines that credit an AI tool from the agent's commit message: `Co-authored-by` and `Assisted-by` with a known tool's name or address, `Generated-by`, `Made-with`, session links (`Claude-Session`, `Amp-Thread-ID`), and `Generated with <tool>`. A person's co-author line stays. Neither flag merges into another branch. |
| `--resolve-conflicts` | on | When a review's branch will not merge, an agent resolves it in a scratch checkout and the result is merged. A resolution the agent finished but the merge then refused is kept on its own branch, named in the log with the command to land it, because that commit is the only copy of the resolver's work. Under `--yolo`, a push whose `pull --rebase` fails merges the upstream into the local tip in a scratch checkout instead, the same agent resolves any conflict, and the branch fast-forwards to that merge before the push. Off (`--resolve-conflicts=false`) keeps the branch unmerged for a human, which is the older behavior. `--yolo` forces it on. |
| `--jobs-target BRANCH` | none | With `--jobs N` (N > 1), squash each review onto the named existing local branch. Use `HEAD` to pin the branch checked out at startup in each repository. Merges run in a detached checkout. This checkout's branch, HEAD, index, and files stay as they are, including when it is on the target branch or switches away later. While it or a linked worktree is on the target, that branch ref waits and the commits sit on `refs/gauntlet/jobs-target/<branch>` until no checkout is on it. `--push` requires a configured upstream on a remote and pushes that upstream after each landing. Conflicts with `--merge-into` and `--stacked-prs`. |
| `--merge-into BRANCH` | none | After each loop, merge this branch's committed work into BRANCH, an existing local branch, in a scratch checkout so your own is never switched. Needs `--commit` or `--push`, since only committed work merges. Untracked files do not block it, matching `--jobs`. A dirty tree, or one whose git status cannot be read, is refused rather than reported as merged. A conflict aborts, leaves both branches untouched, and makes the run exit nonzero. |
| `--stacked-prs` | off | Run the selected reviews in their configured order, using one isolated worktree at a time. Every changed review is committed, pushed, and opened as a PR against the preceding changed review. Nothing is merged and the original checkout is untouched. This mode owns commits and pushes, forces `--jobs 1` (a larger value is ignored with a warning), and conflicts with `--commit`, `--push`, and `--merge-into`. Default is one loop. `-n N` (or `-n 0` for unlimited) continues each later loop from the last pushed tip, reusing a retained checkout or creating a new worktree after a fully published pass. Already-applied fixes remain in the tree. Loop 1 keeps the historical `review/<NN>-<review>-<topic>` branch names; later loops insert the loop number. |
| `--pr-base BRANCH` | current branch name | Remote base for `--stacked-prs`. Gauntlet fetches `REMOTE/BRANCH` and starts the isolated worktree at that commit; the local branch and checkout do not move or need to match it. Requires `--stacked-prs`. |
| `--push-remote REMOTE` | `origin` | Remote receiving stack branches and identifying the GitHub PR repository. Gauntlet verifies a dry-run new-branch push before launching an agent. Requires `--stacked-prs`. |
| `--no-sandbox` | off | Disable the default kernel filesystem write sandbox for trusted runs. Independent of `--yolo`. |
| `--sandbox-write DIR` | none | Allow writes beneath an additional existing directory; repeatable. Relative paths resolve against each reviewed worktree; `~` and environment variables expand. A grant that is not an existing directory is a usage error, reported while parsing, as for the other path flags. Conflicts with `--no-sandbox`. |
| `--max-fixes N` | 10 | Distinct issues one review may fix; `0` removes the limit. The other caution rules still apply. The limit is prompt text, not enforced, and a review still ends at `--timeout`, so raise both together. Conflicts with `--yolo`, which has no limit. |
| `--max-fix-lines N` | 300 | Tell the agent to skip a fix that would change more than N lines in one file; `0` removes the limit. Prompt text, not enforced. Conflicts with `--yolo`, which has no limit. |
| `--yolo` | off | Drop the caution rules: no fix count or diff-size limit, public APIs may change. Containment is unaffected. It commits nothing on its own; it does answer yes to confirmation prompts, and it forces `--resolve-conflicts` on, ignoring `--resolve-conflicts=false` with a warning. |
| `-y, --yes` | off | Answer yes to confirmation prompts, including excluding the original checkout's uncommitted files from a stacked run. |
| `--semcode` | off | Build a semcode index before the loop, with the `semcode-index` helper; `gauntlet doctor` reports whether this machine has it. Without it a run stops with a usage error before it takes the locks, and `--dry-run` says so beside the schedule. |
| `--keep-runs N` | 200 | How many run journals to keep under `GAUNTLET_HOME`. A run files a journal and an index row, and at the end of every run the ones past the newest `N` start instants leave the listing, along with the day directories they emptied. The index row is dropped with the journal, so the listing never names a run whose journal is gone. The journal itself is moved to `pruned/`, not deleted, and the quarantine is bounded by the same `N`, so a run stays recoverable until `N` newer runs have replaced it: see [Backing up and restoring the state tree](RUNS.md#backup-and-restore). A journal a run still has open is never pruned, so a run sharing `GAUNTLET_HOME` with a longer one is not moved out of the listing while it is writing. A closed long run can already be outside the window when it finishes. `0` keeps every run. |

### Format

| Flag | Default | Purpose |
|---|---|---|
| `-o, --output FORMAT` | `auto` | Select `auto`, `text`, or `json`. `auto` stays text on a terminal and when piped, so an existing script that reads the human listing keeps doing so. An explicit value wins, and `--json` is that flag's `json` value on every command. JSON on a failure appends one error object as the last line of stderr. Text mode stays the human prose. |

### Output and modes

| Flag or subcommand | Purpose |
|---|---|
| `doctor` (subcommand) | Report installed agent CLIs and helper tools, the state root in use, the file agent definitions were read from, and which of the environment variables below this process actually saw. A variable set to empty is reported as `(empty)`, so it is distinguishable from one left unset. `GITHUB_TOKEN` and `GH_TOKEN` are reported as `(set)` and never as values, and a credential inside any other value (a password in an endpoint URL) is redacted, so a pasted transcript cannot leak one. A state root that is not a directory or cannot be written to is reported, since a run that cannot write it loses the journal. The local branches under `gauntlet/` are reported too: a run deletes a lane branch once its review lands, so what is left is a review whose merge conflicted or failed, whose commits no copy of the state tree holds. Stacked layers under `review/` are not listed, since a stacked run publishes each one as a pull request. Exits 1 if no agent is usable or the state root is unusable. |
| `-l, --list` / `--dry-run` | Show reviews and sets / the planned schedule, then exit. `--list` does not need an agent CLI on PATH; `--dry-run` does, because it names the agents a real run would launch. Neither launches a review, but both print the schedule that `--suggest` produces, so with `--suggest` the built-in file-signal step runs first, for free. Naming an external `--suggest-agent AGENT` calls that agent and spends its tokens; one that is not on PATH is a usage error (exit 2), like a missing `--agents` CLI. `--dry-run` also names the budgets, the landing or merge branch, and when the commit step runs. |
| `--show-prompt REVIEW` | Print the exact composed prompt an agent would receive. Does not need an agent CLI on PATH. |
| `--log FILE` | Also write all output to FILE. The file is created if it is not there; a symlink, a directory, a non-regular file, or a parent directory that is missing or is not a directory is a usage error (exit 2). |
| `-q, --quiet` / `--raw` | Discard agent output / bypass normal output processing, while retaining display sanitization, line-length limits, and secret redaction. Mutually exclusive. |
| `--stream` | On by default: agents that have a machine-readable mode are asked for it, giving live token counts and the reasoning/output split shown separately in the feed (`--stream=false` launches them as before). |
| `--no-color` | Disable color everywhere, the plain log and the dashboard/launcher both. The `NO_COLOR` environment variable does the same. |
| `--opencode-db` | Read OpenCode's SQLite session store for token counts. Without it opencode reports no tokens: its store holds every project on the machine, so it stays closed unless asked for. The linked Toktop reader supports both the OpenCode 1 and OpenCode 2 schemas and honors `OPENCODE_DB` and `XDG_DATA_HOME`. OpenCode 2 ACP also reports root-session usage after a prompt finishes. A build without SQLite refuses the flag. |
| `--tui` | Live dashboard on the alt screen, redrawing up to ten times a second by default (every thirty seconds under a motion accommodation). It is off by default: plain scrolling output stays in the scrollback and reads linearly, which is the path for screen readers and copied transcripts. Keys are in [Dashboard keys](#dashboard-keys). It needs a terminal on stdin and stdout, like `pick`: the dashboard reads keys, and a redirected stdin would hand it end-of-file and quit the run on the first tick. |
| `-V, --version` | Print the version. |
| `-h, --help` | Print the help screen, the flags below, and exit 0 (exit 1 if the screen cannot be written). `gauntlet help` is the same thing, and a command after it selects the topic: `gauntlet help runs` and `gauntlet runs --help` print only the usage line and flags of `runs`. `review` takes every flag, so its topic is the full screen. A word naming no command is a usage error (exit 2) rather than a plain `gauntlet help`, so a misspelling cannot exit 0 over a page of flags. A flag after the topic is a flag and not a topic word, so `gauntlet help runs --limit 5` prints the screen. |

### Updating

| Flag | Default | Purpose |
|---|---|---|
| `--hot-reload` | on | When this binary is replaced during a run (by `gauntlet update`, `make install`, or a rebuild), finish the reviews in flight and hand the rest of the loop to the new binary instead of exiting. A request to finish (`s`, Ctrl-C, SIGQUIT) or to stop (`q`, SIGTERM) made before the swap ends the run on the current binary instead. `--hot-reload=false` watches for nothing, so the run finishes on the binary it started with whatever replaces it on disk. |
| `--auto-update` | off | During a run, check for a new release shortly after start and every six hours, install it, and hand over at the next safe point like a hot reload (with `--hot-reload=false` the run finishes on the binary it started with). A failed check is reported and the run goes on. |
| `--update-repo REPO` | `maci0/gauntlet` | GitHub repository `gauntlet update` and `--auto-update` fetch releases from, as `owner/repo`. A URL or extra path segment is a usage error, and so is the flag on a run without `--auto-update`. |
| `--check` | off | Report the latest release without installing. |

Only the latest release is supported, and `gauntlet update` resolves
`releases/latest`; see [Supported versions](../CONTRIBUTING.md#supported-versions).
When the API refuses the request for its rate limit (403 or 429, 60 an hour
per address without a token), the tag is read from the
`github.com/OWNER/REPO/releases/latest` redirect instead, which that limit
does not cover; the asset and `checksums.txt` then come from that tag's
download URLs and are verified the same way. `GH_TOKEN` or `GITHUB_TOKEN`
keeps the request on the API.

An update keeps the binary it replaced beside the new one, as
`<binary>.previous`, with its SHA-256 in `<binary>.previous.sha256`, so an
install that succeeds and then misbehaves is rolled back by verifying the
copy against that digest, copying the current binary aside, then moving
the previous copy into place. A mismatched or missing digest stops the
rollback; a failed copy stops the replacement:

```sh
binary_path=$(command -v gauntlet) &&
  expected=$(cat "$binary_path.previous.sha256") &&
  if command -v sha256sum >/dev/null 2>&1; then actual=$(sha256sum "$binary_path.previous" | cut -d' ' -f1); else actual=$(shasum -a 256 "$binary_path.previous" | cut -d' ' -f1); fi &&
  [ "$actual" = "$expected" ] &&
  cp -p "$binary_path" "$binary_path.broken" &&
  mv "$binary_path.previous" "$binary_path"
```

A run in flight hands over to the restored binary at its next safe point, the
same way it hands over to a new one. The copy is replaced by the next update,
so it is the version before the last one and no further back.

### History

| Flag | Default | Purpose |
|---|---|---|
| `--limit N` | `20` | How many past runs to list in `gauntlet runs`. At least 1. |
| `--offset N` | `0` | Skip this many newest runs before the page. The table and the JSON document list the same page. An offset past the end prints no rows: the table says the page is empty, and the JSON document carries an empty list with `truncated` false. That page still rebuilds a missing index, so `history` matches a page that listed rows. It does not apply with `--restore`. |
| `--restore RUN-ID` | none | Put a pruned run back in the listing, by the id `gauntlet runs` names under "Pruned, still recoverable". The journal moves out of `pruned/` and its index row is written again, so `gauntlet show RUN-ID` replays it. A run that is not pruned (JSON kind `not_found`) exits 2; a run already back in the listing with nothing quarantined succeeds without moving anything, so a retry converges; a run held in both the listing and the quarantine, or one that has a crash checkpoint, is `conflict` (exit 2). Given twice, it is a usage error too: the last value would otherwise win and the id the first named would be restored by nobody. |
| `--fields LIST` | none | With JSON output, keep these fields of each run. Names are the keys of a `runs` record. An unknown name is a usage error (exit 2), and an empty value is refused. The flag does not apply to the error envelope or to `--restore`; that combination is a usage error. A field the row left out stays absent. |
| `--json` | off | Alias of `--output json`. On `gauntlet runs`, print the listing as one JSON object on stdout, for a script or a dashboard: `home` and `journals` (the state paths, with the home directory shortened to `~`, so a script expands the leading `~` before handing either to a tool), `runs` (the index rows, each the same fields the journal wrote, with every count a number rather than a humanized column, and an `args` argument a credential was stripped from reading `[redacted]` where the key was, since an operator's `--agent-cmd` names one), `pruned` (the ids `--restore` takes, all of them rather than the five the table names), and `history` (the state tree behind the rows: `journals`, `rows`, `disagreed`, `pruned`, `truncated`, and `agents`, how many custom agent definitions `GAUNTLET_HOME/agents.json` holds, so a restored tree can be checked against the copy it came from, and `presets`, how many saved dashboard presets the tree holds for the same check; every count but `rows` is one `gauntlet doctor` prints (text and JSON alike)). The same object also carries `items` (the same records as `runs`, narrowed by `--fields` when that flag is set), `total`, `offset`, `limit`, and `truncated` for the page. `history.truncated` counts journals cut mid-line and is not the page flag. Nothing else is written to stdout, and the table's legend and column layout are left behind, so a pipe carries the document alone. An empty listing is `{"runs": [], ...}`, not a message. With `--restore` it prints `{"restored": "RUN-ID"}` and does not add the page fields. Errors are unchanged, including the exit codes, with one exception: an `agents.json` that cannot be parsed, or a `presets/` directory that cannot be read, is reported on stderr and exits 1 rather than counting as zero, so a corrupt or unreadable copy is not read as a tree that had none. |

### Web

| Flag | Default | Purpose |
|---|---|---|
| `--port N` | `0` | `gauntlet web` listen port; `0` picks a free port. |
| `--host IP` | `127.0.0.1` | `gauntlet web` bind address: one concrete IP, never a wildcard or a name. Loopback only; the printed URL carries a token exchanged for a cookie, valid as long as the server runs, and every API route also passes a Host-header fence. |
| `--no-open` | `false` | Do not open the browser on startup. By default startup opens it at a one-time URL; `--json` never does. |

## Environment variables

None is required; unset, everything lives under `~/.local/state/gauntlet`, the XDG state directory.

| Variable | Effect |
|---|---|
| `TMPDIR` | The temporary directory agents may write in the sandbox, in place of `/tmp`. A relative value, or one naming a directory that does not exist, grants nothing and is not an error. `make test` sets its own scratch directory and ignores an exported value; override it on the make command line. |
| `XDG_DATA_HOME` | When absolute, OpenCode's `opencode` subdirectory is writable in the sandbox. |
| `XDG_STATE_HOME` | When absolute, its `gauntlet` subdirectory is the state tree unless `GAUNTLET_HOME` is set, and OpenCode's `opencode` subdirectory is writable in the sandbox. A relative value is ignored, as the XDG specification says. |
| `XDG_CACHE_HOME` | When absolute, OpenCode's `opencode` subdirectory is writable in the sandbox. |
| `XDG_CONFIG_HOME` | When absolute, OpenCode's `opencode` subdirectory is prepared before sandboxing. A relative value is ignored, as the XDG specification says, and `~/.config/opencode` is prepared instead. |
| `OPENCODE_CONFIG_DIR` | Overrides OpenCode's configuration directory, which is prepared before sandboxing. A relative value is ignored, as for the XDG bases above, and the `XDG_CONFIG_HOME`/`~/.config` default is prepared instead. |
| `GAUNTLET_HOME` | Root of the state tree instead of the XDG state directory (`$XDG_STATE_HOME/gauntlet`, else `~/.local/state/gauntlet`): the run journal, hot-reload handoff files, crash checkpoints, and `agents.json`. A tree left at `~/.gauntlet`, where the root was before, is moved to the XDG directory by the first command that reads it, in one rename, with a `Warning:` line on stderr naming both paths; `schema` and `version` do not move it. The move is skipped when this variable is set. Two trees are not merged: when the XDG root already holds something it is the one used, the old tree is left alone, and the warning repeats until that tree is removed. A rename that fails (another filesystem, a parent directory that cannot be created) leaves the old tree in use, and the warning repeats with the reason. A leading `~/` and any `$VAR` expand, an empty value counts as unset, and a relative path is resolved against the working directory once at startup. Refused at startup: a value whose `$VAR` is unset or empty, one naming something that is not a directory, and one still left a tilde (a bare `~`, or another account's `~user`), which would otherwise put the state tree in a directory called `~` beside the repository under review. `gauntlet doctor` prints the root in use, where it came from, and whether it can be written to. A root that cannot be checked (behind a file, a symlink loop, or a permission this process lacks) is not usable: the journal falls back to `.gauntlet` in the working directory, and a hot reload refuses to write its handoff there, so the run finishes in this process and the new binary is picked up at the next start. |
| `GAUNTLET_NO_ANIMATION` | Anything but empty, `0`, `false`, `no`, or `off`: the dashboard stops moving. The animated reasoning glyph holds one frame instead of cycling, and the screen stops repainting itself ten times a second: the frame changes when a review reports or a key is pressed, and otherwise every thirty seconds, so the clock and the timeout meters stay honest. The token count beside the glyph keeps updating, so an active agent still reads as one. The `m` dashboard key does the same from the screen, and never turns motion back on for a run started this way. Standard `NO_MOTION` and `REDUCED_MOTION` are also honored, in that order: the first non-blank name decides, so `GAUNTLET_NO_ANIMATION` set to `0`, `false`, `no`, or `off` turns the motion back on even when a desktop session exports `REDUCED_MOTION=1`, and an explicit false in `NO_MOTION` outranks `REDUCED_MOTION=1`. Left empty (or only whitespace) a name defers to the next one. |
| `GAUNTLET_TUI` | Anything but empty, `0`, `false`, `no`, or `off`: no alternate-screen painting. `--tui` is a usage error that names this variable (drop the flag for plain scrolling output), and `pick` is one that names the flags to compose instead. `gauntlet web` is a browser page, not a terminal painting, and is unaffected. |
| `GITHUB_TOKEN` | Optional. Sent only to GitHub by `gauntlet update` and `--auto-update`, for a higher API rate limit and for private release assets. |
| `GH_TOKEN` | Same as `GITHUB_TOKEN`, and wins when both carry a token. An empty value is ignored rather than counted as set, so `GH_TOKEN=` exported to clear a token does not mask a `GITHUB_TOKEN` the same environment also carries. |
| `NO_COLOR` | Any value but empty after trimming, `0` and `false` included: no color anywhere. Wins over the two below. An empty or all-whitespace value counts as unset. |
| `CLICOLOR_FORCE` / `FORCE_COLOR` | Anything but empty, `0`, `false`, `no`, or `off`: force color on, so piping through `less -R` keeps its palette. `CLICOLOR_FORCE` is read first: an explicit false in it turns color off even when `FORCE_COLOR=1`, and a blank one defers to `FORCE_COLOR`. |
| `TERM=dumb` | Disables color; even `CLICOLOR_FORCE` does not override it. Read like the two above, so any case and surrounding space are ignored. |
| `GIT_SSH_COMMAND` | Optional. The command git uses for SSH. Empty or whitespace-only defaults to `ssh`, which outranks a repository-local `core.sshCommand`; set it to use a different binary or options. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | OTLP/HTTP base URL. Set, a review run pushes spans to `/v1/traces` and metrics to `/v1/metrics` under it; unset, nothing is pushed and no connection is made (the OTel default of `localhost` is deliberately not used). Name the base, not a signal URL: userinfo, a query, a fragment, and a path already ending in `/v1/traces` or `/v1/metrics` are startup errors, since gauntlet appends the suffix itself. Credentials belong in `OTEL_EXPORTER_OTLP_HEADERS`. Any other non-empty `OTEL_EXPORTER_OTLP_*` variable is a startup error naming it, so nothing that would change this export is silently ignored; an empty or whitespace-only value counts as unset, as for every variable in this table. The signal-specific knobs this export does not read are refused the same way (`OTEL_TRACES_SAMPLER`, `OTEL_BSP_*`, `OTEL_METRICS_EXPORT_INTERVAL`, `OTEL_EXPORTER_OTLP_TRACES_*` and `OTEL_EXPORTER_OTLP_METRICS_*`, `OTEL_SPAN_*`, `OTEL_METRIC_TEMPORALITY_PREFERENCE`, and any `OTEL_EXPORTER_PROMETHEUS_*` beyond host and port), so a value carried in from a collector deployment cannot be silently ignored while spans go out on the fixed defaults. `OTEL_LOGS_EXPORTER`, the `OTEL_BLRP_*` and `OTEL_EXPORTER_OTLP_LOGS_*` variables, and `OTEL_PROPAGATORS` are not read: they reach agents unchanged, like every `OTEL_*` variable, for an agent that exports its own telemetry. What is exported: [TOKEN_TELEMETRY.md](TOKEN_TELEMETRY.md#metrics-and-spans). |
| `OTEL_EXPORTER_OTLP_HEADERS` | Comma-separated `key=value` request headers, values percent-decoded. Set with a plain `http://` endpoint whose host is not loopback (`localhost`, `127.0.0.0/8`, `::1`) is a startup error, so a token never crosses the network in the clear. A malformed entry is a startup error naming its position, never its value; `doctor` reports `(set)`. |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | Only `http/json`; any other value is a startup error. |
| `OTEL_SERVICE_NAME` | Resource `service.name`; default `gauntlet`. Outranks a `service.name` in `OTEL_RESOURCE_ATTRIBUTES`. |
| `OTEL_RESOURCE_ATTRIBUTES` | Comma-separated `key=value` resource attributes, values percent-decoded. `service.version` is always the binary's version. |
| `OTEL_SDK_DISABLED` | `true` (any case) turns the metrics endpoint and the OTLP push off whatever else is set, and skips the checks of the other `OTEL_*` variables. `false` (any case), `0`, `no`, or `off` name the enabled answer explicitly. Any other non-empty value (`1`, `yes`) is a startup error, so a mistyped off-switch fails loudly instead of exporting anyway. Empty counts as unset. |
| `OTEL_METRICS_EXPORTER` | Comma-separated list. `prometheus`: a review run serves its metrics at `http://127.0.0.1:9464/metrics` (Prometheus text format 0.0.4, or OpenMetrics 1.0.0 when spans are exported and the scraper asks for it; any other path is 404). `otlp`: they are pushed when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. `none`, alone: neither. Unset means both. Any other value, or `none` beside another, is a startup error. |
| `OTEL_TRACES_EXPORTER` | `otlp`, the default: spans are pushed when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. `none`: no spans, and agents get no `TRACEPARENT` from the run. Any other value is a startup error. |
| `OTEL_EXPORTER_PROMETHEUS_PORT` | Port of the metrics endpoint, 1 to 65535; default 9464. A port already taken, such as by another run on the machine, is one warning and the run goes on without the endpoint. The run holds the port, and agents inherit this variable unchanged, so an agent told `OTEL_METRICS_EXPORTER=prometheus` finds it taken: give that agent its own port in its own configuration rather than expecting the two to share one. |
| `OTEL_EXPORTER_PROMETHEUS_HOST` | The endpoint listens on `127.0.0.1` only. That value (or an empty one, which counts as unset) is accepted; any other non-empty value is refused at startup. |
| `OTEL_PROMETHEUS_TOKEN` | Bearer token the metrics endpoint requires from a scraper (`Authorization: Bearer …`); unset or empty, the loopback endpoint needs none. Reported as `(set)` by `doctor`, never as a value. |
| `OTEL_METRIC_EXPORT_INTERVAL` | Milliseconds between metric exports, a positive integer; default 60000. |
| `TRACEPARENT` / `TRACESTATE` | W3C trace context. A valid `TRACEPARENT` parents the `gauntlet run` span and keeps `TRACESTATE`; an invalid one is ignored and the run starts a new trace. While pushing spans, each review agent gets `TRACEPARENT` naming its review span, replacing any inherited value, and `TRACESTATE` (empty when none was kept). Other agent launches and every `OTEL_*` variable reach agents unchanged. |

(`GAUNTLET_STATE` exists too, but only within one hot reload or `gauntlet
resume`: it names the handoff file passed across the exec.)

## Signals

| Signal | Effect |
|---|---|
| `SIGQUIT` (`Ctrl-\`) | Finish gracefully: no new review starts, running reviews finish and complete the configured commit, push, publication, and merge steps, then the run exits normally. `s` on the dashboard does the same. `pick` closes and exits 130. |
| `SIGINT` (`Ctrl-C`) | Staged during a review run. The first finishes gracefully, exactly like `SIGQUIT`: running reviews finish and complete the configured commit, push, publication, and merge steps. The second terminates the running reviews and exits 130. The third force-kills. A `Ctrl-C` after any finish request skips straight to terminating. Other commands (`pick`, `resume`, `update`, `doctor`, `runs`, `show`) stop on the first `Ctrl-C` and exit 130. |
| `SIGTERM` | Terminate the running reviews and exit 130. A second one force-kills. Not staged: a supervisor's `SIGTERM` means stop now. |
| `SIGHUP` | The terminal closed. A review run kills its agents and exits 130 at once; `gauntlet resume` continues it if a review had finished. `pick` closes and exits 130. Ignored under `nohup`. |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | the command did what it was asked: every review ran and passed, or the listing, replay, or report was printed |
| 1 | a review failed, timed out, never launched, would not merge, or ended in a status this build does not recognize; a commit step failed; the checkout left the branch the run started on; `doctor` found no agent to launch or an unusable state root; `update` failed; the run listing could not be read in full; output to stdout could not be written (including a closed pipe, and a help screen nobody received) |
| 2 | usage error; a run id that names no run; a restore of a run held in both the listing and the quarantine, or of one that has a crash checkpoint |
| 75 | another instance holds the lock of that checkout: one run at a time in a git checkout, whichever of its directories each started in |
| 130 | interrupted |

With JSON output, a failure appends `{"error":{"kind","message"}}` as the last
line of stderr, after the human prose; text mode prints the prose alone. An
error with a next step to name carries it as `hint` beside the message.
`usage`, `tty_required`, `confirmation_required`, `not_found` (a run id that
names no journal, checkpoint, or pruned run), and `conflict` (a restore of a
run held in both the listing and the quarantine, or of one that has a crash
checkpoint) are exit 2; `failed` and `internal` are exit 1; `locked` is 75 and
may be retried; `interrupted` is 130.
No code is both an error and a success.

## Defining an agent gauntlet does not ship

`--agent-cmd` defines one for a single run; `~/.local/state/gauntlet/agents.json` keeps it:

```json
{"myagent": {"argv": ["myagent", "-p", "{prompt}"],
             "acp": ["myagent", "acp"],
             "stream": ["--mode", "json"],
             "continue": ["--resume"],
             "usage": {"roots": ["~/.myagent/sessions"]}}}
```

`argv` is required and must contain `{prompt}`. `stream` is the argument list
that asks the CLI for machine-readable output (`--stream`), `continue` is the
argument list that resumes the agent's last session in this directory under
`--continue-sessions`, and `usage` says where it keeps session transcripts,
which is what gives a defined agent live token counts.

`acp` is an optional executable and argument list for the agent's ACP stdio
server; arguments are literal and cannot contain placeholders. Gauntlet sends
the prompt over ACP and selects pinned models and efforts using config options
named `model` and `effort`. A `--bin` override uses `argv` instead,
because it names that executable rather than the separate ACP server.
If the ACP executable is unavailable, a new session uses `argv`; an existing
ACP session instead fails rather than continuing a different session.

Google's [Antigravity ACP server](https://antigravity.google/docs/ide/extensions)
is separate from `agy` and has its own session configuration. It can be used
explicitly after installation and authentication. For example, on Linux:

```json
{"antigravity-acp": {"argv": ["agy", "--dangerously-skip-permissions", "-p", "{prompt}"],
                     "acp": ["agy_acp_server.par", "--uid="],
                     "opt_in": true}}
```

The ACP server's configuration and session history can differ from those of
the CLI. Grant its state directory with `--sandbox-write` if it is outside the
worktree and needs writes. The Linux argument above follows the
[ACP registry](https://github.com/agentclientprotocol/registry/blob/main/antigravity-acp/agent.json);
the macOS server does not need it.

Feynman's `pi-acp` bridge and OMP's native ACP mode are not selected
automatically: upstream versions can report a failed prompt as a successful
`end_turn`. An explicitly configured ACP command can use an adapter whose
error handling the operator has verified.

For example, an installed [Pi ACP adapter](https://github.com/openma-ai/pi-acp)
can be selected explicitly without replacing the shipped `pi` definition:

```json
{"pi-with-acp": {"argv": ["pi", "-p", "{prompt}"],
                 "acp": ["openma-pi-acp"],
                 "continue": ["-c"],
                 "opt_in": true,
                 "usage": {"roots": ["~/.pi/agent/sessions"],
                           "header_cwd": true}}}
```

Run it with `-a pi-with-acp --sandbox-write ~/.pi` after installing and
configuring Pi and the adapter. The adapter uses its own Pi SDK, so gauntlet
does not select it automatically when the `pi` CLI is requested.

Each `usage.roots` entry is expanded the way every other path here is: a leading `~` and any `$VAR`
resolve, and a `$VAR` that is unset or empty is a usage error rather than an
empty segment. The reader does not expand variables itself, so a root naming
one is resolved before it is handed over; `{dir}` is the reader's own
placeholder for the working directory and is passed through untouched, so a
root may mix it with a variable (`$AGENT_HOME/{dir}/sessions`). `usage.cumulative`
switches the reader to subtracting a per-session baseline, for a format whose
counters only ever grow across the whole file rather than resetting per record;
`usage.header_cwd` says the working directory appears once at the top of a
session file rather than on every record. `model` (for example
`["--model", "{model}"]`) is added when a spec pins a model, and `effort`
(for example `["--effort", "{effort}"]`) likewise when a spec pins a reasoning
effort; without an `effort` list (or an `{effort}` placeholder in `argv`),
`name:model@effort` is refused at startup. The `stream`, `continue`, `model`,
and `effort` arguments go before the argument that holds `{prompt}`, and before
an option that takes it (`-p {prompt}`). When specified, `model` must contain
the `{model}` placeholder, and `effort` must contain `{effort}`; neither `model`,
`effort`, `stream`, nor `continue` may contain `{prompt}`; `model` cannot be
specified when `argv` contains `{model}`, and `effort` cannot be specified when
`argv` contains `{effort}`; `argv[0]`, `usage.roots`, and `usage.suffix` cannot contain `{prompt}`,
`{model}`, or `{effort}`. `usage.roots` may contain `{dir}`. `opt_in` (boolean)
keeps the agent out of auto-detection and `mixed`: it runs only when named
explicitly with `--agents`. `note` is an optional explanatory string shown in
`gauntlet doctor`. Every placeholder in an `argv` entry is expanded, so one
argument may carry several (`"--opts=model={model},effort={effort}"`); the composed
prompt is substituted as content, so a placeholder the review's own text happens
to contain is left alone. An argument mentioning a `{model}` or `{effort}` the run
did not pin is left out whole, the way an unused `model` block is, so the agent is
never handed `--model=`; the option before it goes too when the argument was only
its value (`--model {model}`). Put settings that vary independently in arguments of
their own. The argument holding `{prompt}` is always kept, whatever else it
mentions. The name
itself cannot contain spaces, commas, colons, equals signs, at signs, or brackets:
they are the separators `--agents`, `--bin`, and `--agent-cmd` parse by. On
the same run, a `--agent-cmd` for a name the file also
defines wins over the file's entry; the file is what survives for later runs.
The file must be a JSON object (`{}` for no custom definitions, not `null`):
comments, trailing commas, unknown keys, and duplicate keys within an object
are refused at startup rather than half-read. Field names match without regard
to case, so `opt_in` and `OPT_IN` in the same definition are duplicates too.
Duplicate agent names are also refused; definitions must not rely on JSON key
order to override values. A name gauntlet ships is refused in the file the same
way, except `copilot`. `--agent-cmd` replaces the shipped definition of
`copilot`, `feynman`, `omp`, `pi`, or `prime-agent` for its run, and gives only
an argv: the shipped `model`, `effort`, `stream`, `continue`, and `usage`
settings do not apply. It refuses every other built-in name, because the
compiled-in flags are the ones that agent is launched with. An entry that named
a built-in before that name shipped (`microagent` is the one added in 1.27.0)
has to be deleted on upgrade; the file is the only place it can have come from,
and `gauntlet doctor` names the file it read. `gauntlet doctor` lists every
agent it knows, defined ones included, and the file it read them from.

## Filesystem write sandbox

Agents run under Landlock on Linux (kernel 5.13+ with Landlock enabled) and
Seatbelt on macOS (`/usr/bin/sandbox-exec`), including their shell commands and
MCP children. A sandbox failure stops the launch; `--no-sandbox` explicitly
disables it. It does not restrict reads or network access.

Prime Agent can delegate execution to a previously running daemon. That daemon
is not a child of the sandboxed launcher, so its work and lifetime are outside
Gauntlet's sandbox and process-group controls. Its ACP mode also uses a daemon;
Gauntlet does not select it automatically. Use an independently isolated
environment when running Prime Agent against untrusted code.

`gauntlet doctor` reports whether this host can confine a run, and which
mechanism answered: the Landlock ABI on Linux, the Seatbelt launcher on macOS.
The check is a capability probe rather than a platform name, so a kernel built
without `CONFIG_SECURITY_LANDLOCK` and a macOS without its launcher are both
reported before a run starts rather than by an agent that never launched. A
host that cannot confine still runs, with `--no-sandbox`.

Writable roots are the active worktree and shared `.git` metadata, the
platform's temporary directory (an absolute `TMPDIR`, `/tmp` otherwise; it is
skipped when the host has none), and the selected agent's usual state directories:
`~/.claude`, `~/.codex`, `~/.gemini`, `~/.qwen`, `~/.grok`,
`~/.gemini/antigravity-cli` (agy),
`~/.cursor`, `~/.kimi-code`, `~/.microagent`, `~/.dsh`, `~/.zcode`, `~/.copilot`,
`~/.pi/agent`, `~/.prime/agent`, `~/.feynman`, or `~/.omp/agent`. For opencode and crush, their own subdirectories under
`~/.local/share`, `~/.local/state`, and `~/.cache` are writable. These state
directories are created if missing; the rest of the home directory stays
read-only.
For OpenCode, absolute `XDG_DATA_HOME`, `XDG_STATE_HOME`, and `XDG_CACHE_HOME`
also grant their `opencode` subdirectories. If `OPENCODE_DB` names a database
outside those directories, grant its parent with `--sandbox-write` so the
agent can create the database and SQLite journal files.
Relative XDG values are ignored, as the XDG specification says: no
`opencode` subdirectory is granted for one (and no directory is created from
it), so a relative base needs an explicit `--sandbox-write` grant for the
path the agent will actually write.
OpenCode's configuration directory is created before sandboxing; it needs an
explicit grant if the agent must write configuration outside the worktree.

Custom agents, nonstandard state paths, and external build caches need explicit
grants, for example `--sandbox-write ~/.cache/go-build`. Grants must already
exist and name directories, and symlinks are resolved before granting them.
An agent that writes global configuration outside its state directory needs
a grant for that configuration's parent directory. Every grant permits writes
to the entire subtree; grant only what the run needs. Linux kernels with older
Landlock ABIs cannot enforce newer operations (truncation needs ABI 3).

An agent that writes the literal path `/tmp` needs a grant on macOS, where
that path resolves to the shared `/private/tmp` rather than to the per-user
temporary directory the run is granted: set `TMPDIR` to the directory the
agent actually writes in, or pass `--sandbox-write /tmp` for a run that
genuinely needs the shared one. On Linux only a run whose `TMPDIR` names
another directory needs that grant.

## Memory limits on Linux

Gauntlet does not impose a memory limit on agents or their subprocesses.
The filesystem sandbox does not limit memory. On Linux with systemd and the
cgroup v2 memory controller available to your user manager, wrap the run in
a transient scope:

```sh
systemd-run --user --scope \
  -p MemoryMax=4G -p MemorySwapMax=0 \
  gauntlet --once -a microagent
```

`MemoryMax=4G` caps the scope's aggregate memory usage at 4 GiB, including
Gauntlet, all parallel agents, and their subprocesses. The cap is shared
across `--jobs`. `MemorySwapMax=0` disables swap for the scope. If memory
cannot be reclaimed to stay within the cap, the kernel may kill processes
in the scope, which can fail the run. Adjust `4G` for your workload.

These are `systemd-run` properties; see
[systemd's memory controls](https://github.com/systemd/systemd/blob/main/man/systemd.resource-control.xml)
for details.
