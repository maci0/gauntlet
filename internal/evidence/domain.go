// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"path/filepath"
	"strings"
)

// nonCodeOpener marks the five bytes that can begin a comment or quoted
// literal in maskNonCodeInto. A table lookup replaces the 5-way branch in
// the hot ordinary-code scan.
var nonCodeOpener = [256]bool{
	'"':  true,
	'\'': true,
	'`':  true,
	'#':  true,
	'/':  true,
}

var (
	blockCommentEnd = []byte("*/")
	tripleDoubleEnd = []byte(`"""`)
	tripleSingleEnd = []byte(`'''`)
)

// Domain evidence must come from implementation, not README vocabulary,
// manifest descriptions, test fixtures, comments, or strings. This bounded
// lexical pass masks comments and quoted text before recognizing identifiers;
// it is a hint of domain behavior, not a parser or proof of an invariant.
//
// maskNonCode replaces every comment and quoted literal with one space:
// /*...*/ (or to EOF), //... and #... to end of line, triple-quoted
// strings (or to EOF), "..." with backslash escapes, '...' with backslash
// escapes, and `...` to the next backtick (or EOF). Hand-scanned: the
// regex this replaced was ~72% of the domain scan's CPU (pprof on
// BenchmarkDomainSignals), and no other consumer needs the match spans.
// Triple-quote openers win over their single-quote forms, as the regex
// alternation ordered them. One deliberate departure: a single-quoted
// literal whose last byte before EOF is a backslash (an escape with
// nothing after it) is not a literal at all — the regex's (?:\\.|...) star
// cannot consume that byte, so the branch failed and the text passed
// through verbatim. Reproducing that failure would leave a truncated
// escape's tail readable as code, so the scan masks to EOF instead.
func maskNonCode(head []byte) []byte {
	return maskNonCodeInto(make([]byte, 0, len(head)), head)
}

func maskNonCodeInto(dst, head []byte) []byte {
	// Every branch emits at most one byte per input byte consumed (a
	// comment or literal span collapses to a single space), so the mask
	// never outgrows the head: reuse dst when it fits instead of
	// allocating a fresh 4 KiB buffer per peeked file.
	out := dst[:0]
	if cap(out) < len(head) {
		out = make([]byte, 0, len(head))
	}
	for i := 0; i < len(head); {
		c := head[i]
		if !nonCodeOpener[c] {
			j := i + 1
			for j < len(head) && !nonCodeOpener[head[j]] {
				j++
			}
			out = append(out, head[i:j]...)
			i = j
			continue
		}
		// Line comments: // and # run to the newline, which is kept (it is
		// not part of either branch in the regex).
		if c == '#' || c == '/' && i+1 < len(head) && head[i+1] == '/' {
			out = append(out, ' ')
			// To the newline (kept, as before) or EOF, found by the
			// assembly IndexByte instead of a per-byte walk.
			if idx := bytes.IndexByte(head[i:], '\n'); idx >= 0 {
				i += idx
			} else {
				i = len(head)
			}
			continue
		}
		// Block comment: to */ or EOF.
		if c == '/' && i+1 < len(head) && head[i+1] == '*' {
			out = append(out, ' ')
			i += 2
			if idx := bytes.Index(head[i:], blockCommentEnd); idx >= 0 {
				i += idx + 2
			} else {
				i = len(head)
			}
			continue
		}
		// Triple-quoted strings: to the closing triple or EOF.
		if c == '"' && i+2 < len(head) && head[i+1] == '"' && head[i+2] == '"' {
			out = append(out, ' ')
			i += 3
			if idx := bytes.Index(head[i:], tripleDoubleEnd); idx >= 0 {
				i += idx + 3
			} else {
				i = len(head)
			}
			continue
		}
		if c == '\'' && i+2 < len(head) && head[i+1] == '\'' && head[i+2] == '\'' {
			out = append(out, ' ')
			i += 3
			if idx := bytes.Index(head[i:], tripleSingleEnd); idx >= 0 {
				i += idx + 3
			} else {
				i = len(head)
			}
			continue
		}
		// Double/single quoted: backslash escapes the next byte; an
		// unterminated literal runs to EOF, including one ending on a
		// lone backslash (see the departure note above).
		if c == '"' || c == '\'' {
			out = append(out, ' ')
			q := c
			i++
			for i < len(head) {
				if head[i] == '\\' {
					i += 2
					continue
				}
				if head[i] == q {
					i++
					break
				}
				i++
			}
			continue
		}
		// Backtick raw string: no escapes, to the next backtick or EOF.
		if c == '`' {
			out = append(out, ' ')
			i++
			if idx := bytes.IndexByte(head[i:], '`'); idx >= 0 {
				i += idx + 1
			} else {
				i = len(head)
			}
			continue
		}
		// Lone '/' (not // or /*): copy it and any following ordinary run.
		j := i + 1
		for j < len(head) && !nonCodeOpener[head[j]] {
			j++
		}
		out = append(out, head[i:j]...)
		i = j
	}
	return out
}

