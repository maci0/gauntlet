// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fuzzy holds the name forms the tool compares by. NFC and Fold are
// those forms, IsASCII is the fast answer that skips them for plain ASCII,
// and SearchFold is the looser form a typed filter searches by. Suggest is
// the "did you mean" behind a rejected name, and Closest the fuzzy match in it.
package fuzzy

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

// The classes of a name, by the cheapest comparison that gives collation order.
const (
	charPlain uint8 = 0 // '-', '0'-'9', 'a'-'z': bytes
	charUpper uint8 = 1 // those and 'A'-'Z': compareASCIINames
	charOther uint8 = 2 // everything else: a collator
)

var asciiLower, asciiUpper, nameCharClass [256]uint8

func init() {
	for i := range 256 {
		c := byte(i)
		asciiLower[i], asciiUpper[i] = c, c
		switch {
		case 'a' <= c && c <= 'z':
			asciiUpper[i] = c - 'a' + 'A'
		case 'A' <= c && c <= 'Z':
			asciiLower[i] = c - 'A' + 'a'
			nameCharClass[i] = charUpper
		case ('0' > c || c > '9') && c != '-':
			nameCharClass[i] = charOther
		}
	}
}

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
	firstUpper := -1
	for i := 0; i < len(s); {
		w := word(s, i)
		k := bits.TrailingZeros64((w|upperBits(w))&highBits) / 8
		i += k
		if k == 8 || i >= len(s) {
			continue
		}
		if s[i] >= utf8.RuneSelf {
			return NFC(strings.ToLower(norm.NFC.String(s)))
		}
		firstUpper = i
		break
	}
	if firstUpper < 0 {
		return s
	}
	if !IsASCII(s[firstUpper+1:]) {
		return NFC(strings.ToLower(norm.NFC.String(s)))
	}
	if len(s) <= 64 {
		var buf [64]byte
		copy(buf[:], s[:firstUpper])
		for i := firstUpper; i < len(s); i++ {
			buf[i] = asciiLower[s[i]]
		}
		return string(buf[:len(s)])
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:firstUpper])
	for i := firstUpper; i < len(s); i++ {
		b.WriteByte(asciiLower[s[i]])
	}
	return b.String()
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
	var class uint8
	for _, name := range names {
		if class |= nameClass(name); class >= charOther {
			break
		}
	}
	switch class {
	case charPlain:
		slices.Sort(names)
	case charUpper:
		slices.SortFunc(names, compareASCIINames)
	default:
		// One lock for key generation, and one sort key per element.
		scratch := sortScratchPool.Get().(*sortScratch)
		if cap(scratch.items) < len(names) {
			scratch.items = make([]collatedItem, len(names))
		} else {
			scratch.items = scratch.items[:len(names)]
		}
		scratch.arena = scratch.arena[:0]

		collatorMu.Lock()
		if collator == nil {
			collator = collate.New(language.Und)
		}
		for i, name := range names {
			scratch.buf.Reset()
			key := collator.KeyFromString(&scratch.buf, name)
			start := len(scratch.arena)
			scratch.arena = append(scratch.arena, key...)
			scratch.items[i] = collatedItem{name: name, start: start, end: len(scratch.arena)}
		}
		collatorMu.Unlock()

		arena := scratch.arena
		items := scratch.items
		slices.SortFunc(items, func(a, b collatedItem) int {
			if v := bytes.Compare(arena[a.start:a.end], arena[b.start:b.end]); v != 0 {
				return v
			}
			return strings.Compare(a.name, b.name)
		})
		for i, item := range items {
			names[i] = item.name
		}
		clear(items)
		if cap(items) <= maxPooledSortItems && cap(arena) <= maxPooledSortArena {
			scratch.items = items[:0]
			scratch.arena = arena[:0]
			sortScratchPool.Put(scratch)
		}
	}
}

