// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fuzzy holds the name forms the tool compares by. NFC and Fold are
// those forms, IsASCII is the fast answer that skips them for plain ASCII,
// and SearchFold is the looser form a typed filter searches by. Closest is
// the one fuzzy match, the "did you mean" behind a rejected name.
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
// up under: NFC, lowercase, NFC again. Composing after the lowercase is
// the whole point: lowercasing the decomposed capital I a macOS
// filesystem hands out ("I" plus a combining dot, the NFD of "İ") yields
// a lowercase i plus a combining dot that no composition takes back, so
// a key folded from that spelling never equals the "iş" the composed
// spelling folds to, and one name becomes two. ASCII takes a
// no-allocation path: NFC is identity there and a scan finds whether any
// byte needs lowering.
func FoldKey(s string) string {
	firstUpper := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			return NFC(strings.ToLower(NFC(s)))
		}
		if firstUpper < 0 && 'A' <= c && c <= 'Z' {
			firstUpper = i
		}
	}
	if firstUpper < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:firstUpper])
	for i := firstUpper; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// Sort orders names the way a reader looks for them.
//
// sort.Strings compares code points, which puts "Zebra" before "apple" and
// "Ätna" after "Zulu". Every list this orders is read by a person choosing
// from it: the agent names an error offers, the review names the picker and
// the dry run show, the set names a mistyped --reviews names back. A name
// outside ASCII then sorts to the end of the list whatever letter it starts
// with, and a name carrying an accent sorts nowhere near the letter a reader
// types to find it. The same names are already matched case-insensitively by
// Closest and, accent-tolerantly through SearchFold, by the picker filter, so
// a list ordered by bytes contradicts what the rest of the tool does with
// those names.
//
// A list of lowercase ASCII letters and digits, with no punctuation, is
// already in this order, so the built-in agent and review names do not move.
// Case and punctuation are ordered by collation weight rather than by code
// point, which is the change: "Beta" files under B and "_under" under _,
// where byte order had put every capital first.
//
// Root collation, not a language: the tool has no locale setting, and
// English, German, and Turkish readers all want "apple" before "Äpple" and
// "apple" before "Zebra". Root is the order all of them agree on, and it
// keeps CJK, Cyrillic, and Arabic names ordered among themselves rather than
// in one block after every Latin one.
//
// The order is total, which the collator alone is not: two spellings of one
// name collate equal ("é" as one code point and as "e" plus a combining
// accent), and a stable sort leaves such a pair in the order the list
// arrived in. Several of the lists this orders are built by ranging a map, so
// arrival order is the map's, which differs between two runs over one tree
// and puts a name in a different place in each. Comparator breaks the tie by
// bytes, which is arbitrary but the same arbitrary every time.
func Sort(names []string) {
	if len(names) < 2 {
		return
	}
	if plainNames(names) {
		slices.Sort(names)
		return
	}
	if asciiNames(names) {
		slices.SortFunc(names, compareASCIINames)
		return
	}
	// Sort on this goroutine with a pooled private collator:
	// slices.SortFunc compares sequentially, so the shared collator's
	// per-comparison lock (rootCollatorMu, taken ~n log n times by
	// Comparator) and its contention with concurrent sorts are both
	// avoided, and the pool amortizes collate.New to a
	// checkout. The pool retains at most a few collators (one per
	// goroutine that sorted, GC-droppable) — the ceiling accepting
	// that is a sync.Pool instead of a mutex held across a whole sort.
	// CompareString resets its iterators per call, so a returned
	// collator is clean. The byte tie-break and the collation itself
	// are the root collator's, so the order is unchanged.
	c := collatorPool.Get().(*collate.Collator)
	defer collatorPool.Put(c)
	slices.SortFunc(names, func(a, b string) int {
		if v := c.CompareString(a, b); v != 0 {
			return v
		}
		return strings.Compare(a, b)
	})
}

// plainNames reports whether every name is lowercase ASCII letters, digits,
// and hyphens only. Such names collate exactly as their bytes order —
// hyphen below digits below letters in both orders — so a byte sort gives
// the collation order without building a collator or locking one per
// comparison. Every built-in review and agent name is in this class.
func plainNames(names []string) bool {
	for _, n := range names {
		if !plainName(n) {
			return false
		}
	}
	return true
}

func plainName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' {
			continue
		}
		return false
	}
	return true
}

