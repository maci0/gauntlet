// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A restored tree verified by listing rebuilds its derived index
// (rebuildIndex via Recent; see homeForWrite in index.go). A tree under a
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

// TestIndexHasNeedleFindsEveryNeedle pins the chunked prefilter to the
// scalar reference it stands in for: indexHasNeedle streams indexBufBytes
// chunks with a len(needle)-1 overlap, and a caller treats a miss as
// settled (indexNamesRun returns false without the line walk), so a
// needle lost at a chunk boundary, or an offset off by one, must not
// pass. Every case compares against bytes.Index over the whole content,
// and lineStartBefore must land on the line holding the hit.
// readIndexWindow must agree with parseTail over every window shape:
// piece boundaries inside lines, a window head inside a line, and a
// window covering the whole file. The window is read in recentChunk
// pieces, so a line straddling a piece is the case parseTail over the
// whole window cannot see.
func TestReadIndexWindowMatchesParseTail(t *testing.T) {
	line := func(id string) string {
		return `{"run_id":"` + id + `","loops":1}`
	}
	var b strings.Builder
	for i := range 20000 {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line("r" + fmt.Sprint(i)))
	}
	b.WriteString("\n")
	content := []byte(b.String())
	path := filepath.Join(t.TempDir(), "index.jsonl")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, n := range []int{1, 3, 17, 300, 1000} {
		got, enough, err := readIndexWindow(f, 0, int64(len(content)), n)
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		want, wantEnough := parseTail(content, false, n)
		if enough != wantEnough || len(got) != len(want) {
			t.Fatalf("n=%d: got %d enough=%v, want %d enough=%v", n, len(got), enough, len(want), wantEnough)
		}
		for i := range want {
			if got[i].RunID != want[i].RunID {
				t.Fatalf("n=%d row %d: got %q, want %q", n, i, got[i].RunID, want[i].RunID)
			}
		}
	}
	// A mid-line window start drops the head fragment, as parseTail does.
	start := int64(recentChunk + 7)
	got, _, err := readIndexWindow(f, start, int64(len(content)), 5)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := parseTail(content[start:], true, 5)
	if len(got) != len(want) {
		t.Fatalf("mid-line start: got %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].RunID != want[i].RunID {
			t.Fatalf("mid-line start row %d: got %q, want %q", i, got[i].RunID, want[i].RunID)
		}
	}
}

