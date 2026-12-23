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
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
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

// RedactUserinfo strips URL userinfo from s so a credential-bearing remote
// does not land in an error string. git@host:path, ssh's own spelling, names
// no secret and is left alone.
func RedactUserinfo(s string) string {
	if !strings.Contains(s, "://") || !strings.Contains(s, "@") {
		return s
	}
	return redactUserinfo(s)
}

// lazyRe compiles expr on first use. Each pattern below is the definition of
// the scanner beside it, and runs only on a line where the scanner meets a
// byte that is not ASCII inside a name: (?i) folds K (U+212A) to k and ſ
// (U+017F) to s.
func lazyRe(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

var (
	// userinfoRe is the userinfo of a URL: the "alice:token@" in
	// https://alice:token@host/.
	userinfoRe = lazyRe(`(?i)((?:https?|ssh|git|ftps?)://)[^/?#\s"]*@`)
	// secretAssignRe is a NAME=value or "NAME": "value" pair whose name says
	// the value is a credential. The value is a run of characters a shell or a
	// JSON body would carry one in, so an export line, an env dump, and a
	// config error all match.
	secretAssignRe = lazyRe(
		`(?i)\b([A-Z0-9_]*(?:API_?KEY|SECRET|TOKEN|PASSWORD|PASSWD|CREDENTIALS?)[A-Z0-9_]*)"?` +
			`\s*[:=]\s*"?([^\s",;']+)("?)`)
	// secretFlagRe is a credential passed the way a command line passes one:
	// as the value after a flag whose name says what it carries, the form a
	// shell produces and every agent CLI documents. The names are enumerated:
	// an open pattern would take the count behind --token-budget for a secret.
	secretFlagRe = lazyRe(
		`(?i)(-{1,2}(?:api[-_]?key|auth[-_]?token|access[-_]?token|bearer[-_]?token|` +
			`bot[-_]?token|auth|credential|credentials|password|passwd|secret|token))\s+` +
			`([^\s"']+)`)
	// secretAuthRe is the value of an Authorization header, which is whatever
	// the issuer minted: only the header's name says what it is, and the scheme
	// between the two hides it from secretAssignRe. A rejected request is
	// reported by printing it. The scheme is required, as in the header's
	// grammar, so "authorization: required" in a status line and a challenge
	// that names its scheme alone are left whole.
	secretAuthRe = lazyRe(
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

// splice rewrites spans of one string from left to right. The string is copied
// only when there is a span to rewrite.
type splice struct {
	b    strings.Builder
	done int // how far into the string b reaches
}

func (w *splice) replace(s string, from, to int, with string) {
	if w.done == 0 {
		w.b.Grow(len(s) + len(with))
	}
	w.b.WriteString(s[w.done:from])
	w.b.WriteString(with)
	w.done = to
}

func (w *splice) finish(s string) string {
	if w.done == 0 {
		return s
	}
	w.b.WriteString(s[w.done:])
	return w.b.String()
}

// secretScan reports, in one pass over s, which names a credential needs are in
// it, as bits 0..15, and which separators, as bits 16..20 (secretBits). Every
// pattern needs one of the names, spelled in ASCII or with a byte that is not,
// so a line without any is done after this: most of what an agent prints.
func secretScan(s string) uint32 {
	if len(s) < 3 {
		var meta uint64
		for i := range len(s) {
			meta |= secretBits[s[i]]
		}
		return uint32((meta >> 32) & 0x1F0000)
	}
	v0 := secretBits[s[0]]
	v1 := secretBits[s[1]]
	var hits uint64
	meta := v0 | v1
	for len(s) >= 6 {
		v2 := secretBits[s[2]]
		v3 := secretBits[s[3]]
		v4 := secretBits[s[4]]
		v5 := secretBits[s[5]]
		hits |= (v0 & (v1 >> 16) & (v2 >> 32)) |
			(v1 & (v2 >> 16) & (v3 >> 32)) |
			(v2 & (v3 >> 16) & (v4 >> 32)) |
			(v3 & (v4 >> 16) & (v5 >> 32))
		meta |= v2 | v3 | v4 | v5
		v0, v1 = v4, v5
		s = s[4:]
	}
	for len(s) >= 3 {
		v2 := secretBits[s[2]]
		hits |= v0 & (v1 >> 16) & (v2 >> 32)
		meta |= v2
		v0, v1 = v1, v2
		s = s[1:]
	}
	return uint32(hits&0xFFFF) | uint32((meta>>32)&0x1F0000)
}

// The bits of a scan. The names are trigrams, in the order secretBits adds
// them.
const (
	hasScheme   uint32 = 1 << 0
	hasNonASCII uint32 = 1 << 16
	hasAssign   uint32 = 1 << 17 // ':' or '='
	hasDash     uint32 = 1 << 18
	hasAt       uint32 = 1 << 19
	hasSpace    uint32 = 1 << 20

	anyName    uint32 = 0x1FFFF
	assignName        = 0b0000_0000_0111_1110 | hasNonASCII
	flagName          = 0b0000_0011_1111_1110 | hasNonASCII
	authName          = 0b0000_0000_1000_0000 | hasNonASCII
	tokenName  uint32 = 0b1111_1100_0000_0000
)

// secretBits holds, per byte, the trigrams it is the first (bits 0..15), the
// second (16..31), or the third (32..47) letter of, and from bit 48 the class
// bits of a scan, 32 places up.
var secretBits = func() [256]uint64 {
	var t [256]uint64
	for bit, trigram := range [16][3]string{
		{":", "/", "/"},
		{"kK", "eE", "yY"}, // assignName from here
		{"sS", "eE", "cC"},
		{"tT", "oO", "kK"},
		{"pP", "aA", "sS"},
		{"cC", "rR", "eE"},
		{"aA", "pP", "iI"}, // to here
		{"aA", "uU", "tT"}, // authName
		{"bB", "eE", "aA"}, // flagName: bearer
		{"bB", "oO", "tT"}, // flagName: bot
		{"s", "k", "-"},    // tokenName from here
		{"A", "K", "I"},
		{"g", "h", "pousr"},
		{"g", "i", "t"},
		{"g", "l", "p"},
		{"x", "o", "x"},
	} {
		for place, letters := range trigram {
			for i := range len(letters) {
				t[letters[i]] |= 1 << (bit + 16*place)
			}
		}
	}
	for b := 0x80; b < 256; b++ {
		t[b] = uint64(hasNonASCII) << 32
	}
	for class, bytes := range map[uint32]string{
		hasAssign: ":=", hasDash: "-", hasAt: "@", hasSpace: " \t\n\f\r",
	} {
		for i := range len(bytes) {
			t[bytes[i]] |= uint64(class) << 32
		}
	}
	return t
}()

// secretPasses is what RedactSecrets runs, in order, each only on a line whose
// scan has one of its names and all of its separators.
var secretPasses = [...]struct {
	names, separators uint32
	redact            func(string) string
}{
	{hasScheme, hasAt, redactUserinfo},
	{flagName, hasDash | hasSpace, redactFlag},
	{assignName, hasAssign, redactAssign},
	{authName, hasAssign | hasSpace, redactAuth},
	{tokenName, 0, redactToken},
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
// operator.
func RedactSecrets(s string) string {
	has := secretScan(s)
	if has&anyName == 0 {
		return s
	}
	for _, p := range secretPasses {
		if has&p.names == 0 || has&p.separators != p.separators {
			continue
		}
		if next := p.redact(s); next != s {
			// What a rewrite joins can be a name the first scan did not see.
			s = next
			has = secretScan(s)
		}
	}
	return s
}

// redactUserinfo is userinfoRe with its first group kept.
func redactUserinfo(s string) string {
	var out splice
	for pos := 0; ; {
		rel := strings.Index(s[pos:], "://")
		if rel < 0 {
			return out.finish(s)
		}
		scheme := s[max(0, pos+rel-6) : pos+rel]
		pos += rel + 3
		if !isASCII(scheme) {
			return userinfoRe().ReplaceAllString(s, "$1")
		}
		scheme = strings.ToLower(scheme)
		if !slices.ContainsFunc(userinfoSchemes, func(name string) bool { return strings.HasSuffix(scheme, name) }) {
			continue
		}
		authority := s[pos:]
		if end := strings.IndexAny(authority, "/?#\" \t\n\f\r"); end >= 0 {
			authority = authority[:end]
		}
		at := strings.LastIndexByte(authority, '@')
		if at < 0 {
			pos += len(authority)
			continue
		}
		out.replace(s, pos, pos+at+1, "")
		pos += at + 1
	}
}

var userinfoSchemes = []string{"http", "https", "ssh", "git", "ftp", "ftps"}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// The character classes tokenForms is written in.
const (
	clsWord       = 1 << iota // [0-9A-Za-z_]
	clsAlnum                  // [0-9A-Za-z]
	clsUpperDigit             // [0-9A-Z]
	clsDash
)

var charClass = func() [256]uint8 {
	var t [256]uint8
	for c := range t {
		switch {
		case c >= '0' && c <= '9', c >= 'A' && c <= 'Z':
			t[c] = clsWord | clsAlnum | clsUpperDigit
		case c >= 'a' && c <= 'z':
			t[c] = clsWord | clsAlnum
		}
	}
	t['_'], t['-'] = clsWord, clsDash
	return t
}()

func isWordByte(c byte) bool { return charClass[c]&clsWord != 0 }

// tokenForms are the credentials recognized by their own fixed prefix, with no
// name to key off: the published formats of the tokens a coding agent holds,
// as a prefix, the characters behind it, and how many of them. Each is long and
// specific enough that prose and identifiers do not match.
var tokenForms = []struct {
	prefix   string
	chars    uint8
	min, max int
}{
	{"sk-", clsWord | clsDash, 16, math.MaxInt},
	{"ghp_", clsAlnum, 16, math.MaxInt},
	{"gho_", clsAlnum, 16, math.MaxInt},
	{"ghu_", clsAlnum, 16, math.MaxInt},
	{"ghs_", clsAlnum, 16, math.MaxInt},
	{"ghr_", clsAlnum, 16, math.MaxInt},
	{"github_pat_", clsWord, 20, math.MaxInt},
	{"glpat-", clsWord | clsDash, 16, math.MaxInt},
	{"xoxb-", clsAlnum | clsDash, 16, math.MaxInt},
	{"xoxp-", clsAlnum | clsDash, 16, math.MaxInt},
	{"AKIA", clsUpperDigit, 16, 16},
}

// redactToken replaces every tokenForms match that is a word of its own.
func redactToken(s string) string {
	var out splice
	for i := 0; ; i++ {
		rel := strings.IndexAny(s[i:], "sgxA")
		if rel < 0 {
			return out.finish(s)
		}
		i += rel
		if i > 0 && isWordByte(s[i-1]) {
			continue
		}
		if end := tokenEnd(s, i); end > 0 {
			out.replace(s, i, end, Redacted)
			i = end - 1
		}
	}
}

// tokenEnd is where the token that starts at s[i] ends, or -1 for none.
func tokenEnd(s string, i int) int {
	for _, f := range tokenForms {
		if !strings.HasPrefix(s[i:], f.prefix) {
			continue
		}
		start := i + len(f.prefix)
		end := start
		for end < len(s) && end-start < f.max && charClass[s[end]]&f.chars != 0 {
			end++
		}
		// Back to a word boundary.
		for end-start >= f.min && isWordByte(s[end-1]) == (end < len(s) && isWordByte(s[end])) {
			end--
		}
		if end-start >= f.min {
			return end
		}
		break
	}
	return -1
}

func isRE2Space(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

func isFlagValStop(c byte) bool {
	return isRE2Space(c) || c == '"' || c == '\''
}

func isAssignValStop(c byte) bool {
	return isFlagValStop(c) || c == ',' || c == ';'
}

// redactFlag replaces the second group of secretFlagRe.
func redactFlag(s string) string {
	n := len(s)
	var out splice
	for pos := 0; ; {
		rel := strings.IndexByte(s[pos:], '-')
		if rel < 0 {
			return out.finish(s)
		}
		pos += rel + 1
		if pos < n && s[pos] == '-' {
			pos++
		}
		end, nonASCII := secretFlagEnd(s, pos)
		if nonASCII {
			return replaceValue(s, secretFlagRe())
		}
		if end < 0 {
			continue
		}
		start := end
		for start < n && isRE2Space(s[start]) {
			start++
		}
		pos = start
		for pos < n && !isFlagValStop(s[pos]) {
			pos++
		}
		if pos-start >= secretValueMin {
			out.replace(s, start, pos, Redacted)
		}
	}
}

// secretFlagEnd is where the flag name at s[k:] ends when secretFlagRe lists it
// and whitespace follows, or -1.
func secretFlagEnd(s string, k int) (end int, nonASCII bool) {
	// The longest name is 12 letters, 16 bytes with every letter that has a
	// longer spelling in it.
	for end = k; end < len(s) && end-k <= 16 && !isRE2Space(s[end]); end++ {
		if s[end] >= 0x80 {
			return -1, true
		}
	}
	if end == len(s) || !isRE2Space(s[end]) {
		return -1, false
	}
	switch strings.ToLower(s[k:end]) {
	case "api-key", "api_key", "apikey", "auth-token", "auth_token", "authtoken",
		"access-token", "access_token", "accesstoken", "bearer-token", "bearer_token", "bearertoken",
		"bot-token", "bot_token", "bottoken", "auth", "credential", "credentials",
		"password", "passwd", "secret", "token":
		return end, false
	}
	return -1, false
}

var assignKeywords = []string{"apikey", "api_key", "secret", "token", "password", "passwd", "credential"}

func hasAssignKeyword(word string) bool {
	if len(word) < len("token") {
		return false
	}
	word = strings.ToLower(word)
	return slices.ContainsFunc(assignKeywords, func(name string) bool { return strings.Contains(word, name) })
}

// redactAssign replaces the second group of secretAssignRe.
func redactAssign(s string) string {
	n := len(s)
	var out splice
	for pos := 0; ; {
		rel := strings.IndexAny(s[pos:], ":=")
		if rel < 0 {
			return out.finish(s)
		}
		sep := pos + rel
		j := sep
		for j > pos && isRE2Space(s[j-1]) {
			j--
		}
		if j > pos && s[j-1] == '"' {
			j--
		}
		wordEnd := j
		for j > pos && isWordByte(s[j-1]) {
			j--
		}
		if j > pos && s[j-1] >= 0x80 {
			return replaceValue(s, secretAssignRe())
		}
		pos = sep + 1
		if !hasAssignKeyword(s[j:wordEnd]) {
			continue
		}
		start := pos
		for start < n && isRE2Space(s[start]) {
			start++
		}
		if start < n && s[start] == '"' {
			start++
		}
		end := start
		for end < n && !isAssignValStop(s[end]) {
			end++
		}
		if end == start {
			continue
		}
		if end-start >= secretValueMin {
			out.replace(s, start, end, Redacted)
		}
		pos = end
		if pos < n && s[pos] == '"' {
			pos++
		}
	}
}

// redactAuth replaces the second group of secretAuthRe.
func redactAuth(s string) string {
	const name = "authorization"
	n := len(s)
	var out splice
	for pos := 0; ; {
		rel := strings.IndexAny(s[pos:], "aA")
		if rel < 0 {
			return out.finish(s)
		}
		i := pos + rel
		if i+len(name) > n {
			return out.finish(s)
		}
		if i > 0 && isWordByte(s[i-1]) || !eqFoldASCII(s[i:i+len(name)], name) {
			pos = i + 1
			continue
		}
		pos = i + len(name)
		j := pos
		for j < n && isRE2Space(s[j]) {
			j++
		}
		if j == n || s[j] != ':' && s[j] != '=' {
			continue
		}
		for j++; j < n && isRE2Space(s[j]); {
			j++
		}
		scheme := j
		for j < n && j-scheme < 16 && (isWordByte(s[j]) || s[j] == '+' || s[j] == '.' || s[j] == '-') {
			j++
		}
		if j < n && s[j] >= 0x80 {
			return replaceValue(s, secretAuthRe())
		}
		if j == scheme || s[scheme]|32 < 'a' || s[scheme]|32 > 'z' || j == n || !isRE2Space(s[j]) {
			continue
		}
		for j < n && isRE2Space(s[j]) {
			j++
		}
		start := j
		for j < n && !isAssignValStop(s[j]) {
			j++
		}
		if j == start {
			continue
		}
		if j-start >= secretValueMin {
			out.replace(s, start, j, Redacted)
		}
		pos = j
	}
}

// eqFoldASCII reports whether a is lower, which is letters alone, in any case.
func eqFoldASCII(a, lower string) bool {
	for i := range len(lower) {
		if a[i]|32 != lower[i] {
			return false
		}
	}
	return true
}

// replaceValue replaces the second group of every match of re that is long
// enough to be a credential.
func replaceValue(s string, re *regexp.Regexp) string {
	var out splice
	for _, g := range re.FindAllStringSubmatchIndex(s, -1) {
		if g[5]-g[4] >= secretValueMin {
			out.replace(s, g[4], g[5], Redacted)
		}
	}
	return out.finish(s)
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
