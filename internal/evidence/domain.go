// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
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
	// Every branch emits at most one byte per input byte consumed (a
	// comment or literal span collapses to a single space), so the mask
	// never outgrows the head: reserve it whole instead of paying a
	// doubling reallocation per growth step on every peeked file.
	out := make([]byte, 0, len(head))
	for i := 0; i < len(head); {
		c := head[i]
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
			for i < len(head) {
				if head[i] == '*' && i+1 < len(head) && head[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}
		// Triple-quoted strings: to the closing triple or EOF.
		if c == '"' && i+2 < len(head) && head[i+1] == '"' && head[i+2] == '"' ||
			c == '\'' && i+2 < len(head) && head[i+1] == '\'' && head[i+2] == '\'' {
			out = append(out, ' ')
			q := head[i]
			i += 3
			for i < len(head) {
				if head[i] == q && i+2 < len(head) && head[i+1] == q && head[i+2] == q {
					i += 3
					break
				}
				i++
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
		// Ordinary run: copy the stretch up to the next byte that can
		// open a masked span ('"', '\'', '`', '#') or a comment ('/').
		// The per-byte append above paid a bounds check and a copy per
		// byte over the overwhelmingly-code head; one IndexAny-free
		// scan (bytes.IndexByte on the rarest of the openers is not
		// enough -- any of the five ends the run) still walks bytes
		// once, but the copy is a single memmove. The run always
		// advances at least one byte (c itself is none of the
		// openers: every opener was handled above), so no spin.
		j := i + 1
		for j < len(head) {
			switch head[j] {
			case '"', '\'', '`', '#', '/':
				goto run
			}
			j++
		}
	run:
		out = append(out, head[i:j]...)
		i = j
	}
	return out
}

var domainPath = regexp.MustCompile(`(?:^|/)(?:domain|domains|aggregates?|value[_-]?objects?|bounded[_-]?contexts?)(?:/|$)`)
var tacticalPath = regexp.MustCompile(`(?:^|[/._-])(?:aggregates?|value[_-]?objects?|domain[_-]?events?|bounded[_-]?contexts?)(?:[/._-]|$)`)
var aggregateAnnotation = regexp.MustCompile(`@(?:[A-Za-z_][A-Za-z_0-9]*\.)*[Aa]ggregate\b`)

// isDomainArrow reports whether rest (already left-trimmed, first byte '=')
// matches the former regex
// `^=\s*(?:async\s+)?(?:\([^{};\n]*\)|[A-Za-z_$][A-Za-z_0-9$]*)\s*=>`.
// Hand-scanned because the regex ran once per identifier whose next byte was
// '=' — the profile's remaining regex cost. The async prefix is optional and
// regex backtracking lets a bare `async` read as the identifier itself
// (`=async =>`), so the prefixed path is tried first and the plain one after.
func isDomainArrow(rest []byte) bool {
	// afterParen is the regex's \s*=> tail after a parameter closer.
	afterParen := func(i int) bool {
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\n' || rest[i] == '\f' || rest[i] == '\r') {
			i++
		}
		return i+1 < len(rest) && rest[i] == '=' && rest[i+1] == '>'
	}
	arrowAt := func(i int) bool {
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\n' || rest[i] == '\f' || rest[i] == '\r') {
			i++
		}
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
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\n' || rest[i] == '\f' || rest[i] == '\r') {
			i++
		}
		return i+1 < len(rest) && rest[i] == '=' && rest[i+1] == '>'
	}
	i := 1 // rest[0] == '=', guaranteed by the caller
	for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\n' || rest[i] == '\f' || rest[i] == '\r') {
		i++
	}
	// The optional async prefix needs \s+ after it; a bare `async` before
	// `=>` still matches as the identifier parameter itself, so on a
	// prefixed failure the plain path below gets its turn.
	if bytes.HasPrefix(rest[i:], domainAsyncPrefix) && i+5 < len(rest) &&
		(rest[i+5] == ' ' || rest[i+5] == '\t' || rest[i+5] == '\n' || rest[i+5] == '\f' || rest[i+5] == '\r') {
		j := i + 5
		for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t' || rest[j] == '\n' || rest[j] == '\f' || rest[j] == '\r') {
			j++
		}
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
	domainTacticalSuffixesByLast = suffixesByLast(domainTacticalSuffixes)
	domainBusinessSuffixesByLast = suffixesByLast(domainBusinessSuffixes)
	domainGuardKeywordsByFirst   = keywordsByFirst(domainGuardKeywords)
	domainModelKeywordsByFirst   = keywordsByFirst(domainModelKeywords)
)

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
	domainErrPrefix       = []byte("Err")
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

