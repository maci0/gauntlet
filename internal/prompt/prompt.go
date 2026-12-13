// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package prompt owns the review prompts: the bundled set (compiled into the
// binary), any *-review.md the target tree carries, and the composition that
// turns one into an auto-fix instruction for an agent.
package prompt

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/safefile"
)

//go:embed prompts/*.md
var bundled embed.FS

// maxBytes caps a prompt file. A single argv string over ~128 KB (Linux
// MAX_ARG_STRLEN) already fails at exec with E2BIG, so no real prompt
// approaches this; the cap only stops a hostile multi-GB *-review.md from
// being buffered into RAM before that.
const maxBytes = 1 << 20

// Origin says where a review's text came from.
type Origin uint8

const (
	Bundled Origin = iota // compiled into the binary
	Project               // a *-review.md found in the reviewed tree
	Dir                   // a file in an explicit --prompt-dir
)

// Review is one review prompt.
type Review struct {
	Name   string // file stem, for example "sec-review"
	Path   string // on-disk path; empty for Bundled
	Origin Origin
}

// IsProject reports whether the prompt came from the reviewed tree.
func (r Review) IsProject() bool { return r.Origin == Project }

// bundledBodyCache memoizes bundled bodies by name. Bundled bytes are
// immutable for the life of the process (like ruleCache in compose.go), and
// Body is called repeatedly for the same review: Discover's duplicate
// check, each launch's Fingerprint, and Desc/Summary for every listing row.
// Without this each call re-reads and copies the embedded file.
var bundledBodyCache sync.Map // string -> string; same invariant as ruleCache

// Body reads the review's prompt text, with any byte-order mark stripped.
// Bundled bodies come from the embedded files and are cached for the life
// of the process; project and `--prompt-dir` bodies are read from disk on
// every call.
func (r Review) Body() (string, error) {
	if r.Origin == Bundled {
		if cached, ok := bundledBodyCache.Load(r.Name); ok {
			return cached.(string), nil
		}
		b, err := bundled.ReadFile("prompts/" + r.Name + ".md")
		if err != nil {
			return "", err
		}
		text := decodePromptText(string(b))
		bundledBodyCache.Store(r.Name, text)
		return text, nil
	}
	b, err := readNoFollow(r.Path)
	return decodePromptText(b), err
}

// Fingerprint is the stable identity of one review's effective text: the
// SHA-256 of the body exactly as read, hex-encoded. Compose wraps a body in
// rules and a suffix compiled into the binary, which the run's own version
// line already identifies; the body is the part that can change underneath
// them, and project prompts and --prompt-dir files carry no other version
// than this. Journaling it per launch ties an agent's output to the exact
// words that produced it even after the file has moved on.
func Fingerprint(body string) string {
	// Hash the string in place: []byte(body) copies the whole prompt on
	// every launch only to hash the copy. The slice is borrowed read-only
	// for the call and never retained, the same idiom streamjson.ParseString
	// uses for a streamed line.
	sum := sha256.Sum256(unsafe.Slice(unsafe.StringData(body), len(body)))
	return hex.EncodeToString(sum[:])
}

// stripBOM removes a leading UTF-8 byte-order mark. The BOM declares the
// encoding; it is not content. Editors on Windows write one in front of every
// file, and left in place it hides a prompt's first line from the prefix
// match that extracts its description.
func stripBOM(s string) string {
	return strings.TrimPrefix(s, "\xef\xbb\xbf")
}

// decodePromptText returns the prompt's text in UTF-8. A leading BOM
// declares the encoding, so it is honored rather than assumed away: UTF-8
// BOM is stripped (stripBOM), UTF-16LE/BE BOM is decoded with the standard
// library (unicode/utf16, paired surrogates combined, an unpaired half or
// a dangling trailing byte becoming U+FFFD). Without this a UTF-16 file —
// Windows Notepad's default save — reached Compose as interleaved NULs,
// and Summary/Desc read empty because no line ever matched its prefix.
func decodePromptText(s string) string {
	switch {
	case strings.HasPrefix(s, "\xff\xfe"):
		return decodeUTF16(s[2:], false)
	case strings.HasPrefix(s, "\xfe\xff"):
		return decodeUTF16(s[2:], true)
	default:
		return stripBOM(s)
	}
}