// isDomainPath matches the former domainPath regex:
// `(?:^|/)(?:domain|domains|aggregates?|value[_-]?objects?|bounded[_-]?contexts?)(?:/|$)`.
func isDomainPath(lowerPath string) bool {
	for p := lowerPath; ; {
		idx := strings.IndexByte(p, '/')
		seg := p
		if idx >= 0 {
			seg = p[:idx]
		}
		switch seg {
		case "domain", "domains",
			"aggregate", "aggregates",
			"valueobject", "valueobjects", "value_object", "value_objects", "value-object", "value-objects",
			"boundedcontext", "boundedcontexts", "bounded_context", "bounded_contexts", "bounded-context", "bounded-contexts":
			return true
		}
		if idx < 0 {
			return false
		}
		p = p[idx+1:]
	}
}

func isTacticalSep(c byte) bool {
	return c == '/' || c == '.' || c == '_' || c == '-'
}

// isTacticalPath matches the former tacticalPath regex:
// `(?:^|[/._-])(?:aggregates?|value[_-]?objects?|domain[_-]?events?|bounded[_-]?contexts?)(?:[/._-]|$)`.
func isTacticalPath(lowerPath string) bool {
	n := len(lowerPath)
	for i := 0; i < n; {
		if i > 0 && !isTacticalSep(lowerPath[i-1]) {
			i++
			continue
		}
		rem := lowerPath[i:]
		var end int
		switch rem[0] {
		case 'a':
			if strings.HasPrefix(rem, "aggregate") {
				end = 9
				if end < len(rem) && rem[end] == 's' {
					end++
				}
			}
		case 'v':
			if strings.HasPrefix(rem, "value") {
				j := 5
				if j < len(rem) && (rem[j] == '_' || rem[j] == '-') {
					j++
				}
				if strings.HasPrefix(rem[j:], "object") {
					end = j + 6
					if end < len(rem) && rem[end] == 's' {
						end++
					}
				}
			}
		case 'd':
			if strings.HasPrefix(rem, "domain") {
				j := 6
				if j < len(rem) && (rem[j] == '_' || rem[j] == '-') {
					j++
				}
				if strings.HasPrefix(rem[j:], "event") {
					end = j + 5
					if end < len(rem) && rem[end] == 's' {
						end++
					}
				}
			}
		case 'b':
			if strings.HasPrefix(rem, "bounded") {
				j := 7
				if j < len(rem) && (rem[j] == '_' || rem[j] == '-') {
					j++
				}
				if strings.HasPrefix(rem[j:], "context") {
					end = j + 7
					if end < len(rem) && rem[end] == 's' {
						end++
					}
				}
			}
		}
		if end > 0 && (end == len(rem) || isTacticalSep(rem[end])) {
			return true
		}
		i++
		for i < n && !isTacticalSep(lowerPath[i-1]) {
			i++
		}
	}
	return false
}

