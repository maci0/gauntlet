// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux && !darwin

package runner

// No filesystem sandbox exists on this platform (see sandbox_other.go), so
// no re-exec launch is ever legitimate here and the marker always refuses.
func sandboxParentIsSelf() bool { return false }
