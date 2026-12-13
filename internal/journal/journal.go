// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package journal records every run under the state root as JSONL.
//
// Layout:
//
//	~/.local/state/gauntlet/
//	  runs/2026-08-25/<run-id>.jsonl   one file per run: the full event stream
//	  index.jsonl                      one summary line per finished run
//	  pruned/2026-08-25/<run-id>.jsonl journals Prune moved out of the listing
//	  .index.lock                      serializes index rebuilds and Close
//	  index.gen                        index rewrite generation, rebuilt with the index
//	  state/<run-id>.json              hot-reload handoff, deleted after pickup
//	  state/checkpoints/<run-id>.json  crash checkpoints, one per run in progress
//
// agents.json sits in the same root and is the one file there this package
// never writes: it holds the user's custom agent definitions, so it is theirs
// to back up (see the backup and restore section of docs/RUNS.md).
//
// Date sharding keeps any single directory listing small, and the flat index
// makes "what did I run last week" a tail, not a tree walk. The journals are
// the source of truth: a missing or empty index is rebuilt from them, and a
// stale one has every unindexed journal in the listing window appended, so a
// crash that flushed the event stream but never wrote the summary row still
// lists, including one that sits behind a later Close, and two such crashes
// in a row do not hide the older one. Nothing here is load-bearing for a run
// in progress: a journal that cannot be written degrades to a warning, never
// a failed run.
//
// Nothing here removes a run, so the tree would otherwise grow one file per run
// for the life of the install. Prune is that bound, and it is what --keep-runs
// drives.
package journal

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/safefile"
)

// Home is the root of the state tree, resolved by gauntlethome.Dir:
// GAUNTLET_HOME if set, else the XDG state directory. With no usable HOME it degrades
// to ".gauntlet" beside the working directory: nothing here is load-bearing,
// and a degraded location beats refusing to run.
//
// agent.CustomFilePath resolves the same root for agents.json but refuses a
// working-directory fallback, because a definitions file picked up from there
// could be planted by the reviewed tree.
func Home() string {
	root, _ := gauntlethome.Dir()
	return root
}

// StateSubdirs names the state root's subdirectories a run creates to keep a
// record: runs/ holds one journal per run, pruned/ the quarantine a prune
// moves them to. Both are created through gauntlethome.MkdirAllPrivateDurable,
// so a caller asking whether the history can be written at all checks these
// chains rather than the root, which stays writable while a component of them
// is not a directory.
func StateSubdirs() []string {
	return []string{filepath.Base(runsDir()), filepath.Base(prunedDir())}
}

// NewRunID returns a sortable id for one run: the UTC start instant, so ids
// order by age, then the pid that minted it. The order is read back with
// runIDOrder, not with a text compare: the stamp is fixed width and orders
// itself, but the pid is hex of a variable width, so two runs minted in the
// same second do not sort by pid as text.
//
// The whole pid, not a prefix of it, because the id is the key the index
// dedupes on and the journal file is opened by: two runs whose ids match share
// one event stream, and the second one's ending replaces the first one's row.
// Truncating the pid to its low 16 bits made that a question of a shared
// second and a wrapped pid rather than of two live processes, and two live
// processes never share a pid.
func NewRunID(now time.Time) string { return runIDFor(now, os.Getpid()) }

// ErrInvalidRunID marks a run id this package will not open: a caller passing
// one has the argument wrong, not the tree.
var ErrInvalidRunID = errors.New("invalid run id")

// runIDFor is NewRunID for a stated pid, so the one thing the id has to
// guarantee can be tested against pids no live pair could be.
func runIDFor(now time.Time, pid int) string {
	// A negative pid has no hex id: %x of -1 is "-1", so the id reads
	// "<stamp>--1", ValidRunID accepts it, and the "-1" tail is not hex,
	// dropping same-second numeric order. Clamp to 0, which reads as
	// pid 0. os.Getpid never goes negative; only a stated pid reaches this.
	return fmt.Sprintf("%s-%x", now.UTC().Format("20060102T150405Z"), max(pid, 0))
}

// runIDStampLen is the length of the stamp field runIDFor writes.
const runIDStampLen = 16

// runIDOrder compares two run ids oldest first, which is the order the listing,
// the prune window, and the quarantine window all read them in.
//
// A generated id is a fixed-width UTC stamp, a dash, and the pid in hex. The
// stamp orders across seconds on its own, because it is the same width every
// time and digits compare as digits. The pid does not: %x drops leading zeros,
// so "1f4" (500) is a prefix of "1f400" (128000) and sorts below it as text,
// and an order read off the text files the newer of two same-second runs as
// the older one. Which pid is later is a number, so the tail is compared as
// one.
//
// An id that is not in the generated form (a hand-named journal, a fixture) is
// not reordered against a generated one, because the two have no common shape
// to order by and the text compare the directory walk was already giving them
// is as good an answer as any.
func runIDOrder(a, b string) int {
	return keyOf(a).compare(keyOf(b))
}