// asciiNames reports whether every name is ASCII letters (either case),
// digits, and hyphens only. Each such rune has a single UCA collation element
// with primary weight in lowercase-ASCII byte order ('-' < '0'-'9' < 'a'-'z'),
// identical secondary weight, and tertiary weight placing lowercase before
// uppercase. compareASCIINames computes that exact order without a collator.
func asciiNames(names []string) bool {
	for _, n := range names {
		if !asciiName(n) {
			return false
		}
	}
	return true
}

func asciiName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' {
			continue
		}
		return false
	}
	return true
}

func compareASCIINames(a, b string) int {
	n := min(len(a), len(b))
	firstCaseDiff := 0
	for i := range n {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		la, lb := ca, cb
		if 'A' <= la && la <= 'Z' {
			la += 'a' - 'A'
		}
		if 'A' <= lb && lb <= 'Z' {
			lb += 'a' - 'A'
		}
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
		if firstCaseDiff == 0 {
			// Lowercase ('a'=97) > uppercase ('A'=65) in ASCII, and UCA root
			// collation orders lowercase before uppercase at tertiary level.
			if ca > cb {
				firstCaseDiff = -1
			} else {
				firstCaseDiff = 1
			}
		}
	}
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return firstCaseDiff
}

// rootCollator is the one root collator Comparator orders by, and
// rootCollatorMu guards the per-comparison state it carries.
var (
	rootCollator   = collate.New(language.Und)
	rootCollatorMu sync.Mutex
	// collatorPool lends Sort a private root collator; see Sort.
	collatorPool = sync.Pool{New: func() any { return collate.New(language.Und) }}
)

// Comparator returns the three-way comparison Sort orders by, for a caller
// that sorts records of its own by a name field rather than a bare list of
// names: a stat sorted by review name, a breakdown sorted by tool:model label.
// Ordering such a list by byte value is the same defect Sort exists to fix,
// one package away from it.
//
// The returned function is safe to share across goroutines: it guards the
// collator, which carries per-comparison state, with a mutex.
//
// A name the collator calls equal falls back to byte order, so the
// comparison is a total order: a caller that sorts a list built from a map
// gets the same arrangement on every run rather than one the map's iteration
// order decided.
//
// Every comparator orders by the one root collator, whose construction is
// pure in the language argument, so it is shared rather than built per
// Comparator call: a sort pays the construction once per call today, and
// callers that build a comparator per sort (stats, summary) would pay it per
// report for the same table every time. The lock is the collator's, held at
// package level: comparators sharing one collator state need one exclusion,
// not one per closure.
//
// Two plain names (lowercase ASCII letters, digits, hyphens only) compare
// by bytes without the collator or its lock, and two ASCII letter/digit/hyphen
// names compare via compareASCIINames without the collator or its lock,
// exactly as Sort's shortcuts do. One ASCII and one non-ASCII name still
// collate, so cross-class order is unchanged.
func Comparator() func(a, b string) int {
	return func(a, b string) int {
		if plainName(a) && plainName(b) {
			return strings.Compare(a, b)
		}
		if asciiName(a) && asciiName(b) {
			return compareASCIINames(a, b)
		}
		rootCollatorMu.Lock()
		v := rootCollator.CompareString(a, b)
		rootCollatorMu.Unlock()
		if v != 0 {
			return v
		}
		return strings.Compare(a, b)
	}
}

// Closest returns the candidate nearest want within a small edit distance,
// compared case-insensitively and after Unicode normalization, or "" when
// nothing is close enough.
//
// Case comparison is simple case folding, not lowercasing: folding equates
// characters whose lowercase forms differ (ſ and s, U+212A KELVIN SIGN and k,
// final and ordinary sigma), which ToLower misses on one side only.
// Normalization to NFC first keeps a decomposed spelling of the same name
// from looking like several edits' worth of typos.
func Closest(want string, candidates []string) string {
	return ClosestWithin(want, candidates, Limit)
}

