// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// An actual source import is stronger evidence than a dependency declaration.
// Manifests never establish an implemented HTTP, model, cache, or UI subject.
var importSubjects = map[string]string{
	"pytest": "test_runner", "unittest": "test_runner",
	"node:test": "test_runner", "bun:test": "test_runner",
	"vitest": "test_runner", "@jest/globals": "test_runner", "mocha": "test_runner",
	"fastapi": "http", "flask": "http", "starlette": "http",
	"django.http": "http", "django.urls": "http",
	"express": "http", "fastify": "http", "hono": "http",
	"axum": "http", "actix_web": "http",
	"github.com/gin-gonic/gin": "http", "github.com/labstack/echo": "http",
	"github.com/gofiber/fiber": "http",
	"openai":                   "model", "anthropic": "model", "ollama": "model",
	"@anthropic-ai/sdk": "model", "@google/genai": "model",
	"google.genai": "model", "google.generativeai": "model", "llama_cpp": "model",
	"github.com/openai/openai-go": "model", "github.com/anthropics/anthropic-sdk-go": "model",
	"github.com/sashabaranov/go-openai": "model",
	"redis":                             "cache", "ioredis": "cache", "pymemcache": "cache", "memcache": "cache",
	"github.com/redis/go-redis": "cache", "github.com/gomodule/redigo": "cache",
	"github.com/bradfitz/gomemcache": "cache",
	"sqlalchemy":                     "sql", "sqlite3": "sql", "psycopg": "sql", "psycopg2": "sql",
	"better-sqlite3": "sql", "pg": "sql", "@prisma/client": "sql", "django.db": "sql",
	"rusqlite": "sql", "sqlx": "sql", "database/sql": "sql",
	"numpy": "numeric", "scipy": "numeric",
	"github.com/charmbracelet/bubbletea": "tui", "textual": "tui",
	"prompt_toolkit": "tui", "ratatui": "tui",
}

