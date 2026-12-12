// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/runx"
)

const sandboxExecArg = "--internal-sandbox-exec"

// sandboxLaunchArgv builds the re-exec argv; base64 keeps the roots JSON
// out of any argv-shape coincidence with the agent's own arguments.
func sandboxLaunchArgv(roots []string, path string, agentArgs []string) ([]string, error) {
	encoded, err := json.Marshal(roots)
	if err != nil {
		return nil, err
	}
	roots64 := base64.RawStdEncoding.EncodeToString(encoded)
	return append([]string{sandboxExecArg, roots64, path}, agentArgs...), nil
}

// sandboxLaunchExpected reports whether this process was launched by the
// scheduler as a sandbox re-exec child: its parent executable is this same
// binary. The kernel answers from the process table, so a caller that
// invokes the binary directly with the public marker (shell, agent, or
// reviewed-tree code) cannot forge it: its parent is that caller, not this
// binary. A parent that has exited and been reparented answers no match
// either, so only a live scheduler's child proceeds.
func sandboxLaunchExpected() bool { return sandboxParentIsSelf() }

// commonDirCache memoizes Repo.CommonDir per checkout directory:
// sandboxRoots runs on every agent launch and otherwise forked
// `git rev-parse --git-common-dir` for the same linked worktree on every
// attempt. The common dir of a checkout does not move during a run.
var commonDirCache = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

// sandboxMemoMax bounds commonDirCache and sandboxRootsCache: the web
// server is one long-lived process addressing many trees, and each new
// checkout or launch input would otherwise add an entry for its life.
// Past the cap the memo drops whole, the acpProbes rule; losing an entry
// only costs one re-derivation.
const sandboxMemoMax = 256

func commonDirFor(cwd string) (string, error) {
	commonDirCache.Lock()
	if v, ok := commonDirCache.m[cwd]; ok {
		commonDirCache.Unlock()
		return v, nil
	}
	commonDirCache.Unlock()
	common, err := (&gitx.Repo{Dir: cwd}).CommonDir(context.Background())
	if err != nil {
		return "", err
	}
	commonDirCache.Lock()
	if _, dup := commonDirCache.m[cwd]; !dup && len(commonDirCache.m) >= sandboxMemoMax {
		clear(commonDirCache.m)
	}
	commonDirCache.m[cwd] = common
	commonDirCache.Unlock()
	return common, nil
}

// sandboxRootsCache memoizes sandboxRoots per launch inputs. The roots a
// launch gets are a pure function of the checkout, the tool, the user's
// --sandbox-write list after ExpandPath (sandboxRoots expands each entry,
// so the key must name the expanded form, or a $VAR/~ spelling caches
// under a string a later derivation expands differently), and the
// environment (HOME, TMPDIR, the opencode XDG and config variables):
// none of those moves during a run, yet every agent
// launch re-derives them, MkdirAll'ing each agent-state dir, EvalSymlinks'ing
// every root, and sorting the list, before confinedCommand re-marshals the
// identical slice to JSON. Retries of one review and lanes of one run share
// the answer; a changed input keys a fresh derivation. The re-exec'd child
// re-derives its own policy from the argv it was handed, so the cache lives
// only in the launching process, which is the only place it is read. The
// cached slice is never handed out: lanes run concurrently, and a caller
// that appended to or sorted its slice would rewrite every other lane's
// roots, so hits and stores both return a clone.
var sandboxRootsCache = struct {
	sync.Mutex
	m map[string][]string
}{m: map[string][]string{}}

