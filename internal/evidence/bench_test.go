// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The file half of a suggestion, without the git reads beside it: classify
// every path, pick the heads to read, read them, and run every scan. The large
// tree has more sources than the head budget and mostly files that are never
// opened, as a repository with assets does.
func BenchmarkScanFiles(b *testing.B) {
	sources := []struct{ name, head, body string }{
		{"handler.go", "package api\n\nimport (\n\t\"database/sql\"\n\t\"net/http\"\n)\n\n// Serve answers one request.\nfunc Serve(w http.ResponseWriter, r *http.Request) {\n\trows, err := db.Query(\"SELECT id FROM orders\")\n\tif err != nil {\n\t\thttp.Error(w, err.Error(), 500)\n\t}\n\tdefer rows.Close()\n}\n",
			"\nfunc helper() int { total := 0; for i := range 10 { total += i }; return total }\n"},
		{"order.py", "from sqlalchemy import select\nimport redis\n\nclass Order:\n    \"\"\"One order.\"\"\"\n    def approve(self):\n        if self.status == REJECTED:\n            raise InvalidOrder()\n",
			"\ndef helper(n):\n    # Adds one.\n    return n + 1\n"},
		{"view.tsx", "import React from 'react'\nimport { useQuery } from '@tanstack/react-query'\n\nexport function View() {\n  const [open, setOpen] = useState(false)\n  return <button onClick={() => setOpen(!open)}>Open</button>\n}\n",
			"\nconst helper = (n: number) => n + 1 // adds one\n"},
		{"lib.rs", "use std::sync::Mutex;\n\npub struct Pool { free: Mutex<Vec<Conn>> }\n\nimpl Pool {\n    pub fn take(&self) -> Option<Conn> { self.free.lock().unwrap().pop() }\n}\n",
			"\nfn helper(n: u32) -> u32 { n + 1 }\n"},
		{"order_test.go", "package api\n\nimport \"testing\"\n\nfunc TestServe(t *testing.T) { t.Parallel() }\n",
			"\nfunc helper(t *testing.T) { t.Helper() }\n"},
		{"Makefile", "CFLAGS += -O2 -march=native\n\ntest:\n\tgo test ./...\n",
			"\nobj.o: obj.c\n\t$(CC) $(CFLAGS) -c obj.c\n"},
	}
	for _, size := range []struct {
		name            string
		sources, assets int
	}{
		{"small", 60, 40},
		{"large", 2 * peekMaxFiles, 6 * peekMaxFiles},
	} {
		b.Run(size.name, func(b *testing.B) {
			root := b.TempDir()
			var paths []string
			for i := range size.sources {
				src := sources[i%len(sources)]
				rel := fmt.Sprintf("pkg%03d/sub%d/%s", i/len(sources), i%3, src.name)
				full := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					b.Fatal(err)
				}
				text := src.head + strings.Repeat(src.body, peekBytes/len(src.body))
				if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
					b.Fatal(err)
				}
				paths = append(paths, rel)
			}
			for i := range size.assets {
				paths = append(paths, fmt.Sprintf("Assets/Größe%02d/tile_%05d.png", i%40, i))
			}
			b.ReportAllocs()
			for b.Loop() {
				s := freshSignals()
				for _, rel := range paths {
					record(&s, rel)
				}
				if err := peek(root, slices.Clone(paths), &s, []string{"comptime"}); err != nil {
					b.Fatal(err)
				}
				if s.mark["sql"] == 0 || s.mark["simd"] == 0 || s.mark["test_contract"] == 0 {
					b.Fatalf("the scan recorded %v", s.mark)
				}
			}
		})
	}
}