// lazyRegexp compiles expr on first use: compiled at package init, every
// command pays for patterns only a file-signal scan reads.
func lazyRegexp(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

var moduleImport = lazyRegexp(`(?m)^\s*(?:import\s+(?:[\w{},*\s$]+\s+from\s+)?["']([^"']+)["']|(?:const|let|var)\s+[^=\n]+\s*=\s*(?:await\s+)?(?:require|@?import)\(\s*["']([^"']+)["']\s*\)|(?:use|extern\s+crate)\s+([a-zA-Z_]\w*))`)
var moduleVersion = lazyRegexp(`(?m)^(?:__version__\s*=|export\s+const\s+(?:VERSION|version)\s*=)\s*["'][^"'\r\n]+["']`)

// hasModuleVersionDelim is the cheap pre-test for moduleVersion, whose every
// alternative ends in `=\s*["']`.
func hasModuleVersionDelim(b []byte) bool {
	for {
		_, after, ok := bytes.Cut(b, impEqual)
		if !ok {
			return false
		}
		b = bytes.TrimLeft(after, " \t\n\f\r")
		if len(b) > 0 && (b[0] == '"' || b[0] == '\'') {
			return true
		}
	}
}

// mayImport gates moduleImport as hasModuleVersionDelim gates moduleVersion:
// every alternative spells "import", "require(", or "use" or "crate" with
// white space behind it.
func mayImport(b []byte) bool {
	return bytes.Contains(b, impImport) || bytes.Contains(b, impRequire) ||
		spacedAfter(b, impUse) || spacedAfter(b, impCrate)
}

// spacedAfter reports whether white space follows word anywhere in b.
func spacedAfter(b, word []byte) bool {
	for {
		_, after, ok := bytes.Cut(b, word)
		if !ok || len(after) == 0 {
			return false
		}
		if after[0] == ' ' || '\t' <= after[0] && after[0] <= '\r' {
			return true
		}
		b = after
	}
}

// mayContainVersion reports whether b holds "version" under strings.EqualFold
// (ASCII case folding plus U+017F LATIN SMALL LETTER LONG S for s).
func mayContainVersion(b []byte) bool {
	for i := 0; i+6 < len(b); i++ {
		if b[i]|0x20 != 'v' || b[i+1]|0x20 != 'e' || b[i+2]|0x20 != 'r' {
			continue
		}
		j := i + 3
		if b[j]|0x20 == 's' {
			j++
		} else if j+1 < len(b) && b[j] == 0xC5 && b[j+1] == 0xBF {
			j += 2
		} else {
			continue
		}
		if j+2 < len(b) && b[j]|0x20 == 'i' && b[j+1]|0x20 == 'o' && b[j+2]|0x20 == 'n' {
			return true
		}
	}
	return false
}

func isRegSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

func skipRegSpace(b []byte, i int) int {
	for i < len(b) && isRegSpace(b[i]) {
		i++
	}
	return i
}

// hasModuleVersionAt matches moduleVersion's grammar anchored at b[i:].
func hasModuleVersionAt(b []byte, i int) bool {
	rest := b[i:]
	var after int
	switch {
	case bytes.HasPrefix(rest, impPyVersion):
		after = skipRegSpace(b, i+len(impPyVersion))
	case bytes.HasPrefix(rest, impExport):
		j := skipRegSpace(b, i+len(impExport))
		if j == i+len(impExport) || !bytes.HasPrefix(b[j:], impConst) {
			return false
		}
		j += len(impConst)
		k := skipRegSpace(b, j)
		if k == j {
			return false
		}
		if bytes.HasPrefix(b[k:], impVersionUpper) || bytes.HasPrefix(b[k:], impVersionLower) {
			after = skipRegSpace(b, k+len(impVersionLower))
		} else {
			return false
		}
	default:
		return false
	}
	if after >= len(b) || b[after] != '=' {
		return false
	}
	j := skipRegSpace(b, after+1)
	if j >= len(b) || (b[j] != '"' && b[j] != '\'') {
		return false
	}
	j++
	start := j
	for j < len(b) && b[j] != '"' && b[j] != '\'' && b[j] != '\r' && b[j] != '\n' {
		j++
	}
	return j > start && j < len(b) && (b[j] == '"' || b[j] == '\'')
}

// hasModuleVersion matches `(?m)^(?:__version__\s*=|export\s+const\s+(?:VERSION|version)\s*=)\s*["'][^"'\r\n]+["']`
// without running the regexp engine.
func hasModuleVersion(b []byte) bool {
	for i := 0; i < len(b); {
		if (b[i] == '_' || b[i] == 'e') && hasModuleVersionAt(b, i) {
			return true
		}
		nl := bytes.IndexByte(b[i:], '\n')
		if nl < 0 {
			return false
		}
		i += nl + 1
	}
	return false
}

// nextField returns the next whitespace-delimited field in b and the remaining
// slice, matching bytes.Fields without allocating a slice of fields.
func nextField(b []byte) (field, rest []byte) {
	for len(b) > 0 {
		if b[0] < utf8.RuneSelf {
			if b[0] == ' ' || b[0] == '\t' || b[0] == '\n' || b[0] == '\v' || b[0] == '\f' || b[0] == '\r' {
				b = b[1:]
				continue
			}
			break
		}
		r, size := utf8.DecodeRune(b)
		if !unicode.IsSpace(r) {
			break
		}
		b = b[size:]
	}
	if len(b) == 0 {
		return nil, nil
	}
	for i := 0; i < len(b); {
		if b[i] < utf8.RuneSelf {
			if b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\v' || b[i] == '\f' || b[i] == '\r' {
				return b[:i], b[i:]
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if unicode.IsSpace(r) {
			return b[:i], b[i:]
		}
		i += size
	}
	return b, nil
}

func markReleaseVersion(s *signals, b []byte, isTest bool) {
	if !isTest && s.mark["release"] == 0 && hasModuleVersion(b) {
		s.setMark("release")
	}
}

// Line-scan needles for sourceImports, built once: []byte("/*") per
// line would allocate per line over up to 2000 heads.
var (
	impBlockOpen    = []byte("/*")
	impBlockClose   = []byte("*/")
	impLineComment  = []byte("//")
	impHash         = []byte("#")
	impDocQuotes    = [][]byte{[]byte(`"""`), []byte(`'''`), []byte("`")}
	impNewline      = []byte{'\n'}
	impComma        = []byte(",")
	impEqual        = []byte("=")
	impFrom         = []byte("from")
	impImport       = []byte("import")
	impImportType   = []byte("import type ")
	impPytestSect   = []byte("[pytest]")
	impRequire      = []byte("require(")
	impUse          = []byte("use")
	impCrate        = []byte("crate")
	impConst        = []byte("const")
	impLet          = []byte("let")
	impVar          = []byte("var")
	impAwait        = []byte("await")
	impExtern       = []byte("extern")
	impAtImport     = []byte("@import")
	impPackage      = []byte("package")
	impPyVersion    = []byte("__version__")
	impExport       = []byte("export")
	impVersionUpper = []byte("VERSION")
	impVersionLower = []byte("version")
)

func isImportClauseByte(c byte) bool {
	return isWordByte(c) || isRegSpace(c) || c == '{' || c == '}' || c == ',' || c == '*' || c == '$'
}

// matchModuleImportAt matches moduleImport's grammar anchored at line start code[pos:].
func matchModuleImportAt(code []byte, pos int) (end, modStart, modEnd int, isType, ok bool) {
	i := skipRegSpace(code, pos)
	if i >= len(code) {
		return 0, 0, 0, false, false
	}
	rest := code[i:]
	switch rest[0] {
	case 'i':
		if !bytes.HasPrefix(rest, impImport) {
			return 0, 0, 0, false, false
		}
		j := skipRegSpace(code, i+len(impImport))
		if j == i+len(impImport) || j >= len(code) {
			return 0, 0, 0, false, false
		}
		isType = bytes.HasPrefix(rest, impImportType)
		if code[j] == '"' || code[j] == '\'' {
			start := j + 1
			k := start
			for k < len(code) && code[k] != '"' && code[k] != '\'' {
				k++
			}
			if k > start && k < len(code) {
				return k + 1, start, k, isType, true
			}
			return 0, 0, 0, false, false
		}
		if !isImportClauseByte(code[j]) {
			return 0, 0, 0, false, false
		}
		runEnd := j
		for runEnd < len(code) && isImportClauseByte(code[runEnd]) {
			runEnd++
		}
		if runEnd >= len(code) || (code[runEnd] != '"' && code[runEnd] != '\'') {
			return 0, 0, 0, false, false
		}
		fEnd := runEnd
		for fEnd > j && isRegSpace(code[fEnd-1]) {
			fEnd--
		}
		if fEnd == runEnd || fEnd-j < 6 || string(code[fEnd-4:fEnd]) != "from" || !isRegSpace(code[fEnd-5]) {
			return 0, 0, 0, false, false
		}
		start := runEnd + 1
		k := start
		for k < len(code) && code[k] != '"' && code[k] != '\'' {
			k++
		}
		if k > start && k < len(code) {
			return k + 1, start, k, isType, true
		}
		return 0, 0, 0, false, false
	case 'c', 'l', 'v':
		var kw []byte
		switch {
		case bytes.HasPrefix(rest, impConst):
			kw = impConst
		case bytes.HasPrefix(rest, impLet):
			kw = impLet
		case bytes.HasPrefix(rest, impVar):
			kw = impVar
		default:
			return 0, 0, 0, false, false
		}
		j := skipRegSpace(code, i+len(kw))
		if j == i+len(kw) || j >= len(code) {
			return 0, 0, 0, false, false
		}
		eq := -1
		for p := j; p < len(code); p++ {
			if code[p] == '=' {
				eq = p
				break
			}
			if code[p] == '\n' {
				return 0, 0, 0, false, false
			}
		}
		if eq <= j {
			return 0, 0, 0, false, false
		}
		k := skipRegSpace(code, eq+1)
		if bytes.HasPrefix(code[k:], impAwait) {
			if m := skipRegSpace(code, k+len(impAwait)); m > k+len(impAwait) {
				k = m
			}
		}
		switch {
		case bytes.HasPrefix(code[k:], impRequire):
			k += len(impRequire)
		case bytes.HasPrefix(code[k:], impImport) && k+len(impImport) < len(code) && code[k+len(impImport)] == '(':
			k += len(impImport) + 1
		case bytes.HasPrefix(code[k:], impAtImport) && k+len(impAtImport) < len(code) && code[k+len(impAtImport)] == '(':
			k += len(impAtImport) + 1
		default:
			return 0, 0, 0, false, false
		}
		k = skipRegSpace(code, k)
		if k >= len(code) || (code[k] != '"' && code[k] != '\'') {
			return 0, 0, 0, false, false
		}
		start := k + 1
		m := start
		for m < len(code) && code[m] != '"' && code[m] != '\'' {
			m++
		}
		if m <= start || m >= len(code) {
			return 0, 0, 0, false, false
		}
		closeIdx := skipRegSpace(code, m+1)
		if closeIdx >= len(code) || code[closeIdx] != ')' {
			return 0, 0, 0, false, false
		}
		return closeIdx + 1, start, m, false, true
	case 'u':
		if !bytes.HasPrefix(rest, impUse) {
			return 0, 0, 0, false, false
		}
		j := skipRegSpace(code, i+len(impUse))
		if j == i+len(impUse) || j >= len(code) || !isWordStartByte(code[j]) {
			return 0, 0, 0, false, false
		}
		k := j + 1
		for k < len(code) && isWordByte(code[k]) {
			k++
		}
		return k, j, k, false, true
	case 'e':
		if !bytes.HasPrefix(rest, impExtern) {
			return 0, 0, 0, false, false
		}
		j := skipRegSpace(code, i+len(impExtern))
		if j == i+len(impExtern) || !bytes.HasPrefix(code[j:], impCrate) {
			return 0, 0, 0, false, false
		}
		j += len(impCrate)
		k := skipRegSpace(code, j)
		if k == j || k >= len(code) || !isWordStartByte(code[k]) {
			return 0, 0, 0, false, false
		}
		m := k + 1
		for m < len(code) && isWordByte(code[m]) {
			m++
		}
		return m, k, m, false, true
	default:
		return 0, 0, 0, false, false
	}
}

// scanModuleImports invokes fn for every module matched by moduleImport in code,
// skipping matches whose trimmed text begins with "import type ".
func scanModuleImports(code []byte, fn func(module []byte)) {
	for pos := 0; pos < len(code); {
		end, modStart, modEnd, isType, ok := matchModuleImportAt(code, pos)
		if ok {
			if !isType {
				fn(code[modStart:modEnd])
			}
			pos = end
			continue
		}
		nl := bytes.IndexByte(code[pos:], '\n')
		if nl < 0 {
			return
		}
		pos += nl + 1
	}
}

// skipGoTrivia skips whitespace and comments in b starting at i.
func skipGoTrivia(b []byte, i int, crossNL bool) (next int, sawNL, ok bool) {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r':
			i++
		case '\n':
			if !crossNL {
				return i, true, true
			}
			sawNL = true
			i++
		case '/':
			if i+1 >= len(b) {
				return i, sawNL, true
			}
			if b[i+1] == '/' {
				nl := bytes.IndexByte(b[i+2:], '\n')
				if nl < 0 {
					return len(b), sawNL, true
				}
				if !crossNL {
					return i + 2 + nl, true, true
				}
				sawNL = true
				i += 2 + nl + 1
				continue
			}
			if b[i+1] == '*' {
				end := bytes.Index(b[i+2:], impBlockClose)
				if end < 0 {
					return len(b), sawNL, false
				}
				if bytes.IndexByte(b[i+2:i+2+end], '\n') >= 0 {
					if !crossNL {
						return i, true, true
					}
					sawNL = true
				}
				i += 2 + end + 2
				continue
			}
			return i, sawNL, true
		default:
			return i, sawNL, true
		}
	}
	return i, sawNL, true
}