func sandboxRootsKey(o procOpts) string {
	var b strings.Builder
	b.Grow(len(o.Dir) + len(o.Tool) + 64)
	b.WriteString(o.Dir)
	b.WriteByte(0)
	b.WriteString(o.Tool)
	b.WriteByte(0)
	b.WriteString(os.Getenv("HOME"))
	b.WriteByte(0)
	b.WriteString(os.Getenv("TMPDIR"))
	b.WriteByte(0)
	b.WriteString(os.Getenv("XDG_DATA_HOME"))
	b.WriteByte(0)
	b.WriteString(os.Getenv("XDG_STATE_HOME"))
	b.WriteByte(0)
	b.WriteString(os.Getenv("XDG_CACHE_HOME"))
	b.WriteByte(0)
	b.WriteString(os.Getenv("XDG_CONFIG_HOME"))
	b.WriteByte(0)
	b.WriteString(os.Getenv("OPENCODE_CONFIG_DIR"))
	for _, w := range o.SandboxWrite {
		// Key on the expanded form sandboxRoots derives from: ExpandPath
		// resolves $VAR and ~/ against the current environment, so the
		// raw spelling would cache one derivation under a key a changed
		// variable resolves elsewhere — and the expansion can fail
		// (unset variable), which sandboxRoots returns as its own
		// error; the key must not hide that behind a hit. An entry that
		// fails to expand keys on its raw spelling with the error
		// marker: the store below is never reached for it (sandboxRoots
		// refuses first), so the marker only keeps two distinct
		// failures from sharing an entry they never store.
		expanded, err := gauntlethome.ExpandPath(w)
		b.WriteByte(0)
		if err != nil {
			b.WriteString(w)
			b.WriteString("\x00expand-error")
			continue
		}
		b.WriteString(expanded)
	}
	return b.String()
}

func sandboxRootsCached(o procOpts) ([]string, error) {
	// o.Dir reaches the derivation through filepath.Abs, so key on that
	// form: a relative and an absolute spelling of one checkout share one
	// entry instead of deriving twice.
	absDir, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	o.Dir = absDir
	key := sandboxRootsKey(o)
	sandboxRootsCache.Lock()
	if v, ok := sandboxRootsCache.m[key]; ok {
		sandboxRootsCache.Unlock()
		return slices.Clone(v), nil
	}
	sandboxRootsCache.Unlock()
	roots, err := sandboxRoots(o)
	if err != nil {
		return nil, err
	}
	sandboxRootsCache.Lock()
	if _, dup := sandboxRootsCache.m[key]; !dup && len(sandboxRootsCache.m) >= sandboxMemoMax {
		clear(sandboxRootsCache.m)
	}
	sandboxRootsCache.m[key] = slices.Clone(roots)
	sandboxRootsCache.Unlock()
	return roots, nil
}

// sandboxStateDirs is each tool's writable state under HOME. Package state,
// not a per-launch map literal: sandboxRoots runs on every agent launch.
var sandboxStateDirs = map[string][]string{
	"claude": {".claude"}, "codex": {".codex"}, "gemini": {".gemini"},
	"qwen": {".qwen"}, "grok": {".grok"}, "agy": {".gemini/antigravity-cli"},
	"cursor-agent": {".cursor"}, "kimi": {".kimi-code"},
	"microagent": {".microagent"}, "dsh": {".dsh"},
	"zcode":       {".zcode"},
	"copilot":     {".copilot"},
	"pi":          {".pi/agent"},
	"prime-agent": {".prime/agent"},
	"feynman":     {".feynman"},
	"omp":         {".omp/agent"},
	"opencode":    {".local/share/opencode", ".local/state/opencode", ".cache/opencode"},
	"crush":       {".local/share/crush", ".local/state/crush", ".cache/crush"},
}

// Re-exec confines only the agent, never the scheduler. Lock the thread before
// applying Landlock: its policy is per-thread and exec must inherit that thread.
//
// The argv marker alone authenticates nothing: it is a public string, and
// any process that can exec this binary can supply it with attacker-chosen
// roots and target. Only a child whose kernel-reported parent executable is
// this same binary — the scheduler launching it — is treated as a sandbox
// launch; every other invocation carrying the marker refuses to exec and
// exits 125 without running the named program. The target must be absolute
// with absolute roots, so a truncated or hand-built argv cannot widen the
// grant.
func init() {
	if len(os.Args) < 2 || os.Args[1] != sandboxExecArg {
		return
	}
	runtime.LockOSThread()
	var roots []string
	var err error
	if !sandboxLaunchExpected() {
		err = errors.New("invalid sandbox launch")
	} else if len(os.Args) < 5 {
		err = fmt.Errorf("invalid sandbox launch")
	} else {
		var raw []byte
		raw, err = base64.RawStdEncoding.DecodeString(os.Args[2])
		if err == nil {
			err = json.Unmarshal(raw, &roots)
		}
		if err == nil && !filepath.IsAbs(os.Args[3]) {
			err = fmt.Errorf("invalid sandbox launch")
		}
		if err == nil {
			for _, root := range roots {
				if !filepath.IsAbs(root) {
					err = fmt.Errorf("invalid sandbox launch")
					break
				}
			}
		}
		if err == nil {
			err = enforceSandbox(roots)
		}
		if err == nil {
			err = syscall.Exec(os.Args[3], os.Args[4:], os.Environ())
		}
	}
	if err == nil {
		err = errors.New("invalid sandbox launch")
	}
	fmt.Fprintf(os.Stderr, "sandbox: agent not started: %s\n", runx.FirstLine(err.Error()))
	os.Exit(125)
}