// domainIdentStartByte and domainIdentByte are the walk's two byte classes
// as tables: the identifier walk tests every byte of every head (the
// profile's flat cost), and a table lookup replaces the range chain the
// compiler could not fold to one load. Built once at init.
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

var domainIdentByte = func() (t [256]bool) {
	t = domainIdentStartByte
	for c := byte('0'); c <= '9'; c++ {
		t[c] = true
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
// leave unset on a shorter path. domPath is that domainPath verdict,
// computed once by peek alongside lowerPath and passed in: peek evaluated
// the regex here and domainSignalsFolded evaluated it again over the same
// lowered path, two full regex scans per settled head for one boolean.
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
// hasDom marks domPath as peek's domainPath verdict over the same
// lowerPath: re-running domainPath here paid a third regex scan per
// settled head for the same boolean (peek's domainSettled check is the
// second).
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
	// The directory check and the path regexes share the one fold above.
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
		domPath = domainPath.MatchString(lowerPath)
	}
	if s.mark["ddd_model"] > 0 && s.mark["ddd_behavior"] > 0 && !domPath {
		return
	}
	if code == nil {
		code = maskNonCode(head)
	}
	// The annotation regex needs a literal '@'; most heads have none.
	tactical := bytes.IndexByte(code, '@') >= 0 && aggregateAnnotation.Match(code)
	var aggregate, business, operation, constructor, guarded, invariant, state, rejection, model bool
	// lowerBuf/nameBuf reused per identifier: the old code allocated
	// string(raw), ToLower, and ReplaceAll per identifier (~1.5k allocs per
	// 4KiB head). Identifiers match [A-Za-z_$][A-Za-z_0-9$]*, so ASCII
	// folding is exactly strings.ToLower here and bytes.HasSuffix on the
	// scratch equals the string checks. Suffix/prefix tables are
	// package-level so ranging them allocates nothing.
	var nameBuf, lowerBuf []byte
	for start := 0; start < len(code); {
		if !domainIdentStartByte[code[start]] {
			start++
			continue
		}
		end := start + 1
		for end < len(code) && domainIdentByte[code[end]] {
			end++
		}
		rawBytes := code[start:end]
		start = end
		// One fused pass builds nameBuf (lowercased, '_' dropped) -- the
		// buffer every unconditional check reads -- instead of first
		// lowercasing into lowerBuf and then re-walking it to filter:
		// two passes and two writes per byte over every identifier in
		// every 4 KiB head. lowerBuf is built lazily below, only for
		// the callable branch that reads lower (operation/constructor
		// prefixes); most identifiers are not callable and never pay
		// for a second copy. The fold is inline ASCII, exactly the
		// strings.ToLower this already relied on for [A-Za-z_$] ids.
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
		name := nameBuf
		// lower aliases nameBuf until the callable branch materializes
		// it; nothing reads lower before that branch (the suffix,
		// aggregate, state, rejection, and keyword checks all read
		// name or rawBytes). Declared here so the branch reuses it.
		lower := nameBuf
		// Bucket by last byte: most identifiers end in a byte no suffix
		// ends in, and HasSuffix still memeq-compared every suffix of that
		// length. Grouping by the byte both sides already read turns the
		// common case into one comparison.
		if !tactical && len(name) > 0 {
			for _, suffix := range domainTacticalSuffixesByLast[name[len(name)-1]] {
				if bytes.HasSuffix(name, suffix) {
					tactical = true
					break
				}
			}
		}
		if !aggregate {
			aggregate = bytes.HasSuffix(name, domainAggregateSuffix) && rawBytes[0] >= 'A' && rawBytes[0] <= 'Z'
		}
		if !business && len(name) > 0 {
			for _, suffix := range domainBusinessSuffixesByLast[name[len(name)-1]] {
				if bytes.HasSuffix(name, suffix) {
					business = true
					break
				}
			}
		}
		// Left-trim only: the original TrimSpace scanned to the end of
		// the head per identifier (the whole remainder after the last
		// identifier, and a copy-free view but O(n) per id). Only the
		// first non-space byte is ever read.
		rest := code[start:]
		for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\n' || rest[0] == '\r' || rest[0] == '\v' || rest[0] == '\f') {
			rest = rest[1:]
		}
		callable := len(rest) > 0 && (rest[0] == '(' || rest[0] == '=' && isDomainArrow(rest))
		// Every flag below only turns true, so once one stands its table
		// walk buys nothing on later identifiers: guard each walk on the
		// flag it can only set, leaving the checks verbatim. constructor,
		// operation and invariant are set only inside callable, so one
		// callable test covers their three walks, and a non-callable
		// identifier skips all three at once. Each walk stops at its
		// first hit for the same reason the bucket walks do: it can only
		// set the flag.
		if callable {
			// Materialize lower (lowercased, '_' kept) only here: it is
			// the one consumer that prefixes against the underscored
			// spelling. Reuse the scratch the old eager pass filled.
			lowerBuf = append(lowerBuf[:0], rawBytes...)
			for i, c := range lowerBuf {
				if 'A' <= c && c <= 'Z' {
					lowerBuf[i] = c + ('a' - 'A')
				}
			}
			lower = lowerBuf
			if !constructor {
				for _, value := range domainValueNames {
					if bytes.Equal(name, value) || bytes.HasSuffix(name, value) && bytes.HasPrefix(lower, domainNewPrefix) {
						constructor = true
						break
					}
				}
			}
			if !operation {
				for _, prefix := range domainOperationPrefixes {
					if bytes.HasPrefix(lower, prefix) && (len(rawBytes) == len(prefix) || rawBytes[len(prefix)] == '_' || rawBytes[len(prefix)] >= 'A' && rawBytes[len(prefix)] <= 'Z') {
						operation = true
						break
					}
				}
			}
			if !invariant {
				for _, prefix := range domainGuardPrefixes {
					if bytes.HasPrefix(name, prefix) {
						guarded = true
						invariant = true
						break
					}
				}
			}
		}
		if !guarded {
			guarded = isDomainKeyword(name, domainGuardKeywordsByFirst)
		}
		if !model {
			model = isDomainKeyword(name, domainModelKeywordsByFirst)
			if model && !tactPath {
				tactPath = tacticalPath.MatchString(lowerPath)
			}
		}
		if !state && (bytes.Equal(name, domainStateName) || bytes.Equal(name, domainStatusName)) {
			state = true
		}
		if !rejection && (bytes.Equal(name, domainRaiseName) || bytes.Equal(name, domainThrowName) || bytes.Equal(name, domainAssertName) || bytes.HasPrefix(rawBytes, domainErrPrefix)) {
			rejection = true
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
	if model && !tactPath {
		tactPath = tacticalPath.MatchString(lowerPath)
	}
	if model && (tactical || tactPath || aggregate && (business || domPath)) {
		s.mark["ddd_model"] = 1
	}
	if guarded && (business && (operation || constructor) || model && (invariant || state && rejection) && domPath) {
		s.mark["ddd_behavior"] = 1
	}
}