// runIDKey is one run id's ordering key, computed once per id instead of
// once per comparison. A listing sort compares each id O(log n) times, and
// splitRunID revalidated the stamp on every one of those: at 1k journals
// that is ~10k validations the key needs only 1k of. A zero stamp orders as
// plain text, exactly as runIDOrder did before the key existed; every valid
// generated stamp has month >= 1 so its packed uint64 is always non-zero.
type runIDKey struct {
	id    string
	stamp uint64 // packed YYYYMMDDHHMMSS when generated; 0 for plain text
}

func keyOf(id string) runIDKey {
	stamp, _ := parseRunIDStamp(id)
	return runIDKey{id: id, stamp: stamp}
}

// parseJournalID validates id with ValidRunID and computes its runIDKey in
// one pass, avoiding scanning the 17-byte timestamp prefix twice on generated
// ids.
func parseJournalID(id string) (runIDKey, bool) {
	if len(id) > maxRunIDLen {
		return runIDKey{}, false
	}
	if stamp, ok := parseRunIDStamp(id); ok {
		if !validRunIDTail(id[runIDStampLen+1:]) {
			return runIDKey{}, false
		}
		return runIDKey{id: id, stamp: stamp}, true
	}
	if !ValidRunID(id) {
		return runIDKey{}, false
	}
	return runIDKey{id: id}, true
}

func (k runIDKey) compare(o runIDKey) int {
	if k.stamp == 0 || o.stamp == 0 {
		return strings.Compare(k.id, o.id)
	}
	if c := cmp.Compare(k.stamp, o.stamp); c != 0 {
		return c
	}
	return compareHexTail(k.id[runIDStampLen+1:], o.id[runIDStampLen+1:])
}

// compareHexTail compares two id tails as the hex numbers they spell.
// A tail wider than a uint64 (or not hex at all) must not fall back to
// text: text puts "10" before "f" and "zz" after every hex tail, so a
// same-second ordering read off text would file the wider pid as the
// older run. Hex tails compare by value at any width (no fixed-width
// overflow); a non-hex tail sorts after every hex tail of the same
// stamp, and two of them by text, so the order stays total.
func compareHexTail(a, b string) int {
	aHex, bHex := isHexTail(a), isHexTail(b)
	if aHex != bHex {
		if aHex {
			return -1
		}
		return 1
	}
	if !aHex {
		return strings.Compare(a, b)
	}
	a = cmp.Or(strings.TrimLeft(a, "0"), "0")
	b = cmp.Or(strings.TrimLeft(b, "0"), "0")
	if c := cmp.Compare(len(a), len(b)); c != 0 {
		return c
	}
	// Same width, same case-folded digits would tie only when the
	// spellings differ by case or leading zeros, which the trim above
	// already removed except for case: fold before comparing.
	// Hex digits fold ASCII-only (0-9a-fA-F), so compare lowered bytes
	// in place: strings.ToLower allocated both tails per comparison.
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'F' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'F' {
			cb += 'a' - 'A'
		}
		if c := cmp.Compare(ca, cb); c != 0 {
			return c
		}
	}
	return 0
}

