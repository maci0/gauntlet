// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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

// commonDirs memoizes the git common directory of each linked checkout: it does
// not move during a run, and finding it forks git.
var commonDirs struct {
	sync.Mutex
	m map[string]string
}

// commonDirsMax bounds commonDirs, which drops whole when full: the web server
// is one process addressing many trees.
const commonDirsMax = 256

func commonDirFor(cwd string) (string, error) {
	commonDirs.Lock()
	common, ok := commonDirs.m[cwd]
	commonDirs.Unlock()
	if ok {
		return common, nil
	}
	common, err := (&gitx.Repo{Dir: cwd}).CommonDir(context.Background())
	if err != nil {
		return "", err
	}
	commonDirs.Lock()
	defer commonDirs.Unlock()
	if commonDirs.m == nil || len(commonDirs.m) >= commonDirsMax {
		commonDirs.m = map[string]string{}
	}
	commonDirs.m[cwd] = common
	return common, nil
}

// sandboxStateDirs is each tool's writable state under HOME, built once by the
// first launch.
var sandboxStateDirs = sync.OnceValue(func() map[string][]string {
	return map[string][]string{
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
})

// Re-exec confines only the agent, never the scheduler. Lock the thread before
// applying Landlock: its policy is per-thread and exec must inherit that thread.
//
// The argv marker alone authenticates nothing: it is a public string, and
// any process that can exec this binary can supply it with attacker-chosen
// roots and target. Only a child whose kernel-reported parent executable is
// this same binary (the scheduler launching it) is treated as a sandbox
// launch; every other invocation carrying the marker refuses to exec and
// exits 125 without running the named program. The target must be absolute
// with absolute roots, so a truncated or hand-built argv cannot widen the
// grant.
func init() {
	if len(os.Args) < 2 || os.Args[1] != sandboxExecArg {
		return
	}
	runtime.LockOSThread()
	err := runSandboxExec()
	if err == nil {
		err = errors.New("invalid sandbox launch")
	}
	fmt.Fprintf(os.Stderr, "sandbox: agent not started: %s\n", runx.FirstLine(err.Error()))
	os.Exit(125)
}

func runSandboxExec() error {
	if !sandboxLaunchExpected() || len(os.Args) < 5 {
		return errors.New("invalid sandbox launch")
	}
	raw, err := base64.RawStdEncoding.DecodeString(os.Args[2])
	if err != nil {
		return err
	}
	var roots []string
	if err := json.Unmarshal(raw, &roots); err != nil {
		return err
	}
	if !filepath.IsAbs(os.Args[3]) || slices.ContainsFunc(roots, func(r string) bool { return !filepath.IsAbs(r) }) {
		return errors.New("invalid sandbox launch")
	}
	if err := enforceSandbox(roots); err != nil {
		return err
	}
	return syscall.Exec(os.Args[3], os.Args[4:], os.Environ())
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
	roots, err := sandboxRoots(o)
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

// sandboxRoots lists the directories a launch may write, resolved and sorted.
// It creates the agent's own state directories and refuses the launch over any
// other root that is missing.
func sandboxRoots(o procOpts) ([]string, error) {
	cwd, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	roots := []string{cwd}
	// A linked checkout's objects and refs live outside its writable worktree.
	// Only conventional .git metadata is granted automatically, never an
	// arbitrary directory named by a repository-controlled gitdir file.
	if linkedCheckout(cwd) {
		common, err := commonDirFor(cwd)
		if err != nil {
			return nil, fmt.Errorf("sandbox git metadata: %w", err)
		}
		if filepath.Base(common) == ".git" {
			roots = append(roots, common)
		}
	}
	// Agent-owned state is writable; the rest of HOME remains read-only. Custom
	// agents and nonstandard state/cache locations use --sandbox-write. Only an
	// absolute base counts: a relative one would put the directory inside the
	// reviewed tree.
	var state []string
	home, _ := os.UserHomeDir()
	if filepath.IsAbs(home) {
		for _, name := range sandboxStateDirs()[o.Tool] {
			state = append(state, filepath.Join(home, name))
		}
	}
	if o.Tool == "opencode" {
		for _, key := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
			if base := os.Getenv(key); filepath.IsAbs(base) {
				state = append(state, filepath.Join(base, "opencode"))
			}
		}
		// The config directory is prepared but not granted.
		config := os.Getenv("OPENCODE_CONFIG_DIR")
		if !filepath.IsAbs(config) {
			base := os.Getenv("XDG_CONFIG_HOME")
			if !filepath.IsAbs(base) {
				base = filepath.Join(home, ".config")
			}
			config = filepath.Join(base, "opencode")
		}
		if filepath.IsAbs(config) {
			if err := os.MkdirAll(config, 0700); err != nil {
				return nil, fmt.Errorf("sandbox config directory: %w", err)
			}
		}
	}
	for _, dir := range state {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, fmt.Errorf("sandbox state directory: %w", err)
		}
	}
	roots = append(roots, state...)
	for _, raw := range o.SandboxWrite {
		root, err := gauntlethome.ExpandPath(raw)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(root) {
			root = filepath.Join(cwd, root)
		}
		roots = append(roots, root)
	}
	for i, root := range roots {
		if roots[i], err = resolveWritableDir(root); err != nil {
			return nil, err
		}
	}
	// os.TempDir is TMPDIR when that is set. A temporary directory that is not
	// there costs the launch its grant and nothing else.
	if tmp := os.TempDir(); filepath.IsAbs(tmp) {
		if real, err := resolveWritableDir(tmp); err == nil {
			roots = append(roots, real)
		}
	}
	slices.Sort(roots)
	return slices.Compact(roots), nil
}

// linkedCheckout reports whether git may keep the metadata of the checkout at
// cwd outside it. A plain .git directory is covered by the grant for cwd.
func linkedCheckout(cwd string) bool {
	info, err := os.Lstat(filepath.Join(cwd, ".git"))
	if err != nil {
		return false
	}
	_, err = os.Lstat(filepath.Join(cwd, ".git", "commondir"))
	return !info.IsDir() || !errors.Is(err, fs.ErrNotExist)
}

func resolveWritableDir(root string) (string, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("sandbox writable root %q: %w", root, err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("sandbox writable root %q is not a directory", root)
	}
	return real, nil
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
		if strings.ContainsFunc(root, func(c rune) bool { return c < 32 || c == 127 }) {
			return "", fmt.Errorf("sandbox root %q contains a control character", root)
		}
		fmt.Fprintf(&b, "  (subpath \"%s\")\n", sandboxEscaper.Replace(root))
	}
	b.WriteString(")\n")
	return b.String(), nil
}