func nameClass(s string) (acc uint8) {
	i := 0
	for ; i+4 <= len(s); i += 4 {
		acc |= nameCharClass[s[i]] | nameCharClass[s[i+1]] | nameCharClass[s[i+2]] | nameCharClass[s[i+3]]
		if acc >= charOther {
			return charOther
		}
	}
	for ; i < len(s); i++ {
		acc |= nameCharClass[s[i]]
	}
	return acc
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

// collator is built once, on first use: that costs far more than a comparison.
// It carries the state of the current one, which collatorMu guards.
var (
	collatorMu sync.Mutex
	collator   *collate.Collator
)

const (
	maxPooledSortItems = 1024
	maxPooledSortArena = 64 << 10
)

type collatedItem struct {
	name       string
	start, end int
}

type sortScratch struct {
	buf   collate.Buffer
	items []collatedItem
	arena []byte
}

var sortScratchPool = sync.Pool{
	New: func() any { return new(sortScratch) },
}

// collateNames needs collatorMu.
func collateNames(a, b string) int {
	if collator == nil {
		collator = collate.New(language.Und)
	}
	if v := collator.CompareString(a, b); v != 0 {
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
		class := nameClass(a)
		if class < charOther {
			class |= nameClass(b)
		}
		switch class {
		case charPlain:
			return strings.Compare(a, b)
		case charUpper:
			return compareASCIINames(a, b)
		}
		collatorMu.Lock()
		defer collatorMu.Unlock()
		return collateNames(a, b)
	}
}

// Closest returns the candidate nearest want within a small edit distance
// (half of want's length, at least one edit and at most Limit), compared
// case-insensitively and after Unicode normalization, or "" when nothing is
// close enough.
//
// Case comparison is simple case folding, not lowercasing: folding equates
// characters whose lowercase forms differ (ſ and s, U+212A KELVIN SIGN and k,
// final and ordinary sigma), which ToLower misses on one side only.
// Normalization to NFC first keeps a decomposed spelling of the same name
// from looking like several edits' worth of typos.
func Closest(want string, candidates []string) string {
	return ClosestWithin(want, candidates, min(max(utf8.RuneCountInString(want)/2, 1), Limit))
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
	ambiguous := false
	var matched []string // populated only when candidates diverge
	for _, c := range candidates {
		f := FoldKey(c)
		if !strings.HasPrefix(f, key) {
			continue
		}
		if match == "" {
			match, stem = c, f
			continue
		}
		if len(f) < len(stem) {
			if !strings.HasPrefix(stem, f) {
				if !ambiguous {
					ambiguous = true
					matched = append(matched, stem)
				}
			}
			match, stem = c, f
			if ambiguous {
				matched = append(matched, f)
			}
		} else if !strings.HasPrefix(f, stem) {
			if !ambiguous {
				ambiguous = true
				matched = append(matched, stem)
			}
			matched = append(matched, f)
		}
	}
	if match == "" {
		return Closest(want, candidates)
	}
	if ambiguous {
		for _, f := range matched {
			if !strings.HasPrefix(f, stem) {
				return Closest(want, candidates)
			}
		}
	}
	return match
}

// ClosestWithin is Closest with the caller's own edit-distance ceiling, for a
// name short enough that the shared limit would be noise: three edits turn
// "limt" into "log", which reads as a guess rather than a correction. The
// first of several equally near candidates wins.
func ClosestWithin(want string, candidates []string, limit int) string {
	if want == "" || limit < 0 {
		return ""
	}
	bound := max(limit, limit+1) // exclusive; limit may be the largest int
	var (
		wantBytes, candBytes [32]byte
		wantRunes, candRunes [32]rune
		row                  [33]int
	)
	wb, wr, cb, cr := wantBytes[:0], wantRunes[:0], candBytes[:0], candRunes[:0]
	wantLen, wantASCII := len(want), IsASCII(want)
	if wantASCII {
		wb = append(wb, want...)
	} else {
		wr = foldRunes(wr, norm.NFC.String(want))
		wantLen = len(wr)
	}
	best := ""
	for _, c := range candidates {
		if wantLen-len(c) >= bound { // no name has more runes than bytes
			continue
		}
		name, n, ascii := c, len(c), IsASCII(c)
		if !ascii {
			name = norm.NFC.String(c)
			n = utf8.RuneCountInString(name)
		}
		if n == 0 || max(n-wantLen, wantLen-n) >= bound {
			continue
		}
		var d int
		if ascii && wantASCII {
			cb = append(cb[:0], c...)
			d = editDistance(wb, cb, row[:], bound)
		} else {
			if len(wr) == 0 {
				wr = foldRunes(wr, want)
			}
			cr = foldRunes(cr[:0], name)
			d = editDistance(wr, cr, row[:], bound)
		}
		if d < bound {
			best, bound = c, d
			if d == 0 {
				break
			}
		}
	}
	return best
}

const highBits = 0x8080808080808080

// load64 reads the first eight bytes of s.
func load64(s string) uint64 {
	_ = s[7]
	return uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 |
		uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56
}

// word returns the up to eight bytes of s from i on, zeros after them.
func word(s string, i int) (w uint64) {
	rest := len(s) - i
	switch {
	case rest >= 8:
		return load64(s[i:])
	case len(s) >= 8:
		return load64(s[len(s)-8:]) >> (64 - 8*rest)
	}
	for j := len(s) - 1; j >= i; j-- {
		w = w<<8 | uint64(s[j])
	}
	return w
}

// lowerBits sets the high bit of each byte of w, up to its first byte past
// ASCII, that is a lowercase letter.
func lowerBits(w uint64) uint64 {
	return ((w + 0x1f1f1f1f1f1f1f1f) &^ (w + 0x0505050505050505)) & highBits
}

// upperBits sets the high bit of each byte of w, up to its first byte past
// ASCII, that is an uppercase letter.
func upperBits(w uint64) uint64 {
	return ((w + 0x3f3f3f3f3f3f3f3f) &^ (w + 0x2525252525252525)) & highBits
}

// IsASCII reports whether s is all bytes below 0x80.
func IsASCII(s string) bool {
	for t := s; len(t) >= 8; t = t[8:] {
		if load64(t)&highBits != 0 {
			return false
		}
	}
	if len(s) >= 8 {
		return load64(s[len(s)-8:])&highBits == 0
	}
	var acc byte
	for i := range len(s) {
		acc |= s[i]
	}
	return acc < utf8.RuneSelf
}

// Fold canonicalizes case: every rune is mapped to the smallest rune of its
// simple-fold orbit. Lowercasing misses the pairs whose lowercase forms
// differ from their fold forms (Greek final and ordinary sigma, long and
// round s), so a query typed with one spelling would not find text spelled
// with the other; folding equates them on both sides.
func Fold(s string) string { return fold(s, &folds) }

// SearchFold is Fold for a typed search: diacritics go too, so a query typed
// without them finds a name spelled with them, and back.
//
// NFD first, so a precomposed letter splits into a base and its marks; the
// marks (category Mn) drop, then the remainder folds as Fold does. A letter
// that is its own base (ø, ł, đ) keeps its identity: it is a different letter,
// not an accented spelling of one.
func SearchFold(s string) string { return fold(s, &searchFolds) }

// fold returns s itself when nothing in it changes.
func fold(s string, table *[latinEnd]uint16) string {
	i := 0
	for i < len(s) {
		w := word(s, i)
		k := bits.TrailingZeros64((w|lowerBits(w))&highBits) / 8 // the bytes that stay
		i += k
		if k == 8 {
			continue
		}
		if s[i] < utf8.RuneSelf {
			break
		}
		r, f, size := foldAt(s[i:], table)
		if f != r || r == utf8.RuneError { // which an invalid byte reads as
			break
		}
		i += size
	}
	if i >= len(s) {
		return s
	}
	// The folded text collects in buf, and in b once it is longer than that.
	var buf [64]byte
	var b strings.Builder
	n := 0
	if i <= len(buf)-16 {
		n = copy(buf[:], s[:i])
	} else {
		b.Grow(len(s))
		b.WriteString(s[:i])
	}
	for i < len(s) {
		if n > len(buf)-16 { // a round adds up to 7 bytes of w and one rune
			if b.Len() == 0 {
				b.Grow(len(s))
			}
			b.Write(buf[:n])
			n = 0
		}
		w := word(s, i)
		binary.LittleEndian.PutUint64(buf[n:], w^lowerBits(w)>>2)
		k := min(bits.TrailingZeros64(w&highBits)/8, len(s)-i) // the ASCII bytes w starts with
		n += k
		i += k
		if k == 8 || i == len(s) {
			continue
		}
		_, f, size := foldAt(s[i:], table)
		if f == reordered {
			return foldBases(s)
		}
		if f != dropped {
			n += utf8.EncodeRune(buf[n:], f)
		}
		i += size
	}
	if b.Len() == 0 {
		return string(buf[:n])
	}
	b.Write(buf[:n])
	return b.String()
}

// latinEnd bounds the tables: below it every rune has one base rune under its
// marks, itself below latinEnd.
const latinEnd = 0x180

var (
	latinOnce sync.Once
	// folds maps a rune to its fold, and searchFolds to the fold of its base.
	folds, searchFolds [latinEnd]uint16
)

func fillLatin() {
	for r := range rune(latinEnd) {
		folds[r] = uint16(foldRuneSlow(r))
		base := r
		if d := norm.NFD.PropertiesString(string(r)).Decomposition(); d != nil {
			base, _ = utf8.DecodeRune(d) // an ASCII letter, already in folds
		}
		searchFolds[r] = folds[base]
	}
}

// What foldAt folds a rune to when no rune will do: a mark SearchFold leaves
// out, and a rune only the whole string's decomposition can place.
const (
	dropped   rune = -1
	reordered rune = -2
)

// foldAt returns the rune past ASCII that s starts with, its fold, and its
// length.
func foldAt(s string, table *[latinEnd]uint16) (r, f rune, size int) {
	if len(s) > 1 && 0xC2 <= s[0] && s[0] <= 0xC5 && s[1]&0xC0 == 0x80 {
		latinOnce.Do(fillLatin)
		r = rune(s[0]&0x1F)<<6 | rune(s[1]&0x3F)
		return r, rune(table[r]), 2
	}
	r, size = utf8.DecodeRuneInString(s)
	switch {
	case table == &folds:
		return r, foldRuneSlow(r), size // Fold takes every rune by itself
	case isMark(r):
		return r, dropped, size
	case 0xAC00 <= r && r <= 0xD7A3: // Hangul syllables decompose by arithmetic
		return r, reordered, size
	}
	p := norm.NFD.PropertiesString(s)
	if p.CCC() != 0 {
		return r, reordered, size
	}
	base := r
	if d := p.Decomposition(); d != nil {
		var n int
		base, n = utf8.DecodeRune(d)
		for d = d[n:]; len(d) > 0; d = d[n:] {
			var mark rune
			if mark, n = utf8.DecodeRune(d); !isMark(mark) {
				return r, reordered, size
			}
		}
	}
	return r, foldRune(base), size
}

func isMark(r rune) bool {
	return 0x300 <= r && (r < 0x370 || unicode.Is(unicode.Mn, r))
}

// foldBases is SearchFold by its definition, for the strings foldAt gives up on.
func foldBases(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range norm.NFD.String(s) {
		if !isMark(r) {
			b.WriteRune(foldRune(r))
		}
	}
	return b.String()
}

func foldRune(r rune) rune {
	if r < latinEnd {
		latinOnce.Do(fillLatin)
		return rune(folds[r])
	}
	return foldRuneSlow(r)
}

// foldRuneSlow walks r's simple-fold orbit for its smallest rune.
func foldRuneSlow(r rune) rune {
	lo := r
	for t := unicode.SimpleFold(r); t != r; t = unicode.SimpleFold(t) {
		lo = min(lo, t)
	}
	return lo
}

// foldRunes appends the runes of s to dst for editDistance: folded, but for
// ASCII, which that folds.
func foldRunes(dst []rune, s string) []rune {
	for _, r := range s {
		if r >= utf8.RuneSelf {
			r = foldRune(r)
		}
		dst = append(dst, r)
	}
	return dst
}

// Limit is how far a typo may stray and still earn a hint. A caller whose
// names are short enough for that to be noise sets its own ceiling through
// ClosestWithin.
const Limit = 3

// editDistance is the case-folded Levenshtein distance between a and b when
// that is below bound, and otherwise some value at or past bound. Bytes hold
// ASCII, and runes what foldRunes returns. row is scratch space.
func editDistance[T byte | rune](a, b []T, row []int, bound int) int {
	if len(b) > len(a) {
		a, b = b, a
	}
	// A common prefix or suffix never changes the distance.
	for len(b) > 0 && upper(a[0]) == upper(b[0]) {
		a, b = a[1:], b[1:]
	}
	for len(b) > 0 && upper(a[len(a)-1]) == upper(b[len(b)-1]) {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	bound = min(bound, len(a)+1) // no distance is past len(a)
	if len(b) == 0 || len(a)-len(b) >= bound || bound <= 1 {
		return len(a)
	}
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
		best, c := left, upper(a[i-1])
		for j := lo; j <= hi; j++ {
			cell, up := diag, row[j]
			if c != upper(b[j-1]) {
				cell = min(diag, left, up) + 1
			}
			diag, left, row[j] = up, cell, cell
			best = min(best, cell)
		}
		if best >= bound {
			return best // row minima never decrease
		}
	}
	return row[len(b)]
}

func upper[T byte | rune](c T) T {
	if c < utf8.RuneSelf {
		return T(asciiUpper[byte(c)])
	}
	return c
}
