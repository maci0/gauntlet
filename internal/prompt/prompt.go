// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package prompt owns the review prompts: the bundled set (compiled into the
// binary), any *-review.md the target tree carries, and the composition that
// turns one into an auto-fix instruction for an agent.
package prompt

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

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
		text := normalize.DecodeText(string(b))
		bundledBodyCache.Store(r.Name, text)
		return text, nil
	}
	b, err := readNoFollow(r.Path)
	if err != nil {
		return "", err
	}
	text := normalize.DecodeText(b)
	// A NUL left over is another encoding or a binary file. No argv can carry
	// it, and an ACP server would receive words with invisible gaps.
	if strings.Contains(text, "\x00") {
		return "", fmt.Errorf("prompt is not UTF-8 or UTF-16 text: %s", r.Path)
	}
	return text, nil
}

// Fingerprint is the stable identity of one review's effective text: the
// SHA-256 of the body exactly as read, hex-encoded. Compose wraps a body in
// rules and a suffix compiled into the binary, which the run's own version
// line already identifies; the body is the part that can change underneath
// them, and project prompts and --prompt-dir files carry no other version
// than this. Journaling it per launch ties an agent's output to the exact
// words that produced it even after the file has moved on.
func Fingerprint(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// unreadablePrompt stands in for a prompt file that cannot be read. A blank
// description would be indistinguishable from a prompt that declares no goal,
// so a review whose bytes never arrived says so instead of taking the place of
// a subject in the listing, the picker, and the PR scope line. The path is
// left out: it comes from the reviewed repository.
const unreadablePrompt = "cannot read this prompt file"

// metadata is one review's derived display text: description, summary, and
// declared signals, all pure functions of the body. A bundled body never
// changes, so its metadata is memoized beside it (see bundledBodyCache). A
// project or --prompt-dir file may change under the run, so its metadata is
// derived from a fresh read every time.
type metadata struct {
	desc    string
	summary string
	signals []string
}

var bundledMetadataCache sync.Map // string -> metadata; same invariant as bundledBodyCache

// Metadata returns the review's derived display text from one body read. The
// signals are a copy, since the memoized slice is shared.
func (r Review) Metadata() (desc, summary string, signals []string) {
	m := r.metadata()
	return m.desc, m.summary, slices.Clone(m.signals)
}

func (r Review) metadata() metadata {
	if r.Origin == Bundled {
		if v, ok := bundledMetadataCache.Load(r.Name); ok {
			return v.(metadata) // invariant: only this method stores here
		}
	}
	var m metadata
	if r.Origin == Bundled {
		m.summary, m.desc = summaryAndDescFromBody(bundledHead(r.Name))
	}
	if m.summary == "" || m.desc == "" {
		body, err := r.Body()
		if err != nil {
			return metadata{desc: unreadablePrompt, summary: unreadablePrompt}
		}
		m.signals = signalsFromBody(body)
		m.summary, m.desc = summaryAndDescFromBody(body)
	}
	if r.Origin == Bundled {
		bundledMetadataCache.Store(r.Name, m)
	}
	return m
}

// bundledHead returns the whole lines in the first 2 KB of a bundled prompt,
// where each declares its summary and goal and none declares signals. A
// listing reads those of every prompt, and copying them whole was a tenth of
// its time.
func bundledHead(name string) string {
	f, err := bundled.Open("prompts/" + name + ".md")
	if err != nil {
		return ""
	}
	defer f.Close()
	var buf [2 << 10]byte
	n, _ := io.ReadFull(f, buf[:])
	return string(buf[:bytes.LastIndexByte(buf[:n], '\n')+1])
}

// Desc is the prompt's first "Your goal" line, stripped to its predicate. It
// is display text from a possibly untrusted file, so it is sanitized.
func (r Review) Desc() string { return r.metadata().desc }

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
func (r Review) Summary() string { return r.metadata().summary }

// summaryAndDescFromBody reads the first Summary: line and the first goal
// line, wherever they sit. Without a declared summary the goal stands in for
// it, cut to the same length; an empty Summary: line keeps only a goal above
// it.
//
// Lines are trimmed before the prefix test, since a prompt may indent its goal
// or carry CRLF endings, and matched before they are sanitized: Sanitize
// deletes control characters, so matching afterwards would read
// "Yo\x00ur goal is to ..." as a goal the file never declared.
func summaryAndDescFromBody(body string) (summary, desc string) {
	declared, goal := false, false
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if text, ok := strings.CutPrefix(line, summaryPrefix); ok && !declared {
			declared = true
			if text = strings.TrimSpace(normalize.Sanitize(text)); text != "" {
				summary = normalize.Truncate(fuzzy.NFC(text), summaryRuneMax)
			}
		} else if strings.HasPrefix(line, goalPrefix) && !goal {
			goal = true
			line = strings.TrimPrefix(line, goalPrefix+" is to ")
			line = strings.TrimPrefix(line, goalPrefix+" is ")
			desc = strings.TrimSpace(fuzzy.NFC(normalize.Sanitize(line)))
			if !declared {
				summary = normalize.Truncate(desc, summaryRuneMax)
			}
		}
		if declared && goal {
			break
		}
	}
	return summary, desc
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

// signalValue reports whether s holds only what file names, paths, and short
// code markers are made of, and nothing that could carry structure.
func signalValue(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.In(r, unicode.L, unicode.M, unicode.N) && !strings.ContainsRune("._/+-", r)
	})
}

