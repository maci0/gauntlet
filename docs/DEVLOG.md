# Development log

Dated notes for work in progress: what changed, why, and how it was
verified. Newest first. Releases themselves are recorded in
[CHANGELOG.md](../CHANGELOG.md); this log keeps the session-level detail
(research, dead ends, verification) that a changelog entry compresses away.

## 2026-12-11 — Web UI redesign (`1.59-tommy-dev`)

`gauntlet-web` at upstream v1.58.0 plus later `main` commits, merged in
`d256726`. Tagged locally `v1.59-tommy-dev` (not pushed); binary installed
to `~/.local/bin`, with the `1.57-tommy-dev` build kept as
`gauntlet.previous`.

The page was rebuilt from a UX review and a throwaway mockup (layout and
screens: [WEB.md](WEB.md)). Decisions the code does not show:

- No animation library. GSAP was tried in the mockup and dropped: its
  "standard no charge" licence is not open source, and this tree is
  AGPL-3.0. The motion is Web Animations and `requestAnimationFrame`.
- Agent logos are SVG text from `@lobehub/icons-static-svg` 1.107.0 (MIT)
  in `webassets/logos.js`. Each logo is its owner's trademark; upstream
  may not want them. `zcode` uses the Z.ai logo, a guess; `dsh` and `pi`
  have none and get the drawn mark.
- Counts and the progress bar animate to each reported value, which shows
  in-between numbers for under a second. The dashboard rule against
  smoothing is about series; this was asked for and is off under
  `prefers-reduced-motion`.

Verification: `make check`, `make check-scripts`, `make test`. Browser:
Configure and a real dry run against the real server; the Run view
against a stand-in server replaying scripted events, not a real run.
Not checked: a real run end to end, dark mode, narrow widths.

## 2026-12-08 — Web UI dev build (`1.57-tommy-dev`)

Branch `web-ui` off `main` at `eb69e70` (v1.56.0 + 18). Tagged locally
`v1.57-tommy-dev` (not pushed); binary installed to `~/.local/bin` for
local trial. The earlier `zcode-agent` branch needed no porting: its work
had already landed upstream as PR #63 in v1.47.0.

Groundwork and research:

- Caught up from v1.46.0 to current main (tags through v1.56.0 fetched).
- Design spec written first: [WEB.md](WEB.md) — Option B (web pick ->
  argv -> `run(argv)`), loopback-only, stdlib-only server in
  `cmd/gauntlet`, SSE instead of websockets.
- Live-fire research on the two local references: `kimi web` (fixed
  port, bearer token, `--json` ready line, `/api/v1/meta` capabilities,
  DNS-rebinding fence) and `dsh web` (OS-picked port, token URL ->
  cookie exchange, concrete-IP bind, plugin-composed frontend — which
  failed to boot on this machine, the anti-pattern to avoid). Mobbin
  Web patterns checked for the dashboard/settings shapes (Linear as
  exemplar).

Phase 1 — Configure + launch (`f3b97a8`, spec `f1bf2bc`):

- `gauntlet web [--port N] [--host IP] [--json]`: token -> HttpOnly
  cookie exchange, Host-header fence, `/api/v1/meta|config|argv|
  dry-run|runs`, go:embed vanilla-JS frontend (no build step, no new
  modules). Reviews screen with per-review summary/prompt preview,
  agents with model/effort pins, live argv preview with pick-parity
  emission rules and parity tests mirrored from pick's own suite.
- Adversarial review (hydra-reviewer subagent, 4/10) before commit;
  fixes landed in the same commit series: loopback enforced at parse
  (LAN/wildcard binds refused), cross-port CSRF closed (JSON content
  type + same-authority Origin on mutating routes), strict state
  decoding (no silent all-zero launch), model/effort pins no longer
  dropped when all agents are ticked, builder blocks invalid flag
  combinations with named reasons, jobs clamped to CPUs server-side,
  dry-run mirrors the CLI's missing-agent refusal.

Seam fix the web server forced (`81f29c8`):

