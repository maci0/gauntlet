// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"os"
	"strings"
	"testing"
)

// Package-level sinks, so no benchmarked call can be dropped as unused.
var (
	benchLines []Line
	benchText  string
)

// The classes a stream is made of, timed apart: each takes a different way
// through the scanners, and one pooled figure would hide a slower one.
func BenchmarkPush(b *testing.B) {
	for _, bc := range []struct {
		name, line string
		want       Kind
	}{
		{"plain", "The parser keeps one buffer per connection, so I will check how the reader hands it back.", Plain},
		{"plain_utf8", "Der Parser hält einen Puffer pro Verbindung, also prüfe ich, wie der Leser ihn zurückgibt.", Plain},
		{"tool", "Bash(go test ./internal/normalize -run TestClassify)", Tool},
		{"error", "internal/parser/reader.go:120:4: error: cannot use buf (variable of type []byte) as string", Error},
		{"gutter", "  ⎿  \x1b[2mread 240 lines from internal/parser/reader.go\x1b[0m", Tool},
		{"diff", "--- a/internal/parser/reader.go", DiffDel},
		{"long", strings.Repeat("var a=function(b){return b+1};", 1000), Plain},
		{"long_utf8", strings.Repeat("der Leser gibt den Puffer zurück; ", 1000), Plain},
	} {
		b.Run(bc.name, func(b *testing.B) {
			n := New(Config{MaxWidth: 2000})
			n.Push(bc.line)
			if got := n.Flush(); len(got) != 1 || got[0].Kind != bc.want {
				b.Fatalf("Push(%q) = %+v, want one line of kind %v", bc.line, got, bc.want)
			}
			b.SetBytes(int64(len(bc.line)))
			b.ReportAllocs()
			for b.Loop() {
				benchLines = n.Push(bc.line)
			}
		})
	}
	b.Run("noise", func(b *testing.B) {
		n := New(Config{})
		b.ReportAllocs()
		for b.Loop() {
			if benchLines = n.Push("⣾⣽⣻⢿ ▁▂▃▄▅▆▇█"); len(benchLines) != 0 {
				b.Fatalf("a spinner line came through: %+v", benchLines)
			}
		}
	})
}

func BenchmarkDisplay(b *testing.B) {
	for _, bc := range []struct{ name, in, want string }{
		{"clean", "internal/parser/reader.go: read 240 lines", "internal/parser/reader.go: read 240 lines"},
		{"utf8", "prüfe internal/größe.go: 240 Zeilen gelesen", "prüfe internal/größe.go: 240 Zeilen gelesen"},
		{"color", "\x1b[32mok\x1b[0m\tinternal/parser\t0.24s", "ok internal/parser 0.24s"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.SetBytes(int64(len(bc.in)))
			b.ReportAllocs()
			for b.Loop() {
				if benchText = Display(bc.in); benchText != bc.want {
					b.Fatalf("Display(%q) = %q, want %q", bc.in, benchText, bc.want)
				}
			}
		})
	}
}

func BenchmarkRedactHome(b *testing.B) {
	b.Setenv("HOME", "/home/alice")
	for _, bc := range []struct{ name, in, want string }{
		{"none", "read 240 lines from internal/parser/reader.go", "read 240 lines from internal/parser/reader.go"},
		{"hit", "read 240 lines from /home/alice/src/parser/reader.go", "read 240 lines from ~/src/parser/reader.go"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if benchText = RedactHome(bc.in); benchText != bc.want {
					b.Fatalf("RedactHome(%q) = %q, want %q", bc.in, benchText, bc.want)
				}
			}
		})
	}
}

func BenchmarkDocument(b *testing.B) {
	clean := strings.Repeat("Report each finding with its file and line.\n\n- Read the callers first.\n", 300)
	for _, bc := range []struct{ name, in, want string }{
		{"clean", clean, clean},
		{"tabs", "\tindented\n" + clean, " indented\n" + clean},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.SetBytes(int64(len(bc.in)))
			b.ReportAllocs()
			for b.Loop() {
				if benchText = Document(bc.in); len(benchText) != len(bc.want) {
					b.Fatalf("Document returned %d bytes, want %d", len(benchText), len(bc.want))
				}
			}
			if benchText != bc.want {
				b.Fatal("Document returned other text than the per-line form")
			}
		})
	}
}

// The destination is a file descriptor, as a terminal is, so the cost of each
// write to it is part of the figure.
func BenchmarkDisplayWriter(b *testing.B) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer null.Close()
	for _, bc := range []struct{ name, line string }{
		{"clean", "indexed internal/parser/reader.go: 24 functions, 9 types\n"},
		{"color", "\x1b[32mindexed\x1b[0m internal/parser/reader.go: 24 functions, 9 types\n"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			chunk := []byte(strings.Repeat(bc.line, 32<<10/len(bc.line)))
			w := NewDisplayWriter(null)
			b.SetBytes(int64(len(chunk)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := w.Write(chunk); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