// scanGoImportSpec scans one optional-alias + string-literal Go import spec
// starting at b[i]. It returns ok=false on anything requiring full go/parser.
func scanGoImportSpec(b []byte, i int, fn func(module []byte)) (next int, ok bool) {
	if i >= len(b) {
		return i, false
	}
	if b[i] == '.' {
		i++
	} else if isWordStartByte(b[i]) {
		i++
		for i < len(b) && isWordByte(b[i]) {
			i++
		}
	} else if b[i] >= 0x80 {
		return i, false
	}
	var tokOK bool
	i, _, tokOK = skipGoTrivia(b, i, false)
	if !tokOK || i >= len(b) {
		return i, false
	}
	quote := b[i]
	if quote != '"' && quote != '`' {
		return i, false
	}
	start := i + 1
	end := bytes.IndexByte(b[start:], quote)
	if end < 0 {
		return i, false
	}
	lit := b[start : start+end]
	if quote == '"' && bytes.IndexAny(lit, "\\\n") >= 0 {
		return i, false
	}
	fn(lit)
	return start + end + 1, true
}

// scanGoImports reads the import block of a well-formed Go file head without
// allocating a token.FileSet or AST. Returns false on syntax requiring go/parser.
func scanGoImports(head []byte, fn func(module []byte)) bool {
	i, _, ok := skipGoTrivia(head, 0, true)
	if !ok || !bytes.HasPrefix(head[i:], impPackage) {
		return false
	}
	i += len(impPackage)
	if i >= len(head) || (head[i] != ' ' && head[i] != '\t' && head[i] != '\r' && head[i] != '/') {
		return false
	}
	i, _, ok = skipGoTrivia(head, i, false)
	if !ok || i >= len(head) || !isWordStartByte(head[i]) {
		return false
	}
	i++
	for i < len(head) && isWordByte(head[i]) {
		i++
	}
	i, sawNL, ok := skipGoTrivia(head, i, true)
	if !ok {
		return false
	}
	if i < len(head) && head[i] == ';' {
		i++
	} else if !sawNL && i < len(head) {
		return false
	}
	for {
		i, _, ok = skipGoTrivia(head, i, true)
		if !ok {
			return false
		}
		if i >= len(head) || !bytes.HasPrefix(head[i:], impImport) {
			return true
		}
		afterKw := i + len(impImport)
		if afterKw < len(head) && isWordByte(head[afterKw]) {
			return true
		}
		i, _, ok = skipGoTrivia(head, afterKw, false)
		if !ok || i >= len(head) {
			return false
		}
		if head[i] == '(' {
			i++
			for {
				i, _, ok = skipGoTrivia(head, i, true)
				if !ok || i >= len(head) {
					return false
				}
				if head[i] == ';' {
					i++
					continue
				}
				if head[i] == ')' {
					i++
					break
				}
				i, ok = scanGoImportSpec(head, i, fn)
				if !ok {
					return false
				}
				var endNL bool
				i, endNL, ok = skipGoTrivia(head, i, false)
				if !ok || i >= len(head) {
					return false
				}
				if head[i] == ';' {
					i++
				} else if head[i] != ')' && !endNL {
					return false
				}
			}
		} else {
			i, ok = scanGoImportSpec(head, i, fn)
			if !ok {
				return false
			}
		}
		i, sawNL, ok = skipGoTrivia(head, i, true)
		if !ok {
			return false
		}
		if i < len(head) && head[i] == ';' {
			i++
		} else if !sawNL && i < len(head) {
			return false
		}
	}
}