- `LoadCustomFile` is now idempotent and atomic: unchanged file is a
  no-op reload (the case-clash guard fired on the second load in one
  process), a changed file validates fully before replacing its
  previous definitions, deleting the file unregisters them, and a new
  `ReplaceCustom` swaps definitions under one lock (no
  unregister->register gap for a live run to fall through).

Follow-up fixes the same day:

- Browser auto-open on startup, `--no-open` to suppress, `--json`
  never opens (`42de418`).
- Directory defaults to the server's start directory (via `/meta`);
  outside a git repository the config load previews the bundled set
  instead of walking the whole tree (`prompt.DiscoverBundled` + a
  20s bound on the repo walk fallback) — `$HOME` went from a >25s
  hang to ~0.07s (`3576794`).
- Suggest became its own step (nav section with preview/tick/apply)
  instead of a card buried in Reviews; empty previews now explain
  themselves (file signals need a project tree) and surface scan
  errors (`3576794`, `79f9f7c`).

Semantic search (`a47b4c1`):

- Ten subagents read all 70 bundled prompts (7 each) and returned
  keywords, natural request phrases, and a layman line per review;
  merged into `internal/prompt/semantic_data.go` with a coverage test
  (`TestSemanticTermsCoverBundledReviews`). Deliberate splits from the
  prompt bodies: appearance -> `uislop-review`, usability friction ->
  `ux-review`, load weight -> `webperf-review`.
- Reviews groups start collapsed (click to expand, search
  auto-expands matches); All on/off controls (matches only while
  filtering); tokenized diacritic-folded matching over
  name/summary/goal/sets/vocabulary.

Phase 2 — Live run (`de9ef24`):

- `run()` taps one bus subscription into the server's SSE fan-out at
  bus creation and registers finish/cancel/run-id there; endpoints
  `GET /runs/current[/events]`, `POST .../pause|resume|finish|stop`.
- `PauseGate` on `runner.Config` (nil on the CLI) waited on at each
  attempt launch in `runReviewExcluding` — one placement covers
  sequential, lanes, stacked, retries, and fallbacks; commit/merge
  launches bypass it so landed work still lands. `RequestFinish` and
  `RequestStop` resume the gate so finish-while-paused cannot hang.
  Pause semantics: in-flight reviews finish, no new attempt starts
  until resume or cancel.
- Verified end-to-end with a fake agent in a scratch repo: sec-review
  started, pause held doc-review for the whole window, resume started
  it within ~0.1s, finish drained it, `web_done exit 0`.

Later the same day: a Target branch selector in the web UI's Run section
(gauntlet has no branch-ref mode, so a non-current target shows the
`git worktree add` + `gauntlet -C` commands and blocks Launch instead of
launching against the wrong checkout), verified in the browser against
this repo (`main` target).

Local-only (not in this repo): the machine's OpenCode config pinned
`stealth/tinsel-alpha` limits to the provider-published
context 1048576 / output 943718 (was falling back to 200000/32000
defaults).

Drift fixed en route, each its own commit: stale `x/text` import-site
pin (`f38e6d2`), `go fix` modernizations that this machine's Go 1.27.4
reports but the pinned 1.27.1 does not (`381236b`), and THREAT_MODEL
pointer/stamp refresh for the new listening surface (R10).

Verification: `make check` (fmt/tidy/go fix/vet/staticcheck, all three
tag sets), full `make test` (race), `make check-scripts` (incl. the
new `node --check` scope for `webassets/app.js`, mirrored in CI), plus
browser smokes for config/suggest/search/pause. Known pre-existing
failures before this branch: none outstanding after the drift fixes
above (the two stale THREAT_MODEL pointers on `main` were refreshed
with the stamp).

Follow-ups: Phase 3 history pages (runs table, replay, resume list)
per [WEB.md](WEB.md); push `web-ui` / open a PR (and move the
`1.57-tommy-dev` tag) when ready; site copy only if the landing page
gets a web UI section.
