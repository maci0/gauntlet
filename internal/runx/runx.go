// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package runx is the shared subprocess kill and output-cap plumbing, plus
// the credential redaction and PATH handling every launch shares.
//
// Every external binary gauntlet launches (git, gh, a usage probe, a dsh
// config dump, the indexer) gets its own process group so a deadline kill
// takes children with it, a WaitDelay so a grandchild holding the pipes
// cannot park the caller, and, when the output is captured, a cap so a
// hostile listing cannot fill RAM.
package runx

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// SleepCtx waits for d, reporting false if ctx ends first.
func SleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// WaitGrace is how long Wait may sit on output pipes a grandchild of the
// killed child still holds before Guard and Bound give up on it. Every child
// launched through this package takes this bound unless it has a reason to
// name a shorter one, so one unreapable helper costs every caller the same
// bound rather than each spelling its own.
const WaitGrace = 10 * time.Second

// Writer keeps at most Limit bytes, then discards the rest so a pipe does
// not back-pressure the child into a hang. Hit is set once the cap is
// exceeded, so the caller can refuse a truncated listing.
//
// Write and Bytes/String/Capped are safe for concurrent use after
// construction (Limit fixed): Write runs on exec's copy goroutine, which
// writes while a caller may still read, and the mutex makes that
// interleaving a defined snapshot instead of interleaved buffer surgery.
// When WaitDelay expires, Cmd.Run returns while that goroutine may still
// be writing: the grandchild holding the output pipe is exactly the case
// WaitDelay exists for, and its bytes are still landing in the buffer after
// Run returns. Reads through String, Bytes and Capped therefore go through
// mu, and Bytes returns a copy, since handing the buffer's own slice to a
// caller racing a late Write would still race whatever copy the caller
// then reads from it, and the buffer's own slice would alias the next
// Write. A direct read of Hit races that late Write, so callers read
// Capped instead; Hit stays exported only as the flag Capped reports.
type Writer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	Limit int
	Hit   bool // written under mu in Write; read it through Capped()
}

// Write appends p up to Limit bytes and reports len(p) consumed, so a child never blocks on a full pipe. past the cap it sets Hit and discards.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Limit <= 0 {
		return w.buf.Write(p)
	}
	if w.Hit {
		return len(p), nil
	}
	room := w.Limit - w.buf.Len()
	if len(p) <= room {
		return w.buf.Write(p)
	}
	if room > 0 {
		_, _ = w.buf.Write(p[:room])
	}
	w.Hit = true
	return len(p), nil
}

// Capped reports whether the cap was exceeded. It is the read-side half of
// Hit: a direct read of the field races a late Write still running after
// WaitDelay, including the read after a Run that returned on WaitDelay
// while a grandchild still held the pipe.
func (w *Writer) Capped() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Hit
}

// Bytes returns a copy of what was written, under the same lock as Write.
func (w *Writer) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bytes.Clone(w.buf.Bytes())
}

// String returns what was written as a string, under the same lock as Write.
func (w *Writer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// Outcome classifies a failed run so a deadline kill does not read like a
// crash. A child the caller's own deadline killed returns "signal: killed" or
// "exit status 128", which no operator can tell apart from a genuine failure
// and which makes the commonest cause (a hung remote, a wedged binary)
// unreadable. Naming the deadline is what turns that into a diagnosable
// report, and wrapping both errors keeps errors.Is(err,
// context.DeadlineExceeded) working for a caller that classifies. Returns nil
// for a successful run.
func Outcome(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%w: %w", ctxErr, err)
	}
	return err
}

// Bound is Guard plus capped stdout and stderr. The caller still runs cmd.
func Bound(cmd *exec.Cmd, limit int, wait time.Duration) (out, errOut *Writer) {
	Guard(cmd, wait)
	out = &Writer{Limit: limit}
	errOut = &Writer{Limit: limit}
	cmd.Stdout, cmd.Stderr = out, errOut
	return out, errOut
}

// userinfoRe matches the userinfo of a URL (the "alice:token@" in
// https://alice:token@host/...), including ssh:// and git:// spellings git
// prints. git@host:path SSH syntax has no "://", so it is left alone.
var userinfoRe = regexp.MustCompile(`(?i)((?:https?|ssh|git|ftps?)://)[^/?#\s"]*@`)

// RedactUserinfo strips URL userinfo from s so a credential-bearing remote
// does not land in an error string. Idempotent; strings with no "://" are
// returned unchanged.
func RedactUserinfo(s string) string {
	if !strings.Contains(s, "://") || !strings.Contains(s, "@") {
		return s
	}
	return redactUserinfo(s)
}

func eqFoldASCII(a, lower string) bool {
	if len(a) != len(lower) {
		return false
	}
	for i := range len(a) {
		if a[i]|32 != lower[i] {
			return false
		}
	}
	return true
}

func hasUserinfoSchemeBefore(s string, p int) (matched, nonASCII bool) {
	// Check up to 6 bytes before "://" for non-ASCII (e.g. 'ſ' U+017F folding
	// to 's' under Go's (?i) in "httpſ://", "ſsh://", "ftpſ://").
	lo := max(0, p-6)
	for i := lo; i < p; i++ {
		if s[i] >= 0x80 {
			return false, true
		}
	}
	if p >= 5 && eqFoldASCII(s[p-5:p], "https") {
		return true, false
	}
	if p >= 4 && (eqFoldASCII(s[p-4:p], "http") || eqFoldASCII(s[p-4:p], "ftps")) {
		return true, false
	}
	if p >= 3 && (eqFoldASCII(s[p-3:p], "ssh") || eqFoldASCII(s[p-3:p], "git") || eqFoldASCII(s[p-3:p], "ftp")) {
		return true, false
	}
	return false, false
}

