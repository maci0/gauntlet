// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"strings"
	"testing"
)

// readCapped sizes its allocation from the open-time stat, but the hint must
// never decide the result: a file that grew past the hint still reads in
// full (up to the limit the caller refuses at), and one that shrank reads
// short. Pin both, plus the limit refusal the callers rely on.
func TestReadCappedReadsPastHintAndStopsAtLimit(t *testing.T) {
	body := strings.Repeat("line of prompt text\n", 300) // ~6.3 KiB

	got, err := readCapped(strings.NewReader(body), 10, 1<<20)
	if err != nil || string(got) != body {
		t.Fatalf("hint 10: got %d bytes, err %v; want full body", len(got), err)
	}

	got, err = readCapped(strings.NewReader(body), 1<<20, 100)
	if err != nil || len(got) != 100 {
		t.Fatalf("limit 100: got %d bytes, err %v; want exactly the limit", len(got), err)
	}

	got, err = readCapped(strings.NewReader(body), -5, 1<<20)
	if err != nil || string(got) != body {
		t.Fatalf("negative hint: got %d bytes, err %v; want full body", len(got), err)
	}

	got, err = readCapped(strings.NewReader(""), 100, 100)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty: got %d bytes, err %v; want empty", len(got), err)
	}
}
