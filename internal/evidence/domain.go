// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"slices"
	"strings"
)

// nonCodeOpener marks the five bytes that can begin a comment or quoted
// literal in maskNonCode.
var nonCodeOpener = [256]bool{'"': true, '\'': true, '`': true, '#': true, '/': true}

// openers flags the nonCodeOpener bytes of a word, exactly up to the first
// one. Double quote and # differ only in bit 0, single quote and / only in bit
// 3, so three zero-byte tests cover all five.
func openers(w uint64) uint64 {
	const lo, hi = 0x0101010101010101, 0x8080808080808080
	x := w&^lo ^ '"'*lo
	y := w&^(8*lo) ^ '\''*lo
	z := w ^ '`'*lo
	return ((x-lo)&^x | (y-lo)&^y | (z-lo)&^z) & hi
}

// scanPlainCode returns the index of the first nonCodeOpener byte at or past j.
func scanPlainCode(head []byte, j int) int {
	for ; len(head)-j >= 16; j += 16 {
		m1 := openers(binary.LittleEndian.Uint64(head[j:]))
		m2 := openers(binary.LittleEndian.Uint64(head[j+8:]))
		if m1 != 0 {
			return j + bits.TrailingZeros64(m1)>>3
		}
		if m2 != 0 {
			return j + 8 + bits.TrailingZeros64(m2)>>3
		}
	}
	for j < len(head) && !nonCodeOpener[head[j]] {
		j++
	}
	return j
}

var (
	blockCommentEnd = []byte("*/")
	tripleDoubleEnd = []byte(`"""`)
	tripleSingleEnd = []byte(`'''`)
)

