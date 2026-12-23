// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fuzzy holds the name forms the tool compares by. NFC and Fold are
// those forms, IsASCII is the fast answer that skips them for plain ASCII,
// and SearchFold is the looser form a typed filter searches by. Suggest is
// the "did you mean" behind a rejected name, and Closest the fuzzy match in it.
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

const (
	charPlain uint8 = 0 // '-', '0'-'9', 'a'-'z'
	charUpper uint8 = 1 // 'A'-'Z'
	charOther uint8 = 2 // everything else
)

var (
	// asciiLower maps 'A'-'Z' to 'a'-'z' and leaves all other bytes unchanged.
	asciiLower [256]byte
	// asciiUpper maps 'a'-'z' to 'A'-'Z' and leaves all other bytes unchanged.
	asciiUpper [256]byte
	// nameCharClass classifies each byte for plainName / asciiName / Sort.
	nameCharClass [256]uint8
	// foldLatin maps U+0080..U+017F to foldRune(r).
	foldLatin [256]uint16
	// searchFoldLatin maps U+0080..U+017F to its single-rune SearchFold result.
	// Every rune in U+0080..U+017F has CCC == 0, is not category Mn, and after
	// NFD + stripping Mn marks produces a single rune <= 0x017F.
	searchFoldLatin [256]uint16
)