// ClosestWithin is Closest with the caller's own edit-distance ceiling, for a
// name short enough that the shared limit would be noise: three edits turn
// "limt" into "log", which reads as a guess rather than a correction.
func ClosestWithin(want string, candidates []string, max int) string {
	if want == "" || max < 0 {
		return ""
	}
	wantNorm := NFC(want)
	if wantNorm == "" {
		return ""
	}
	// ASCII-ness decides the fold path, so one IsASCII scan answers
	// both: RuneCount first would re-scan the same bytes, and for an
	// ASCII string rune count equals byte length, the bound that
	// actually gates the stack array. Non-ASCII keeps the folded path,
	// which appends (growing past the array when needed) unchanged.
	wantASCII := IsASCII(wantNorm)
	var wantArr [32]rune
	wantRunes := wantArr[:0]
	if wantASCII && len(wantNorm) <= len(wantArr) {
		wantRunes = foldRunesIntoASCII(wantNorm, wantRunes)
	} else {
		wantRunes = foldRunesInto(wantNorm, wantRunes)
	}
	// bestD is the distance to beat, seeded one past the ceiling so a
	// match at exactly max is accepted. That seed cannot be max+1 at the
	// largest int, where it wraps negative and rejects every candidate,
	// so a found best carries its own acceptance until then.
	best, bestD := "", max
	found := false
	var prevArr, curArr [32]int
	prev, cur := prevArr[:], curArr[:]
	var candArr [32]rune
	candBuf := candArr[:0]
	for _, c := range candidates {
		if c == "" {
			continue
		}
		candNorm := c
		candLen := len(c)
		candASCII := IsASCII(c)
		if !candASCII {
			// IsASCII already paid this candidate's scan, and NFC would
			// repay it before normalizing: call norm directly.
			candNorm = norm.NFC.String(c)
			if candNorm == "" {
				continue
			}
			candLen = utf8.RuneCountInString(candNorm)
		}
		// A candidate farther off in length than the distance to beat
		// cannot beat it, the edit distance being at least the length
		// difference. Before any best, the distance to beat is the
		// ceiling: a difference at the ceiling can still land exactly
		// on it, so it is kept.
		if found && (candLen-len(wantRunes) >= bestD || len(wantRunes)-candLen >= bestD) ||
			!found && (candLen-len(wantRunes) > max || len(wantRunes)-candLen > max) {
			continue
		}
		if candASCII && candLen <= len(candArr) {
			candBuf = foldRunesIntoASCII(candNorm, candBuf[:0])
		} else {
			candBuf = foldRunesInto(candNorm, candBuf[:0])
		}
		// The cutoff is the first distance the caller rejects: bestD once
		// a best exists (only a strictly nearer candidate displaces it),
		// one past the ceiling before that (a match at the ceiling is
		// accepted), capped at the largest int so max+1 cannot wrap.
		cutoff := bestD
		if !found {
			cutoff = maxInt
			if max < maxInt {
				cutoff = max + 1
			}
		}
		var d int
		d, prev, cur = editDistanceFoldedWithin(wantRunes, candBuf, prev, cur, cutoff)
		if !found && d <= max || found && d < bestD {
			best, bestD, found = c, d, true
			if bestD == 0 {
				return best
			}
		}
	}
	return best
}

// IsASCII reports whether s is all bytes below 0x80.
func IsASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// Fold canonicalizes case: every rune is mapped to the smallest rune of its
// simple-fold orbit. Lowercasing misses the pairs whose lowercase forms
// differ from their fold forms (Greek final and ordinary sigma, long and
// round s), so a query typed with one spelling would not find text spelled
// with the other; folding equates them on both sides.
func Fold(s string) string {
	// ASCII fast path: the common case for names. A string with no
	// lowercase letter is already folded and returns without copying;
	// strings.Map would allocate either way. A non-ASCII byte hands
	// off to the rune path below.
	firstLower := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			return foldString(s)
		}
		if firstLower < 0 && 'a' <= c && c <= 'z' {
			firstLower = i
		}
	}
	if firstLower < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:firstLower])
	for i := firstLower; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// foldString is Fold's non-ASCII path: foldRune per rune, returning s
// itself when every rune already reads as its fold. An invalid byte
// reads as utf8.RuneError of size 1, which foldRune leaves alone but
// which must still be rewritten as the replacement rune, so it starts
// the changed tail like any other changed rune.
func foldString(s string) string {
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || foldRune(r) != r {
			break
		}
		i += size
	}
	if i >= len(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteString(s[:i])
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		b.WriteRune(foldRune(r))
		i += size
	}
	return b.String()
}