func decodeUTF16(s string, bigEndian bool) string {
	n := len(s) / 2
	if n == 0 {
		if len(s)%2 == 1 {
			return "\ufffd"
		}
		return ""
	}
	u := make([]uint16, 0, n)
	for i := 0; i+1 < len(s); i += 2 {
		if bigEndian {
			u = append(u, uint16(s[i])<<8|uint16(s[i+1]))
		} else {
			u = append(u, uint16(s[i])|uint16(s[i+1])<<8)
		}
	}
	text := string(utf16.Decode(u))
	if len(s)%2 == 1 {
		text += "\ufffd"
	}
	return text
}

func descFromBody(body string) string {
	for line := range strings.SplitSeq(body, "\n") {
		// Trim before the prefix test, as Summary does for its own line: a
		// project prompt may indent its goal (a list item, a blockquote) or
		// carry CRLF line endings, and an untrimmed line misses both, leaving
		// the review with no description at all.
		//
		// The prefix is matched on the line as written, never on the repaired
		// one. Sanitize repairs by deleting control characters, so matching
		// afterwards would read "Yo\x00ur goal is to ..." as a goal the file
		// never declared. The value is sanitized once extracted, which is the
		// part that reaches the display.
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, goalPrefix) {
			return descFromTrimmedGoal(line)
		}
	}
	return ""
}

// unreadablePrompt stands in for a prompt file that cannot be read. A blank
// description would be indistinguishable from a prompt that declares no goal,
// so a review whose bytes never arrived says so instead of taking the place of
// a subject in the listing, the picker, and the PR scope line. The path is
// left out: it comes from the reviewed repository.
const unreadablePrompt = "cannot read this prompt file"

// metadata is one review's derived display text: description, summary, and
// declared signals, all pure functions of the body. A listing (pick, --list,
// doctor, --dry-run) asks for the summary and description of every review,
// and the suggester asks every review for its signals; each call re-scanned
// the body and re-ran sanitize, NFC, and the signal regexes. For bundled
// reviews the body is immutable for the process life, so the derived triple
// is memoized beside it (see bundledBodyCache). Project and --prompt-dir
// bodies are read fresh on every call and a file may change under the run —
// the launch path fingerprints the re-read body — so their metadata is
// derived fresh, never cached.
type metadata struct {
	desc    string
	summary string
	signals []string
}

var bundledMetadataCache sync.Map // string -> metadata; same invariant as bundledBodyCache

// Metadata returns the review's derived display text — description,
// summary, and declared signals — from one body read. Desc, Summary, and
// Signals each call Body, so a caller that needs more than one of the
// triple (the web config document asks for summary and desc of every
// review) read a project or --prompt-dir file once per accessor; for a
// file at the read cap that is the body paid for again per listing row.
// Bundled reviews serve the memoized triple. Nothing is cached for a
// non-bundled review: the read is fresh, exactly as each accessor's was,
// so a file edited between listings still reads as edited. Signals keeps
// the accessors' copy-out rule: the returned slice is the caller's.
func (r Review) Metadata() (desc, summary string, signals []string) {
	if m, ok := r.cachedMetadata(); ok {
		return m.desc, m.summary, append([]string(nil), m.signals...)
	}
	if m, ok := r.deriveMetadata(); ok {
		return m.desc, m.summary, append([]string(nil), m.signals...)
	}
	body, err := r.Body()
	if err != nil {
		return unreadablePrompt, unreadablePrompt, nil
	}
	summary, desc = summaryAndDescFromBody(body)
	return desc, summary, signalsFromBody(body)
}

// Desc is the prompt's first "Your goal" line, stripped to its predicate. It
// is display text from a possibly untrusted file, so it is sanitized.
func (r Review) Desc() string {
	if m, ok := r.cachedMetadata(); ok {
		return m.desc
	}
	if m, ok := r.deriveMetadata(); ok {
		return m.desc
	}
	body, err := r.Body()
	if err != nil {
		return unreadablePrompt
	}
	return descFromBody(body)
}

// deriveMetadata derives and memoizes the triple for a bundled review, so a
// first Desc, Summary, or Signals populates the cache for the accessors after
// it. It reports false for a non-bundled review or an unreadable body, whose
// callers derive from Body directly. Bundled bytes are immutable for the
// process life, so a store here never serves a stale triple.
func (r Review) deriveMetadata() (metadata, bool) {
	if r.Origin != Bundled {
		return metadata{}, false
	}
	body, err := r.Body()
	if err != nil {
		return metadata{}, false
	}
	m := metadataFromBody(body)
	bundledMetadataCache.Store(r.Name, m)
	return m, true
}

