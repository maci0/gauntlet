# Contributing

`make verify` must pass before you push: `make check`, `make check-scripts`,
and the suite under all three build-tag configurations. That is everything CI
runs on a pull request except the coverage, dist, reproducibility, and
vulnerability legs.
`make ci` is the Go-only half (`make check && make test`) and skips the
scripts lint, so a Python or shell change can be green there and red in the
`scripts` job.

## Prerequisites

On a new machine, start here:

```sh
make setup             # core prerequisites, build, and one package's tests
make doctor            # every prerequisite below, checked in one run
make doctor-core       # only what build and test-pkg need (what setup gates on)
```

`make setup` gates on `doctor-core`, not the whole-machine `doctor`: a
machine missing only a screenshot browser, ImageMagick, or the script-lint
tools still builds. `make doctor` names those too, with the targets that
need them.

It reports every missing tool at once, with what to install and which targets
need it, and exits 0 when nothing is missing. It also probes that it can write
the test scratch directory, the Go module cache (`GOMODCACHE`), `GOPATH`
(where `go run` fetches the pinned analyzers), the build cache (`GOCACHE`),
and the two directories wrangler writes its log and session to. For one that
a read-only home or a stale root-owned cache leaves unwritable, it names the
path and the override, such as `GOMODCACHE=/path/to/modcache`. Set the Go ones
in the environment, not with `go env -w`: the Makefile exports `GOENV=off`
over every recipe, so a value in the go env file never applies. The targets
also preflight their own tools, so an older Go fails `make build`,
`make vet`, and `make fmt` directly and `make check-scripts` names `uvx` and
shellcheck itself. `tar` and `cmp` for `repro`, `od` for `dist`, `install` for
`make install`, and a checksum tool for `artifacts` are checked by `make doctor`
alone.

- Go. The minimum is the `go` line in [go.mod](go.mod); any newer toolchain
  builds, tests, and formats the tree. The Makefile sets `GOTOOLCHAIN=local`,
  and `make build`, `make check`, and the test targets name what to install
  when the local Go is older. `make dist` and `make repro` instead require the
  exact release in `GO_VERSION` in the [Makefile](Makefile), which every CI job
  installs; a toolchain bump edits that one line, and
  `make dist GO_VERSION=<x.y.z>` overrides it. `.go-version` declares that
  exact release for gimme/goenv-style switchers; it does not resolve the
  `go` line in `go.mod`.
- GNU make and git 2.24 or newer, on Linux or macOS. The runner needs POSIX
  process groups, the `flock` syscall, and `O_NOFOLLOW`, so there is no
  Windows build. `make doctor` checks the git floor the same way
  `gauntlet doctor` does.
- A C compiler for the race detector behind `make test`, `make test-pkg`,
  `make cover`, and `make ci`: GCC or Clang on Linux, the Xcode Command Line
  Tools on macOS. The test targets set `CGO_ENABLED=1` and check for one;
  `make build` disables cgo and needs none.
- On macOS, the system `/usr/bin/sandbox-exec` Seatbelt launcher, which
  sandboxed agent tests and runs need.
- `ffmpeg` and `rsvg-convert` on `PATH`, for the image proofs in
  `cmd/gauntlet` (`make test`, `make test-pkg`, `make cover`): ffmpeg decodes
  the WebP/AVIF twins, rsvg-convert rasterizes the site marks. CI installs
  both (`apt-get install ffmpeg librsvg2-bin` on Linux, `brew install ffmpeg
  librsvg` on macOS); without them locally those proofs log that they did
  not run and decide nothing, while CI fails the run for their absence.
  `make doctor` reports a missing one. The runner tests also require
  `perl` and `python3` (a detached grandchild, session ids) and fail by
  name without them; `make doctor` checks for both.
