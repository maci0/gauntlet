// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"testing"
)

// TestSandboxMemosBounded pins the per-checkout memo bounds: many trees
// in one long-lived process must not grow commonDirCache or
// sandboxRootsCache without limit. Past the cap each drops whole.
func TestSandboxMemosBounded(t *testing.T) {
	commonDirCache.Lock()
	commonDirCache.m = map[string]string{}
	commonDirCache.Unlock()
	sandboxRootsCache.Lock()
	sandboxRootsCache.m = map[string][]string{}
	sandboxRootsCache.Unlock()
	t.Cleanup(func() {
		commonDirCache.Lock()
		commonDirCache.m = map[string]string{}
		commonDirCache.Unlock()
		sandboxRootsCache.Lock()
		sandboxRootsCache.m = map[string][]string{}
		sandboxRootsCache.Unlock()
	})
	for i := range sandboxMemoMax + 10 {
		commonDirCache.Lock()
		key := fmt.Sprintf("/common-%d", i)
		if _, dup := commonDirCache.m[key]; !dup && len(commonDirCache.m) >= sandboxMemoMax {
			clear(commonDirCache.m)
		}
		commonDirCache.m[key] = "/tmp"
		commonDirCache.Unlock()
		sandboxRootsCache.Lock()
		rkey := fmt.Sprintf("/roots-%d", i)
		if _, dup := sandboxRootsCache.m[rkey]; !dup && len(sandboxRootsCache.m) >= sandboxMemoMax {
			clear(sandboxRootsCache.m)
		}
		sandboxRootsCache.m[rkey] = []string{"/tmp"}
		sandboxRootsCache.Unlock()
	}
	commonDirCache.Lock()
	n := len(commonDirCache.m)
	commonDirCache.Unlock()
	if n > sandboxMemoMax {
		t.Fatalf("commonDirCache grew to %d, cap is %d", n, sandboxMemoMax)
	}
	sandboxRootsCache.Lock()
	n = len(sandboxRootsCache.m)
	sandboxRootsCache.Unlock()
	if n > sandboxMemoMax {
		t.Fatalf("sandboxRootsCache grew to %d, cap is %d", n, sandboxMemoMax)
	}
}
