# gauntlet: project conventions

The Go implementation of gauntlet, dispatching bundled review prompts to installed AI
coding agents, which apply fixes to the working tree. `TAGS` selects the tag set (`sqlite` by default): `TAGS=notoktop` drops transcript (toktop) reading and, carrying no `sqlite` tag, the database driver too (crush then reports nothing); `TAGS=` keeps transcript reading but drops the sqlite driver (crush reports nothing likewise). The sqlite driver reports crush usage only in a build carrying both tags (for example `TAGS=sqlite,notoktop`). See `cmd/gauntlet/help_sqlite.go`, `cmd/gauntlet/help.go` (`crushNote`).

## Rules that are not style preferences

- **Concurrency in one repository requires isolation.** Reviews run
  sequentially in place, as `--jobs N` persistent lane worktrees with a
  merge step, or as a stacked-PR pass (`--stacked-prs`) that advances one
  isolated worktree sequentially. Later `--max-loops` rounds continue from
  the last pushed tip, reusing a retained checkout or creating a new one.
  Those are the only modes, and each keeps the invariant: no flag lets two
  agents share a tree. Every checkout a run cuts lives under
  `.gauntlet/worktrees` in the reviewed repository, gitignored, and no run
  cuts one elsewhere: the per-review, lane (`AddWorktree`, including
  `--split` copies in lanes), conflict-resolution, and upstream-merge
  checkouts, the retained stacked-PR checkout a later `--max-loops` round
  reuses, the base snapshot a
  stacked run reads prompts from (`AddSnapshotWorktree`, cut in
  `cmd/gauntlet/stack_preflight.go`), detached at the fetched base so an
  uncommitted or local-only `*-review.md` cannot steer a run that publishes
  remote-based work, the detached landing checkout
  (`MergePinned`) a `--jobs-target` land cuts, and the merge-into scratch
  checkout (`MergeInto`). The other paths a run writes are `.gauntlet.lock`
  at the reviewed tree's root and the journal under the state directory
  (`GAUNTLET_HOME`, else `$XDG_STATE_HOME/gauntlet`, else
  `~/.local/state/gauntlet`; its `runs/` subdirectory by default).
- **Never fake data in the dashboard.** Missing shows as `n/a` (an unlit
  meter shows its remainder); a live rate is the weighted blend of measured
  samples, never invented, copied, or reconstructed. Deleting the blend is
  a behavior change, not a cleanup.
- **Containment is prompt text plus process discipline.** Changing the rule
  files in `internal/prompt/rules/` changes what agents are allowed to do:
  treat those files as security-relevant.
- **Untrusted input** is anything from the reviewed repository: prompt names,
  descriptions, agent output. Sanitize before display, never interpolate into
  a prompt without fencing.
- **Nothing git-visible names this tool.** Commit subjects, merge messages, and
  PR titles and bodies say what changed, never "gauntlet", the review pass, or
  the automation behind it. Write "the CLI", "the dashboard", or the package.
  `internal/prompt/rules/commit.md` states it for agents,
  `internal/runner/subject.go` drops an agent subject that credits a model
  and writes one from the changed files (`internal/runner/subject_test.go`
  pins that); it holds for commits
  written by hand here too. Two exceptions. A literal identifier the message is
  about: `GAUNTLET_HOME`, `gauntlet pick`, `.gauntlet.lock`. And the refs the
  runner cuts for itself (`AddWorktree`, `AddStackWorktree`, and the
  `--jobs-target` landing ref), namespaced `gauntlet/...` (`refs/gauntlet/
  jobs-target/<branch>` parks a landing while its branch is checked out) and
  `review/...` so a reviewed repository can list and delete them as a set.
  A stacked PR body names the branch it stacks on: layers publish
  sequentially, `gh pr create` still needs a base, and the body is the
  human-readable chain record.
- **A conflicting merge is resolved or keeps its branch.** The conflict step
  may hand it to an agent in a scratch checkout; what comes back unresolved
  stays on its branch. Losing a review's entire output silently is worse than
  a noisy failure.
- **Never lower a gate to pass it.** `COVER_MIN`, a lint or vet rule, a test,
  or a pinned tool version in the Makefile is not a knob for a change that
  fails it: fix the code the gate rejects. Only sanctioned pin change:
  raising `COVER_MIN` when CI supports it.

## Build and test

See [CONTRIBUTING.md](CONTRIBUTING.md) for setup and the release workflow.