// maskNonCode replaces every comment and quoted literal of head with one space
// and appends the result to dst[:0], so evidence comes from implementation, not
// from prose, strings or examples. It is a bounded lexical pass, not a parser:
// /*...*/ (or to EOF), //... and #... to end of line, triple-quoted strings (or
// to EOF), "..." and '...' with backslash escapes (or to EOF), and `...` to the
// next backtick (or EOF). In Rust a single quote may also open a lifetime or a
// loop label, which is code.
func maskNonCode(dst, head []byte, rust bool) []byte {
	// The mask is never longer than the head: a span collapses to one byte.
	n := len(head)
	out := slices.Grow(dst[:0], n)
	for i := 0; i < n; {
		c := head[i]
		if !nonCodeOpener[c] {
			j := scanPlainCode(head, i+1)
			out = append(out, head[i:j]...)
			i = j
			continue
		}
		// Line comments run to the newline, which is kept.
		if c == '#' || c == '/' && i+1 < len(head) && head[i+1] == '/' {
			out = append(out, ' ')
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
		if rust && c == '\'' && i+1 < n && isWordStartByte(head[i+1]) && (i+2 == n || head[i+2] != '\'') {
			out = append(out, c)
			i++
			continue
		}
		// Double/single quoted: a backslash escapes the next byte.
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
		j := scanPlainCode(head, i+1)
		out = append(out, head[i:j]...)
		i = j
	}
	return out
}

// isDomainPath matches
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

// isTacticalPath matches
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

// hasAggregateAnnotation matches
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

// isDomainArrow reports whether rest, whose first byte is '=', matches
// `^=\s*(?:async\s+)?(?:\([^{};\n]*\)|[A-Za-z_$][A-Za-z_0-9$]*)\s*=>`.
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
	arrowAt := func(i int) bool {
		if i < len(rest) && rest[i] == '(' {
			for j := i + 1; j < len(rest); j++ {
				switch rest[j] {
				case '{', '}', ';', '\n':
					return false
				case ')':
					if isArrow(skipSpace(j + 1)) {
						return true
					}
				}
			}
			return false
		}
		if i >= len(rest) || !isDomainIdentStart(rest[i]) {
			return false
		}
		for i < len(rest) && domainIdentClass[rest[i]] != 0 {
			i++
		}
		return isArrow(skipSpace(i))
	}
	i := skipSpace(1)
	// A bare `async` before => is the parameter itself.
	if bytes.HasPrefix(rest[i:], domainAsyncPrefix) {
		if j := skipSpace(i + len(domainAsyncPrefix)); j > i+len(domainAsyncPrefix) && arrowAt(j) {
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

// Suffix buckets by last byte and prefix buckets by first byte, built once
// from the tables above: the walk pays one table lookup per identifier instead
// of a memeq per entry.
var (
	domainTacticalSuffixesByLast   = suffixesByLast(domainTacticalSuffixes)
	domainBusinessSuffixesByLast   = suffixesByLast(domainBusinessSuffixes)
	domainOperationPrefixesByFirst = keywordsByFirst(domainOperationPrefixes)
	domainTacticalMinLen           = minLenByBucket(domainTacticalSuffixesByLast)
	domainBusinessMinLen           = minLenByBucket(domainBusinessSuffixesByLast)
	domainOpMinLen                 = func() [256]uint8 {
		out := minLenByBucket(domainOperationPrefixesByFirst)
		for c := byte('A'); c <= 'Z'; c++ {
			out[c] = out[c+('a'-'A')]
		}
		return out
	}()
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

// keywordsByFirst buckets prefixes by first byte. A name pays one lookup and
// only compares prefixes starting with its own byte; most identifiers start
// with a byte no prefix does.
func keywordsByFirst(table [][]byte) [256][][]byte {
	var out [256][][]byte
	for _, kw := range table {
		if len(kw) > 0 {
			out[kw[0]] = append(out[kw[0]], kw)
		}
	}
	return out
}

var (
	domainAsyncPrefix     = []byte("async")
	domainAggregateSuffix = []byte("aggregate")
	domainNewPrefix       = []byte("new")
)

// Identifier byte classes; 0 is a byte no identifier holds.
const (
	identDigit uint8 = 1 << iota
	identLower       // 'a'-'z', '$'
	identUpper       // 'A'-'Z'
	identUnder       // '_'
)

// isDomainIdentStart is the identifier start ([A-Za-z_$]); digits continue one.
func isDomainIdentStart(c byte) bool {
	return domainIdentClass[c] >= identLower
}

// domainIdentClass is the class of every byte: identLower and up starts an
// identifier, and anything but 0 continues one.
var domainIdentClass = func() (t [256]uint8) {
	for c := byte('0'); c <= '9'; c++ {
		t[c] = identDigit
	}
	for c := byte('a'); c <= 'z'; c++ {
		t[c] = identLower
	}
	t['$'] = identLower
	for c := byte('A'); c <= 'Z'; c++ {
		t[c] = identUpper
	}
	t['_'] = identUnder
	return t
}()

// domainCallableNext classifies the byte immediately following an identifier
// for callable detection: 0 = not callable, 1 = whitespace, 2 = '(', 3 = '='.
var domainCallableNext = [256]uint8{
	' ':  1,
	'\t': 1,
	'\n': 1,
	'\r': 1,
	'\v': 1,
	'\f': 1,
	'(':  2,
	'=':  3,
}

// wantsDomain reports whether f can still change a domain mark. Tests,
// fixtures, SQL and shell hold no model.
func wantsDomain(s *signals, f file) bool {
	return sourceExts[f.ext] && f.ext != ".sql" && f.ext != ".sh" && f.ext != ".bash" && f.ext != ".zsh" &&
		!f.fixture && !f.testFile && (s.mark["ddd_model"] == 0 || s.mark["ddd_behavior"] == 0)
}

// domainSignals supplements the import and API markers with model semantics.
// Generic entity/repository/service names need a domain boundary and guarded
// behavior. Explicit tactical building blocks stand on their own. Operations
// on recognizable business concepts can establish a domain without DDD names.
// code is the head masked by maskNonCode.
func domainSignals(s *signals, f file, code []byte) {
	domPath, tactPath := isDomainPath(f.lower), isTacticalPath(f.lower)
	tactical := hasAggregateAnnotation(code)
	// state and rejection only contribute to ddd_behavior on a domain path,
	// so mark them satisfied off a domain path to skip their checks.
	// operation and constructor only appear as (operation || constructor),
	// so one flag tracks both.
	var aggregate, business, opOrCtor, guarded, invariant, model bool
	state := !domPath
	rejection := !domPath
	// lowerBuf/nameBuf reused per identifier only when normalization is
	// needed: already-lowercase underscore-free identifiers alias rawBytes
	// directly with zero copies.
	var nameStack, lowerStack [64]byte
	nameBuf := nameStack[:0]
	lowerBuf := lowerStack[:0]
	n := uint(len(code))
	for i := uint(0); i < n; {
		first := code[i]
		clsMask := domainIdentClass[first]
		if clsMask < identLower {
			i++
			continue
		}
		start := i
		i++
		for i < n {
			cls := domainIdentClass[code[i]]
			if cls == 0 {
				break
			}
			clsMask |= cls
			i++
		}
		end := i
		// Advance past the terminating non-ident byte for the next iteration:
		// domainIdentClass[code[end]] == 0 already proved it cannot start an
		// identifier.
		i = end + 1
		if end-start < 2 {
			continue
		}
		rawBytes := code[start:end]
		var name []byte
		if clsMask&(identUpper|identUnder) == 0 {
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
		if nlen < 2 {
			continue
		}
		if nlen >= 5 {
			last := name[nlen-1]
			if !business {
				if m := domainBusinessMinLen[last]; m > 0 && nlen >= int(m) {
					for _, suffix := range domainBusinessSuffixesByLast[last] {
						if bytes.HasSuffix(name, suffix) {
							business = true
							break
						}
					}
				}
			}
			if nlen >= 9 {
				if !aggregate && first >= 'A' && first <= 'Z' {
					aggregate = bytes.HasSuffix(name, domainAggregateSuffix)
				}
				if !tactical && nlen >= 11 {
					if m := domainTacticalMinLen[last]; m > 0 && nlen >= int(m) {
						for _, suffix := range domainTacticalSuffixesByLast[last] {
							if bytes.HasSuffix(name, suffix) {
								tactical = true
								break
							}
						}
					}
				}
			}
		}
		// Callable checks (constructor, operation, invariant): pre-filter on
		// the immediately following byte before checking keyword tables or
		// scanning whitespace.
		if (!opOrCtor || (!invariant && (domPath || !guarded))) && end < n {
			nextCls := domainCallableNext[code[end]]
			if nextCls != 0 && (nextCls != 1 || end+1 < n && domainCallableNext[code[end+1]] != 0) {
				wantCtor := !opOrCtor && nlen >= 5 && (name[nlen-1] == 'y' || name[nlen-1] == 'e')
				var wantOp bool
				if !opOrCtor {
					opMin := domainOpMinLen[first]
					wantOp = opMin > 0 && len(rawBytes) >= int(opMin)
				}
				wantInv := !invariant && (domPath || !guarded) && nlen >= 6 && (name[0] == 'v' || name[0] == 'e' || name[0] == 'c')
				if wantCtor || wantOp || wantInv {
					restIdx := end
					if nextCls == 1 {
						restIdx++
						for restIdx < n && domainCallableNext[code[restIdx]] == 1 {
							restIdx++
						}
					}
					if restIdx < n && (code[restIdx] == '(' || code[restIdx] == '=' && isDomainArrow(code[restIdx:])) {
						var lower []byte
						if wantCtor || wantOp {
							if clsMask&identUpper == 0 {
								lower = rawBytes
							} else if clsMask&identUnder == 0 {
								lower = name
							} else {
								lowerBuf = append(lowerBuf[:0], rawBytes...)
								for j, c := range lowerBuf {
									if 'A' <= c && c <= 'Z' {
										lowerBuf[j] = c + ('a' - 'A')
									}
								}
								lower = lowerBuf
							}
						}
						if wantCtor {
							for _, value := range domainValueNames {
								if bytes.Equal(name, value) || bytes.HasSuffix(name, value) && bytes.HasPrefix(lower, domainNewPrefix) {
									opOrCtor = true
									break
								}
							}
						}
						if !opOrCtor && wantOp && len(lower) > 0 {
							for _, prefix := range domainOperationPrefixesByFirst[lower[0]] {
								if bytes.HasPrefix(lower, prefix) && (len(rawBytes) == len(prefix) || rawBytes[len(prefix)] == '_' || rawBytes[len(prefix)] >= 'A' && rawBytes[len(prefix)] <= 'Z') {
									opOrCtor = true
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
			}
		}
		if !rejection && first == 'E' && len(rawBytes) >= 3 && rawBytes[1] == 'r' && rawBytes[2] == 'r' {
			rejection = true
		}
		if nlen <= 9 && (!guarded || !model || !state || !rejection) {
			switch nlen {
			case 2:
				if name[0] == 'i' && name[1] == 'f' {
					guarded = true
				} else if name[0] == 'f' && name[1] == 'n' {
					model = true
				}
			case 3:
				if string(name) == "def" || string(name) == "fun" {
					model = true
				}
			case 4:
				switch string(name) {
				case "func", "type", "enum", "impl":
					model = true
				}
			case 5:
				switch string(name) {
				case "raise", "throw":
					guarded = true
					rejection = true
				case "match", "guard":
					guarded = true
				case "state":
					state = true
				case "class":
					model = true
				}
			case 6:
				switch string(name) {
				case "assert":
					guarded = true
					rejection = true
				case "switch":
					guarded = true
				case "status":
					state = true
				case "struct", "record":
					model = true
				}
			case 8:
				model = model || string(name) == "function"
			case 9:
				model = model || string(name) == "interface"
			}
		}
		// Every flag above only ever turns true, and both marks need only
		// those flags plus the path verdicts hoisted above, so once both
		// marks are already settled the rest of the head has nothing left
		// to change. Per-file cost then falls toward the position of the
		// identifiers that settle it rather than the head's length.
		if model && guarded && (tactical || tactPath || aggregate && (business || domPath)) &&
			(business && opOrCtor || (invariant || state && rejection) && domPath) {
			break
		}
	}
	if model && (tactical || tactPath || aggregate && (business || domPath)) {
		s.mark["ddd_model"] = 1
	}
	if guarded && (business && opOrCtor || model && (invariant || state && rejection) && domPath) {
		s.mark["ddd_behavior"] = 1
	}
}