// metadataFromBody derives desc, summary, and signals from one body. Desc and
// Summary share the goal line, so this scans the body once for those two and
// once for signals (which stops at its line), rather than Summary paying a
// second scan for desc and a third for signals.
func metadataFromBody(body string) metadata {
	summary, desc := summaryAndDescFromBody(body)
	return metadata{desc: desc, summary: summary, signals: signalsFromBody(body)}
}

// cachedMetadata returns the memoized metadata for a bundled review ("" is
// the zero answer for a miss), or ok=false for a non-bundled review or a
// first derivation. Deriving is deriveMetadata's job, so every accessor
// populates the cache the same way and Desc and Signals hit whatever Summary
// derived first.
func (r Review) cachedMetadata() (metadata, bool) {
	if r.Origin != Bundled {
		return metadata{}, false
	}
	v, ok := bundledMetadataCache.Load(r.Name)
	if !ok {
		return metadata{}, false
	}
	return v.(metadata), true // invariant: only deriveMetadata stores here
}

// summaryPrefix introduces the short form of a review's subject, for the
// places that have one line per review and cannot carry a sentence: --list,
// the launcher's review picker, a stacked PR's scope line, and the README
// grid.
//
//	Summary: stale reads, cross-tenant bleed, stampedes
//
// Desc is a full sentence and often several, so those places had to truncate
// it mid-clause. It stays the long form; this is what fits a cell.
const (
	summaryPrefix  = "Summary:"
	summaryRuneMax = 60

	// goalPrefix introduces the line Desc reads. A prompt states its goal in
	// prose rather than a field, so the prefix is matched after the line is
	// trimmed: an indented or CRLF line is the same sentence as a flush one.
	goalPrefix = "Your goal"
)

// Summary is the review's declared short subject, falling back to Desc when a
// prompt declares none (every project prompt written before the line existed).
// It is display text from a possibly untrusted file, so it is sanitized and
// bounded like every other value read out of one.
func (r Review) Summary() string {
	if m, ok := r.cachedMetadata(); ok {
		return m.summary
	}
	if m, ok := r.deriveMetadata(); ok {
		return m.summary
	}
	body, err := r.Body()
	if err != nil {
		return unreadablePrompt
	}
	return summaryFromBody(body)
}

// summaryFromBody reads the Summary: line out of a body, falling back to the
// goal line. It is the body half of Summary, split out so a fuzz target can
// drive a prompt file's text without putting the bytes on disk first.
func summaryFromBody(body string) string {
	summary, _ := summaryAndDescFromBody(body)
	return summary
}

// summaryAndDescFromBody reads both the Summary: line and the goal line (Desc)
// in one pass. The Summary: line still wins wherever it sits, and an empty
// one still breaks to the fallback, exactly as summaryFromBody did. Desc is
// the first goal line wherever it sits, so the pass runs to it even past a
// Summary: line (bundled prompts put Summary: first); it stops only once
// both are held. An empty Summary: line ends the summary half, as before:
// the fallback is the goal line seen by here, never one below. Desc keeps
// scanning past it, because descFromBody has no such stop.
func summaryAndDescFromBody(body string) (summary, desc string) {
	var goal, fallbackGoal string
	summarySeen := false
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if goal == "" && strings.HasPrefix(line, goalPrefix) {
			goal = line
		}
		if summarySeen || !strings.HasPrefix(line, summaryPrefix) {
			if summarySeen && goal != "" {
				break
			}
			continue
		}
		s := strings.TrimSpace(normalize.Sanitize(strings.TrimPrefix(line, summaryPrefix)))
		if s != "" {
			summary = normalize.Truncate(fuzzy.NFC(s), summaryRuneMax)
			if goal != "" {
				break
			}
			summarySeen = true
			continue
		}
		// An empty Summary: line ends the summary half, as summaryFromBody
		// did: the fallback is the goal line seen by here, never one below.
		// Desc is a separate half with no stop here; keep scanning for it,
		// but do not let a goal below the empty line become the fallback.
		fallbackGoal = goal
		summarySeen = true
		if goal != "" {
			break
		}
	}
	if goal != "" {
		desc = descFromTrimmedGoal(goal)
	}
	if summary != "" {
		return summary, desc
	}
	// The goal-line fallback is bounded like the declared one. Desc is the
	// long form and runs to a full sentence or several, but the places that
	// show one line per review are exactly the ones that reach for Summary,
	// so a review declaring no Summary: line would otherwise be the one
	// entry there that never fits.
	// fallbackGoal is set only by the empty-Summary stop. Without it, the
	// fallback is the goal the scan already holds; with it, a later goal
	// fills Desc but never the fallback.
	if fallbackGoal != "" {
		return normalize.Truncate(descFromTrimmedGoal(fallbackGoal), summaryRuneMax), desc
	}
	if summarySeen {
		return "", desc
	}
	if goal == "" {
		return "", ""
	}
	return normalize.Truncate(desc, summaryRuneMax), desc
}

