<!-- The header hangs from the left edge the wordmark and the running text
     share, as site/public/index.html does: a centered logo, tagline, badge
     row, and screenshot is the shape every generated README has, and nothing
     here is centered in the product either. The two badges left are the CI
     and release state, the release one in the mark's teal rather than the
     badge service's default green; a license and platform badge say what the
     text below already says. -->
<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img src="assets/logo-light.svg" alt="gauntlet" width="420" height="122" fetchpriority="high">
  </picture>
</p>

<p>
  <em>Run your codebase through the gauntlet: 74 specialized review prompts,
  dispatched to whichever AI coding agents you have installed, applying fixes
  directly to the working tree.</em>
</p>

<p>
  <a href="https://github.com/maci0/gauntlet/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/maci0/gauntlet/actions/workflows/ci.yml/badge.svg" loading="lazy" decoding="async"></a>
  <a href="https://github.com/maci0/gauntlet/releases/latest"><img alt="latest release" src="https://img.shields.io/github/v/release/maci0/gauntlet?color=0e96a8" loading="lazy" decoding="async"></a>
</p>

<p>
  <picture>
    <source type="image/avif" srcset="assets/dashboard-900.avif 900w, assets/dashboard-1800.avif 1800w, assets/dashboard.avif 2574w" sizes="(max-width: 900px) 100vw, 900px">
    <source type="image/webp" srcset="assets/dashboard-900.webp 900w, assets/dashboard-1800.webp 1800w, assets/dashboard.webp 2574w" sizes="(max-width: 900px) 100vw, 900px">
    <img src="assets/dashboard-900.png" srcset="assets/dashboard-900.png 900w, assets/dashboard-1800.png 1800w, assets/dashboard.png 2574w" sizes="(max-width: 900px) 100vw, 900px" alt="The gauntlet dashboard: an activity chart, one lane per agent with live token rates, the review grid with each review's run count, and a normalized feed" width="900" height="547" loading="lazy" decoding="async" fetchpriority="low">
  </picture>
</p>

One binary loops 74 review prompts over your repository, hands each one
to an agent CLI you already have installed, and applies what it finds.

- **Isolation when it runs in parallel.** `--jobs N` gives N persistent lane
  worktrees, each assigned its share of the loop's reviews up front, each
  review on its own branch, merged back one at a time. Concurrent agents never
  share a working tree.
- **Unmerged review stacks.** `--stacked-prs` runs reviews in one isolated
  worktree and opens each changed review as a child PR of the previous one.
  The branch in your editor is never changed.
- **Many repositories at once.** `--dirs a,b,c` reviews several trees, each
  with its own lock, baseline, and lane. `--jobs` applies within each.
- **A dashboard.** `--tui` puts lanes, throughput, the review grid, and a
  normalized feed on one screen.
- **Readable output.** Spinner frames, escape sequences, repainted progress
  lines, tool gutters, and duplicate narration are collapsed rather than
  echoed, per agent.
- **Measured, never guessed.** Token counts come from what the agent prints,
  its session transcript, and its machine-readable mode; an agent that reports
  nothing shows no rate.
- **A record.** Every run is JSONL under `~/.local/state/gauntlet`, replayable with
  `gauntlet show`. A run an OOM kill or a crash cut off continues with
  `gauntlet resume`.
- **Self-updating, hot-reloading.** A running loop takes a new binary between
  reviews without losing its counters.

## Quick start

Check which installed agents gauntlet can use, then compose a run:

```sh
gauntlet doctor
gauntlet pick
```

Run one isolated, unmerged PR stack from `main`:

```sh
gauntlet -r quick --stacked-prs --pr-base main
```

## Install

Install the latest release binary:

```sh
mkdir -p ~/.local/bin
release=$(curl -fsSL https://api.github.com/repos/maci0/gauntlet/releases/latest) || exit 1
ver=$(printf '%s\n' "$release" | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
if [ -z "$ver" ]; then echo "install failed: could not resolve the latest release" >&2; exit 1; fi
os=$(uname -s) || exit 1
os=$(printf '%s\n' "$os" | tr '[:upper:]' '[:lower:]')
case "$os" in
linux|darwin) ;;
*) echo "install failed: unsupported platform: $os (linux and darwin only)" >&2; exit 1 ;;
esac
arch=$(uname -m)
case "$arch" in
x86_64) arch=amd64 ;;
aarch64|arm64) arch=arm64 ;;
*) echo "install failed: unsupported machine architecture: $arch" >&2; exit 1 ;;
esac
asset="gauntlet_${ver}_${os}_${arch}"
base="https://github.com/maci0/gauntlet/releases/download/v${ver}"
# Download under the name checksums.txt lists, verify that file, and only then
# install it as gauntlet. The subshell aborts on the first failure, so a
# mismatch leaves nothing executable behind.
(
	set -e
	cd ~/.local/bin
	curl -fsSL "$base/$asset" -o "$asset"
	curl -fsSL "$base/checksums.txt" -o checksums.txt
	awk -v a="$asset" '$2 == a || $2 == "*"a' checksums.txt > asset.sha256
	if [ ! -s asset.sha256 ]; then
		echo "install failed: checksums.txt has no entry for $asset" >&2
		exit 1
	fi
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -c asset.sha256
	else
		shasum -a 256 -c asset.sha256
	fi
	rm -f asset.sha256 checksums.txt
	mv "$asset" gauntlet
	chmod +x gauntlet
)
```

`~/.local/bin` must be on `PATH`. Most Linux environments already put it
there; on macOS, add it.

Or build and install from source:

```sh
make install                     # into ~/.local/bin
make install BINDIR=/usr/local/bin   # or wherever the machine keeps binaries
```

Check or update the installation:

```sh
gauntlet doctor
gauntlet update
```

`doctor` probes the machine rather than the platform name: the git version,
and whether this host can confine an agent's filesystem writes (Landlock on
Linux, Seatbelt on macOS). A host that cannot runs with `--no-sandbox`.

Coming from the Python `gauntlet-review` package: the flags are the same.
Remove it with `uv tool uninstall gauntlet-review` (or `pipx uninstall
gauntlet-review`).

To uninstall, delete the binary (`rm ~/.local/bin/gauntlet`, or the `BINDIR`
it was installed into), what `gauntlet update` keeps beside it
(`gauntlet.previous`, `gauntlet.previous.sha256`, and `gauntlet.update.lock`),
and the run history, presets, and agent definitions
(`rm -r ~/.local/state/gauntlet`). A reviewed repository keeps `.gauntlet/` and
`.gauntlet.lock` at its root; delete those too.

Linux and macOS only: the runner needs process groups, `flock`, `O_NOFOLLOW`,
and `execve`, which Windows has no equivalent for.
Git 2.24 or newer: branch and revision arguments are separated with
`--end-of-options`, which older git rejects.