func init() {
	for i := range 256 {
		b := byte(i)
		asciiLower[i] = b
		asciiUpper[i] = b
		nameCharClass[i] = charOther
		if b == '-' || ('0' <= b && b <= '9') {
			nameCharClass[i] = charPlain
		} else if 'a' <= b && b <= 'z' {
			asciiUpper[i] = b - ('a' - 'A')
			nameCharClass[i] = charPlain
		} else if 'A' <= b && b <= 'Z' {
			asciiLower[i] = b + ('a' - 'A')
			nameCharClass[i] = charUpper
		}
	}
	var utf8Buf [utf8.UTFMax]byte
	for i := range 256 {
		r := rune(0x80 + i)
		foldLatin[i] = uint16(foldRuneSlow(r))
		n := utf8.EncodeRune(utf8Buf[:], r)
		p := norm.NFD.Properties(utf8Buf[:n])
		decomp := p.Decomposition()
		if len(decomp) == 0 {
			searchFoldLatin[i] = foldLatin[i]
			continue
		}
		// Extract the single non-Mn base rune from the canonical decomposition.
		for j := 0; j < len(decomp); {
			dr, dsize := utf8.DecodeRune(decomp[j:])
			if !unicode.Is(unicode.Mn, dr) {
				searchFoldLatin[i] = uint16(foldRuneSlow(dr))
				break
			}
			j += dsize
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
	switch classifyNames(names) {
	case charPlain:
		slices.Sort(names)
		return
	case charUpper:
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

// classifyNames classifies a list in a single pass: charPlain if every name is
// lowercase ASCII letters, digits, and hyphens; charUpper if every name is
// ASCII letters (either case), digits, and hyphens; charOther otherwise.
func classifyNames(names []string) uint8 {
	var acc uint8
	for _, s := range names {
		acc |= nameClass(s)
		if acc >= charOther {
			return charOther
		}
	}
	return acc
}

func nameClass(s string) uint8 {
	var acc uint8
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

// plainNames reports whether every name is lowercase ASCII letters, digits,
// and hyphens only. Such names collate exactly as their bytes order —
// hyphen below digits below letters in both orders — so a byte sort gives
// the collation order without building a collator or locking one per
// comparison. Every built-in review and agent name is in this class.
func plainNames(names []string) bool {
	return classifyNames(names) == charPlain
}

// asciiNames reports whether every name is ASCII letters (either case),
// digits, and hyphens only. Each such rune has a single UCA collation element
// with primary weight in lowercase-ASCII byte order ('-' < '0'-'9' < 'a'-'z'),
// identical secondary weight, and tertiary weight placing lowercase before
// uppercase. compareASCIINames computes that exact order without a collator.
func asciiNames(names []string) bool {
	return classifyNames(names) < charOther
}

func compareASCIINames(a, b string) int {
	n := min(len(a), len(b))
	firstCaseDiff := 0
	for i := range n {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		// Every byte in asciiNames ('-', '0'-'9', 'A'-'Z', 'a'-'z') has bit 5
		// (0x20) set except 'A'-'Z', so |0x20 lowercases branchlessly.
		la, lb := ca|0x20, cb|0x20
		if la != lb {
			return int(la) - int(lb)
		}
		if firstCaseDiff == 0 {
			// Lowercase ('a'=97) > uppercase ('A'=65) in ASCII, and UCA root
			// collation orders lowercase before uppercase at tertiary level.
			firstCaseDiff = int(cb) - int(ca)
		}
	}
	if len(a) != len(b) {
		return len(a) - len(b)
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
		ca := nameClass(a)
		if ca < charOther {
			cb := nameClass(b)
			if cb < charOther {
				if ca == charPlain && cb == charPlain {
					return strings.Compare(a, b)
				}
				return compareASCIINames(a, b)
			}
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

// Closest returns the candidate nearest want within a small edit distance
// (half of want's length, at least one edit and at most Limit), compared case-insensitively and after Unicode normalization, or "" when
// nothing is close enough.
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

// ClosestWithin is Closest with the caller's own edit-distance ceiling, for a
// name short enough that the shared limit would be noise: three edits turn
// "limt" into "log", which reads as a guess rather than a correction.
func ClosestWithin(want string, candidates []string, max int) string {
	if want == "" || max < 0 {
		return ""
	}
	if !IsASCII(want) {
		return closestWithinGeneral(want, candidates, max, "", max, false, 0)
	}
	wantLen := len(want)
	best, bestD := "", max
	found := false
	var dpArr [64]int
	dp := dpArr[:]
	for i, c := range candidates {
		if c == "" {
			continue
		}
		candLen := len(c)
		// For any UTF-8 string, rune count after NFC is <= byte length, so a
		// candidate shorter than the lower length bound can be skipped before
		// scanning its bytes.
		if found && wantLen-candLen >= bestD || !found && wantLen-candLen > max {
			continue
		}
		if !IsASCII(c) {
			return closestWithinGeneral(want, candidates, max, best, bestD, found, i)
		}
		if found && candLen-wantLen >= bestD || !found && candLen-wantLen > max {
			continue
		}
		cutoff := bestD
		if !found {
			cutoff = maxInt
			if max < maxInt {
				cutoff = max + 1
			}
		}
		var d int
		d, dp = editDistanceASCIIWithin(want, c, dp, cutoff)
		if !found && d <= max || found && d < bestD {
			best, bestD, found = c, d, true
			if bestD == 0 {
				return best
			}
		}
	}
	return best
}

// closestWithinGeneral handles ClosestWithin when want or a candidate from
// startIdx onward is non-ASCII, resuming from the best match found so far.
func closestWithinGeneral(want string, candidates []string, max int, best string, bestD int, found bool, startIdx int) string {
	wantASCII := IsASCII(want)
	wantNorm := want
	if !wantASCII {
		wantNorm = norm.NFC.String(want)
		if wantNorm == "" {
			return ""
		}
		wantASCII = IsASCII(wantNorm)
	}
	var wantArr [32]rune
	var wantRunes []rune
	if wantASCII && len(wantNorm) <= len(wantArr) {
		wantRunes = foldRunesIntoASCII(wantNorm, wantArr[:0])
	} else {
		wantRunes = foldRunesInto(wantNorm, wantArr[:0])
	}
	wantLen := len(wantRunes)
	var dpArr [64]int
	dp := dpArr[:]
	var candArr [32]rune
	candBuf := candArr[:0]
	for _, c := range candidates[startIdx:] {
		if c == "" {
			continue
		}
		candASCII := IsASCII(c)
		if wantASCII && candASCII {
			candLen := len(c)
			if found && (candLen-wantLen >= bestD || wantLen-candLen >= bestD) ||
				!found && (candLen-wantLen > max || wantLen-candLen > max) {
				continue
			}
			cutoff := bestD
			if !found {
				cutoff = maxInt
				if max < maxInt {
					cutoff = max + 1
				}
			}
			var d int
			d, dp = editDistanceASCIIWithin(wantNorm, c, dp, cutoff)
			if !found && d <= max || found && d < bestD {
				best, bestD, found = c, d, true
				if bestD == 0 {
					return best
				}
			}
			continue
		}
		candNorm := c
		candLen := len(c)
		if !candASCII {
			// IsASCII already paid this candidate's scan, and NFC would
			// repay it before normalizing: call norm directly.
			candNorm = norm.NFC.String(c)
			if candNorm == "" {
				continue
			}
			candLen = utf8.RuneCountInString(candNorm)
		}
		if found && (candLen-wantLen >= bestD || wantLen-candLen >= bestD) ||
			!found && (candLen-wantLen > max || wantLen-candLen > max) {
			continue
		}
		if candASCII && candLen <= len(candArr) {
			candBuf = foldRunesIntoASCII(candNorm, candBuf[:0])
		} else {
			candBuf = foldRunesInto(candNorm, candBuf[:0])
		}
		cutoff := bestD
		if !found {
			cutoff = maxInt
			if max < maxInt {
				cutoff = max + 1
			}
		}
		var d int
		d, dp = editDistanceFoldedWithin(wantRunes, candBuf, dp, cutoff)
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

// upperASCII returns s with ASCII 'a'-'z' uppercased, using a stack buffer
// and 8-byte SWAR for short strings so the only allocation is the returned
// string itself.
func upperASCII(s string, firstLower int) string {
	if len(s) <= 32 {
		var buf [32]byte
		if firstLower > 0 {
			copy(buf[:], s[:firstLower])
		}
		i := firstLower
		for ; i+8 <= len(s); i += 8 {
			t := s[i:]
			w := uint64(t[0]) | uint64(t[1])<<8 | uint64(t[2])<<16 | uint64(t[3])<<24 |
				uint64(t[4])<<32 | uint64(t[5])<<40 | uint64(t[6])<<48 | uint64(t[7])<<56
			lower := ((w + 0x1f1f1f1f1f1f1f1f) &^ (w + 0x0505050505050505)) & 0x8080808080808080
			w ^= lower >> 2
			d := buf[i:]
			d[0] = byte(w)
			d[1] = byte(w >> 8)
			d[2] = byte(w >> 16)
			d[3] = byte(w >> 24)
			d[4] = byte(w >> 32)
			d[5] = byte(w >> 40)
			d[6] = byte(w >> 48)
			d[7] = byte(w >> 56)
		}
		for ; i < len(s); i++ {
			buf[i] = asciiUpper[s[i]]
		}
		return string(buf[:len(s)])
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:firstLower])
	for i := firstLower; i < len(s); i++ {
		b.WriteByte(asciiUpper[s[i]])
	}
	return b.String()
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
	i := 0
	for ; i+8 <= len(s); i += 8 {
		t := s[i:]
		w := uint64(t[0]) | uint64(t[1])<<8 | uint64(t[2])<<16 | uint64(t[3])<<24 |
			uint64(t[4])<<32 | uint64(t[5])<<40 | uint64(t[6])<<48 | uint64(t[7])<<56
		if w&0x8080808080808080 != 0 {
			return foldString(s, firstLower, i)
		}
		if firstLower < 0 && ((w+0x1f1f1f1f1f1f1f1f)&^(w+0x0505050505050505))&0x8080808080808080 != 0 {
			firstLower = i
		}
	}
	for ; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			return foldString(s, firstLower, i)
		}
		if firstLower < 0 && 'a' <= c && c <= 'z' {
			firstLower = i
		}
	}
	if firstLower < 0 {
		return s
	}
	return upperASCII(s, firstLower)
}

// foldString is Fold's non-ASCII path: foldRune per rune, returning s
// itself when every rune already reads as its fold. An invalid byte
// reads as utf8.RuneError of size 1, which foldRune leaves alone but
// which must still be rewritten as the replacement rune, so it starts
// the changed tail like any other changed rune.
func foldString(s string, firstLower, scanStart int) string {
	i := firstLower
	if i < 0 {
		i = scanStart
		for i < len(s) {
			c := s[i]
			if c < utf8.RuneSelf {
				if 'a' <= c && c <= 'z' {
					break
				}
				i++
				continue
			}
			if c >= 0xc2 && c <= 0xc5 && i+1 < len(s) && s[i+1]&0xc0 == 0x80 {
				r := (rune(c&0x1f) << 6) | rune(s[i+1]&0x3f)
				if rune(foldLatin[r-0x80]) != r {
					break
				}
				i += 2
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if (r == utf8.RuneError && size == 1) || foldRune(r) != r {
				break
			}
			i += size
		}
		if i >= len(s) {
			return s
		}
	}
	var stackBuf [32]byte
	if len(s) <= len(stackBuf)-utf8.UTFMax {
		n := copy(stackBuf[:], s[:i])
		for i < len(s) {
			c := s[i]
			if c < utf8.RuneSelf {
				if n >= len(stackBuf) {
					break
				}
				stackBuf[n] = asciiUpper[c]
				n++
				i++
				continue
			}
			if c >= 0xc2 && c <= 0xc5 && i+1 < len(s) && s[i+1]&0xc0 == 0x80 {
				fr := rune(foldLatin[((int(c&0x1f)<<6)|int(s[i+1]&0x3f))-0x80])
				if fr < utf8.RuneSelf {
					if n >= len(stackBuf) {
						break
					}
					stackBuf[n] = byte(fr)
					n++
				} else {
					if n+utf8.UTFMax > len(stackBuf) {
						break
					}
					n += utf8.EncodeRune(stackBuf[n:], fr)
				}
				i += 2
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				if n+utf8.UTFMax > len(stackBuf) {
					break
				}
				n += utf8.EncodeRune(stackBuf[n:], utf8.RuneError)
				i++
				continue
			}
			fr := foldRune(r)
			if n+utf8.UTFMax > len(stackBuf) {
				break
			}
			n += utf8.EncodeRune(stackBuf[n:], fr)
			i += size
		}
		if i >= len(s) {
			return string(stackBuf[:n])
		}
		var b strings.Builder
		b.Grow(len(s) + 8)
		b.Write(stackBuf[:n])
		writeFolded(&b, s[i:])
		return b.String()
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteString(s[:i])
	writeFolded(&b, s[i:])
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
// the NFD string. Runes in U+0080..U+017F have CCC == 0 and resolve
// directly through searchFoldLatin without touching norm's trie.
func SearchFold(s string) string {
	firstLower := -1
	i := 0
	for ; i+8 <= len(s); i += 8 {
		t := s[i:]
		w := uint64(t[0]) | uint64(t[1])<<8 | uint64(t[2])<<16 | uint64(t[3])<<24 |
			uint64(t[4])<<32 | uint64(t[5])<<40 | uint64(t[6])<<48 | uint64(t[7])<<56
		if w&0x8080808080808080 != 0 {
			return searchFoldNonASCII(s, firstLower, i)
		}
		if firstLower < 0 && ((w+0x1f1f1f1f1f1f1f1f)&^(w+0x0505050505050505))&0x8080808080808080 != 0 {
			firstLower = i
		}
	}
	for ; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			return searchFoldNonASCII(s, firstLower, i)
		}
		if firstLower < 0 && 'a' <= c && c <= 'z' {
			firstLower = i
		}
	}
	if firstLower < 0 {
		return s
	}
	return upperASCII(s, firstLower)
}

func searchFoldNonASCII(s string, firstLower, scanStart int) string {
	// Fast scan: check if s is already in SearchFold form (0 allocs).
	changeAt := firstLower
	if changeAt < 0 {
		i := scanStart
		for i < len(s) {
			c := s[i]
			if c < utf8.RuneSelf {
				if 'a' <= c && c <= 'z' {
					changeAt = i
					break
				}
				i++
				continue
			}
			if c >= 0xc2 && c <= 0xc5 && i+1 < len(s) && s[i+1]&0xc0 == 0x80 {
				r := (rune(c&0x1f) << 6) | rune(s[i+1]&0x3f)
				if rune(searchFoldLatin[r-0x80]) != r {
					changeAt = i
					break
				}
				i += 2
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				changeAt = i
				break
			}
			if unicode.Is(unicode.Mn, r) || decomposes(s[i:], r) || foldRune(r) != r {
				changeAt = i
				break
			}
			i += size
		}
		if changeAt < 0 {
			return s
		}
	}
	return searchFoldWrite(s, changeAt)
}

// searchFoldWrite writes s in SearchFold form knowing s[:changeAt] is already
// unchanged. Uses a stack buffer for short strings and falls back to norm.NFD
// only for Hangul syllables or non-Mn runes with non-zero CCC.
func searchFoldWrite(s string, changeAt int) string {
	var stackBuf [32]byte
	if len(s) <= len(stackBuf)-utf8.UTFMax {
		n := copy(stackBuf[:], s[:changeAt])
		i := changeAt
		for i < len(s) {
			c := s[i]
			if c < utf8.RuneSelf {
				if n >= len(stackBuf) {
					break
				}
				stackBuf[n] = asciiUpper[c]
				n++
				i++
				continue
			}
			if c >= 0xc2 && c <= 0xc5 && i+1 < len(s) && s[i+1]&0xc0 == 0x80 {
				fr := rune(searchFoldLatin[((int(c&0x1f)<<6)|int(s[i+1]&0x3f))-0x80])
				if fr < utf8.RuneSelf {
					if n >= len(stackBuf) {
						break
					}
					stackBuf[n] = byte(fr)
					n++
				} else {
					if n+utf8.UTFMax > len(stackBuf) {
						break
					}
					n += utf8.EncodeRune(stackBuf[n:], fr)
				}
				i += 2
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				if n+utf8.UTFMax > len(stackBuf) {
					break
				}
				n += utf8.EncodeRune(stackBuf[n:], utf8.RuneError)
				i++
				continue
			}
			if 0xAC00 <= r && r <= 0xD7A3 {
				return searchFoldTailNFD(s, i)
			}
			if unicode.Is(unicode.Mn, r) {
				i += size
				continue
			}
			p := norm.NFD.PropertiesString(s[i:])
			if p.CCC() != 0 {
				return searchFoldTailNFD(s, i)
			}
			decomp := p.Decomposition()
			if len(decomp) == 0 {
				if n+utf8.UTFMax > len(stackBuf) {
					break
				}
				n += utf8.EncodeRune(stackBuf[n:], foldRune(r))
				i += size
				continue
			}
			overflow := false
			for j := 0; j < len(decomp); {
				if dc := decomp[j]; dc < utf8.RuneSelf {
					if n >= len(stackBuf) {
						overflow = true
						break
					}
					stackBuf[n] = asciiUpper[dc]
					n++
					j++
					continue
				}
				dr, dsize := utf8.DecodeRune(decomp[j:])
				if !unicode.Is(unicode.Mn, dr) {
					if norm.NFD.Properties(decomp[j:]).CCC() != 0 {
						return searchFoldTailNFD(s, i)
					}
					if n+utf8.UTFMax > len(stackBuf) {
						overflow = true
						break
					}
					n += utf8.EncodeRune(stackBuf[n:], foldRune(dr))
				}
				j += dsize
			}
			if overflow {
				break
			}
			i += size
		}
		if i >= len(s) {
			return string(stackBuf[:n])
		}
		return searchFoldBuilder(s, stackBuf[:n], i)
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:changeAt])
	return searchFoldBuilderAppend(&b, s, changeAt)
}

func searchFoldBuilder(s string, prefix []byte, start int) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.Write(prefix)
	return searchFoldBuilderAppend(&b, s, start)
}

func searchFoldBuilderAppend(b *strings.Builder, s string, start int) string {
	for i := start; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			b.WriteByte(asciiUpper[c])
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		if r <= 0x17f {
			b.WriteRune(rune(searchFoldLatin[r-0x80]))
			i += size
			continue
		}
		if 0xAC00 <= r && r <= 0xD7A3 {
			return searchFoldTailNFD(s, i)
		}
		if unicode.Is(unicode.Mn, r) {
			i += size
			continue
		}
		p := norm.NFD.PropertiesString(s[i:])
		if p.CCC() != 0 {
			return searchFoldTailNFD(s, i)
		}
		decomp := p.Decomposition()
		if len(decomp) == 0 {
			b.WriteRune(foldRune(r))
			i += size
			continue
		}
		for j := 0; j < len(decomp); {
			if dc := decomp[j]; dc < utf8.RuneSelf {
				b.WriteByte(asciiUpper[dc])
				j++
				continue
			}
			dr, dsize := utf8.DecodeRune(decomp[j:])
			if !unicode.Is(unicode.Mn, dr) {
				if norm.NFD.Properties(decomp[j:]).CCC() != 0 {
					return searchFoldTailNFD(s, i)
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
	decomposed := norm.NFD.String(s)
	var b strings.Builder
	b.Grow(len(decomposed))
	for i := 0; i < len(decomposed); {
		if c := decomposed[i]; c < utf8.RuneSelf {
			b.WriteByte(asciiUpper[c])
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
			b.WriteByte(asciiUpper[c])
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
		return rune(asciiUpper[r])
	}
	if r <= 0x17f {
		return rune(foldLatin[r-0x80])
	}
	return foldRuneSlow(r)
}

func foldRuneSlow(r rune) rune {
	if r < 128 {
		return rune(asciiUpper[r])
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
		dst = append(dst, rune(asciiUpper[s[i]]))
	}
	return dst
}

// Limit is how far a typo may stray and still earn a hint. A caller whose
// names are short enough for that to be noise sets its own ceiling through
// ClosestWithin.
const Limit = 3

const maxInt = int(^uint(0) >> 1)

// editDistanceASCIIWithin computes case-folded Levenshtein distance between two
// all-ASCII strings with a caller bound, using direct byte indexing, common
// prefix/suffix stripping, and 1-row Ukkonen banded DP on dp.
func editDistanceASCIIWithin(a, b string, dp []int, bound int) (int, []int) {
	if bound <= 0 {
		return 0, dp
	}
	if len(b) > len(a) {
		a, b = b, a
	}
	if d := len(a) - len(b); d >= bound {
		return d, dp
	}
	// Strip common folded prefix and suffix: neither affects edit distance.
	i := 0
	for i < len(b) && asciiUpper[a[i]] == asciiUpper[b[i]] {
		i++
	}
	a, b = a[i:], b[i:]
	na, nb := len(a), len(b)
	for nb > 0 && asciiUpper[a[na-1]] == asciiUpper[b[nb-1]] {
		na--
		nb--
	}
	a, b = a[:na], b[:nb]
	if len(b) == 0 {
		return len(a), dp
	}
	if bound == 1 {
		return 1, dp
	}
	needed := len(b) + 1
	if cap(dp) < needed {
		dp = make([]int, needed)
	} else {
		dp = dp[:needed]
	}
	k := bound - 1
	initHi := len(b)
	if k < initHi {
		initHi = k + 1
	}
	for j := 0; j <= initHi; j++ {
		dp[j] = j
	}
	// 1-row Ukkonen banded DP: any edit path staying below bound stays within
	// |i - j| <= k, so cells outside [i-k, i+k] are clamped to bound.
	for i := 1; i <= len(a); i++ {
		jLo := 1
		if i-1 > k {
			jLo = i - k
		}
		jHi := len(b)
		if len(b)-i > k {
			jHi = i + k
		}
		diag := dp[jLo-1]
		var left, rowMin int
		if jLo == 1 {
			dp[0] = i
			left = i
			rowMin = i
		} else {
			left = bound
			rowMin = bound
		}
		if jHi < len(b) {
			dp[jHi+1] = bound
		}
		fa := asciiUpper[a[i-1]]
		for j := jLo; j <= jHi; j++ {
			up := dp[j]
			v := diag
			if fa != asciiUpper[b[j-1]] {
				v = min(up, left, diag) + 1
			}
			diag = up
			left = v
			dp[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin >= bound {
			return rowMin, dp
		}
	}
	return dp[len(b)], dp
}

// editDistanceFoldedWithin compares ar and br with a caller bound: the
// caller only needs to know whether the distance beats bound, so a row
// whose minimum already reaches bound proves the answer cannot be
// accepted and the rest of the rows are skipped. The returned distance
// is exact whenever it is below bound, and otherwise a value at or past
// bound, which callers compare only against bound. Levenshtein row minima
// are non-decreasing from one row to the next, so once a row's minimum
// reaches bound no later cell can drop below it.
func editDistanceFoldedWithin(ar, br []rune, dp []int, bound int) (int, []int) {
	if bound <= 0 {
		return 0, dp
	}
	if len(br) > len(ar) {
		ar, br = br, ar
	}
	if d := len(ar) - len(br); d >= bound {
		return d, dp
	}
	// Strip common prefix and suffix: neither affects edit distance.
	i := 0
	for i < len(br) && ar[i] == br[i] {
		i++
	}
	ar, br = ar[i:], br[i:]
	na, nb := len(ar), len(br)
	for nb > 0 && ar[na-1] == br[nb-1] {
		na--
		nb--
	}
	ar, br = ar[:na], br[:nb]
	if len(br) == 0 {
		return len(ar), dp
	}
	if bound == 1 {
		return 1, dp
	}
	needed := len(br) + 1
	if cap(dp) < needed {
		dp = make([]int, needed)
	} else {
		dp = dp[:needed]
	}
	k := bound - 1
	initHi := len(br)
	if k < initHi {
		initHi = k + 1
	}
	for j := 0; j <= initHi; j++ {
		dp[j] = j
	}
	// 1-row Ukkonen banded DP: any edit path staying below bound stays within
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
		diag := dp[jLo-1]
		var left, rowMin int
		if jLo == 1 {
			dp[0] = i
			left = i
			rowMin = i
		} else {
			left = bound
			rowMin = bound
		}
		if jHi < len(br) {
			dp[jHi+1] = bound
		}
		a := ar[i-1]
		for j := jLo; j <= jHi; j++ {
			up := dp[j]
			v := diag
			if a != br[j-1] {
				v = min(up, left, diag) + 1
			}
			diag = up
			left = v
			dp[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin >= bound {
			// The true distance is at least rowMin, so reporting rowMin
			// keeps every comparison the caller makes against bound
			// correct: it is rejected either way.
			return rowMin, dp
		}
	}
	return dp[len(br)], dp
}
