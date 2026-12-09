# Web UI: `gauntlet web`

Status: Phases 1–2 implemented on the `web-ui` branch (configure, launch,
live run with pause/resume/finish/stop); History is Phase 3. The Run screen
is not yet at full TUI parity: lines/s, think share, the sparkline and
activity chart, the per-lane timeout bar, the footer budget meter, the
conflicts list, and the Rerun control are still to come. Decisions locked:
subcommand entry, Option B (launcher + live run), loopback only in v1.

The web UI is the browser surface for the two terminal surfaces that already
exist: `--pick` (configure) and `--tui` (watch). It adds no new run semantics:
Configure emits argv exactly as pick does, Launch re-enters `run(argv)`, and
the Run screen renders the same `runner.Event` stream the dashboard consumes.
References checked while designing: `kimi web` (loopback bearer-token server,
`/api/v1/meta` capability advertisement) and `dsh web` (token URL exchanged
for a cookie, concrete-IP bind, browser-trust host fence); Mobbin Web
*Dashboard*/*Settings & Preferences* patterns, Linear Web as exemplar
(left section nav, dense table, detail pane).

## Entry and lifecycle

- `gauntlet web [--port N] [--host IP] [--json]`: new subcommand, pinned like
  the others (`goldenCommands`, help table, `docs/CLI.md`, CHANGELOG).
- `--port 0` (default) lets the OS pick a free port. `--host` takes one
  concrete IP literal; wildcard binds are refused (dsh stance).
- Startup prints the URL once:
  `gauntlet web: http://127.0.0.1:<port>/?token=<token>`, and opens the
  browser there by default (`--no-open` suppresses it, as `--json` always
  does; a failed opener prints the URL again and serving continues).
  `--json` instead prints one ready line `{"origin":…,"token":…}` and
  keeps serving (kimi).
- The server lives as long as the process. With no run active it serves
  Configure and History. Launch starts the run in-process through the same
  bus the TUI subscribes to; the Run screen follows that run. When the run
  ends the server stays up on History/Configure for the next run. A second
  launch against the same tree contends on `.gauntlet.lock` and loses with
  the same exit 75 shape as the CLI — never a second writer.
- Stop/finish/rerun are the TUI operations under other names: graceful
  finish (`s`), hard stop (cancel context), rerun (same-argv re-exec).
  Feed pause/filter/scroll are view-local, as in the TUI.

## Security stance

This server launches agent CLIs that edit the tree. It is remote code
execution by design if reachable, so the defaults are the product:

- Loopback bind only in v1. No TLS, no token rotation, no remote shutdown
  route; widening the bind is a later, separately reviewed change.
- The printed `?token=` is exchanged once: 303 to the clean URL plus an
  HttpOnly, `SameSite=Strict` cookie scoped to the authority (dsh pattern).
  API routes require the cookie or bearer token; unauthenticated API calls
  get a JSON 401. The SPA shell itself may load unauthenticated, as kimi's
  does; data never does. The token is operator equivalence for the process
  lifetime — anyone holding it (printed URL, `--json` line, terminal
  scrollback, a `--log` copy) can launch runs — so stop the server when
  done. State-changing routes additionally require a JSON content type and,
  when an `Origin` is sent, a same-authority one: any other loopback port
  is same-site with this origin, and the cookie alone would ride along on
  a forged simple request from a compromised local page.
- Every `/api` route checks the `Host` header for the bound port and a
  loopback host (the bound address, `localhost`, or another loopback
  spelling) — the DNS-rebinding fence both examples ship. A forged Host gets
  403 before auth is even considered.
- Launch accepts argv only, validated by the real flag parser. There is no
  second config path to drift from the CLI, and no shell anywhere: dirs,
  agents, and branches are validated exactly as flags validate them today.
- Safety-relevant toggles (`--yolo`, `--yes`, `--no-sandbox`,
  `--sandbox-write`) are explicit form fields, never inferred, and are
  named in the argv preview before Launch.

## Screens

Layout follows the site palette, not a new one: `--accent` teal and chevron
slate neutrals from `site/public` (DESIGN.md, "Dashboard"), one hue per
agent across lane, rows, and trace, WCAG floors as pinned there. Missing
data renders as missing (`n/a`), an unlit meter shows its remainder, and no
series is smoothed — the dashboard rules apply unchanged.

### Configure

Left section nav (Mobbin *Settings & Preferences* pattern), dense form
panes, and a persistent footer with the live argv preview (copyable),
the blocked-reason line, and Launch / Dry-run buttons. The preview is the
same argv pick would print; suppressed combinations (e.g. `--jobs` under
`--stacked-prs`) are disabled in the form and never emitted.

- **Reviews** (the screen pick cannot give: what each review *does*):
  grouped by set (`quick`, `standard`, …, plus dynamic `all`/`project`),
  one row per review: toggle switch, name, the one-line `Summary()` from
  the prompt body, an origin badge (bundled / project / `--prompt-dir`),
  and set-membership chips. Groups start collapsed (click the group name
  to expand; a search auto-expands matches). Group headers toggle the
  whole group (all / none / indeterminate) and count "N of M on", and
  **All on** / **All off** buttons apply to every review (to matches only
  while a search is active). The search box is semantic over a curated
  per-review vocabulary (`internal/prompt`'s semantic table, derived from
  each prompt body: keywords, natural requests like "improve ui
  appearance", and a layman line): every typed token must appear in the
  review's name/summary/goal/sets/vocabulary, diacritic-folded as pick's
  `/` folds.
  Selecting a row opens a detail pane: full `Desc()` (the prompt's goal
  lines), membership, origin path when on disk, and **Preview prompt** —
  the exact composed text `prompt.Compose` would send that agent
  (same composition as `--show-prompt`, including current timeout/yolo/
  paths/append settings), rendered escaped.
  Toggles are instant and client-side; nothing reaches the server until
  Launch, where the argv builder re-derives `-r`/`-x` with pick's
  emission rules (all-on and no suggest ⇒ omit `-r`; set names where the
  group is a real set; repeats are weights, preserved if the user ever
  builds them).
  - **Suggest step** (its own nav section, before launch): on/off toggle,
    suggester select (file-signal `gauntlet` first — `evidence.AgentName`
    — then installed agents), timeout field. **Preview suggestion** is
    enabled for the file-signal suggester, the default included: it calls
    `evidence.Reviews(dir, pool, set, now)` server-side (no agent cost)
    and lists each `Suggestion{Name, Reason, Weight}` with its reason and
    a tick box; *Apply* switches the ticked reviews on in Reviews and
    leaves the rest as-is. With an agent suggester the button is disabled
    with the note "runs at launch" — previewing it would spend a model
    call. The directory field defaults to the server's start directory
    (from `/meta`), and a non-repository directory previews the bundled
    set after a bounded scan instead of walking the whole tree. Suggest
    composes with named reviews; the builder emits `--suggest` /
    `--suggest-agent` exactly as pick does.
- **Agents**: installed agents installed-label rows (`agent.Installed()`),
  each with model and effort text fields (what `--pick` lacks vs
  `agent.Spec{Tool, Model, Effort}`), a `--bin` override field, custom
  agents from `agents.json` listed with their argv templates,
  `--agent-cmd` entries under Advanced, `--continue-sessions` toggle.
  "No agent CLI installed" is the blocked reason, as in pick.
- **Target branch** (in Run): gauntlet has no review-a-branch-ref mode —
  it reviews the checked-out tree (`--jobs-target` only picks the landing
  branch). Selecting another local branch shows the exact
  `git worktree add` + `gauntlet -C …` commands for it and blocks browser
  Launch until switched back, rather than launching against the wrong
  checkout.
- **Run**: jobs stepper (1..CPUs, or `--jobs-target` branch select),
  timeout / runtime / token budget / usage-limit fields (duration syntax
  identical to flags), retries (clamped ≤5 downstream as today), once /
  max-loops, seed, commit / push / merge-into (branch dropdown from
  local branches) / stacked PRs with pr-base and push-remote. Dirty-tree
  state from the same probe pick uses; dirty + parallel stays blocked
  pre-launch with the worktree explanation.
- **Safety**: `--yolo`, `--yes`, `--resolve-conflicts`, `--no-sandbox`,
  repeatable `--sandbox-write` directory fields (existing dirs only,
  validated server-side).
- **Output**: mode (`--tui` is meaningless here and never emitted; offered
  modes are the web run itself), quiet/raw/stream toggles, log file,
  `--keep-runs`, prompt-dir. Dry-run button emits `--dry-run` argv and
  renders the planned schedule pick and `--list` already produce.

### Run

The TUI panes as web panels, fed by SSE (below): header strip (version,
run id, mode, dirs, loop, elapsed, state pill), Agents table (one row per
lane: agent, current review + attempt, timeout progress bar against the
named ceiling, done/fail, tokens, tok/s, lines/s, think share, sparkline),
Reviews table (status chips ok/fail/timeout/skipped/conflict/interrupted,
×runs, tallies), Activity chart (the dashboard's sampling, `n/a` until
first output), Feed (retained lines, `!` error mark, repeat counts;
filter chips all/results/diffs replacing `f`, pause button replacing
`space`, autoscroll with a "lines back" affordance replacing scroll keys),
footer budget meter with its percentage. Conflicts list unmerged branches
as in the TUI help overlay. Controls: **Finish** (graceful), **Stop**
(two-step confirm, the `q`×2 rule), **Rerun** (confirm, same-argv re-exec).
Every string — review names, branch names, agent output, dirs, argv — is
sanitized and home-redacted before it leaves the process, as `show` and
`runs --json` already do.

### History

In v1, because the journal APIs already exist:

- Runs table from `journal.Recent`/`Summary` (the `runs --json` document):
  id, dirs, agents, ok/failed/timeouts/skipped/conflicts buckets, tokens,
  elapsed, exit code; pruned and truncated notes as the CLI prints them.
- Run detail: replay of `journal.Events` as the Feed plus per-review
  outcomes — the `show` stream behind a page.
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
non-zero code. `/meta` is the first call the UI makes and advertises
capabilities so the UI feature-detects instead of version-sniffing;
Phase 3 routes stay unadvertised until they exist.

| Route | Purpose |
|---|---|
| `GET /meta` | version, protocol version, start directory, capabilities |
| `GET /config?dir=…` | one document for Configure: installed agents + labels, review groups with `Summary`/`Desc`/origin/membership/semantic vocabulary, sets, local branches, dirty flag, CPUs, defaults (timeout etc.) |
| `GET /config/prompt?name=…` | exact composed prompt for one review (the Preview button) |
| `POST /config/suggest-preview` | file-signal suggestions `{name, reason, weight}` for the current selection's pool |
| `POST /runs/argv` `{state}` | the builder's argv + blocked reason for a form state, parser-validated |
| `POST /runs/dry-run` `{state}` | planned-schedule output for the built argv (buffer-replicated pipeline, never `run()`) |
| `POST /runs` `{state}` | build argv, validate with the flag parser (pure mode), launch via `run(argv)` in a goroutine; `202 {accepted, argv}`, `409` single-flight, `400` on any refusal |
| `GET /runs/current` | live state: running, finishing, paused, argv, run id, last exit code |
| `GET /runs/current/events` | SSE stream: raw `runner.Event` JSON, plus `web_meta` (run id/paused) and `web_done` (exit code) control frames |
| `POST /runs/current/pause`, `/resume` | hold/release scheduling at the runner's `PauseGate` (in-flight reviews finish) |
| `POST /runs/current/finish` | graceful drain (the dashboard's `s` key path) |
| `POST /runs/current/stop` | cancel the run context (hard stop) |
| `GET /runs` · `GET /runs/{id}` · resume · `/doctor` | *(Phase 3)* history list/detail, checkpoint resume, doctor probes |

Live events reuse the bus with a bounded subscriber buffer per client:
`output`/`usage` events drop for a slow client (the bus's existing
`Droppable` rule) rather than stalling the scheduler. `run()` taps one
subscription into the server at bus creation and registers the run id,
finish, and cancel controls there; a paused gate is released by both
finish and stop so neither can hang behind it.

## Placement and constraints

- Server and handlers live in `cmd/gauntlet` (the composition root that may
  import anything). No new `internal/` package, no new import edge, nothing
  in `internal/` learns HTTP types — `allowedInternalImports` unchanged.
  If the handlers outgrow one file set they still stay package `main`
  files: `web.go`, `web_api.go`, `web_config.go`, `web_argv.go`,
  `web_run.go`, with tests beside them.
- Stdlib only: `net/http`, `go:embed` for assets under
  `cmd/gauntlet/webassets/`. No direct-module additions, so the
  `go.mod`/DESIGN external-dependency tables do not change. One bundled
  app, served as static files — explicitly not dsh's serve-time plugin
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
   `run()`, agents/reviews/feed panels at TUI parity, pause/resume via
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