// descFromTrimmedGoal is descFromBody's goal handling for one already-trimmed
// line, so summaryFromBody's fallback reuses the line it found on its scan
// instead of scanning the body again.
func descFromTrimmedGoal(line string) string {
	line = strings.TrimPrefix(line, goalPrefix+" is to ")
	line = strings.TrimPrefix(line, goalPrefix+" is ")
	return strings.TrimSpace(fuzzy.NFC(normalize.Sanitize(line)))
}

// Signal tokens a review may declare, so the file-signal suggester can
// propose it. A project's own review is otherwise unreachable there: the
// built-in rules only know built-in names.
//
//	Signals: ext:.zig, name:build.zig, path:src/plugins, mark:comptime
//
// A prompt found in a reviewed tree is untrusted input, so the line is parsed
// strictly: known kinds, a restricted value charset, bounded counts and
// lengths. Anything else in the line is dropped rather than guessed at.
const (
	signalPrefix = "Signals:"
	signalMax    = 12 // tokens honored per review
	signalValMax = 40 // runes per value
)

// signalKinds are the observations a review may key on: a file extension, a
// base name, a path fragment, and a substring found in source.
var signalKinds = map[string]bool{"ext": true, "name": true, "path": true, "mark": true}

// signalValueRe is the charset a value may use: what file names, paths, and
// short code markers are made of, and nothing that could carry structure.
var signalValueRe = regexp.MustCompile(`^[\p{L}\p{M}\p{N}._/+-]+$`)

// Signals returns the file signals this review declares, lowercased, as
// "kind:value" tokens. An undeclared or unparseable line yields none, which
// leaves the review to the built-in rules.
func (r Review) Signals() []string {
	if m, ok := r.cachedMetadata(); ok {
		// A copy: the cached slice is shared by every concurrent caller,
		// and handing out its backing array lets one caller rewrite
		// another's view (see Names).
		return append([]string(nil), m.signals...)
	}
	if m, ok := r.deriveMetadata(); ok {
		return append([]string(nil), m.signals...)
	}
	body, err := r.Body()
	if err != nil {
		return nil
	}
	return signalsFromBody(body)
}

// signalsFromBody is Signals' parsing half, split out so Summary's bundled
// memoization derives the tokens from the body it already holds.
func signalsFromBody(body string) []string {
	var out []string
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, signalPrefix) {
			continue
		}
		for field := range strings.SplitSeq(strings.TrimPrefix(line, signalPrefix), ",") {
			kind, value, ok := strings.Cut(strings.TrimSpace(field), ":")
			// Values name files a tree carries, and macOS hands out NFD
			// spellings while an author types NFC into the Signals: line;
			// normalizing here mirrors what discovery does to prompt stems
			// (see fuzzy.NFC) so the two forms meet byte-exactly. Both
			// compositions are what evidence.foldKey does on the path it
			// stores: without the first, lowercasing the decomposed capital
			// I ("I" plus a combining dot, the NFD of "İ") leaves "i" plus
			// that dot, which no later composition removes, while the
			// composed spelling folds to plain "i" -- so a signal declared
			// in one form never matched a file named in the other.
			kind = fuzzy.NFC(strings.ToLower(fuzzy.NFC(strings.TrimSpace(kind))))
			value = fuzzy.NFC(strings.ToLower(fuzzy.NFC(strings.TrimSpace(value))))
			switch {
			case !ok, !signalKinds[kind], value == "":
			case utf8.RuneCountInString(value) > signalValMax:
			case !signalValueRe.MatchString(value):
			default:
				out = append(out, kind+":"+value)
			}
			if len(out) == signalMax {
				return out
			}
		}
		return out
	}
	return nil
}

