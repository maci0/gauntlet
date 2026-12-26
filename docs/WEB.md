# Web UI: `gauntlet web`

Status: Phases 1–2 implemented (configure, launch, live run with
pause/resume/finish/stop); History is Phase 3. The Run screen
is not yet at full TUI parity: lines/s, think share, the sparkline and
activity chart, the per-lane timeout bar, the footer budget meter, and the
conflicts list are still to come. Decisions locked:
subcommand entry, Option B (launcher + live run), loopback only in v1.

The web UI is the browser surface for the two terminal surfaces that already
exist: `--pick` (configure) and `--tui` (watch). It adds no new run semantics:
Configure emits argv exactly as pick does, Launch re-enters `run(argv)`, and
the Run screen renders the same `runner.Event` stream the dashboard consumes.
References checked while designing: `kimi web` (loopback bearer-token server,
`/api/v1/meta` capability advertisement) and `dsh web` (token URL exchanged
for a cookie, concrete-IP bind, browser-trust host fence); Mobbin Web
*Dashboard*/*Settings & Preferences* patterns, Linear Web as exemplar
(left section nav, dense table, detail pane); Fresha (checkbox list with
search), Mintlify/Plane (described option rows, danger zone), Snowflake
(pre-launch summary and red destructive confirm), n8n/Stripe (run status).

## Entry and lifecycle

- `gauntlet web [-C DIR] [--port N] [--host IP] [--json]`: new subcommand, pinned like
  the others (`goldenCommands`, help table, `docs/CLI.md`, CHANGELOG).
- `--port 0` (default) lets the OS pick a free port. `--host` takes one
  concrete IP literal; wildcard binds are refused (dsh stance).
- Startup prints the URL once:
  `gauntlet web: http://127.0.0.1:<port>/?token=<token>`, and opens the
  browser by default (`--no-open` suppresses it, as `--json` always
  does; a failed opener prints the URL again and serving continues). The
  opener gets `/?open=<nonce>`, which signs in once, because every local
  user can read its arguments.
  `--json` instead prints one ready line
  `{"origin":…,"url":…,"token":…,"protocol_version":…}` and keeps
  serving (kimi). In `--json` mode stdout carries only that ready line:
  request and run logs go to stderr, where a line-at-a-time consumer
  never mistakes them for records. If the ready line itself cannot be
  written (a closed pipe), the command fails (`failed`) instead of
  serving invisibly on a port nobody was told about.
- The server lives as long as the process. With no run active it serves
  Configure. Launch starts the run in-process through the same bus the
  TUI subscribes to; the Run screen follows that run. When the run ends
  the server stays up for the next run. A second
  launch against the same tree contends on `.gauntlet.lock` and loses with
  the same exit 75 shape as the CLI. It never runs a second writer.
- Finish and stop are the TUI operations under other names: graceful
  finish (`s`), hard stop (cancel context). After a run ends, **Run again**
  relaunches the same argv under the same launch gates as Start.
  Feed pause/filter/scroll are view-local, as in the TUI.

## Security stance

This server launches agent CLIs that edit the tree. It is remote code
execution by design if reachable, so the defaults are the product:

- Loopback bind only in v1. No TLS, no token rotation, no remote shutdown
  route; widening the bind is a later, separately reviewed change.
- The printed `?token=` is exchanged for a cookie: 303 to the clean URL plus
  an HttpOnly, `SameSite=Strict` cookie named for the port, since a browser
  sends one host's cookies to every port. Signing in expires all but the 8
  newest of these cookies. The exchange is
  refused (403, no cookie set) when it arrives labelled
  cross-site (`Sec-Fetch-Site` other than `same-origin`/`none`), as every
  API handler refuses one.
  API routes require the cookie or bearer token; unauthenticated API calls
  get a JSON 401. The shell assets sit behind the same fence: the only
  unauthenticated door is the exchange itself, and an unknown `/api/`
  path answers 401 ahead of the 404, so a caller without the token cannot
  probe which routes exist. The token is operator equivalence for the process
  lifetime. Anyone holding it (printed URL, `--json` line, terminal
  scrollback, a `--log` copy) can launch runs. Stop the server when done. State-changing routes additionally require a JSON content type
  (`application/json`, with no `charset` parameter other than UTF-8: a
  declared non-UTF-8 charset is refused `415` rather than misdecoded,
  since JSON bodies decode as UTF-8) and, when an `Origin` is sent, a
  same-authority one: any other loopback port is same-site with this
  origin, and the cookie alone would ride along on a forged simple
  request from a compromised local page.
- Every `/api` route checks the `Host` header for the bound port and a
  loopback host (the bound address, `localhost`, or another loopback
  spelling). This is the DNS-rebinding fence both examples ship. A forged Host gets
  403 before auth is even considered.
- Launch accepts argv only, validated by the real flag parser. There is no
  second config path to drift from the CLI, and no shell anywhere: dirs,
  agents, and branches are validated exactly as flags validate them today.
- Safety-relevant toggles (`--yolo`, `--yes`, `--no-sandbox`,
  `--sandbox-write`) are explicit form fields, never inferred, and are
  named in the argv preview before Launch.

## Screens

Layout follows the site palette: `--accent` teal and chevron slate
neutrals from `site/public` (DESIGN.md, "Dashboard"), plus one warning red
used only for failure and for options that remove a safeguard. Colour
beyond that belongs to the agent marks. Missing data renders as missing
(`n/a`, a hidden progress bar when the run reported no total). Nothing
animates but the switches: counts and the progress bar take each reported
value at once.

Two modes in the header, **Configure** and **Run**; Configure has a left
rail (Reviews, Agents, Options) and a pinned launch bar.

**Theme** in the header picks **Default**, which follows the system's light or
dark setting, or **Windows 2000**. `theme.js` applies it before the first paint
and keeps it in the `gauntlet-theme` cookie, which the server does not read:
browser storage belongs to one port, and each start takes a new one.
`win2k.css` puts the colors and edges of [win2kcss](https://github.com/maci0/win2kcss)
on the page's own classes, with its 4.5:1 text and 24px targets. It is fetched
only while chosen, and steps aside under forced colors.

### Configure

- **Reviews** (the screen pick cannot give: what each review *does*): one
  flat list, one row per review however many sets name it: checkbox, name,
  the one-line `Summary()` from the prompt body. Set chips (`quick`,
  `standard`, …, plus dynamic `all`/`project`) narrow the list to one set,
  **Select all shown** / **Clear all shown** act on the rows left, and
  the count line says how many are shown and selected. The search box is
  semantic over a curated per-review vocabulary (`internal/prompt`'s
  semantic table, derived from each prompt body: keywords, natural
  requests like "improve ui appearance", and a layman line): every typed
  token must appear in the review's name/summary/goal/sets/vocabulary,
  diacritic-folded as pick's `/` folds.
  Selecting a row opens a detail column: the layman line, summary,
  membership, origin, full `Desc()` (the prompt's goal lines), an include
  checkbox, and **Show the exact prompt**: the composed text
  `prompt.Compose` would send that agent (same composition as
  `--show-prompt`, including current timeout/yolo/fix-limit/paths/append settings),
  rendered escaped.
  Toggles are instant and client-side; the server's argv builder, asked at each
  change, re-derives `-r`/`-x` with pick's emission rules (all-on and no suggest ⇒ omit `-r`; set names where the
  group is a real set; repeats are weights, preserved if the user ever
  builds them).
  - **Suggest** (a disclosure above the list): **Preview suggestions** is
    enabled for the file-signal suggester, the default included: it calls
    `evidence.Reviews(dir, pool, set, now)` server-side (no agent cost)
    and lists each `Suggestion{Name, Reason, Weight}` with its reason and
    a tick box; *Apply* makes the ticked reviews the selection and clears
    every other review. With an agent suggester the button is disabled with the note
    "runs at launch" because previewing it would spend a model call. Below it:
    the `--suggest` switch, suggester select (file-signal `gauntlet`
    first (`evidence.AgentName`), then installed agents), and timeout
    field. The directory field defaults to the server's start directory
    (from `/meta`), and a non-repository directory previews the bundled
    set after a bounded scan instead of walking the whole tree. Suggest
    composes with named reviews; the builder emits `--suggest` /
    `--suggest-agent` exactly as pick does. The page starts with every review
    selected, where pick starts with none, so the switch clears a full
    selection when it goes on and restores it when it goes off with none
    selected.
  - **Reload config** reads the reviews, agents and branches again, and is what
    applies a new repository or prompt directory: until then nothing can start,
    and the preview is about the directories last read. A review new to the list
    is ticked only if every other one was.
- **Agents**: a table of installed agents (`agent.Installed()`), each with
  its mark, an include checkbox, and model and effort text fields (what
  `--pick` lacks vs `agent.Spec{Tool, Model, Effort}`); custom agents from
  `agents.json` listed with their argv templates; `--continue-sessions`
  toggle. "No agent CLI installed" is the blocked reason, as in pick.
  `agents.json` is read again for every page load, preview and launch, except
  while a run is in progress, and one a run could not read is refused there too.
  Not yet built: a `--bin` override field and `--agent-cmd` entries. The API
  takes both as `binOverrides` and `agentCmds`, split as the flags split them.
  An agent `agentCmds` defines can be ticked, suggest, and take a `--bin` in the
  same request; the definition ends with that launch or dry run.
  A mark is the vendor's logo from `webassets/logos.js` (SVG text taken
  from `@lobehub/icons-static-svg` 1.107.0, MIT; each logo remains its
  owner's trademark), inlined so the page loads nothing for it, or two
  drawn shapes for an agent with no logo there.
- **Options**: every option is a row with a plain label, its flag, one
  sentence on what it does, and its control.
  - **Target branch**: gauntlet has no review-a-branch-ref mode. It
    reviews the checked-out tree, and `--jobs-target` only picks the landing
    branch. Selecting another local branch shows the exact
    `git worktree add` + `gauntlet -C …` commands for it and blocks
    browser launch until switched back, rather than launching against the
    wrong checkout.
  - **Scale and limits**: jobs stepper (1..CPUs), `--jobs-target`,
    timeout / runtime / token budget / max reviews / max fixes / max fix
    lines / usage command and limit (duration syntax identical to flags). Dirty-tree state from the
    same probe pick uses; dirty + parallel stays blocked pre-launch with
    the worktree explanation.
  - **Passes and retries**: once / max-loops, retries (clamped ≤5
    downstream as today), seed.
  - **What happens to the changes**: commit / push / merge-into (branch
    dropdown from local branches) / stacked PRs with pr-base and
    push-remote, `--resolve-conflicts`.
  - **Prompts and scope**: paths, exclude, prompt-dir, append.
  - **Output**: quiet/raw/stream toggles, semcode, log file,
    `--keep-runs` (`--tui` is meaningless here and never emitted).
  - **Fewer safeguards**, boxed in the warning colour: `--no-sandbox`,
    `--yolo`, `--yes`, repeatable `--sandbox-write` directories (existing
    dirs only, validated server-side).
- **Launch bar**, pinned: a sentence built from the form (how many
  reviews, how many agents, pace, what happens to the changes, any
  safeguard that is off, in the warning colour), the live argv preview
  (copyable, quoted for a shell; the same argv pick would print), the blocked-reason line,
  **Dry run** (emits `--dry-run` argv and shows the planned schedule pick
  and `--list` already produce), and **Start run**. Start run opens a
  confirmation naming the same facts when more than 30 reviews are
  selected, `--no-sandbox` or `--yolo` is on, or the run pushes or opens
  pull requests; with a safeguard off its button is red and says so.
  A number the browser rejects (`2.5` fixes, `1e`) blocks the run, by its label,
  and there is no command to copy until it is fixed. Copying a command or
  confirming a run waits for the preview of the form as it stands.

A reload of the page keeps the form: the directory, every option, and the ticked reviews and
agents, in the tab's session storage. A new tab starts from the defaults.

### Run

Fed by SSE (below): state pill (Starting, Running, Paused, Finishing, Stopping, Connection
lost, Finished, Finished with failures, Ended early, with the exit code),
"N of M reviews finished" against `total` from `run_start`/`loop_start` times the pass
number, a progress bar split into finished-without-failure and failed,
counts (finished, failed, running, elapsed, tokens), the argv, an Agents
table with fixed columns (one row per agent: mark, agent, oldest running
review + attempt and `+N` for the others it runs in parallel, time on it,
done/failed, tokens, tok/s), a Reviews list
(Passed/Failed/Timed out/Skipped/Unmerged/Interrupted, ×runs, filter chips with tallies, "N not started"), and the Feed
(retained lines, `!` error mark on what an agent or the runner reports as
failed, repeat counts; all / results-and-errors filter, pause button). The tab title carries progress and outcome. Of the pages out of
sight only the last to go has one: a browser opens six connections to a server,
and each page that follows the run holds one. The others follow it again once
shown, without the feed lines of the time between.
A run that fails before or beside its reviews (the directory is locked by
another run, a base cannot be fetched) gives its reason under the pill.
Controls: **Pause**/**Resume**, **Finish current reviews, then stop**
(graceful), **Stop now** (two-step confirm, the `q`×2 rule); they leave
when the run ends. Not yet at dashboard parity: timeout bar, lines/s,
think share, sparkline, activity chart, budget meter, conflicts list.
A review a stop cut short is Interrupted and not finished; the ones behind it
never started, and are only in the "not started" count.
A run launched here never asks on the server's terminal: what needs an answer
is refused or goes ahead, as without a terminal. It can be stopped from its
start, also while an agent is still suggesting its reviews.
A page opened, reloaded, or reconnected during a run shows the whole run so
far, except feed lines from before it connected. Agent output is sanitized
and stripped of secrets before it reaches the stream, and the page renders
every string as text, never as HTML. Paths and argv are sent in full.

