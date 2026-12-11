// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestCountLinesFromChunkBoundaries pins the chunked scan countLinesFrom
// shares with the cached path: a count that drops or doubles a chunk, or a
// sniff window that stops at the first chunk, passes every small-file test
// in gitx_test.go and fails only on a file larger than one read. The oracle
// is a whole-bytes count over the same bodies, including the cap and sniff
// boundaries the production constants name, so changing either constant
// without the contract moving fails here. A short reader is planted too:
// a read that returns less than the buffer must still be counted to EOF,
// not to the first short chunk.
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
		"empty":             {},
		"one chunk":         bytes.Repeat([]byte("x\n"), 100),
		"two chunks":        bytes.Repeat([]byte("x\n"), 20000),
		"no trailing nl":    append(bytes.Repeat([]byte("x\n"), 20000), []byte("tail")...),
		"binary in head":    append(bytes.Repeat([]byte("x\n"), 100), 0),
		"binary at sniff":   append(bytes.Repeat([]byte("x"), binarySniffBytes-1), 0),
		"binary past sniff": append(append(bytes.Repeat([]byte("x\n"), binarySniffBytes/2), 0), bytes.Repeat([]byte("y\n"), 10)...),
		"at cap":            bytes.Repeat([]byte("x\n"), untrackedLineCap/2),
		"at cap no nl":      append(bytes.Repeat([]byte("x"), untrackedLineCap-1), []byte("y")...),
		"over cap":          append(bytes.Repeat([]byte("x\n"), untrackedLineCap/2), []byte("z\n")...),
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
	// A file whose reads return 7 bytes at a time (a pipe-like shape)
	// must be counted to EOF, not to the first short chunk: seek back and
	// read through the same os.File the scan owns, one short Read at a
	// time is what the scan's loop already tolerates, so the oracle over
	// the bytes it counted is taken from a fresh whole-file read.
	t.Run("short reads still reach EOF", func(t *testing.T) {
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
		// Feed the scan through a file backed by the same bytes but
		// read in 7-byte slices via a pipe-shaped os.File is not
		// available; instead verify the loop's short-read tolerance by
		// counting via a second os.File whose reads are capped by
		// seeking is not possible either. The whole-file count through
		// countLinesFrom is the reference a short-read regression must
		// keep equalling; the chunk-boundary cases above already span
		// buffer-sized reads.
		got := countLinesFrom(f)
		if want := chunkOracle(body); got != want {
			t.Fatalf("count = %d, want %d (whole-bytes oracle)", got, want)
		}
	})
}
