# gauntlet threat model

What can be attacked, what it costs, and what stands in the way, for one
thing: a local CLI that dispatches review prompts to installed AI coding
agents which edit the working tree, typically with their permission systems
bypassed or auto-approved. This document is the systemic view; individual
vulnerability findings belong to sec-review and are recorded here only as
threats.

Last reviewed: 2026-12-23 against commit 269449be

## Risk-ranked summary

| # | Risk | Boundary | Status |
|---|---|---|---|
| R1 | A prompt from the reviewed tree drives an agent whose permissions are bypassed or auto-approved | B1 -> B2 | Open for reads, network, writable grants, and `--no-sandbox`. Writes are confined by default (Landlock, Seatbelt). See B2 |
| R2 | Update and rollback install bytes the publisher, or a writer of the install directory, supplied. `checksums.txt` does not authenticate the automatic path; `sbom.json` is bound by its hash line in `checksums.txt` and the provenance attestation, and `update` verifies neither | B4 | Open. See B4 and gap 1 |
| R3 | That agent can read every secret its user can | B2/B5 | Open. Write confinement does not restrict reads. See gap 5 |
| R4 | Reviewed source leaves the machine through each agent's model API | B2 | Accepted. Inherent to the tool |
| R5 | Naming `dsh` with no launcher fetches and runs one pinned npm package, and a `dsh:<model>` pin probes it with `--dump-config` | B4 | Open for the publisher. The version is pinned (`DshNpmPackage`, `internal/agent/dsh.go:26-32`), fetched with `--ignore-scripts`, a one-day minimum release age, and the registry pinned to `https://registry.npmjs.org/` (`DshNpmRegistry`, `DshFetchEnv`, applied only to the fallback fetch in `runProcOnce`, the `--dump-config` probe, and the ACP `--help` probe (`probeHelp`, `internal/runner/acp.go:318-340`)). See gap 2 |
| R6 | A hostile review, or a usage probe that fails open, spends host capacity or provider budget | B2 | Open. Scheduling limits depend on reported usage and do not reserve spend across workers. See B2 and gap 4 |
| R7 | `--log` keeps source and any secret the redactor does not recognize, at an operator-chosen path | B3/B6 | Open when logging is on. The destination refuses a symlink, and known secret shapes are rewritten. See B5 and B6 |
| R8 | `--semcode` output from a hostile tree reaches the terminal | B1 -> B3 | Closed. Both indexer streams pass through `normalize.DisplayWriter` (`runIndexer`, `cmd/gauntlet/semcode.go:131-155`) |
| R9 | `--keep-runs` (default 200) drops journals by the run id's start instant, not by a protected property of the journal | B6 | Open. A journal still open is kept. A closed run is kept only when its start instant is inside the window. See B6, destruction |
| R10 | Another local process, or a DNS-rebinding page, reaches the `gauntlet web` listener and uses it to launch or steer a run, read a tree through its preview endpoints, or watch the run's event stream | local listener | Open for any process holding the token, which is operator equivalence for the process lifetime: it can launch with `--yolo`, `--no-sandbox`, a whole-subtree `--sandbox-write`, or `--push`, run any program as an agent (`--agent-cmd`, `--bin`) or usage probe (`--usage-cmd`), write a `--log` at any path the user can, and can pause, resume, finish, or stop the run it launched. Controls: one concrete loopback IP bind (wildcards, names, and LAN addresses refused at parse), a per-process random token accepted as an HttpOnly `SameSite=Strict` cookie, named for the port, or a bearer header compared in constant time, no token on a command line (the browser opener gets an address that works once, `spendOpenNonce`), a Host-header fence before auth on every route, shell assets and unknown `/api/` paths fenced behind the token, JSON content type (a declared non-UTF-8 charset refused 415) plus, when an Origin is sent, a same-authority one on state-changing methods, an empty token that refuses every request except the shell (fail closed, `authorized`, `cmd/gauntlet/web.go:600-608`), a labelled cross-site fetch refused including on the token-exchange document route, argv validated by the flag parser and, before Launch is offered, by `webComboBlocked` (`cmd/gauntlet/web_argv.go:362-480`: negative counts, out-of-range or non-finite usage limit, unresolvable `--usage-cmd`, unparseable `--bin`/`--agent-cmd`, missing/non-directory absolute `--sandbox-write`, symlinked/non-regular `--log`, empty `--exclude`, unsafe `--paths`, over-cap `--append`), single-flight launch with `Idempotency-Key` replay of a retried launch or live-control POST. A launch shares this process with the server and is forced to `--hot-reload=false`, so a binary change cannot re-exec the server mid-run. See `cmd/gauntlet/web.go`, `web_api.go`, `web_run.go`, `web_config.go` |

The order reflects reachability and blast radius, not measured likelihood.
R1/R3/R4 require only content reaching a launched agent; R2 requires control
of the update publisher or executable path; R5 requires selecting the fallback.
No server authentication boundary is claimed for an agent launch: the operator's OS account
supplies child-process authority (`runProcOnce`, `internal/runner/exec.go:311-748`), and
publication uses that account's Git credentials (`pushAfterCommit`, `internal/runner/commit.go:145-171`).
The `gauntlet web` listener is the one added boundary, ranked R10.

The network-facing surfaces are the published site and the `gauntlet web`
loopback listener (the metrics endpoint is loopback only; see Entry points).
The site carries no risk row because it has no application logic to attack
(B7); what sits behind it is a hosting account outside this repository, a
fact about the deploy rather than the code, recorded at that boundary and
deliberately not ranked. The web listener is ranked (R10): it launches and
steers runs, so reaching it is reaching the tree, and its controls are the
bind, token, and host fence rather than the operator's OS account alone.

## Assets

- **Working-tree integrity** of the reviewed repository. Agents edit it in
  place; who commits depends on the mode (see B2). Corruption here destroys
  uncommitted user work, which is why `--jobs N>1` demands a clean tree
  ([DESIGN.md](DESIGN.md#isolated-parallel-reviews---jobs-n), rule 1), and why the runner rewinds
  only its own worktrees to a base commit between retry attempts
  (`git checkout --force -B` and `git clean -fd`, `ResetToBase`,
  `internal/gitx/worktree.go:1202-1222`; `cleanAt`, `worktree.go:1215-1231`). In-place retries
  restore a snapshot of the user's checkout taken before the attempt (`Snapshot`
  and `Restore`, `internal/gitx/snapshot.go`): the user's own uncommitted files
  come back, the failed attempt's edits do not, and HEAD is never moved past
  that snapshot.
- **Credentials reachable by the user account**: cloud keys, SSH keys,
  `GH_TOKEN`/`GITHUB_TOKEN`, every agent's own API-key store (`~/.claude`,
  `~/.gemini`, and peers). Agents run with full user privileges.
- **Reviewed source confidentiality**: leaves the machine through each agent's
  model API calls.