// isHexTail reports whether every byte of s is a hex digit.
func isHexTail(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

var monthDays = [12]uint8{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

// parseRunIDStamp validates the leading YYYYMMDDTHHMMSSZ- prefix of a
// generated run id and packs the timestamp into a non-zero uint64 whose
// numeric order matches lexicographical stamp order.
func parseRunIDStamp(id string) (uint64, bool) {
	if len(id) <= runIDStampLen+1 || id[runIDStampLen] != '-' || id[8] != 'T' || id[runIDStampLen-1] != 'Z' {
		return 0, false
	}
	y0, y1, y2, y3 := id[0]-'0', id[1]-'0', id[2]-'0', id[3]-'0'
	m0, m1 := id[4]-'0', id[5]-'0'
	d0, d1 := id[6]-'0', id[7]-'0'
	h0, h1 := id[9]-'0', id[10]-'0'
	n0, n1 := id[11]-'0', id[12]-'0'
	s0, s1 := id[13]-'0', id[14]-'0'
	if y0 > 9 || y1 > 9 || y2 > 9 || y3 > 9 ||
		m0 > 9 || m1 > 9 || d0 > 9 || d1 > 9 ||
		h0 > 9 || h1 > 9 || n0 > 9 || n1 > 9 || s0 > 9 || s1 > 9 {
		return 0, false
	}
	month := m0*10 + m1
	day := d0*10 + d1
	hour := h0*10 + h1
	minute := n0*10 + n1
	second := s0*10 + s1
	if month < 1 || month > 12 || day < 1 || hour > 23 || minute > 59 || second > 59 {
		return 0, false
	}
	year := int(y0)*1000 + int(y1)*100 + int(y2)*10 + int(y3)
	if int(day) > daysInMonth(year, int(month)) {
		return 0, false
	}
	packed := uint64(year)<<26 | uint64(month)<<22 | uint64(day)<<17 |
		uint64(hour)<<12 | uint64(minute)<<6 | uint64(second)
	return packed, true
}

func daysInMonth(year, month int) int {
	dim := int(monthDays[month-1])
	if month == 2 && year%4 == 0 && (year%100 != 0 || year%400 == 0) {
		return 29
	}
	return dim
}

// splitRunID returns the instant a generated id carries and the pid after it.
// false says the id is not in the generated form, so it orders as text.
//
// The stamp is validated by hand rather than by time.Parse and a round-trip
// Format, the check this replaced: runIDOrder runs per comparison in every
// listing sort, and a parse per comparison spends a microsecond-scale call
// where two string compares would do. The hand check accepts exactly the
// stamps Parse and the round-trip accepted: fixed-width digits in every
// field, in-range month, day, hour, minute and second, and a day that exists
// in its month, leap February included. A stamp Parse accepted but the
// round-trip rejected cannot exist under this layout, whose fields are all
// zero-padded: every accepted stamp formats back to itself.
func splitRunID(id string) (stamp, tail string, ok bool) {
	if _, ok := parseRunIDStamp(id); !ok {
		return "", "", false
	}
	return id[:runIDStampLen], id[runIDStampLen+1:], true
}

// Summary is the one-line record of a finished run, appended to index.jsonl.
type Summary struct {
	RunID   string    `json:"run_id"`
	Path    string    `json:"path"`
	Version string    `json:"version"`
	Dirs    []string  `json:"dirs"`
	Agents  []string  `json:"agents,omitempty"`
	Args    []string  `json:"args,omitempty"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Elapsed float64   `json:"elapsed_s,omitempty"` // monotonic seconds; Duration
	Loops   int       `json:"loops"`
	Reviews int       `json:"reviews"`
	OK      int       `json:"ok"`
	Failed  int       `json:"failed"`
	// Timeouts counts reviews the per-review deadline stopped. It is its own
	// field because a timeout is not a review the agent failed: the live tally,
	// the dashboard, and the end-of-run report all keep the two apart, and a
	// row that folded them together made every reader of the index guess.
	//
	// Folded is set only for a row this build read, never one it wrote: an
	// index written before the field existed counted timeouts inside failed,
	// and a reader that added the new field on top of that would count each
	// one twice. Close and the journal rebuild both name the count, so a row
	// they produce leaves Folded false.
	// No omitempty: a zero is a count, and a missing key is how a row from
	// before this field says it folded deadlines into failed. Dropping the
	// zero would make a clean run indistinguishable from that old row.
	Timeouts    int  `json:"timeouts"`
	Folded      bool `json:"timeouts_folded,omitempty"`
	Skipped     int  `json:"skipped,omitempty"`
	Conflicts   int  `json:"conflicts,omitempty"`
	Interrupted int  `json:"interrupted,omitempty"`
	// Other counts reviews whose terminal status this build does not
	// recognize. It exists so a journal written by a newer version still
	// reconciles: every review counted is in exactly one bucket.
	Other int `json:"other,omitempty"`
	Ins   int `json:"ins,omitempty"`
	Del   int `json:"del,omitempty"`
	// LinesMeasured says whether Ins and Del were counted. Without it a run
	// whose git was unavailable, or whose reviews shared a tree so no honest
	// attribution was possible, is listed as +0/-0, which reads exactly like a
	// measured run that changed nothing.
	LinesMeasured bool `json:"lines_measured,omitempty"`
	Tokens        int  `json:"tokens,omitempty"`
	// Thinking is the reasoning share of Tokens across the run, when agents
	// reported a split. Like Tokens it is a sum over review_end lines the
	// index rebuild folds, so a row rebuilt from the event stream carries it
	// too rather than zeroing a run whose agents disclosed one.
	Thinking int `json:"thinking,omitempty"`
	// ExitCode is a pointer because 0 is the success code: only Close knows
	// it, and a row rebuilt from a run that died before Close has none. A
	// plain int would serialize that absence as a passing exit.
	ExitCode *int `json:"exit_code,omitempty"`
}

// sanitizedElapsed drops a non-finite elapsed before a Summary is written:
// json.Marshal refuses NaN and infinities, so one such value would fail the
// whole index append (appendIndexLocked) or abort a rewrite (writeIndex)
// instead of losing only the span it cannot represent. Negative and
// past-the-range finite values are kept: they marshal, and Duration already
// reads them as missing, so the row still names it as absent on read.
//
// The counts clamp from below here too, so the bytes this build writes
// satisfy the check decodeSummary applies on the way back: a Summary built
// from a handoff or a caller-held tally never persists a negative count
// for a reader to clean up, and a rewrite (writeIndex over rows read back)
// stays idempotent instead of copying a corrupt row forward forever.
func sanitizedElapsed(s Summary) Summary {
	if math.IsNaN(s.Elapsed) || math.IsInf(s.Elapsed, 0) {
		s.Elapsed = 0
	}
	s.clampCounts()
	return s
}

// Duration is how long the run lasted, and whether that span is known.
//
// Close records the monotonic elapsed the process measured (JSON seconds,
// matching event elapsed_s, not a time.Duration's nanoseconds), so an NTP
// step or a manual clock set between Start and End cannot turn a 30-minute
// run into 0s (clock stepped back) or 90 minutes (clock stepped forward).
// Old index rows, and rows rebuilt from the event stream, have only wall
// timestamps: End.Sub(Start) is then the fallback, and a pair that moved
// backwards is missing rather than a negative duration.
func (s Summary) Duration() (time.Duration, bool) {
	if d, ok := humanize.Seconds(s.Elapsed); ok {
		return d, true
	}
	// An unrepresentable elapsed is a corrupt row, not an absent one: only a
	// zero elapsed falls back to the wall-clock span, because that is the row
	// Close never wrote one on. A negative, non-finite, or past-the-range
	// value is what the bytes held, and printing the span beside it would
	// read as the measured length of a run that never measured one.
	if s.Elapsed != 0 {
		return 0, false
	}
	if s.Start.IsZero() || s.End.IsZero() || s.End.Before(s.Start) {
		return 0, false
	}
	return s.End.Sub(s.Start), true
}

// TimeoutsCounted is how many reviews the per-review deadline stopped, and
// whether that number is known on its own.
//
// A row written by this build carries it in Timeouts. A row written before
// the field existed counted those reviews inside Failed and says so with
// Folded: the number is then not recoverable, and a caller that printed
// Failed beside a zero Timeouts would report a deadline as an agent failure.
// Callers that only need the combined count read Failed + Timeouts either
// way, which is the same number the old row stored in Failed alone.
func (s Summary) TimeoutsCounted() (int, bool) {
	if s.Folded {
		return 0, false
	}
	return s.Timeouts, true
}

// decodeSummary reads one index line and marks a row that predates the
// timeouts field. json omits a false bool, so a row this build wrote cannot
// be told from one that never had the field by the value alone: the key's
// absence at the top level is what says the row folded deadlines into
// failed. The presence check is one top-level scan of the same decode
// rather than a second decode into a key map, because a listing decodes
// every row this reads. It still never matches the word inside a value:
// the scan advances by whole strings, nested objects, and arrays, and
// only a key at depth one counts. A line that does not decode is skipped,
// the same way both callers skipped it before.
func decodeSummary(line []byte) (Summary, bool) {
	var s Summary
	if err := json.Unmarshal(line, &s); err != nil {
		return Summary{}, false
	}
	// run_id is the primary key: a row naming no run violates it, so the
	// read boundary refuses it as the writers do (appendIndexLocked,
	// writeIndex). Admitting it let Recent list a run with no identity
	// and Inspect count a phantom row; refusing here keeps every caller
	// (scanIndex, readIndexWindow, parseTail) on the same constraint.
	if s.RunID == "" {
		return Summary{}, false
	}
	if !hasTopLevelKey(line, "timeouts") {
		s.Folded = true
	}
	s.clampCounts()
	return s, true
}

// clampCounts holds every persisted count at zero from below. The writer
// only ever writes tallies a saturating fold floored at zero, so a negative
// here is a corrupt, hand-written, or newer-build row — the same status
// Duration refuses for a negative elapsed. Trusted, it would print as a
// negative FAILED or token count and, in the pairing that decides whether
// a review changed anything, read as no change at all. Zero is the reading
// the display already gives a missing count (n/a for tokens), so clamping
// loses nothing a reader could trust.
func (s *Summary) clampCounts() {
	s.Loops = max(s.Loops, 0)
	s.OK = max(s.OK, 0)
	s.Failed = max(s.Failed, 0)
	s.Timeouts = max(s.Timeouts, 0)
	s.Skipped = max(s.Skipped, 0)
	s.Conflicts = max(s.Conflicts, 0)
	s.Interrupted = max(s.Interrupted, 0)
	s.Other = max(s.Other, 0)
	s.Ins = max(s.Ins, 0)
	s.Del = max(s.Del, 0)
	s.Tokens = max(s.Tokens, 0)
	// Thinking tokens are a subset of total tokens (the fold adds
	// prompt+completion+thinking). A row with more thinking than
	// total cannot be trusted for either number; total at least
	// bounds thinking, so clamp thinking to it.
	s.Thinking = min(max(s.Thinking, 0), s.Tokens)
	if s.ExitCode != nil && *s.ExitCode < 0 {
		// Unknown, not success: zero is the success code, so a corrupt
		// negative must not clamp to it.
		s.ExitCode = nil
	}
	// Reviews is the sum of its status buckets: every counted review lands
	// in exactly one (summarizeFile and Counts.Total both hold that), so a
	// row whose buckets do not add to Reviews is corrupt the same way a
	// negative count is. Left standing, the listing prints a total no
	// column explains (or buckets exceeding the run that produced them),
	// and a prune rewrite copies the contradiction forward forever. The
	// buckets are the measured outcomes and Reviews the derived total, so
	// the total follows them — saturating, as the folds that wrote it do,
	// so near-ceiling buckets cannot wrap the sum negative.
	s.Reviews = 0
	for _, n := range []int{s.OK, s.Failed, s.Timeouts, s.Skipped, s.Conflicts, s.Interrupted, s.Other} {
		s.Reviews = satAddPos(s.Reviews, n)
	}
}

// satAddPos adds a positive n to a non-negative total, saturating at math.MaxInt.
func satAddPos(total, n int) int {
	if n <= 0 {
		return total
	}
	if total > math.MaxInt-n {
		return math.MaxInt
	}
	return total + n
}

// satInc increments *p by 1, saturating at math.MaxInt.
func satInc(p *int) {
	if *p < math.MaxInt {
		*p++
	}
}

// hasTopLevelKey reports whether a JSON object line carries key at its top
// level. The line already decoded as a Summary, so the scan may trust its
// shape; a malformed tail simply reports absent, which reads as folded.
// Skipping a value is its own walk, so a nested string never answers for
// the key and an escaped quote never ends a string early.
func hasTopLevelKey(line []byte, key string) bool {
	i := skipJSONSpace(line, 0)
	if i >= len(line) || line[i] != '{' {
		return false
	}
	i++
	for {
		i = skipJSONSpace(line, i)
		if i >= len(line) || line[i] == '}' {
			return false
		}
		if line[i] != '"' {
			return false
		}
		name, next := scanJSONBytes(line, i)
		i = skipJSONSpace(line, next)
		if i >= len(line) || line[i] != ':' {
			return false
		}
		i = skipJSONSpace(line, i+1)
		// string(name) == key compares without copying: the compiler
		// elides the conversion for a comparison against a string, where
		// bytes.Equal's []byte(key) allocation is what the scan paid per
		// key skipped.
		if string(name) == key {
			return true
		}
		i = skipJSONSpace(line, skipJSONValue(line, i))
		if i < len(line) && line[i] == ',' {
			i++
			continue
		}
		return false
	}
}

func skipJSONSpace(line []byte, i int) int {
	for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == '\n' || line[i] == '\r') {
		i++
	}
	return i
}

// scanJSONBytes returns the raw string bytes starting at line[i] (a quote)
// and the index just past its closing quote. An escape keeps the next byte
// quoted; the \uXXXX form of a key this scan looks for is not a key any
// writer here emits (json.Marshal writes "timeouts" plainly), and a
// malformed escape is left to the decode that already accepted the line.
// The bytes alias line: a caller comparing only, not keeping, pays no copy
// per string skipped (skipJSONValue discards every value's strings).
func scanJSONBytes(line []byte, i int) ([]byte, int) {
	start := i + 1
	j := start
	for j < len(line) {
		switch line[j] {
		case '\\':
			j += 2
		case '"':
			return line[start:j], j + 1
		default:
			j++
		}
	}
	return line[start:], len(line)
}

func skipJSONValue(line []byte, i int) int {
	switch {
	case i >= len(line):
		return i
	case line[i] == '"':
		_, next := scanJSONBytes(line, i)
		return next
	case line[i] == '{' || line[i] == '[':
		open := line[i]
		closeByte := byte(']')
		if open == '{' {
			closeByte = '}'
		}
		depth := 0
		for i < len(line) {
			switch line[i] {
			case '"':
				_, next := scanJSONBytes(line, i)
				i = next
				continue
			case open:
				depth++
			case closeByte:
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return i
	default:
		for i < len(line) && line[i] != ',' && line[i] != '}' && line[i] != ']' {
			i++
		}
		return i
	}
}

// Journal is the append-only event log of one run. It is safe for concurrent
// use: parallel workers publish from their own goroutines.
type Journal struct {
	runID string
	path  string

	mu sync.Mutex
	f  *os.File
	w  *lineBuffer
	// scratch holds one event's encoded line between Encode and the
	// buffered write under mu. Write runs per review event, so a fresh
	// buffer per event allocated a growable array on that path; reusing
	// the Journal's buffer amortizes it to the largest event kept. An
	// oversized event drops the buffer instead of retaining past-bound
	// bytes for the run's life.
	scratch bytes.Buffer
	enc     *json.Encoder
	err     error
	// dropped counts the events Write turned away after err was set. The
	// error itself names the failure once; the count is what says how much
	// of the run the journal never recorded, so a summary that reads as
	// complete is not taken at face value.
	dropped int
	// oversized says err holds ErrLineTooLong: a per-event refusal, so
	// Write does not wall off on it the way it does a failed write. The
	// dropped count still names every event turned away, and Close
	// still fails on err, so the loss is reported once, not hidden.
	oversized bool
	// syncedAt is the journal length the last successful sync recorded.
	// Flush syncs only bytes past it, which includes complete lines the
	// buffer wrote through on size alone: those reached the file but no
	// boundary had recorded them yet.
	syncedAt int64

	closed bool // the file is flushed and closed; a later Close only indexes
	// indexing claims the one index append in flight (its outcome rides
	// indexDone), so Close can release mu across the append without a
	// second Close appending a second row.
	indexing  bool
	indexDone chan struct{}
	indexed   bool // the summary row is written; further Closes add nothing

	// syncFile records the journal. Nil means the file's own Sync, which is
	// what every journal uses; a test sets its own to count the syncs a flush
	// asked for and to make one fail. It is per journal rather than a package
	// variable because the suite runs tests in parallel, and one test's stand-in
	// would otherwise answer another test's flush.
	syncFile func(*os.File) error
}

// Open creates the journal file for one run.
//
// The shard is dated in UTC to agree with NewRunID, which embeds the UTC
// timestamp: sharding by host-local wall time would file a run started just
// past local midnight under a day that disagrees with its id, so correlating
// an id prefix with a directory misses by one day for every run in that
// window. Rendering stays free to convert to local at display time.
func Open(runID string, now time.Time) (*Journal, error) {
	if !ValidRunID(runID) {
		return nil, fmt.Errorf("invalid run id: %q", runID)
	}
	shard := shardFromRunID(runID)
	if shard == "" {
		shard = now.UTC().Format("2006-01-02")
	}
	path := filepath.Join(Home(), "runs", shard, runID+".jsonl")
	// A hot reload continues the same run id in a new process, and a reload
	// that crosses UTC midnight derives a different shard from the successor's
	// clock. That would split one run's event stream over two files, and a
	// replay by id would find only the newer half, so follow the file the run
	// already has when there is one.
	if prev, ok, err := locateRun(runID); err != nil {
		return nil, fmt.Errorf("cannot locate existing journal for %s: %w", runID, err)
	} else if ok {
		path = prev
	}
	dir := filepath.Dir(path)
	if err := gauntlethome.MkdirAllPrivateDurable(dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	created := err == nil
	if err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		f, err = openNoFollow(path, os.O_WRONLY|os.O_APPEND)
		if err != nil {
			return nil, err
		}
	}
	// A shared lock for the life of the handle says this stream is still being
	// written: Prune probes the journals it is about to quarantine with an
	// exclusive lock and leaves the ones it cannot take alone, so a second
	// gauntlet sharing the state tree cannot have a run moved out from under
	// it mid-run. A filesystem with no flock takes no lock, and the journal is
	// written exactly as it was before this lock existed.
	lockWriter(f)
	holdStream(path)
	if created {
		// The journal is the source of truth the index is rebuilt from, so a
		// machine that lost power must not lose the file that carries it. A
		// new file's name lives in its directory until that directory is
		// synced; the contents are synced at Close.
		if err := safefile.SyncDir(dir); err != nil {
			// The stream is dropped with the handle: no Journal is returned, so
			// nothing will ever call closeFileLocked to release it, and a
			// process that keeps failing here would leave one entry per failed
			// open in the map for the rest of its life.
			forgetStream(path)
			f.Close()
			return nil, err
		}
	}
	w := &lineBuffer{f: f.Write, buf: make([]byte, 0, journalBufferBytes)}
	return &Journal{runID: runID, path: path, f: f, w: w}, nil
}

// journalBufferBytes is how much a journal holds before it writes. It trades
// syscalls against how much a killed run loses, at loop boundaries.
const journalBufferBytes = 32 << 10

// lineBuffer batches whole JSONL lines before writing them, so a flush never
// lands mid-line. bufio.Writer writes whatever fills its buffer, which with a
// 32 KiB journal buffer cuts a long event in half and leaves the file ending
// on something other than a newline: the run then reports as a journal cut
// mid-line while it is still writing, and doctor sends the operator to re-take
// an archive that was never short. f is a write function rather than the file
// itself so a test can land a partial write and fail the rest: a real file
// that takes some bytes and refuses the remainder (a full disk, a quota) is
// otherwise not reproducible in a test, and the bytes it took are exactly the
// ones a retry must not write again.
type lineBuffer struct {
	f   func([]byte) (int, error)
	buf []byte
	// wroteAt is the journal length after the last write a Flush synced,
	// so a later Flush syncs only when bytes past it reached the file.
	// Counting bytes rather than a flag matters when the size-triggered
	// write already landed complete lines: that write is only in the
	// kernel's page cache, and a flag a Flush clears without syncing
	// would leave it unsynced until some future event happened to write.
	wroteAt int64
}

// Write takes the bytes json.Encoder produced, a whole value plus its
// newline, and holds them until there is a full buffer's worth or Flush asks
// for them. Nothing reaches the file until a line is complete.
func (l *lineBuffer) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	if len(l.buf) >= journalBufferBytes {
		return len(p), l.writeThrough(-1)
	}
	return len(p), nil
}

// Flush writes everything held, whole lines and all.
func (l *lineBuffer) Flush() error { return l.writeThrough(len(l.buf)) }

// writeThrough writes the first n bytes of the buffer and keeps the rest. A
// negative n holds every complete line, which is what the size-triggered write
// wants: the tail belongs to a line the encoder has not finished.
//
// A write that lands part of its bytes and fails (a disk filling mid-flush)
// reports how much it landed. Only those bytes leave the buffer: rewriting the
// whole batch on the next flush would weld a second copy of the landed prefix
// onto the file, a duplicate the append at the end cannot name as a retry.
func (l *lineBuffer) writeThrough(n int) error {
	if n < 0 {
		n = bytes.LastIndexByte(l.buf, '\n') + 1
	}
	if n == 0 {
		return nil
	}
	wrote, err := l.f(l.buf[:n])
	if wrote < 0 || wrote > n {
		err = errors.Join(err, fmt.Errorf("write returned %d for %d bytes", wrote, n))
		wrote = 0
	}
	if wrote > 0 {
		l.wroteAt += int64(wrote)
		l.buf = l.buf[:copy(l.buf, l.buf[wrote:])]
	}
	if err != nil {
		return err
	}
	if wrote < n {
		return io.ErrShortWrite
	}
	return nil
}

// sync records the journal file. A journal with no syncFile of its own uses the
// file's Sync; the override exists so a test can observe the ask and refuse it.
func (j *Journal) sync() error {
	if j.syncFile != nil {
		return j.syncFile(j.f)
	}
	return j.f.Sync()
}

// NeedsSync reports whether bytes reached the file since the last synced
// length, and records that length as synced. Flush uses it to sync only a
// journal that changed: a boundary that wrote nothing does not sync, and
// the next one that did write does. The caller takes the length only after
// the sync it decides succeeds, so a failed sync is retried by the next
// Flush rather than read as recorded.
func (l *lineBuffer) NeedsSync(synced int64) (int64, bool) {
	if l.wroteAt <= synced {
		return synced, false
	}
	return l.wroteAt, true
}

// openNoFollow opens an existing file for writing, refusing a symlink in its
// place. os.OpenFile has no O_NOFOLLOW, and the two appends through it are
// the ones with no O_EXCL to prove the create: the journal for a run id
// that is already on disk, and the index row. The state root is 0700, but
// Dir degrades to ".gauntlet" beside the working directory when no usable
// root resolves, which puts it inside the reviewed tree, where a committed
// .gauntlet/runs/<shard>/<id>.jsonl link would otherwise receive the run's
// paths, prompt names, and agent output. The index lock and the journals
// prune probes already carry the flag; these two appends carry it too.
//
// O_NONBLOCK and the regular-file check are safefile's, for the same
// reason: a FIFO planted at either path opens for writing with no writer
// on the other end and blocks forever, so the open itself must not wait,
// and only a regular file is written to. The flag clears the nonblock
// once the descriptor is known regular, so a later write cannot see
// EAGAIN. A caller that passes O_NONBLOCK itself keeps it on the regular
// file, as it asked.
func openNoFollow(path string, flag int) (*os.File, error) {
	fd, err := syscall.Open(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: safefile.ErrNotRegular}
	}
	if flag&syscall.O_NONBLOCK == 0 {
		if err := syscall.SetNonblock(fd, false); err != nil {
			f.Close()
			return nil, &os.PathError{Op: "setnonblock", Path: path, Err: err}
		}
	}
	return f, nil
}

// countDroppedOneLocked counts one turned-away event, saturating at MaxInt:
// SeedError can park the total at the ceiling from a handoff file, and one
// more dropped event must not wrap it negative, where Close reads it as no
// loss at all. The caller holds j.mu.
func (j *Journal) countDroppedOneLocked() {
	if j.dropped < math.MaxInt {
		j.dropped++
	}
}

// ErrLineTooLong marks an event Write turned away for exceeding
// journalLineMax. It is recorded once, like the first write failure, and
// the events after it are counted rather than walled off: one oversized
// event (a multi-megabyte output line) must not cost the rest of the run.
var ErrLineTooLong = errors.New("journal event exceeds line limit")

// Write appends one event. A nil Journal is a no-op, so callers never branch.
//
// Once an event has failed to write, later events are turned away rather than
// each retried into the same failure, and the ones turned away are counted so
// Close can report the gap. Silently dropping them would leave a journal that
// ends mid-run and a summary that reads as though the run ended there.
//
// An event whose encoded line passes journalLineMax is turned away on its
// own and counted: every reader scans with that bound, so writing it would
// make the whole run unreadable ("token too long") and invisible in the
// listing, while turning it away loses only that one event. The refusal is
// recorded in err (ErrLineTooLong) so Close reports the loss, but it does
// not wall off later events the way a failed write does — those still land,
// and dropped counts every event turned away. The encode goes to a scratch
// buffer so the oversized bytes never reach the file.
func (j *Journal) Write(v any) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		if j.err == nil {
			j.err = fs.ErrClosed
		}
		j.countDroppedOneLocked()
		return
	}
	if j.err != nil && !j.oversized {
		j.countDroppedOneLocked()
		return
	}
	j.scratch.Reset()
	if j.enc == nil {
		j.enc = json.NewEncoder(&j.scratch)
	}
	if err := j.enc.Encode(v); err != nil {
		j.err = err
		return
	}
	if j.scratch.Len() > journalLineMax {
		j.scratch = bytes.Buffer{}
		j.enc = nil
		if !j.oversized {
			j.oversized = true
			if j.err == nil {
				j.err = ErrLineTooLong
			}
		}
		j.countDroppedOneLocked()
		return
	}
	if _, err := j.w.Write(j.scratch.Bytes()); err != nil {
		j.err = err
	}
}

// Flush pushes buffered lines to disk and records them there. Called at loop
// and review boundaries so a killed run still leaves a useful journal.
//
// Writing the lines is not enough for the crash this exists for: the consumer
// flushes on every finished review precisely because the process may be killed
// without reaching Close, and a power cut is the same class of ending. A flush
// that stops at the write leaves those events in the kernel's page cache, so
// the journal a reboot finds ends where the previous close's fsync stopped and
// the reviews finished since then are gone. The fsync is the one Close already
// takes, taken here too, and only when this flush actually wrote: a boundary
// with nothing new buffered has nothing to record, and paying a sync per quiet
// boundary would stall every loop on a state root that did not change.
func (j *Journal) Flush() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return
	}
	// A full disk fails here, halfway through a run, and Close is what
	// reports it: keep the first error rather than letting the journal go
	// quiet and still look complete. The sync follows the same rule, so a
	// flush that wrote and could not record it is the failure the run ends
	// with rather than one a later flush paints over.
	if err := j.w.Flush(); err != nil && j.err == nil {
		j.err = err
	}
	if at, needs := j.w.NeedsSync(j.syncedAt); needs {
		if err := j.sync(); err != nil {
			if j.err == nil {
				j.err = err
			}
		} else {
			j.syncedAt = at
		}
	}
}

// Close finishes the journal and appends the run to the index.
//
// It converges: a hot reload closed the file quietly before execing away, and
// when that exec fails the dying process still has to finish its own run. So
// Close after CloseQuiet skips straight to the index append. A successful
// append is sticky so a repeated Close never writes a second row; a failed
// one leaves the journal unindexed so a later Close can retry. One run, one
// summary, whatever order the endings arrive in.
func (j *Journal) Close(s Summary) error {
	if j == nil {
		return nil
	}
	for {
		j.mu.Lock()
		if j.indexed {
			err := j.err
			j.mu.Unlock()
			return err
		}
		if !j.indexing {
			break
		}
		// A Close on another goroutine claimed the append. Wait for its
		// outcome rather than appending a second row; if its append
		// failed, loop and retry as the new claimant.
		done := j.indexDone
		j.mu.Unlock()
		<-done
	}
	j.indexing = true
	j.indexDone = make(chan struct{})
	j.closeFileLocked()
	s.RunID, s.Path = j.runID, j.path
	// The summary describes the whole run, so a run whose journal is missing
	// a tail has to say how much is missing before the count of what it did
	// record is read as the count of what happened.
	journalErr := j.formatErrLocked()
	j.mu.Unlock()
	// The append takes the cross-process index lock and scans the index;
	// holding mu across it stalls every concurrent Write and Flush behind
	// one Close for its whole duration. The claim above keeps exactly one
	// append in flight, so releasing mu here cannot double the row.
	err := appendIndex(s)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.indexing = false
	close(j.indexDone)
	if err != nil {
		// An index failure is not sticky: a later Close retries the append.
		// A journal write error that already landed in j.err still wins,
		// but both are preserved so neither is swallowed.
		if journalErr != nil {
			return errors.Join(journalErr, fmt.Errorf("append index: %w", err))
		}
		return fmt.Errorf("append index: %w", err)
	}
	j.indexed = true
	// Writes during the append landed after the snapshot above; reread so
	// their loss is named here as it was under the held lock.
	if err := j.formatErrLocked(); err != nil {
		return err
	}
	return journalErr
}

func (j *Journal) formatErrLocked() error {
	if j.err != nil && j.dropped > 0 {
		return fmt.Errorf("%w (%d further events were not recorded)", j.err, j.dropped)
	}
	return j.err
}
