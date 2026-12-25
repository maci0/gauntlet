// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"
)

func TestScanModuleImportsMatchesRegexp(t *testing.T) {
	cases := []string{
		"",
		"import 'express'",
		`import "fastify"`,
		"  import { a, b } from 'vitest'\n",
		"import * as fs from \"node:fs\"\n",
		"import type { Foo } from 'express'\n",
		"import {\n  a,\n  b,\n} from '@tanstack/react-query'\n",
		"const x = require('redis')\n",
		"let y = await import(\"openai\")\n",
		"var z = @import( 'std' )\n",
		"const a = b = require('ioredis')\n",
		"const bad =\n  require('redis')\n",
		"use std::sync::Mutex;\n",
		"extern crate actix_web;\n",
		"  extern   crate   axum;\n",
		"import 'a'\nimport 'b'\nuse tokio;\n",
		"import { from } from 'hono'\n",
		"import from 'nope'\n",
		"import ''\n",
		"use 123\n",
		"user foo\n",
		"\n\n  import\n  'bun:test'\n",
		"const c = awaitrequire('redis')\n",
		`import "mixed'`,
		"const c = require('missing-close\n",
	}
	re := moduleImport()
	for _, tc := range cases {
		code := []byte(tc)
		var want []string
		for _, m := range re.FindAllSubmatchIndex(code, -1) {
			if bytes.HasPrefix(bytes.TrimSpace(code[m[0]:m[1]]), impImportType) {
				continue
			}
			for g := 2; g < len(m); g += 2 {
				if m[g] >= 0 {
					want = append(want, string(code[m[g]:m[g+1]]))
				}
			}
		}
		var got []string
		scanModuleImports(code, func(mod []byte) {
			got = append(got, string(mod))
		})
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %v, want %v", tc, got, want)
		}
	}
}

func TestScanGoImportsMatchesParser(t *testing.T) {
	cases := []struct {
		src      string
		wantFast bool
	}{
		{"package p\n\nimport \"database/sql\"\n", true},
		{"package p\nimport (\n\t\"fmt\"\n\talias \"net/http\"\n\t. \"os\"\n\t_ \"time\"\n\t`strings`\n)\nfunc f() {}\n", true},
		{"// lead\n/* block */\npackage main; import \"fmt\"; func main() {}\n", true},
		{"package p\nimport ( \"a\"; \"b\" )\n", true},
		{"package p\nimport (\n\t// comment\n\t\"a\" // trailing\n\t/* mid */ \"b\"\n)\n", true},
		{"package p\nfunc f() {}\n", true},
		{"package p\nimport \"a\"\nimport \"b\"\n", true},
		{"package p\nimport (\n)\n", true},
		{"package p\nimport \"fmt\\x20\"\n", false},
		{"package p\n/* unterminated", false},
		{"package p\nimport \"unterminated", false},
		{"package\np\n", false},
		{"", false},
	}
	for _, tc := range cases {
		head := []byte(tc.src)
		var got []string
		ok := scanGoImports(head, func(mod []byte) {
			got = append(got, string(mod))
		})
		if ok != tc.wantFast {
			t.Errorf("%q: ok=%v, want %v", tc.src, ok, tc.wantFast)
			continue
		}
		if !ok {
			continue
		}
		var want []string
		file, _ := parser.ParseFile(token.NewFileSet(), "", head, parser.ImportsOnly|parser.AllErrors|parser.SkipObjectResolution)
		if file != nil {
			for _, spec := range file.Imports {
				if mod, err := strconv.Unquote(spec.Path.Value); err == nil {
					want = append(want, mod)
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %v, want %v", tc.src, got, want)
		}
	}
}

func TestTestCommandBytesMatchesString(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"@-+env FOO=1 npx vitest run",
		"go test ./...",
		"go build ./...",
		"uv run pytest -q",
		"poetry exec python3 -m unittest discover",
		"pnpm run --silent jest",
		"npm exec mocha",
		"node --experimental-vm-modules --test foo.js",
		"node foo.js --test",
		"/usr/bin/pytest/",
		"env FOO=bar",
		"uv run",
		"cargo test --workspace",
		"bun test",
		"deno test",
		"python -m pytest",
		"python -m other",
		"echo go test",
		"$(CC) $(CFLAGS) -c obj.c",
	}
	for _, tc := range cases {
		want := testCommand(tc)
		got := testCommandBytes([]byte(tc))
		if got != want {
			t.Errorf("%q: got %v, want %v", tc, got, want)
		}
	}
}