func isWordStartByte(c byte) bool {
	return 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || c == '_'
}

func isWordByte(c byte) bool {
	return isWordStartByte(c) || '0' <= c && c <= '9'
}

// hasAggregateAnnotation matches the former aggregateAnnotation regex:
// `@(?:[A-Za-z_][A-Za-z_0-9]*\.)*[Aa]ggregate\b`.
func hasAggregateAnnotation(code []byte) bool {
	for pos := 0; pos < len(code); {
		idx := bytes.IndexByte(code[pos:], '@')
		if idx < 0 {
			return false
		}
		j := pos + idx + 1
		pos = j
		for {
			if j+9 <= len(code) && (code[j] == 'A' || code[j] == 'a') &&
				string(code[j+1:j+9]) == "ggregate" &&
				(j+9 == len(code) || !isWordByte(code[j+9])) {
				return true
			}
			if j >= len(code) || !isWordStartByte(code[j]) {
				break
			}
			j++
			for j < len(code) && isWordByte(code[j]) {
				j++
			}
			if j >= len(code) || code[j] != '.' {
				break
			}
			j++
		}
	}
	return false
}

// isDomainArrow reports whether rest (already left-trimmed, first byte '=')
// matches the former regex
// `^=\s*(?:async\s+)?(?:\([^{};\n]*\)|[A-Za-z_$][A-Za-z_0-9$]*)\s*=>`.
// Hand-scanned because the regex ran once per identifier whose next byte was
// '=' — the profile's remaining regex cost. The async prefix is optional and
// regex backtracking lets a bare `async` read as the identifier itself
// (`=async =>`), so the prefixed path is tried first and the plain one after.
func isDomainArrow(rest []byte) bool {
	skipSpace := func(i int) int {
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\n' || rest[i] == '\f' || rest[i] == '\r') {
			i++
		}
		return i
	}
	isArrow := func(i int) bool {
		return i+1 < len(rest) && rest[i] == '=' && rest[i+1] == '>'
	}
	// afterParen is the regex's \s*=> tail after a parameter closer.
	afterParen := func(i int) bool {
		return isArrow(skipSpace(i))
	}
	arrowAt := func(i int) bool {
		i = skipSpace(i)
		if i < len(rest) && rest[i] == '(' {
			// The regex's [^{};\n]* is greedy: it prefers the LAST ')'
			// that still leaves \s*=> behind it, so try closers from the
			// last back toward the first. A forbidden byte anywhere in
			// the candidate content ends the search: every later closer
			// contains it too.
			for j := i + 1; j < len(rest); j++ {
				if c := rest[j]; c == '{' || c == '}' || c == ';' || c == '\n' {
					break
				}
				if rest[j] == ')' && afterParen(j+1) {
					return true
				}
			}
			return false
		} else {
			if i >= len(rest) || !isDomainIdentStart(rest[i]) {
				return false
			}
			for i < len(rest) && (isDomainIdentStart(rest[i]) || rest[i] >= '0' && rest[i] <= '9') {
				i++
			}
		}
		return isArrow(skipSpace(i))
	}
	i := skipSpace(1) // rest[0] == '=', guaranteed by the caller
	// The optional async prefix needs \s+ after it; a bare `async` before
	// `=>` still matches as the identifier parameter itself, so on a
	// prefixed failure the plain path below gets its turn.
	if bytes.HasPrefix(rest[i:], domainAsyncPrefix) && i+5 < len(rest) &&
		(rest[i+5] == ' ' || rest[i+5] == '\t' || rest[i+5] == '\n' || rest[i+5] == '\f' || rest[i+5] == '\r') {
		j := skipSpace(i + 5)
		if arrowAt(j) {
			return true
		}
	}
	return arrowAt(i)
}