// redactUserinfo is an exact ASCII fast path for userinfoRe, falling back to
// userinfoRe only when non-ASCII bytes precede "://" (Unicode case folding).
func redactUserinfo(s string) string {
	var b strings.Builder
	last := 0
	pos := 0
	redacted := false
	for pos < len(s) {
		rel := strings.Index(s[pos:], "://")
		if rel < 0 {
			break
		}
		p := pos + rel
		matched, nonASCII := hasUserinfoSchemeBefore(s, p)
		if nonASCII {
			return userinfoRe.ReplaceAllString(s, "$1")
		}
		if !matched {
			pos = p + 3
			continue
		}
		lastAt := -1
		j := p + 3
		for ; j < len(s); j++ {
			switch s[j] {
			case '@':
				lastAt = j
			case '/', '?', '#', '"', ' ', '\t', '\n', '\f', '\r':
				goto endAuthority
			}
		}
	endAuthority:
		if lastAt >= 0 {
			if !redacted {
				b.Grow(len(s))
				redacted = true
			}
			b.WriteString(s[last : p+3])
			last = lastAt + 1
			pos = lastAt + 1
		} else {
			pos = j
		}
	}
	if !redacted {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

var (
	// secretAssignRe is a NAME=value or "NAME": "value" pair whose name says
	// the value is a credential. The value is a run of characters a shell or a
	// JSON body would carry one in, so an export line, an env dump, and a
	// config error all match.
	secretAssignRe = regexp.MustCompile(
		`(?i)\b([A-Z0-9_]*(?:API_?KEY|SECRET|TOKEN|PASSWORD|PASSWD|CREDENTIALS?)[A-Z0-9_]*)"?` +
			`\s*[:=]\s*"?([^\s",;']+)("?)`)
	// secretPrefixRe is a credential recognized by its own fixed prefix, with
	// no name to key off. The prefixes are the published formats of the tokens
	// a coding agent holds; each is long and the character after it is
	// specific enough that ordinary prose and identifiers do not match.
	secretPrefixRe = regexp.MustCompile(
		`\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{20,}` +
			`|glpat-[A-Za-z0-9_-]{16,}|xox[bp]-[A-Za-z0-9-]{16,}|AKIA[0-9A-Z]{16})\b`)

	// secretFlagRe is a credential passed the way a command line passes one:
	// as the value after a flag whose name says what it carries. The
	// assignment rule above needs NAME=value, which is the spelling an export
	// line and a JSON body use, so on a persisted argv it caught "--api-key=…"
	// and missed "--api-key …" -- the form a shell actually produces, and the
	// one every agent CLI documents.
	//
	// The flag names are enumerated rather than pattern-matched. The open
	// spelling ("--anything-TOKEN …") is what this file's other patterns use,
	// and it is wrong here: gauntlet itself has --token-budget, whose value is
	// a count, and redacting it would cost the run's record its meaning for
	// nothing. A fixed list of the names that carry a credential cannot pick
	// up the next budget flag.
	secretFlagRe = regexp.MustCompile(
		`(?i)(-{1,2}(?:api[-_]?key|auth[-_]?token|access[-_]?token|bearer[-_]?token|` +
			`bot[-_]?token|auth|credential|credentials|password|passwd|secret|token))\s+` +
			`([^\s"']+)`)

	// secretAuthRe is a credential in the one spelling the header carries it:
	// a name, a scheme, and an opaque value. The value of an Authorization
	// header is whatever the issuer minted -- a JWT, a session id, an opaque
	// random string -- so secretPrefixRe cannot recognize it by shape and
	// secretAssignRe cannot reach it, because the scheme sits between the
	// name and the value ("Authorization: Bearer <token>"). The header name is
	// the only thing that says what it is, and a rejected request is reported
	// by printing the request, which is the line that reaches an error string,
	// a report, and the run journal.
	//
	// The scheme is required, which is what the grammar says: a header's value
	// is `auth-scheme [ 1*SP ( token68 / #auth-param ) ]`, so there is no
	// spelling that carries a credential without one. Requiring it is also
	// what keeps a bare word from being taken for one -- "authorization:
	// required" in a status line and "Authorization: Negotiate" naming the
	// scheme of a challenge are both left whole. A scheme with no value after
	// it does not match either, so a challenge that names only its scheme
	// reads as it was written.
	secretAuthRe = regexp.MustCompile(
		`(?i)\b((?:proxy-)?authorization)\s*[:=]\s*` +
			`[A-Za-z][A-Za-z0-9+._-]{0,15}\s+([^\s"',;]+)`)
)

// secretValueMin is the shortest value RedactSecrets replaces. A shorter
// one is a flag, a placeholder, or a path fragment rather than a credential,
// and redacting those would cost the note its meaning for nothing.
const secretValueMin = 8

// Redacted is what a credential is replaced with. It carries no shape any
// pattern here matches, so redaction is idempotent.
const Redacted = "[redacted]"

// mayCarrySecret is a cheap prefilter for RedactSecrets: every pattern it
// runs carries one of these trigrams (case-insensitively): a credential
// word core (key, sec, tok, pas, cre, aut, api, aki, bea for --bearer, bot
// for --bot-token), a fixed token-prefix head (sk-, ghp_/gho_/ghu_/ghs_/ghr_
// for gh[pousr]_, github_pat_ and glpat- via git/glp, xox), or "://" for
// userinfo — and, for the assign/flag/header patterns, the separator
// after the name that pattern requires (see secretHintsOf). A line with
// none cannot match any pattern, so the five regexes are skipped for
// most agent output. Overmatching only costs the regex pass; the switch
// mirrors normalize.maybeError. BenchmarkRedactPerLine times this sink
// in the shipped mode (make bench) as two cost classes; its miss/hit
// split is the cost-class figure, not this comment. No figure lives
// here: a packed ns/op or allocs count without its base, hardware and
// noise floor lets a reader credit a wall-time difference inside A/A
// spread to any change that touches this sink.
//
// The trigram scan is byte-wise, but the patterns are (?i): Go folds K
// (U+212A) to k and ſ (U+017F) to s, so "TOKEN=…" and "PAſSWORD=…" match
// secretAssignRe while carrying no ASCII trigram — a byte scan alone let
// both through with the credential standing. A non-ASCII byte therefore
// trips the prefilter outright: the regex passes run on the rare
// non-ASCII line and the fast path stays on the ASCII majority it exists
// for.
//
// secretHints is the per-pass form of the prefilter: one scan of s
// records which pattern families can match, so RedactSecrets runs only
// those passes instead of rescanning for "://" and then running every
// regex on a line only one can hit. Each bit is a necessary condition
// for its pass: every literal a pattern requires carries one of the
// trigrams (case-insensitively lowered) that set the bit. The union of
// the bits is mayCarrySecret's old condition, unchanged.
type secretHints struct {
	url    bool // "://" followed by "@" later on the line: the userinfo pass can match
	assign bool // a credential-name trigram with ":=" later on the line, or foldable/invalid non-ASCII
	flag   bool // a flag trigram after '-'/'_' with whitespace later on the line, or foldable/invalid non-ASCII
	auth   bool // "aut" with ":=" later on the line, or foldable/invalid non-ASCII
	prefix bool // sk-/gh?_*/git/glp/xox/aki: the fixed-prefix pass can match (case-sensitive ASCII)
}

// secretTrigScan scans s branchlessly for the 16 hint trigrams, non-ASCII
// bytes, and pass-gating separators using one 2 KB table lookup per byte.
// Returned bits 0..15 are matched trigrams, bit 16 indicates non-ASCII, and
// bits 17..20 indicate ':'/'=', '-', '@', and RE2 whitespace respectively.
func secretTrigScan(s string) uint32 {
	if len(s) < 3 {
		var meta uint64
		for i := range len(s) {
			meta |= secretTrigTbl[s[i]]
		}
		return uint32((meta >> 32) & 0x1F0000)
	}
	v0 := secretTrigTbl[s[0]]
	v1 := secretTrigTbl[s[1]]
	var hits uint64
	meta := v0 | v1
	for len(s) >= 6 {
		v2 := secretTrigTbl[s[2]]
		v3 := secretTrigTbl[s[3]]
		v4 := secretTrigTbl[s[4]]
		v5 := secretTrigTbl[s[5]]
		hits |= (v0 & (v1 >> 16) & (v2 >> 32)) |
			(v1 & (v2 >> 16) & (v3 >> 32)) |
			(v2 & (v3 >> 16) & (v4 >> 32)) |
			(v3 & (v4 >> 16) & (v5 >> 32))
		meta |= v2 | v3 | v4 | v5
		v0, v1 = v4, v5
		s = s[4:]
	}
	for len(s) >= 3 {
		v2 := secretTrigTbl[s[2]]
		hits |= v0 & (v1 >> 16) & (v2 >> 32)
		meta |= v2
		v0, v1 = v1, v2
		s = s[1:]
	}
	return uint32(hits&0xFFFF) | uint32((meta>>32)&0x1F0000)
}

func secretHintsOf(s string) secretHints {
	hits := secretTrigScan(s)
	trig := hits & secretTrigAllMask
	if trig == 0 {
		return secretHints{}
	}
	if trig&^secretTrigPrefixMask == 0 {
		return secretHints{prefix: true}
	}
	return secretHintsSlow(s)
}

func secretHintsSlow(s string) secretHints {
	var h secretHints
	n := len(s)
	// Each gated pattern needs a separator after its name that the
	// trigram alone does not prove: userinfoRe an "@" after "://",
	// secretAssignRe a ":" or "=", secretFlagRe a "-name value" shape
	// (a dash before the name, a whitespace run after it), secretAuthRe
	// a ":" or "=" after an "aut" name. Non-ASCII bytes are decoded and
	// only arm assign/flag/auth when they are invalid UTF-8 or the two
	// runes Go folds to ASCII letters ('ſ' and 'K'); prefix is
	// case-sensitive ASCII so non-ASCII never arms it.
	pendURL, pendAssign, pendFlag, pendAuth := false, false, false, false
	for i := 0; i < n; i++ {
		cls := secretByteCls[s[i]]
		if cls == 0 {
			continue
		}
		if cls&secretClsNonASCII != 0 {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError || r == 'ſ' || r == 'K' {
				h.assign = true
				h.flag = true
				h.auth = true
				if h.url && h.prefix {
					return h
				}
			}
			i += size - 1
			continue
		}
		if cls&secretClsSep != 0 {
			switch s[i] {
			case '@':
				if pendURL {
					h.url = true
					if h.assign && h.flag && h.auth && h.prefix {
						return h
					}
				}
			case ':', '=':
				if pendAssign {
					h.assign = true
				}
				if pendAuth {
					h.auth = true
				}
				if h.url && h.assign && h.flag && h.auth && h.prefix {
					return h
				}
			default:
				if pendFlag {
					h.flag = true
					if h.url && h.assign && h.flag && h.auth && h.prefix {
						return h
					}
				}
			}
		}
		if cls&secretClsTrig == 0 || i+3 > n ||
			((h.assign || pendAssign) && (h.auth || pendAuth) && (h.flag || pendFlag) && (h.url || pendURL) && h.prefix) {
			continue
		}
		a, b, c := s[i]|32, s[i+1]|32, s[i+2]|32
		switch a {
		case ':':
			if b == '/' && c == '/' {
				pendURL = true
			}
		case 'k':
			if b == 'e' && c == 'y' {
				pendAssign = true
				if i > 0 && (s[i-1] == '-' || s[i-1] == '_') {
					pendFlag = true
				}
			}
		case 's':
			if b == 'e' && c == 'c' {
				pendAssign = true
				if i > 0 && (s[i-1] == '-' || s[i-1] == '_') {
					pendFlag = true
				}
			} else if b == 'k' && c == '-' {
				h.prefix = true
			}
		case 't':
			if b == 'o' && c == 'k' {
				pendAssign = true
				if i > 0 && (s[i-1] == '-' || s[i-1] == '_') {
					pendFlag = true
				}
			}
		case 'p':
			if b == 'a' && c == 's' {
				pendAssign = true
				if i > 0 && (s[i-1] == '-' || s[i-1] == '_') {
					pendFlag = true
				}
			}
		case 'c':
			if b == 'r' && c == 'e' {
				pendAssign = true
				if i > 0 && (s[i-1] == '-' || s[i-1] == '_') {
					pendFlag = true
				}
			}
		case 'a':
			if b == 'u' && c == 't' {
				if i > 0 && s[i-1] == '-' {
					pendFlag = true
				}
				pendAuth = true
			} else if b == 'p' && c == 'i' {
				pendAssign = true
				if i > 0 && (s[i-1] == '-' || s[i-1] == '_') {
					pendFlag = true
				}
			} else if b == 'k' && c == 'i' {
				h.prefix = true
			}
		case 'b':
			if (b == 'e' && c == 'a') || (b == 'o' && c == 't') {
				if i > 0 && s[i-1] == '-' {
					pendFlag = true
				}
			}
		case 'g':
			if (b == 'h' && (c == 'p' || c == 'o' || c == 'u' || c == 's' || c == 'r')) ||
				(b == 'i' && c == 't') || (b == 'l' && c == 'p') {
				h.prefix = true
			}
		case 'x':
			if b == 'o' && c == 'x' {
				h.prefix = true
			}
		}
		if h.url && h.assign && h.flag && h.auth && h.prefix {
			return h
		}
	}
	return h
}

// secretTrigTbl packs the 16 hint trigram position masks, a non-ASCII bit,
// and separator presence bits per byte:
//   - bits  0..15: trigrams whose 1st byte is b
//   - bits 16..31: trigrams whose 2nd byte is b
//   - bits 32..47: trigrams whose 3rd byte is b
//   - bit      48: b >= 0x80 (non-ASCII)
//   - bit      49: ':' or '='
//   - bit      50: '-'
//   - bit      51: '@'
//   - bit      52: RE2 whitespace (' ', '\t', '\n', '\f', '\r')
const (
	secretTrigURLMask    uint32 = 1 << 0
	secretTrigNonASCII   uint32 = 1 << 16
	secretTrigSepAssign  uint32 = 1 << 17
	secretTrigSepDash    uint32 = 1 << 18
	secretTrigSepAt      uint32 = 1 << 19
	secretTrigSepSpace   uint32 = 1 << 20
	secretTrigAllMask    uint32 = 0x1FFFF
	secretTrigPrefixMask uint32 = 0b1111_1100_0000_0000
	secretTrigAuthMask   uint32 = (1 << 7) | secretTrigNonASCII
	secretTrigAssignMask uint32 = 0b0000_0000_0111_1110 | secretTrigNonASCII
	secretTrigFlagMask   uint32 = 0b0000_0011_1111_1110 | secretTrigNonASCII
)

var secretTrigTbl = func() [256]uint64 {
	var t [256]uint64
	add := func(bit uint, c0, c1, c2 string) {
		m0 := uint64(1) << bit
		m1 := m0 << 16
		m2 := m0 << 32
		for i := range len(c0) {
			t[c0[i]] |= m0
		}
		for i := range len(c1) {
			t[c1[i]] |= m1
		}
		for i := range len(c2) {
			t[c2[i]] |= m2
		}
	}
	add(0, ":", "/", "/")
	add(1, "kK", "eE", "yY")
	add(2, "sS", "eE", "cC")
	add(3, "tT", "oO", "kK")
	add(4, "pP", "aA", "sS")
	add(5, "cC", "rR", "eE")
	add(6, "aA", "pP", "iI")
	add(7, "aA", "uU", "tT")
	add(8, "bB", "eE", "aA")
	add(9, "bB", "oO", "tT")
	// Bits 10..15 match secretTrigPrefixMask.
	add(10, "sS", "kK", "-")
	add(11, "aA", "kK", "iI")
	add(12, "gG", "hH", "pPoOuUsSrR")
	add(13, "gG", "iI", "tT")
	add(14, "gG", "lL", "pP")
	add(15, "xX", "oO", "xX")
	for b := 0x80; b < 256; b++ {
		t[b] = 1 << 48
	}
	t[':'] |= 1 << 49
	t['='] |= 1 << 49
	t['-'] |= 1 << 50
	t['@'] |= 1 << 51
	for _, b := range []byte{' ', '\t', '\n', '\f', '\r'} {
		t[b] |= 1 << 52
	}
	return t
}()

const (
	secretClsTrig     = 1 << 0
	secretClsSep      = 1 << 1
	secretClsNonASCII = 1 << 2
)

// secretByteCls classifies each byte for secretHintsSlow so normal ASCII bytes
// that are neither separators nor trigram starts skip in a single table lookup.
var secretByteCls = func() [256]uint8 {
	var t [256]uint8
	for _, b := range []byte{':', 'a', 'A', 'b', 'B', 'c', 'C', 'g', 'G', 'k', 'K', 'p', 'P', 's', 'S', 't', 'T', 'x', 'X'} {
		t[b] |= secretClsTrig
	}
	for _, b := range []byte{'@', ':', '=', ' ', '\t', '\n', '\r', '\v', '\f'} {
		t[b] |= secretClsSep
	}
	for b := 0x80; b < 256; b++ {
		t[b] = secretClsNonASCII
	}
	return t
}()

func mayCarrySecret(s string) bool {
	h := secretHintsOf(s)
	return h.url || h.assign || h.flag || h.auth || h.prefix
}

// RedactSecrets replaces credentials in s: a value assigned to a name that says
// it is one, the value after a flag that names a credential, the value of an
// Authorization header, a token recognized by the fixed prefix its issuer
// gives it, and the userinfo of a URL.
//
// It is for text that came out of a child process, and for the command line a
// run journals. Every launch gauntlet makes runs an agent or a helper with the
// operator's credentials in its environment, and a rejected key is reported by
// printing it: the line then reaches an error string, a report, and the run
// journal, all of which outlive the run and are read by people who are not the
// operator. RedactUserinfo covers the one shape git prints, and cannot see
// this one.
func RedactSecrets(s string) string {
	hits := secretTrigScan(s)
	if hits&secretTrigAllMask == 0 {
		return s
	}
	// A URL carrying a password is a credential whoever wrote the line, and the
	// text reaching this function is not always the single line FirstLine has
	// already cleaned: a persisted argv is one argument, not one line. The
	// userinfo runs to the closing "@", so the scheme, the host, and the path
	// around it are kept and only the part that authenticates is not.
	//
	// Each pass runs only when its trigram bit (or non-ASCII for (?i) passes)
	// and required ASCII separator bits are set. When a pass modifies s,
	// rescanning with secretTrigScan preserves the guarantee that a rewrite
	// joining bytes on either side of a removed span can never bypass a later
	// pass while skipping un-hinted passes.
	if hits&secretTrigURLMask != 0 && hits&secretTrigSepAt != 0 {
		if next := redactUserinfo(s); next != s {
			s = next
			hits = secretTrigScan(s)
		}
	}
	if hits&secretTrigFlagMask != 0 && hits&secretTrigSepDash != 0 && hits&secretTrigSepSpace != 0 {
		if next := redactFlag(s); next != s {
			s = next
			hits = secretTrigScan(s)
		}
	}
	if hits&secretTrigAssignMask != 0 && hits&secretTrigSepAssign != 0 {
		if next := redactAssign(s); next != s {
			s = next
			hits = secretTrigScan(s)
		}
	}
	if hits&secretTrigAuthMask != 0 && hits&secretTrigSepAssign != 0 && hits&secretTrigSepSpace != 0 {
		if next := redactAuth(s); next != s {
			s = next
			hits = secretTrigScan(s)
		}
	}
	if hits&secretTrigPrefixMask != 0 {
		s = redactSecretPrefix(s)
	}
	return s
}

const (
	pfxClsWord       = 1 << 0 // [0-9A-Za-z_]
	pfxClsAlnum      = 1 << 1 // [0-9A-Za-z]
	pfxClsUpperDigit = 1 << 2 // [0-9A-Z]
)

var prefixCharTbl = func() [256]uint8 {
	var t [256]uint8
	for c := byte('0'); c <= '9'; c++ {
		t[c] = pfxClsWord | pfxClsAlnum | pfxClsUpperDigit
	}
	for c := byte('A'); c <= 'Z'; c++ {
		t[c] = pfxClsWord | pfxClsAlnum | pfxClsUpperDigit
	}
	for c := byte('a'); c <= 'z'; c++ {
		t[c] = pfxClsWord | pfxClsAlnum
	}
	t['_'] = pfxClsWord
	return t
}()

func isWordByte(c byte) bool {
	return prefixCharTbl[c]&pfxClsWord != 0
}

// redactSecretPrefix is an exact byte-scanner equivalent of
// secretPrefixRe.ReplaceAllString(s, Redacted).
func redactSecretPrefix(s string) string {
	n := len(s)
	if n < 19 {
		return s
	}
	var b strings.Builder
	last := 0
	redacted := false
	for i := 0; i <= n-19; i++ {
		rel := strings.IndexAny(s[i:n-18], "sgxA")
		if rel < 0 {
			break
		}
		i += rel
		c := s[i]
		if i > 0 && isWordByte(s[i-1]) {
			continue
		}
		end := -1
		switch c {
		case 's':
			if s[i+1] == 'k' && s[i+2] == '-' {
				j := i + 3
				for j < n && (prefixCharTbl[s[j]]&pfxClsWord != 0 || s[j] == '-') {
					j++
				}
				minEnd := i + 3 + 16
				for j >= minEnd && (isWordByte(s[j-1]) == (j < n && isWordByte(s[j]))) {
					j--
				}
				if j >= minEnd {
					end = j
				}
			}
		case 'g':
			if i+20 <= n && s[i+1] == 'h' &&
				(s[i+2] == 'p' || s[i+2] == 'o' || s[i+2] == 'u' || s[i+2] == 's' || s[i+2] == 'r') &&
				s[i+3] == '_' {
				j := i + 4
				for j < n && prefixCharTbl[s[j]]&pfxClsAlnum != 0 {
					j++
				}
				if j >= i+4+16 && (j == n || !isWordByte(s[j])) {
					end = j
				}
			} else if i+31 <= n && s[i:i+11] == "github_pat_" {
				j := i + 11
				for j < n && prefixCharTbl[s[j]]&pfxClsWord != 0 {
					j++
				}
				if j >= i+11+20 {
					end = j
				}
			} else if i+22 <= n && s[i:i+6] == "glpat-" {
				j := i + 6
				for j < n && (prefixCharTbl[s[j]]&pfxClsWord != 0 || s[j] == '-') {
					j++
				}
				minEnd := i + 6 + 16
				for j >= minEnd && (isWordByte(s[j-1]) == (j < n && isWordByte(s[j]))) {
					j--
				}
				if j >= minEnd {
					end = j
				}
			}
		case 'x':
			if i+21 <= n && s[i+1] == 'o' && s[i+2] == 'x' &&
				(s[i+3] == 'b' || s[i+3] == 'p') && s[i+4] == '-' {
				j := i + 5
				for j < n && (prefixCharTbl[s[j]]&pfxClsAlnum != 0 || s[j] == '-') {
					j++
				}
				minEnd := i + 5 + 16
				for j >= minEnd && (isWordByte(s[j-1]) == (j < n && isWordByte(s[j]))) {
					j--
				}
				if j >= minEnd {
					end = j
				}
			}
		case 'A':
			if i+20 <= n && s[i+1] == 'K' && s[i+2] == 'I' && s[i+3] == 'A' {
				ok := true
				for j := i + 4; j < i+20; j++ {
					if prefixCharTbl[s[j]]&pfxClsUpperDigit == 0 {
						ok = false
						break
					}
				}
				if ok && (i+20 == n || !isWordByte(s[i+20])) {
					end = i + 20
				}
			}
		}
		if end > 0 {
			if !redacted {
				if i == 0 && end == n {
					return Redacted
				}
				b.Grow(n)
				redacted = true
			}
			b.WriteString(s[last:i])
			b.WriteString(Redacted)
			last = end
			i = end - 1
		}
	}
	if !redacted {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func isRE2Space(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

func isFlagValStop(c byte) bool {
	return isRE2Space(c) || c == '"' || c == '\''
}

func isAssignValStop(c byte) bool {
	return isRE2Space(c) || c == '"' || c == ',' || c == ';' || c == '\''
}

func isAuthSchemeFirst(c byte) bool {
	lc := c | 32
	return lc >= 'a' && lc <= 'z'
}

func isAuthSchemeCont(c byte) bool {
	return prefixCharTbl[c]&pfxClsWord != 0 || c == '+' || c == '.' || c == '-'
}

// eqFoldCheckASCII compares s[pos:pos+len(lower)] to lower (pure ASCII a-z).
// If any inspected byte is non-ASCII, nonASCII is true so callers can fall back
// to the RE2 engine for Unicode case folding ('ſ', 'K').
func eqFoldCheckASCII(s string, pos int, lower string) (matched, nonASCII bool) {
	if pos+len(lower) > len(s) {
		return false, false
	}
	for i := range len(lower) {
		c := s[pos+i]
		if c >= 0x80 {
			return false, true
		}
		if c|32 != lower[i] {
			return false, false
		}
	}
	return true, false
}

// matchFlagKeyword matches secretFlagRe's flag-name alternation at s[k:] when
// immediately followed by RE2 whitespace, returning the whitespace index or -1.
func matchFlagKeyword(s string, k int) (end int, nonASCII bool) {
	n := len(s)
	c := s[k]
	if c >= 0x80 {
		return -1, true
	}
	matchOptSepToken := func(j int) (int, bool) {
		if j < n && (s[j] == '-' || s[j] == '_') {
			j++
		}
		ok, na := eqFoldCheckASCII(s, j, "token")
		if na {
			return -1, true
		}
		if ok && j+5 < n && isRE2Space(s[j+5]) {
			return j + 5, false
		}
		return -1, false
	}
	switch c | 32 {
	case 'a':
		if ok, na := eqFoldCheckASCII(s, k, "api"); na {
			return -1, true
		} else if ok {
			j := k + 3
			if j < n && (s[j] == '-' || s[j] == '_') {
				j++
			}
			if ok2, na2 := eqFoldCheckASCII(s, j, "key"); na2 {
				return -1, true
			} else if ok2 && j+3 < n && isRE2Space(s[j+3]) {
				return j + 3, false
			}
			return -1, false
		}
		if ok, na := eqFoldCheckASCII(s, k, "auth"); na {
			return -1, true
		} else if ok {
			j := k + 4
			if j < n && isRE2Space(s[j]) {
				return j, false
			}
			return matchOptSepToken(j)
		}
		if ok, na := eqFoldCheckASCII(s, k, "access"); na {
			return -1, true
		} else if ok {
			return matchOptSepToken(k + 6)
		}
	case 'b':
		if ok, na := eqFoldCheckASCII(s, k, "bearer"); na {
			return -1, true
		} else if ok {
			return matchOptSepToken(k + 6)
		}
		if ok, na := eqFoldCheckASCII(s, k, "bot"); na {
			return -1, true
		} else if ok {
			return matchOptSepToken(k + 3)
		}
	case 'c':
		if ok, na := eqFoldCheckASCII(s, k, "credential"); na {
			return -1, true
		} else if ok {
			j := k + 10
			if j < n && isRE2Space(s[j]) {
				return j, false
			}
			if j < n && s[j] >= 0x80 {
				return -1, true
			}
			if j+1 < n && (s[j] == 's' || s[j] == 'S') && isRE2Space(s[j+1]) {
				return j + 1, false
			}
		}
	case 'p':
		if ok, na := eqFoldCheckASCII(s, k, "pass"); na {
			return -1, true
		} else if ok {
			if ok2, na2 := eqFoldCheckASCII(s, k+4, "word"); na2 {
				return -1, true
			} else if ok2 && k+8 < n && isRE2Space(s[k+8]) {
				return k + 8, false
			}
			if ok2, na2 := eqFoldCheckASCII(s, k+4, "wd"); na2 {
				return -1, true
			} else if ok2 && k+6 < n && isRE2Space(s[k+6]) {
				return k + 6, false
			}
		}
	case 's':
		if ok, na := eqFoldCheckASCII(s, k, "secret"); na {
			return -1, true
		} else if ok && k+6 < n && isRE2Space(s[k+6]) {
			return k + 6, false
		}
	case 't':
		if ok, na := eqFoldCheckASCII(s, k, "token"); na {
			return -1, true
		} else if ok && k+5 < n && isRE2Space(s[k+5]) {
			return k + 5, false
		}
	}
	return -1, false
}

// redactFlag is an exact ASCII byte-scanner equivalent of
// replaceSubmatch(s, secretFlagRe), falling back to secretFlagRe only when
// non-ASCII bytes appear where a flag keyword could fold ('ſ', 'K').
func redactFlag(s string) string {
	n := len(s)
	var b strings.Builder
	last := 0
	pos := 0
	redacted := false
	for pos < n {
		rel := strings.IndexByte(s[pos:], '-')
		if rel < 0 {
			break
		}
		i := pos + rel
		k := i + 1
		if k < n && s[k] == '-' {
			k++
		}
		if k >= n {
			break
		}
		if s[k] == '-' {
			pos = i + 1
			continue
		}
		kwEnd, nonASCII := matchFlagKeyword(s, k)
		if nonASCII {
			return replaceSubmatch(s, secretFlagRe)
		}
		if kwEnd < 0 {
			pos = k
			continue
		}
		j := kwEnd + 1
		for j < n && isRE2Space(s[j]) {
			j++
		}
		valStart := j
		for j < n && !isFlagValStop(s[j]) {
			j++
		}
		valEnd := j
		if valEnd == valStart {
			pos = kwEnd
			continue
		}
		if valEnd-valStart >= secretValueMin {
			if !redacted {
				b.Grow(n + len(Redacted) - secretValueMin)
				redacted = true
			}
			b.WriteString(s[last:valStart])
			b.WriteString(Redacted)
			last = valEnd
		}
		pos = valEnd
	}
	if !redacted {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func hasAssignKeyword(word string) bool {
	n := len(word)
	for i := 0; i <= n-5; i++ {
		switch word[i] | 32 {
		case 't':
			if eqFoldASCII(word[i:i+5], "token") {
				return true
			}
		case 'a':
			if i+6 <= n && eqFoldASCII(word[i:i+6], "apikey") {
				return true
			}
			if i+7 <= n && word[i+3] == '_' && eqFoldASCII(word[i:i+3], "api") && eqFoldASCII(word[i+4:i+7], "key") {
				return true
			}
		case 's':
			if i+6 <= n && eqFoldASCII(word[i:i+6], "secret") {
				return true
			}
		case 'p':
			if i+6 <= n && eqFoldASCII(word[i:i+6], "passwd") {
				return true
			}
			if i+8 <= n && eqFoldASCII(word[i:i+8], "password") {
				return true
			}
		case 'c':
			if i+10 <= n && eqFoldASCII(word[i:i+10], "credential") {
				return true
			}
		}
	}
	return false
}

// redactAssign is an exact ASCII byte-scanner equivalent of replaceAssign(s),
// falling back to secretAssignRe only when non-ASCII bytes appear in a name.
func redactAssign(s string) string {
	n := len(s)
	var b strings.Builder
	last := 0
	pos := 0
	redacted := false
	for pos < n {
		rel := strings.IndexAny(s[pos:], ":=")
		if rel < 0 {
			break
		}
		sep := pos + rel
		j := sep - 1
		for j >= pos && isRE2Space(s[j]) {
			j--
		}
		if j >= pos && s[j] == '"' {
			j--
		}
		wordEnd := j + 1
		for j >= pos && isWordByte(s[j]) {
			j--
		}
		if j >= pos && s[j] >= 0x80 {
			return replaceAssign(s)
		}
		wordStart := j + 1
		if wordEnd-wordStart < 5 || !hasAssignKeyword(s[wordStart:wordEnd]) {
			pos = sep + 1
			continue
		}
		k := sep + 1
		for k < n && isRE2Space(s[k]) {
			k++
		}
		if k < n && s[k] == '"' {
			k++
		}
		valStart := k
		for k < n && !isAssignValStop(s[k]) {
			k++
		}
		valEnd := k
		if valEnd == valStart {
			pos = sep + 1
			continue
		}
		matchEnd := valEnd
		if matchEnd < n && s[matchEnd] == '"' {
			matchEnd++
		}
		if valEnd-valStart >= secretValueMin {
			if !redacted {
				b.Grow(n + len(Redacted) - secretValueMin)
				redacted = true
			}
			b.WriteString(s[last:valStart])
			b.WriteString(Redacted)
			last = valEnd
		}
		pos = matchEnd
	}
	if !redacted {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// redactAuth is an exact ASCII byte-scanner equivalent of
// replaceSubmatch(s, secretAuthRe), falling back to secretAuthRe only when
// non-ASCII bytes appear in the scheme.
func redactAuth(s string) string {
	n := len(s)
	if n < 17 {
		return s
	}
	var b strings.Builder
	last := 0
	pos := 0
	redacted := false
	for pos <= n-17 {
		rel := strings.IndexAny(s[pos:n-16], "aA")
		if rel < 0 {
			break
		}
		i := pos + rel
		if (i > 0 && isWordByte(s[i-1])) || !eqFoldASCII(s[i:i+13], "authorization") {
			pos = i + 1
			continue
		}
		j := i + 13
		for j < n && isRE2Space(s[j]) {
			j++
		}
		if j >= n || (s[j] != ':' && s[j] != '=') {
			pos = i + 13
			continue
		}
		j++
		for j < n && isRE2Space(s[j]) {
			j++
		}
		if j >= n {
			break
		}
		if s[j] >= 0x80 {
			return replaceSubmatch(s, secretAuthRe)
		}
		if !isAuthSchemeFirst(s[j]) {
			pos = j
			continue
		}
		j++
		schemeEnd := min(n, j+15)
		for j < schemeEnd && isAuthSchemeCont(s[j]) {
			j++
		}
		if j < n && s[j] >= 0x80 {
			return replaceSubmatch(s, secretAuthRe)
		}
		if j >= n || !isRE2Space(s[j]) {
			pos = i + 13
			continue
		}
		for j < n && isRE2Space(s[j]) {
			j++
		}
		valStart := j
		for j < n && !isAssignValStop(s[j]) {
			j++
		}
		valEnd := j
		if valEnd == valStart {
			pos = i + 13
			continue
		}
		if valEnd-valStart >= secretValueMin {
			if !redacted {
				b.Grow(n + len(Redacted) - secretValueMin)
				redacted = true
			}
			b.WriteString(s[last:valStart])
			b.WriteString(Redacted)
			last = valEnd
		}
		pos = valEnd
	}
	if !redacted {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// replaceSubmatch replaces group 1 (g[4]:g[5]) of every match of re in s
// with Redacted, keeping everything before it and dropping the rest of the
// match, as the flag and Authorization passes do. A value shorter than
// secretValueMin is left whole. No match returns s unchanged, so a line that
// trips the prefilter on one pattern but matches none of the others (the
// common case: five passes, usually one hit) pays no copy for the misses.
func replaceSubmatch(s string, re *regexp.Regexp) string {
	locs := re.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	redacted := false
	for _, g := range locs {
		if g[5]-g[4] < secretValueMin {
			continue
		}
		if !redacted {
			b.Grow(len(s))
			redacted = true
		}
		b.WriteString(s[last:g[4]])
		b.WriteString(Redacted)
		last = g[5]
	}
	if !redacted {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// replaceAssign is replaceSubmatch for secretAssignRe, whose group 2 is the
// optional closing quote after the value: everything but the value is kept,
// so the quote survives the redaction.
func replaceAssign(s string) string {
	locs := secretAssignRe.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	redacted := false
	for _, g := range locs {
		if g[5]-g[4] < secretValueMin {
			continue
		}
		if !redacted {
			b.Grow(len(s))
			redacted = true
		}
		b.WriteString(s[last:g[4]])
		b.WriteString(Redacted)
		if g[6] >= 0 {
			b.WriteString(s[g[6]:g[7]])
			last = g[7]
		} else {
			last = g[5]
		}
	}
	if !redacted {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// FirstLine is the first line of s with credentials stripped, for error text
// that must not carry a secret or a second line of noise. Every piece of child
// output that becomes an error string passes through it.
func FirstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	// RedactSecrets runs the userinfo pass itself before its other
	// patterns, so the separate RedactUserinfo call here would repeat
	// a regex over a line it already cleaned.
	return RedactSecrets(line)
}

// CleanPATH filters a PATH string to absolute directories only, dropping empty
// and relative segments so subprocesses never resolve binaries from the
// working directory.
func CleanPATH(raw string) string {
	// One SplitList pass, not two: the entries kept here are the ones the
	// dirty case joins, so a PATH with a relative or empty entry splits
	// once instead of being scanned to prove it dirty and split again to
	// filter it. When nothing was dropped the kept entries are raw's own
	// entries, so the join is skipped and raw returns itself — the common
	// launch case, and every memo fill after the first.
	parts := filepath.SplitList(raw)
	kept := parts[:0]
	dropped := false
	for _, dir := range parts {
		if dir != "" && filepath.IsAbs(dir) {
			kept = append(kept, dir)
		} else {
			dropped = true
		}
	}
	if !dropped && raw != "" {
		return raw
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

// defaultPathDirs are the absolute directories a process with no PATH falls
// back to. The list names both claimed platforms' prefixes rather than one of
// them: the Linux default alone (/usr/local/bin:/usr/bin:/bin) finds no
// Homebrew install on Apple Silicon, where the prefix is /opt/homebrew/bin,
// so a lookup would report nothing on a fully stocked Mac.
var defaultPathDirs = []string{
	"/opt/homebrew/bin", // Homebrew, Apple Silicon
	"/usr/local/bin",    // Homebrew, Intel; also the Linux default
	"/usr/bin",
	"/bin",
	"/opt/homebrew/sbin", // tools that install their helpers here
	"/usr/local/sbin",
	"/usr/sbin",
	"/sbin",
}

// defaultPath is the substitute for an empty PATH. launchd, systemd, and
// `env -i` all hand a program none, and searching nothing then reports every
// agent, and git itself, missing on a machine where all of them are
// installed. $HOME/.local/bin leads because that is where this project's own
// install target and the README put the binary. Directories that do not exist
// are dropped, so the result names only real absolute paths and a chdir cannot
// change what it means.
func defaultPath() string {
	dirs := make([]string, 0, len(defaultPathDirs)+1)
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	for _, dir := range defaultPathDirs {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// absPATHMemo caches AbsPATH on its raw PATH and home directory inputs.
// Either input changing is a different key, so a changed environment is
// never answered from a stale memo. The mutex is load-bearing: ResolveMany
// probes PATH concurrently from many goroutines on first use, and an
// unguarded memo races read-against-write there.
var absPATHMemo struct {
	mu   sync.Mutex
	warm bool // distinguishes a cold memo from one keyed on ("", "")
	raw  string
	home string
	abs  string
}

// AbsPATH returns the environment's PATH filtered to absolute directories
// only, or the system prefixes when nothing usable remains in it. The result
// is memoized on the raw PATH and home directory inputs (absPATHMemo).
//
// The fallback lives here rather than in one caller because PATH is resolved
// for every executable this process launches, and the rule has to be the same
// for all of them: with PATH empty and the fallback applied to agents alone,
// a box that launchd started finds the agent CLI and then fails every run with
// "git is not available", which reads as a broken install rather than a
// missing variable.
//
// The answer is memoized like the agent resolve memo keyed on the same PATH:
// recomputing it splits and rejoins the whole PATH for every git and agent
// launch and, when PATH is empty, stats every fallback directory under $HOME.
func AbsPATH() string {
	raw := os.Getenv("PATH")
	home, _ := os.UserHomeDir()
	absPATHMemo.mu.Lock()
	defer absPATHMemo.mu.Unlock()
	if absPATHMemo.warm && raw == absPATHMemo.raw && home == absPATHMemo.home {
		return absPATHMemo.abs
	}
	abs := CleanPATH(raw)
	if abs == "" {
		// Unset, empty, and all-relative-or-empty alike: nothing to search
		// is the one condition the fallback exists for, not the spelling
		// that produced it.
		abs = CleanPATH(defaultPath())
	}
	absPATHMemo.warm = true
	absPATHMemo.raw, absPATHMemo.home, absPATHMemo.abs = raw, home, abs
	return absPATHMemo.abs
}

// absPATHEnvMemo caches AbsPATHEnv on the raw environment, like
// gitEnvMemo caches its overlay on os.Environ. Every subprocess launch
// rebuilds this slice (an Environ copy plus a PATH-prefix scan and a
// string concat per PATH entry); the result is a pure function of env and
// the memoized AbsPATH, so an unchanged environment reuses it. Callers get
// a clone: EnvIn filters the returned slice in place (env[:0]), and
// handing the memoized slice out would let that rewrite and retention
// corrupt the cache entry other launches read.
var absPATHEnvMemo struct {
	mu   sync.Mutex
	raw  []string
	env  []string
	warm bool
}

// absPATHEnvSnapshot returns the memoized AbsPATHEnv slice without cloning.
// Callers must treat the returned slice as read-only.
func absPATHEnvSnapshot() []string {
	env := os.Environ()
	absPATHEnvMemo.mu.Lock()
	defer absPATHEnvMemo.mu.Unlock()
	if absPATHEnvMemo.warm && slices.Equal(absPATHEnvMemo.raw, env) {
		return absPATHEnvMemo.env
	}
	abs := AbsPATH()
	out := make([]string, 0, len(env)+1)
	seen := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			out = append(out, "PATH="+abs)
			seen = true
			continue
		}
		out = append(out, kv)
	}
	if !seen {
		out = append(out, "PATH="+abs)
	}
	absPATHEnvMemo.raw, absPATHEnvMemo.env, absPATHEnvMemo.warm = env, out, true
	return out
}

// AbsPATHEnv returns the current process environment with PATH replaced by AbsPATH.
func AbsPATHEnv() []string {
	return slices.Clone(absPATHEnvSnapshot())
}

// gitRepoEnv is what points git at a repository, an index, or an object store
// other than the ones around its working directory. Git exports them to a hook
// and to a `git rebase --exec` command.
var gitRepoEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_DIR",
	"GIT_GRAFT_FILE", "GIT_IMPLICIT_WORK_TREE", "GIT_INDEX_FILE",
	"GIT_OBJECT_DIRECTORY", "GIT_PREFIX", "GIT_REPLACE_REF_BASE",
	"GIT_SHALLOW_FILE", "GIT_WORK_TREE",
}

// DropGitRepoEnv removes gitRepoEnv from env, in place. A child sent to a
// worktree with one of them still set would read and write the operator's
// checkout instead.
func DropGitRepoEnv(env []string) []string {
	return slices.DeleteFunc(env, func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return slices.Contains(gitRepoEnv, key)
	})
}

// EnvIn is AbsPATHEnv for a child whose working directory is dir, with PWD
// naming dir and DropGitRepoEnv applied. os/exec updates PWD itself only when Cmd.Env is nil, so a child
// handed an explicit environment inherits this process's PWD, and a runtime
// that resolves its project from PWD before getcwd (opencode does) then works
// in the operator's checkout instead of the worktree it was launched in. A dir
// that cannot be made absolute drops PWD, which leaves the child on getcwd.
func EnvIn(dir string) []string {
	env := DropGitRepoEnv(AbsPATHEnv())
	if dir == "" {
		return env
	}
	out := env[:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PWD=") {
			out = append(out, kv)
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		out = append(out, "PWD="+abs)
	}
	return out
}

// OverlayEnv returns AbsPATHEnv with every KEY=value in extra replacing the
// entry for that key, appended where the environment carries none. A child
// handed an explicit environment inherits duplicates verbatim and getenv
// returns the first match, so appending a pin behind an ambient value would
// pin nothing: the ambient entry has to be dropped for the pin to be the
// one the child reads.
func OverlayEnv(extra []string) []string {
	return OverlayOn(absPATHEnvSnapshot(), extra)
}

// OverlayOn returns env with every entry for a key in extra replaced by
// extra's own value, appended where env carries none. The result never
// aliases env: callers filter or extend the returned slice in place
// (EnvIn), so handing env itself back on the empty-extra path would let
// one caller's rewrite corrupt the slice another still holds.
func OverlayOn(env, extra []string) []string {
	if len(extra) == 0 {
		return slices.Clone(env)
	}
	out := make([]string, 0, len(env)+len(extra))
	if len(extra) <= 8 {
		var keysBuf [8]string
		keys := keysBuf[:0]
		for _, e := range extra {
			k, _, _ := strings.Cut(e, "=")
			keys = append(keys, k)
		}
		for _, kv := range env {
			key, _, _ := strings.Cut(kv, "=")
			if !slices.Contains(keys, key) {
				out = append(out, kv)
			}
		}
		return append(out, extra...)
	}
	keys := make(map[string]bool, len(extra))
	for _, e := range extra {
		k, _, _ := strings.Cut(e, "=")
		keys[k] = true
	}
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if !keys[key] {
			out = append(out, kv)
		}
	}
	return append(out, extra...)
}

// executable reports whether path names a regular file with an execute bit,
// which is the one definition of "runnable" every candidate here answers to.
func executable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

// LookPath searches for an executable binary named name across the absolute
// directories of the current PATH, returning its absolute path or "" if not
// found.
func LookPath(name string) string {
	return LookPathIn(AbsPATH(), name)
}

// LookPathIn is LookPath over an explicit PATH, for a caller that memoizes the
// answer under the PATH it read. Looking the name up against the ambient PATH
// instead leaves the key and the value taken from two different reads of a
// mutable input: a PATH that changed in between files an answer computed for
// one machine under the key of another.
//
// If name already contains a path separator or is absolute, it is returned if it
// is a regular executable file, or "" otherwise.
func LookPathIn(path, name string) string {
	if filepath.IsAbs(name) {
		if executable(name) {
			return name
		}
		return ""
	}
	if strings.ContainsAny(name, "/\\") {
		abs, err := filepath.Abs(name)
		if err != nil {
			return ""
		}
		if executable(abs) {
			return abs
		}
		return ""
	}
	for _, dir := range filepath.SplitList(path) {
		if p := filepath.Join(dir, name); executable(p) {
			return p
		}
	}
	return ""
}

// Tool is a program resolved once per PATH: a process that spawns it often
// would otherwise stat every entry of PATH each time. The answer is kept under
// the PATH it was read from, so a changed PATH is looked up again.
type Tool struct {
	Name string

	mu          sync.Mutex
	known       bool
	path, found string
}

// Path is LookPath(t.Name).
func (t *Tool) Path() string {
	path := AbsPATH()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.known || t.path != path {
		t.known, t.path, t.found = true, path, LookPathIn(path, t.Name)
	}
	return t.found
}

// ShQuote returns a shell-escaped representation of s suitable for use as a single
// argument in POSIX shells (sh, bash, zsh), enclosed in single quotes with interior
// single quotes escaped.
func ShQuote(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.Contains(s, "'") {
		return "'" + s + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
