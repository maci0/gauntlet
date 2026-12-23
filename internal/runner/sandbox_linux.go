// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// landlockABICache caches the kernel's Landlock ABI: it cannot change while
// this process lives, and confinedCommand probes it before every agent
// launch (the re-exec'd child probes again inside enforceSandbox). Only a
// success is cached: a failure is retried, so a transient refusal is not
// latched for the run's lifetime.
var landlockABICache struct {
	sync.Mutex
	abi uintptr
	ok  bool
}

func landlockABI() (uintptr, error) {
	landlockABICache.Lock()
	defer landlockABICache.Unlock()
	if landlockABICache.ok {
		return landlockABICache.abi, nil
	}
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, fmt.Errorf("landlock unavailable: %w (use --no-sandbox only for trusted runs)", errno)
	}
	landlockABICache.abi, landlockABICache.ok = abi, true
	return abi, nil
}

func confinedCommand(cmd *exec.Cmd, roots []string, path string) (*exec.Cmd, error) {
	if _, err := landlockABI(); err != nil {
		return nil, err
	}
	args, err := sandboxLaunchArgv(roots, path, cmd.Args)
	if err != nil {
		return nil, err
	}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	// The link, not os.Executable: an upgrade during the run leaves another
	// binary at that path, and its child refuses a parent it is not.
	child := exec.Command("/proc/self/exe", args...)
	child.Dir, child.Env, child.Stdin, child.SysProcAttr = cmd.Dir, env, cmd.Stdin, cmd.SysProcAttr
	return child, nil
}

func landlockAccess(abi uintptr) uint64 {
	rights := uint64((1 << 13) - 1)
	if abi >= 2 {
		rights |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		rights |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		rights |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	if abi >= 9 {
		rights |= unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX // ABI 9 (linux/landlock.h); an older kernel refuses the bit
	}
	return rights
}

func enforceSandbox(roots []string) error {
	abi, err := landlockABI()
	if err != nil {
		return err
	}
	handled := landlockAccess(abi)
	// Only the first eight bytes: older ABIs do not know the network/scope fields.
	attr := unix.LandlockRulesetAttr{Handled_access_fs: handled}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), 8, 0)
	if errno != 0 {
		return fmt.Errorf("landlock ruleset: %w", errno)
	}
	defer unix.Close(int(fd))
	add := func(path string, access uint64, directory bool) error {
		flags := unix.O_PATH | unix.O_CLOEXEC
		if directory {
			flags |= unix.O_DIRECTORY
		}
		parent, err := unix.Open(path, flags, 0)
		if err != nil {
			return fmt.Errorf("sandbox root %q: %w", path, err)
		}
		defer unix.Close(parent)
		if parent < 0 || int64(parent) > int64(math.MaxInt32) {
			return fmt.Errorf("sandbox root %q: fd %d out of range for Landlock", path, parent)
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(parent)}
		_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
		if errno != 0 {
			return fmt.Errorf("landlock rule %q: %w", path, errno)
		}
		return nil
	}
	read := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR)
	if err := add("/", read, true); err != nil {
		return err
	}
	for _, root := range roots {
		if err := add(root, handled, true); err != nil {
			return err
		}
	}
	// Stdio may be reopened by children. Files grant only file rights.
	if err := add("/dev/null", unix.LANDLOCK_ACCESS_FS_WRITE_FILE|(handled&unix.LANDLOCK_ACCESS_FS_IOCTL_DEV), false); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("sandbox no_new_privs: %w", err)
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0)
	if errno != 0 {
		return fmt.Errorf("landlock restrict: %w", errno)
	}
	return nil
}

// sandboxSupport probes the kernel for Landlock and reports the ABI it
// answered with. A kernel too old for the syscall, or one built without
// CONFIG_SECURITY_LANDLOCK, answers ENOSYS or EOPNOTSUPP here, which is the
// condition that fails every default run at launch, so it is reported rather
// than discovered by an agent that never starts.
func sandboxSupport() (string, bool, error) {
	abi, err := landlockABI()
	if err != nil {
		return "", false, err
	}
	return fmt.Sprintf("Landlock ABI %d", abi), true, nil
}
