// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"testing"
)

// Many trees in one long-lived process must not grow the memo past its bound.
func TestCommonDirMemoIsBounded(t *testing.T) {
	full := map[string]string{}
	for i := range commonDirsMax {
		full[fmt.Sprintf("/checkout-%d", i)] = "/tmp"
	}
	commonDirs.Lock()
	old := commonDirs.m
	commonDirs.m = full
	commonDirs.Unlock()
	t.Cleanup(func() {
		commonDirs.Lock()
		commonDirs.m = old
		commonDirs.Unlock()
	})
	repo := testRepo(t)
	common, err := commonDirFor(repo)
	if err != nil {
		t.Fatal(err)
	}
	commonDirs.Lock()
	defer commonDirs.Unlock()
	if n := len(commonDirs.m); n > commonDirsMax {
		t.Fatalf("the memo grew to %d entries, bound is %d", n, commonDirsMax)
	}
	if commonDirs.m[repo] != common {
		t.Fatalf("the memo holds %q for the last checkout, want %q", commonDirs.m[repo], common)
	}
}