### Live controls

Open **Run > Live controls**. Choose a section, selection and action, then
press **Apply**. The selection shows current state and details. **History**
shows the last 64 changes. Refreshes preserve edits in progress.

- **Reviews** manages scheduling, weights, splits and paths. Check **Review
  sets** to act on a whole set.
- **Agents** adds, removes, pauses and drains agents. Routing actions take a
  review ID, `commit` or `conflict` and one or more agent IDs.
- **Workers** changes concurrency with **jobs**. Select an isolated worker
  to pause, resume, drain or filter its feed. Clear the filter in Feed.
- **Settings** edits limits, cost rates and policies, saves presets and
  copies a fresh-run command. If clipboard access fails, copy the text
  from the command box.

The browser launches one directory. The toolbar and Settings share its
dispatch pause. **Pause feed** freezes display only. See [Runtime
controls](CLI.md#runtime-controls) for timing, values and export limits.

### History

Phase 3, on the journal APIs that already exist:

- Runs table from `journal.Recent`/`Summary` (the `runs --json` document):
  id, dirs, agents, ok/failed/timeouts/skipped/conflicts buckets, tokens,
  elapsed, exit code; pruned and truncated notes as the CLI prints them.
- Run detail: replay of `journal.Events` as the Feed plus per-review
  outcomes. This is the `show` stream behind a page.
- Resume list from the checkpoint listing (run id, updated, state
  ready/busy, pending count, original argv). **Resume** launches a
  successor process with the checkpoint's argv (re-exec semantics, as the
  CLI does); the web server never continues a crashed run in-process.