// SearchFold is Fold for a typed search: case folded, but also stripped of
// diacritics, so a query typed without them finds a name spelled with them.
// A reader of "café-review" who types "cafe" (or the reverse) is still
// looking for that review; exact folded matching made the accent invisible
// to collation-ordered lists but visible to the filter that searches them,
// so the accented name was on screen and unfindable by the spelling its
// neighbours use.
//
// NFD first, so a precomposed letter splits into a base and its marks; the
// marks (category Mn) drop, then the remainder folds exactly as Fold does.
// A letter whose decomposition base is itself (ø, ł, đ) keeps its identity:
// stripping only removable marks leaves them standing, which is the right
// failure mode beside NFC, where they are different letters, not accented
// spellings of one. ASCII passes through untouched, so the cost is paid
// only where a non-ASCII rune is present.
//
// The non-ASCII path defers the NFD expansion until a rune needs it:
// only a combining mark or a rune with a canonical decomposition can
// change under NFD-then-strip, so a name whose non-ASCII letters never
// decompose (ø, ł, CJK) folds exactly as Fold does and never pays for
// the NFD string. One PropertiesString lookup per rune -- a trie walk
// in norm's tables, no reorder buffer -- is that test; IsNormalString
// per rune prices the buffer setup above one whole-string expansion.
// Runes before the first such rune fold rune by rune, which agrees
// with folding their decomposition because every one decomposes to
// itself; from that rune on, NFD(s[start:]) runs once and strips as
// before, and its expansion never reaches back over the prefix: no
// rune there is a mark that could reorder across the boundary.
func SearchFold(s string) string {
	firstLower := -1
	nonASCII := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			nonASCII = i
			break
		}
		if firstLower < 0 && 'a' <= c && c <= 'z' {
			firstLower = i
		}
	}
	if nonASCII < 0 {
		if firstLower < 0 {
			return s
		}
		var b strings.Builder
		b.Grow(len(s))
		b.WriteString(s[:firstLower])
		for i := firstLower; i < len(s); i++ {
			c := s[i]
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
		}
		return b.String()
	}
	start := -1
	for i := nonASCII; i < len(s); {
		if s[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			// Invalid byte, like Fold: must be rewritten as the
			// replacement rune. NFD leaves it as-is and the fold
			// below rewrites it, so take the tail from here.
			start = i
			break
		}
		if unicode.Is(unicode.Mn, r) || decomposes(s[i:], r) {
			start = i
			break
		}
		i += size
	}
	if start < 0 {
		// No rune decomposes and none is a mark: SearchFold is Fold.
		return foldString(s)
	}
	return searchFoldTail(s, start)
}

// searchFoldTail folds s[:start] rune by rune (every rune there
// decomposes to itself, so this agrees with the whole-string NFD path)
// and NFD-decomposes s[start:], stripping marks as SearchFold always
// has. When every surviving rune has CCC == 0 (the common case for Latin,
// Greek, Cyrillic, etc.), PropertiesString's table decomposition gives
// the exact NFD output without allocating a normalizer buffer; Hangul
// syllables and non-Mn runes with non-zero CCC fall back to norm.NFD.
func searchFoldTail(s string, start int) string {
	var b strings.Builder
	b.Grow(len(s))
	writeFolded(&b, s[:start])
	for i := start; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		if 0xAC00 <= r && r <= 0xD7A3 {
			return searchFoldTailNFD(s, start)
		}
		if unicode.Is(unicode.Mn, r) {
			i += size
			continue
		}
		p := norm.NFD.PropertiesString(s[i:])
		if p.CCC() != 0 {
			return searchFoldTailNFD(s, start)
		}
		decomp := p.Decomposition()
		if len(decomp) == 0 {
			b.WriteRune(foldRune(r))
			i += size
			continue
		}
		for j := 0; j < len(decomp); {
			if c := decomp[j]; c < utf8.RuneSelf {
				if 'a' <= c && c <= 'z' {
					c -= 'a' - 'A'
				}
				b.WriteByte(c)
				j++
				continue
			}
			dr, dsize := utf8.DecodeRune(decomp[j:])
			if !unicode.Is(unicode.Mn, dr) {
				if norm.NFD.Properties(decomp[j:]).CCC() != 0 {
					return searchFoldTailNFD(s, start)
				}
				b.WriteRune(foldRune(dr))
			}
			j += dsize
		}
		i += size
	}
	return b.String()
}

func searchFoldTailNFD(s string, start int) string {
	decomposed := norm.NFD.String(s[start:])
	var b strings.Builder
	b.Grow(start + len(decomposed))
	writeFolded(&b, s[:start])
	for i := 0; i < len(decomposed); {
		if c := decomposed[i]; c < utf8.RuneSelf {
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(decomposed[i:])
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(foldRune(r))
		}
		i += size
	}
	return b.String()
}