func TestIndexHasNeedleFindsEveryNeedle(t *testing.T) {
	needle := runIDNeedle("20260825T120000Z-0001")
	if needle == nil {
		t.Fatal("a valid run id has no needle")
	}
	line := func(pad int) []byte {
		return append(append([]byte{}, bytes.Repeat([]byte("x"), pad)...), needle...)
	}
	cases := [][]byte{
		{},
		[]byte("no needle here\n"),
		needle,
		append(line(0), '\n'),
		// Needle ending exactly at the buffer end, starting after it,
		// and straddling it: the three alignments the carry exists for.
		line(indexBufBytes - len(needle)),
		append(line(indexBufBytes-len(needle)-1), '\n'),
		append(line(indexBufBytes), '\n'),
		append(line(indexBufBytes-1), '\n'),
		append(append(line(indexBufBytes-3), '\n'), []byte("tail\n")...),
		append(bytes.Repeat([]byte("a\n"), indexBufBytes), line(0)...),
		append(bytes.Repeat([]byte("b"), indexBufBytes+100), '\n'),
		// Needle starting one byte before the boundary: its first
		// byte fills chunk 1's last slot, so only a full carry of
		// len(needle)-1 keeps needle[1:] contiguous with it.
		append(append([]byte("row\n"), line(indexBufBytes-5)...), '\n'),
		// No prefix: needle starts at indexBufBytes-1, so chunk 1 ends
		// with needle[:1] and chunk 2 must carry it to find the rest.
		line(indexBufBytes - 1),
		line(2 * indexBufBytes),
	}
	for ci, content := range cases {
		want := bytes.Index(content, needle)
		path := filepath.Join(t.TempDir(), "index.jsonl")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		hit, at, err := indexHasNeedle(f, needle)
		if err != nil {
			t.Fatalf("case %d: %v", ci, err)
		}
		f.Close()
		if want < 0 {
			if hit {
				t.Errorf("case %d: hit at %d, want miss", ci, at)
			}
			continue
		}
		if !hit || at != int64(want) {
			t.Errorf("case %d: indexHasNeedle = hit %v at %d, want hit at %d", ci, hit, at, want)
			continue
		}
		// lineStartBefore must land on the start of the line holding the
		// hit: the caller seeks there and confirms with indexLines.
		f2, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		start, err := lineStartBefore(f2, at)
		f2.Close()
		if err != nil {
			t.Fatalf("case %d: lineStartBefore: %v", ci, err)
		}
		wantStart := int64(bytes.LastIndexByte(content[:want], '\n') + 1)
		if start != wantStart {
			t.Errorf("case %d: lineStartBefore = %d, want %d", ci, start, wantStart)
		}
	}
	// A needle longer than the buffer is still found whole: the buffer
	// grows to hold it, per indexHasNeedle's doc.
	long := bytes.Repeat([]byte("y"), indexBufBytes+10)
	content := append(append([]byte{}, long...), needle...)
	if want := bytes.Index(content, needle); want < 0 {
		t.Fatal("fixture has no needle")
	} else {
		path := filepath.Join(t.TempDir(), "index.jsonl")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		hit, at, err := indexHasNeedle(f, needle)
		f.Close()
		if err != nil || !hit || at != int64(want) {
			t.Errorf("long needle: hit %v at %d err %v, want hit at %d", hit, at, err, want)
		}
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

// TestIndexHasNeedleShortReads pins the chunked prefilter under short
// reads: a miss is settled without the line walk (indexNamesRun), so a
// needle split across short reads, a stale pooled tail, or an offset
// counted from buffer slots rather than bytes read must not report a
// miss, a hit at the wrong offset, or a hit assembled from a previous
// scan's recycled buffer. The scalar reference is bytes.Index over the
// whole content, and every case also runs against a pooled buffer
// pre-filled with a stale needle so a search past buf[:overlap+n]
// shows as a phantom hit.
func TestIndexHasNeedleShortReads(t *testing.T) {
	needle := runIDNeedle("20260825T120000Z-0001")
	if needle == nil {
		t.Fatal("a valid run id has no needle")
	}
	stale := make([]byte, indexBufBytes)
	for i := range stale {
		stale[i] = 'z'
	}
	copy(stale, needle)
	bp := indexScanBufs.New().(*[]byte)
	copy(*bp, stale)
	indexScanBufs.Put(bp)

	cases := []struct {
		name    string
		content []byte
		step    int
	}{
		{"empty", nil, 1},
		{"no needle", []byte("no needle here\n"), 3},
		{"whole needle one byte at a time", append([]byte{}, needle...), 1},
		{"needle split across drips", append(append([]byte("row\n"), needle...), '\n'), 2},
		{"needle after short prefix", append(bytes.Repeat([]byte("ab"), 40), needle...), 7},
		{"needle at end", append(bytes.Repeat([]byte("x"), 100), needle...), 13},
		{"two needles first wins", append(append([]byte{}, needle...), needle...), 5},
		{"partial then real", append(append([]byte{}, needle[:len(needle)-1]...), needle...), 4},
	}
	for _, tc := range cases {
		want := bytes.Index(tc.content, needle)
		hit, at, err := indexHasNeedle(&dripReader{data: tc.content, max: tc.step}, needle)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if want < 0 {
			if hit {
				t.Errorf("%s: hit at %d from a stale pooled tail, want miss", tc.name, at)
			}
			continue
		}
		if !hit || at != int64(want) {
			t.Errorf("%s: indexHasNeedle = hit %v at %d, want hit at %d (step %d)", tc.name, hit, at, want, tc.step)
		}
	}
	longNeedle := append(bytes.Repeat([]byte("y"), indexBufBytes+10), needle...)
	content := append(append([]byte("pre\n"), longNeedle...), '\n')
	want := bytes.Index(content, longNeedle)
	hit, at, err := indexHasNeedle(&dripReader{data: content, max: 4096}, longNeedle)
	if err != nil || !hit || at != int64(want) {
		t.Errorf("long needle over drips: hit %v at %d err %v, want hit at %d", hit, at, err, want)
	}
}