var (
	domainTacticalSuffixes = [][]byte{
		[]byte("aggregateroot"), []byte("valueobject"), []byte("domainevent"), []byte("domainservice"),
		[]byte("boundedcontext"), []byte("businessrule"), []byte("domainexception"), []byte("businessrulevalidationexception"),
	}
	domainBusinessSuffixes = [][]byte{
		[]byte("order"), []byte("invoice"), []byte("account"), []byte("reservation"), []byte("booking"),
		[]byte("inventory"), []byte("balance"), []byte("subscription"), []byte("payment"), []byte("entitlement"),
		[]byte("auction"), []byte("approval"), []byte("waiver"), []byte("quota"), []byte("budget"),
		[]byte("license"), []byte("contract"), []byte("wallet"), []byte("money"), []byte("price"), []byte("quantity"), []byte("currency"),
	}
	domainValueNames        = [][]byte{[]byte("money"), []byte("price"), []byte("quantity"), []byte("currency")}
	domainOperationPrefixes = [][]byte{
		[]byte("approve"), []byte("reject"), []byte("cancel"), []byte("reserve"), []byte("withdraw"),
		[]byte("deposit"), []byte("debit"), []byte("credit"), []byte("refund"), []byte("redeem"),
		[]byte("fulfill"), []byte("checkout"), []byte("placeorder"), []byte("place_order"), []byte("transfer"),
		[]byte("bid"), []byte("settle"), []byte("charge"), []byte("consume"), []byte("renew"), []byte("grant"), []byte("revoke"),
	}
	domainGuardPrefixes = [][]byte{[]byte("validate"), []byte("ensure"), []byte("checkinvariant")}
)

// Suffix buckets by last byte, and keyword buckets by length and first
// byte, built once from the tables above: the walk pays one table lookup
// per identifier instead of a memeq per entry.
var (
	domainTacticalSuffixesByLast   = suffixesByLast(domainTacticalSuffixes)
	domainBusinessSuffixesByLast   = suffixesByLast(domainBusinessSuffixes)
	domainGuardKeywordsByFirst     = keywordsByFirst(domainGuardKeywords)
	domainModelKeywordsByFirst     = keywordsByFirst(domainModelKeywords)
	domainOperationPrefixesByFirst = keywordsByFirst(domainOperationPrefixes)
	domainTacticalMinLen           = minLenByBucket(domainTacticalSuffixesByLast)
	domainBusinessMinLen           = minLenByBucket(domainBusinessSuffixesByLast)
	domainOpMinLen                 = minLenByBucket(domainOperationPrefixesByFirst)
)

func minLenByBucket(buckets [256][][]byte) (out [256]uint8) {
	for b, list := range buckets {
		for _, item := range list {
			n := uint8(len(item))
			if out[b] == 0 || n < out[b] {
				out[b] = n
			}
		}
	}
	return out
}

func suffixesByLast(table [][]byte) [256][][]byte {
	var out [256][][]byte
	for _, suffix := range table {
		if len(suffix) > 0 {
			out[suffix[len(suffix)-1]] = append(out[suffix[len(suffix)-1]], suffix)
		}
	}
	return out
}

// keywordsByFirst buckets exact-match keywords by first byte. A name pays
// one lookup and only memeq-compares keywords starting with its own byte;
// most identifiers start with a byte no keyword does.
func keywordsByFirst(table [][]byte) [256][][]byte {
	var out [256][][]byte
	for _, kw := range table {
		if len(kw) > 0 {
			out[kw[0]] = append(out[kw[0]], kw)
		}
	}
	return out
}

func isDomainKeyword(name []byte, byFirst [256][][]byte) bool {
	if len(name) == 0 {
		return false
	}
	for _, kw := range byFirst[name[0]] {
		if bytes.Equal(name, kw) {
			return true
		}
	}
	return false
}

