// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux && !darwin

package runner

// hostMemoryPressure reports the pressure signal as unknown on every other
// GOOS, instead of leaving the symbol undefined. Release platforms are
// linux and darwin only, so this branch exists for the same reason
// sandbox_other.go does: a cross-compile for a platform nobody ships fails
// with the sandbox reason, not with an undefined-symbol error naming a
// function that was never written for it. timedActions reads known=false
// as "leave the jobs limit alone", so an unknown signal never reduces it.
func hostMemoryPressure() (low, known bool) {
	return false, false
}
