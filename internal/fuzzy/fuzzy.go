// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fuzzy holds the name forms the tool compares by. NFC and FoldKey are
// the exact forms, IsASCII is the fast answer that skips normalization, and
// SearchFold is the looser form a typed filter searches by. Suggest is the
// "did you mean" behind a rejected name, and Closest the fuzzy match in it.
package fuzzy

import (
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

// NFC returns s in Unicode Normalization Form C.
func NFC(s string) string {
	if IsASCII(s) {
		return s
	}
	return norm.NFC.String(s)
}

// FoldKey is the one spelling a case-insensitive key is stored and looked
// up under: NFC, lowercase, NFC again. Lowercasing the decomposed "İ" a macOS
// filesystem hands out ("I" plus a combining dot) before composing it yields
// "i" plus a combining dot that no composition takes back, so without the
// first NFC one name becomes two keys. ASCII with no uppercase returns s
// itself, without allocating.
func FoldKey(s string) string {
	return NFC(strings.ToLower(NFC(s)))
}

// Sort orders names the way a reader looks for them, by root collation. Byte
// order puts "Zebra" before "apple" and "Ätna" after "Zulu", while Closest and
// SearchFold already match the same names whatever their case or accents.
//
// Lowercase ASCII letters, digits, and hyphens collate as their bytes, so the
// built-in agent and review names keep byte order. Case and punctuation sort
// by collation weight: "Beta" files under B and "_under" under _.
//
// Root collation, not a language: the tool has no locale setting, and
// English, German, and Turkish readers all want "apple" before "Äpple" and
// "apple" before "Zebra". Root also keeps CJK, Cyrillic, and Arabic names
// ordered among themselves.
//
// The order is total, which the collator alone is not: two spellings of one
// name collate equal ("é" as one code point and as "e" plus a combining
// accent), and several of the lists this orders are built by ranging a map, so
// a tie left alone would change places between two runs. Bytes break it.
func Sort(names []string) {
	class := charPlain
	for _, name := range names {
		class = max(class, nameClass(name))
	}
	switch class {
	case charPlain:
		slices.Sort(names)
	case charUpper:
		slices.SortFunc(names, compareASCIINames)
	default:
		// One collator for the whole sort, not one checkout per comparison.
		c := collatorPool.Get().(*collate.Collator)
		defer collatorPool.Put(c)
		slices.SortFunc(names, func(a, b string) int { return collateNames(c, a, b) })
	}
}

// The classes of a name, by the cheapest comparison that gives collation order.
const (
	charPlain uint8 = iota // '-', '0'-'9', 'a'-'z': bytes
	charUpper              // those and 'A'-'Z': compareASCIINames
	charOther              // anything else: a collator
)

func nameClass(s string) uint8 {
	class := charPlain
	for i := range len(s) {
		switch c := s[i]; {
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-':
		case 'A' <= c && c <= 'Z':
			class = charUpper
		default:
			return charOther
		}
	}
	return class
}

// compareASCIINames is the root collation of two names below charOther. Each
// of their bytes has one collation element: primary weights in the byte order
// of the lowercase form, equal secondary weights, and a tertiary weight that
// puts lowercase before uppercase.
func compareASCIINames(a, b string) int {
	caseDiff := 0
	for i := range min(len(a), len(b)) {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		// Bit 5 is set in every byte of the class except 'A'-'Z'.
		if la, lb := ca|0x20, cb|0x20; la != lb {
			return int(la) - int(lb)
		}
		if caseDiff == 0 {
			caseDiff = int(cb) - int(ca)
		}
	}
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return caseDiff
}

// collatorPool lends root collators: building one costs far more than a
// comparison, and a collator carries the state of its current comparison, so
// no two goroutines may share one.
var collatorPool = sync.Pool{New: func() any { return collate.New(language.Und) }}

func collateNames(c *collate.Collator, a, b string) int {
	if v := c.CompareString(a, b); v != 0 {
		return v
	}
	return strings.Compare(a, b)
}

// Comparator returns the three-way comparison Sort orders by, for a caller
// that sorts records of its own by a name field: a stat by review name, a
// breakdown by tool:model label. It is a total order, as Sort's is, and safe
// to share across goroutines.
func Comparator() func(a, b string) int {
	return func(a, b string) int {
		switch max(nameClass(a), nameClass(b)) {
		case charPlain:
			return strings.Compare(a, b)
		case charUpper:
			return compareASCIINames(a, b)
		}
		c := collatorPool.Get().(*collate.Collator)
		defer collatorPool.Put(c)
		return collateNames(c, a, b)
	}
}

// maxEdits is how far a typo may stray and still earn a hint.
const maxEdits = 3

// Closest returns the candidate nearest want within a small edit distance
// (half of want's length, at least one edit and at most maxEdits), compared
// case-insensitively and after Unicode normalization, or "" when nothing is
// close enough. The first of several equally near candidates wins.
//
// Case comparison is simple case folding, not lowercasing: folding equates
// characters whose lowercase forms differ (ſ and s, U+212A KELVIN SIGN and k,
// final and ordinary sigma), which ToLower misses on one side only.
// Normalization to NFC first keeps a decomposed spelling of the same name
// from looking like several edits' worth of typos.
func Closest(want string, candidates []string) string {
	if want == "" {
		return ""
	}
	// Exclusive: a candidate has to come in under it.
	bound := min(max(utf8.RuneCountInString(want)/2, 1), maxEdits) + 1
	var wantBuf, candBuf [32]rune
	w := foldRunes(wantBuf[:0], NFC(want))
	best := ""
	for _, c := range candidates {
		n := NFC(c)
		if count := utf8.RuneCountInString(n); c == "" || max(count-len(w), len(w)-count) >= bound {
			continue
		}
		if d := editDistance(w, foldRunes(candBuf[:0], n), bound); d < bound {
			best, bound = c, d
			if d == 0 {
				break
			}
		}
	}
	return best
}

// suggestPrefixMin is the shortest prefix Suggest completes: two letters open
// too many names to be a guess worth printing.
const suggestPrefixMin = 3

// Suggest is the "did you mean" for a rejected name: the one candidate want is
// cut short from ("doc" for "doctor"), else the Closest one. Candidates that
// extend each other ("perf", "perf-review") count as one, the shortest.
func Suggest(want string, candidates []string) string {
	key := FoldKey(want)
	if utf8.RuneCountInString(key) < suggestPrefixMin {
		return Closest(want, candidates)
	}
	match, stem := "", ""
	for _, c := range candidates {
		if f := FoldKey(c); strings.HasPrefix(f, key) && (match == "" || len(f) < len(stem)) {
			match, stem = c, f
		}
	}
	if match == "" || slices.ContainsFunc(candidates, func(c string) bool {
		f := FoldKey(c)
		return strings.HasPrefix(f, key) && !strings.HasPrefix(f, stem)
	}) {
		return Closest(want, candidates)
	}
	return match
}

// IsASCII reports whether s is all bytes below 0x80.
func IsASCII(s string) bool {
	for len(s) >= 8 {
		if (uint64(s[0])|uint64(s[1])<<8|uint64(s[2])<<16|uint64(s[3])<<24|
			uint64(s[4])<<32|uint64(s[5])<<40|uint64(s[6])<<48|uint64(s[7])<<56)&0x8080808080808080 != 0 {
			return false
		}
		s = s[8:]
	}
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// SearchFold is the form a typed search compares by: case folded, and
// stripped of diacritics, so a query typed without them finds a name spelled
// with them, and back.
//
// NFD first, so a precomposed letter splits into a base and its marks; the
// marks (category Mn) drop, then the remainder folds. A letter that is its
// own base (ø, ł, đ) keeps its identity: it is a different letter, not an
// accented spelling of one.
func SearchFold(s string) string {
	if IsASCII(s) {
		return strings.ToUpper(s) // what foldRune does below 0x80
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range norm.NFD.String(s) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(foldRune(r))
		}
	}
	return b.String()
}

// foldRune maps r to the smallest rune of its simple-fold orbit.
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			r -= 'a' - 'A'
		}
		return r
	}
	lo := r
	for t := unicode.SimpleFold(r); t != r; t = unicode.SimpleFold(t) {
		lo = min(lo, t)
	}
	return lo
}

