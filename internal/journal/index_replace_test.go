// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// A run can reach its ending twice. The second row replaces the first at the
// end of the index, and every other line stays as it was, a mangled one and one
// that merely mentions the id included.
func TestAppendIndexReplacesTheRunsRow(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	others := []string{
		`{"run_id":"other","path":"/x/other.jsonl","timeouts":0}`,
		`{"run_id":"ag`,
		`{"run_id":"nested","of":{"run_id":"again"},"timeouts":0}`,
	}
	now := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	row := Summary{RunID: "again", Start: now, End: now.Add(10 * time.Minute)}
	if err := os.WriteFile(indexPath(), []byte(strings.Join(others, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/x/first.jsonl", "/x/second.jsonl"} {
		row.Path = path
		if err := appendIndex(row); err != nil {
			t.Fatal(err)
		}
		line, err := marshalIndexLine(row)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(indexPath())
		if err != nil {
			t.Fatal(err)
		}
		want := append(slices.Clone(others), strings.TrimSuffix(string(line), "\n"))
		if got := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"); !slices.Equal(got, want) {
			t.Fatalf("index holds\n%s\nwant\n%s", data, strings.Join(want, "\n"))
		}
	}
}