// imported marks the subject module stands for. A fixture's import runs no test
// of the project's own.
func imported(s *signals, module string, inFixture bool) {
	// Every registered name the module is, or sits under at a "." or "/"
	// boundary.
	for rest := module; ; {
		if subject, ok := importSubjects[rest]; ok && (subject != "test_runner" || !inFixture) {
			s.setMark(subject)
		}
		i := max(strings.LastIndexByte(rest, '.'), strings.LastIndexByte(rest, '/'))
		if i < 0 {
			return
		}
		rest = rest[:i]
	}
}

// importedBytes is the zero-allocation byte-slice form of imported.
func importedBytes(s *signals, module []byte, inFixture bool) {
	for rest := module; ; {
		if subject, ok := importSubjects[string(rest)]; ok && (subject != "test_runner" || !inFixture) {
			s.setMark(subject)
		}
		i := max(bytes.LastIndexByte(rest, '.'), bytes.LastIndexByte(rest, '/'))
		if i < 0 {
			return
		}
		rest = rest[:i]
	}
}

// findOddDocQuote returns the first delimiter in impDocQuotes with an odd
// count of non-overlapping occurrences in b, or nil.
func findOddDocQuote(b []byte) []byte {
	var dq, sq, bt int
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '"':
			if i+2 < len(b) && b[i+1] == '"' && b[i+2] == '"' {
				dq++
				i += 2
			}
		case '\'':
			if i+2 < len(b) && b[i+1] == '\'' && b[i+2] == '\'' {
				sq++
				i += 2
			}
		case '`':
			bt++
		}
	}
	if dq&1 == 1 {
		return impDocQuotes[0]
	}
	if sq&1 == 1 {
		return impDocQuotes[1]
	}
	if bt&1 == 1 {
		return impDocQuotes[2]
	}
	return nil
}