- `make doctor` reports every missing prerequisite in one run, each with the
  target that needs it. `make doctor-core` (what `make setup` gates on) checks
  only what build and test-pkg need, skipping the screenshot, release, and
  script-lint prerequisites. Any target that gains a prerequisite must
  name it in the `doctor` recipe in the same change;
  `TestMakefileDoctorPreflightsEveryPrerequisite` holds the recipe to its items.
- `make check` requires an empty `go mod tidy -diff`, checks formatting without
  rewriting, then runs `go fix -diff`, `go vet`, and staticcheck (`-checks=all`)
  under `sqlite`, bare, and `notoktop` tags. Use `make fmt` (`gofmt -s -w`) for
  formatting; apply Go fixes under the tag set that reported them. Staticcheck
  runs with `go run` at `STATICCHECK_VERSION`, pinned only in the Makefile.
- `make ci` runs `make check` (all three tag sets) and `make test` for the
  selected `TAGS` (default `sqlite`) — the Go half of a PR. CI also tests all
  three tag sets on Linux and macOS, enforces the coverage floor (`make
  cover`, Linux/sqlite only), runs the scripts lint (`make check-scripts`),
  and runs the dist job (`make artifacts`, `make smoke`, `make repro`) on
  both OSes (`dist` itself runs inside `artifacts` on each; macOS adds
  `repro-macos`); local `make ci` runs none of those.
- `make verify` must pass before you push: `make check`, `make check-scripts`,
  and tests under all three tag sets. It excludes coverage and the release
  checks. `make ci` alone does not run the scripts lint or the bare/notoktop
  suites.
- `make check-scripts` runs version-pinned ruff, `ty check` (with rich's
  type information, every rule at error), and yamllint `--strict` through
  uvx, plus shellcheck and `node --check` from PATH, `make site-check`
  (the pinned wrangler's site dry run), and pinned Biome (`make check-web`,
  through npx). Rules live in `pyproject.toml` and `.yamllint`.
  `make check-workflow-shell` (folded `>` `run:` bodies refused by name)
  and `make check-readme-shell` are part of it, so a new workflow step or
  README `sh` block needs no Makefile change. Locally, shellcheck and node
  version drift only warn (`make check-scripts` notes the mismatch); in
  CI the node pin fails the job, shellcheck stays warn-only. `make
  fmt-scripts` applies ruff formatting and `make fmt-web` (Biome).
- `make vuln` scans dependencies for reachable vulnerabilities with the
  pinned `GOVULNCHECK_VERSION`; run it when a change touches `go.mod`,
  `go.sum`, a Go or assembly source file, `internal/prompt/prompts/*.md`,
  `internal/prompt/rules/*`, `cmd/gauntlet/webassets/**`, the Makefile,
  `.go-version`, or anything under `.github/workflows/` (the `vulnscan`
  workflow triggers on the same paths).
- `make test RUN=TestName` runs the suite with race detection and shuffled order.
  `make test-pkg PKG=./internal/prompt [RUN=TestName]` selects one package;
  `make test-fast PKG=...` omits race detection for the edit loop.
- `make cover` enforces `COVER_MIN`. Raise the floor only when CI supports
  it; never lower it to fit a change.
- Run `make dist`, `make artifacts VERSION=ci`, `make smoke VERSION=ci`, and
  `make repro` when changing release recipes. Artifacts require the exact Go
  release (`make toolchain`), rather than the language minimum accepted by
  `make check`. Repro builds twice from separate trees; `make release` also
  requires `make clean-tree`.
- Tests must use a disk-backed scratch directory outside this repository's
  ignored paths, or prompt discovery sees its own fixtures as ignored.
  The Makefile sets `TMPDIR` to `$(HOME)/.cache/gauntlet/test` and unexports
  an inherited value; override it on the make command line.
- Makefile recipes, workflow behavior, and tool pins are held by
  `cmd/gauntlet/{makefile,ci,deps}_test.go`. Update their contracts with changes.
- Record user-visible changes under `## Unreleased` in `CHANGELOG.md`. Each
  impact heading (`Added`, `Changed`, `Deprecated`, `Removed`, `Fixed`,
  `Security`) appears at most once per version. `Removed` is forbidden under
  Unreleased: removals are breaking and wait for a major release. Internal
  refactors without visible behavior need no entry.

## Layout