// foldRunes appends s to dst, folded.
func foldRunes(dst []rune, s string) []rune {
	for _, r := range s {
		dst = append(dst, foldRune(r))
	}
	return dst
}

// editDistance is the Levenshtein distance between a and b when that is below
// bound, and otherwise some value at or past bound.
func editDistance(a, b []rune, bound int) int {
	if len(b) > len(a) {
		a, b = b, a
	}
	// A common prefix or suffix never changes the distance.
	for len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	if len(b) == 0 || len(a)-len(b) >= bound {
		return len(a)
	}
	var stack [64]int
	row := stack[:]
	if len(b) >= len(row) {
		row = make([]int, len(b)+1)
	}
	for j := range len(b) + 1 {
		row[j] = j
	}
	// One row, banded: a path below bound stays within |i-j| < bound, and a
	// cell outside that band reads as a value at or past bound.
	for i := 1; i <= len(a); i++ {
		lo, hi := max(1, i-bound+1), min(len(b), i+bound-1)
		diag, left := row[lo-1], bound
		if lo == 1 {
			row[0], left = i, i
		}
		best := left
		for j := lo; j <= hi; j++ {
			cell := diag
			if a[i-1] != b[j-1] {
				cell = min(diag, left, row[j]) + 1
			}
			diag, left, row[j] = row[j], cell, cell
			best = min(best, cell)
		}
		if best >= bound {
			return best // row minima never decrease
		}
	}
	return row[len(b)]
}