// sourceImports records what a source head's imports and top-level
// declarations say about it. codeBuf is a reusable scratch buffer for the
// languages the regexes read (nil allocates per call).
func sourceImports(s *signals, f file, head, codeBuf []byte) {
	ext, isTest, atRoot := f.ext, f.named, !strings.Contains(f.rel, "/")
	if ext == ".go" {
		// AllErrors keeps the complete imports and top-level declarations before
		// a cut-off body. When no declaration can set a mark still unset, the
		// fast import scanner skips go/parser entirely on well-formed heads.
		needDecls := !isTest && (s.mark["library"] == 0 && atRoot || (s.mark["release"] == 0 && bytes.IndexByte(head, '=') >= 0 && mayContainVersion(head)))
		if !needDecls && scanGoImports(head, func(module []byte) { importedBytes(s, module, f.fixture) }) {
			return
		}
		mode := parser.ImportsOnly | parser.AllErrors | parser.SkipObjectResolution
		if needDecls {
			mode = parser.AllErrors | parser.SkipObjectResolution
		}
		file, _ := parser.ParseFile(token.NewFileSet(), "", head, mode)
		if file != nil {
			for _, spec := range file.Imports {
				if module, err := strconv.Unquote(spec.Path.Value); err == nil {
					imported(s, module, f.fixture)
				}
			}
			if needDecls {
				publicRoot := file.Name.Name != "main" && atRoot
				for _, decl := range file.Decls {
					if fn, ok := decl.(*ast.FuncDecl); publicRoot && ok && fn.Name.IsExported() {
						s.setMark("library")
					}
					group, ok := decl.(*ast.GenDecl)
					if !ok {
						continue
					}
					for _, spec := range group.Specs {
						if kind, ok := spec.(*ast.TypeSpec); publicRoot && ok && kind.Name.IsExported() {
							s.setMark("library")
						}
						value, ok := spec.(*ast.ValueSpec)
						if !ok {
							continue
						}
						for i, name := range value.Names {
							if !strings.EqualFold(name.Name, "version") || i >= len(value.Values) {
								continue
							}
							if literal, ok := value.Values[i].(*ast.BasicLit); ok && literal.Kind == token.STRING {
								if text, err := strconv.Unquote(literal.Value); err == nil && text != "" {
									s.setMark("release")
								}
							}
						}
					}
				}
			}
		}
		return
	}
	if ext != ".py" && ext != ".js" && ext != ".mjs" && ext != ".ts" && ext != ".tsx" && ext != ".jsx" && ext != ".rs" && ext != ".zig" {
		return
	}
	// These languages use bounded declaration recognition, not full parsers.
	// Skip standalone block comments and docstrings before considering imports.
	// Filtered lines reuse codeBuf when it can hold the head so peek avoids
	// allocating a head-sized slice per file. Python scans line-by-line and
	// never appends to code.
	var code []byte
	if ext != ".py" {
		if cap(codeBuf) >= len(head)+1 {
			code = codeBuf[:0]
		} else {
			code = make([]byte, 0, len(head)+1)
		}
	}
	needRelease := !isTest && s.mark["release"] == 0
	var quoted []byte
	for line := range bytes.SplitSeq(head, impNewline) {
		trim := bytes.TrimSpace(line)
		if quoted != nil {
			if bytes.Contains(trim, quoted) {
				quoted = nil
			}
			continue
		}
		if len(trim) > 0 {
			c0 := trim[0]
			if c0 == '#' {
				continue
			}
			if c0 == '/' && len(trim) >= 2 {
				if trim[1] == '/' {
					continue
				}
				if trim[1] == '*' {
					if !bytes.Contains(trim, impBlockClose) {
						quoted = impBlockClose
					}
					continue
				}
			}
		}
		if q := findOddDocQuote(trim); q != nil {
			quoted = q
			continue
		}
		if ext == ".py" {
			if needRelease && hasModuleVersion(line) {
				s.setMark("release")
				needRelease = false
			}
			// The forms are `import x` and `from x import y`.
			if bytes.HasPrefix(trim, impFrom) {
				f0, r0 := nextField(trim)
				if bytes.Equal(f0, impFrom) {
					f1, r1 := nextField(r0)
					f2, _ := nextField(r1)
					if len(f1) > 0 && bytes.Equal(f2, impImport) {
						importedBytes(s, f1, f.fixture)
					}
				}
			} else if bytes.HasPrefix(trim, impImport) {
				f0, r0 := nextField(trim)
				if bytes.Equal(f0, impImport) && len(r0) > 0 {
					for module := range bytes.SplitSeq(r0, impComma) {
						if tok, _ := nextField(module); len(tok) > 0 {
							importedBytes(s, tok, f.fixture)
						}
					}
				}
			}
		} else {
			code = append(code, line...)
			code = append(code, '\n')
		}
	}
	if ext == ".py" {
		return
	}
	markReleaseVersion(s, code, isTest)
	if !mayImport(code) {
		return
	}
	scanModuleImports(code, func(module []byte) {
		importedBytes(s, module, f.fixture)
	})
}

