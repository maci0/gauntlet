// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A restored tree verified by listing rebuilds its derived index
// (see homeForWrite in index.go). A tree under a
// linked ancestor (/var on macOS, a home directory that is itself a link)
// still holds every journal, so the rebuild is allowed there; refusing it
// made the listing report a disagreement it could not repair. The journal
// directories here are planted by this test, as a restore extracts them.
func TestRestoredTreeBehindALinkedAncestorRebuildsItsIndex(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	state := filepath.Join(link, "state")
	base := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := runIDFor(base, 0x1f4)
	shard := filepath.Join(state, "runs", shardFromRunID(id))
	if err := os.MkdirAll(shard, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := `{"ev":"run_start","ts":"2026-08-25T13:15:00Z","dir":"/repo","version":"test","agents":["claude"]}
{"ev":"review_end","ts":"2026-08-25T13:16:00Z","dir":"/repo","review":"sec-review","status":"ok","loop":1}
`
	if err := os.WriteFile(filepath.Join(shard, id+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAUNTLET_HOME", state)

	// Open is still refused there: homeForWrite allows the linked ancestor
	// for the derived index alone, while journal creation goes through
	// MkdirAllPrivateDurable, which rejects the linked chain.
	if _, err := Open(runIDFor(base.Add(time.Hour), 0x1f5), base.Add(time.Hour)); err == nil {
		t.Fatal("a journal directory was created under a linked ancestor")
	}

	rows, err := Recent(10)
	if err != nil {
		t.Fatalf("listing a restored tree behind a linked ancestor: %v", err)
	}
	if len(rows) != 1 || rows[0].RunID != id {
		t.Fatalf("listing = %+v, want the run the archive held", rows)
	}
	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Journals != 1 || st.Rows != 1 || st.Disagreed != 0 {
		t.Fatalf("restored tree reports %+v, want the rebuilt index to agree with the journal", st)
	}
}

// The index is read backwards in pieces of recentChunk, so a line straddling a
// piece must come back whole and in its place.
func TestReadIndexAcrossPieces(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	const rows = 20000
	var b strings.Builder
	for i := range rows {
		fmt.Fprintf(&b, `{"run_id":"r%d","loops":1}`+"\n", i)
	}
	if b.Len() < 2*recentChunk {
		t.Fatalf("%d bytes of index never cross a piece", b.Len())
	}
	if err := os.WriteFile(indexPath(), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 3, 300, rows, rows + 1} {
		got, err := readIndex(n)
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		if len(got) != min(n, rows) {
			t.Fatalf("n=%d: got %d rows", n, len(got))
		}
		for i := range got {
			if want := fmt.Sprintf("r%d", rows-1-i); got[i].RunID != want {
				t.Fatalf("n=%d row %d: got %q, want %q", n, i, got[i].RunID, want)
			}
		}
	}
}

// A miss settles the duplicate check, so a needle lost at a chunk boundary
// leaves two rows for one run. Every case compares against bytes.Contains over
// the whole content.
func TestContainsNeedleAcrossChunks(t *testing.T) {
	needle := runIDNeedle("20260825T120000Z-0001")
	pad := func(n int) []byte {
		return append(bytes.Repeat([]byte("x"), n), needle...)
	}
	long := append(bytes.Repeat([]byte("y"), indexBufBytes+10), needle...)
	for _, tc := range []struct {
		name            string
		content, needle []byte
		step            int
	}{
		{"empty", nil, needle, 1},
		{"no needle", []byte("no needle here\n"), needle, 3},
		{"needle alone, a byte at a time", needle, needle, 1},
		{"needle ends the first chunk", pad(indexBufBytes - len(needle)), needle, 1 << 20},
		{"needle ends one past the first chunk", pad(indexBufBytes - len(needle) + 1), needle, 1 << 20},
		{"needle begins on the last byte of a chunk", pad(indexBufBytes - 1), needle, 1 << 20},
		{"needle begins the second chunk", pad(indexBufBytes), needle, 1 << 20},
		{"needle in the third chunk", pad(2 * indexBufBytes), needle, 1 << 20},
		{"many short rows first", append(bytes.Repeat([]byte("a\n"), indexBufBytes), needle...), needle, 4096},
		{"short reads split it", append([]byte("row\n"), needle...), needle, 2},
		{"a partial one precedes it", append(slices.Clone(needle[:len(needle)-1]), needle...), needle, 4},
		{"only a partial one", needle[:len(needle)-1], needle, 5},
		{"longer than the buffer", append([]byte("pre\n"), long...), long, 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := containsNeedle(&dripReader{data: tc.content, max: tc.step}, tc.needle)
			if err != nil {
				t.Fatal(err)
			}
			if want := bytes.Contains(tc.content, tc.needle); got != want {
				t.Errorf("containsNeedle = %v, want %v", got, want)
			}
		})
	}
}

// dripReader returns at most max bytes per Read, forcing the short-read
// shape a regular file almost never takes.
type dripReader struct {
	data []byte
	pos  int
	max  int
}

func (d *dripReader) Read(p []byte) (int, error) {
	if d.pos >= len(d.data) {
		return 0, io.EOF
	}
	n := min(d.max, len(p), len(d.data)-d.pos)
	copy(p, d.data[d.pos:d.pos+n])
	d.pos += n
	return n, nil
}

// The id is read without decoding the row only where that says the same.
func TestRowRunID(t *testing.T) {
	whole, err := marshalIndexLine(Summary{RunID: "20260102T030405Z-1f4", Args: []string{"--x={}"}})
	if err != nil {
		t.Fatal(err)
	}
	whole = bytes.TrimSpace(whole)
	brace := bytes.IndexByte(whole, '}') + 1
	for _, tc := range []struct{ line, want string }{
		{string(whole), "20260102T030405Z-1f4"},
		{string(whole[:len(whole)-1]), ""},
		{string(whole[:brace]), ""},
		{string(whole) + "}", ""},
		{`{"run_id":"a\u0062"}`, "ab"},
		{`{"loops":1,"run_id":"later"}`, "later"},
		{`{ "run_id": "spaced" }`, "spaced"},
		{`{"run_id":""}`, ""},
		{`{"run_id":7}`, ""},
		{`["run_id"]`, ""},
	} {
		if got := rowRunID([]byte(tc.line)); got != tc.want {
			t.Errorf("rowRunID(%s) = %q, want %q", tc.line, got, tc.want)
		}
	}
}
