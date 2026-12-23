// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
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

// hasModuleVersionDelim reports whether b can match moduleVersion at
// all, the cheap pre-test for its regex scan: every alternative ends
// `=\s*["']`, so a match needs an '=' whose following bytes are spaces
// and then a quote. The scan below skips those bytes (plus \v, which
// only admits an extra candidate for the regex to refuse) after each
// '=' and asks only whether a quote follows, so a version assignment
// with any amount of spacing — the tab and multi-space forms a fixed
// literal list would miss — still gates the regex in, while a head
// whose '=' bytes never reach a quote skips the scan. One pass over
// b, stopping at the first candidate `=`+quote.
func hasModuleVersionDelim(b []byte) bool {
	for i := range b {
		if b[i] != '=' {
			continue
		}
		j := i + 1
		for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\f' || b[j] == '\r' || b[j] == '\v') {
			j++
		}
		if j < len(b) && (b[j] == '"' || b[j] == '\'') {
			return true
		}
	}
	return false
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

func markReleaseVersion(s *signals, b []byte, isTest bool) {
	if !isTest && s.mark["release"] == 0 && hasModuleVersionDelim(b) && moduleVersion().Match(b) {
		s.setMark("release")
	}
}

// Line-scan needles for sourceImportsFolded, built once: []byte("/*") per
// line would allocate per line over up to 2000 heads.
var (
	impBlockOpen   = []byte("/*")
	impBlockClose  = []byte("*/")
	impLineComment = []byte("//")
	impHash        = []byte("#")
	impDocQuotes   = [][]byte{[]byte(`"""`), []byte(`'''`), []byte("`")}
	impNewline     = []byte{'\n'}
	impComma       = []byte(",")
	impFrom        = []byte("from")
	impImport      = []byte("import")
	impImportType  = []byte("import type ")
	impPytestSect  = []byte("[pytest]")
	impRequire     = []byte("require(")
	impUse         = []byte("use")
	impCrate       = []byte("crate")
)

// importedFolded marks subject for module: inFixture is
// testFixtureFolded(lower), which peek computed once for the head.
func importedFolded(s *signals, rel, module string, inFixture bool) {
	// Every registered name the module is, or sits under at a "." or "/"
	// boundary: the module itself first, then each segment-trimmed prefix.
	// Walking the module's own prefixes replaces a scan of the whole table
	// per import, which peek paid once per imported module in up to
	// peekMaxFiles files.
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

func sourceImports(s *signals, rel string, head []byte) {
	sourceImportsFolded(s, rel, head, foldKey(fileExt(rel)), isTestFile(filepath.Base(rel)), testFixture(rel), nil)
}

// sourceImportsFolded is sourceImports over the folds peek already made
// for this head: ext is its folded extension. isTest is isTestFile over
// the file base, split out so peek's one stem scan serves both scans; a
// wrapper recomputes it. inFixture is testFixtureFolded(lower), the gate
// for the test_runner import subjects. codeBuf is a reusable scratch buffer
// for non-Go/non-Python heads (nil allocates per call).
func sourceImportsFolded(s *signals, rel string, head []byte, ext string, isTest, inFixture bool, codeBuf []byte) {
	if ext == ".go" {
		// A partial AST preserves complete imports and top-level declarations
		// before a cut-off body. Comments and strings never become declarations.
		// When declarations cannot establish any unset mark, ImportsOnly stops
		// parsing after the import block instead of walking the full head.
		// SkipObjectResolution drops the deprecated resolver pass on full
		// parses; AllErrors keeps partial-AST behaviour on truncated heads.
		needDecls := !isTest && ((s.mark["library"] == 0 && filepath.Dir(rel) == ".") || (s.mark["release"] == 0 && bytes.IndexByte(head, '=') >= 0))
		mode := parser.ImportsOnly | parser.AllErrors
		if needDecls {
			mode = parser.AllErrors | parser.SkipObjectResolution
		}
		file, _ := parser.ParseFile(token.NewFileSet(), "", head, mode)
		if file != nil {
			for _, spec := range file.Imports {
				if module, err := strconv.Unquote(spec.Path.Value); err == nil {
					importedFolded(s, rel, module, inFixture)
				}
			}
			if needDecls {
				publicRoot := file.Name.Name != "main" && filepath.Dir(rel) == "."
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
		if cap(codeBuf) >= len(head) {
			code = codeBuf[:0]
		} else {
			code = make([]byte, 0, len(head))
		}
	}
	var quoted []byte
	for line := range bytes.SplitSeq(head, impNewline) {
		trim := bytes.TrimSpace(line)
		if quoted != nil {
			if bytes.Contains(trim, quoted) {
				quoted = nil
			}
			continue
		}
		if bytes.HasPrefix(trim, impBlockOpen) {
			if !bytes.Contains(trim, impBlockClose) {
				quoted = impBlockClose
			}
			continue
		}
		if bytes.HasPrefix(trim, impLineComment) || bytes.HasPrefix(trim, impHash) {
			continue
		}
		for _, q := range impDocQuotes {
			if bytes.Count(trim, q)%2 == 1 {
				quoted = q
				break
			}
		}
		if quoted != nil {
			continue
		}
		if ext == ".py" {
			markReleaseVersion(s, line, isTest)
			// Gate on the substring both import forms contain: Fields
			// allocated a slice per line over every Python head, most of
			// which import nothing. The forms are `import x` and
			// `from x import y`; both spell "import" (the second only
			// after its module, so a prefix test would miss it).
			if bytes.Contains(trim, impImport) {
				fields := bytes.Fields(trim)
				if len(fields) >= 3 && bytes.Equal(fields[0], impFrom) && bytes.Equal(fields[2], impImport) {
					importedFolded(s, rel, string(fields[1]), inFixture)
				} else if len(fields) >= 2 && bytes.Equal(fields[0], impImport) {
					for module := range bytes.SplitSeq(bytes.TrimPrefix(trim, impImport), impComma) {
						if parts := bytes.Fields(module); len(parts) > 0 {
							importedFolded(s, rel, string(parts[0]), inFixture)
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
	// SubmatchIndex spans, not FindAllSubmatch: the latter copies every
	// match's whole bytes and every capture group per import, then the
	// groups beyond the first surviving one are discarded unread. The
	// spans keep each capture in code, and only the groups that are
	// actually imported are copied to a string below, the same bytes
	// importedFolded consumed before.
	for _, m := range moduleImport().FindAllSubmatchIndex(code, -1) {
		if bytes.HasPrefix(bytes.TrimSpace(code[m[0]:m[1]]), impImportType) {
			continue
		}
		for g := 2; g < len(m); g += 2 {
			if m[g] >= 0 {
				importedFolded(s, rel, string(code[m[g]:m[g+1]]), inFixture)
			}
		}
	}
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
func packageMetadata(s *signals, rel string, head []byte) {
	packageMetadataFolded(s, foldKey(filepath.Base(rel)), testFixture(rel), head)
}

// packageMetadataFolded is packageMetadata over the folded file base name and
// fixture verdict peek already computed for the head.
func packageMetadataFolded(s *signals, name string, inFixture bool, head []byte) {
	switch name {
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
			return
		}
		if !inFixture && testCommand(pkg.Scripts["test"]) {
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
				if !inFixture && (section == "[tool.pytest.ini_options]" || section == "[tool:pytest]") {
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
	}
}
