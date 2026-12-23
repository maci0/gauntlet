// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

// semanticTerms is generated from the review prompts' own subject
// matter: per bundled review, the keywords and natural requests a
// person would type to find it. Regenerate by re-deriving entries
// from prompts/*.md; TestSemanticTermsCoverBundledReviews fails
// when a bundled review has no entry.
var semanticTerms = map[string]semanticEntry{
	"a11y": {
		Keywords: []string{"accessibility", "a11y", "wcag", "keyboard", "screen-reader", "aria", "contrast", "focus", "alt-text", "motor", "zoom", "reduced-motion"},
		Phrases:  []string{"make this app usable with keyboard only, no mouse", "screen reader announces unlabeled buttons and controls wrong", "fix color contrast to pass wcag 2.2 aa", "images missing alt text and icons have no accessible name", "visible focus indicator missing or focus order is illogical", "make the ui work at 200% zoom and small screen widths", "animation and flashing ignore prefers-reduced-motion", "forms inaccessible: labels, errors and required fields not announced"},
		Layman:   "Checks whether people using keyboards, screen readers, zoom, or other assistive tools can actually use every part of the interface.",
	},
	"agentrules": {
		Keywords: []string{"claude.md", "agents.md", "cursorrules", "copilot-instructions", "agent-rules", "ai-instructions", "stale-commands", "token-cost", "secrets", "memory-files"},
		Phrases:  []string{"check claude.md and agents.md instructions are still accurate", "our ai agent rules file is too long and wastes tokens every session", "stale build commands and wrong file paths in agents.md", "are our cursorrules and copilot instructions safe up to date and not contradictory", "agent instructions tell the ai to run unsafe destructive commands", "trim redundant ai coding instructions duplicated across rule files", "rule files contain secrets credentials or internal urls"},
		Layman:   "Checks the instruction files fed to AI coding assistants so their commands are current, concise, safe, and not misleading.",
	},
	"animation": {
		Keywords: []string{"animation", "skeletal", "sprite", "flipbook", "animator", "gltf", "root-motion", "hitbox", "framerate", "state-machine", "blending", "locomotion"},
		Phrases:  []string{"attack hit window changes depending on frame rate", "animation events or notifies lost doubled or left open when interrupted", "gameplay timing breaks when animation is paused culled or runs headless", "character root motion and foot sliding during locomotion", "animator state machine retriggers or plays the wrong clip after interruption", "sprite flipbook animation advances at render frame rate instead of game tick", "blend crossfade and layer masks snap or break the pose", "rig and clip data invalid but loads silently"},
		Layman:   "Checks that character and sprite animations stay in sync with gameplay timing at any frame rate, even when paused, interrupted, or running on a server.",
	},
	"api": {
		Keywords: []string{"api", "rest", "graphql", "grpc", "openapi", "endpoint", "versioning", "pagination", "status-codes", "websocket", "rpc"},
		Phrases:  []string{"review our rest api endpoints for consistency and correct http methods", "graphql schema and grpc service design breaking changes", "api error responses and status codes inconsistent across endpoints", "add pagination and fix request response shapes on list endpoints", "api versioning deprecated endpoints and backwards compatibility", "openapi documentation does not match what the api actually returns", "missing rate limiting headers validation and idempotency keys on api", "check api auth schemes pagination and caching headers are consistent"},
		Layman:   "Checks that your app's external API endpoints are consistent, documented, versioned sensibly, and return predictable errors and data.",
	},
	"arch": {
		Keywords: []string{"architecture", "modules", "layering", "circular-dependencies", "coupling", "dependency-direction", "folder-structure", "boundaries", "colocation", "god-module"},
		Phrases:  []string{"codebase folder structure is hard to navigate and find entry points", "circular dependencies and imports going the wrong direction between modules", "module boundaries and layering are messy business logic in handlers", "where should new code go project organization and file placement", "one god module does too much and everything depends on it", "features scattered across unrelated modules and types far from where they are used", "adding a feature means touching lots of unrelated files scaling structure", "check package organisation naming conventions and public exports between modules"},
		Layman:   "Checks how the project's folders and modules are organised and whether they depend on each other in a sensible, easy-to-navigate way.",
	},
	"assetpipe": {
		Keywords: []string{"asset-pipeline", "exporter", "importer", "gltf", "validator", "textures", "sprite-sheet", "atlas", "provenance", "licenses", "hot-reload", "color-space"},
		Phrases:  []string{"game assets load wrong orientation axis color space or scale after export", "validate models textures and fonts with one checker before shipping", "missing asset crashes the game or silently shows a fallback", "where did this shipped texture model or sound come from and is it licensed", "asset update or hot reload exposes a mix of old and new files", "exporter and loader disagree axes handedness units or v flipping", "reproduce game asset exports and prove shipped files match sources", "declarations manifests and references to assets broken or case mismatch"},
		Layman:   "Checks the path game assets take from authoring files to what the game loads, catching wrong conversions, missing files, and unlicensed or untraceable content.",
	},
	"authz": {
		Keywords: []string{"authorization", "authz", "idor", "permissions", "roles", "multi-tenancy", "tenant", "privilege-escalation", "ownership", "admin-routes", "access-control"},
		Phrases:  []string{"users can access or edit other users objects by guessing ids idor", "admin routes are unprotected if you know the url", "customer data leaking between tenants in a multi-tenant app", "privilege escalation users can change their own role or permissions", "check every endpoint actually verifies ownership not just login", "bulk export search and download endpoints bypass permission checks", "mass assignment lets request set owner role tenant or is_admin fields", "authorization checks inconsistent duplicate api routes different rules"},
		Layman:   "Checks that logged-in users can only reach the data and actions their role and ownership actually allow, never another user's or tenant's.",
	},
	"bench": {
		Keywords: []string{"benchmark", "benchmarking", "speed test", "performance test", "regression gate", "percentile", "baseline", "noise floor", "warmup", "interleaved rounds", "a/a test", "workload", "speedup proof", "flaky benchmark"},
		Phrases:  []string{"my benchmark says it is faster but can I trust the result", "benchmark gate passes even though the code got slower", "benchmark fails even though nothing changed", "is this speedup real or just noise", "how do I compare two builds fairly with benchmarks", "benchmark results change every run and flip pass fail", "prove an optimization did not change the output", "benchmark never actually runs the real workload", "my performance test is flaky on CI"},
		Layman:   "Checks whether speed measurements and performance gates can be trusted to catch real slowdowns instead of passing regressions or failing unchanged code.",
	},
	"build": {
		Keywords: []string{"build", "reproducible build", "hermetic build", "pinned toolchain", "deterministic", "lockfile", "build artifact", "timestamp", "source_date_epoch", "rebuild", "toolchain version", "supply chain", "hardening flags", "build script"},
		Phrases:  []string{"same source code builds a different binary every time", "build is not reproducible between machines", "toolchain version is not pinned and builds drift", "build produces different output depending on the path or time", "lockfile is ignored during install and versions drift", "timestamps and hostnames leak into the build artifact", "stale artifact shipped because the build did not rebuild changed files", "build script hides failures and reports success on partial failure", "downloaded build tools are not verified with checksums"},
		Layman:   "Checks whether builds reliably produce the same correct artifact from the same source, with a pinned toolchain and no leaked timestamps, paths, or local machine state.",
	},
	"buildspeed": {
		Keywords: []string{"slow compile", "compile time", "build time", "edit loop", "default target", "test binary", "incremental compile", "optimized build", "debug build", "link time", "compile cost", "warm cache", "cold build"},
		Phrases:  []string{"build is slow and every edit takes minutes to compile", "compiling takes too long even for a one line change", "why does a plain build compile test and benchmark binaries nobody uses", "edit loop waits for an optimized compile that is several times slower", "benchmark ran in an unoptimized debug build so the numbers are wrong", "test binaries cost more to compile and link than the tests themselves take to run", "compile cost keeps creeping up and nobody notices", "a single huge file makes the optimized compile very slow"},
		Layman:   "Checks why compiling and checking a small change takes so long, including slow default builds, wrong build modes, and oversized test binaries.",
	},
	"cache": {
		Keywords: []string{"cache", "caching", "stale cache", "invalidation", "cache key", "ttl", "eviction", "stampede", "memoization", "cross tenant leak", "cache coherence", "singleflight", "negative caching"},
		Phrases:  []string{"app shows old stale data after an update because the cache was not invalidated", "one user's cached data is being shown to another user", "cache expires and every request hits the database at once in a stampede", "cache grows without bound and uses more and more memory", "updated price or permission does not show up until the cache expires", "deleted or missing items are cached forever and never retried", "different servers give different answers because of in process caches", "cache key collisions return the wrong cached value"},
		Layman:   "Checks whether caches can serve wrong or other people's data, pile up stale entries, or overwhelm the backend when popular entries expire.",
	},
	"cispeed": {
		Keywords: []string{"ci pipeline", "ci speed", "pre-push hook", "pipeline duration", "test sharding", "parallel tests", "critical path", "path filter", "silent skip", "cache hit rate", "runner queue", "reused results", "gate time"},
		Phrases:  []string{"CI pipeline takes forever and pre-push checks are slow", "tests run one at a time instead of in parallel shards", "make the CI gate faster without skipping checks silently", "same commit is fully checked twice on push and pull request", "path filters skip tests that a change actually affects", "a test is silently skipped and the gate still passes", "jobs wait in a queue for one shared runner", "cache never hits in CI so builds always start cold", "which step is holding up the whole pipeline"},
		Layman:   "Checks why pre-push and CI gates take so long and whether any shortcut like skipping, splitting, or reusing work could let a broken change pass.",
	},
	"cli": {
		Keywords: []string{"cli", "command line", "exit code", "stdout", "stderr", "piping", "help text", "flags", "subcommands", "json output", "shell completion", "dry run", "tty", "clispec"},
		Phrases:  []string{"cli returns the wrong exit code so scripts think it succeeded", "error messages go to stdout and mix with real output when piped", "help text is missing examples and unclear", "flags are inconsistent between subcommands", "command hangs waiting for input when run in a script without a terminal", "no json output option for parsing cli results", "destructive command has no dry run or confirmation bypass flag", "cli behaves differently when piped than in a terminal", "add shell tab completion for my command line tool"},
		Layman:   "Checks whether a command line tool behaves consistently for people and scripts, including help, flags, exit codes, and clean separation of output and errors.",
	},
	"code": {
		Keywords: []string{"code quality", "maintainability", "naming", "duplication", "dead code", "refactoring", "type safety", "casts", "assertions", "magic values", "long function", "unused imports", "logic bug", "off by one"},
		Phrases:  []string{"code is hard to read and maintain names are inconsistent", "same logic is copied in several places and the copies have drifted apart", "long messy function is hard to follow and refactor", "unsafe type casts and any types hide bugs", "find obvious logic bugs like swapped arguments or inverted conditions", "unused imports and dead code clutter the file", "magic numbers make the code unclear", "simplify this tangled nested code without changing behavior"},
		Layman:   "Checks everyday code quality inside files, including confusing names, drifted duplication, unsafe type tricks, missing safeguards, and logic errors you can prove from the code.",
	},
	"compat": {
		Keywords: []string{"cross-platform", "portability", "windows", "macos", "linux", "path separators", "bashisms", "crlf", "endianness", "musl", "glibc", "case sensitivity", "line endings", "word size"},
		Phrases:  []string{"works on my mac but breaks on windows", "hardcoded path separators and /tmp assumptions", "bashisms in sh scripts failing on macos and linux", "claimed windows linux macos support but ci only tests one platform", "glibc code breaking on alpine musl targets", "crlf windows line endings breaking scripts and parsers", "endianness and 64-bit word size assumptions in binary files", "code assumes case-sensitive filesystem or home directory paths"},
		Layman:   "Checks that code claiming to run on several operating systems does not secretly assume one machine's paths, shell, text format, or processor quirks.",
	},
	"concurrency": {
		Keywords: []string{"race conditions", "deadlocks", "goroutines", "threads", "async await", "mutex locks", "data corruption", "thread safety", "toctou", "channels", "backpressure", "race detector", "shared mutable state", "livelocks"},
		Phrases:  []string{"intermittent data corruption under load from shared state", "deadlock from locks acquired in different orders", "race condition where check then act is not atomic", "goroutines or threads accessing the same map unsafely", "blocking calls and missing await in async code", "background threads never shut down or joined properly", "unbounded queue with producers outpacing consumers", "flaky tests that pass by timing sleeps instead of sync"},
		Layman:   "Looks for hidden bugs where several parts of a program running at once trample shared data, freeze each other, or corrupt results only under load.",
	},
	"config": {
		Keywords: []string{"configuration", "environment variables", "env vars", "dotenv", "config precedence", "validation", "fail-fast", "secrets", "defaults", "feature flags", "twelve-factor", "configuration drift", "settings", "misconfiguration"},
		Phrases:  []string{"which config wins env var file or default", "app starts silently with wrong defaults when config is missing", "api keys and passwords hardcoded or in committed config files", "debug mode and permissive settings enabled in production by default", "required settings not validated at startup", "stale undocumented feature flags never cleaned up", "typo in a config key silently ignored", "same setting defined differently in code files and deployment scripts"},
		Layman:   "Checks how settings, secrets, and environment choices are loaded and validated so bad or missing values fail loudly instead of causing surprises in production.",
	},
	"container": {
		Keywords: []string{"kubernetes", "k8s", "container", "probes", "liveness readiness", "graceful shutdown", "sigterm prestop", "security context", "runasnonroot", "resource requests limits", "helm kustomize", "poddisruptionbudget", "servicemonitor", "image tags"},
		Phrases:  []string{"pods getting traffic before the app is ready causing 502s", "rolling deployments drop in-flight requests without graceful shutdown", "kubernetes manifests missing liveness and readiness probes", "containers running as root with no security context hardening", "no cpu or memory requests so pods get oomkilled or evicted", "secrets passed inline in deployment instead of a secret reference", "metrics endpoint exists but no servicemonitor to scrape it", "node drain takes down all replicas at once without a disruption budget"},
		Layman:   "Checks whether Kubernetes workloads start, report health, shut down cleanly, and run with safe resource and security settings instead of dropping requests or destabilising nodes.",
	},
	"db": {
		Keywords: []string{"database", "schema design", "migrations", "indexes", "sql queries", "constraints", "data integrity", "transactions", "n+1 queries", "connection pooling", "foreign keys", "orm", "normalization", "slow queries"},
		Phrases:  []string{"slow queries scanning whole tables without indexes", "schema changes that cannot be rolled back safely", "missing constraints letting orphaned or duplicate records in", "n+1 queries loading related rows one by one", "delete or update with no where clause rewriting everything", "optimistic locking version column missing for lost updates", "connection pool exhaustion and transactions held open too long", "dates stored as varchar and enums as free text columns"},
		Layman:   "Audits the database design, queries, and migrations so data stays correct and lookups stay fast as tables grow.",
	},
	"ddd": {
		Keywords: []string{"domain-driven design", "bounded contexts", "aggregates", "ubiquitous language", "domain events", "invariants", "value objects", "entities", "repositories", "anti-corruption layer", "business rules", "aggregate roots", "context map", "domain services"},
		Phrases:  []string{"same word means different things in different parts of the system", "business invariants bypassed through setters or background jobs", "aggregate boundaries grouped by database convenience not consistency", "one global model forced across contexts with different meanings", "domain services deciding pricing instead of the entity that owns it", "events describing technical writes instead of business facts", "primitive strings used where value objects would prevent confusion", "external legacy model leaking in without translation at the boundary"},
		Layman:   "Checks that the code's concepts, boundaries, and rules match the real business language and cannot be bypassed to create invalid states.",
	},
	"deps": {
		Keywords: []string{"dependencies", "supply chain", "vulnerabilities cves", "unused packages", "outdated packages", "lockfile", "licenses", "sbom", "pinning versions", "transitive dependencies", "typosquatting", "unmaintained", "bloat", "duplicate packages"},
		Phrases:  []string{"unused packages still installed from the manifest", "known cves in third-party libraries we ship", "huge library pulled in for one small function", "two http clients or date libraries solving the same problem", "unpinned versions floating without a committed lockfile", "dependency licenses incompatible with our project license", "abandoned packages with no releases in over a year", "new dependency added without justification over writing our own"},
		Layman:   "Inventories every outside library to flag unused, outdated, duplicated, heavy, legally awkward, or vulnerable ones that add risk without earning their place.",
	},
	"design": {
		Keywords: []string{"tradeoffs", "alternatives", "data modeling", "scalability", "over-design", "under-design", "premature optimization", "premature generalization", "technology selection", "consistency model", "state management", "abstraction", "reversible decisions"},
		Phrases:  []string{"check our design tradeoffs and alternatives", "is this data model the right shape for our domain", "did we pick the right storage and transport technology for our workload", "is this over-designed or prematurely generalized", "will this design scale as data and traffic grow", "check whether our consistency model fits our requirements", "should we keep this irreversible design decision or revisit it", "compare simpler alternatives to our current approach", "review abstraction, state and lifecycle design choices", "technical debt from deferred design showstoppers"},
		Layman:   "Checks whether major technical choices like data models, storage, and consistency approach still fit the problem, scale, and simpler alternatives.",
	},
	"doc": {
		Keywords: []string{"documentation", "comments", "docstrings", "stale docs", "outdated docs", "misleading comments", "readme", "accuracy", "missing documentation", "verbose wording", "onboarding docs", "terminology consistency"},
		Phrases:  []string{"check if our docs and comments match the code", "are our readmes outdated or contradicting the code", "find misleading comments and stale docstrings", "our documentation is too verbose, can it say the same thing in fewer words", "public apis are missing docstrings and explanations", "docs reference removed features and old behavior", "inconsistent terminology and formatting across docs", "new contributors can't find setup and prerequisites explained"},
		Layman:   "Checks whether documentation and code comments accurately describe current code without being stale, misleading, duplicated, or unnecessarily wordy.",
	},
	"dr": {
		Keywords: []string{"backup", "restore", "disaster recovery", "rpo", "rto", "durability", "fsync", "replication", "failover", "runbook", "pitr", "rollback", "retention"},
		Phrases:  []string{"is our data actually backed up and restorable", "has anyone ever proven a restore works", "what happens if we lose our database or bucket", "check backup coverage for queues, files and indexes", "how much data and time would disaster recovery cost us, rpo and rto", "are backups in the same region or deletable by the same credential", "can we roll back a bad deploy without losing data", "writes are acknowledged before they are durable on disk"},
		Layman:   "Checks whether important data is backed up somewhere safe and whether a restore or rollback has actually been proven to work in time.",
	},
	"dst": {
		Keywords: []string{"deterministic simulation", "replay", "seed", "reproducibility", "nondeterminism", "fault injection", "seeded rng", "virtual clock", "invariant checking", "simulation harness", "byte-for-byte", "dst"},
		Phrases:  []string{"can one seed replay the whole run byte for byte", "make our tests deterministic with a single seed", "replace wall clock and random calls with an injected clock and rng", "inject disk and network faults reproducibly in simulation", "find hidden nondeterminism like hash order and os entropy", "run long simulated soak tests with many seeds", "check if our system can be deterministically simulated like foundationdb", "failing simulated runs cannot be replayed from their seed"},
		Layman:   "Checks whether a run can be replayed exactly from one seed by controlling time, randomness, I/O and scheduling instead of letting them vary.",
	},
	"dx": {
		Keywords: []string{"developer experience", "onboarding", "bootstrap", "setup", "clean clone", "local testing", "single test", "ci parity", "contributor path", "makefile", "devcontainer", "version files", "dx"},
		Phrases:  []string{"new contributor setup takes too long from clone to passing tests", "why does setup fail on a clean machine", "how do i run just one test quickly", "local checks pass but ci fails, what's different", "documented setup commands don't actually work", "our makefile targets are broken or undiscoverable", "contributing guide is stale and hard to follow", "undeclared dependencies are only discovered when setup fails"},
		Layman:   "Checks how painful it is for a new contributor to clone the repo, get it set up, run one test, and pass the same checks as CI.",
	},
	"error": {
		Keywords: []string{"error handling", "silent failures", "swallowed errors", "exception handling", "error propagation", "retries", "backoff", "timeouts", "cancellation", "resource cleanup", "input validation", "graceful degradation", "circuit breaker"},
		Phrases:  []string{"errors are being swallowed silently and data is lost", "our app hangs forever on external calls with no timeout", "failed operations leave files and connections unclosed", "add retries with backoff for transient failures", "error messages don't say what operation or input failed", "one component failure crashes the whole process", "check error propagation and lost error context", "validation happens after side effects have already happened"},
		Layman:   "Checks how code handles failures so errors are not swallowed, resources are cleaned up, and one failure does not silently lose data or crash everything.",
	},
	"functionality": {
		Keywords: []string{"feature completeness", "behavioral correctness", "intended behavior", "actual behavior", "edge cases", "stubs", "todo", "broken flows", "contract mismatch", "wrong output", "reproduction", "missing features", "end-to-end flows"},
		Phrases:  []string{"does the software actually do what the docs promise", "documented features are missing or only half implemented", "this flag does nothing even though it is documented", "output is wrong for valid inputs, compare expected vs actual", "features work alone but break in end-to-end workflows", "check edge cases like empty, large and malformed inputs", "behavior contradicts readme, help text or tests", "find stubs and todo placeholders that should be working features"},
		Layman:   "Checks whether the software actually does what its docs, help text, and tests say it should, including edge cases and complete workflows.",
	},
	"fuzz": {
		Keywords: []string{"fuzzing", "fuzzer", "malformed input", "untrusted input", "parser crashes", "corpus", "sanitizers", "libfuzzer", "deserialization", "crash artifacts", "continuous fuzzing", "redos"},
		Phrases:  []string{"check which of our parsers and endpoints have no fuzz tests", "find untrusted input surfaces that could crash on malformed data", "our JSON and XML parsers need fuzz harnesses, where do we start", "add fuzz targets for file upload and deserialization code", "are our fuzz tests running in CI with sanitizers", "help fuzz our API against garbage and truncated inputs", "we have a fuzzer but no corpus or crash triage, review it", "check for redos and stack overflow from deeply nested input"},
		Layman:   "This review checks whether code that takes outside data — parsers, APIs and file readers — is automatically bombarded with broken inputs to prove it won't crash.",
	},
	"gamearch": {
		Keywords: []string{"game architecture", "save games", "save slots", "mod loading", "headless playtest", "per-player state", "dedicated server", "game rules", "content loading", "save version", "multiplayer", "playtest"},
		Phrases:  []string{"check that our game rules are separate from drawing code", "our save files break when we update the game, review save versioning", "second player sees the first player's state, check per-player state", "mods crash the game or leave effects behind after disabling", "review how our game saves, loads content and handles mods", "we have no headless playtests, how do we test gameplay without a window", "new game starts with leftover state from the last run", "dedicated server needs a window and audio to start"},
		Layman:   "This review checks how a game is put together — keeping rules separate from graphics, saving progress safely, and loading content and mods without leaking state between runs or players.",
	},
	"gameloop": {
		Keywords: []string{"game loop", "frame rate", "delta time", "fixed timestep", "frame pacing", "catch-up", "vsync", "spiral of death", "input timing", "pause timers", "accumulator", "frame cap"},
		Phrases:  []string{"game runs faster on a 144Hz monitor than at 60fps", "fix our fixed timestep accumulator and catch-up loop", "slow frame makes the game snowball and freeze", "player jump input is lost or fires twice with a fixed step", "pause menu open but game timers keep running", "game spins a CPU core when idle or minimized", "delta time causes tunneling after a hitch or tab switch", "cap our frame rate properly without adding input lag"},
		Layman:   "This review checks the main loop that advances game time so speed stays the same at any frame rate, taps aren't lost, and pausing or minimizing doesn't make timers jump or waste CPU.",
	},
	"gfxassets": {
		Keywords: []string{"textures", "mipmaps", "texture compression", "gpu memory", "model loader limits", "mesh reduction", "anisotropy", "texture streaming", "glyph cache", "font rasterization", "bc7", "astc", "loading hitches"},
		Phrases:  []string{"our textures use too much GPU memory, check formats and mipmaps", "uncompressed PNG textures wasting memory vs BC7 ASTC", "models from mods load without limits and crash on huge files", "loading or saving files causes frame stutters during play", "distance textures look blurry or bleed at small mip levels", "font glyphs rasterized every frame instead of cached", "textures streaming in blurry or popping during play", "check mesh reduction triangle budgets in our asset tools"},
		Layman:   "This review checks how textures, models and fonts are loaded and kept in memory, and whether reading or writing files during play causes stutters.",
	},
	"gitops": {
		Keywords: []string{"gitops", "argo cd", "flux", "kubernetes delivery", "sync drift", "prune", "selfheal", "sops", "sealed secrets", "external secrets", "image automation", "targetrevision", "helmrelease", "kustomization"},
		Phrases:  []string{"review our Argo CD apps for floating HEAD refs in production", "Flux prune is off so deleted manifests stay in the cluster", "secrets are plaintext in our GitOps repo, check SOPS setup", "Argo keeps reverting my kubectl hotfix edits unexpectedly", "how do environments promote from staging to production in GitOps", "ApplicationSet change could mass delete production apps", "check Flux HelmRelease and Kustomization pinning and ordering", "drift detection fighting HPA autoscaling in our cluster"},
		Layman:   "This review checks the Git-based delivery setup that pushes Kubernetes changes to clusters, including pinning, sync and drift handling, and how secrets are delivered safely.",
	},
	"gpubench": {
		Keywords: []string{"gpu benchmarking", "gpu timing", "pinned clocks", "clock level", "a/a runs", "noise floor", "timestamp queries", "hardware counters", "gpu profiling", "regression gate", "false pass", "counter calibration", "gpu measurements"},
		Phrases:  []string{"our GPU benchmark passes a real regression, clocks not pinned", "GPU timing numbers change run to run, check A/A noise floor", "we gate on frame time but call it GPU time", "calibrate hardware counters before using them in a verdict", "benchmark results from a different GPU driver being compared", "other programs on the GPU pollute our benchmark results", "inconclusive GPU benchmark exits as pass in CI", "check if our GPU timestamps and baselines are trustworthy"},
		Layman:   "This review checks whether GPU speed numbers are trustworthy — same pinned clocks, same device, and noise checks — so a benchmark gate doesn't pass a real slowdown or fail a fair change.",
	},
	"gpuperf": {
		Keywords: []string{"gpu performance", "compute kernels", "coalescing", "device memory", "render passes", "shaders", "fragment shader", "draw calls", "uploads", "staging buffer", "overdraw", "full-screen pass", "shader registers", "divergence", "occupancy", "pixels shaded", "command buffers"},
		Phrases:  []string{"GPU compute kernels stall on memory transfers", "optimize our render passes per frame, GPU work is wasted", "full-screen post process shades pixels it throws away", "buffers rebuilt and uploaded to the GPU every frame", "shader register pressure and divergence making frames slow", "we sped up a shader but the picture changed slightly", "too many submits and staging buffers per frame", "skinned meshes uploaded per vertex instead of shader blending", "frames between physics steps redraw everything unchanged"},
		Layman:   "This review finds wasted work in GPU rendering, compute kernels and transfers while preserving the output.",
	},
	"helm": {
		Keywords: []string{"helm", "chart", "values", "chart.yaml", "templates", "hooks", "crds", "subcharts", "schema", "checksum", "kubeversion", "library chart", "nindent"},
		Phrases:  []string{"check my helm chart templates and values for upgrade-breaking bugs", "review helm hooks and CRD lifecycle before release", "find helm values that render wrong or are never used", "does my helm chart behave differently under helm template versus helm install in gitops", "check chart.yaml dependencies and chart.lock version pinning", "helm chart selector labels might brick upgrades when the version changes", "audit notes and readme values table drift in our chart", "review helm chart for retyping bugs like image tags rendering as floats"},
		Layman:   "Checks Helm charts for template mistakes, unsafe default values, hook and CRD problems that could break installs or upgrades.",
	},
	"hotpath": {
		Keywords: []string{"frame loop", "per-pixel", "rasterizer", "culling", "hoisting", "invariant", "memoization", "per-frame", "skip", "approximation", "inlining", "physics", "particle", "audio callback"},
		Phrases:  []string{"make this per-pixel loop do less work per frame without changing output", "find expensive work in my game loop that runs every frame", "our rasterizer recomputes the same values for every pixel", "optimize the physics simulation step that runs per item", "check for wasted work before culling in the hot loop", "reduce allocations and copies inside the per-frame rendering loop", "cache results across frames in a hot loop safely", "use cheaper approximations or lookup tables for costly functions in the pixel loop"},
		Layman:   "Looks for wasted work in code that runs every frame or for every pixel, so games and renderers can do less work without changing what they draw.",
	},
	"i18n": {
		Keywords: []string{"i18n", "localization", "translation", "locale", "rtl", "hardcoded strings", "pluralization", "timezone", "currency formatting", "date formatting", "cjk", "collation", "gettext"},
		Phrases:  []string{"check for hardcoded strings that should be translated", "does our app break with longer German text or Arabic RTL layout", "are dates, numbers and currency formatted correctly for each locale", "find pluralization and translation string concatenation bugs", "validation rejecting names, addresses or phone numbers from other countries", "audit translation files for missing or stale strings", "check sorting and search handling accents and Turkish characters", "support multiple languages, locales and scripts without breaking the UI"},
		Layman:   "Checks whether an app works properly in other languages and countries, including translations, date and money formats, right-to-left layouts, and international names and addresses.",
	},
	"idempotency": {
		Keywords: []string{"idempotency", "retry", "deduplication", "idempotency key", "webhook replay", "at-least-once", "double charge", "duplicate payment", "migration rerun", "cron jobs", "setup scripts", "crash recovery", "dedup"},
		Phrases:  []string{"what happens if this payment request is retried and charged twice", "make webhook handling safe when the same event arrives twice", "check jobs and crons for duplicate work when runs overlap", "ensure emails and notifications are not sent twice on retry", "can this database migration be safely rerun after failing halfway", "check message consumers for duplicate processing under at-least-once delivery", "make setup and install scripts safe to run a second time", "add deduplication so double-clicks do not create duplicate records"},
		Layman:   "Checks that running the same action twice causes no extra harm, such as double charges, duplicate emails, or repeated database changes.",
	},
	"infra": {
		Keywords: []string{"ci/cd", "pipeline", "terraform", "iac", "docker compose", "deployment", "secrets", "rollback", "canary", "blue-green", "environment variables", "github actions", "ansible", "infrastructure"},
		Phrases:  []string{"audit our CI/CD pipeline for missing tests, rollback and flaky steps", "check Terraform and infrastructure as code for hardcoded regions and drift", "secrets exposed in pipeline or docker compose configuration", "deployment causes downtime without canary or rolling rollout", "docker compose services missing resource limits, health checks and pinned images", "check environment wiring between dev, staging and production", "infrastructure networking missing TLS or private networking", "review deployment scripts, artifact versioning and rollback steps"},
		Layman:   "Checks the automation that builds, tests, and deploys software, including pipelines, infrastructure code, containers, secrets, and safe rollouts or rollbacks.",
	},
	"k8s": {
		Keywords: []string{"kubernetes", "k8s", "manifests", "kustomize", "overlays", "api deprecation", "ingress", "rbac", "cronjob", "configmap", "secret references", "immutable fields", "pvc", "gateway api"},
		Phrases:  []string{"check Kubernetes manifests for deprecated or removed API versions", "find broken service selectors, ingress backends and secret references in manifests", "review Kustomize bases, overlays and components for duplication", "Kubernetes Job or CronJob missing limits, TTL or concurrency policy", "check RBAC roles for wildcard permissions and cluster-admin bindings", "manifest changes that hit immutable fields on Deployment or Service", "validate PVC storage class and StatefulSet service references", "clean up duplicated Kubernetes YAML and dead manifests not used by Kustomize"},
		Layman:   "Checks Kubernetes YAML files and Kustomize layouts for outdated APIs, broken references between objects, overly broad permissions, and settings that could block deployment.",
	},
	"lint": {
		Keywords: []string{"lint", "linter", "static analysis", "type checking", "strict mode", "eslint", "ruff", "mypy", "formatter", "suppressions", "noqa", "pre-commit", "ci enforcement", "warnings as errors"},
		Phrases:  []string{"are our linters strict enough and actually blocking CI failures", "check lint and type checker config for disabled correctness rules", "find stale noqa, eslint-disable and ts-ignore suppressions without reasons", "Python code uses any and untyped modules despite mypy config", "TypeScript strict mode is off and linter warnings are ignored", "compare pre-commit hooks and CI lint rules for drift", "missing formatters or linters for languages used in this repo", "old abandoned lint tools and overlapping analyzers causing noise"},
		Layman:   "Checks whether code-quality tools like linters and type checkers are installed, strict enough, and truly stop bad code from being merged.",
	},
	"llm": {
		Keywords: []string{"llm", "ai", "prompt injection", "openai", "anthropic", "rag", "hallucination", "agent loop", "tokens", "cost", "embeddings", "model output", "prompt template", "evals"},
		Phrases:  []string{"check our LLM and AI code for prompt injection risks", "are we spending too much on model API calls and tokens?", "is the AI output being trusted without validation, like running it as code or SQL?", "does our chatbot or RAG pipeline let retrieved documents hijack the prompt?", "can our AI agent loop forever or call dangerous tools without limits?", "are we leaking secrets or private data into prompts sent to a model provider?", "what happens when the model is down, rate limited, or returns malformed JSON?", "how do we test prompt changes and stop hallucinations from being shown as fact?"},
		Layman:   "This review checks that AI features cannot be manipulated through prompts, do not blindly trust model answers, and do not run up unbounded costs.",
	},
	"memory": {
		Keywords: []string{"memory", "allocation", "heap", "data-layout", "peak-memory", "retention", "garbage-collection", "cache-misses", "struct-padding", "buffers"},
		Phrases:  []string{"our app uses too much memory at peak", "reduce allocations in the hot loop", "large collections waste bytes per entry", "buffers stay alive long after they are needed", "data layout causes cache misses during traversal", "loading the whole file into memory before processing", "garbage collector pauses from allocation churn"},
		Layman:   "Checks how much memory the program allocates and keeps alive, and whether its data is laid out to use less of it.",
	},
	"minimalism": {
		Keywords: []string{"dead code", "unused code", "delete", "simplify", "overengineering", "abstraction", "stdlib", "reinventing the wheel", "boilerplate", "unnecessary", "dependency weight", "speculative generality"},
		Phrases:  []string{"find code that is never used and can be deleted safely", "are we overengineering this with abstractions nothing actually uses?", "did we reinvent something the standard library already does?", "which dependencies or features are kept just in case for the future?", "how can this be rewritten in fewer lines without changing behaviour?", "is this class, wrapper, or configuration system actually needed?", "show me the lines we can remove and how many lines that saves"},
		Layman:   "This review asks every piece of code to prove it is needed, and proposes deleting or simplifying anything that is not.",
	},
	"mobile": {
		Keywords: []string{"mobile", "ios", "android", "flutter", "react native", "offline", "lifecycle", "battery", "permissions", "push notifications", "app size", "cold start", "store readiness", "background work"},
		Phrases:  []string{"does our iOS or Android app lose state when backgrounded or killed?", "what breaks in the mobile app when the phone goes offline?", "is the app draining battery with polling, background timers, or location?", "are we asking for permissions too early or crashing when they are denied?", "will the App Store or Play Store reject our app over permissions or metadata?", "why is our mobile app so large and slow to launch?", "do push notifications and background tasks handle phones killing the app?", "are iOS and Android behaving differently for back navigation and dark mode?"},
		Layman:   "This review checks that a phone app handles being backgrounded or killed, losing connection, permissions, battery use, and store requirements like a good device citizen.",
	},
	"netcode": {
		Keywords: []string{"netcode", "multiplayer", "desync", "rollback", "lockstep", "udp", "latency", "lag", "interpolation", "prediction", "delta compression", "authoritative server", "replication", "rubber banding"},
		Phrases:  []string{"why do players desync or rubber band in our multiplayer game?", "can clients cheat because the server trusts client-decided hits and pickups?", "are our rollback or lockstep inputs diverging between peers?", "is too much data crossing the wire, or are packets being lost or duplicated?", "how do we handle lag, jitter, and prediction and interpolation for remote players?", "what happens when a hostile or malformed network packet reaches the decoder?", "why does a late joiner miss doors, scores, or items in state updates?", "are snapshots, deltas, and baselines being sent and acknowledged correctly?"},
		Layman:   "This review checks that multiplayer machines stay in sync over an unreliable network, without inputs being lost or doubled, cheats being allowed, or wasted bytes.",
	},
	"numerics": {
		Keywords: []string{"numbers", "money", "floats", "rounding", "integer overflow", "truncation", "division by zero", "negative modulo", "nan", "units", "precision", "cents", "decimal", "casts"},
		Phrases:  []string{"are we storing money in floats and getting rounding errors?", "could these numbers overflow, wrap, or silently truncate above a threshold?", "what happens when this calculation divides by zero or gets NaN?", "is negative modulo or integer division giving wrong results here?", "are we mixing cents and dollars, seconds and milliseconds, or KB and KiB?", "why do percentages, taxes, or split amounts not add up to the total?", "will large IDs or amounts break when passed through JSON or JavaScript numbers?", "where are floats compared with == or used as map keys?"},
		Layman:   "This review hunts for calculations that are quietly wrong, such as money kept in floats, silent overflow, bad rounding, or mixed-up units.",
	},
	"o11y": {
		Keywords: []string{"observability", "o11y", "logs", "metrics", "traces", "alerts", "dashboard", "health check", "error tracking", "slo", "correlation id", "structured logging", "prometheus", "opentelemetry"},
		Phrases:  []string{"in production, will we be blind when this service fails?", "are our logs structured, searchable, and linked to a request or trace?", "which RED metrics, latency, and error rate metrics are missing?", "are traces connected to logs and metrics so an incident can be followed?", "are errors being swallowed, duplicated, or sent to error tracking without context?", "are alerts noisy, missing, or firing without a runbook or clear severity?", "do our health and readiness checks actually prove the service can work?", "can an operator go from a metric spike to the logs that explain it?"},
		Layman:   "This review checks whether logs, metrics, traces, error reports, and alerts connect well enough to understand and fix production problems.",
	},
	"perf": {
		Keywords: []string{"performance", "ebpf", "bpftrace", "off-cpu", "scheduler latency", "slow", "bottleneck", "o(n^2)", "n+1 query", "memory", "allocations", "caching", "hot path", "startup time", "latency", "throughput", "profiling", "unbounded growth"},
		Phrases:  []string{"why is this code slow and where is the real bottleneck?", "are we doing quadratic loops or repeated work over large collections?", "do we have N+1 database queries or fetching far more data than needed?", "is memory growing without bound or are we allocating huge objects repeatedly?", "why does startup take so long on initialization?", "what should be cached, batched, pooled, or paginated to make this faster?", "is expensive work, regex compilation, or serialization happening in a hot loop?", "which changes would measurably improve latency or throughput without guessing?"},
		Layman:   "This review finds the real causes of slowness or wasted resources, like bad algorithms, unbounded growth, and repeated database work, based on evidence rather than guessing.",
	},
	"perfectionism": {
		Keywords: []string{"todo", "fixme", "unfinished", "stub", "unimplemented", "incomplete", "missing-half", "enum", "migration", "shortcut", "workaround", "skipped-test"},
		Phrases:  []string{"find TODO and FIXME shortcuts that were never finished", "check for code that is half done or left incomplete", "look for unimplemented stubs and placeholder code", "is there a missing case in this switch or enum", "find a pair where one half exists but the other does not", "check for migrations that were left halfway done", "find known shortcuts and workarounds left in the code", "look for skipped tests and suppressed warnings hiding unfinished work"},
		Layman:   "This review finds work the code itself shows was left unfinished, like TODO stubs, a missing matching half, or the last case of a set, and finishes it only when a neighbouring line already shows how.",
	},
	"pkg": {
		Keywords: []string{"packaging", "deb", "rpm", "flatpak", "snap", "appimage", "docker", "wheel", "package", "install", "upgrade", "dependencies", "scriptlet", "permissions"},
		Phrases:  []string{"check our deb and rpm packaging", "review the Flatpak and Snap manifests", "is our Docker image packaging bloated or unsafe", "audit what files our package actually ships", "check install upgrade and remove lifecycle for our package", "review wheel and npm package contents before publishing", "look for package metadata and dependency declaration problems", "check container image permissions and sandbox permissions"},
		Layman:   "This review checks every installable package the project ships, from deb and rpm to Docker images and app stores, to make sure it installs, upgrades, and removes cleanly without extra files or unsafe permissions.",
	},
	"power": {
		Keywords: []string{"battery", "power", "energy", "c-state", "c-states", "wakeups", "idle", "polling", "timers", "timer coalescing", "wakelock", "wake lock", "thermal", "dgpu", "e-cores", "background work", "radio tail", "powertop", "powermetrics"},
		Phrases:  []string{"why is this app draining laptop or phone battery", "find background work and timers waking the CPU out of idle", "check C-states wakeups polling loops and busy waits", "stop hidden tabs or idle windows from burning CPU and GPU", "audit wake locks power assertions radio tails and disk wakeups", "make background tasks respect battery low power mode and efficiency cores"},
		Layman:   "Finds idle burn, wakeups, polling loops, wake locks, radio/disk tails, and wasted background work that block deep CPU sleep states and drain battery.",
	},
	"prefetch": {
		Keywords: []string{"prefetch", "prefetching", "speculative loading", "cache readiness", "prerender", "preload", "lookahead", "infinite scroll", "cache-first", "stale-while-revalidate", "zero wait", "route data"},
		Phrases:  []string{"load the next page before I scroll there", "make navigation instant with cached data", "warm up the next screen without slowing this one", "stop wasting bandwidth on unused predictions"},
		Layman:   "Checks whether likely next screens are ready in time and whether preparing them wastes resources or serves stale data.",
	},
	"privacy": {
		Keywords: []string{"privacy", "pii", "personal-data", "gdpr", "consent", "retention", "deletion", "erasure", "anonymization", "tracking", "analytics", "third-party", "data-minimization", "breach"},
		Phrases:  []string{"audit how we collect and store personal data", "check for PII leaking into logs and analytics", "review consent and user data deletion rights", "are we keeping personal data longer than needed", "check privacy and GDPR compliance risks", "look for personal data shared with third parties", "review data retention and the right to be forgotten", "check if anonymized data can be re-identified"},
		Layman:   "This review traces personal data from collection to sharing and deletion, checking consent, retention, user rights, and leaks under laws like GDPR.",
	},
	"prompt": {
		Keywords: []string{"prompt", "agent", "instructions", "autonomous", "review-prompt", "dispatch", "loader", "scope", "fencing", "consistency", "redundancy", "safety", "actionability"},
		Phrases:  []string{"review our agent prompts and check if they actually work", "are these review prompts clear instructions for an AI agent", "check prompt files for contradictions and overlapping scope", "improve instructions so an autonomous agent knows what to fix", "audit *-review.md prompts for safety and stop conditions", "find prompts an agent cannot act on or that drifted from the tooling", "check consistency across our whole prompt set", "make these prompts shorter and less redundant without losing rules"},
		Layman:   "This review checks the instruction files given to AI coding agents themselves, to make sure an agent understands what to look for, what to fix, and where to stop.",
	},
	"release": {
		Keywords: []string{"release", "semver", "versioning", "breaking-change", "changelog", "deprecation", "migration", "upgrade", "compatibility", "backwards-compatibility", "version", "eol"},
		Phrases:  []string{"check if our version numbers match semver rules", "look for breaking changes shipped without a major bump", "review our changelog and release notes", "check deprecation and migration guidance for users", "are we breaking backwards compatibility on upgrade", "audit release versioning tags and changelog consistency", "check for APIs removed without deprecation first", "is there a clear upgrade path between major versions"},
		Layman:   "This review checks that version numbers honestly reflect compatibility, breaking changes are flagged and explained, and users get a changelog and a migration path.",
	},
	"render": {
		Keywords: []string{"renderer", "graphics", "gpu", "shader", "srgb", "color-space", "depth", "swapchain", "vulkan", "opengl", "black-screen", "pixel", "resize", "winding"},
		Phrases:  []string{"check our renderer for wrong colors and black screen bugs", "review shader and graphics API correctness", "look for depth winding and draw order problems", "check sRGB color space handling in rendering", "debug resize and device loss handling in the renderer", "verify rendered pixels against a reference image", "check GPU resource lifetimes across reloads and resizes", "find why faces are culled or frames draw upside down"},
		Layman:   "This review checks a real-time renderer draws the right pixels, covering color, depth, winding, resizing, and device loss, and whether its tests would notice when it does not.",
	},
	"resource": {
		Keywords: []string{"leak", "memory-leak", "handles", "file-descriptors", "goroutine", "listeners", "timers", "subscriptions", "unbounded-growth", "sockets", "pools", "cleanup", "zombie-processes"},
		Phrases:  []string{"find resource leaks in our long-running server", "check for file handles that are never closed", "look for goroutines and tasks that leak per request", "audit listeners timers and subscriptions that are never removed", "find maps and queues that only grow until the process dies", "check connection pools and sockets leaking under errors", "look for zombie processes and temp files left behind", "review cleanup on every exit path including errors and timeouts"},
		Layman:   "This review finds leaks and unbounded growth, like unclosed files, stuck tasks, and listeners never removed, that accumulate until a long-running process runs out of resources.",
	},
	"responsiveness": {
		Keywords: []string{"perceived performance", "snappiness", "input lag", "input latency", "time to usable", "interaction latency", "jank", "hitches", "stutter", "freezes", "input to photon", "inp"},
		Phrases:  []string{"make the app feel snappy", "typing and scrolling lag", "buttons respond but the screen stays frozen", "how long before I can use the app", "terminal input feels slow"},
		Layman:   "Traces the wait from a click, tap or keystroke to visible feedback and the next action that works.",
	},
	"sdk": {
		Keywords: []string{"sdk", "client library", "library api", "public api", "developer experience", "integration friction", "type stubs", "type safety", "backward compatibility", "deprecation", "mocking", "pagination", "defaults", "upgrade guide"},
		Phrases:  []string{"Review our SDK from the perspective of a developer integrating it", "Our client library API is inconsistent and hard to use, please audit it", "Check our published package for breaking changes and confusing method naming", "Our SDK examples don't work and the quickstart is misleading", "Review the SDK's error types, retries and timeout configuration for library users", "Make our library easier to mock and test in consumer applications", "Check whether our SDK types, stubs and models match the underlying API", "Audit the developer experience of our client library package"},
		Layman:   "This review checks whether a library or SDK is easy and safe for other developers to adopt, use, test, and upgrade without breaking their code.",
	},
	"sec": {
		Keywords: []string{"security", "vulnerability", "exploit", "sql injection", "xss", "command injection", "hardcoded secrets", "credentials", "authentication bypass", "weak crypto", "path traversal", "xxe", "deserialization", "security headers", "cwe"},
		Phrases:  []string{"Do a security audit and find exploitable vulnerabilities in this code", "Check for SQL injection, XSS and command injection flaws", "Are any secrets, API keys or credentials hardcoded in the source?", "Review authentication, session handling and password hashing for weaknesses", "Find insecure crypto, weak algorithms and predictable randomness", "Check input validation, path traversal and unsafe deserialization", "Look for data leaks in logs, error messages and API responses", "Audit security headers, CORS and default credentials in production config"},
		Layman:   "This review hunts for real security holes attackers could exploit, such as injection flaws, leaked secrets, broken login checks, and weak encryption.",
	},
	"simd": {
		Keywords: []string{"simd", "vectorization", "vector lanes", "intrinsics", "avx2", "avx-512", "neon", "march=native", "fma", "bit exact", "thread pool", "parallel for", "openmp", "cpu dispatch", "scalar fallback"},
		Phrases:  []string{"Review our SIMD vector code for results that differ from the scalar version", "Check whether our AVX or NEON code gives bit-identical output", "Are we building with -march=native so the binary crashes on older CPUs?", "Audit runtime CPU feature detection for AVX, FMA and AVX-512 paths", "Review loops split across a thread pool and whether banded output matches single-threaded output", "Check specialized math functions in vector lanes against the scalar library calls", "Measure whether vectorization and threading actually pay off on the shipped instruction set", "Look for masked lanes, short final batches and fast-math changing floating point results"},
		Layman:   "This review checks that fast vectorized and multi-threaded code produces exactly the same results as the simple version and runs safely on the computers it ships to.",
	},
	"skills": {
		Keywords: []string{"agent skills", "skill.md", "skill triggering", "frontmatter", "description trigger", "token bloat", "progressive disclosure", "stale skill", "skill scripts", "slash command", "claude skills", "skill discovery"},
		Phrases:  []string{"Review our agent skills to see if they trigger on the right tasks", "Our SKILL.md files never fire when users ask for the task", "Check skill descriptions, frontmatter and trigger wording", "Our skills are bloated and waste too many tokens when loaded", "Find stale commands, flags and paths in our skills that no longer exist", "Review bundled skill scripts for hardcoded paths and silent failures", "Check whether overlapping skills cause the wrong skill to fire", "Audit our skill set for unsafe autonomous instructions and duplication"},
		Layman:   "This review checks that packaged instructions for AI coding agents actually turn on for the right requests, stay up to date, and do not waste effort when loaded.",
	},
	"slop": {
		Keywords: []string{"slop", "dead code", "redundant comments", "restating comments", "copy-paste duplication", "verbose code", "over-engineering", "commented-out code", "unused parameters", "filler prose", "generic naming", "wrapper functions", "machine-generated", "code clutter"},
		Phrases:  []string{"Clean up machine-written slop and noise in this codebase", "Find comments that just restate what the code does", "Remove dead code, commented-out blocks and unused parameters", "Find copy-pasted blocks that should be factored into one function", "Spot verbose over-structured code and unnecessary wrapper functions", "Tidy redundant defensive checks that the caller already guarantees", "Fix overlong or generic filler names like data2 and processStuff", "Remove filler prose and vague log messages from docs and errors"},
		Layman:   "This review tidies noisy, redundant, or machine-generated clutter like dead code, copy-paste, and comments that merely repeat the code, without changing behavior.",
	},
	"specs": {
		Keywords: []string{"specs", "requirements", "prd", "adr", "rfc", "decision records", "architecture decisions", "spec drift", "acceptance criteria", "testable requirements", "traceability", "superseded", "untestable", "design docs"},
		Phrases:  []string{"Review our PRDs, ADRs and RFCs against what the code actually does", "Check whether accepted decision records are contradicted by the implementation", "Find requirements that are vague, untestable or missing acceptance criteria", "Audit spec documents for drift, stale status fields and dead decisions", "Check traceability between requirements, implementation and tests", "Find duplicated or contradictory requirements across our spec documents", "Review whether RFCs are real proposals and ADRs record made decisions", "Check if shipped features have no requirement or decision behind them"},
		Layman:   "This review checks that product requirements and decision documents still match the software and are clear, current, and trustworthy enough to build from.",
	},
	"tdd": {
		Keywords: []string{"tdd", "test-driven development", "red green refactor", "regression test", "failing test first", "bug fix", "off-by-one", "boundary input", "empty input", "state transition", "contract violation", "reproduce bug"},
		Phrases:  []string{"Fix this bug test-first with a failing regression test through red, green, refactor", "Use TDD to prove and fix a concrete behavioral bug", "Write a failing test first for the off-by-one edge case, then fix it", "Demonstrate the bug with a regression test before changing production code", "Check boundary and invalid inputs against the documented contract using TDD", "Find a documented bug fix whose failing scenario still occurs and fix it test-first", "Fix repeated operations that violate the stated behavior, proven by a red test", "Add a regression test for the wrong error path, then make the smallest fix"},
		Layman:   "This review fixes concrete bugs by first writing a test that fails, then making the smallest code change that passes it, and cleaning up only afterward.",
	},
	"test": {
		Keywords: []string{"tests", "test coverage", "test suite", "unit tests", "integration tests", "assertions", "flaky tests", "mocks", "false confidence", "coverage gaps", "regression tests", "edge cases", "untested code"},
		Phrases:  []string{"our tests pass but do not actually catch bugs", "tests are flaky and fail randomly in ci", "check if our test coverage misses important code paths", "many tests assert nothing meaningful", "tests mock everything so they test nothing real", "are our tests giving us false confidence", "find critical paths that have no tests", "make our test suite more reliable"},
		Layman:   "Checks whether existing tests actually catch bugs, instead of passing while asserting nothing, flaking randomly, or missing the riskiest paths.",
	},
	"threat": {
		Keywords: []string{"threat model", "attack surface", "trust boundaries", "stride", "entry points", "abuse cases", "security posture", "mitigations", "security documentation", "risk ranking", "hostile users", "security model"},
		Phrases:  []string{"create a threat model for our application", "what could an attacker attack in our system", "map our trust boundaries and entry points", "does our security md claim protections the code does not have", "document abuse cases for hostile authenticated users", "how exposed is our whole system to attacks", "keep our threat model up to date with the code", "show the biggest security risks at a glance"},
		Layman:   "Maps everything an attacker could reach, where trust boundaries lie, and which protections actually exist, in one living security overview.",
	},
	"time": {
		Keywords: []string{"timezone", "dst", "daylight saving", "leap day", "cron", "timestamps", "monotonic clock", "utc", "naive datetime", "calendar arithmetic", "clock skew", "date handling"},
		Phrases:  []string{"bugs happen around the daylight saving time change", "our cron job runs twice or never runs during dst", "times are wrong after a timezone transition", "we mix naive and timezone aware datetimes", "elapsed time breaks when the system clock changes", "feb 29 leap year handling is broken", "timestamps mix up seconds and milliseconds", "a schedule saying tomorrow means plus 24 hours is wrong"},
		Layman:   "Checks date and time code for bugs that only appear at daylight-saving changes, leap days, year boundaries, or when clocks move.",
	},
	"uislop": {
		Keywords: []string{"generic design", "templated look", "ai generated look", "visual identity", "branding", "gradients", "glassmorphism", "purple gradient", "default fonts", "cookie cutter design", "looks ugly", "samey design", "stock template"},
		Phrases:  []string{"my page looks ugly and has no visual identity", "make our ui look distinctive instead of a generic template", "the site looks like every ai generated startup landing page", "remove the purple gradients glass cards and sparkles everywhere", "our landing page is just hero three features pricing and footer", "fonts and colors look like the untouched framework demo", "improve ui appearance so it actually looks like our brand", "the design is interchangeable with any other product"},
		Layman:   "Checks whether the interface has its own recognizable look, instead of the interchangeable default fonts, gradients, cards, and layouts that generated templates all share.",
	},
	"unicode": {
		Keywords: []string{"unicode", "utf-8", "encoding", "mojibake", "normalization", "nfc", "nfd", "grapheme", "emoji truncation", "case folding", "character length", "non ascii text"},
		Phrases:  []string{"accented names break because nfc and nfd do not match", "text shows garbled mojibake characters after decoding", "emoji get cut in half when we truncate strings", "string length limits count bytes instead of characters", "the turkish i breaks lowercase comparisons", "files read with the wrong encoding corrupt non ascii names", "same username treated as different due to unicode normalization", "invalid bytes crash or silently corrupt user text"},
		Layman:   "Checks that text with accents, emoji, and non-English characters is encoded, compared, counted, and stored consistently instead of corrupting or mismatching.",
	},
	"ux": {
		Keywords: []string{"usability", "confusing ui", "navigation", "user flow", "forms", "feedback", "error messages", "empty states", "hard to use", "user friction", "mobile layout", "inconsistent ui"},
		Phrases:  []string{"users cannot find how to complete the main task", "our app is confusing and hard to use", "people get lost navigating around our site", "forms are frustrating with unclear errors and no inline validation", "buttons give no feedback after users click them", "different pages use inconsistent buttons and layouts confusing users", "empty states give users no idea what to do next", "content overflows and controls are cramped on mobile screens"},
		Layman:   "Checks whether people can find their way, complete tasks, fill in forms, and understand what happened, without confusion, dead ends, or missing feedback.",
	},
	"webperf": {
		Keywords: []string{"page speed", "slow loading", "bundle size", "compression", "caching", "first paint", "render blocking", "lighthouse", "image size", "code splitting", "preload", "third party scripts", "load time"},
		Phrases:  []string{"our website is slow to load", "the page takes forever before anything appears", "reduce the bytes and javascript the browser must download", "scripts and styles block the first paint", "why is our site so slow on mobile networks", "assets are not compressed or cached properly", "our lighthouse page load score is poor", "heavy third party scripts delay the whole page"},
		Layman:   "Checks how fast a page downloads, shows its first content, and becomes usable, looking at file sizes, compression, caching, and what blocks the first view.",
	},
}
