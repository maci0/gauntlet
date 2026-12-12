// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import "golang.org/x/sys/unix"

func hostMemoryPressure() (low, known bool) {
	level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err != nil {
		return false, false
	}
	switch level {
	case 1:
		return false, true
	case 2, 4:
		return true, true
	default:
		return false, false
	}
}