- **The gauntlet binary itself**: self-update replaces it on disk and hot
  reload re-executes it mid-run (`internal/selfupdate`). Its predecessor is an
  asset too, not just a spare: an update leaves it beside the installed binary
  as `<binary>.previous` and the documented rollback renames it back into
  execution, so whoever can write that name and its `.previous.sha256` sidecar
  controls the next install after a rollback (`keepPrevious`,
  `internal/selfupdate/selfupdate.go:384-416`, [docs/CLI.md](CLI.md#updating)).
- **Host availability**: reviews and helper launches run CPU/network work
  inside their timeout windows, with token caps where a budget is set and no
  OS CPU or network ceiling (`internal/runner/exec.go`).
- **Audit trail**: the journal under `~/.local/state/gauntlet`
  (`internal/journal/journal.go`) and the commits each run leaves behind.
  Optional `--log` files also retain displayed output, potentially including
  source and credentials quoted by an agent (`openLogFile`, `cmd/gauntlet/main.go:1258-1297`).

## Trust boundaries

- **B1, reviewed repo <-> gauntlet process.** Everything read from the target
  tree is hostile: prompt files, file names, `.git/config`, `.gitattributes`.
  Mitigations are listed per entry point below.
- **B2, gauntlet <-> spawned agents.** The privilege transition of the whole
  system: gauntlet execs agents so they can edit the tree without stopping
  for approval. How that is spelled depends on the CLI
  (`internal/agent/agent.go` `buildBuiltin`): `claude
  --dangerously-skip-permissions`, `codex exec
  --dangerously-bypass-approvals-and-sandbox`, `grok --permission-mode
  bypassPermissions`, `agy --dangerously-skip-permissions`, `gemini`/`qwen
  -y`, `opencode run --auto`, `crush run` (the CLI auto-approves that
  session), `kimi -p` (prompt mode auto-approves). `dsh` and `clanker` take
  permissions from their own config; `cursor-agent` is invoked `--print -f`
  with no extra bypass flag in argv. `microagent` has no approval system at
  all: it runs its six tools directly, so there is no flag to add and nothing
  to bypass. `zcode` is invoked `--mode yolo -p`: prompt mode never opens
  its interactive UI, and `yolo` is its documented default for that mode,
  which the argv pins so a changed default cannot park a review on an
  approval that closed stdin cannot answer. Custom agents (`--agent-cmd`,
  `~/.local/state/gauntlet/agents.json`, the pi family in `custom.go`) use operator-defined
  argv: gauntlet does not add a bypass flag. `prime-agent`
  (`internal/agent/custom.go:344`) can delegate execution to a
  previously running daemon: that daemon is not a child of gauntlet's
  sandboxed launcher, so its work and lifetime sit outside the write
  confinement and process-group controls below (see
  [docs/CLI.md](CLI.md#filesystem-write-sandbox)). With `--commit` (also implied by
  `--push`), a commit-agent launch follows each sequential review or runs
  after parallel lanes drain. The runner verifies tracked-file cleanliness,
  strips attribution trailers, and performs
  the requested push (`runCommitStep`, `internal/runner/commit.go:277-389`). This divides
  workflow responsibility, not OS authority: the agent still inherits the
  user's credentials and can disobey the prompt's no-push instruction. The same
  hand-off exists outside a loop: when `--jobs` refuses a dirty tree,
  `commitFirst` offers to give the uncommitted work to one agent, consented
  by `--yes`/`--yolo` or an interactive confirmation, never on an unattended
  guess (`cmd/gauntlet/main.go:1610-1638`, executed by `runner.CommitNow`,
  `internal/runner/commit.go:66-143`). A third launch, `resolveConflict`
  (`internal/runner/conflict.go:31-108`), hands a permission-bypassed agent a
  scratch checkout of a conflicted merge; the runner commits and merges only
  if conflict markers are gone. The agent then acts with the user's
  authority inside the reviewed tree, with network access. Containment is
  prompt-level (embedded rules in `internal/prompt/rules/`, composed in
  `internal/prompt/compose.go`) plus process discipline
  (`runProcOnce`, `internal/runner/exec.go:311-748`): an own session, which
  detaches the controlling terminal, so an agent cannot open /dev/tty and put
  the operator's terminal into a raw mode where Ctrl-C stops generating
  SIGINT (the kernel's SIGTTOU guard does not cover a runtime that ignores
  SIGTTOU, as Node-style CLIs routinely do); stdin as the null device
  except for ACP, where it is a pipe carrying only the runner's protocol
  messages; an absolute-only PATH (`runx.EnvIn`);
  a hard timeout with SIGKILL escalation (`terminate`, `internal/runner/exec.go:1077-1095`);
  a process-group SIGKILL on
  normal exit to reap orphaned grandchildren; and closed pipes after a drain
  timeout, so an orphan holding stdout or stderr open cannot park the readers. There is
  default kernel filesystem write confinement in the shared launcher
  (`internal/runner/sandbox.go`): Landlock on Linux, Seatbelt on macOS.
  Setup errors stop the launch, and `--no-sandbox` explicitly opts out.
  `doctor` reports before a run whether this host has either mechanism:
  `SandboxSupport` asks the kernel for its Landlock ABI, or stats the Seatbelt
  launcher for presence and an execute bit (`SandboxSupport`, `internal/runner/sandbox.go:144-155`;
  `sandboxSupport` in `internal/runner/sandbox_linux.go:134-145` and
  `internal/runner/sandbox_darwin.go:38-48`; printed at `cmd/gauntlet/doctor.go:173`).
  A `--sandbox-write` grant widens the writable set by a
  whole subtree and is checked only for existing at parse time
  (`resolveSandboxWrites`, `cmd/gauntlet/flags.go:1436-1445`): a usage check, not a
  least-privilege one. Two things bound it at launch. A
  relative grant is resolved against each worktree, so it cannot name one
  fixed tree for a run that cuts several, and
  every grant is `EvalSymlinks`-resolved and refused unless the result is a
  directory, so a symlink planted at the grant path after the parse-time check
  cannot widen the policy (`sandboxRoots`,
  `internal/runner/sandbox.go:178-261`; `resolveWritableDir`, `internal/runner/sandbox.go:274-287`). The re-exec that applies
  the policy accepts only a child whose kernel-reported parent is this binary
  (`sandboxLaunchExpected`, `internal/runner/sandbox.go:40-47`; `runSandboxExec`, `internal/runner/sandbox.go:123-142`;
  `sandboxParentIsSelf`, `internal/runner/sandbox_parent_linux.go:12-28`), so a direct
  invocation with the public argv marker exits 125 instead of
  granting attacker-chosen roots.
  The launcher itself adds the reviewed
  directory, a linked checkout's git directory when it is named `.git`, the
  temporary directory (`os.TempDir`), and the agent's own
  state directories under `$HOME`, which it creates 0700 when they are
  missing, so what the sandbox protects is the rest of `$HOME` and not the
  tree the agent is already meant to edit (`sandboxRoots`).
  For `opencode` it also adds the `opencode` subtree of each absolute
  `XDG_DATA_HOME`/`XDG_STATE_HOME`/`XDG_CACHE_HOME`, and creates, without
  granting it, the config directory:
  `OPENCODE_CONFIG_DIR`, else `<XDG_CONFIG_HOME>/opencode`, else
  `~/.config/opencode`. A relative value of any of these variables is ignored,
  so it cannot place a directory inside the reviewed tree. Only the temporary
  directory is optional: it is dropped when it does not resolve, and any other
  root that is missing or cannot be created refuses the launch. Reads and
  network remain allowed; the advisory fence still
  governs actions inside writable roots and operations outside filesystem
  write control. Prime Agent is the exception to the confinement
  claim: it can delegate execution to a previously running daemon that is
  not a child of the sandboxed launcher, and its ACP mode also uses a daemon
  gauntlet does not select automatically. The built-in definition is an
  ordinary argv launch (`internal/agent/custom.go:344`);
  nothing detects or refuses the daemon path, an open gap for that one agent.
- **B3, agents <-> user terminal, dashboard, journal.** Agent output is
  untrusted display input; sanitization before any terminal write, including
  the two inspection paths (`--show-prompt`: `cmdShowPrompt`, `cmd/gauntlet/modes.go:52-76`;
  `show`'s journal replay, `cmd/gauntlet/runs.go:601-682`, which spawns no pager)
  and the dashboard feed (`pushFeed`, `internal/ui/ui.go:1467-1531`).
- **B4, internet <-> binary.** GitHub releases API and release assets reach
  the self-update path; what lands on disk is executed by hot reload. The
  publishing side of the same channel is GitHub Actions: `release.yml` builds
  and uploads the assets `update` verifies (the write token is in the
  environment only for that upload), and `vulnscan.yml` runs
  govulncheck weekly and on every pull-request change and main push that
  touches `go.mod`, `go.sum`, a Go or assembly source file, an embedded
  prompt or rule text, the Makefile, this workflow, `ci.yml`, or
  `release.yml` on pull requests:
  reachability is a property of the code, so the source is an input the
  manifests do not cover, the embedded texts are compiled in by
  `go:embed`, and `ci.yml` and `release.yml` both carry the toolchain
  pin the scan runs under (a bump in either is a toolchain change the
  scan models),
  and `make vuln` resolves the scanner version and build tags from the
  Makefile (`.github/workflows/vulnscan.yml:14-33`). Actions are commit-pinned,
  every runner image is named rather than `-latest` (`ubuntu-24.04` and
  `macos-15`, the release job on the former alone), and checkout disables
  persisted credentials.
  The scanner is version-pinned through `GOVULNCHECK_VERSION` in `Makefile:258`,
  invoked by `make vuln` (`.github/workflows/vulnscan.yml:85`).
  The module cache those jobs restore is keyed on `go.sum`
  (`cache-dependency-path`, `.github/workflows/ci.yml:72-75`, the same pin in
  `.github/workflows/release.yml:64-66` and
  `.github/workflows/vulnscan.yml:80`). The cache still carries only
  downloads a previous run verified against `go.sum`, and `-mod=readonly`
  still refuses a graph the manifests do not describe.
  Every job in every workflow clears `GITHUB_TOKEN` and `GH_TOKEN`
  (`.github/workflows/ci.yml:49-51` for the pull-request `test` job, and
  `.github/workflows/vulnscan.yml:64` for the scanner). The release job
  uses the same pattern and puts the write token back only in Publish.
  The CHANGELOG extraction keeps an explicit `rc` under `set +e`
  (`.github/workflows/release.yml:82-84`), so its elapsed line prints on
  failure too, and a failed extraction still fails the release at the
  step exit. The tag guard refuses a tag `origin/main` does not carry
  (`.github/workflows/release.yml:193-201`) before anything is built. The image-tool installs that follow do not widen that supply chain: Linux pins `DEBIAN_FRONTEND=noninteractive` through `sudo env` (`ci.yml:88-91`; release `release.yml:218-221`), and macOS sets `HOMEBREW_NO_AUTO_UPDATE=1` so `brew install` cannot re-resolve the tap mid-job (`ci.yml:118`). Publish
  folds every `gh` call into `rc` under `set +e` (`.github/workflows/release.yml:307-362`), so the elapsed line still prints and a failed upload cannot fall through to the publish edit over assets that never landed. The draft-first
  order is load-bearing, not incidental: Publish creates the release as a
  draft, uploads every asset to it, and only then clears the draft, so a
  failure mid-upload leaves an invisible draft instead of a public
  `releases/latest` missing the files the updater verifies against
  (`.github/workflows/release.yml:341-358`; on a retry the draft-repair
  branch re-uploads with `--clobber`, and refuses an already-published
  release or a listing that fails, `.github/workflows/release.yml:329-339`;
  `TestReleasePublicationClassification`, `cmd/gauntlet/ci_test.go:766-795`,
  runs the Publish body against a stub `gh` and requires the published
  edit last).
  Release and
  checksum downloads enforce `validateAssetURL` across HTTP redirects and cap
  redirects at 10 (`CheckRedirect`, `internal/selfupdate/selfupdate.go:162`).
  Release checksum verification uses constant-time comparison
  (`subtle.ConstantTimeCompare`, `internal/selfupdate/selfupdate.go:341`), and the
  downloaded binary is flushed with `Sync()` before atomic replacement
  (`internal/selfupdate/selfupdate.go:344`).
  Every release now also ships `dist/sbom.json`, the CycloneDX inventory of the
  modules the built binaries link (`internal/sbom/sbom.go`, written by the
  `artifacts` target, `Makefile:1724`). `make release` refuses the `dev` default
  `VERSION` carries (`release-version`, `Makefile:1882`), so a rehearsal
  cannot publish assets at a version no tag names. The inventory is uploaded
  beside the binaries (`.github/workflows/release.yml:353`). It travels this boundary and
  `update` does not read it: the artifact is for a scanner and for whoever
  reads a release page. `make artifacts` appends the inventory's hash to
  `dist/checksums.txt` after generating it (`Makefile:1734`), so the
  provenance attestation, which signs one statement per `checksums.txt`
  entry (`.github/workflows/release.yml:279-290`), binds the inventory to
  the binaries it describes, and a reader who verifies the attestation with
  `gh attestation verify` checks both together. `update` verifies neither,
  and the inventory is generated from those binaries' own build info, so
  whoever can replace a binary can replace the inventory that describes
  it. It narrows what a reader has to guess about a release's dependency
  surface; bound as it is, it is not a second integrity control for the
  automatic path.
  The release ships the license text beside them as `dist/LICENSE`
  (`Makefile:1726`, uploaded at `.github/workflows/release.yml:353`),
  because a binary offered under the AGPL carries the terms with it and a
  consumer who installs the binary alone has nowhere else to read them. It is
  a copy of the repository's own `LICENSE` and carries no claim of its own: it
  is outside `dist/checksums.txt` and outside the attestations, which cover
  the binaries and `sbom.json`, so replacing it changes no claim anything
  verifies.
  The binaries and the inventory themselves carry one more record: the
  release workflow signs a build-provenance attestation per entry in
  `dist/checksums.txt` (`.github/workflows/release.yml:288-290`), so the
  binaries and `sbom.json`, whose hash line the `artifacts` target appends
  after generating it, stating the workflow, the tag, and the commit that
  produced the bytes, verifiable with `gh attestation verify`. The claim it
  makes is about provenance, not integrity of transport, and `update` does
  not check it, so the gap recorded as R2 stands for the automatic path.
  The install side of this boundary writes one more file. Before the rename
  that installs a release, the binary being replaced is copied to
  `<binary>.previous` in the same directory, at its own mode, through a
  temp file and a directory sync, and an update that cannot write that copy is
  refused rather than performed without a way back
  (`keepPrevious`, `internal/selfupdate/selfupdate.go:384-416`, called from `applyTo`,
  `internal/selfupdate/selfupdate.go:295-378`; `make install` keeps the same copy, `Makefile:1466`).
  A release whose bytes already match the installed binary installs nothing
  (`fileSum` against the verified download, `applyTo`): a repeat of an update
  would otherwise put the release it just installed in the copy and leave the
  rollback naming the same version the rollback replaces. `make install` skips
  the copy the same way, with `cmp` on the built binary.
  The copy inherits the trust of the binary it replaced; a locally installed
  build need not have come through the download verifier. The
  [rollback recipe](CLI.md#updating) copies the current binary aside before
  moving the previous copy into place, after verifying it and its digest
  sidecar (`<binary>.previous.sha256`): a missing or mismatched
  digest stops the rollback, but the digest lives beside the copy in the
  same directory, so a writer of that directory can replace both together.
  It also restores
  the version before the last update, undoing any fixes introduced since then.
  Stacked publication is a second internet path: the `gh` CLI, resolved from an
  absolute-only PATH (`ghBin`, `internal/ghx/ghx.go:123`), using the operator's own
  `gh` credentials, not the `GH_TOKEN` gauntlet reads for self-update.
- **B5, secrets <-> processes.** Secrets enter from the operator environment
  and agent config stores; they leave toward GitHub (only when `GH_TOKEN` or
  `GITHUB_TOKEN` is set, and only on gauntlet's own HTTPS client) and toward
  each agent's model provider. Git stderr is redacted for embedded userinfo
  credentials and for a credential-shaped value before errors are printed or
  journaled (`execGitEnv`, `internal/gitx/exec.go:122-190`; `RedactUserinfo`,
  `internal/runx/runx.go:132-140`; `RedactSecrets`, `internal/runx/runx.go:324-351`), and
  every launch's, git's, `gh`'s, and probe's error text passes through
  `FirstLine`, which redacts too. `RedactSecrets` recognizes URL userinfo, a
  value after a credential flag or a credential name, an Authorization header,
  and the fixed prefixes token issuers use (`secretPasses`,
  `internal/runx/runx.go:311-316`). One scan of the line (`secretScan`,
  `internal/runx/runx.go:213-250`) decides which of the five can match, and only
  those run: an optimization, not a recognition rule. Agent output
  passes through the same redactor before publication (`outputSink`,
  `internal/runner/attempt.go:913-937`), protecting the terminal, dashboard
  scrollback, and `--log`. The journal excludes output and usage events
  (`recordEvents`, `cmd/gauntlet/main.go:1183-1213`). Unlabelled secrets, unknown token shapes,
  and quoted source remain exposed; redaction is not a confidentiality boundary.
  `gh` and `git push` use whatever credentials those tools already have.
- **B6, gauntlet <-> local state.** `~/.local/state/gauntlet` (or an absolute
  `XDG_STATE_HOME`, or `GAUNTLET_HOME`; `xdgRoot`,
  `internal/gauntlethome/gauntlethome.go:410-416`). A tree an older release
  left at `~/.gauntlet` is moved there at startup in one rename that replaces
  nothing but an empty directory, and is neither merged, copied, nor deleted
  (`Migrate`, `internal/gauntlethome/gauntlethome.go:440-488`). The tree holds the
  JSONL journal, hot-reload handoff files, crash checkpoints, `agents.json`. This is also the one
  boundary where the run deletes: `--keep-runs` prunes the history at the end
  of every run (`Prune`, `internal/journal/retain.go:32-67`; `pruneLocked`,
  `internal/journal/retain.go:98-177`). Journal paths are
  guarded by run ID validation (`ValidRunID`, `internal/journal/history.go:106-115`)
  and date-sharded from run ID timestamps (`shardFromRunID`, `internal/journal/history.go:197-208`).
  The journal shortens the home directory to `~` in event text and index argv
  before backup, sync, or `runs --json` can expose it (`journaledEvent`,
  `cmd/gauntlet/main.go:1461-1485`, `journaledArgs`, `cmd/gauntlet/main.go:1494-1503`,
  `RedactHome`, `internal/normalize/display.go:400-438`).
  `--preset` reads at most 256 KiB of JSON from a private, user-owned
  directory and regular file, rejecting symlinks and flags outside its
  allowlist (`loadDashboardPreset`, `cmd/gauntlet/dashboard_preset.go:99-135`,
  `validate`, `cmd/gauntlet/dashboard_preset.go:137-187`).
  Presets cannot supply commands, executable overrides, sandbox grants,
  publishing flags, or startup consent. They store absolute paths to run
  again in the same checkout. After a dry-run preview path exits, a real
  launch prompts or requires explicit `--yes` without a terminal
  (`cmd/gauntlet/main.go:747`).
  The dashboard's `copy command` uses OSC 52 to send shell-quoted arguments
  and the working directory to the terminal clipboard. It runs no shell.
  The browser returns the same quoted command as JSON and copies it
  locally. A token holder can also change scheduling, add installed agents
  and save presets. Live edits must match the current run ID and directory
  and pass the dashboard and runner checks (`handleWebControls`,
  `cmd/gauntlet/web_run.go:580-687`): a POST with a missing `runId`,
  `dir`, or `command.action`, and a GET with a missing or unknown
  `section` (not one of `webControlSections`, `cmd/gauntlet/web_run.go:23-26`), are
  refused 400 before the run-state check, so a malformed body is never
  masked by a 409. A well-formed command the finished or still-starting
  run refuses is 409 (`isWebControlConflict`, `cmd/gauntlet/web_run.go:735-744`):
  the bridge answers `errWebControlsFinished`/`errWebControlsStarting`
  (`dashboardControls.apply`, `cmd/gauntlet/dashboard_controls.go:53-102`)
  and the runner's finished refusal is recognized by
  `ErrControlsFinished` (`internal/runner/control.go:65-70`), while a
  command the run itself rejects (unknown action, bad value) stays 400.
  One editor lock serializes these with pause/resume/finish/stop
  (`handleWebRunControl`, `cmd/gauntlet/web_run.go:457-543`) and with the
  startup-pause transfer (`attach`, `cmd/gauntlet/web_run.go:585-611`), and a control
  aimed at a run that ended mid-request writes only if the gate is still the
  same launch's.
  The server prints an address that carries the token and gives the desktop's
  opener another, `/?open=`, that works once: an opener's argv is readable by
  every local user, so the token is never on it (`maybeOpenBrowser`,
  `cmd/gauntlet/web.go:301-311`; `spendOpenNonce`, `cmd/gauntlet/web.go:574-584`). The first
  GET that presents it retires it; a HEAD does not. Another local user who reads
  it and gets there first is signed in and the operator's browser is refused
  with a 403: the window is open only until the browser's first request.
  The opener (`openBrowser`, `cmd/gauntlet/web.go:313-351`) is resolved through
  `runx.LookPath` over absolute `PATH` entries only and exec'd by absolute path
  with `runx.AbsPATHEnv()`, no shell, `--` before the address, and a group kill
  after 5s; `--no-open` and machine-readable output suppress it.
  The operator cookie is named for the port (`cookieName`,
  `cmd/gauntlet/web.go:572`), so servers on one host do not overwrite each
  other's, and signing in drops all but the eight newest (`signIn`,
  `cmd/gauntlet/web.go:586-598`). Browsers ignore ports, so every loopback server
  the browser visits receives these cookies. The page keeps its theme in another,
  `gauntlet-theme`, which no handler reads. Over a reload of the page the tab
  keeps the launch form in its `sessionStorage`, with the directory, paths,
  appended text, and usage command typed there; the storage ends with the tab
  and belongs to the origin, port included.
  Every completed request is logged as method, matched route pattern (never the
  raw path or query, so neither `?token=` nor `?open=` reaches the log), status,
  and milliseconds (`logWebRequest`, `cmd/gauntlet/web.go:434-459`). Read routes serve
  GET and HEAD and answer other verbs 405 with `Allow` (`webGetOnly`,
  `cmd/gauntlet/web.go:864-875`); the event stream answers a HEAD with its headers and
  closes instead of holding a subscriber slot (`handleWebCurrentEvents`,
  `cmd/gauntlet/web_run.go:384-455`). The shell's assets are read, stripped of
  comments, hashed, and compressed once per process (`webFiles`,
  `cmd/gauntlet/web.go:95-98`).
  `handleWebRoot` (`cmd/gauntlet/web.go:628-679`) refuses an asset request without the
  token 401, and `handleWebNotFound` (`cmd/gauntlet/web.go:619-626`) answers an
  unregistered `/api/` path only inside `api` (`cmd/gauntlet/web.go:461-517`), so a
  caller without the token learns neither the shell nor which API paths exist.
  Both refuse a labelled cross-site fetch, `Sec-Fetch-Site` other than
  `same-origin`/`none`, 403 (`webCrossSiteRefused`, `cmd/gauntlet/web.go:885-891`), so
  another origin holding an address cannot turn it into the operator cookie. On
  a state-changing method `api` also requires a JSON content type, no `charset`
  but UTF-8 (415), and a same-authority `Origin` when one is sent. A POST
  repeated with the same `Idempotency-Key` and body (argv for a launch, action
  for the toolbar) replays the first answer instead of launching or applying a
  command twice (`replayLocked`, `cmd/gauntlet/web_api.go:578-590`; `answerOnce`,
  `cmd/gauntlet/web_api.go:572-584`).
  Export refuses known credential shapes and control characters.
  Both exports use the selected runner's configuration and a literal
  `--dir`. They reject live restrictions the CLI cannot reproduce, including
  route constraints, agent budgets, and paused workers
  (`copyTo`, `cmd/gauntlet/dashboard_controls.go:148-153`,
  `effectiveDashboardPreset`, `cmd/gauntlet/dashboard_controls.go:155-207`,
  `ExportControls`, `internal/runner/control_export.go:25-98`).
  `state/checkpoints/<run-id>.json` holds the run's raw argv and
  working directory, because `gauntlet resume` changes to that directory and
  execs that command line (`writeCheckpoints`, `cmd/gauntlet/main.go:1215-1256`;
  `cmdResumeAt`, `cmd/gauntlet/checkpoint.go:191-285`). It gets the handoff's
  controls: a run-id-validated name, the working-directory fallback refused
  (`checkpointDir`, `cmd/gauntlet/checkpoint.go:54-65`), a 0700 directory and an atomic,
  synced write (`saveCheckpoint`, `cmd/gauntlet/checkpoint.go:78-100`), and a read that
  opens through `safefile.OpenRead`, so `O_NOFOLLOW` is on the open itself
  and not on an `os.Lstat` a swapped name can race, refuses a non-regular
  descriptor, and requires a record under 16 MiB whose recorded run id matches
  its name (`readCheckpoint`, `cmd/gauntlet/checkpoint.go:113-142`). Anyone who can write the state
  root can already plant a handoff or `agents.json`, so it adds no new writer;
  it does make the planted argv run on an explicit `resume` rather than only
  inside a reload. A resume refuses a directory whose lock is held
  (`probeBusy`, `cmd/gauntlet/checkpoint.go:152-185`), so it cannot put a second set of agents
  in a tree a live run owns. The file lives until the run ends on its own.
  The handoff also stores live controls. Restore validates review names,
  paths and splits, looks up added agents again, and preserves restrictions
  such as route pins when a saved agent is unavailable
  (`restoreControls`, `internal/runner/control_persist.go:297-376`,
  `restorePool`, `internal/runner/control_persist_pool.go:71-135`).
  Journaled control targets and values pass through display sanitization and
  credential and identity redaction (`journaledEvent`,
  `cmd/gauntlet/main.go:1461-1485`, `redactControlText`, `cmd/gauntlet/main.go:1487-1492`).
  Optional `--log` crosses into a separate operator-selected output path, not
  necessarily that state directory (`openLogFile`, `cmd/gauntlet/main.go:1258-1297`), validated to
  not name an existing directory (`validateLog`, `cmd/gauntlet/flags.go:1291-1301`).

- **B7, the internet <-> the published site.** The one boundary in this
  document whose far side is not the operator. `gauntlet.rocks` serves
  `site/public` through Cloudflare Workers Static Assets, bound by
  `site/wrangler.jsonc:1-13`, with `workers_dev` false so the deploy owns
  only the custom domain and publishes no second
  `gauntlet-site.<account>.workers.dev` origin for the same assets
  (`site/wrangler.jsonc:7`). Nothing in this repository handles a request:
  the assets are static files with no query parameter, no form, and no
  script, so the classes that dominate everywhere else in this document
  (injection, path traversal, deserialization, resource exhaustion against a
  parser) do not arise here. What crosses the boundary is a request and an
  asset, and what stands between them is the header block
  (`site/public/_headers:6-11`) plus an explicit cache policy per path
  (`site/public/_headers:13-63`) plus the hosting account, which is outside
  this tree. The credential able to publish over the name lives in a
  Cloudflare account this repository does not hold. Compromise of that
  account, or of a maintainer's session into it, stands outside the tree the
  same way B4's release publisher does, and nothing in CI gates what gets
  published: no workflow runs `wrangler`, so a deploy is a manual
  `make site-deploy` action (the pinned wrangler, gated on the `site-check`
  dry run) and no test sees whether it happened. The config's `$schema`
  is pinned to that same wrangler version (`site/wrangler.jsonc:2`,
  `wrangler@4.156.0`; `TestMakefileSiteDeployTargetsPinWrangler` holds the pin
  and the path). What the tests do
  hold is the deploy's content: every file in `site/public` is compared byte
  for byte against the `assets/` copy it comes from, the screenshot's declared
  width and height against the PNG's own IHDR, and every published asset
  against a cache block in `_headers`
  (`TestSiteServesCopiesOfTheShippedAssets`,
  `TestSiteScreenshotDeclaresItsRealSize`,
  `TestSiteHeadersGiveEveryPublishedAssetACachePolicy`,
  `cmd/gauntlet/siteassets_test.go:24-55,63-84,92-135`), so a half-copied or
  stale asset fails the suite before it is uploaded. That is a check on what
  would be published, not on the publish. The
  screenshot the site carries (`site/public/dashboard.png`) is a captured
  frame of a run's dashboard and so can show whatever that run displayed; it
  is regenerated by `scripts/shots.sh` and reviewed as an ordinary image
  change, which is a human check rather than a control.
## Entry points

Untrusted inputs with their validation point:

| Entry point | Where it enters | Validation / cap |
|---|---|---|
| Project `*-review.md` files | git `ls-files` glob, walk fallback (`walkProject`, `internal/prompt/discover.go:255-329`; `gitProjectPrompts`, `internal/prompt/discover.go:331-356`); read through `readNoFollow` (`internal/prompt/prompt.go:369-395`), decoded by `DecodeText` (`internal/normalize/display.go:259-287`) | candidates must be regular files under `os.Lstat` (`isRegularFile`, `internal/prompt/discover.go:247-253`); the read is `O_NOFOLLOW\|O_NONBLOCK`, regular files only, 1 MiB cap; a UTF-16LE/BE body (with or without BOM) is decoded to UTF-8 before the marker scan, so the guards below see the text an agent would read rather than bytes no marker matches; `skipDirs` and hidden directories dropped; git-ignored files refused; project prompts override bundled ones of the same name; duplicate detection reads bounded (`sameFile`, `internal/prompt/discover.go:428-444`; `sameContent`, `internal/prompt/discover.go:405-426`) |
| Prompt names (file stems) | `validatePromptPath`, `internal/prompt/discover.go:125-148` | NFC-normalized, so NFC and NFD spellings of one stem are one identity: the first file wins and a conflicting second spelling is a warning, not a silent overwrite; control and `Cf` characters and the invisible default-ignorable marks (variation selectors, the combining grapheme joiner, the Hangul fillers, the Khmer inherent vowels) reject the file with a warning that strips them (`printableStem`, `internal/prompt/discover.go:214-223`; `isInvisibleMark`, `internal/prompt/discover.go:240-245`; `stripInvisible`, `internal/prompt/discover.go:225-238`), and a stem with a comma or a leading space, which `--reviews` cannot name, is dropped the same way |
| Prompt descriptions ("Your goal" line) | `summaryAndDescFromBody`, `internal/prompt/prompt.go:201-233`, fed to the suggest catalog (`SuggestPrompt`, `internal/prompt/compose.go:497-518`) | the prefix is matched on the line as written, before sanitize repairs it, so a line the file never wrote as a goal cannot supply a description; the value is sanitized and NFC-normalized; `</catalog>` and `RELEVANT:` neutralized in name and description (`catalogSafe`, `internal/prompt/compose.go:482-495`); 200-rune cap |
| Prompt `Summary:` line | `summaryAndDescFromBody`, `internal/prompt/prompt.go:201-233`, fed to stacked PR bodies (`stackBody`, `internal/runner/stack.go:894-954`) | sanitized, NFC-normalized, then cut to 60 runes, the goal-line fallback the same way; PR rendering strips controls, flattens to one line, escapes inline Markdown, and bounds each field and the body (`render`, `internal/runner/prbody.go:65-87`; `mdText`, `internal/runner/prbody.go:141-158`; `escapeInline`, `internal/runner/prbody.go:172-183`) |
| Prompt `Signals:` line | `signalsFromBody`, `internal/prompt/prompt.go:267-305`, consumed by the file-signal suggester (`matchDeclared`, `internal/evidence/suggest.go:1381-1406`) | known kinds only (`ext`/`name`/`path`/`mark`), charset-restricted values (`signalValue`, `internal/prompt/prompt.go:254-260`), 12 tokens × 40 runes, folded by the function that folds the paths they are compared with (`fuzzy.FoldKey`, `internal/fuzzy/fuzzy.go:57-92`), so an NFD spelling meets its file; anything else dropped |
| CLI flags: `--agents`, `--bin TOOL=PATH`, `--agent-cmd NAME=ARGV`, `--prompt-dir DIR`, `--dirs` | `finishFlags`, `cmd/gauntlet/flags.go:727-1228`; `ParseSpecs`, `internal/agent/agent.go:436-465`; `ParseBin`, `internal/agent/agent.go:969-1011`; `ParseAgentCmd`, `internal/agent/custom.go:550-578`; `resolveDirs`, `cmd/gauntlet/paths.go:18-105` | allow-listed tool names; every pinned model id charset-restricted and refused when it starts with `-` (`validateModel`, `internal/agent/agent.go:956-967`; `modelRe`, `internal/agent/agent.go:954`), narrower for `dsh` (`dshModelRe`); `@effort` charset-restricted for every agent and refused where no verified flag exists (`effortRe`, `takesEffort`); argv split on spaces, no shell. Codex encodes the validated effort as a quoted TOML value under the fixed `model_reasoning_effort` key and uses its native CLI for that launch; `--bin` paths made absolute before any chdir; an explicitly empty value of a naming flag refused (`trimFlag`, `cmd/gauntlet/flags.go:1390-1403`); `--usage-cmd`'s first word resolved against the absolute-only `PATH` the probe gets, so a command that cannot launch is refused at the flag instead of failing open on every check (`resolveUsage`, `cmd/gauntlet/flags.go:672-707`); target directories expanded and deduplicated by device and inode (`os.SameFile`), so two spellings of one tree are one run and two Linux directories that differ only by normalization form stay two (the journal's history matcher composes both sides to NFC, `dirMatcher.is`, `internal/journal/history.go:444-455`, and can match a same-named tree in the other form, accepted because history only weighs suggestions); `--prompt-dir` must be an existing directory and yields regular files only, control-character names rejected; `--log` is not a directory (`validateLog`, `cmd/gauntlet/flags.go:1291-1301`); subcommands refuse flags they do not read (`rejectStrayFlags`, `cmd/gauntlet/flags.go:1358-1388`; `subcommandFlags`, `cmd/gauntlet/flags.go:1319-1337`); agent definitions are loaded only by subcommands that use agents (`usesAgents`, `cmd/gauntlet/flags.go:1303-1306`); `show`, `resume`, and `schema` hold their word and any extra bare words to the stray-argument and help-topic rules of the other commands (`peelShowRun`, `cmd/gauntlet/flags.go:1558-1601`), so a run id typed before `--help` or `--version` is refused rather than answered over; a branch or revision reaches git after `--` or `--end-of-options`, and where git takes neither, a leading dash is refused (`commitIshUsable`, `internal/gitx/exec.go:65-69`; `ValidateBranchName`, `internal/gitx/branch.go:953-969`) |
| `--paths` scope entries | refused in `finishFlags` (`cmd/gauntlet/flags.go:727-1228`), then pasted into the review prompt as an instruction by `pathsNote` (`internal/prompt/compose.go:287-327`), outside the review markers with the other operator instructions | operator-set, but free text wherever a wrapper built the list, and what the agent obeys is the prompt, not the flag: an entry is refused by name when it is empty, absolute, the whole tree, or climbing out of the reviewed directory with `..`, past `PathEntryMax` (200 runes), or carries a backtick, a control character, a `Cf`/`Zl`/`Zp` character, or any whitespace but a plain space (`PathEntrySafe`, `internal/prompt/compose.go:210-225`; `pathEntryInside`, `internal/prompt/compose.go:227-237`). The scope block names at most 20 entries (`pathsNoteMax`) and re-renders each through `pathEntry` (`internal/prompt/compose.go:239-261`), so an entry that survives is named as itself and cannot read as an instruction around `quoteList`'s backticks. What is dropped is counted in the prompt (`PathsNamed`, `internal/prompt/compose.go:271-285`); when nothing survives, the block says the scope is empty and asks for no findings and no edits. The scope is prompt-enforced, not mechanical: an agent can ignore it, and the suggest, commit, and conflict prompts deliberately keep the whole tree in view |
| `--append` instruction | refused past `AppendInstructionMax` (4 KiB) in `finishFlags` (`cmd/gauntlet/flags.go:727-1228`) and in the web API (`handleWebPromptPreview`, `cmd/gauntlet/web_api.go:190-287`; `webComboBlocked`, `cmd/gauntlet/web_argv.go:362-480`), pasted by `Compose` (`internal/prompt/compose.go:364-404`) as `Additional instruction from the operator:` after the review body, marker-escaped, and cut there to the same cap, since a `runner.Config` built in code passes no flag | operator-set, but free text wherever a wrapper built it, and sent once per review, so an unbounded value was an unbounded prompt. The cap is bytes, the unit the token bill is measured in; a longer brief belongs in a project prompt, which has its own read cap. No charset refusal like `--paths` applies: a wrapper that builds it can already name any prompt it wants. It stays subject to the ground rules and containment in the composed prompt. Shown by `--show-prompt` |
| `--sandbox-write DIR` grants | `resolveSandboxWrites` (`cmd/gauntlet/flags.go:1436-1445`) from `finishFlags`; `validateSandboxWrite`, `cmd/gauntlet/flags.go:1405-1434` | operator-set, and checked against the filesystem: `~` and `$VARIABLES` expand through `gauntlethome.ExpandPath`, and an absolute grant is refused at parse time unless it is an existing directory. A relative one is resolved against each reviewed worktree by the sandbox builder and refused there the same way (`sandboxRoots`, `internal/runner/sandbox.go:178-261`). Each grant adds its whole subtree to the agent's writable set: the check is a usage check, not a narrowing |
| `--continue-sessions` session reuse | refused with isolation in `finishFlags` (`cmd/gauntlet/flags.go:727-1228`); the resume decision is `shouldResume` (`internal/runner/attempt.go:279-304`), the resume words are fixed per agent in `continueFlags` (`internal/agent/agent.go:81-94`), and an ACP session id comes back from the agent (`acpSession`, `internal/runner/acp.go:419-854`) | operator-set, and the one flag that carries an agent's own state from one review into the next: what one review's prompt talked the agent into stays in context for the following one under the same OS authority, so it is refused with `--jobs > 1` and `--stacked-prs`. In place, what resumes is the tool's most recent session in that directory, named by a fixed word (`-c`, or `--resume latest` for gemini), never by a string the agent returned. The exception is an ACP session id, held in memory for the run and passed back only as a field of the next JSON-RPC request, never written to the journal, a log, or an argv; an agent that answers a resume with another id is refused. Resuming changes context, not authority: the launch gets the same sandbox, environment, and timeout as a fresh one |
| `runs --restore RUN_ID` | refused on any other subcommand and when given twice (`finishFlags`, `cmd/gauntlet/flags.go:727-1228`); `restoreRun` (`cmd/gauntlet/runs.go:361-397`) calls `journal.Restore` (`internal/journal/quarantine.go:284-358`) | the one entry point that writes an operator-supplied name into the state tree. The id must pass `ValidRunID` before any path is derived from it, and the move runs under the index lock. A run already listed with nothing quarantined is a completed restore and succeeds, so a retry ends where one call ends; the lookup is the one `Open` follows, so a run in a shard its id does not name is still found. A run held in both trees is refused, because which copy is current is not knowable there, and so is one with a crash checkpoint, which `resume` may still continue. Only a file under the quarantine root whose id matches can move. The destination shard is created through `MkdirAllPrivateDurable`, both directories are synced, and the index row is rebuilt from the restored journal |
| `--semcode` indexer presence | checked before the locks (`cmd/gauntlet/main.go:511`), except under `--list`, `--show-prompt`, `--dry-run` (which warns instead), and in a resumed run; the name is declared once (`semcodeIndexer`, `cmd/gauntlet/semcode.go:39-41`) | a moved validation point, not untrusted input: the check beside the flag and the build (`buildSemcodeIndex`, `cmd/gauntlet/semcode.go:43-108`) both ask `agent.Resolve`, so they cannot disagree about the binary, and a machine without the helper fails with exit 2 before prompt discovery, the suggest step, and both locks. `Resolve` (`internal/agent/agent.go:281-291`) searches absolute `PATH` entries only, so a planted `./semcode-index` cannot win |
| Run limits and worker controls | `settingControl` (`internal/runner/settings.go:78-193`), `workerControl` (`internal/runner/workers.go:52-126`), `budgetExhausted` (`internal/runner/loop.go:473-487`) | Operator inputs. Settings validate ranges and units; a live timeout cannot be 0. Worker limits preserve worktree isolation and reject changes that violate stacked mode or session reuse. Scheduling stops new work at the budget, and a separate live cap can stop a launch at the full token ceiling. See B2, spend. |
| Review and agent controls | `changeReviewsLocked` (`internal/runner/control.go:197-334`), `agentControl` (`internal/runner/live_pool.go:119-140`), `addPoolAgent` (`internal/runner/live_pool.go:142-173`), `setAgentRoute` (`internal/runner/live_pool.go:195-230`) | Review names and sets resolve against the allowed catalog. Paths use the CLI scope validator and must select entries from the launch's `--paths`. Agent additions require an available executable and preserve startup opt-in for restricted tools. Routing targets and model and effort values are validated before use. The space key toggles enable/disable by displayed state (`controlShortcut`, `internal/ui/controls.go:681-762`): an agent already unroutable (zero weight, budget exhausted, or failure threshold; `poolAgent.state`, `internal/runner/live_pool.go:297-320`) gets `agent-enable`, which clears its mode, so a keyboard path back exists; runnable states get disable (`TestControlsSpaceOnBlockedAgent`, `internal/ui/controls_test.go:299-333`). `reset` and `agent-remove` (`controlConfirmable`, `internal/ui/controls.go:498-506`) only arm a confirmation (`chooseControl`, `internal/ui/controls.go:508-516`); the next enter dispatches and any other key declines, so one stray press cannot discard operator state or drop an agent. |
| Dashboard directory selection | `submitControl` (`internal/ui/controls.go:150-181`), `dashboardControls.target` (`cmd/gauntlet/dashboard_controls.go:38-43`), `dashboardControls.apply` (`cmd/gauntlet/dashboard_controls.go:53-102`) | An action captures the selected directory when submitted. The bridge matches its path against the resolved run directories, rejects unknown targets, a still-starting runner (`errWebControlsStarting`), and finished ones (`errWebControlsFinished`), and uses that runner's review catalog. The web's status codes for these refusals are in B6. |
| `--keep-runs N` history prune | `journal.Prune` (`internal/journal/retain.go:32-67`) called from `writeSummary` (`cmd/gauntlet/main.go:1537-1592`); default 200 (`defaultKeepRuns`, `cmd/gauntlet/flags.go:365`) | `N <= 0` keeps everything, negative refused at the flag; the walk takes only real shard directories and only `<id>.jsonl` names whose stem is a valid run id (`streamJournals`, `internal/journal/index.go:918-976`; `parseJournalID`, `internal/journal/journal.go:120-137`), so a symlinked shard or a planted name never widens the blast radius, and a tree it could not read whole is not pruned; a journal any process holds open stays (`probeJournal`, `internal/journal/retain.go:69-96`); the index rows are read before journals move and rewritten after under the index lock, so a failed rename keeps its row, and the rewrite drops rows naming no journal under `runs/` (`pruneLocked`, `internal/journal/retain.go:98-177`); an index line is capped at 4 MiB (`indexLineMax`, `internal/journal/retain.go:210-216`), and a prune failure is a warning that leaves the tree growing |
| `runs --limit N` index listing | `runs` only (`rejectStrayFlags`, `cmd/gauntlet/flags.go:1358-1388`); `journal.Recent` (`internal/journal/index.go:610-679`), `readIndex` (`internal/journal/index.go:726-740`), `indexLookup` (`internal/journal/index.go:890-906`) | operator-set on local state and unbounded, so no allocation is sized by it: the index is walked newest line first and only as far back as the page needs, duplicate rows a torn append left are passed over, and `runs --limit 100000000` costs what the tree holds. `writeIndex` (`internal/journal/index.go:1072-1095`) keeps one row per run id on rewrite, last row winning, empty ids dropped |
| `<binary>.previous`, the copy an update leaves behind | `keepPrevious`, `internal/selfupdate/selfupdate.go:384-416`, called from `applyTo` (`internal/selfupdate/selfupdate.go:295-378`) before the install rename; `make install` writes the same name and digest (`Makefile:1466`) | operator's install directory, which the update already has to write to install at all, so the boundary is unchanged. The copy is written to a temp file in that directory at the replaced binary's own mode, synced, renamed onto the destination, and the directory entry synced; every failure aborts the update rather than installing with no way back. A rename replaces a symlink rather than following it, so a planted `<binary>.previous` controls only what a later manual rollback installs. The [rollback recipe](CLI.md#updating) preserves the current binary first, then moves this copy into place only after verifying it against `<binary>.previous.sha256`; the digest sits beside the copy, so a writer of the install directory can replace both together, and a rollback still restores the version before the last update |
| `gauntlet runs --json` | `--json` and `--output`, global on every command, with `auto` staying text including when piped (`wantsJSON`, `cmd/gauntlet/clispec.go:139`); `writeRunsJSON`, `cmd/gauntlet/runs.go:240-303`, encoding `Summary` rows (`Summary`, `internal/journal/journal.go:240-299`) plus the state root, the journals directory, and the pruned list | operator-set, on local state the same user wrote. The rows carry directory names from the reviewed tree and the run's own argv, so this is B1 and B6 text going to a program rather than a person. Every control and format character in a string is written as `\uXXXX` (`writeIndentedJSON`, `cmd/gauntlet/clispec.go:677-691`; `escapeUnprintable`, `clispec.go:693-711`), so no escape sequence crosses as raw text; `<`, `>`, and `&` are not escaped. No `Display` runs over a field here, so a consumer that decodes a field and prints it raw is exposed. The human table prints each directory's base name through `Sanitize` (`newRunsColumns`, `cmd/gauntlet/runs.go:443-503`). Free text is shortened to `~` before it reaches disk (`journaledArgs`, `cmd/gauntlet/main.go:1494-1503`; `journaledEvent`, `main.go:1461-1485`; `RedactHome`, `internal/normalize/display.go:400-438`, only at a whole path component), and paths, agent labels, and argv again here (`redactSummaryPaths`, `cmd/gauntlet/runs.go:305-322`), so neither names the OS account; the live terminal and the `--log` file still do. A read failure is an error and an empty listing is `[]`, never `null`, so a failed read cannot pass for "nothing is recoverable". `history` also counts the agent definitions and the dashboard presets in the tree this document reports on, not in this process's registry (`DefinitionsOnDisk`, `internal/agent/custom.go:797-819`; `presetsOnDisk`, `cmd/gauntlet/dashboard_preset.go:59-67`): an archive that lost either restores as a tree that runs and lists its history, with nothing else saying they are gone. A definitions file or presets directory that cannot be read is an error, not a zero, because a corrupt copy and a tree that had none need opposite responses |
| `doctor` state-root probe | `stateRootProblem` (`cmd/gauntlet/doctor.go:389-419`) | diagnostic only, but it writes: a temp file named `.gauntlet-doctor-*` in the state root, closed and removed before the check reports (leftovers of a killed probe are swept), and an unwritable or undeletable root fails the command. It asks the question a run asks: every journal, quarantine shard, and checkpoint is made through `MkdirAllPrivateDurable`, which will not create through a component that is not a real directory, so the probe walks the chain to `runs/` and `pruned/` without creating any of it (`uncreatableChain`, `cmd/gauntlet/doctor.go:421-435`; `CheckChain`, `internal/gauntlethome/gauntlethome.go:91-109`). A `runs/` or `pruned/` that is a symlink, or a root reached through one (`/var` on macOS, a home directory that is a link), is the verdict instead of a tree that quietly keeps no history; a root that does not exist yet is judged by the chain above it and not created. A run whose journal cannot be opened says it leaves no history and points at this command (`cmd/gauntlet/main.go:781`) |
| `.git/info/exclude` append | `ExcludeOwnArtifacts` (`internal/gitx/worktree.go:152-248`) | the reviewed tree picks the git directory, so `MkdirAll` and an open would follow a planted `.git` symlink or gitfile out of the repository; the parent directory is re-checked with `os.Lstat` (`realDir`, `internal/gitx/worktree.go:308-315`) and read and append carry `O_NOFOLLOW`. The file is scanned through an 8 KiB buffer (`excludedIn`, `internal/gitx/worktree.go:279-306`), so an oversized one costs no memory and a rule past any size is still seen. Every failure comes back, the write, sync, and close included, and the run logs it: a truncated line would not match the next run's check and would be appended again on every run. The check and the append are one read-modify-write on a file every checkout of the repository shares, so both run under an exclusive `flock` on a sibling file (`lockExclude`, `internal/gitx/worktree.go:250-267`): two `--dirs` checkouts of one repository, or a second process on the same clone, would otherwise both find the entries missing and write them twice. The lock file is opened `O_NOFOLLOW` and refused unless regular, so a planted path cannot make a run block on a FIFO |
| Environment: `PATH` | `AbsPATH` (`internal/runx/runx.go:783-815`), `LookPath` (`internal/runx/runx.go:908-913`), `EnvIn` (`internal/runx/runx.go:843-860`) | cwd-relative and relative entries dropped in one place for every program this process resolves (agents, git, `gh`, indexer, browser opener, usage probe) and for the environment each child inherits, so no two resolvers can disagree. An empty `PATH` falls back to `$HOME/.local/bin` and the fixed system prefixes (`defaultPath`, `internal/runx/runx.go:750-768`): absolute directories only, nothing the reviewed tree can name |
| Environment: `HOME` (through `os.UserHomeDir`), `XDG_STATE_HOME`, `GAUNTLET_HOME`, `GH_TOKEN`/`GITHUB_TOKEN`, `TERM`/`NO_COLOR`/`CLICOLOR_FORCE`/`FORCE_COLOR`, `GAUNTLET_STATE`, `GAUNTLET_NO_ANIMATION`, `NO_MOTION`, `REDUCED_MOTION`, `GIT_SSH_COMMAND` | `Dir`, `internal/gauntlethome/gauntlethome.go:27-72`; `githubToken`, `selfupdate.go:102-111`; `ColorEnabled`, `internal/report/color.go:74-93`; `LoadState`, `internal/selfupdate/reload.go:176-225`; `motionOff`, `internal/ui/view.go:742-754`; `gitEnv`, `internal/gitx/exec.go:226-237` | operator-controlled, same-user trust. The list is closed by a test: every name non-test source reads through `os.Getenv`/`os.LookupEnv` is in the help table or recorded as internal with a reason (`cmd/gauntlet/env_surface_test.go:31-36,38-62`), so no knob ships undocumented. **State root:** `HOME` and an absolute `XDG_STATE_HOME` give the default root only (a relative `XDG_STATE_HOME` is ignored, so it cannot place the tree beside the working directory). `GAUNTLET_HOME` has `~/` and variables expanded and is made absolute when read, so it cannot depend on the current directory; a value that gives no usable root is a usage error naming what it resolved to, and so is one left a tilde (`~`, `~user`), which would otherwise name a directory inside the reviewed tree (`checkStateHome`, `cmd/gauntlet/flags.go:1230-1255`, asking `Dir` rather than repeating its rule). A home that cannot be read degrades to a local `.gauntlet`, which the journal accepts and custom agent loading (`CustomFilePath`, `custom.go:784-795`) and the reload handoff (`saveHandoff`, `cmd/gauntlet/reload.go:22-33`) refuse, since that path is inside the reviewed tree. **Handoff:** `GAUNTLET_STATE` is read only where the process set it (`stateEnv`, `internal/selfupdate/reload.go:24-25`), unset once the file is read, and replaced on re-exec, not inherited (`Reexec`, `internal/selfupdate/reload.go:242-263`). The file it names must have a `.json` extension and an absolute, clean path, is opened by `safefile.OpenRead` (`Open`, `internal/safefile/safefile_unix.go:13-42`: `O_NOFOLLOW` in the open itself, non-regular files refused), and is read to 16 MiB (`maxHandoffBytes`, `internal/selfupdate/reload.go:172-174`); one whose file is gone under the pre-XDG root is read under the current root, never outside it (`Relocated`, `internal/gauntlethome/gauntlethome.go:490-507`). `SaveState` refuses a run ID holding a path separator or traversal and syncs before its atomic rename (`SaveState`, `internal/selfupdate/reload.go:134-170`). **Display:** the motion and force-color names share one list of values that mean off, trimmed and case-folded (`internal/envx/envx.go`); `TERM` is compared with `dumb` the same way and `NO_COLOR` is trimmed before its empty check. **Git:** `GIT_SSH_COMMAND` overrides a repository's own SSH command, and an empty one becomes `ssh`. `--update-repo` is `owner/repo` only (`ParseRepo`, `selfupdate.go:76-95`) |
| Environment: `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, and the other names git reads a repository from | `DropGitRepoEnv`, `internal/runx/runx.go:848-856`; list `gitRepoEnv`, `internal/runx/runx.go:838-846` | dropped from every child: git calls (`gitEnv`, `internal/gitx/exec.go:226-237`) and every agent, probe, `gh`, and `--semcode` indexer (`EnvIn`, `internal/runx/runx.go:843-860`). A run started from a git hook or `git rebase --exec` inherits them, and with them a review in its own worktree would read and commit to the repository that started the run |
| Agent stdout/stderr | `runProcOnce`, `internal/runner/exec.go:311-748`; line scan `scanLines`, `internal/runner/exec.go:905-928` | Every line is stripped of escape sequences (an unterminated OSC, DCS, SOS, PM, or APC payload to end of line), controls, bidi, and separators before a terminal sees it (`Display`, `internal/normalize/display.go:198-211`), cut at 2000 code points (`streamLineCols`, `internal/runner/exec.go:62-66`), and limited to 200 lines/s per stream (`outputRateLimit`, `attempt.go:27-37`); `--raw` keeps the strip and the cut. A raw line over 4 MiB is emitted in chunks at UTF-8 rune starts (`maxLineBytes`, `internal/runner/exec.go:42-51`), so an endless line cannot stop the drain; a line held for fragments is bounded by the same 4 MiB. Known credential forms are redacted before a line is published (`outputSink`, `attempt.go:913-937`). The dashboard cuts styled text at a cell without leaving a style open (`clipNarrow`, `internal/ui/clip.go:105-115`). Usage and output callbacks are serialized across the two streams and stop before the result is assembled. The process group is killed when the output has not closed `drainGrace` after exit (`drainGrace`, `internal/runner/exec.go:34-40`), and on every return. A pipe that breaks part way is reported, not read as a finished answer: the first read error per launch is kept beside the exit code |
| Stream-JSON events from agents | `Parse`, `internal/streamjson/streamjson.go:236-265`; keys `classify`, `internal/streamjson/streamjson.go:132-150`; fragments `Decoder`, `internal/streamjson/streamjson.go:862-877` | nesting capped at 8 (`maxDepth`, `internal/streamjson/streamjson.go:152-154`); role, type, and `kind` compared case-insensitively. Objects marked role `tool`/`user`, type `user`/`tool_use`/`tool_result`/`tool.updated`/`session.updated`, or a `kind` starting `tool_` give neither text nor usage (`isStatusRecord`, `internal/streamjson/streamjson.go:430-442`): tool input and output carry file contents under an ordinary text key, and the per-step summary repeats delivered text, so reading them would show file contents as the model's words and every answer twice. A `kind` naming reasoning goes to the reasoning lane. `*_delta` fragments are joined into whole lines, text and reasoning apart, before the feed and the report parsers see them, and an unfinished last line is kept. Classification is not origin authentication; a line that is not a JSON event is plain text |
| Token counters parsed from output and transcripts | `ParseUsage`, `internal/agent/usage.go:233-250`; transcripts through the linked reader, off with `-tags notoktop` (`cmd/gauntlet/transcript_off.go`) | integers only, each bounded at 2^40 (`maxPlausible`, `internal/agent/usage.go:375-381`); transcripts are other files under `$HOME`. **Databases:** crush's is inside the reviewed tree and is read with no flag when the build links the driver (`-tags sqlite`). OpenCode's holds every project on the machine, so it is read only with `--opencode-db`: without it the store stays closed and OpenCode reports no tokens, and a build without the driver refuses the flag (`enableOpenCodeDB`, `cmd/gauntlet/transcript_toktop.go:15-18`; `configureAgents`, `cmd/gauntlet/flags.go:643-670`). The linked reader honors `OPENCODE_DB` and `XDG_DATA_HOME` for OpenCode 1 and 2 schemas; `OPENCODE_DB` is outside the documented environment table because only that reader consults it, after the flag. A database outside the granted sandbox subtrees needs `--sandbox-write` for its parent so the agent can create it (see B2). **Roots** come from the operator's own `agents.json` and are expanded like every other operator path, an unset or empty variable being an error, because the reader would look for a literal `$AGENT_HOME/sessions` and report zero (`registerTranscript`, `cmd/gauntlet/transcript_toktop.go:20-39`; `ResolvedRoots`, `custom.go:298-318`). A root that does not resolve is refused with the definition, before a run |
| GitHub release metadata | `Check`, `selfupdate.go:175-213` | HTTPS, 4 MiB decode cap; `owner/repo` is charset-checked before it enters the API path. On an API 403 or 429 the tag comes from the `github.com` `releases/latest` redirect (`checkViaRedirect`, `selfupdate.go:215-247`), taken only as an `https` `github.com/<repo>/releases/tag/<tag>` location whose tag is `[A-Za-z0-9._-]` and not `.` or `..` (`validGitHubIdent`, `selfupdate.go:57-72`), so a forged redirect cannot point the download at another repository or path. Tag and page URL are sanitized before display (`cmd/gauntlet/update.go:83`) |
| Release asset + `checksums.txt` | `applyTo`, `selfupdate.go:295-378` | every URL must be HTTPS on `github.com`, `api.github.com`, `objects.githubusercontent.com`, or `release-assets.githubusercontent.com`, or loopback, which tests use (`validateAssetURL`, `selfupdate.go:422-440`), compared through `foldHost` (`selfupdate.go:442-455`: ASCII case and one trailing root dot, so `GitHub.COM.` meets the list in the form the dialer resolves; a non-ASCII host never matches). Redirects pass the same check and stop at 10 (`client.CheckRedirect`, `selfupdate.go:159-173`). `getAsset` (`selfupdate.go:474-490`) makes at most three attempts with a jittered doubling wait, only after a transport failure (`transient`, `selfupdate.go:510-533`), never after a refused status, a rejected URL, or a cancellation; it retries only up to the response headers, so a second copy is never appended to a partly written file. Checksums are fetched first (1 MiB cap); the asset is capped at 256 MiB and refused over it (`download`, `selfupdate.go:569-585`). A listing entry counts only as 64 hex digits (`isHexDigest`, `selfupdate.go:622-635`). The SHA-256 is compared in constant time and the file synced before the atomic replace, which holds a lock so two installers cannot save the new binary as the rollback copy (`withInstallLock`, `selfupdate.go:277-293`). Remote error text is read to 4 KiB (`responseError`, `selfupdate.go:552-560`). The first install has only `scripts/install.sh`, which the README pipes to `sh` from the default branch: it checks the asset against the `checksums.txt` of the same release, so it trusts GitHub and whoever can push here. Its body is one subshell, so a download cut short runs nothing |
| `gh` CLI JSON and PR URLs | `Find` and `Create`, `internal/ghx/ghx.go` | argv-only, on the absolute-only `PATH` (`run`, `internal/ghx/ghx.go:288-314`); a PR URL must be `https` on the expected host (`validateURL`, `internal/ghx/ghx.go:280-286`); a PR is reused only when its head owner matches the push destination (`ownsHead`, `internal/ghx/ghx.go:210-223`) |
| Git outputs (shortstat, porcelain, check-ignore) | `parseShortstat`, `internal/gitx/stats.go:100-127`; `statusPorcelain`, `internal/gitx/status.go:60-102`; `listFiles`, `internal/gitx/list.go:38-63`; `CheckIgnore`, `internal/gitx/status.go:236-257` | counted or compared, never executed. Paths are read NUL-separated (`-z`), so none is quoted and none can forge a second entry; counts are bounded at 2^40 (`parseCount`, `internal/gitx/stats.go:45-76`). Text is sanitized before any message: `safePaths` (`internal/runner/sanitize.go:15-27`), the dashboard feed (`pushFeed`, `internal/ui/ui.go:1467-1531`), and the plain reporter (`timestamped`, `internal/report/report.go:140-176`) |
| Reviewed repo's `.git/config`, `.gitattributes`, and submodule configuration | `Repo.overlay`, `internal/gitx/config.go:252-313`, applied to every git call by `runEnv`, `internal/gitx/exec.go:78-85` | An overlay outranks the repository's configuration and is passed through `GIT_CONFIG_COUNT` and its pairs, so no value is in argv (`configEnv`, `internal/gitx/config.go:774-787`). **Fixed settings** (`safeConfig`, `internal/gitx/config.go:30-54`): `core.fsmonitor`, `core.hooksPath=/dev/null`, `core.pager=cat`, `diff.external`, `core.gitProxy` emptied; `protocol.ext.allow=never`; `log.showSignature=false`. `attr.tree` names the empty tree, so an in-tree `.gitattributes` selects no smudge filter or merge driver. **Programs the repository names** are listed from both of its scopes, `local` and `worktree` (`.git/config.worktree`; reading `local` alone left a worktree-scoped credential helper live), and disarmed by key: `filter.*`, `merge.*`, `diff.*`, `core.editor`, `core.askpass`, `core.alternateRefsCommand`, `credential.helper`, `gpg.*.program`, `hook.*`, `rebase.instructionFormat` (a line break in it adds an `exec` line to a rebase), and peers (`inertValues`, `internal/gitx/config.go:67-100`; `inert`, `internal/gitx/config.go:129-141`). Signing toggles are forced false: a repository carrying `gpg.program` beside `commit.gpgSign` otherwise reaches a shell on the first commit, with no attribute file and before an agent runs. An operator's global `gpg.program` still works, but a review's commits are not signed on a repository's demand. **Landing:** `branch.*.mergeOptions`, `pull.twohead`, `merge.autoStash`, `rebase.autoStash`, `rerere.autoUpdate`, `core.ignoreStat`, and `commit.cleanup` can have a merge or a commit do something else and still succeed, so they are overridden whoever set them (`landingValues`, `internal/gitx/config.go:102-120`), and the branch or checkout of a review is given up only after its commit is seen to be there (`commitIndex`, `internal/gitx/branch.go:338-351`; `headHolds`, `internal/gitx/branch.go:371-378`). **Pack programs:** git reads the first value of `remote.<name>.uploadpack`/`receivepack`, so a blank loses; the command's own `--upload-pack`/`--receive-pack` is pinned instead, only when the repository or a submodule set the key, so an operator's own is untouched (`overlay.verbFlags`, `internal/gitx/config.go:212-250`). A planted one is code execution here for a file remote and on the operator's remote for an ssh one. **Submodules:** each checked-out or absorbed submodule's configuration is read the same way, its filters are disarmed by name, and any other program there keeps git out of submodules; checkout, switch, reset, and fetch never recurse. **Checkout:** a `core.worktree` whose `.git` does not lead back refuses every git call (`holds`, `internal/gitx/config.go:392-398`). **Rebuild:** a review runs with permissions bypassed and can plant a driver mid-run, and a helper the operator removed must stop being asserted, so the overlay is rebuilt when the inode, size, modification time, or change time of any file it was read from moves (only the kernel sets the change time), included files and the operator's own among them. The index of the checkout and of each submodule, and every place where git would find another repository, are followed the same way, for each checkout on its own, so a submodule or `.git` planted mid-run is read before git acts on it; that is one lstat per file per git call (`overlay.stale`, `internal/gitx/config.go:192-199`; `stampConfig`, `internal/gitx/gitx.go:202-211`). A configuration that cannot be read, or that holds a key git before 2.31 cannot be told to override, refuses the call. Every worktree and sub-repository handle reads its own overlay (`subRepo`, `internal/gitx/gitx.go:278-291`). **Process:** git is resolved on an absolute-only `PATH`; `GIT_SSH_COMMAND=ssh` outranks a repository's `core.sshCommand` unless the operator exported one (`gitEnv`, `internal/gitx/exec.go:226-237`); git's children die with its process group, the pipe wait is bounded, and stderr loses embedded URL credentials (`execGitEnv`, `internal/gitx/exec.go:122-190`). Branch and revision arguments follow `--` or `--end-of-options`, and a name starting with `-` is refused (`commitIshUsable`, `internal/gitx/exec.go:65-69`) |
| `.gauntlet.lock` holder note | read back on lock conflict, `readNote`, `runner/lock.go:182-200` | the note lives in the reviewed tree, where an agent could rewrite it: one line, 120 runes, sanitized and NFC-normalized on write and passed through `Display` on read (`noteRunes`, `lock.go:27`; `Note`, `lock.go:140-171`). `EINTR` and partial writes are retried. `Release` clears the note and drops the flock but keeps the file, so no successor locks a deleted inode (`Release`, `lock.go:222-243`) |
| Conflicted paths interpolated into the conflict prompt | `git diff -z` from a review merge, or under `--yolo` from an upstream merge (`mergeUpstream`, `conflict.go:123-178`), into `runConflictAgent`, `conflict.go:251-338`, then `ConflictPrompt`, `compose.go:436-447` | a path is named only when `Sanitize` leaves it unchanged and `conflictPathOK` accepts it (`compose.go:467-472`: no `RESOLVE:`, no `</files>`, 1024 runes); a dropped path is still scanned for markers, so it holds the branch for a human. Over 50 files the launch is skipped. The list is fenced in `<files>`. Landing hints quote branch and message with `ShQuote` (`conflictHint`, `conflict.go:348-351`) |
| Helper-tool inventory appended to prompts | PATH probe at startup, `resolveTools`, `internal/runner/loop.go:404-413`, rendered by `Tools.note`, `compose.go:173-193` | operator-machine facts leaving with every prompt: which helper binaries exist, and that installing missing ones is forbidden |
| File-signal suggester tree walk | `listTree` and `peek`, `internal/evidence/suggest.go:1543-1594,1640-1695` | 100k files, from git or from a walk 12 levels deep; heads of 2k files, 4 KiB each. Files are opened below an `os.OpenRoot` of the reviewed tree (`openPeek`, `evidence/suggest.go:1995-2036`), so a symlink or path that escapes it, a FIFO, and a device are skipped |
| `~/.local/state/gauntlet/agents.json` | `LoadCustomFile`, `internal/agent/custom.go:653-717`; `validate`, `internal/agent/custom.go:102-151` | the one operator file that carries executable argv. **Read:** `safefile.OpenRead` (`readCustomFile`, `custom.go:619-651`) refuses a symlink at the last component and a non-regular file, capped at 4 MiB (`maxCustomFileBytes`, `custom.go:580-585`); without a state root there is no path to read. **Syntax:** null, unknown fields, duplicate keys (after NFC and case folding, nested ones included), trailing data, and built-in names are refused; a BOM is honored. **Argv:** `{prompt}` exactly once and nowhere else; `{model}` and `{effort}` only in their own field or in argv, never both; no placeholder in the executable, stream, continue, ACP, or usage fields; no blank argument; an executable with a directory part must be absolute, checked again after `~` and `$VAR` expand at launch, so `./agent` never runs the reviewed tree's own file (`validateArgv`, `custom.go:178-216`; `BuildCmd`, `agent.go:623-694`). **Display:** a name or note holding control or formatting characters is refused (`namePrintable`, `custom.go:153-176`). The whole file is checked before any definition registers. It is the base of the registry: an `--agent-cmd` of the same name replaces it for the run, a built-in cannot be replaced, one name given two different definitions is refused, case-folded, and the whole list is checked before any takes effect (`ParseAgentCmds`, `internal/agent/overrides.go:28-53`; `configureAgents`, `cmd/gauntlet/flags.go:643-670`). The web page reads the file again for its form and at each launch (`loadAgentFile`, `cmd/gauntlet/web_api.go:163-173`). That order is a usability decision, not a trust claim: both are operator input and the flag is the more specific |
| `--usage-cmd` probe | `probeUsage`, `internal/runner/usagelimit.go:94-129` | argv-only, run from `os.TempDir()`, executable resolved on the absolute-only `PATH`; 10s deadline, 4 KiB per stream, process group killed on return as well as cancellation. The last non-empty line must be a finite 0-100 (`parseUsagePercent`, `internal/runner/usagelimit.go:134-168`). A failure warns once and leaves the threshold unenforced; a command that could never launch is refused at the flag (`resolveUsage`, `cmd/gauntlet/flags.go:672-707`) |
| `--log FILE` destination | `openLogFile`, `cmd/gauntlet/main.go:1258-1297`; `validateLog`, `flags.go:1291-1301` | A directory is refused at startup. At open, a symlink and any non-regular file are refused, the open carries `O_NOFOLLOW` (`openLogAppend`, `cmd/gauntlet/main.go:1299-1316`), and the file is 0600, an existing one tightened before any output. A file this call creates has its directory entry synced at open, or the open fails, and the file is synced before it closes, with a failure reported, so a power cut loses neither the name nor the tail. No parent-directory confinement, size cap, or rotation |
| `--semcode` indexer | `buildSemcodeIndex`, `cmd/gauntlet/semcode.go:43-108`; `runIndexer`, `cmd/gauntlet/semcode.go:131-155` | resolved on the absolute-only `PATH` (`Resolve`, `internal/agent/agent.go:281-291`), so a planted `./semcode-index` cannot win; argv-only; child `PATH` absolute-only and the inherited `GIT_DIR` names dropped (`EnvIn`, `internal/runx/runx.go:843-860`); 30 minutes per directory, process group killed on return. It runs in the reviewed tree, which decides what it walks and the file names it reports, so each stream goes through its own `DisplayWriter` (`internal/normalize/display.go:477-491`), which passes whole lines through `Display`, holds an unterminated one until `Flush`, and caps the held part at 1 MiB, released on a rune boundary |
| `doctor` environment report | `envSettingLine`, `cmd/gauntlet/doctor.go:354-380`; table `helpEnvVars`, `cmd/gauntlet/help.go:203-238` | reads only the documented names, so nothing unrelated is echoed. A variable the table marks secret prints as `(set)`, never as a value; any other value loses known credential forms and URL userinfo and is sanitized, so a pasted report carries no recognizable token. `GAUNTLET_HOME` is left out because the State line names it. A test closes the set (`cmd/gauntlet/env_surface_test.go:31-36,38-62`) |
| `doctor` git version probe | `Version`, `internal/gitx/version.go:41-73` | runs the `git` a run's own calls use, on the absolute-only `PATH`, output capped at 256 bytes (`versionMaxBytes`, `version.go:25-27`), in its own process group with a deadline. It is the one git call without the configuration overlay, because `--version` reads no repository; R2 already assumes the operator's `git`. The version is compared with a floor of 2.24 (`MinVersion`, `version.go:17-23`); an unparseable one is reported as unknown, not as a pass (`BelowFloor`, `version.go:75-83`), and one printed by a `git` that exits nonzero is still read |
| `doctor` unlanded review branches | `laneBranches`, `cmd/gauntlet/doctor.go:346-352`; `LaneBranches`, `internal/gitx/branch.go:190-213` | a report, not a control: lists `refs/heads/gauntlet/` and the parked `--jobs-target` landings through the overlaid git invocation, and writes nothing. A lane branch is deleted once its review lands, so these names are work no merge carried and no copy of the state tree holds. Names are sanitized before they print. Without git there is nothing to report; refs that cannot be listed are named as unreadable, never shown as an empty list |
| `doctor` and `runs --json` state-tree inspection | `Inspect`, `internal/journal/status.go:48-86` | operator's own local state, and a report, not a control: counts journals, index rows, disagreements between the two, pruned journals, and journals that do not end in a newline. That test reads one byte at the end of each journal through `safefile.OpenRead` (`truncated`, `internal/journal/status.go:139-142`), because every reader drops a half line and the run would replay as a shorter, complete one. The two directions of disagreement are told apart: a journal the index does not name is rebuilt by the next listing, a row whose journal is gone is not recoverable (`unmatchedRuns`, `cmd/gauntlet/doctor.go:437-448`) |
| `dsh --dump-config` probe | `defaultDumpDshConfig`, `internal/agent/dsh.go:213-240`; `dshDefaultProvider`, `internal/agent/dsh.go:242-334` | runs only for a `dsh:<model>` pin; absolute-only `PATH`, 4 MiB of output, 120s, own process group killed on return. The provider is parsed with a narrow regex (`dshProviderRe`, `dsh.go:121`) and memoized per launcher argv, which includes the `--bin` override, so one launcher's configuration cannot pin another (`dshProbes`, `dsh.go:150-171`). Provider and model are held to `dshModelRe` (`agent.go:423`) before they enter the YAML overlay (`dshModelPatch`, `dsh.go:384-394`), and the overlay's file name percent-encodes `/`, `:`, and uppercase and joins the halves with `@`, so it names one file in one directory (`dshPatchKey`, `dsh.go:343-352`) |
| OpenCode help probe | `openCodeV2`, `internal/agent/agent.go:882-933` | runs the configured executable's `run --help` outside the review sandbox to learn its variant syntax: 64 KiB, five seconds, process group killed on exit. A failure is an error, never an assumed version |
| ACP session | `acpSession`, `internal/runner/acp.go:419-854` | newline-delimited JSON with the supervised agent, each message capped at 64 MiB (`acpMessageMax`, `internal/runner/acp.go:414-417`). Only an `allow_once` option for the active session is selected; a malformed or foreign permission request is cancelled and any other request gets an error. A mode, model, or effort that changes after it was confirmed ends the session. Text goes through the normal output sanitizer; the timeout and process-group cleanup apply. Probe answers are memoized for the process by resolved binary, its size and mtime, argv, working directory, and `PATH`, at most 256 per memo, dropped whole past that (`runProbeCtx`, `internal/runner/acp.go:261-316`; `acpProbeMemoMax`, `internal/runner/acp.go:224-228`) |
| ACP cached authentication | `acpSession`, `internal/runner/acp.go:419-854` | when a session needs authentication, one attempt with a method the agent advertises: `cached_token` unless the agent names another default, or `xai.api_key` when that is its named default. Only the method name is sent; no credential is read and no interactive login starts |
| ACP capability probes | `probeHelp`, `internal/runner/acp.go:318-340` | run the configured executable with `--help` outside the review sandbox: 64 KiB, five seconds, process group killed on exit; a failure keeps the CLI invocation. Kimi and Cursor: `acp --help` (`subcommandACP`, `internal/runner/acp.go:388-393`). Gemini, Qwen, and Copilot: an advertised `--acp` flag (`acpFlag`, `internal/runner/acp.go:395-412`). Grok: `agent --help` must list stdio, local-only, and approval flags; local-only keeps a shared leader outside the sandbox from doing the work (`grokACP`, `internal/runner/acp.go:381-386`). dsh: `--profile acp --help`, only for a pinned provider and model, which the session must confirm before the prompt (`dshACP`, `internal/runner/acp.go:374-379`) |
| Installed ACP adapters | `withACP`, `internal/runner/acp.go:30-175` | Codex and Claude adapters are resolved only on the absolute-only `PATH`; no package is fetched. The adapter gets the chosen agent executable, runs with its children under the same sandbox and process-group controls, and must confirm its noninteractive mode before a prompt is sent |
| Feynman and OMP ACP | `withACP`, `internal/runner/acp.go:30-175` | `pi-acp` for Feynman and OMP's native ACP mode are never selected automatically, because upstream versions can report a failed prompt as a successful `end_turn`. An operator may configure a verified adapter |
| Copilot ACP | `withACP`, `internal/runner/acp.go:30-175` | selected only for the built-in definition when the probe lists `--acp`; runs `copilot --acp --allow-all`, the same permission bypass as the CLI path |
| Custom ACP command | `withACP`, `internal/runner/acp.go:30-175`; `Custom.ACP`, validated by `validateFixedArgs`, `internal/agent/custom.go:262-269` | a literal argv from the operator's definition: no empty argument, no placeholder, no shell, the same sandbox and process-group controls. A different `--bin` executable keeps the ordinary command |
| Interactive launcher / picker keyboard input | `key`, `internal/ui/pick.go:353-478`; `filterKey`, `internal/ui/pick.go:501-544`; `treeState`, `cmd/gauntlet/pick.go:176-188` | keys move a cursor that every filter change clamps back into the list (`clampReviewCursor`, `internal/ui/pick.go:552-564`). Enter launches only when `blocked` gives no reason (`blocked`, `internal/ui/pick_view.go:221-230`); otherwise the status line names the press and its fix, so a dead Enter is announced. The launch gate's branch, merge targets, and dirty state keep a git that cannot answer apart from a tree git does not manage: a detached HEAD is a state, any other failure is an error, and only `ErrNotRepository` (`internal/gitx/gitx.go:48-53`, applied by `classifyNotRepo`, `gitx.go:59-83`) gives an empty preflight. Otherwise a failing git would read as a clean checkout with nothing to merge into |
| Planted symlinks/FIFOs in the tree | prompt discovery `walkProject`, `prompt/discover.go:255-329`; prompt read `readNoFollow`, `prompt.go:369-395`; lock `Acquire`, `runner/lock.go:79-138`; untracked counting `countLines`, `internal/gitx/stats.go:277-312`; handoff `LoadState`, `internal/selfupdate/reload.go:176-225`; crash checkpoint `readCheckpoint`, `cmd/gauntlet/checkpoint.go:113-142` | `O_NOFOLLOW` and `O_NONBLOCK` in the open itself, then a regular-file check on the descriptor, not on a path looked up earlier (`Open`, `internal/safefile/safefile_unix.go:13-42`); reads capped. A handoff path must also be absolute, clean, and end in `.json`, and a checkpoint must record the run its name says |
| Developer build surface: `make repro` archives the working tree | `Makefile:1814-1859`; member list and archive `Makefile:1822`; the tests holding the recipe to git's ignore rules `TestMakefileReproArchiveMirrorsGitignore`, `cmd/gauntlet/makefile_test.go:2127` | not a shipped path, but the archive is the whole checkout. It is written under `$(HOME)/.cache/gauntlet`, removed on exit by a trap, and refused with `HOME` unset rather than written to `/.cache`. Members are tracked files and untracked ones git does not ignore, so build output, caches, `.env`, `.gauntlet/`, and `.gauntlet.lock` stay out and a new `.gitignore` entry counts at once. An untracked credentials file a developer has not ignored is copied there, neither reviewed nor redacted, for the length of the build |
| Release build surface: `cmd/sbom` writes the shipped dependency inventory | `run`, `cmd/sbom/main.go:64-129`; inventory `Merge`, `internal/sbom/sbom.go:125-151`; licenses `ResolveLicenses`, `internal/sbom/license.go:75-103`; run by the artifacts target (`Makefile:1724-1747`) and uploaded as `dist/sbom.json` (`.github/workflows/release.yml:353`) | a release-time tool no reviewed repository reaches; standard library only, so describing the dependency surface does not widen it. **Inputs:** built binaries from argv through `buildinfo.ReadFile`, which follows a symlink and has no size cap; `go list` output capped at 8 MiB (`goListMaxBytes`, `internal/sbom/license.go:63-65`) and each license file at 1 MiB (`licenseFileMax`, `internal/sbom/license.go:67-69`), the child in its own process group with a deadline (`moduleDirs`, `internal/sbom/license.go:125-164`). Its environment replaces every ambient module setting: no proxy, because the build filled and verified the cache, the public checksum database, no private-module exemption, workspace, appended flag, or `go env` file (`goListEnv`, `internal/sbom/license.go:37-61`). **Refused before anything is written:** two versions of one module, binaries of two programs, an inventory with no module, and a module without a recognized license or a `go.sum` hash, which is every module reached through a directory `replace` (`checkInventory`, `cmd/sbom/main.go:157-190`). **Limits:** the inventory is a claim the compiler stamped into a file; it proves neither that the binary is the one `checksums.txt` covers nor what the build produced, so it is no control for R2. **Output:** a temporary file renamed over the destination, mode 0644, file and directory synced, so a symlink there is replaced, not followed (`WriteStreamAtomic`, `internal/gauntlethome/gauntlethome.go:280-318`) |
| Release build surface: make dist platform check | the per-architecture comparison `Makefile:1557`, inside the verification block `Makefile:1549-1613`, with the toolchain settings pinned at `Makefile:133-151` | a check on this repository's own artifacts. Every asset's recorded `GOOS`, `GOARCH`, architecture level, build mode, tags, `CGO_ENABLED`, `-trimpath`, and experiment set must equal what the build was told, so a `PLATFORMS` typo or a `go env -w GOAMD64=v3` left on a machine fails the build instead of shipping a binary its name misdescribes. Hardening is read from the asset's own headers, because a recorded `-buildmode` does not prove it: a Linux asset needs a non-executable `GNU_STACK` and no `PT_INTERP`, a Darwin asset `MH_PIE`. It compares bytes with a name computed from the same build, so it is no integrity control: `update` installs what the release page serves, which is R2 |
| Developer build surface: `make check` runs a fetched analyzer | `STATICCHECK_VERSION`, `Makefile:266`; the invocation `Makefile:1049`; the three tag-set arms `Makefile:1174-1176` | executes a third-party analyzer on the contributor's machine and on every CI push, and publishes nothing. It is not in `go.mod`, so its hashes come from the proxy's checksum database, not this tree's `go.sum`; the version is pinned and nothing comes from `PATH`. An ambient setting cannot move the fetch or the compile it analyzes: the `go env` file is closed and the proxy, checksum database, and private-module lists are pinned (`Makefile:114-130`, and again on the analyzer's and the scanner's own command lines, `Makefile:1049`, `Makefile:1414`); cache program, work directory, C compilers, and cgo flags are emptied (`Makefile:196-213`); the uv and npm indexes are pinned, with `UV_INDEX_STRATEGY` forced to `first-index` because uv rejects an empty one (`Makefile:304-328`); and `SHELLCHECK_OPTS` is emptied so an exported `--exclude` cannot silence the shell gate (`Makefile:349-350`). CI pins the same index and tool variables for the script-lint job (`.github/workflows/ci.yml:239-274`) |
| Developer build surface: make doctor prerequisite preflight | `Makefile:1940-2153` | reads the machine, not a reviewed tree. It looks for each build, lint, screenshot, and release tool on the developer's `PATH` and runs some for their version, the trust `make test` already needs. It creates and probes the test scratch, Go path and cache, and wrangler configuration directories, and prints no environment value. Every gap is reported in one run, with install advice and the targets that need it, and exits 1; `make doctor-core` covers only what a first build needs. A passing run certifies nothing the pinned versions do not |
| Developer build surface: `make check-scripts` extracts and lints the workflow shell | `check-workflow-shell`, `Makefile:1321-1351`, a prerequisite of `check-scripts` (`Makefile:1230`); held by `TestWorkflowShellExtractorCoversEveryRunBody` (`cmd/gauntlet/workflowshell_test.go:49-114`) and `TestWorkflowShellLintRefusesAnEmptyBody` (`workflowshell_test.go:181-203`) | reads only `.github/workflows/*.yml` and `*.yaml`; `check-readme-shell` (`Makefile:1362-1379`) lints the `sh` blocks a reader pastes from `README.md` and `CONTRIBUTING.md`. The awk body reads YAML by indentation, so a block it cannot follow would be linted as nothing. Three conditions fail the target instead: a block style it does not read (`Makefile:1335-1340`), a body extracted empty (`Makefile:1341-1344`), and a run that extracts no body at all (`Makefile:1349`). Scripts are written under `$(TMPDIR)`, outside this repository. CI cannot install a pinned shellcheck, so its version is a drift warning, not a lock; the workflow variables the bodies read are assigned in the generated preamble, so `SC2154` still reports a genuinely unassigned one |
| Release build surface: make smoke executes the artifact dist built | `smoke`, `Makefile:1643-1660`; the asset name it resolves, `host-artifact`, `Makefile:1627-1629`; run on every push at `.github/workflows/ci.yml:480-485` and on the macOS runner at `ci.yml:553-558`, and gating the release at `.github/workflows/release.yml:250` | the one release target that runs the binary, with the contributor's or runner's own authority and no confinement: whoever can write `dist/` between the build and the run executes code there, which is R2's assumption applied to this repository's own output. It proves that the binary starts and reports the expected version, tags, platform, and build mode, and nothing about what it contains. The name comes from `GOHOSTOS`/`GOHOSTARCH`, not `GOOS`/`GOARCH`, which a cross-compile exports, so the executed file is the one built for this machine |
| OpenTelemetry environment: `OTEL_EXPORTER_OTLP_ENDPOINT`, `_HEADERS`, `_PROTOCOL`, `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_SDK_DISABLED`, `OTEL_METRIC_EXPORT_INTERVAL`, `TRACEPARENT`, `TRACESTATE` | `FromEnv`, `internal/telemetry/telemetry.go:199-345`, called once in `run` before discovery | operator-set; no connection opens unless the endpoint is set. **Refused at startup:** an endpoint that is not http(s), carries userinfo, a query, or a fragment, or already ends in `/v1/traces` or `/v1/metrics` (the CLI appends them); headers with a plain http endpoint that is not loopback; an invalid header name or value (`validHeaderKeyValues`, `internal/telemetry/telemetry.go:444-459`); a protocol other than `http/json`; a malformed `key=value` list; a non-positive interval; an exporter outside its list; an `OTEL_SDK_DISABLED` other than `true`/`false`/`0`/`no`/`off`; and any other `OTEL_EXPORTER_OTLP_*` or signal-specific variable that would change this export and is not read (`unsupportedSignalVar`, `internal/telemetry/telemetry.go:347-369`). Log and propagator variables pass, because only agents read them, and a blank value counts as unset. Errors name the variable, never a header value, and `doctor` prints the headers as `(set)`. **Export:** every redirect is refused, so an endpoint cannot send the headers to another host (`refuseRedirect`, `internal/telemetry/telemetry.go:1402-1409`). What leaves is run metadata: agent labels, review names, and resource attributes, each with the home path shortened to `~` and addresses redacted (`agentLabel`, `internal/telemetry/telemetry.go:827-833`), statuses, attempt and loop numbers, token counts, and durations; never prompt text, file contents, or agent output. A failed export is logged with its URL and status. An invalid `TRACEPARENT` is ignored; `TRACESTATE` reaches agents as set |
| Prometheus scrape endpoint, `127.0.0.1:9464` by default | `Start`, `internal/telemetry/telemetry.go:532-578`; `serveMetricsHostFenced`, `internal/telemetry/prometheus.go:36-52`; on for every review run unless `OTEL_METRICS_EXPORTER=none` or `OTEL_SDK_DISABLED=true` | one route, `GET /metrics`; every other path is 404. It binds `127.0.0.1` only (another `OTEL_EXPORTER_PROMETHEUS_HOST` is refused at startup) and refuses a `Host` that is not loopback with its own port, so a page that rebinds its name to 127.0.0.1 is stopped (`loopbackAuthority`, `internal/telemetry/prometheus.go:63-79`). The port is checked before any work; one already held is a warning and no endpoint, not a failed run. Reads, writes, and idle connections time out after 10s. It serves the metadata the OTLP push carries, labels escaped for the text format, but of the resource attributes only service name, version, and run ID. Residual: by default there is no authentication, so another local account can read that metadata while a run is up. `OTEL_PROMETHEUS_TOKEN` requires a bearer token, compared in constant time (`promTokenAuthorized`, `internal/telemetry/prometheus.go:54-61`); on a shared machine set it or `OTEL_METRICS_EXPORTER=none` |
| Published project site (`gauntlet.rocks`, Cloudflare Workers Static Assets) | `site/public`, bound by `site/wrangler.jsonc` with `workers_dev` false (`site/wrangler.jsonc:8`), so no second `workers.dev` origin serves the same files; headers pinned by `TestSiteHeadersAreTerminatedAndScoped` (`cmd/gauntlet/site_test.go:464-491`) | reached over the network with no operator present, but static: no handler, form, query parameter, or script, so nothing a visitor sends is parsed. The header block is the only server-side control: CSP `default-src 'none'` with `style-src 'unsafe-inline'`, `img-src 'self'`, and `base-uri`, `form-action`, and `frame-ancestors` `'none'`; `Referrer-Policy: no-referrer`; `nosniff`; `X-Frame-Options: DENY`; HSTS with `includeSubDomains` (`site/public/_headers:6-11`). The HTML revalidates on every load and images are cached for an hour, never `immutable`, because they are overwritten under stable names; each path is named, so a new asset has no cache directive until it gets a block (`site/public/_headers:13-65`). The test also checks the final newline and the path pattern, because a truncated last line drops the transport header and a file naming no path applies to nothing. **Deploy:** `make site-deploy` publishes with the pinned wrangler against the config named by absolute path, after the dry run `make site-check` makes; `TestMakefileSiteDeployTargetsPinWrangler` (`cmd/gauntlet/makefile_test.go`) holds both to the pin and the path. The OAuth session `wrangler login` writes stays in the operator's own configuration directory (`WRANGLER_CONFIG_HOME`, `Makefile:1438`). Residual: who may publish over the domain is decided in a Cloudflare account, not in this tree, and the screenshots show whatever the captured run showed, with no review in the release path |
| `doctor` filesystem-sandbox capability probe | `SandboxSupport` (`internal/runner/sandbox.go:144-155`), answered per platform (`sandboxSupport`, `internal/runner/sandbox_linux.go:134-145`; `sandboxSupport`, `internal/runner/sandbox_darwin.go:38-48`) | a report, named because it says whether the default sandbox exists on this host, which is R1's floor. Linux asks the kernel for its Landlock version, so a kernel older than 5.13 and one built without Landlock are each reported as what they are; macOS checks `/usr/bin/sandbox-exec` for presence and an execute bit. One syscall and one fixed path: nothing untrusted is read |
## Threats per boundary

**B1 -> B2 (the injection path).** A hostile repository plants
`evil-review.md`; discovery prefers it over the bundled prompt of the same
name, and composition fences it between markers (`Compose`,
`internal/prompt/compose.go:364-404`). Both markers are escaped in the body, also in another letter case or
spacing, or split by characters that show as nothing,
and the rewrite repeats until neither is left, at most eight times, so a body
whose pieces re-form a marker cannot leave the fence open and one that kept
re-forming is still delivered rewritten (`escapeMarkers`,
`internal/prompt/compose.go:57-82`; `markerEscapePasses`,
`internal/prompt/compose.go:104-106`). The operator's `--append` text is escaped on its
own, after the body. The agent that receives the prompt has its own permission
system disabled or auto-approved (or, for a custom agent, whatever the operator
put in argv). Applicable classes: elevation of privilege (repository author ->
code execution with user rights), tampering (working tree, commits), information
disclosure (secrets, source). The fence is advisory: the ground rules forbid git
writes, deletion of prompts, and persistence, with a narrow exception for
prompt-review, but nothing technical stops a persuasive prompt from talking an
agent out of them. This is the accepted core risk;
[DESIGN.md](DESIGN.md#non-goals) answers it operationally: run untrusted
repositories in a container.

The operator's own text is a second way in, and an attacker who controls it
needs no repository: `--paths` is pasted into the same prompt as a scope the
review body is told it cannot widen (`pathsNote`,
`internal/prompt/compose.go:287-327`). An entry that is not a path, or names
something outside the reviewed directory, is refused at the flag
(`PathEntrySafe`, `compose.go:210-225`); the rest are capped, counted, and rendered so
none reads as an instruction around the list (`PathsNamed`, `compose.go:271-285`). The
scope is advisory too: an agent can ignore it and edit the whole tree. So the
prompt states how many entries were left out, and a scope of nothing asks for no
findings and no edits rather than naming an empty list.

**B1 -> B3 (the indexer path).** `--semcode` builds an index before the first
review. The indexer walks a tree the reviewed repository controls and names its
files and symbols, so its output is untrusted display input like any agent
stream. `runIndexer` (`cmd/gauntlet/semcode.go:131-155`) gives each stream its own
`DisplayWriter` (`internal/normalize/display.go:477-491`), because the
two copy goroutines run concurrently and one writer would interleave held bytes.
It passes complete lines through `Display`, holds a partial line until the child
is done, and caps that line at 1 MiB, released on a rune boundary.
What remains is display integrity, not a second code-execution path: the binary
is resolved on the absolute-only `PATH` (`Resolve`,
`internal/agent/agent.go:281-291`), so the tree cannot plant it, and it runs argv-only
with a 30-minute cap per directory (`semcodeIndexTimeout`,
`cmd/gauntlet/semcode.go:31`) and a process-group kill on return. The filter
removes escape, control, and bidi sequences; it does not make a symbol name true.

**B2 (agent misbehavior directly).** Fabricated output cannot drive the terminal
(B3 mitigations), but fabricated *content* flows into commits, so prose is
attributed by review name, not by verified origin. Who authors the commits
depends on the mode, and each is a real privilege transition:

- **`--jobs > 1` (worktree isolation):** the runner stages and commits each
  worktree itself (`commitReview`, `internal/runner/subject.go:68-149`; `CommitAll`,
  `internal/gitx/worktree.go:777-830`); agents stay forbidden to run git
  ([DESIGN.md](DESIGN.md#isolated-parallel-reviews---jobs-n) rule 3). Between
  attempts the runner puts the worktree back on its own branch at the base
  commit and removes untracked files, so attempt N+1 starts where N did
  (`resetForRetrySnap`, `internal/runner/attempt.go:833-867`; `ResetToBase`,
  `internal/gitx/worktree.go:1202-1222`). It names the branch rather than resetting the
  one HEAD is on, because an agent may have switched to one that is the user's
  (`forceCheckout`, `internal/gitx/worktree.go:1286-1301`). This authority is exercised
  only inside worktrees the runner created. Lanes reuse one worktree across
  reviews; each advance starts from a known commit.
- **`--jobs-target` (pinned branch landing):** the operator names a local branch
  or asks the runner to resolve the starting one. The runner validates the name
  and uses a full ref. Squash merges and their cleanup run in a detached scratch
  checkout with the same git overlay as the lanes. The landed tip is recorded on
  `refs/gauntlet/jobs-target/<branch>`. The branch itself moves only when no
  worktree of the repository is on it and its tip is an ancestor of the landed commit,
  so a checkout sitting on the target keeps its HEAD. `--push` uses an explicit
  refspec to the target's configured upstream, with the remote separated from
  options.
- **`--stacked-prs` (worktree isolation plus publication):** the same staging,
  commit, and reset authority inside one scratch worktree, plus a push of each
  committed branch and a `gh` call that opens its PR.
  - *Before any agent starts*, the suggestion agent included, `PrepareStack`
    (`internal/runner/stack.go:75-202`) runs in a fixed order: local validation; the
    dirty-checkout stop (interactive consent or `--yes` before anything touches
    the network); the remote URLs, with the base repository from the fetch URL
    and the PR head owner from the push URL, so a fork opens PRs as
    OWNER:BRANCH; then the fetch of the base, `gh` authentication and repository
    access, and a dry-run push of a new branch. The fetched base is pinned for
    the whole run and across a hot reload; project prompts and suggestion
    signals come from a snapshot worktree of it, never from uncommitted files.
  - *Publication:* a failed push records the layer, and later reviews branch
    from the last base that did push, so no agent runs on a commit the remote
    lacks. A push that landed but whose PR the lookup cannot see stays in the
    chain; if the pushed tip then cannot be read, the pass stops rather than
    branching from the previous base (`publishStackLayer`,
    `internal/runner/stack.go:397-503`; `ensurePullRequest`,
    `internal/runner/stack.go:845-864`). A review that changed the launch checkout
    instead of its own worktree fails (`launchCheckoutChanged`,
    `internal/runner/stack.go:866-878`). The scratch checkout is removed only when
    every changed layer was pushed and its PR confirmed (`runLoopStack`,
    `internal/runner/stack.go:221-395`). Branch names derive from a public commit, so
    an existing PR is reused only when its head lives in the repository the
    runner pushes to (`ownsHead`, `internal/ghx/ghx.go:210-223`); one from someone
    else's fork under the same name is ignored.
  - *Text:* git and `gh` get fixed argv elements, and names follow `--` or
    `--end-of-options`, so review names, subjects, and PR bodies cannot become
    commands. A PR body is built from repository values: the agent's subject and
    notes, the prompt's summary line, and the paths touched. Each is stripped of
    controls, flattened to one line, NFC-normalized, and bounded in length
    (`prBody`, `internal/runner/prbody.go:43-63`; `mdText`,
    `internal/runner/prbody.go:141-158`); inline delimiters are escaped, so a note
    cannot open or close a link, an autolink, a raw tag, or an emphasis span,
    mention a person, or refer to an issue
    (`escapeInline`, `internal/runner/prbody.go:172-183`), and a path sits in a code
    span its own backtick cannot close (`mdCode`,
    `internal/runner/prbody.go:214-222`). Markdown on GitHub is display, not
    execution, but a forged heading, a tracking image, or a look-alike host is
    still a reviewer reading something the run did not say.
  - *Scratch checkouts* are refused when `.gauntlet` or `.gauntlet/worktrees` is
    a symlink or not a directory inside the repository (`ensureWorktreeRoot`,
    `internal/gitx/worktree.go:317-345`), and a removal must resolve strictly inside
    that root (`removeWorktreeDir`, `internal/gitx/worktree.go:462-476`). Git's
    records of them are deleted here too, never by `git worktree prune`,
    `git worktree remove`, or a `gc`, which delete whatever a link among the
    records leads to (`forgetGone`, `internal/gitx/worktree.go:478-510`). An empty
    root that cannot be removed is reported, not read as a finished sweep
    (`CleanWorktreeRoot`, `internal/gitx/worktree.go:1526-1551`). The startup sweep
    deletes every entry under the root, so it makes the same proof first, skips
    anything that is not a real directory, and runs only while the run lock is
    held, so no other run in the clone has a checkout there
    (`SweepWorktreeRoot`, `internal/gitx/worktree.go:1472-1533`).
- **Sequential in place with `--commit`/`--push`:** a failed review's retry
  restores a snapshot of the user's checkout taken before the attempt
  (`Snapshot`, `internal/gitx/snapshot.go:96-132`; `Restore`,
  `internal/gitx/snapshot.go:134-209`), which puts back only files the user already
  had. The commit step is an agent launch: `runCommitStep`
  (`internal/runner/commit.go:277-389`) tells one agent to run `git commit` and never
  to push, for at most five minutes (`commitTimeout`,
  `internal/runner/commit.go:23-25`). The runner then strips AI attribution
  lines from that commit (`StripAITrailers`, `internal/gitx/trailers.go:82-116`)
  and pushes itself under `--push`. A co-author goes by a listed tool's address,
  never by a name a person can have, so an unlisted tool's line stays
  (`aiTrailerRe`, `internal/gitx/trailers.go:22-40`). Neither the strip nor a clean tracked-file
  status inspects what was committed, and neither stops the agent from invoking
  git. Under `--yolo` a rejected push is recovered at the commit step and after
  each `--jobs` landing (`pushAfterCommit`, `internal/runner/commit.go:145-171`). A
  push that landed although its response was lost is recognized by asking the
  remote for its tip (`remoteHoldsHEAD`, `internal/runner/commit.go:173-200`), and a
  question that cannot be answered counts as not landed. Otherwise the runner
  runs `git pull --rebase` and retries. A conflict aborts the rebase, and the upstream is
  merged once in a scratch checkout under the conflict step below
  (`mergeUpstream`, `internal/runner/conflict.go:123-178`); a standalone commit has no such
  merge and fails. The same launch
  offered on its own, when a dirty tree blocks `--jobs`, needs explicit consent
  (`confirmCommit`, `cmd/gauntlet/main.go:1653-1664`).
- **Conflict resolution:** `resolveConflict` (`internal/runner/conflict.go:31-108`)
  cuts a scratch checkout, replays the branch, and launches one agent for at
  most ten minutes (`conflictTimeout`, `internal/runner/conflict.go:26-29`) with a
  prompt that names only sanitization-safe paths and forbids git
  (`ConflictPrompt`, `compose.go:436-447`). An agent that commits or changes branch
  itself fails the step. The marker scan covers the conflicted
  paths plus everything else the agent touched, because the commit stages the
  checkout whole; a status that cannot be read keeps the branch for a human
  (`resolveAndVerifyConflict`, `internal/runner/conflict.go:195-225`; `commitScope`,
  `internal/runner/conflict.go:227-249`). The runner commits and merges a clean result.
  Same advisory fence, same permission-bypassed process, narrower file set.
- **`--usage-cmd` (the usage-limit probe):** operator argv that decides whether
  more reviews start (`checkUsageLimit`, `internal/runner/usagelimit.go:43-92`). The
  probe runs in `os.TempDir()` with an absolute-only `PATH` and no shell
  (`probeUsage`, `internal/runner/usagelimit.go:94-129`), but an explicit path into
  the tree can still consume repository content. It has ten seconds, five more
  for the pipes, and 4 KiB per stream, and its process group is killed on
  return; a child can still leave that group on purpose. The last non-empty line
  must be a finite 0-100, a trailing `%` allowed (`parseUsagePercent`,
  `internal/runner/usagelimit.go:134-168`). A failure warns once and leaves the
  threshold unenforced, so spending can pass it, though not the separate runtime
  budget; a valid but false low reading does the same. The probe is trusted
  telemetry, not an authenticated quota service.

**B2, spend.** The token total covers review, commit, and conflict launches in
every directory and survives hot reload (`addTokens`,
`internal/runner/stats.go:275-288`; `Tokens`, `internal/runner/stats.go:601-616`).
Each directory's USD budget uses the charges agents report first, then
operator-set token or flat rates; estimates need consistent input and output
counters and count cached input once, and missing data stays unpriced. A positive
budget blocks new launches when any attempt is unpriced or the total reaches the
limit (`recordBilling`, `internal/runner/cost.go:179-211`; `tokenBilling`,
`internal/runner/cost_usage.go:143-221`; `runBilledProc`, `internal/runner/cost.go:295-308`).
Amounts are nonnegative decimal USD with at most nine fractional digits, and one
past the largest int64 is refused however it is spelled (`parseCostAmount`,
`internal/runner/cost.go:56-73`).

Budgets are checked before new work and retries (`budgetExhausted`,
`internal/runner/loop.go:473-487`; runtime on the monotonic clock). A live cap cancels a
launch that reports the whole token ceiling on its own and records `OVER BUDGET`
(`reviewCap`, `internal/runner/reviewcap.go:22-41`), from machine-readable usage or,
for reviews, transcript counters. Commit and conflict launches are capped by
`boundedLaunch` (`internal/runner/reviewcap.go:94-139`). Suggest triage and a
standalone commit share a helper ceiling of 250,000 tokens across all their
tries, so five agents cannot each spend it, unless no token budget is set
(`helperCap`, `internal/runner/reviewcap.go:149-156`; `helperCapLimit`,
`internal/runner/reviewcap.go:141-147`). A launch over budget is reported, never
counted as landed. Agent budgets can lower the cap per agent.

Limits: work in flight can pass the remaining budget, under-reporting
undercounts, and an expired runtime stops dispatch without shortening an active
attempt. None of this is a provider spend guarantee. Low host memory can lower
the worker count (`settingTick`, `internal/runner/settings_tick.go:13-45`; reads
`/proc/meminfo` to 64 KiB, `hostMemoryPressure`,
`internal/runner/settings_memory_linux.go:13-27`) but sets no process or cgroup
limit. Retry hints from failed launches are capped at 24 hours
(`explicitRetryDelay`, `internal/runner/live_pool.go:541-573`).

Repudiation is only partly addressed. When journaling is available, a run
records its seed, schedule, outcomes, and the prompt fingerprint of each launch
(`internal/runner/event.go`, [DESIGN.md](DESIGN.md#run-journal)), and the commit
step as its own event with the chosen agent (`runCommitStep`,
`internal/runner/commit.go:277-389`). Stacked publication adds a `pull_request` event
with the exact head, base, status, and URL, and the summary repeats every URL.
Worktree commits use the repository's configured git identity, which a local
`user.name` and `user.email` can override, so the author field does not prove who
made a change. The seed is resolved once, from `--seed`, the handoff a hot reload
carries, or the clock, and drives the schedule, the suggest shuffle, and retry
backoff (`effectiveSeed`, `cmd/gauntlet/reload.go:158-167`; `SeedOrClock`,
`internal/runner/draw.go:81-129`), so the recorded seed replays the run it names. It
is not a secret, and nothing drawn from it is a capability. Checkpoints, the
reload handoff, and the summary are stamped from one run clock
(`writeCheckpoints`, `cmd/gauntlet/main.go:1215-1256`).

**B3.** Display sanitization stops terminal escape injection; it says nothing
about whether printable content is true or complete. `--show-prompt`, the journal
replayed by `show`, the plain reporter (`timestamped`,
`internal/report/report.go:140-176`), and the dashboard feed (`pushFeed`,
`internal/ui/ui.go:1467-1531`) pass the same stripping, which removes escape sequences,
controls, Unicode formatting and bidi characters (`Cf`), and line and paragraph
separators (`Sanitize`, `internal/normalize/display.go:21-34`); cuts land on whole
grapheme clusters. No subprocess stream reaches a terminal unfiltered, the
`--semcode` indexer included (B1 -> B3 above). `--raw` skips the normalizer's rate
limit and duplicate collapsing but keeps `Display` and the 2000-code-point cap.

Stream classification excludes recognized tool and user objects before their
text reaches the report parsers, but trusts the producer's own role and type
fields (`isStatusRecord`, `internal/streamjson/streamjson.go:430-442`). A compromised
agent can still supply false assistant text or plain-text report lines.

A pipe that breaks part way leaves a tail whose subject and notes read like ones
the agent printed. The first read error per launch is kept beside the untouched
exit code (`StreamErr`, `internal/runner/exec.go:135-140`), and every launch that turns
a tail into an answer fails on it: a review retries (`runReviewAttempt`,
`internal/runner/attempt.go:306-579`), the commit step fails (`runCommitStep`,
`internal/runner/commit.go:277-389`), the conflict step keeps the branch
(`runConflictAgent`, `internal/runner/conflict.go:251-338`), and the suggester asks the
next agent (`Suggest`, `internal/runner/suggest.go:66-189`). Cancel and timeout are
judged first, because they close the same pipes on purpose. This is the narrower
half of R9: an agent that prints a short answer and exits cleanly is not
detected.

Parser bounds do not limit a child's disk writes, network traffic, CPU, or
provider spend. A zero timeout would remove the per-launch deadline, so
`--timeout` and `--suggest-timeout` take positive durations only (`durationFlag`,
`cmd/gauntlet/flags.go:246-251`) and a restored handoff carrying zero is ignored
(`restoreSettings`, `internal/runner/control_persist_settings.go:62-125`); only
`--runtime` accepts `0`, as unlimited.

**B4.** Metadata, assets, and checksums are fetched over HTTPS from an allowlist
of GitHub release hosts, redirects included, and an asset is installed only when
its SHA-256 matches `checksums.txt` (`validateAssetURL`,
`internal/selfupdate/selfupdate.go:422-440`; `applyTo`,
`internal/selfupdate/selfupdate.go:295-378`; limits in the entry-point row). The
checksum proves the download matches the listing, not that the publisher is
benign: the same publisher controls both. Compromise of the GitHub repository or
its release process therefore runs arbitrary code on updating machines, and hot
reload executes the new binary mid-run without confirmation (`Reexec`,
`internal/selfupdate/reload.go:242-263`). Signed provenance attestations exist, but the
updater does not verify them. The advisory scanner in CI (`vulnscan.yml`) watches
the dependency graph, not this channel.

The `bunx` fallback for dsh is a second fetch-and-execute path, from the npm
registry, with no checksum in this tree. It names one exact version
(`DshNpmPackage`, `internal/agent/dsh.go:26-32`), so a run executes what this tree
names, not the registry's `latest`. `--ignore-scripts` keeps install-time scripts
from running and `--minimum-release-age=86400` refuses a version younger than a
day (`DshNpmContentAgeFlag`, `internal/agent/dsh.go:41-45`). The registry is pinned in
both the Bun and npm spellings for every launch of that argv: the review, the
`--dump-config` probe, and the ACP help probe (`DshFetchEnv`,
`internal/agent/dsh.go:59-71`). The publisher of that version is still trusted.

**B5.** Secret egress: the updater attaches `GH_TOKEN`/`GITHUB_TOKEN` only to
HTTPS requests to `api.github.com` or `github.com`, and strips it on a redirect
elsewhere (`setGitHubAuth`, `internal/selfupdate/selfupdate.go:113-122`). Git's error
text loses embedded URL credentials before display or journaling
(`RedactUserinfo`, `internal/runx/runx.go:132-140`), and an operator's own credential
helper is passed to git in the environment, never in argv, where every local
account could read it (`configEnv`, `internal/gitx/config.go:774-787`; a git before 2.31
can only take it as an argument). Agents inherit the environment and hold their
own stored credentials: whatever the user can read, a runaway agent can read and
send where its model provider accepts. Nothing in this tree controls that; the
boundary is the operating system, hence the container guidance.

**B6.** *Modes and paths.* State files are 0600 and their directories 0700. A
directory chain is walked from the root with each parent held open and refused
when any component is a symlink, because the state root can sit inside the
reviewed tree (`walkChain`, `internal/gauntlethome/gauntlethome.go:111-178`; durable
creation `MkdirAllPrivateDurable`, `internal/gauntlethome/gauntlethome.go:180-202`). An
existing journal is opened without following a link (`openOrCreateAppend`,
`internal/journal/journal.go:660-676`). Modes are set at creation: an existing path
keeps its own, so a protected state directory is a precondition, not something
this tool enforces for every `GAUNTLET_HOME`. A per-review worktree is a second
copy of a repository that may be private, so `.gauntlet/worktrees`, its
components, and each finished checkout are narrowed to their owner
(`tightenWorktreeRoot`, `internal/gitx/worktree.go:593-603`; `tightenCheckout`,
`internal/gitx/worktree.go:614-626`). A component this account does not own is left as
it is; a checkout that cannot be narrowed is refused. Edits git could not commit
outlive the run there, in a directory of their own (`SetAside`,
`internal/gitx/worktree.go:841-852`), until the next run that cuts checkouts.

*Writes.* Every replacement is one helper: a sibling temporary file, synced,
renamed, and its directory synced (`WriteStreamAtomic`,
`internal/gauntlethome/gauntlethome.go:280-318`), so no caller has its own idea of a
partial write. It first removes its own leftovers older than a day; the dsh
overlay cache drops files older than 90 days (`writeDshPatch`,
`internal/agent/dsh.go:396-443`). The sweep decides from an lstat, not from the
directory entry's type, so it works on mounts that report none and never removes
a planted symlink (`SweepStaleTemps`, `internal/gauntlethome/gauntlethome.go:368-404`).
Closing a journal reports stream and index errors together (`Close`,
`internal/journal/journal.go:789-848`).

*Concurrency.* Index changes take a lock in a sibling file and wait at most 30
seconds for it, so a peer that died holding it or a long rebuild fails the
command by name instead of hanging `runs`, `show`, and the exit-time prune
(`lockIndex`, `internal/journal/index.go:52-100`). A writer holds a shared lock on its
stream (`lockWriter`, `internal/journal/index.go:102-117`) and a prune must take an
exclusive one on each journal it moves, and keep it until the move is done
(`probeJournal`, `internal/journal/retain.go:69-96`). Without that, one run would move
the live event stream of another run on the same state tree.

*Reads.* Run IDs from flags or events are held to a safe charset
(`ValidRunID`, `internal/journal/history.go:106-115`), and date shards come from the ID's
own timestamp (`shardFromRunID`, `internal/journal/history.go:197-208`). A persisted
duration at or below zero, not finite, or past the nanosecond range is refused,
because a corrupt or planted journal would otherwise show a run that never ended
(`Seconds`, `internal/humanize/humanize.go:20-53`). The reload handoff and the run
lock are covered by their entry-point rows. A malicious agent already runs as the
operator and can tamper with all of this evidence.

`--log` is a separate confidentiality and availability boundary: it retains the
agent output the journal omits. The file is opened safely and kept 0600
(`openLogFile`, `cmd/gauntlet/main.go:1258-1297`), but its parent directory is neither
confined nor checked for other writers, and it has no size cap or rotation.
Redaction covers known credential forms only (`outputSink`,
`internal/runner/attempt.go:913-937`). Same-user agents can read or alter the log just
as they can the journal.

**B6, destruction.** The journal history is the one thing a run deletes outside
its own scratch files, and it does so on every exit rather than on request.
`Prune` (`internal/journal/retain.go:32-67`) keeps the newest `--keep-runs` runs, 200
by default, moves older ones to `pruned/`, and keeps the same number there, so a
run is unlinked only once that many newer pruned runs exist or the bound is
lowered; the run then says how many it destroyed (`trimQuarantine`,
`internal/journal/quarantine.go:180-231`; `writeSummary`, `cmd/gauntlet/main.go:1537-1592`).
"Newest" is the UTC start time in the run ID, so a run that started behind that
many newer ones is outside the window when it closes. A journal another process
has open stays, with its index row, whatever its ID says.
Threats: **repudiation**, a run whose evidence is gone before anyone asked for
it, which the default does to a long-lived install; **tampering**, because the
order is a property of the ID, so a clock that ran behind evicts a run first and
a same-user agent that can write `runs/` chooses which names sort above which;
**denial of service**, small, since only the index is read whole, in lines of at
most 4 MiB (`readAllIndex`, `internal/journal/retain.go:179-193`; `indexLineMax`,
`internal/journal/retain.go:210-216`). The walk takes only real directories and
`<id>.jsonl` files whose stem passes `ValidRunID`, so a planted symlink is
skipped and a removal deletes a name, never a link's target. A prune that fails
is a warning: the run's own report is already written.

## Mitigations map

| Threat class | Control | Where |
|---|---|---|
| Repository configuration executing code during a git call | an overlay that outranks it, built from the repository's own scopes, applied to every git call and to every worktree, and rebuilt when a file it was read from changes; a configuration that cannot be read or overridden refuses the call. Fixed settings are emptied, in-tree attributes select nothing, and every program the repository names is disarmed by key. Details in the `.git/config` row under Entry points | `Repo.overlay`, `internal/gitx/config.go:252-313`; `safeConfig`, `config.go:30-54`; `inert`, `config.go:129-141`; `overlay.stale`, `config.go:192-199`; `runEnv`, `internal/gitx/exec.go:78-85` |
| A reviewed repository reaching a shell through its own signing config | `gpg.*.program` is emptied and every signing toggle forced false, so nothing asks for a signature and there is nothing to run. An operator's global `gpg.program` is untouched | `inertValues`, `internal/gitx/config.go:67-100` |
| A reviewed repository reaching a shell through its own pack config | the command's own `--upload-pack` or `--receive-pack` is pinned, because git reads the first value of `remote.<name>.uploadpack`/`receivepack` and an override would lose. Only when the repository or a submodule set the key, so an operator's own pack program is untouched | `overlay.verbFlags`, `internal/gitx/config.go:212-250` |
| A submodule's configuration executing code | each checked-out or absorbed submodule's configuration is read like the repository's; its filters are disarmed by name, any other program there keeps git out of submodules, and checkout, switch, reset, and fetch never recurse | `overlay.read`, `internal/gitx/config.go:428-530`; `safeConfig`, `config.go:30-54` |
| A `core.worktree` pointing git at another checkout | every git call is refused unless the named directory's `.git` leads back | `holds`, `internal/gitx/config.go:392-398` |
| An agent pointing the runner at another repository by removing or replacing its isolated checkout's `.git`, or the checkout itself | git and the agent never look above the checkout, and once the agent has ended its `.git` file is put back as git wrote it. A checkout that has become a link is dropped, and nothing is committed or cleaned through it | `Worktree.Repair`, `internal/gitx/worktree.go:75-114`; `baseProcOpts`, `internal/runner/attempt.go:939-952` |
| Git deleting what a link planted in `.git/worktrees` leads to | only records of the run's own checkouts are deleted, by a walk that follows no link, and automatic `gc` is off in every git call of the run | `forgetGone`, `internal/gitx/worktree.go:478-510`; `safeConfig`, `internal/gitx/config.go:30-54` |
| An inherited `GIT_DIR` or peer pointing a review at the repository that started the run | the names git reads a repository from are dropped from the environment of git, agents, and probes | `DropGitRepoEnv`, `internal/runx/runx.go:848-856`; `EnvIn`, `runx.go:843-860`; `gitEnv`, `internal/gitx/exec.go:226-237` |
| An operator's credential helper readable in the process table | the overlay, the helper included, travels in `GIT_CONFIG_COUNT` and its pairs, never in argv | `configEnv`, `internal/gitx/config.go:774-787` |
| Two agents in one reviewed tree, on either platform | an exclusive `flock` per checkout, on a file at its root (`LockPath`), behind a registry of the locks this process holds, keyed by real path: a second `flock` from one process conflicts on Linux and silently converts on macOS. `--dirs` refuses two directories of one git checkout. | `LockPath`, `internal/runner/lock.go:34-39`; `Acquire`, `internal/runner/lock.go:79-138`; `heldLocks`, `lock.go:48-59`; `Lock.Release`, `lock.go:222-243`; `refuseSharedCheckout`, `cmd/gauntlet/paths.go:107-128` |
| A prune moving a journal a run is still appending to | the prune asks the in-process writer registry before the kernel, for the same `flock` difference, and holds the exclusive lock it won until the move is done | `probeJournal`, `internal/journal/retain.go:69-96`; `holdsStream`, `internal/journal/index.go:154` |
| A journal or index path a reviewed repository committed as a symlink | an existing file is opened without following links and must be regular. The state tree can sit inside the reviewed tree: without a usable home it degrades to `.gauntlet` beside the working directory | `openOrCreateAppend`, `internal/journal/journal.go:660-676`; `Open`, `internal/safefile/safefile_unix.go:13-42` |
| Writing outside the repository through a planted `.git` | before `.git/info/exclude` is written its parent must be a real directory by `Lstat`, and the file itself is opened without following links | `ExcludeOwnArtifacts`, `internal/gitx/worktree.go:152-248`; `realDir`, `worktree.go:308-315` |
| Git grandchildren (hooks, merge drivers) holding pipes | the process group is killed with SIGKILL on the deadline, and the wait for the pipes is bounded | `execGitEnv`, `internal/gitx/exec.go:122-190` |
| Planted executables shadowing agents, git, `gh`, or the usage probe | one lookup for all of them: only absolute `PATH` entries, with fixed system prefixes when none remain, never a directory the tree names. Children get the same filtered `PATH` | `LookPath`, `internal/runx/runx.go:908-913`; `AbsPATH`, `runx.go:783-815`; `EnvIn`, `runx.go:843-860`; `Tool`, `runx.go:938-947`; `Resolve`, `internal/agent/agent.go:281-291` |
| Symlink or FIFO planted where a run reads or writes | one opener refuses a link in the last component, does not block on a FIFO, and checks for a regular file on the descriptor: prompts, line counts, the reload handoff, and crash checkpoints use it or the same flags. Prompt candidates are filtered with `Lstat` first, and the suggester opens through an `os.Root`. The tree lock is held to mode 0600 on the descriptor, since its note names the run, review, and agent | `Open`, `internal/safefile/safefile_unix.go:13-42`; `readNoFollow`, `internal/prompt/prompt.go:369-395`; `isRegularFile`, `internal/prompt/discover.go:247-253`; `Repo.countLines`, `internal/gitx/stats.go:277-312`; `openPeek`, `internal/evidence/suggest.go:1995-2036`; `LoadState`, `internal/selfupdate/reload.go:176-225`; `readCheckpoint`, `cmd/gauntlet/checkpoint.go:113-142`; `Acquire`, `internal/runner/lock.go:79-138` |
| Prompt injection blending into the containment rules | the body sits between begin and end markers, and both markers are escaped in it and in the `--append` text. The escape stops after 8 passes, so a body that kept forming a marker is delivered rewritten, not never. A report section that would strip to the end of the file is kept | `escapeMarkers`, `internal/prompt/compose.go:57-82`; `markerEscapePasses`, `compose.go:104-106`; `Compose`, `compose.go:364-404`; `stripReportSections`, `compose.go:123-155` |
| An agent writing outside its worktree | kernel write confinement on every launch, inherited by children: Landlock on Linux, Seatbelt on macOS. A setup failure stops the launch. The Linux re-exec accepts only a child of this binary, with absolute paths, and `doctor` reports what the host can do before a run. Not covered: reads, the network, `--no-sandbox`, and the subtree each `--sandbox-write` adds. An absolute grant must exist at parse; a relative one is resolved against each worktree at launch | `sandboxCommand`, `internal/runner/sandbox.go:157-176`; `sandboxRoots`, `sandbox.go:178-261`; `runSandboxExec`, `sandbox.go:123-142`; `sandboxParentIsSelf`, `internal/runner/sandbox_parent_linux.go:12-28`; `SandboxSupport`, `internal/runner/sandbox.go:144-155`; `internal/runner/sandbox_linux.go`, `internal/runner/sandbox_darwin.go`; `validateSandboxWrite`, `cmd/gauntlet/flags.go:1405-1434` |
| Operator scope text becoming prompt instructions | a `--paths` entry is refused at the flag unless it is relative, inside the reviewed directory, at most 200 code points, and free of backticks, controls, format characters, and whitespace other than a space. The prompt names at most 20 and counts what it left out, because a list that reads shorter than the flag is a wider scope | `PathEntrySafe`, `internal/prompt/compose.go:210-225`; `PathsNamed`, `compose.go:271-285`; `pathsNote`, `compose.go:287-327` |
| A usage-limit probe that trips while other lanes are still taking reviews | the probe runs before a lane takes a review, and every lane reads the finish flag it sets before it takes one and again before it starts; what never started is counted, not run | `checkUsageLimit`, `internal/runner/usagelimit.go:43-92`; `Runner.runLane`, `internal/runner/rolling.go:421-459`; `nextFor`, `rolling.go:62-167` |
| A hostile file name reaching a message, a log, or the journal | git paths are listed with `-z`, so nothing is quoted, and sanitized before display | `statusPorcelain`, `internal/gitx/status.go:60-102`; `safePaths`, `internal/runner/sanitize.go:15-27`; `readNote`, `internal/runner/lock.go:182-200` |
| Injection through the suggest catalog | names and descriptions are sanitized, cut at 200 code points, and stripped of a `</catalog>` close and a `RELEVANT:` label. An answer line must name a known review, by a stem a prompt file may have; weights are 0 to 3, read before the reason is sanitized; a repeated name adds nothing; at most 20 unknown names are kept and the rest counted | `catalogSafe`, `internal/prompt/compose.go:482-495`; `SuggestPrompt`, `compose.go:497-518`; `cutSuggestion`, `compose.go:546-573`; `ParseSuggestions`, `compose.go:577-635` |
| Injection through `Signals:` into the file-signal suggester | known kinds, a restricted character set, at most 12 tokens of 40 code points, folded and NFC-composed on both sides. A `mark:` value is searched for in file heads, never executed. A head whose read failed is skipped: a wrong signal steers which reviews run | `signalsFromBody`, `internal/prompt/prompt.go:267-305`; `peek`, `internal/evidence/suggest.go:1640-1695` |
| Terminal escapes or spoofed layout in anything displayed | escape sequences, controls, bidi and format characters, and separators are removed, invalid UTF-8 is repaired, and cuts land on whole grapheme clusters; the runner also limits the line rate and width and collapses duplicates | `Sanitize`, `internal/normalize/display.go:21-34`; `Display`, `display.go:198-211`; `Clip`, `display.go:573-587`; `outputRateLimit`, `internal/runner/attempt.go:27-37`; `streamLineCols`, `internal/runner/exec.go:62-66` |
| Hostile file names forging conflict-prompt instructions | a path holding controls, format characters, `RESOLVE:`, or the fence closer, or longer than 1024 code points, is dropped; the list is fenced in `<files>`; more than 50 files skips the launch; markers left behind still block the merge | `conflictPathOK`, `internal/prompt/compose.go:467-472`; `ConflictPrompt`, `compose.go:436-447`; `Runner.runConflictAgent`, `internal/runner/conflict.go:251-338` |
| A conflict marker outside the conflicted files reaching the merge | the scan covers everything the commit would stage except what git merged by itself and the agent left as it was; a file or a status it cannot read refuses the resolution | `resolveAndVerifyConflict`, `internal/runner/conflict.go:195-225`; `commitScope`, `conflict.go:227-249`; `Worktree.CommitScope`, `internal/gitx/worktree.go:1036-1080` |
| Shell injection through the printed conflict command | branch and message are quoted for a POSIX shell | `conflictHint`, `internal/runner/conflict.go:348-351`; `ShQuote`, `internal/runx/runx.go:960-962` |
| Model output becoming a commit subject, a PR title, or a stored note | secrets, home paths, and addresses are redacted as each line is parsed, controls and format characters stripped, and the line cut to 100 code points, 300 for a skip reason. Every subject, whatever its source (the agent, the changed files, or history read back during stack recovery), then passes one function that repeats this and cuts to 72, so a source added later inherits it | `cleanReportedLine`, `internal/agent/notes.go:203-219`; `ParseSubject`, `notes.go:126-136`; `ParseSkip`, `notes.go:148-174`; `clipSubject`, `internal/runner/subject.go:339-359` |
| A generated branch name cut inside a multi-byte character | the text is cut on grapheme boundaries after invalid bytes are repaired | `Clip`, `internal/normalize/display.go:573-587`; `shortTipLen`, `internal/runner/stack.go:207` |
| A commit subject crediting a tool or a model | a narrow pattern drops the subject for a generated one; naming a tool is not a match, so a change about one still describes itself. The trailer sweep on the finished message does not reach the subject | `CreditsAI`, `internal/gitx/trailers.go:48-59`; `commitSubject`, `internal/runner/subject.go:43-48`; `StripAITrailers`, `internal/gitx/trailers.go:82-116` |
| Output-volume denial of service from an agent | lines are emitted in chunks of at most 4 MiB, 200 a second per stream, and only a bounded tail is kept for parsing | `scanLines`, `internal/runner/exec.go:905-928`; `maxLineBytes`, `exec.go:42-51`; `outputRateLimit`, `internal/runner/attempt.go:27-37` |
| Oversized prompt files | the read is capped at 1 MiB, and a prompt over 120 KiB as one argument is refused by name before launch | `maxBytes`, `internal/prompt/prompt.go:32-36`; `maxPromptArg`, `internal/agent/agent.go:588-594` |
| A cancelled review filed as a failure | it records `interrupted` | `interruptedOnCancel`, `internal/runner/attempt.go:614-622` |
| Runaway or hung agents | a timeout per review; the process group gets SIGTERM, then SIGKILL, also after a normal exit; pipes still held after the drain grace are closed. Each agent has its own session without a terminal and a null stdin, except ACP, which gets a protocol pipe and one second to exit once it closes. Every timer a launch arms is stopped before it returns. A closed terminal (SIGHUP) or a forced exit kills every agent group before the CLI leaves | `runProcOnce`, `internal/runner/exec.go:311-748`; `terminate`, `exec.go:1077-1095`; `drainGrace`, `exec.go:34-40`; `acpExitGrace`, `exec.go:31-32`; `procOpts.after`, `exec.go:295-309`; `watchInterrupts`, `cmd/gauntlet/signals.go:100-140`; `KillAgents`, `exec.go:93-106` |
| Commit step running away | the same process handling under its own 5-minute cap, with a journaled outcome. The CLI publishes, but that does not take the agent's credentials away | `commitTimeout`, `internal/runner/commit.go:23-25`; `runCommitStep`, `commit.go:277-389` |
| Conflict step running away | the same under a 10-minute cap; unresolved markers keep the branch | `conflictTimeout`, `internal/runner/conflict.go:26-29`; `resolveConflict`, `conflict.go:31-108` |
| Indexer shadowed by a planted `./semcode-index`, or its output reaching the terminal | resolved like an agent, exec'd without a shell, 30 minutes per directory, its process group killed afterwards; each stream passes a display filter that works on whole lines | `buildSemcodeIndex`, `cmd/gauntlet/semcode.go:43-108`; `runIndexer`, `semcode.go:131-155`; `DisplayWriter`, `internal/normalize/display.go:477-491` |
| A secret reaching a pasted `doctor` transcript | a variable the table marks secret prints as `(set)`, other values are redacted, and a test requires every variable the source reads to be in the table or listed as internal | `envSettingLine`, `cmd/gauntlet/doctor.go:354-380`; `helpEnvVars`, `cmd/gauntlet/help.go:203-238`; `TestEveryEnvVarReadIsDocumented`, `cmd/gauntlet/env_surface_test.go:38-60` |
| Unbounded or unauthorized downloads | HTTPS to allowed GitHub hosts only, checked again on each of at most 10 redirects; caps of 256 MiB for an asset, 4 MiB for metadata, 1 MiB for checksums, and 4 KiB of an error body; a digest-shaped checksum compared in constant time before an atomic, synced replacement | `validateAssetURL`, `internal/selfupdate/selfupdate.go:422-440`; `init`, `selfupdate.go:159-173`; `maxAssetBytes`, `selfupdate.go:124-126`; `download`, `selfupdate.go:569-585`; `applyTo`, `selfupdate.go:295-378` |
| An update that leaves no way back | the running binary and its digest are written atomically beside it first, and a failure there refuses the update. The documented rollback checks the copy against that digest. A writer of that directory can replace both, so this is recovery, not authentication | `keepPrevious`, `internal/selfupdate/selfupdate.go:384-416`; [docs/CLI.md](CLI.md#updating) |
| An absurd line count in git output or a journal | a figure over 2^40, or over what an `int` holds, counts as none, and journal totals stop at that bound instead of wrapping | `parseCount`, `internal/gitx/stats.go:45-76`; `maxPlausibleCount`, `internal/gitx/stats.go:37-43`; `addCount`, `internal/journal/index.go:1196-1217` |
| Repository or agent text rendering as markup in a pull-request body | flattened to one line, sanitized, NFC-composed, bounded; in prose Markdown delimiters and entities are escaped, backticks replaced, and a zero-width space parts what GitHub matches after rendering (a mention, an email, an issue reference, math), so none of them takes effect. Emoji codes and commit hashes stay active. Overview notes are joined only while the 400-code-point bound lasts, and only for paths the commit touched | `mdText`, `internal/runner/prbody.go:141-158`; `escapeInline`, `prbody.go:172-183`; `mdCode`, `prbody.go:214-222`; `Runner.stackBody`, `internal/runner/stack.go:894-954` |
| A reload picking up a partial binary | two equal stat readings in a row are required. They show the file has settled, not that it is complete or authentic: that rests on writers that rename atomically, as the updater does | `Watcher.run`, `internal/selfupdate/reload.go:101-132`; `applyTo`, `internal/selfupdate/selfupdate.go:295-378` |
| Concurrent agents corrupting one tree | one lock per checkout; parallel reviews only across directories or in separate worktrees with serialized merges; checkouts only under `.gauntlet/worktrees`, created and removed under one mutex; a conflict is resolved in a scratch checkout or keeps its branch | `Acquire`, `internal/runner/lock.go:79-138`; `ensureWorktreeRoot`, `internal/gitx/worktree.go:317-345`; `Worktree.Remove`, `worktree.go:1325-1347`; [DESIGN.md](DESIGN.md#concurrency-model) |
| Option injection and revision collisions in git arguments | branches and revisions follow `--` or `--end-of-options`. Where git takes neither, as in `worktree add`, the name is validated first, and a leading dash is refused before `check-ref-format` could read it as an option. A push refspec side may hold no `:`, leading `+` or `-`, glob, whitespace, or control, and a push target must be a valid full ref. A remote whose host or repository starts with a dash is refused | `ValidateBranchName`, `internal/gitx/branch.go:953-969`; `commitIshUsable`, `internal/gitx/exec.go:65-69`; `pushRefspecSideUsable`, `internal/gitx/branch.go:668-681`; `PushRef`, `branch.go:1166-1190`; `pushChecked`, `branch.go:640-658`; `ParseRemote`, `internal/ghx/ghx.go:46-110` |
| Launching every review from a launcher filter that matches none | Enter checks the block reason first, and the status line shows it | `blocked`, `internal/ui/pick_view.go:221-230`; `statusLine`, `pick_view.go:349-385` |
| A reviewed tree defining its own agents | the definitions file is read only from the state root. A definition is an argv, never a shell line: blank elements, hidden characters, a repeated or misplaced placeholder, duplicate or unknown fields, and built-in names are refused. `--agent-cmd` replaces the file's entry of the same name | `CustomFilePath`, `internal/agent/custom.go:784-795`; `Custom.validate`, `custom.go:102-151`; `Custom.validateArgv`, `custom.go:178-216`; `unmarshalStrict`, `custom.go:719-739`; `rejectDuplicateKeys`, `custom.go:741-782` |
| Directory traversal through a run id | at most 128 characters of `[a-zA-Z0-9_.-]`, without `..`; the shard directory comes from the id's own timestamp | `ValidRunID`, `internal/journal/history.go:106-115`; `shardFromRunID`, `history.go:197-208` |
| History prune reaching outside the state tree | only real shard directories and `<id>.jsonl` files with a valid id are walked; the index is rewritten afterwards under its lock, one row per run, without rows whose journal is gone; `--keep-runs 0` removes nothing | `streamJournals`, `internal/journal/index.go:918-976`; `pruneLocked`, `internal/journal/retain.go:98-177`; `writeIndex`, `internal/journal/index.go:1072-1095` |
| A credential in a remote URL or in child output reaching an error, a report, or the journal | the first line of child output that becomes an error loses URL userinfo and then secrets: values assigned to credential names, values after credential flags, `Authorization` headers, and tokens with a published prefix. Values under eight characters stay. Each rule matches only the form it names and stops at the first space. Where text is stored, controls are stripped and the pass repeated, since a control byte can split a credential in two | `FirstLine`, `internal/runx/runx.go:733-739`; `RedactSecrets`, `runx.go:324-351`; `RedactUserinfo`, `runx.go:132-140`; `redactControlText`, `cmd/gauntlet/main.go:1487-1492`; `controlText`, `internal/runner/control_persist.go:39-55` |
| A git older than 2.24, discovered only by a failing command | `doctor` reads the version of the git a run would use and compares it to the floor; an unreadable version is reported as unknown | `Version`, `internal/gitx/version.go:41-73`; `BelowFloor`, `version.go:75-83` |
| A cut-off journal read as a whole one | journals are written in whole lines, and `doctor` and `runs --json` count those that do not end in a newline. A report, not a control: every reader drops the half line | `lineBuffer`, `internal/journal/journal.go:585-602`; `Inspect`, `internal/journal/status.go:48-86`; `truncated`, `internal/journal/status.go:139-142` |
| A failed backup destroying the archive it was replacing | the documented jobs build into a temporary named for the job's process id beside the destination, verify it (`tar -tzf`, `git bundle verify`), sync it, rename it, then sync the directory, and exit non-zero when any step fails, so the destination is the previous copy or the new one. The sync falls back from `sync FILE` to `sync -f` to `sync`, since BSD `sync` takes no operand. `index.jsonl` is archived too: it is the only copy of a run's `args`, `exit_code`, and `elapsed_s` | [docs/RUNS.md](RUNS.md#backup-and-restore); `TestBackupRecipeKeepsTheLastGoodArchive`, `cmd/gauntlet/backuprecipe_test.go:217-323`; `TestBackupRecipeRefusesAnUnrecordedArchive`, `backuprecipe_test.go:325-380`; `TestBackupRecipeGivesOverlappingJobsTheirOwnTemporary`, `backuprecipe_test.go:464-563`; `TestBackupRecipeRecordsOnBSDSync`, `backuprecipe_test.go:683-711`; `TestBundleRecipeKeepsTheLastGoodBundle`, `cmd/gauntlet/bundlerecipe_test.go:366-447`; `TestBundleRecipeRefusesAnUnrecordedBundle`, `bundlerecipe_test.go:449-500` |
| A restored repository missing an unlanded review | such a review is a commit in the reviewed repository, so only the bundle holds it. The documented restore fetches the `gauntlet/` and `review/` branches back to local ones, where `LaneBranches` finds them, and a parked `--jobs-target` landing back to `refs/gauntlet/jobs-target/`; a plain `git clone` of the bundle does neither | [docs/RUNS.md](RUNS.md#backup-and-restore); `TestBundleRecipeRestoresUnlandedReviewsAsLocalBranches`, `cmd/gauntlet/bundlerecipe_test.go:58-169`; `LaneBranches`, `internal/gitx/branch.go:190-213`; `JobsTargetRef`, `branch.go:992-997` |
| A review without an end event holding the in-flight gauge up | open entries are dropped at the end of their loop and of the run | `Consume`, `internal/telemetry/telemetry.go:619-692`; `TestOrphanOpenSweptAtLoopEnd`, `internal/telemetry/orphan_open_test.go:13-32`; `TestOrphanOpenSweptAtRunEnd`, `orphan_open_test.go:34-52` |
| A token figure an agent printed beside its own counters | reported counters are billed alone; figures scraped from text count only when there are none, and then the larger one | `runProcOnce`, `internal/runner/exec.go:311-748`; `maxUsage`, `exec.go:798-807` |
| Known-vulnerable dependencies shipping | `govulncheck` weekly and on every change to the manifests, the Go source, the Makefile, or the workflow | `.github/workflows/vulnscan.yml` |
| Local state and secrets in the `make repro` archive | members come from `git ls-files --cached --others --exclude-standard`, and tests fail when a `.gitignore` entry, `.env` among them, stops matching; the archive is removed on exit | `Makefile:1814-1859`; `TestMakefileReproArchiveMirrorsGitignore`, `cmd/gauntlet/makefile_test.go:2122-2146`; `TestEnvFileIsIgnoredAndOutOfTheReproArchive`, `makefile_test.go:2148-2163` |
| Silent loss of the audit trail | the journal subscribes to the same bus as every other output, and a failure to write it is logged | [DESIGN.md](DESIGN.md#run-journal), `internal/journal/` |
| A stuck peer holding the journal index lock forever | the lock is polled for at most 30 seconds and the failure names the lock file | `lockIndex`, `internal/journal/index.go:52-100` |
| `.git/info/exclude` entries duplicated or lost | the read and the append run under one exclusive lock on a sibling file, which two checkouts of one repository share; a failed or short write is reported and the run continues, since nothing else depends on it | `ExcludeOwnArtifacts`, `internal/gitx/worktree.go:152-248`; `lockExclude`, `worktree.go:250-267`; `TestExcludeOwnArtifactsWritesOnceUnderConcurrentWriters`, `internal/gitx/gitx_test.go:705-755` |
| A discarded stack layer leaving a branch nothing names | a branch git refuses to delete is reported | `Worktree.DiscardCurrent`, `internal/gitx/worktree.go:759-775` |
| A release inventory describing another build | a module recorded with two versions, hashes, or licenses across the binaries is refused, and so is a binary with another main module | `Merge`, `internal/sbom/sbom.go:125-151`; `run`, `cmd/sbom/main.go:64-129` |
| A dashboard that never ran holding its bus subscription | the run releases it on return, which ends the program before joining the forwarder | `Dashboard.Release`, `internal/ui/ui.go:739-751`; deferred at `cmd/gauntlet/main.go:1007` |
| The operator's account name or address in text kept on disk or exported | home becomes `~` and addresses `[redacted]` in every free-text journal field, the index's arguments and agent labels, telemetry labels, and stored subjects; secrets go first, so a URL password is not taken for part of an address. An `@` before an effort level or an eight-digit date names an agent, not an address, and stays. Only whole path components match. The terminal and the `--log` file keep the path | `journaledEvent`, `cmd/gauntlet/main.go:1461-1485`; `journaledArgs`, `main.go:1494-1503`; `redactJournalText`, `main.go:1520-1526`; `RedactHome`, `internal/normalize/display.go:400-438`; `RedactEmails`, `internal/normalize/normalize.go:96-107`; `agentLabel`, `internal/telemetry/telemetry.go:827-833` |
| An unbounded read of a file the reviewed tree chooses | `.git/info/exclude` is read through an 8 KiB buffer whatever its size; a license is read to 1 MiB, and `go list` output to 8 MiB under a deadline that kills its process group | `excludedIn`, `internal/gitx/worktree.go:279-306`; `licenseFileMax`, `internal/sbom/license.go:67-69`; `moduleDirs`, `license.go:125-164` |
| A checkout reported gone while it is still on disk | the handle keeps its directory until the removal succeeded | `Worktree.Remove`, `internal/gitx/worktree.go:1325-1347` |
| A cut-short transcript taken for a finished review, commit, merge, or schedule | the read error is kept beside the exit code and fails whoever parses the answer: a review retries, the commit step refuses, the conflict step keeps the branch, and the suggester asks the next agent. A cancel or timeout, which breaks the same pipes on purpose, is checked first | `scanLines`, `internal/runner/exec.go:905-928`; `StreamErr`, `exec.go:135-140`; `runReviewAttempt`, `internal/runner/attempt.go:306-579`; `runCommitStep`, `internal/runner/commit.go:277-389`; `CommitNow`, `commit.go:66-143`; `Runner.runConflictAgent`, `internal/runner/conflict.go:251-338`; `Suggest`, `internal/runner/suggest.go:66-189` |
| A commit decided on an unread answer about what is staged | one function reads the index for the commit and the merge, and any exit other than staged or clean is an error | `nothingStaged`, `internal/gitx/status.go:219-234` |
| A local process or a rebinding page using the `web` listener | a loopback address only; a `Host` check before a random per-process token, compared in constant time; the token in a cookie named for the port or a bearer header, and never on the opener's command line, which gets an address that works once; JSON and a same-authority `Origin` on changes, cross-site fetches refused; bodies capped at 4 MiB and decoded strictly; a launch is argv through the flag parser, one at a time, replayed by `Idempotency-Key`. The page has a CSP and renders events as text, and the access log records the matched route, never the query. R10 has what the token allows | `webServer.api`, `cmd/gauntlet/web.go:461-517`; `allowedHost`, `web.go:519-549`; `authorized`, `web.go:600-608`; `spendOpenNonce`, `web.go:574-584`; `cookieName`, `web.go:572`; `webCrossSiteRefused`, `web.go:885-891`; `logWebRequest`, `web.go:434-459`; `readWebBody`, `cmd/gauntlet/web_api.go:34-47`; `decodeWebStrict`, `web_api.go:49-65`; `handleWebLaunch`, `web_api.go:622-641`; `buildWebArgv`, `cmd/gauntlet/web_argv.go:125-237`; `webComboBlocked`, `web_argv.go:362-480` |

Every high-impact threat on the B1 -> B2 path still rests on the embedded
containment rules (`internal/prompt/rules/`), which AGENTS.md treats as
security-relevant text. The sandbox backs their filesystem write restrictions;
reads, network operations, and actions inside writable roots depend on the
rules alone.

## Gaps (for sec-review; none fixed here)

1. **R2, unsigned update channel.** `checksums.txt` vouches only for itself. The
   provenance attestation a release publishes, one statement per entry in that
   file (`.github/workflows/release.yml`), is checked by a person running
   `gh attestation verify`, not by `update`. Checking it there needs a Sigstore
   verifier in the client, against the default of no new dependency; the
   alternative is to document the GitHub account as the trust anchor next to
   `make release` (`Makefile:1696`).
2. **R5, the `bunx` fallback for `dsh` fetches and executes** an npm package,
   also at probe time (`dshDefaultProvider`, `internal/agent/dsh.go:242-334`). Only an
   explicit `dsh` pin reaches it: auto-detection requires the launcher itself
   (`Installed`, `internal/agent/agent.go:391-421`). The version is exact
   (`DshNpmPackage`, `internal/agent/dsh.go:26-32`), install scripts are off, the
   release must be a day old, and the registry is npmjs.org, so what is left is
   trust in the publisher: nothing is checksummed or signed. The documentation
   should say plainly that naming `dsh` without the launcher does this.
3. **The disclosure process is minimal.** SECURITY.md names GitHub private
   vulnerability reporting and supports only the latest release. It names no
   owner, promises no response time, and documents no path from report to fix.
   Each needs an owner decision.
4. **R6, resource and budget enforcement.** Agents run in their own session
   without OS resource ceilings (`runProcOnce`, `internal/runner/exec.go:311-748`). The
   usage probe runs before each launch and fails open (`checkUsageLimit`,
   `internal/runner/usagelimit.go:43-92`). The runtime, token, and USD limits stop
   scheduling on elapsed time, reported usage, and estimated or unpriced cost;
   none reserves a balance across launches or enforces a provider quota. See
   B2, spend.
5. **Every agent gets the operator's whole environment**, less the names git
   reads a repository from. A scrubbed environment or a documented container
   setup would shrink R3. A design decision, not a bug.
6. **R9, bounded audit trail.** At run end `--keep-runs` moves older journals
   into an equally bounded quarantine and drops their index rows (`Prune`,
   `internal/journal/retain.go:32-67`). What falls out of the quarantine is unlinked
   and counted on stderr (`trimQuarantine`, `internal/journal/quarantine.go:180-231`).
   Order is by the start time in the run id: an open journal is kept, but a long
   run can already be outside the window when it closes. Set the bound for
   incident retention, or `0` to keep everything.
7. **Journals are confined by name, not by owner.** `ValidRunID`
   (`internal/journal/history.go:106-115`) and the walk (`streamJournals`,
   `internal/journal/index.go:918-976`) bound what a run can read and move, but nothing
   authenticates the state directory: a file planted in a real shard counts by
   its name. A protected `GAUNTLET_HOME` is a precondition the code cannot
   enforce.
8. **The developer build surface is outside the runtime model.** `make repro`
   copies the working tree under `$HOME/.cache/gauntlet` for the length of the
   build (`Makefile:1814-1859`). Members are what git does not ignore, so an
   untracked credentials file or key under a name `.gitignore` lacks is copied
   unscanned. No reviewed repository reaches this target, and the copies are
   removed on exit.
9. **The shipped inventory is a claim, not a signature.** `dist/sbom.json` is
   generated from the build information in the binaries (`FromBinary`,
   `internal/sbom/sbom.go:95-106`; `run`, `cmd/sbom/main.go:64-129`). It is no second
   control for R2: one publisher supplies both, and `Merge` only refuses binaries
   that disagree. Its hash is appended to `checksums.txt`
   (`Makefile:1724-1747`) and so attested, which binds it to the workflow, tag,
   and commit of the binaries; the updater reads neither. `dist/LICENSE` is in
   neither. The inventory is written to a temporary and renamed, so a symlink at
   the destination is replaced (`WriteStreamAtomic`,
   `internal/gauntlethome/gauntlethome.go:280-318`), while the shell redirects that
   write `checksums.txt` would follow one. Reaching either needs a compromised
   release workspace, the attacker R2 already assumes.
10. **The rollback copy is verified only against its neighbor.**
    `<binary>.previous` and its digest are written atomically, or the update is
    refused (`keepPrevious`, `internal/selfupdate/selfupdate.go:384-416`), and the
    [rollback recipe](CLI.md#updating) compares the two before the move. Whoever
    can replace the copy can replace the digest, so the check binds the copy to
    the update that wrote it, not to the publisher. Checking the copy against the
    published `checksums.txt` or the attestation would close that; it is new
    behavior and a decision. A rollback can also bring back vulnerabilities the
    current version fixed.
11. **R10, web listener residual risk.** The token does not expire or rotate, and
    the cookie is not `Secure`, since the origin is plain HTTP on loopback;
    stopping the server is the revocation ([docs/WEB.md](WEB.md)). Every route
    has the same authority: a token holder can launch, steer, preview, and
    subscribe, and the previews read any directory the user can
    (`buildWebConfig`, `cmd/gauntlet/web_config.go:78-246`). Event subscribers are
    capped at 1024, the next one refused with 429 before a stream starts
    (`maxWebEventSubscribers`, `cmd/gauntlet/web_run.go:127-131`;
    `handleWebCurrentEvents`, `web_run.go:384-455`); one that falls behind loses output
    frames first and is then cut off to reconnect, so it costs its own stream and
    not the run (`send`, `web_run.go:356-377`). Other API calls have no rate limit.
    Stopping the server waits 30 seconds for a launched run, then exits with the
    run cut off and its journal possibly incomplete (`waitForRunEnd`,
    `cmd/gauntlet/web.go:551-570`). Event text reaches the browser without `Display`:
    `textContent` keeps it from being markup but shows bidi formatting
    characters. Token rotation or expiry is the first of these to decide.

## Abuse cases

The tool has one authenticated user, the operator, so the hostile actor is the
author of the reviewed repository:

- **Scope laundering through a wrapper.** A CI wrapper builds `--paths` from a
  changed-file list, so a file name carrying prose, a backtick, or a marker
  arrives as flag text and lands in the prompt. Such an entry is refused by name
  at the flag (`PathEntrySafe`, `internal/prompt/compose.go:210-225`), and the prompt
  counts what it left out (`pathsNote`, `compose.go:287-327`). The scope itself is
  prompt text: nothing stops an agent that ignores it.
- **Steering the fix fleet.** A `sec-review.md` planted in the tree replaces the
  bundled review of that name; discovery warns and obeys (`addProjectPrompts`,
  `internal/prompt/discover.go:187-212`). Its body reaches an agent whose permission
  prompts are off. Path: `Discover`, `Compose`, `BuildCmd`, `runProcOnce`.
- **Exfiltration by push.** Repository instructions steer an agent into putting
  sensitive content in a change. With `--commit --push` the CLI pushes it after
  checking for uncommitted tracked files and attribution (`settleCommit`,
  `internal/runner/commit.go:251-275`; `pushAfterCommit`, `commit.go:145-171`), which looks
  at no content. The agent runs as the user and can also publish directly,
  whatever the prompt says.
- **A commit taken as consent.** `--jobs` on a dirty tree offers to have an agent
  commit it first (`commitFirst`, `cmd/gauntlet/main.go:1610-1638`). `--yes` or `--yolo`
  accepts that, so a script carrying either has approved an agent-written commit
  of whatever is in the tree (`confirmCommit`, `main.go:1653-1664`).
- **Suggestion gaming.** A planted description primes `RELEVANT:` output and
  steers which reviews run. Answers are held to reviews that were discovered,
  the attacker's own included, and to three passes each, repeated names adding
  nothing (`ParseSuggestions`, `internal/prompt/compose.go:577-635`), which bounds the
  cost too.
- **`Signals:` steering.** The same outcome without an agent: a planted
  `Signals:` line that matches the tree adds its review to the automatic pick
  (`signalsFromBody`, `internal/prompt/prompt.go:267-305`; `matchDeclared`,
  `internal/evidence/suggest.go:1381-1406`). Kinds, characters, count, and length are
  bounded.
- **Conflict-step write.** After a merge conflict an agent edits the conflicted
  files in a scratch checkout, and the CLI commits and merges when no markers are
  left and the agent moved neither the commit nor the branch (`resolveConflict`,
  `internal/runner/conflict.go:31-108`; `resolveAndVerifyConflict`, `conflict.go:195-225`).
  Whether the resolution is right is not checked.
- **Tool-output laundering.** Repository text a tool returns can look like a
  report. Recognized tool and user objects are excluded before the tail is parsed
  (`isStatusRecord`, `internal/streamjson/streamjson.go:430-442`; `Parse`,
  `streamjson.go:236-265`). Unmarked output, or an assistant repeating the text,
  is not told apart.
- **Rollback, digest and all.** Whoever can write the install directory plants
  `<binary>.previous` together with `<binary>.previous.sha256`, and the
  [rollback recipe](CLI.md#updating) installs the copy, because its check
  compares the two. The copy alone fails that check. Without any attacker, a
  rollback undoes a fix the last update brought.
- **Evidence eviction.** A same-user agent can write `<id>.jsonl` files into the
  state tree. `Prune` orders by the time in the id, so fabricated names push real
  runs out of the newest 200 (`newestFirstN`, `internal/journal/index.go:840-854`;
  `pruneLocked`, `internal/journal/retain.go:98-177`). They cannot make it touch a
  file outside real shard directories or without a valid run id.
- **Slug collision across reviews.** A lane branch, a checkout, and a scratch
  directory are named from the review's slug (`BranchSlug`,
  `internal/gitx/worktree.go:1562-1582`). It keeps letters and digits of any script,
  NFC-composed: an ASCII-only slug gave unrelated reviews one branch, and their
  work each other's name. Names that differ only in punctuation still share a
  slug; run, loop, and lane come from the tag before it (`LaneBranch`,
  `internal/gitx/branch.go:147-149`).
- **Web token as operator equivalence.** A process that reads the token from the
  printed URL, the `--json` line, or terminal scrollback can launch with
  `--yolo`, `--no-sandbox`, `--sandbox-write`, or `--push`, and steer the run. The
  launch form also takes `--agent-cmd`, `--bin`, `--usage-cmd`, and `--log`
  (`buildWebArgv`, `cmd/gauntlet/web_argv.go:125-237`), so the token is arbitrary
  command execution as the user. Path: read the token, then
  `POST /api/v1/runs` (`handleWebLaunch`, `cmd/gauntlet/web_api.go:622-641`).
- **A "dry run" that launches an agent.** `POST /api/v1/runs/dry-run` with
  `--suggest --suggest-agent <agent>` starts that agent and spends a model call
  (`handleWebDryRun`, `cmd/gauntlet/web_api.go:373-458`). The agent need not be
  installed: the body's `agentCmds` can define it. The definitions end with
  the request (`agent.SetOverrides`, `internal/agent/overrides.go:55-61`); the launch is not undone.
- **Previews that read any tree.** With the token, `/api/v1/config` and
  `/api/v1/config/prompt` accept any `dir` and `prompt_dir` and return the
  discovered reviews and a composed prompt, and the suggest preview scans the
  tree (`buildWebConfig`, `cmd/gauntlet/web_config.go:78-246`;
  `handleWebPromptPreview`, `cmd/gauntlet/web_api.go:190-287`;
  `handleWebSuggestPreview`, `web_api.go:302-346`). A launch could read the same; the
  form only makes it look narrower. The scan stops at 100,000 files, and a
  prompt preview refuses what the flag parser would, so it shows only prompts a
  run could send.

## Document status

- **SECURITY.md** names GitHub private vulnerability reporting and the
  supported-versions policy, latest release only, matching
  [CONTRIBUTING.md](../CONTRIBUTING.md#supported-versions). It names no owner
  and promises no response time.
- **The README trust model** names the controls ranked here: sandboxed writes,
  disabled permission prompts, `O_NOFOLLOW` prompt reads, a `PATH` without
  relative entries, git's fixed settings and the ignored signing program,
  display sanitization, and the lock with its in-process registry.
- **Incident response.** The journal supports reconstructing a run, not a
  security audit. Agent output and live usage are left out (`recordEvents`,
  `cmd/gauntlet/main.go:1183-1213`; `Droppable`, `internal/runner/event.go:336-348`), writes
  are buffered, and write failures are reported when it closes (`Close`,
  `internal/journal/journal.go:789-848`). `--keep-runs` evicts the oldest runs at every
  exit, 200 kept by default. It authenticates no agent claim, records no child
  action of its own, and a same-user agent can alter it. A row whose journal is
  gone is reported as such, not as repairable (`unmatchedRuns`,
  `cmd/gauntlet/doctor.go:437-448`). The web server prints one line per completed
  request: method, matched route, status, milliseconds, never the raw path or
  query (`logWebRequest`, `cmd/gauntlet/web.go:434-459`).
- **Restore.** The drill in [docs/RUNS.md](RUNS.md#backup-and-restore) is run by
  the suite against an archive the documented backup wrote, twice into one
  directory, and the restored `history` counts must match the original
  (`TestRestoreRecipeReadsBackAnArchiveTheBackupRecipeWrote`,
  `cmd/gauntlet/restorerecipe_test.go:156-269`). An archive taken off the machine is
  only as protected as where it is copied to.