func packageTarget(raw json.RawMessage) bool {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text != ""
	}
	var entries map[string]json.RawMessage
	return json.Unmarshal(raw, &entries) == nil && len(entries) > 0
}

// packageMetadata decodes complete JSON heads and recognizes bounded TOML/INI
// section declarations. A truncated JSON manifest supplies no invented fields.
// It reports whether f is a package manifest at all.
func packageMetadata(s *signals, f file, head []byte) bool {
	switch f.name {
	case "package.json", "plugin.json":
		var pkg struct {
			Version              string
			Private              bool
			Types                string
			Typings              string
			Exports              json.RawMessage
			Files                []string
			Bin                  json.RawMessage
			Dependencies         map[string]string
			DevDependencies      map[string]string
			PeerDependencies     map[string]string
			OptionalDependencies map[string]string
			Scripts              map[string]string
		}
		if json.Unmarshal(head, &pkg) != nil {
			return true
		}
		if !f.fixture && testCommand(pkg.Scripts["test"]) {
			s.setMark("test_runner")
		}
		if pkg.Version != "" {
			s.setMark("release")
		}
		if !pkg.Private && (pkg.Types != "" || pkg.Typings != "" || packageTarget(pkg.Exports)) {
			s.setMark("library")
		}
		if len(pkg.Files) > 0 {
			s.setMark("package")
		}
		if packageTarget(pkg.Bin) {
			s.setMark("cli")
		}
		if len(pkg.Dependencies)+len(pkg.DevDependencies)+len(pkg.PeerDependencies)+len(pkg.OptionalDependencies) > 0 {
			s.setMark("dependency")
		}
	case "pyproject.toml", "cargo.toml", "setup.cfg":
		section := ""
		for raw := range bytes.SplitSeq(head, impNewline) {
			line := string(bytes.TrimSpace(raw))
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				section = line
				if !f.fixture && (section == "[tool.pytest.ini_options]" || section == "[tool:pytest]") {
					s.setMark("test_runner")
				}
				if section == "[build-system]" || section == "[metadata]" {
					s.setMark("package")
				}
				continue
			}
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			if strings.TrimSpace(key) == "version" && strings.TrimSpace(value) != "" && (section == "[project]" || section == "[package]" || section == "[metadata]" || section == "[tool.poetry]") {
				s.setMark("release")
			}
			dependencySection := section == "[dependencies]" || section == "[dev-dependencies]" || section == "[build-dependencies]" || strings.HasPrefix(section, "[dependencies.") ||
				strings.HasPrefix(section, "[target.") && strings.HasSuffix(section, ".dependencies]") || section == "[project.optional-dependencies]" || section == "[dependency-groups]" || section == "[tool.poetry.dependencies]" ||
				strings.HasPrefix(section, "[tool.poetry.group.") && strings.HasSuffix(section, ".dependencies]")
			if dependencySection || section == "[project]" && strings.TrimSpace(key) == "dependencies" || section == "[options]" && strings.TrimSpace(key) == "install_requires" {
				s.setMark("dependency")
			}
		}
	default:
		return false
	}
	return true
}