// SandboxSupport reports whether this host can confine an agent's filesystem
// writes: (#0: mechanism, #1: supported). On failure it returns an empty
// mechanism, supported=false, and the reason as error. It is a capability
// probe rather than a GOOS test, because the answer that decides whether a
// run starts at all is the host's, not its name: the
// launcher is probed for the file it needs and the kernel is asked whether it
// knows the syscall. Doctor prints it, since a host without confinement fails
// every default run at launch with a message no agent output explains.
//
// The probe changes nothing: the ABI query creates no ruleset, and stat reads
// no file's contents.
func SandboxSupport() (string, bool, error) { return sandboxSupport() }

// sandboxCommand preserves the agent's argv[0] and environment. It does not
// fall back to an unrestricted launch when the kernel refuses confinement.
func sandboxCommand(cmd *exec.Cmd, o procOpts) (*exec.Cmd, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	roots, err := sandboxRootsCached(o)
	if err != nil {
		return nil, err
	}
	path := cmd.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(o.Dir, path)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	return confinedCommand(cmd, roots, path)
}

func sandboxRoots(o procOpts) ([]string, error) {
	cwd, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	// os.TempDir, not a hardcoded /tmp: it is the platform's own answer
	// (TMPDIR when that is absolute, /tmp otherwise) rather than an
	// assumption that one directory exists. The earlier literal also named
	// the wrong place on macOS, where /tmp is a symlink to the shared
	// /private/tmp while every process's own temporary directory is the
	// per-user TMPDIR, so the grant was broader than the run needed. When
	// the resolved directory is absent the grant is skipped rather than
	// fatal: a root that is not there is not a write an agent can make, and
	// refusing the launch over it would strand a run on a host configured
	// without a system temp directory.
	roots := []string{cwd}
	// optional marks, per root, one that is dropped rather than fatal when it
	// does not resolve. It is a parallel slice rather than a count of
	// leading entries: the temp roots are optional even when the git metadata
	// root sits between them, with every agent-state and --sandbox-write root
	// after them, and a count would silently widen into those the moment a
	// second optional root joined the list.
	optional := []bool{false}
	if tmp := os.TempDir(); tmp != "" && filepath.IsAbs(tmp) {
		roots = append(roots, tmp)
		optional = append(optional, true)
	}
	// A linked checkout's objects and refs live outside its writable worktree.
	// Only conventional .git metadata is granted automatically, never an
	// arbitrary directory named by a repository-controlled gitdir file.
	if _, err := os.Lstat(filepath.Join(cwd, ".git")); err == nil {
		common, err := commonDirFor(cwd)
		if err != nil {
			return nil, fmt.Errorf("sandbox git metadata: %w", err)
		}
		if filepath.Base(common) == ".git" {
			roots = append(roots, common)
			optional = append(optional, false)
		}
	}
	// TMPDIR is named here as well as through os.TempDir() above, because on
	// a platform whose own temp lookup ignores it this is still the one the
	// operator set. When os.TempDir() did return the same absolute TMPDIR the
	// two name the same root, and the sort and compact below collapse them.
	// Classified optional for the same reason the platform root is: when the
	// path is absent this grant is dropped rather than fatal, so one missing
	// directory costs the run that grant instead of refusing the launch, which
	// is what the second copy of it used to do.
	if tmp := os.Getenv("TMPDIR"); filepath.IsAbs(tmp) {
		roots = append(roots, tmp)
		optional = append(optional, true)
	}
	// Agent-owned state is writable; the rest of HOME remains read-only. Custom
	// agents and nonstandard state/cache locations use --sandbox-write.
	home, _ := os.UserHomeDir()
	if filepath.IsAbs(home) {
		for _, name := range sandboxStateDirs[o.Tool] {
			root := filepath.Join(home, name)
			if err := os.MkdirAll(root, 0700); err != nil {
				return nil, fmt.Errorf("sandbox state directory: %w", err)
			}
			roots = append(roots, root)
			optional = append(optional, false)
		}
	}
	if o.Tool == "opencode" {
		for _, key := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
			if base := os.Getenv(key); filepath.IsAbs(base) {
				root := filepath.Join(base, "opencode")
				if err := os.MkdirAll(root, 0700); err != nil {
					return nil, fmt.Errorf("sandbox state directory: %w", err)
				}
				roots = append(roots, root)
				optional = append(optional, false)
			}
		}
		config := os.Getenv("OPENCODE_CONFIG_DIR")
		if !filepath.IsAbs(config) {
			// Only an absolute OPENCODE_CONFIG_DIR counts, as for the data,
			// state, cache, and config bases: a relative value would make
			// MkdirAll below create it inside the reviewed tree. Falling
			// through to the XDG/HOME default keeps the directory prepared
			// without writing into the tree under review.
			config = ""
		}
		if config == "" {
			// Only an absolute XDG_CONFIG_HOME counts, as for the data,
			// state, and cache bases above: the XDG spec ignores a relative
			// value, and honouring one here made MkdirAll below create
			// <cwd>/relative/opencode inside the reviewed tree. Falling
			// back to ~/.config keeps the directory prepared without
			// writing into the tree under review.
			base := os.Getenv("XDG_CONFIG_HOME")
			if !filepath.IsAbs(base) && filepath.IsAbs(home) {
				base = filepath.Join(home, ".config")
			}
			if filepath.IsAbs(base) {
				config = filepath.Join(base, "opencode")
			}
		}
		if config != "" {
			if err := os.MkdirAll(config, 0700); err != nil {
				return nil, fmt.Errorf("sandbox config directory: %w", err)
			}
		}
	}
	for _, raw := range o.SandboxWrite {
		root, err := gauntlethome.ExpandPath(raw)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(root) {
			root = filepath.Join(cwd, root)
		}
		roots = append(roots, root)
		optional = append(optional, false)
	}
	kept := roots[:0]
	for i, root := range roots {
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			if optional[i] {
				continue
			}
			return nil, fmt.Errorf("sandbox writable root %q: %w", root, err)
		}
		info, err := os.Stat(real)
		if err != nil {
			if optional[i] {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			if optional[i] {
				continue
			}
			return nil, fmt.Errorf("sandbox writable root %q is not a directory", root)
		}
		kept = append(kept, real)
	}
	slices.Sort(kept)
	return slices.Compact(kept), nil
}

// sandboxEscaper escapes the two characters a Seatbelt quoted subpath cannot
// carry raw. It is package state, not a per-call construction: seatbeltProfile
// runs on every agent launch on darwin, and NewReplacer builds a trie it never
// needs to rebuild.
var sandboxEscaper = strings.NewReplacer("\\", "\\\\", "\"", "\\\"")

func seatbeltProfile(roots []string) (string, error) {
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny file-write*)\n(allow file-write*\n  (literal \"/dev/null\")\n  (literal \"/dev/tty\")\n  (literal \"/dev/dtracehelper\")\n")
	for _, root := range roots {
		for _, c := range root {
			if c < 32 || c == 127 {
				return "", fmt.Errorf("sandbox root %q contains a control character", root)
			}
		}
		escaped := sandboxEscaper.Replace(root)
		fmt.Fprintf(&b, "  (subpath \"%s\")\n", escaped)
	}
	b.WriteString(")\n")
	return b.String(), nil
}