`cmd/gauntlet` is flags and dispatch, and `cmd/sbom` is the release-time
command behind the `sbom.json` every release ships. No package inside
`internal/` imports `ui`, so headless runs do not depend on the dashboard.
The layering is pinned in `allowedInternalImports`
(`cmd/gauntlet/layout_test.go`): a new internal package or a new edge between
two of them lands there and in `docs/DESIGN.md` in the same change, or
`make test` fails on an undeclared package.
`docs/DESIGN.md` is the map. A new bundled review is
`internal/prompt/prompts/NAME-review.md`, whose `Summary:` line is the README
grid cell, plus its stem in `goldenReviewNames`
(`internal/prompt/contract_test.go`) and documented in `CHANGELOG.md`; review
names are API. The set it belongs to is `internal/prompt/sets.go`, and a new
set name is pinned in `goldenSetNames`, beside `goldenReviewNames`. The grid
lives between the `BEGIN REVIEWS` and `END REVIEWS` markers in `README.md`, and
its test (`TestReadmeGridMatchesBundled`) prints the finished block to paste
back, so no cell is transcribed by hand.

## Tree conventions

- Every `.go` file opens with the two-line header
  (`// Copyright (C) 2026 Marcel W. Wysocki`, then
  `// SPDX-License-Identifier: AGPL-3.0-or-later`), which
  `TestEveryGoFileCarriesTheLicenseHeader` holds every file to (the year is
  any four digits; ruff's `CPY` rule holds the scripts the same way). Text is
  LF (`.gitattributes`), and the runner needs POSIX process groups, `flock`,
  `O_NOFOLLOW`, and `syscall.Exec`, so Linux and macOS only.
- A direct module in `go.mod` must be a tagged release, imported by a non-test
  file, allowed for its import sites in `directModuleSites`, licensed MIT or
  BSD-3-Clause, and named in the tables under `## External dependencies` in
  `docs/DESIGN.md`: `cmd/gauntlet/deps_test.go` fails on any of the five
  (`TestDirectModule*, TestDesignDocumentsLinkedModules,
  TestLinkedModuleLicenses`).
- `CLAUDE.md` is a symlink to `AGENTS.md`, not a copy: edit `AGENTS.md` and
  leave the link alone, or every Claude session reads whatever the copy last
  said (`TestClaudeMdLinksToAgentsMd`).

## Docs

- Any Markdown or comment you touch is held to doc-review's density rule
  (`internal/prompt/prompts/doc-review.md`, section 11, "Density"): fewest
  words for the same meaning, no redundancy or filler, with every
  constraint, path, command, reference, status, and decision kept and
  machine-readable directives unchanged.
- `uv run --isolated scripts/suggest-calibrate.py` scores the file-signal
  suggester (`--suggest-agent gauntlet`, the default) against what agents
  picked in past runs whose `--suggest-agent` named one, read from the journal
  under `GAUNTLET_HOME` (none recorded: it says so and exits nonzero). Run
  before and after touching `internal/evidence/suggest.go`; read
  recall/precision as movement, not a grade (agent pick is a reference, not
  ground truth). `--detail` prints per-directory misses. Full rationale: the
  script's docstring and [CONTRIBUTING.md](CONTRIBUTING.md).
- `assets/dashboard.png`/`launcher.png` (+ resized/WebP/AVIF variants and
  `site/public/` copies) are the README/site screenshots: regenerate with
  `make shots` (`scripts/shots.sh`) whenever the screen changes shape.
  `internal/ui/shots_test.go` writes the `.ansi` frames; nothing else in
  the build reads them. Prerequisites (bash, uv, Chromium, ImageMagick,
  ffmpeg, fontconfig, the fonts `scripts/shots/render.py` names): see
  [CONTRIBUTING.md](CONTRIBUTING.md).
- `docs/THREAT_MODEL.md` carries a `Last reviewed: <date> against commit
  <sha>` stamp. Its `Makefile:<line>` pointers are checked against the named
  target by `TestDocsPointAtTheMakefileLineTheyName`
  (`cmd/gauntlet/makefile_test.go`); other source pointers are checked by
  `cmd/gauntlet/threatmodel_test.go`. Re-read the controls and update the
  stamp when a change adds or removes a surface.
- `README.md` is the landing page: keep it short; detail belongs in `docs/`.
- A new flag is documented in `docs/CLI.md`, the help table in
  `cmd/gauntlet/help.go`, `CHANGELOG.md`, and `goldenFlagNames`
  (`cmd/gauntlet/contract_test.go`); flags are API. A new environment
  variable needs `docs/CLI.md`, the `helpEnvVars` table in `help.go`, a
  `.env.example` entry, `goldenEnvVars`, and `CHANGELOG.md`; the contract
  test reads both directions, so a leftover template name also fails.
- `docs/IDEAS.md` records what was deliberately not built, and why. Move an
  entry out of it when it ships; do not leave both.