var (
	domainAsyncPrefix     = []byte("async")
	domainAggregateSuffix = []byte("aggregate")
	domainNewPrefix       = []byte("new")
	domainStateName       = []byte("state")
	domainStatusName      = []byte("status")
	domainRaiseName       = []byte("raise")
	domainThrowName       = []byte("throw")
	domainAssertName      = []byte("assert")
	domainGuardKeywords   = [][]byte{[]byte("if"), []byte("switch"), []byte("match"), []byte("raise"), []byte("throw"), []byte("assert"), []byte("guard")}
	domainModelKeywords   = [][]byte{[]byte("class"), []byte("interface"), []byte("struct"), []byte("type"), []byte("record"), []byte("enum"), []byte("impl"), []byte("def"), []byte("func"), []byte("fn"), []byte("fun"), []byte("function")}
)

// isDomainIdentStart is the identifier start ([A-Za-z_$]); the walk in
// domainSignalsCode continues with that class plus digits. Scanning inline
// avoids FindAllIndex's per-match allocation for a trivial byte class.
func isDomainIdentStart(c byte) bool {
	return domainIdentStartByte[c]
}

// domainIdentStartByte and domainIdentClass are the walk's byte classes
// as tables: the identifier walk tests every byte of every head (the
// profile's flat cost), and a table lookup replaces the range chain the
// compiler could not fold to one load. domainIdentClass encodes:
// 0 = non-ident, 1 = lowercase/digit/$, 2 = uppercase, 4 = '_'.
// Built once at init.
var domainIdentStartByte = func() (t [256]bool) {
	for c := byte('A'); c <= 'Z'; c++ {
		t[c] = true
	}
	for c := byte('a'); c <= 'z'; c++ {
		t[c] = true
	}
	t['_'] = true
	t['$'] = true
	return t
}()

var domainIdentClass = func() (t [256]uint8) {
	for c := byte('a'); c <= 'z'; c++ {
		t[c] = 1
	}
	for c := byte('0'); c <= '9'; c++ {
		t[c] = 1
	}
	t['$'] = 1
	for c := byte('A'); c <= 'Z'; c++ {
		t[c] = 2
	}
	t['_'] = 4
	return t
}()

var asciiLowerByte = func() (t [256]byte) {
	for i := range t {
		t[i] = byte(i)
	}
	for c := byte('A'); c <= 'Z'; c++ {
		t[c] = c + ('a' - 'A')
	}
	return t
}()

// domainSignals supplements the import and API markers with model semantics.
// Generic entity/repository/service names need a domain boundary and guarded
// behavior. Explicit tactical building blocks stand on their own. Operations
// on recognizable business concepts can establish a domain without DDD names.
func domainSignals(s *signals, rel string, head []byte) { domainSignalsCode(s, rel, head, nil) }

// domainSettled reports whether both domain marks already stand and this
// path cannot change either reading: the domain scan's own early exit,
// hoisted so peek can skip building the mask for the head at all. A
// domain path is the one case domainSignalsFolded keeps scanning past
// settled marks, since it can still flip a mark the scan would otherwise
// leave unset on a shorter path. domPath is that isDomainPath verdict,
// computed once by peek alongside lowerPath and passed in.
func domainSettled(s *signals, domPath bool) bool {
	return s.mark["ddd_model"] > 0 && s.mark["ddd_behavior"] > 0 && !domPath
}

// domainSignalsCode is domainSignals over an already-masked head: code is the
// maskNonCode mask of head when the caller built one (testSignals does),
// nil when it did not. Sharing the mask pays for one ReplaceAll per head
// instead of two over the same 4 KiB.
func domainSignalsCode(s *signals, rel string, head, code []byte) {
	domainSignalsFolded(s, rel, head, code, foldKey(filepath.ToSlash(rel)), false, false)
}