// Signals returns the file signals this review declares, lowercased, as
// "kind:value" tokens. An undeclared or unparseable line yields none, which
// leaves the review to the built-in rules.
func (r Review) Signals() []string { return slices.Clone(r.metadata().signals) }

func signalsFromBody(body string) []string {
	if !strings.Contains(body, signalPrefix) {
		return nil // as in every bundled prompt
	}
	var out []string
	for line := range strings.SplitSeq(body, "\n") {
		declared, ok := strings.CutPrefix(strings.TrimSpace(line), signalPrefix)
		if !ok {
			continue
		}
		for field := range strings.SplitSeq(declared, ",") {
			kind, value, ok := strings.Cut(strings.TrimSpace(field), ":")
			// Values name files a tree carries, and macOS hands out NFD
			// spellings while an author types NFC into the Signals: line;
			// normalizing here mirrors what discovery does to prompt stems
			// (see fuzzy.NFC) so the two forms meet byte-exactly. Both
			// compositions are what evidence.foldKey does on the path it
			// stores: without the first, lowercasing the decomposed capital
			// I ("I" plus a combining dot, the NFD of "İ") leaves "i" plus
			// that dot, which no later composition removes, while the
			// composed spelling folds to plain "i", and a signal declared in
			// one form never matches a file named in the other.
			kind = fuzzy.FoldKey(strings.TrimSpace(kind))
			value = fuzzy.FoldKey(strings.TrimSpace(value))
			switch {
			case !ok, !signalKinds[kind], value == "":
			case utf8.RuneCountInString(value) > signalValMax:
			case !signalValue(value):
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
	byFold map[string]string // folded key -> first sorted match
}

// Names is the sorted review names, as a copy: the slice is the identity
// list the index is built from, so handing out the backing array would let
// a caller rewrite which review a name resolves to.
func (s Set) Names() []string {
	return slices.Clone(s.names)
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
	n, ok := s.byFold[fuzzy.FoldKey(name)]
	return s.byName[n], ok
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

var bundledNames = sync.OnceValue(func() []string {
	entries, _ := fs.Glob(bundled, "prompts/*-review.md") // errs only on a malformed pattern
	for i, e := range entries {
		entries[i] = strings.TrimSuffix(path.Base(e), ".md")
	}
	fuzzy.Sort(entries)
	return entries
})

// BundledNames lists the reviews compiled into the binary, sorted. It is the
// catalog every other bundled-review list is checked against: doctor's tool
// table and the review sets must cover exactly these names. The result is a
// copy; mutating it does not affect later calls.
func BundledNames() []string { return slices.Clone(bundledNames()) }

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
	data, err := readCapped(f, fi.Size(), maxBytes+1)
	if err != nil {
		return "", err
	}
	if len(data) > maxBytes {
		return "", fmt.Errorf("prompt exceeds %d bytes: %s", maxBytes, path)
	}
	return string(data), nil
}
