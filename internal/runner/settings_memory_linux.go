// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"io"
	"os"
	"strconv"
	"strings"
)

func hostMemoryPressure() (low, known bool) {
	// Bounded like every other whole-file read: /proc/meminfo is kernel
	// generated and small, but the bound keeps a substituted file from
	// sizing the allocation, and the two fields read here sit at its head.
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return false, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return false, false
	}
	return memoryPressureFromMeminfo(string(data))
}

func memoryPressureFromMeminfo(data string) (low, known bool) {
	var total, available uint64
	var haveAvailable bool
	for line := range strings.SplitSeq(data, "\n") {
		if !strings.HasPrefix(line, "MemTotal:") && !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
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
		if total > 0 && haveAvailable {
			break
		}
	}
	if total == 0 || !haveAvailable || available > total {
		return false, false
	}
	// shortcut: host memory only, add cgroup pressure when runs have separate limits.
	return float64(available)/float64(total) < 0.10, true
}
