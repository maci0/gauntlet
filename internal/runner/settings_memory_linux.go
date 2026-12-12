// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"strconv"
	"strings"
)

func hostMemoryPressure() (low, known bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return false, false
	}
	return memoryPressureFromMeminfo(string(data))
}

func memoryPressureFromMeminfo(data string) (low, known bool) {
	var total, available uint64
	var haveAvailable bool
	for line := range strings.SplitSeq(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			n, err := strconv.ParseUint(fields[1], 10, 64)
			if err == nil {
				total = n
			}
		case "MemAvailable:":
			n, err := strconv.ParseUint(fields[1], 10, 64)
			if err == nil {
				available, haveAvailable = n, true
			}
		}
	}
	if total == 0 || !haveAvailable || available > total {
		return false, false
	}
	// shortcut: host memory only, add cgroup pressure when runs have separate limits.
	return float64(available)/float64(total) < 0.10, true
}