- Doctor summary (installed agents, state-root writability, history
  counts, secret presence only) as a small page or Configure footer block,
  reusing `doctor`'s probes.

## API

All under `/api/v1/`, JSON, kimi-shaped envelope
`{"code":0,"msg":"success","data":…}`; errors carry the same envelope with
non-zero code. Read routes serve `HEAD` as `GET` without a body (a 405
names `Allow: GET, HEAD`); `HEAD` on the events stream answers its
headers and closes rather than holding a subscriber slot. A 405 names
every verb the route serves (`GET, HEAD, POST` on controls). Every POST body strict-decodes
(single JSON value, unknown fields refused) before any run-state check,
as the sibling handlers do. List fields are `[]` in every state, never
`null`. `/meta`'s `protocol_version` and the `--json` ready line's keep
the snake_case spelling that shipped, and stream frames share the journal's;
every other field is camelCase.
`/meta` is the first call the UI makes and advertises
capabilities so the UI feature-detects instead of version-sniffing;
Phase 3 routes stay unadvertised until they exist.

| Route | Purpose |
|---|---|
| `GET /meta` | version, protocol version, start directory, capabilities (`configure`, `launch`, `dry_run`, `prompt_preview`, `suggest_preview`, `live_run`, `run_control`, `live_controls`) |
| `GET /config?dir=…&prompt_dir=…` | one document for Configure: installed agents + labels, review groups with `Summary`/`Desc`/origin/membership/semantic vocabulary (full text on a review's first group occurrence, name-only after), local branches, dirty flag, CPUs, defaults (timeout etc.) |
| `GET /config/prompt?name=…` | exact composed prompt for one review (the Preview button); a malformed or zero `timeout`, an unrecognized `yolo`, a bad `max_fixes` or `max_fix_lines` (or a non-default one with `yolo`), a bad `paths` entry, or over-cap `append` is 400 before the name lookup, an unknown name 404 |
| `POST /config/suggest-preview` | file-signal suggestions `{name, reason, weight}` for the pool; a scan that cannot run is a 400 envelope error, a partial scan answers 200 with its error in `data.error` |
| `POST /runs/argv` `{state}` | the builder's argv + blocked reason for a form state, parser-validated, plus `dirty`, the tree probe that reason came from |
| `POST /runs/dry-run` `{state}` | planned-schedule output for the built argv (buffer-replicated pipeline, never `run()`); answers `{argv, output, suggest_log}` (`suggestLog` alias kept). One runs at a time, and a launch waits for it. `409` when a run is live and an agent suggester is combined with `--agent-cmd`, or is an agent that run defines with it: both launch by name from one set of definitions |
| `POST /runs` `{state}` | build argv, validate with the flag parser (pure mode), launch via `run(argv)` in a goroutine; `202 {accepted, argv}`, `409` single-flight, `400` on any refusal. Optional `Idempotency-Key` header: a retry with the same key and argv replays the original `202` instead of launching twice (the ledger keeps the last 128 keys); the same key with a different argv is `409`. The page mints one key per Start click |
| `POST /runs/current/again` `{argv}` | **Run again**: launch the last run's argv, whatever the form holds now. `argv` is the one the page shows; any other is `409`. Refusals, answer and `Idempotency-Key` are those of `POST /runs` |
| `GET /runs/current` | live state: running, finishing, stopping, paused, argv, run id, last exit code, and `lastError`, why the run failed when its reviews do not say (else empty) |
| `GET /runs/current/events` | SSE stream: `runner.Event` JSON, with a `line_kind` on the `log` events that report a failure, plus control frames: `web_state` (the run so far, below), `web_meta` (`run_id`, `running`, `finishing`, `stopping`, `paused`) and `web_done` (`exit_code`, `error`, `run_id`). It opens with `web_state`, once a run has been launched, and `web_meta`; both are sent again at each launch, and `web_meta` at each change; past the subscriber cap the connect is the JSON envelope `429` with `Retry-After`, never a stream begun and abandoned |
| `POST /runs/current/pause`, `/resume` | pause or resume dispatch, letting active reviews finish. Body is strict-decoded `{}`: an unknown field, trailing JSON, or empty body is 400 before the run-state checks. Optional `Idempotency-Key` header: a retry with the same key and action replays the first `200` (the ledger keeps the last 128 keys); the same key with a different action is `409`. The page mints one key per click |
| `GET /runs/current/controls?section=Reviews&row=memory-review` | runId, dir, finished, menu and history for the selected row. `section` (`Reviews`, `Review sets`, `Agents`, `Workers`, `Settings`) is required: a missing or unknown section is 400. |
| `POST /runs/current/controls` | `{runId, dir, command: {action, target, value}}` applies a dashboard action. Missing `runId`, `dir`, or `command.action` is 400. A stale run or directory returns 409. A well-formed command the finished or starting run refuses is 409; a command the run itself rejects (unknown action, bad value) is 400. Copy returns the quoted command. Optional `Idempotency-Key` header: a retry with the same key and body replays the first `200` instead of applying the command twice (the ledger keeps the last 128 keys); the same key with a different body is `409`. The page mints one key per Apply click |
| `POST /runs/current/finish` | graceful drain (the dashboard's `s` key path). Body is strict-decoded `{}` as pause/resume. Same optional `Idempotency-Key` replay as pause/resume; the page mints one key per click |
| `POST /runs/current/stop` | cancel the run context (hard stop). Body is strict-decoded `{}` as pause/resume. Same optional `Idempotency-Key` replay as pause/resume; the page mints one key per click |
| `GET /runs` · `GET /runs/{id}` · resume · `/doctor` | *(Phase 3)* history list/detail, checkpoint resume, doctor probes |

A `web_state` frame replaces whatever a client has counted: `run_id` (empty
while the run starts), `argv`, `exit_code` (`null` until the run ends),
`error` (why it failed when its reviews do not say, else empty), `elapsed_ms`, `total` (reviews per loop), `loop`, `agents`, `done`
(`{agent, review, status, runs, tokens}` for each combination, latest last; an
empty `status` holds the tokens of steps and of attempts that a retry replaced),
`running` (`{agent, lane, review, attempt, tokens, elapsed_ms}`, oldest
first; `tokens` is 0 until the agent reports) and `steps` (`{agent, lane,
step, review, elapsed_ms}`: an agent that commits, `step` `commit`, or resolves
the conflict of `review`, `step` `conflict`). A live step comes as `step_start`
and `step_end`, with the step in `text` and its `tokens` on `step_end`. A `review_end` that is
`interrupted` with no `prompt_sha256` ends a review that never started; `done`
leaves those out. A `merge` or `pull_request` that names an `agent` with a
`status` other than `ok` overturns that agent's `ok` for the review: its work did
not land. `done` counts it under the new status.

Live events reuse the bus with a bounded buffer per client, and go out at
most every 100 ms. `output`, `usage`, `step_start`, and `step_end` events drop
for a slow client (the bus's existing `Droppable` rule) rather than stalling
the scheduler: a `review_start`, `commit`, or `merge` on the same `lane` also
ends a step. A client too
slow for the rest is disconnected, and gets `web_state` when it comes back.
`run()` taps one
subscription into the server at bus creation and registers the run id,
finish, and cancel controls there; a paused gate is released by both
finish and stop so neither can hang behind it.

## Placement and constraints

- Server and handlers live in `cmd/gauntlet` (the composition root that may
  import anything). No new `internal/` package and no new import edge. Nothing
  in `internal/` learns HTTP types. `allowedInternalImports` is unchanged.
  If the handlers outgrow one file set they still stay package `main`
  files: `web.go`, `web_api.go`, `web_config.go`, `web_argv.go`,
  `web_run.go`, with tests beside them.
- Stdlib only: `net/http`, `go:embed` for assets under
  `cmd/gauntlet/webassets/`. No direct-module additions, so the
  `go.mod`/DESIGN external-dependency tables do not change. The assets are
  hand-written except `logos.js` (see Agents above) and `win2kcss/`; each served
  file is an entry in `webAssetContents`. One bundled
  app, served as static files. This is explicitly not dsh's serve-time plugin
  composition.
- New subcommand goes through the contract process: `goldenCommands` +
  help table + `docs/CLI.md` + CHANGELOG `Unreleased`, noting the surface
  is loopback-only. Code must compile and pass under `sqlite`, bare, and
  `notoktop` tags; the coverage floor is held, not lowered.
- Frontend is vanilla JS in the embedded assets (no build step, no npm):
  the whole UI is forms, tables, toggles, and an `EventSource` feed.
  That constraint is what keeps `make dist`/repro/SBOM unchanged.

## Phasing and acceptance

1. **Server skeleton + Configure + Reviews screen** *(implemented)*: meta/auth/host fence,
   `/config` + prompt preview + suggest preview, argv builder with
   pick-parity tests (emission rules, suppressions, all-on omission),
   Launch and Dry-run. Acceptance: the emitted argv for a given form state
   equals pick's for the equivalent state; `--show-prompt` text equality
   for Preview; unauthenticated and bad-Host requests refused in tests.
2. **Run screen** *(implemented)*: SSE live events from a bus tap in
   `run()`, agents/reviews/feed panels (parity gaps under Run above), pause/resume via
   the runner's `PauseGate`, finish/stop controls. Acceptance met by
   runner pause tests, web control tests, and a fake-agent E2E timeline
   (pause holds the next review, resume releases it, finish drains).
3. **History**: runs table, replay detail, resume list + successor launch,
   doctor summary. Acceptance: rows match `runs --json` for the same
   journal on disk, including pruned/truncated cases.

Non-goals for v1: non-loopback bind, TLS, token rotation, remote shutdown,
multi-run daemon (Option C), plugin/custom UI composition, websockets,
editing `agents.json` or prompt files from the browser (read-only display
plus the argv fields flags already accept).