Supported agents: `claude`, `codex`, `gemini`, `qwen`, `grok`, `agy`,
`cursor-agent`, `kimi`, `opencode`, `crush`, `clanker`, `dsh`, `microagent`,
`zcode`, the pi family (`pi`, `prime-agent`, `feynman`, `omp`), and GitHub
Copilot (`copilot`). `clanker`, `omp`, and `copilot` run only when named with
`--agents`. At least one agent must be on `PATH`. Any other agent is added
without a new binary: `--agent-cmd` for one run, `~/.local/state/gauntlet/agents.json` to
keep it (see
[docs/CLI.md](docs/CLI.md#defining-an-agent-gauntlet-does-not-ship)).

## The reviews

Every review is one prompt file. Run all of them, a named set (`-r quick`,
`-r standard`, `-r security`, `-r backend`, `-r frontend`, `-r shipping`,
`-r agents`, `-r devops`, `-r 3d-graphics`, `-r gpu-performance`,
`-r cpu-performance`, `-r perceived-performance`, `-r game-development`,
`-r build-ci-speed`, `-r ocd`,
plus the discovered `all` and `project`), or any list you like.
`gauntlet --list` prints this table with what is scheduled.

<!-- BEGIN REVIEWS: generated from internal/prompt/prompts, checked by TestReadmeGridMatchesBundled -->
| Review | Finds |
| --- | --- |
| `a11y-review` | keyboard, screen readers, contrast, motion, WCAG 2.2 AA |
| `agentrules-review` | the CLAUDE.md and AGENTS.md files every session pays for |
| `animation-review` | animation-timed gameplay, events, root motion, rigs |
| `api-review` | REST, GraphQL, and gRPC surfaces: consistency, correctness |
| `arch-review` | module boundaries, dependency direction, layering |
| `assetpipe-review` | export axes, one validator, provenance, atomic publish |
| `authz-review` | IDOR, unprotected admin routes, cross-tenant leakage |
| `bench-review` | benchmark verdicts that pass regressions or fail no-ops |
| `build-review` | reproducible, hermetic builds and a pinned toolchain |
| `buildspeed-review` | slow compiles, default targets, edit-to-result time |
| `cache-review` | stale reads, cross-tenant bleed, stampedes, growth |
| `cispeed-review` | pre-push and CI time: measured first, skipped last |
| `cli-review` | exit codes, stdout vs stderr, piping, --help, clispec |
| `code-review` | maintainability, correctness, consistency, simplicity |
| `compat-review` | path separators, bashisms, endianness, musl vs glibc |
| `concurrency-review` | races, deadlocks, and corruption under load |
| `config-review` | precedence, validation, secrets in the wrong place |
| `container-review` | probes, graceful shutdown, image hygiene on Kubernetes |
| `db-review` | schema, queries, migrations, data integrity |
| `ddd-review` | bounded contexts, domain language, aggregates, tactical DDD |
| `deps-review` | necessity, supply-chain risk, maintenance burden |
| `design-review` | tradeoffs, alternatives, data modeling, fit to scale |
| `doc-review` | docs and comments that disagree with the code |
| `dr-review` | what is backed up, and has restore ever been proven |
| `dst-review` | can a single seed replay the whole run byte-for-byte |
| `dx-review` | clone to passing tests without losing an afternoon |
| `error-review` | silent data loss, misleading behavior, cascading failure |
| `functionality-review` | the gap between intended and actual behavior |
| `fuzz-review` | untrusted-input surfaces with no fuzz harness |
| `gamearch-review` | game rules vs drawing, saves, content, mods, playtests |
| `gameloop-review` | speed vs frame rate, catch-up, lost input, pause, caps |
| `gfxassets-review` | textures, mips, model limits, glyph caches, frame I/O |
| `gitops-review` | Argo CD / Flux delivery: pinning, sync, drift, secrets |
| `gpubench-review` | pinned GPU clocks, A/A noise floor, calibrated counters |
| `gpuperf-review` | GPU passes, compute kernels, memory and transfers |
| `helm-review` | chart templating, values contract, hooks, CRDs |
| `hotpath-review` | per-frame and per-pixel loops: less work, same output |
| `i18n-review` | translations, locale formatting, layout in other scripts |
| `idempotency-review` | what happens when the operation runs twice |
| `infra-review` | CI/CD, IaC, deployment, environment wiring |
| `k8s-review` | manifests, kustomize structure, API deprecations |
| `lint-review` | linters present, strict enough, and blocking CI |
| `llm-review` | prompt injection, cost, and unvalidated model output |
| `memory-review` | data layout, access patterns, retention, peak memory |
| `minimalism-review` | prove every line is needed, or delete it |
| `mobile-review` | lifecycle, offline, battery, permissions, store readiness |
| `netcode-review` | authority, wire bytes, deltas, loss, lag and joins |
| `numerics-review` | money in floats, truncating casts, negative modulo |
| `o11y-review` | logs, metrics, traces, alerts, and whether they connect |
| `perf-review` | algorithms, memory, I/O, startup: measured, not guessed |
| `perfectionism-review` | the missing half, the last case, the known shortcut |
| `pkg-review` | deb, rpm, Flatpak, wheels, images: what actually ships |
| `power-review` | C-states, wakeups, idle burn, timers, radios, battery |
| `prefetch-review` | cache readiness, predictive loading and wasted work |
| `privacy-review` | personal data collected, shared, retained, deleted |
| `prompt-review` | whether these prompts work as instructions to an agent |
| `release-review` | semver honesty, breaking changes, changelog, migration |
| `render-review` | color, depth, winding, resize, lifetimes, pixel checks |
| `resource-review` | handles, goroutines, listeners, maps that only grow |
| `responsiveness-review` | input to feedback, usable content, stalls and frame pacing |
| `sdk-review` | the integrating developer's experience of the surface |
| `sec-review` | exploitable vulnerabilities and missing controls |
| `simd-review` | vector lanes and threaded loops: same bits, shipped ISA |
| `skills-review` | does the skill fire, teach, and stay cheap when loaded |
| `slop-review` | machine-written noise: dead code, restating comments |
| `specs-review` | requirements and decision records the code contradicts |
| `tdd-review` | concrete bugs fixed through red, green, refactor |
| `test-review` | tests that give false confidence or miss real bugs |
| `threat-review` | attack surface, trust boundaries, a living threat model |
| `time-review` | DST, leap days, wall-clock durations, cron that misfires |
| `uislop-review` | the interchangeable generated look, no visual identity |
| `unicode-review` | encodings, NFC/NFD, length in the wrong units |
| `ux-review` | friction and confusion from the user's side |
| `webperf-review` | bytes on the wire, blocking the first paint |
<!-- END REVIEWS -->

## How a run works

Reviews run one at a time against your working tree, forever, until you stop
them. `--jobs N` buys parallelism with isolation instead: N persistent lane
worktrees split each loop's reviews round-robin when the loop starts, each
review on its own branch. The runner commits each one and merges them back
one at a time.

Stack mode is sequential for a different reason: every review must see the
commits below it. From base `main`, changed reviews produce `review/01-… → main`,
then `review/02-… → review/01-…`, and so on. The PRs stay open. The scratch
checkout is removed after the pass pushes at least one layer and every changed
layer has a confirmed PR; otherwise it is kept and its path is logged. The
remote base is fetched without moving your local branch. If the original
checkout has uncommitted files, gauntlet names them
and asks before leaving them out of the review. See
[stacked pull requests](docs/RUNS.md#stacked-pull-requests) for the branch
lifecycle and recovery rules.

```mermaid
flowchart LR
    T[your branch<br/>clean tree] --> S[loop schedule<br/>review i to lane i mod N]
    S --> L0[lane-0]
    S --> L1[lane-1]
    S --> L2[lane-2]
    L0 --> C[runner commits]
    L1 --> C
    L2 --> C
    C --> M[merge --squash<br/>one at a time]
    M --> T2[your branch]
    M -. conflict .-> R[agent resolves<br/>in a scratch checkout]
    R -. merged .-> T2
    R -. unresolved .-> K[branch kept<br/>run exits nonzero]
    classDef tree fill:#e0f1f4,stroke:#0e96a8,color:#0b4a55
    classDef work fill:#fdf3d9,stroke:#b8891b,color:#5c4210
    classDef step fill:#e6f0e6,stroke:#3f7d3f,color:#1f3d1f
    classDef fail fill:#fbe4e6,stroke:#c0392b,color:#6b1f18
    class T,T2 tree
    class S,L0,L1,L2,R work
    class C,M step
    class K fail
```

`--jobs` counts per directory, so `--dirs a,b,c -j 4` is up to 12 agents at
once. A branch that will not merge is handed to an agent, which resolves it in
a scratch checkout; what it cannot resolve stays on its branch for you
(`--resolve-conflicts=false` skips the attempt). Everything lands
on the branch you are already on; `--merge-into BRANCH` is what carries a
loop's committed work anywhere else. The details, plus the run journal and hot
reload, are in [docs/RUNS.md](docs/RUNS.md).

## Dashboard

`--tui` renders the screen at the top of this page: header, activity chart,
one lane per agent, the full review grid, and the feed. `gauntlet pick`
composes a run before it starts, and shows the command it is building while
you do:

<p>
  <picture>
    <source type="image/avif" srcset="assets/launcher-900.avif 900w, assets/launcher-1800.avif 1800w, assets/launcher.avif 2574w" sizes="(max-width: 900px) 100vw, 900px">
    <source type="image/webp" srcset="assets/launcher-900.webp 900w, assets/launcher-1800.webp 1800w, assets/launcher.webp 2574w" sizes="(max-width: 900px) 100vw, 900px">
    <img src="assets/launcher-900.png" srcset="assets/launcher-900.png 900w, assets/launcher-1800.png 1800w, assets/launcher.png 2574w" sizes="(max-width: 900px) 100vw, 900px" alt="The gauntlet launcher: review sets with descriptions, the installed agents, concurrency against the CPU count, and the composed command line" width="900" height="513" loading="lazy" decoding="async" fetchpriority="low">
  </picture>
</p>

`?` lists keys on either screen. See the [key tables and review glyphs](docs/CLI.md#dashboard-keys).
During a dashboard run, press `c` to open [runtime controls](docs/CLI.md#runtime-controls).

`gauntlet web` serves the same compose-and-watch flow in the browser on
loopback: it prints a token URL and opens it, mirrors `pick` (with
semantic review search, for example "ui appearance", and a suggest preview),
launches through the same parser and run path, and shows the run live
with pause/resume/finish/stop controls. See
[docs/CLI.md](docs/CLI.md#web-ui) and [docs/WEB.md](docs/WEB.md).

## Trust model

Agents run with filesystem writes sandboxed by default (Landlock on Linux,
Seatbelt on macOS); their permission prompts are disabled. Prime Agent may
send work to a pre-existing daemon outside that sandbox; see
[the sandbox documentation](docs/CLI.md#filesystem-write-sandbox). The other
controls: prompts are read with `O_NOFOLLOW` and size-capped; agent binaries
resolve on a `PATH` without cwd-relative entries; git runs with
`core.fsmonitor` and `diff.external` blanked, `core.hooksPath=/dev/null`,
`core.pager=cat`, and the reviewed repository's own signing program ignored;
untrusted text is stripped of control and bidi characters before display;
and a `flock` on `.gauntlet.lock`, plus an in-process registry of held locks
(macOS converts a second `flock` instead of failing it), keeps two runs out of
one directory.

Reviewing a repository you do not trust still means running it in a container.
The boundaries are drawn one by one in
[docs/THREAT_MODEL.md](docs/THREAT_MODEL.md).

## Token counts

Counts come from what the agent prints, its machine-readable mode
(`--stream`), its own session transcript, and, for the two agents that keep
databases instead (crush, opencode), those. The release build reads all of
them; `make build TAGS=` drops the SQLite driver, and `make build
TAGS=notoktop` drops transcript reading as well. `gauntlet doctor` says which
build you have. opencode's store holds every project on the machine, so it is
read only with `--opencode-db`. Per-agent coverage and the public reading API
are in [docs/TOKEN_TELEMETRY.md](docs/TOKEN_TELEMETRY.md).

## Metrics and tracing

A review run serves Prometheus metrics on loopback, with no setup:

```sh
metrics=$(curl -fsS http://127.0.0.1:9464/metrics) && printf '%s\n' "$metrics" | grep '^gauntlet_'
```

`gauntlet_tokens_total` (live, by agent, review, and output or thinking),
`gauntlet_reviews_total` (by status), `gauntlet_review_duration_seconds`, and
`gauntlet_reviews_in_flight`. `OTEL_EXPORTER_PROMETHEUS_PORT` moves it,
`OTEL_METRICS_EXPORTER=none` turns it off.

Set `OTEL_EXPORTER_OTLP_ENDPOINT` and the run also pushes OTLP/HTTP JSON: a
`gauntlet run` span, an `invoke_agent {agent}` span per review attempt, and the
same metrics. Each agent gets a `TRACEPARENT` naming its review span, and a
valid inbound `TRACEPARENT` parents the run.

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=https://collector:4318 \
OTEL_EXPORTER_OTLP_HEADERS='authorization=Bearer%20TOKEN' gauntlet
```

The other variables and what is exported:
[docs/TOKEN_TELEMETRY.md](docs/TOKEN_TELEMETRY.md#metrics-and-spans).

## Documentation

| Page | What is in it |
|---|---|
| [docs/CLI.md](docs/CLI.md) | every flag, environment variable, and exit code; defining your own agent |
| [docs/RUNS.md](docs/RUNS.md) | worktree isolation and merging, the run journal, updating and hot reload |
| [docs/DESIGN.md](docs/DESIGN.md) | architecture, concurrency model, and what each decision costs |
| [docs/TOKEN_TELEMETRY.md](docs/TOKEN_TELEMETRY.md) | where token counts come from, per agent, the public reading API, and metrics and span export |
| [docs/WEB.md](docs/WEB.md) | the browser UI: screens, API, security stance, and phasing |
| [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) | trust boundaries, what is validated where, and what is out of scope |
| [docs/IDEAS.md](docs/IDEAS.md) | things deliberately not built yet, and why |
| [CONTRIBUTING.md](CONTRIBUTING.md) | fresh-clone setup (`make setup`, `make doctor`), building, testing, and the checks a pull request runs |

## License

AGPL-3.0-or-later.