- `uvx` (from [uv](https://docs.astral.sh/uv/getting-started/installation/)),
  shellcheck, and node on `PATH`, for `make check-scripts` and so for
  `make verify`. The Go half of the tree needs none of them. macOS ships no
  shellcheck: `brew install shellcheck`. Node's pin is in `.node-version`
  (read by nvm/fnm/volta) and must match `NODE_VERSION` in the Makefile.
  Python is pinned in `.python-version`; with uv installed, the declared
  interpreter is fetched on demand, and `make doctor` reports when neither a
  local Python nor uv can provide it.

## Build and test

```sh
make build            # ./gauntlet for this host
make test             # every package, race detector, shuffled order
```

`make test` is a gate, not a loop: it takes minutes under the race detector,
and `internal/runner` is most of the wait. While you work, run one package or
one test:

```sh
make test RUN=TestStripReportSections            # one test anywhere in the tree
make test-pkg PKG=./internal/prompt              # one package
make test-pkg PKG=./internal/prompt RUN=TestStripReportSections   # one test in package
```

`test-pkg` uses the same tags, race detector, and temp directory as
`make test`, so a green loop stays green in the full run. It refuses to run
without `PKG`, and `make test PKG=...` refuses too rather than dropping the
package and running the whole tree. A `RUN=` pattern that matches no test is
an error that names the pattern, so a typo cannot pass as green.

Between two edits, `test-fast` is the same run without the race detector:

```sh
make test-fast PKG=./internal/runner                # one package, no race detector
make test-fast PKG=./internal/runner RUN=TestName   # one test in it
```

It keeps `-tags sqlite` and the shuffled order, so it builds what `test-pkg`
builds; run `make test-pkg` on the package before you push, since only the
race detector finds the interleavings. Plain `go test` drops the tags and
tests the no-database build, not the default one.

Benchmarks run in the shipped mode, without the race detector or coverage
instrumentation the gates use, so a figure taken there compares with a
release build:

```sh
make bench PKG=./internal/journal                    # one package's benchmarks
make bench PKG=./internal/journal RUN=BenchmarkName  # one benchmark in it
```

Tests must not write into a tmpfs or into an ignored path inside this repo:
the prompt discovery tests would see their own fixtures as ignored. The
Makefile points `TMPDIR` at `~/.cache/gauntlet/test` and ignores an exported
`TMPDIR`, since the usual one is a tmpfs; override it on the make command line
(`make test TMPDIR=...`). A directory that exists but cannot be written to (a
read-only home, another user's cache, a sandbox denial) is refused by the test
targets and by `make doctor`, with the path and the override.

A plain `go test` needs no override. The state root refuses to be created
through a component that is not a real directory, because that is how a planted
`runs/` symlink is kept from deciding where the journal writes, and macOS's
system `TMPDIR` is `/var/folders/...`, reached through the `/var` link to
`private/var`. Every package whose tests create a journal, a state file, or a
handoff resolves `TMPDIR` to its own real path in `TestMain` before the first
test, so the macOS default works and the planted-symlink refusal is still what
those tests check. A package that starts creating those paths needs the same
`TestMain`; without it the whole package fails with
`/var is not a real directory` on a correct setup.

The Makefile replaces any `GOFLAGS`, inherited or on the command line, with
`-mod=readonly`, so a drift from go.sum fails instead of rewriting the
lockfile. Three targets differ: `make staticcheck` and `make vuln` clear it
for the tools they `go run`, and `make tidy` runs `go mod tidy -diff` under
`-mod=mod` and only reports the diff. Change modules with `go get` and
`go mod tidy`. `gofmt` is the one in `$(go env GOROOT)`, not the first on
`PATH`.

`make bench` refuses `TESTFLAGS` on its command line: it forwards none, so a
build flag set there would time the plain build under that flag's name. The run
prints the shipped mode it timed (a `bench: plain+tags=...+cgo=0+...`
line) before the figure lines, so a copied figure carries its build
mode beside it.

To pass test flags, set `TESTFLAGS`; it replaces the default `-race -shuffle=on`:

```sh
make test TESTFLAGS='-race -shuffle=on -v'
```

Each package binary gets `-timeout=$(TEST_TIMEOUT)`, 60m by default, kept
when `TESTFLAGS` is replaced, as are `-count=1 -shuffle=on` forced after it,
so a stored result cannot answer for tests that never ran and the shuffled
order holds however `TESTFLAGS` was written. A package that selects no tests
under its build, and any test the run skips (`t.Skip` on an absent tool), is
named in the output: the gate refuses the empty package rather than passing
over it. go test's own 10m default is shorter than
`internal/runner` takes under `-race` on a host whose endpoint scanner delays
the first exec of each new script. Raise it on the command line:
`make test TEST_TIMEOUT=90m`.

The network is reached on first use only: the first `go` command downloads
the module graph, `check-scripts` downloads its pinned tools through `uvx`,
and `make vuln` downloads govulncheck (and reads the advisory database on
every run).

## Checks a pull request must pass

```sh
make ci               # make check && make test
make verify           # check, check-scripts, and the suite under all three tag sets
```

`make check` is `go mod tidy -diff`, a gofmt check, `go fix -diff`, vet, and
staticcheck, across the three tag configurations CI tests (default `sqlite`,
bare, and `notoktop`). It mirrors the first step of
[ci.yml](.github/workflows/ci.yml). Each finding names its fix:

- `needs gofmt:` is fixed by `make fmt`.
- A `go fix` diff names the invocation that applies it, under the tag set it
  came from (`go fix -tags sqlite ./...`, `go fix ./...`,
  `go fix -tags notoktop ./...`).
- A `tidy` diff means go.mod or go.sum no longer matches the module graph: run
  `go mod tidy` and commit the result.

staticcheck runs at the pinned `STATICCHECK_VERSION` through `go run`, so
nothing needs installing, and with `-checks=all`, so a check a later release
adds fails the gate instead of staying off. `make staticcheck TAGS=...` runs
one tag set.

The `scripts` job lints `scripts/` with ruff (rules in
[pyproject.toml](pyproject.toml)) and `ty check`, the YAML in
[.github/](.github) with yamllint `--strict` (rules in [.yamllint](.yamllint)),
runs shellcheck on `scripts/shots.sh`, on the
`examples/zcode/macos/zcode` launcher, on every workflow `run:` body
(`make check-workflow-shell`), and on every fenced `sh` block in
[README.md](README.md) and this file (`make check-readme-shell`), parses the JavaScript files,
`examples/zcode/macos/zcode-keyring.cjs`, the web UI's
`cmd/gauntlet/webassets/app.js`, `logos.js` and `theme.js`, and its test's
`cmd/gauntlet/testdata/page_test.cjs`, with `node --check`, and dry-runs
the site config with the pinned wrangler (`make site-check`).
`make check-web` runs pinned Biome through npx on JavaScript, TypeScript,
CSS, HTML, SVG, JSON and JSONC across the repository. `make fmt-web`
formats the same files, including the site's inline CSS. Both targets
respect Git ignores and run under the corresponding scripts targets. They skip
`cmd/gauntlet/webassets/win2kcss`, unchanged files of a win2kcss release.
Warnings fail the web check.
`make check-scripts` runs the same steps at the versions CI pins. shellcheck
and node come from the runner image rather than `uvx`, so a local version
that differs from `SHELLCHECK_VERSION` or `NODE_VERSION` gets a note, not a
failure. CI gates on the node pin (a mismatch fails the job) and only
records the shellcheck pin. `make fmt-scripts` rewrites scripts with ruff format.

CI also runs, and `make verify` leaves out:

- `make cover`, gated by `COVER_MIN` in the Makefile. Run it before pushing a
  change that removes tested code.
- `make artifacts` (which builds `make dist`), `make smoke`, and `make repro`.
  Run them when the change touches the release path.
- govulncheck ([vulnscan.yml](.github/workflows/vulnscan.yml), whose `paths`
  list what triggers it) on a change to a module file, Go or assembly source,
  an embedded prompt, rule, or web asset, the Makefile, `.go-version`, or a
  workflow: the scan reports vulnerabilities reachable from this code, so a
  call that reaches one is as much an input as a manifest. Run `make vuln`
  before pushing one.

The [pull request template](.github/pull_request_template.md) restates this as
a checklist. `ci` and `vulnscan` also take `workflow_dispatch`, so a
runner-image or package-index incident is answered by re-running from the
Actions tab, not by an empty commit; the event is in each concurrency group,
so a manual run never cancels the push it repeats.

## Maintainer scripts

`scripts/` is not part of the build; only its lint runs on a pull request.
The screenshot entry point has the `make shots` target below; the suggester
calibrator and the benchmark scripts are run by hand.

The README screenshots (`assets/dashboard.png`, `assets/launcher.png`) are
regenerated with:

```sh
make shots
```

It needs bash, uv, a Chromium-based browser, ImageMagick, ffmpeg, and
fontconfig (`fc-match`), which CI does not install, so the checked-in PNGs
are what a clone gets. ffmpeg writes the WebP twins beside every PNG.
`internal/ui/shots_test.go` writes the renderer's ANSI frames into
`.scratch/shots`, `scripts/shots/render.py` exports SVG from them, and the
browser rasterizes that. It also needs the two faces `render.py` names,
DejaVu Sans Mono and MesloLGS Nerd Font Mono. macOS ships neither, and the
fallback `monospace` has no braille or block elements, so Chromium substitutes
glyphs at other advance widths and writes a valid picture that is not the
checked-in one. The script preflights both families with `fc-match` and
refuses when either resolves to a substitute. Regenerate the screenshots in
the same change whenever the dashboard or launcher changes shape.

The file-signal suggester is scored against what agents picked in past runs
that named one with `--suggest-agent`, read from the journal:

```sh
uv run --isolated scripts/suggest-calibrate.py --detail
```

Run it before and after touching `internal/evidence/suggest.go`, and read the
numbers as movement between runs, not as a grade: the agent's pick is a
reference, not ground truth.

### Measuring

Two revisions are measured against each other, alternating every sample, on
Linux with GNU time installed. Use an idle machine. The last full measurement is
[docs/PERFORMANCE.md](docs/PERFORMANCE.md):

```sh
uv run --isolated scripts/bench.py micro v1.69.0 HEAD --out .scratch/bench
uv run --isolated scripts/bench.py sweep v1.69.0 HEAD --out .scratch/bench
uv run --isolated scripts/bench.py idle v1.69.0 HEAD --out .scratch/bench
uv run --isolated scripts/bench.py profile v1.69.0 HEAD --out .scratch/bench
uv run --isolated scripts/bench-charts.py .scratch/bench --out .scratch/bench/index.html
```

`micro` runs every Go benchmark both revisions have. `sweep` times the built
binary on inputs of 1, 10, 100 items and up. `idle` leaves each screen alone
and counts wakeups and CPU time. `profile` samples the stacks of the largest
inputs for the flame graphs. The other result files are Go benchmark text, so
`benchstat -ignore commit` compares them too.

## Changelog

User-visible changes land in [CHANGELOG.md](CHANGELOG.md) under
`## Unreleased` in the same change. Each impact heading (`Added`, `Changed`,
`Deprecated`, `Removed`, `Fixed`, `Security`) appears at most once per
version: add a bullet, not a heading. The release workflow turns the section
into the release notes. Internal refactors with no visible behavior need
nothing.

## Releasing

A release is a tag push. Move the `## Unreleased` heading down to
`## <version>` and put an empty `## Unreleased` back above it; do not rename
it in place, because `TestChangelogSectionsAreWellFormed` requires the first
version heading to be `Unreleased`. The version follows from the section:
`TestChangelogSemVerBumps` rejects an `### Added` in a patch, a `### Removed`
anywhere but a major release (`## Unreleased` included), and a patch
`### Changed` entry that raises the minimum Go version, which breaks source
builds and so wants a minor. 1.0.1 and 1.0.2 are exempt by name as
historical exceptions. Version 1.12.2 is exempt from the Go rule, and 1.52.1
is exempt from the Added rule for the `upgrade` alias. Commit that on
`main`, then:

```sh
ver=X.Y.Z                            # the version that heading now names
git tag -s "v$ver" -m "v$ver"   # -s signs; drop it if you have no GPG key
git push origin "v$ver"
```

[release.yml](.github/workflows/release.yml) refuses, before building, a tag
with no matching CHANGELOG section, a tag older than the newest published
release, and a tag on a commit `origin/main` does not carry: `releases/latest`
is what every consumer resolves, and a published release cannot be replaced.
It does not re-run the pull-request checks, so land the branch first and tag
`main`. It then runs `make release` (the race suite and every platform),
smoke-tests the host binary and verifies every line of `checksums.txt`, signs
a build-provenance attestation for each file it lists, and publishes the binaries,
the checksum list, the SBOM, and the license text through a draft, so a failed
upload is never visible.

To check the release path by hand before tagging:

- `make artifacts VERSION=<version>` builds every platform, writes
  `dist/checksums.txt` and `dist/sbom.json`, and verifies the checksums. Then
  `make smoke VERSION=<version>` runs the host binary and checks its version.
  The pull-request `dist` job runs both.
- `make dist VERSION=<version>` checks cross-compilation alone; `artifacts`
  already includes it.
- `make release VERSION=<version>` is
  `clean-tree release-version check test dist artifacts`.

`VERSION` is required: the local targets default it to `dev`, and a release
built on that default is self-consistent at the wrong version (assets named
`gauntlet_dev_*`, a `make smoke` that passes), so `make release` refuses it
before the suite runs.

## Rolling back a bad release

A published release is immutable: the workflow refuses to replace its assets
or notes. A self-updating client compares versions exactly, not by semver, so
it would apply a deliberately published older version. Two moves, in order:

1. Delete the release on GitHub (Edit release, then Delete). `gauntlet update`
   and the README install stop resolving to it; users who installed it keep
   it until they update.
2. Ship the fix forward as a new patch tag. Deleting a release does not
   un-send a binary.

`gauntlet update --check` resolves the same `releases/latest` endpoint the
install snippet uses, so it shows what users would get.

## Supported versions

Only the latest release. `gauntlet update` and the README install both
resolve `releases/latest`, there is no backport branch, and a security fix
ships as a new patch tag, so a consumer must be on the latest to receive it.
Older tags stay downloadable and immutable: a reported issue is reproduced
against them, and a run's journal is read with the version that wrote it.

## Layout

`cmd/gauntlet` is flags and dispatch; everything real lives in `internal/`.
Dependencies point one way, no package inside `internal/` imports `ui`, and
`cmd/gauntlet/layout_test.go` pins the graph. [docs/DESIGN.md](docs/DESIGN.md)
is the map and records what each decision costs;
[AGENTS.md](AGENTS.md) holds the tree's rules.

A review prompt is `internal/prompt/prompts/NAME-review.md`, embedded by glob
and discovered by filename. Review names are API (see the consumer contract at
the top of [CHANGELOG.md](CHANGELOG.md)), so the same change adds the stem to
`goldenReviewNames` in
[internal/prompt/contract_test.go](internal/prompt/contract_test.go); the test
fails until you do and says so. Named sets such as `quick` live in
`internal/prompt/sets.go`. Files under `internal/prompt/rules/` are the
containment text every agent runs under: treat changes there as
security-relevant.

`site/public/` is the one-page project site, a condensed README: static HTML
with no build step, published with `make site-deploy`, which runs the
pinned wrangler (`WRANGLER_VERSION` in the Makefile) against
`site/wrangler.jsonc` by absolute path; `make site-check` dry-runs the
same deploy without uploading, so a config the pinned wrangler rejects
fails before a publish rather than during one; `site-deploy` depends on it.
Publishing needs an authenticated wrangler session (`npx --ignore-scripts wrangler@4.156.0 login`, the
`WRANGLER_VERSION` pin in the Makefile, or `CLOUDFLARE_API_TOKEN` scoped to
this site): no credential lives in this tree. `make site-deploy` reads that
session from `~/.config` (`WRANGLER_CONFIG_HOME` overrides it), the same place
the login writes it.
There is no rollback target: each deploy replaces the served assets in place,
so a bad publish is undone by fixing `site/public/` and running
`make site-deploy` again, not by redeploying a prior version.
Nothing in the Go tree reads it, so only the tests in
[cmd/gauntlet](cmd/gauntlet) check it: `site_test.go` pins the color tokens and
markup invariants WCAG 2.2 AA needs, and `siteassets_test.go` the assets the
deploy publishes. Its logos and dashboard
screenshot are copies of the ones in `assets/`, because the site deploys
`site/public` alone. `make shots` (via `./scripts/shots.sh`) rewrites the
deployed copy of the dashboard beside the asset it renders, and
`siteassets_test.go` holds the deploy to that: a deployed copy that differs from the
asset it comes from fails, as does a page whose reserved screenshot size
disagrees with the PNG and an asset with no cache block in `_headers`.