// decomposes reports whether the first rune of s (already decoded as r) has a
// canonical decomposition: norm's Properties lookup for the rune, one trie
// walk, rather than a normalizer run. Hangul syllables decompose
// algorithmically and report no table decomposition, so they take the
// tail path too -- detected by their block range, the one algorithmic
// decomposition NFD has.
func decomposes(s string, r rune) bool {
	if 0xAC00 <= r && r <= 0xD7A3 {
		return true
	}
	p := norm.NFD.PropertiesString(s)
	return len(p.Decomposition()) > 0
}

// writeFolded writes s folded rune by rune, rewriting invalid bytes as
// the replacement rune: Fold's non-ASCII tail, shared so SearchFold's
// prefix matches Fold byte for byte.
func writeFolded(b *strings.Builder, s string) {
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		b.WriteRune(foldRune(r))
		i += size
	}
}

func foldRune(r rune) rune {
	if r < 128 {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	lo := r
	for t := unicode.SimpleFold(r); t != r; t = unicode.SimpleFold(t) {
		if t < lo {
			lo = t
		}
	}
	return lo
}

func foldRunesInto(s string, dst []rune) []rune {
	for _, r := range s {
		dst = append(dst, foldRune(r))
	}
	return dst
}

// foldRunesIntoASCII is foldRunesInto for a string known to be all-ASCII
// with room in dst's backing array: one rune per byte, folded inline, so
// the decoder and foldRune's SimpleFold orbit walk per candidate never run.
// Exact: ASCII fold is 'a'-'z' to 'A'-'Z', the same foldRune returns below 128.
func foldRunesIntoASCII(s string, dst []rune) []rune {
	for i := 0; i < len(s); i++ {
		c := rune(s[i])
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		dst = append(dst, c)
	}
	return dst
}

// Limit is how far a typo may stray and still earn a hint. A caller whose
// names are short enough for that to be noise sets its own ceiling through
// ClosestWithin.
const Limit = 3

const maxInt = int(^uint(0) >> 1)

// editDistanceFoldedWithin compares ar and br with a caller bound: the
// caller only needs to know whether the distance beats bound, so a row
// whose minimum already reaches bound proves the answer cannot be
// accepted and the rest of the rows are skipped. The returned distance
// is exact whenever it is below bound, and otherwise a value at or past
// bound, which callers compare only against bound. Levenshtein row minima
// are non-decreasing from one row to the next, so once a row's minimum
// reaches bound no later cell can drop below it.
func editDistanceFoldedWithin(ar, br []rune, prev, cur []int, bound int) (int, []int, []int) {
	if bound <= 0 {
		return 0, prev, cur
	}
	if len(br) > len(ar) {
		ar, br = br, ar
	}
	if d := len(ar) - len(br); d >= bound {
		return d, prev, cur
	}
	if len(br) == 0 {
		return len(ar), prev, cur
	}
	needed := len(br) + 1
	if cap(prev) < needed {
		prev = make([]int, needed)
		cur = make([]int, needed)
	} else {
		prev = prev[:needed]
		cur = cur[:needed]
	}
	k := bound - 1
	initHi := len(br)
	if k < initHi {
		initHi = k + 1
	}
	for j := 0; j <= initHi; j++ {
		prev[j] = j
	}
	// Ukkonen banded DP: any edit path staying below bound stays within
	// |i - j| <= k, so cells outside [i-k, i+k] are clamped to bound.
	for i := 1; i <= len(ar); i++ {
		jLo := 1
		if i-1 > k {
			jLo = i - k
		}
		jHi := len(br)
		if len(br)-i > k {
			jHi = i + k
		}
		var rowMin int
		if jLo == 1 {
			cur[0] = i
			rowMin = i
		} else {
			cur[jLo-1] = bound
			rowMin = bound
		}
		if jHi < len(br) {
			cur[jHi+1] = bound
		}
		a := ar[i-1]
		for j := jLo; j <= jHi; j++ {
			cost := 1
			if a == br[j-1] {
				cost = 0
			}
			v := min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			cur[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		prev, cur = cur, prev
		if rowMin >= bound {
			// The true distance is at least rowMin, so reporting rowMin
			// keeps every comparison the caller makes against bound
			// correct: it is rejected either way.
			return rowMin, prev, cur
		}
	}
	return prev[len(br)], prev, cur
}
