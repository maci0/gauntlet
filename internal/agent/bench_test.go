// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"bytes"
	"strings"
	"testing"
)

// The runner asks this of every line an agent prints, and nearly all of them
// carry no usage.
func BenchmarkMayCarryUsage(b *testing.B) {
	for _, bc := range []struct {
		name, line string
		want       bool
	}{
		{"miss", "The parser keeps one buffer per connection, so I will look at how the reader hands it back.", false},
		{"miss_utf8", "Der Parser hält einen Puffer pro Verbindung, also prüfe ich, wie der Leser ihn zurückgibt.", false},
		{"hit", "input 12,345 output 678 total tokens used: 13,023", true},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.SetBytes(int64(len(bc.line)))
			b.ReportAllocs()
			for b.Loop() {
				if MayCarryUsage(bc.line) != bc.want {
					b.Fatalf("MayCarryUsage(%q) = %v", bc.line, !bc.want)
				}
			}
		})
	}
}

// benchTail is a full retained tail of ordinary output, ended by last.
func benchTail(last string) []byte {
	const line = "internal/parser/reader.go:120: the reader returns the buffer before the copy ends\n"
	tail := bytes.Repeat([]byte(line), TailBytes/len(line))
	return append(tail, last...)
}

func BenchmarkParseUsage(b *testing.B) {
	for _, bc := range []struct {
		name, last string
		want       int
	}{
		{"none", "RESULT: changed=3\n", 0},
		{"tokens", "tokens used: 12,345\n", 12345},
	} {
		b.Run(bc.name, func(b *testing.B) {
			tail := benchTail(bc.last)
			b.SetBytes(int64(len(tail)))
			b.ReportAllocs()
			for b.Loop() {
				if got := ParseUsage(tail).Reported(); got != bc.want {
					b.Fatalf("Reported = %d, want %d", got, bc.want)
				}
			}
		})
	}
}

func BenchmarkParseSkip(b *testing.B) {
	for _, bc := range []struct {
		name, last string
		want       bool
	}{
		{"changed", "RESULT: changed=3\n", false},
		{"skipped", "RESULT: skipped (no HTTP surface)\n", true},
	} {
		b.Run(bc.name, func(b *testing.B) {
			tail := benchTail(bc.last)
			b.SetBytes(int64(len(tail)))
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := ParseSkip(tail); ok != bc.want {
					b.Fatalf("ParseSkip ok = %v, want %v", ok, bc.want)
				}
			}
		})
	}
}

// Every emitted line goes through the ring; a line longer than it is the rare
// minified file.
func BenchmarkTailWriteLine(b *testing.B) {
	for _, bc := range []struct{ name, line string }{
		{"line", "internal/parser/reader.go:120: the reader returns the buffer before the copy ends"},
		{"past_size", strings.Repeat("x", TailBytes+1)},
	} {
		b.Run(bc.name, func(b *testing.B) {
			tail := NewTail(TailBytes)
			b.SetBytes(int64(len(bc.line)))
			b.ReportAllocs()
			for b.Loop() {
				tail.WriteLine(bc.line)
			}
			if got := tail.Bytes(); len(got) == 0 || got[len(got)-1] != '\n' {
				b.Fatalf("the tail holds %d bytes and does not end a line", len(got))
			}
		})
	}
}