// domainSignalsFolded is domainSignalsCode over an already-folded path:
// lowerPath is foldKey(filepath.ToSlash(rel)), which peek made once for
// the head. The extension and base come off that one fold, so the scan
// folds the path zero times rather than twice; a wrapper folds it here.
// hasDom marks domPath as peek's isDomainPath verdict over the same
// lowerPath.
func domainSignalsFolded(s *signals, rel string, head, code []byte, lowerPath string, domPath, hasDom bool) {
	// One scan finds both the base and its extension: Base and Ext each
	// walked back from the end of the same path.
	fileBase := pathBaseOf(rel)
	rawExt := fileExt(rel)
	ext := foldKey(rawExt)
	base := strings.TrimSuffix(fileBase, rawExt)
	if !sourceExts[ext] || ext == ".sql" || ext == ".sh" || ext == ".bash" || ext == ".zsh" ||
		isTestFile(fileBase) || strings.HasSuffix(base, "Test") || strings.HasSuffix(base, "Tests") ||
		strings.HasSuffix(base, "Spec") || strings.HasSuffix(base, "Specs") {
		return
	}
	// The directory check and the path scans share the one fold above.
	for part := range strings.SplitSeq(lowerPath, "/") {
		switch part {
		case "test", "tests", "spec", "__tests__", "testdata", "fixtures", "examples":
			return
		}
	}
	// Both marks are presence flags (set to 1, never counted past it). Once
	// both stand, only a domain path could change either reading, so off one
	// the mask and the identifier walk buy nothing. The tactical-path
	// verdict is read only beside model below, so it stays unevaluated
	// (passed false, as a path with no tactical segment would give) until
	// a model keyword lands; the settled recheck after the walk or's it
	// back in verbatim.
	tactPath := false
	if !hasDom {
		domPath = isDomainPath(lowerPath)
	}
	if s.mark["ddd_model"] > 0 && s.mark["ddd_behavior"] > 0 && !domPath {
		return
	}
	if code == nil {
		var maskStack [peekBytes]byte
		code = maskNonCodeInto(maskStack[:0], head)
	}
	tactical := hasAggregateAnnotation(code)
	var aggregate, business, operation, constructor, guarded, invariant, state, rejection, model bool
	// lowerBuf/nameBuf reused per identifier only when normalization is
	// needed: already-lowercase underscore-free identifiers alias rawBytes
	// directly with zero copies.
	var nameStack, lowerStack [64]byte
	nameBuf := nameStack[:0]
	lowerBuf := lowerStack[:0]
	for start := 0; start < len(code); {
		if !domainIdentStartByte[code[start]] {
			start++
			continue
		}
		end := start
		var clsMask uint8
		for end < len(code) {
			cls := domainIdentClass[code[end]]
			if cls == 0 {
				break
			}
			clsMask |= cls
			end++
		}
		rawBytes := code[start:end]
		start = end
		var name []byte
		if clsMask&(2|4) == 0 {
			name = rawBytes
		} else {
			nameBuf = nameBuf[:0]
			for _, c := range rawBytes {
				if c == '_' {
					continue
				}
				if 'A' <= c && c <= 'Z' {
					c += 'a' - 'A'
				}
				nameBuf = append(nameBuf, c)
			}
			name = nameBuf
		}
		nlen := len(name)
		if !tactical && nlen >= 11 {
			last := name[nlen-1]
			if m := domainTacticalMinLen[last]; m > 0 && nlen >= int(m) {
				for _, suffix := range domainTacticalSuffixesByLast[last] {
					if bytes.HasSuffix(name, suffix) {
						tactical = true
						break
					}
				}
			}
		}
		if !aggregate && nlen >= 9 && rawBytes[0] >= 'A' && rawBytes[0] <= 'Z' {
			aggregate = bytes.HasSuffix(name, domainAggregateSuffix)
		}
		if !business && nlen >= 5 {
			last := name[nlen-1]
			if m := domainBusinessMinLen[last]; m > 0 && nlen >= int(m) {
				for _, suffix := range domainBusinessSuffixesByLast[last] {
					if bytes.HasSuffix(name, suffix) {
						business = true
						break
					}
				}
			}
		}
		// Callable checks (constructor, operation, invariant): pre-filter on
		// cheap length/byte conditions before scanning trailing whitespace
		// or checking arrows.
		wantCtor := !constructor && nlen >= 5 && (name[nlen-1] == 'y' || name[nlen-1] == 'e')
		opMin := domainOpMinLen[asciiLowerByte[rawBytes[0]]]
		wantOp := !operation && opMin > 0 && len(rawBytes) >= int(opMin)
		wantInv := !invariant && nlen >= 6 && (name[0] == 'v' || name[0] == 'e' || name[0] == 'c')
		if wantCtor || wantOp || wantInv {
			rest := code[start:]
			for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\n' || rest[0] == '\r' || rest[0] == '\v' || rest[0] == '\f') {
				rest = rest[1:]
			}
			if len(rest) > 0 && (rest[0] == '(' || rest[0] == '=' && isDomainArrow(rest)) {
				var lower []byte
				if wantCtor || wantOp {
					if clsMask&2 == 0 {
						lower = rawBytes
					} else if clsMask&4 == 0 {
						lower = name
					} else {
						lowerBuf = append(lowerBuf[:0], rawBytes...)
						for i, c := range lowerBuf {
							if 'A' <= c && c <= 'Z' {
								lowerBuf[i] = c + ('a' - 'A')
							}
						}
						lower = lowerBuf
					}
				}
				if wantCtor {
					for _, value := range domainValueNames {
						if bytes.Equal(name, value) || bytes.HasSuffix(name, value) && bytes.HasPrefix(lower, domainNewPrefix) {
							constructor = true
							break
						}
					}
				}
				if wantOp && len(lower) > 0 {
					for _, prefix := range domainOperationPrefixesByFirst[lower[0]] {
						if bytes.HasPrefix(lower, prefix) && (len(rawBytes) == len(prefix) || rawBytes[len(prefix)] == '_' || rawBytes[len(prefix)] >= 'A' && rawBytes[len(prefix)] <= 'Z') {
							operation = true
							break
						}
					}
				}
				if wantInv {
					for _, prefix := range domainGuardPrefixes {
						if bytes.HasPrefix(name, prefix) {
							guarded = true
							invariant = true
							break
						}
					}
				}
			}
		}
		if !guarded && (nlen == 2 || nlen == 5 || nlen == 6) {
			guarded = isDomainKeyword(name, domainGuardKeywordsByFirst)
		}
		if !model && nlen >= 2 && nlen <= 9 {
			model = isDomainKeyword(name, domainModelKeywordsByFirst)
			if model {
				tactPath = isTacticalPath(lowerPath)
			}
		}
		if !state && (nlen == 5 || nlen == 6) && name[0] == 's' && (bytes.Equal(name, domainStateName) || bytes.Equal(name, domainStatusName)) {
			state = true
		}
		if !rejection {
			if len(rawBytes) >= 3 && rawBytes[0] == 'E' && rawBytes[1] == 'r' && rawBytes[2] == 'r' ||
				(nlen == 5 || nlen == 6) && (bytes.Equal(name, domainRaiseName) || bytes.Equal(name, domainThrowName) || bytes.Equal(name, domainAssertName)) {
				rejection = true
			}
		}
		// Every flag above only ever turns true, and both marks need only
		// those flags plus the path verdicts hoisted above, so once both
		// marks are already settled the rest of the head has nothing left
		// to change. Per-file cost then falls toward the position of the
		// identifiers that settle it rather than the head's length.
		if model && (tactical || tactPath || aggregate && (business || domPath)) &&
			guarded && (business && (operation || constructor) || model && (invariant || state && rejection) && domPath) {
			break
		}
	}
	if model && (tactical || tactPath || aggregate && (business || domPath)) {
		s.mark["ddd_model"] = 1
	}
	if guarded && (business && (operation || constructor) || model && (invariant || state && rejection) && domPath) {
		s.mark["ddd_behavior"] = 1
	}
}