// Set is an ordered, name-indexed collection of reviews. The sorted name
// list and the index are one invariant: Names() is a copy, and discovery is
// the only constructor, so a caller cannot rename a review in the list
// without the index, or sort the list out of collation order.
type Set struct {
	names  []string // sorted
	byName map[string]Review
	byFold map[string]Review // folded key -> first sorted match, populated by Discover/DiscoverBundled
}

// Names is the sorted review names, as a copy: the slice is the identity
// list the index is built from, so handing out the backing array would let
// a caller rewrite which review a name resolves to.
func (s Set) Names() []string {
	return append([]string(nil), s.names...)
}

// Get returns the review with this name. The query is normalized the same way
// discovery normalized its keys, so a name typed in one Unicode form finds a
// review stored under another. Matching is case-insensitive as well: a
// prompt file named SEC-review.md (a case-insensitive volume's spelling, or a
// deliberate capital) is stored under that stem, and the lowercase name the
// bundled set and every doc use must still find it. The exact spelling wins
// first; the fold lookup then uses the pre-built index (built in sorted name
// order so a fold collision resolves deterministically).
func (s Set) Get(name string) (Review, bool) {
	if r, ok := s.byName[fuzzy.NFC(name)]; ok {
		return r, true
	}
	key := fuzzy.FoldKey(name)
	if s.byFold != nil {
		r, ok := s.byFold[key]
		return r, ok
	}
	for _, n := range s.names { // sorted: first fold match is deterministic
		if fuzzy.FoldKey(n) == key {
			return s.byName[n], true
		}
	}
	return Review{}, false
}

// Len returns how many reviews the set holds.
func (s Set) Len() int { return len(s.names) }

// ProjectNames lists only the reviews that came from the reviewed tree.
func (s Set) ProjectNames() []string {
	var out []string
	for _, n := range s.names {
		if s.byName[n].IsProject() {
			out = append(out, n)
		}
	}
	return out
}

// bundledNamesOnce computes BundledNames once for the process.
var bundledNamesOnce = sync.OnceValues(computeBundledNames)

// BundledNames lists the reviews compiled into the binary, sorted. It is the
// catalog every other bundled-review list is checked against: doctor's tool
// table and the review sets must cover exactly these names. The result is a
// copy; mutating it does not affect later calls.
func BundledNames() []string {
	names, _ := bundledNamesOnce()
	return append([]string(nil), names...)
}

func computeBundledNames() ([]string, error) {
	entries, err := fs.Glob(bundled, "prompts/*-review.md")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, strings.TrimSuffix(filepath.Base(e), ".md"))
	}
	fuzzy.Sort(out)
	return out, nil
}

// readNoFollow reads a regular file, refusing symlinks at open time.
//
// Checking for a symlink and then reading by path is two lookups: the file can
// be swapped in between, which is how out-of-tree content would reach a
// permission-bypassed agent. O_NOFOLLOW closes that window; O_NONBLOCK plus
// the stat keep a planted FIFO or device from blocking the open forever. The
// size cap bounds a hostile oversized prompt.
//
// Every refusal names the file (safefile.OpenRead).
//
// Hardlinks are not refused: a package manager legitimately hardlinks prompts
// from its cache, so a link count above one is normal.
func readNoFollow(path string) (string, error) {
	f, fi, err := safefile.OpenRead(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	// Read into the exact allocation the open-time size names (capped at
	// maxBytes+1): io.ReadAll alone starts at 512B and doubles its way to
	// a prompt's size, so every launch's re-read paid ~log2(size) copies.
	// The cap still comes from the bytes read, not this hint: a file that
	// grew since the stat reads to maxBytes+1 and is refused below.
	data, err := readCapped(f, fi.Size(), maxBytes+1)
	if err != nil {
		return "", err
	}
	if len(data) > maxBytes {
		return "", fmt.Errorf("prompt exceeds %d bytes: %s", maxBytes, path)
	}
	return string(data), nil
}

// Review names are identity: they key discovery maps, --reviews selection,
// suggest matching, and branch slugs. Storing every discovered name as NFC
// (fuzzy.NFC) and normalizing every name that enters from text typed by a
// user or emitted by an agent makes those comparisons byte-exact again for
// the same word spelled in different forms: a project file created on macOS
// carries an NFD stem (decomposed é) while a shell or keyboard produces NFC,
// and without this one of the two would not match.
