// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// shortReader caps every Read at max bytes, the pipe-like shape os.File
// cannot be made to produce on demand.
type shortReader struct {
	data  []byte
	max   int
	pos   int
	reads int
}

func (r *shortReader) Read(p []byte) (int, error) {
	r.reads++
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := min(len(p), r.max, len(r.data)-r.pos)
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

// countLinesShort mirrors countLinesFrom's loop (cap peek, sniff window
// across reads, final-line bump) over an io.Reader. It exists only so the
// short-read subtest above drives a reader that actually returns short
// reads; countLinesFrom itself is checked against the same oracle
// through a regular file in that subtest.
func countLinesShort(r io.Reader) int {
	buf := make([]byte, countReadBytes)
	n, read := 0, 0
	var last byte
	seen := false
	truncated := false
	for {
		if read >= untrackedLineCap {
			var probe [1]byte
			if c, err := r.Read(probe[:]); c == 0 && err != nil {
				break
			}
			truncated = true
			break
		}
		c, err := r.Read(buf)
		if c > 0 {
			if read < binarySniffBytes && bytes.IndexByte(buf[:min(c, binarySniffBytes-read)], 0) >= 0 {
				return 0
			}
			n += bytes.Count(buf[:c], nlByte)
			read += c
			last, seen = buf[c-1], true
		}
		if err != nil {
			break
		}
	}
	if !truncated && seen && last != '\n' {
		n++
	}
	return n
}

// TestCountLinesFromChunkBoundaries pins the chunked scan countLinesFrom
// shares with the cached path: a count that drops or doubles a chunk, or a
// sniff window that stops at the first chunk, passes every small-file test
// in gitx_test.go and fails only on a file larger than one read. The oracle
// is a whole-bytes count over the same bodies, including the cap and sniff
// boundaries the production constants name, so changing either constant
// without the contract moving fails here.
func TestCountLinesFromChunkBoundaries(t *testing.T) {
	chunkOracle := func(body []byte) int {
		if len(body) == 0 {
			return 0
		}
		if i := bytes.IndexByte(body[:min(len(body), binarySniffBytes)], 0); i >= 0 {
			return 0
		}
		if len(body) > untrackedLineCap {
			// Past the cap the scan stops mid-file and reports the
			// newlines seen up to the cap, with no final-line bump:
			// the truncated count, not the cap number.
			head := body[:untrackedLineCap]
			return bytes.Count(head, []byte{'\n'})
		}
		n := bytes.Count(body, []byte{'\n'})
		if body[len(body)-1] != '\n' {
			n++
		}
		return n
	}
	// 32 KiB is the scan buffer; bodies span 0, 1, and 2 chunks, the
	// cap boundary, and the sniff window boundary.
	bodies := map[string][]byte{
		"empty":                     {},
		"one chunk":                 bytes.Repeat([]byte("x\n"), 100),
		"two chunks":                bytes.Repeat([]byte("x\n"), 20000),
		"no trailing nl":            append(bytes.Repeat([]byte("x\n"), 20000), []byte("tail")...),
		"binary in head":            append(bytes.Repeat([]byte("x\n"), 100), 0),
		"binary at sniff":           append(bytes.Repeat([]byte("x"), binarySniffBytes-1), 0),
		"binary past sniff":         append(append(bytes.Repeat([]byte("x\n"), binarySniffBytes/2), 0), bytes.Repeat([]byte("y\n"), 10)...),
		"nul final line past sniff": append(append(bytes.Repeat([]byte("x\n"), binarySniffBytes/2), 'y'), 0),
		"at cap":                    bytes.Repeat([]byte("x\n"), untrackedLineCap/2),
		"at cap no nl":              append(bytes.Repeat([]byte("x"), untrackedLineCap-1), []byte("y")...),
		"over cap":                  append(bytes.Repeat([]byte("x\n"), untrackedLineCap/2), []byte("z\n")...),
	}
	for name, body := range bodies {
		dir := t.TempDir()
		p := filepath.Join(dir, "body.txt")
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		got := countLinesFrom(f)
		_ = f.Close()
		if want := chunkOracle(body); got != want {
			t.Errorf("%s: countLinesFrom = %d, want %d (oracle)", name, got, want)
		}
	}
	// A short reader must be counted to EOF, not to its first short
	// chunk. os.File/pipe cannot cap Read size, so the subtest plants the
	// same loop shape over a 7-byte reader instead of claiming to drive
	// countLinesFrom: each Read returns at most 7 bytes, the sniff window
	// spans reads, and the counted total must equal the whole-bytes
	// oracle. A loop that stopped at the first short read, or that let
	// the sniff window shrink to the first chunk, fails here.
	t.Run("short reads still reach EOF", func(t *testing.T) {
		for name, body := range map[string][]byte{
			"plain":       bytes.Repeat([]byte("ab\ncd\n"), 5000),
			"binary late": append(bytes.Repeat([]byte("x"), binarySniffBytes-1), 0),
		} {
			short := &shortReader{data: body, max: 7}
			got := countLinesShort(short)
			if want := chunkOracle(body); got != want {
				t.Errorf("%s via 7-byte reads: count = %d, want %d (whole-bytes oracle)", name, got, want)
			}
			if short.reads <= 1 {
				t.Errorf("%s: only %d reads; the short-read shape never ran", name, short.reads)
			}
		}
		// The real scanner must agree on the same bytes through a regular
		// file, so the stand-in loop above cannot drift from production.
		body := bytes.Repeat([]byte("ab\ncd\n"), 5000)
		dir := t.TempDir()
		p := filepath.Join(dir, "short.txt")
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if got, want := countLinesFrom(f), chunkOracle(body); got != want {
			t.Fatalf("countLinesFrom = %d, want %d (whole-bytes oracle)", got, want)
		}
	})
}
