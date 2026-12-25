// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
)

// cmdRuns lists recent runs from the state root's index.jsonl, with a page
// offset and a field projection. A run id restores a pruned run instead of
// listing.
func cmdRuns(out io.Writer, pal report.Palette, limit, offset int, fields []string, restore string, asJSON bool) (code int) {
	if restore != "" {
		return restoreRun(out, pal, restore, asJSON)
	}
	// The first read sizes the page. Reading it rebuilds a missing index, so
	// the history that a restore is checked against, cut journals included,
	// is read again after that. Table and JSON share that second read.
	st, stErr := journal.Inspect()
	if stErr != nil {
		return failExit("failed", fmt.Sprintf("cannot read the run history: %v", stErr))
	}
	entries, total, listErr := pageRuns(limit, offset, st)
	if st.Disagreed > 0 { // otherwise there was nothing to rebuild
		if again, err := journal.Inspect(); err != nil {
			listErr = errors.Join(listErr, err)
		} else {
			st = again
		}
	}
	short := errors.Join(listErr, truncatedError(st.Truncated))
	if short != nil {
		failExit("failed", fmt.Sprintf("run listing is incomplete: %v", short))
	}
	if asJSON {
		if code := writeRunsJSON(out, entries, st, offset, limit, total, fields); code != exitOK {
			return code
		}
		return exitCodeFor(short)
	}
	home := journal.Home()
	bw := bufio.NewWriter(out)
	w := report.ErrWriter{Out: bw}
	defer func() {
		if err := bw.Flush(); w.Err == nil && err != nil {
			w.Err = err
		}
		if w.Err != nil {
			code = failLast(fmt.Sprintf("cannot write the run listing: %v", w.Err))
		}
	}()
	if len(entries) == 0 {
		if offset > 0 {
			w.Printf("No runs in this page (offset %d of %d runs).\n", offset, total)
		} else {
			w.Printf("No runs recorded yet under %s\n", normalize.RedactHome(home))
		}
	} else {
		cols := newRunsColumns(entries)
		w.Println(cols.header())
		// FAILED counts more than its name says: without this line, a run
		// whose only trouble was a conflict reads as clean.
		w.Println(pal.Dim("FAILED counts failures, timeouts, merge conflicts, and statuses this build does not recognize"))
		for i := range entries {
			w.Println(cols.row(i, pal))
		}
		// Without this line, a first page reads as the whole history. A short
		// page is the last one: what total still counts could not be read.
		if shown := len(entries); shown == limit && offset+shown < total {
			w.Printf("%s\n", pal.Dim(fmt.Sprintf(
				"Showing %d of %d runs (offset %d); %d more, --offset %d for the next page",
				shown, total, offset, total-(offset+shown), offset+shown)))
		}
	}
	// Where the journals live is no row of the table, so it goes to stderr:
	// on stdout, `gauntlet runs | tail -1` printed a path. The legend above
	// stays, at a fixed place over the rows.
	//
	// The home directory is shortened because people paste listings, and
	// /Users/<account> names the operator. Flushed first, or the unbuffered
	// stderr line lands above the table under `2>&1`.
	if err := bw.Flush(); err != nil && w.Err == nil {
		w.Err = err
	}
	fmt.Fprintf(os.Stderr, "\nJournals: %s\n", normalize.RedactHome(filepath.Join(home, "runs")))
	// A pruned run can only be recovered by someone who knows it is still on
	// disk, so the listing names some, also when it is itself empty.
	held, err := journal.Quarantined()
	if err != nil {
		// Silence would claim that nothing is recoverable.
		return failExit("failed", fmt.Sprintf("cannot read the pruned run list: %v", err))
	}
	if len(held) > 0 {
		shown := held
		more := ""
		if len(shown) > listedQuarantined {
			more = fmt.Sprintf(" and %d more under %s",
				len(shown)-listedQuarantined, normalize.RedactHome(filepath.Join(home, "pruned")))
			shown = shown[:listedQuarantined]
		}
		w.Printf("%s\n", pal.Dim(fmt.Sprintf(
			"Pruned, still recoverable (gauntlet runs --restore ID): %s%s",
			strings.Join(shown, " "), more)))
	}
	// A cut journal still lists, with counts that look whole. A restored
	// tree is checked against this listing, so the shortfall is named here
	// and in the exit code.
	if st.Truncated > 0 {
		w.Printf("%s\n", pal.Yellow(fmt.Sprintf(
			"%s mid-line: the last events are missing, so the counts above fall short",
			humanize.Plural(st.Truncated, "journal ends", "journals end"))))
	}
	return exitCodeFor(short)
}

// truncatedError makes n journals cut mid-line a listing shortfall, so the
// exit code says that the answer is incomplete.
func truncatedError(n int) error {
	if n <= 0 {
		return nil
	}
	return fmt.Errorf("%s mid-line: the last events are missing",
		humanize.Plural(n, "journal ends", "journals end"))
}

// exitCodeFor fails a listing that came back short. Its rows are still
// printed.
func exitCodeFor(err error) int {
	if err != nil {
		return exitFail
	}
	return exitOK
}

// listedQuarantined is how many pruned run ids a listing names before it
// counts the rest.
const listedQuarantined = 5

// pageRuns returns one page of the newest runs, reading only the rows it
// needs. total is the number of journals, or of index rows in a tree without
// journals. A page past the end is empty, but still reads one row, so that a
// missing index is rebuilt as on any other page. total stays the count from
// before that rebuild.
func pageRuns(limit, offset int, st journal.Status) (entries []journal.Summary, total int, err error) {
	// finishFlags already bounds these. Unclamped, a negative offset would
	// call a complete page truncated, and a negative limit would panic
	// below.
	total = st.Journals
	if total == 0 {
		total = st.Rows
	}
	total = max(total, 0)
	limit = max(limit, 0)
	offset = max(offset, 0)
	if offset > 0 && offset >= total {
		_, err = journal.Recent(1)
		return []journal.Summary{}, total, err
	}
	n := limit
	if offset > 0 {
		// offset+limit can overflow. total-offset cannot: offset < total.
		n = total
		if limit < total-offset {
			n = offset + limit
		}
	}
	entries, err = journal.Recent(n)
	if offset > 0 {
		if len(entries) > offset {
			entries = entries[offset:]
		} else {
			entries = nil
		}
	}
	// At offset 0 too: a rebuilt index can hold more rows than st counted.
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, total, err
}

// runsJSON is what `gauntlet runs --json` prints: the table's facts under
// stable names, with every count as recorded. The runs are the index rows as
// journaled, so a field a later journal adds reaches the consumer. The two
// state paths have the home directory shortened to "~" (see writeRunsJSON).
type runsJSON struct {
	Home      string      `json:"home"`
	Journals  string      `json:"journals"`
	Runs      any         `json:"runs"`
	Pruned    []string    `json:"pruned"`
	History   historyJSON `json:"history"`
	Items     any         `json:"items"`
	Total     int         `json:"total"`
	Offset    int         `json:"offset"`
	Limit     int         `json:"limit"`
	Truncated bool        `json:"truncated"`
}

// historyJSON is what the state tree holds behind those rows: journals, rows
// the index could answer with, runs the two disagree on, restorable pruned
// journals, and journals cut mid-line. `gauntlet doctor` prints the same on
// its Run history line; here a restore can be checked without doctor's exit
// code, which is about agents.
//
// Agents and Presets count the definitions and saved presets, because a tree
// restored without them lists whole while the next run uses the built-in
// agents, or a preset is an unknown name. Counts, not paths: this document
// leaves the machine. Zero is the ordinary answer of a fresh install.
type historyJSON struct {
	Journals  int `json:"journals"`
	Rows      int `json:"rows"`
	Disagreed int `json:"disagreed"`
	Pruned    int `json:"pruned"`
	Truncated int `json:"truncated"`
	Agents    int `json:"agents"`
	Presets   int `json:"presets"`
}

// writeRunsJSON prints one document and nothing else on stdout. An empty
// listing is an empty array, never null.
//
// st was read after the listing rebuilt a missing index. total is from
// before it, so a page already taken is not resized.
func writeRunsJSON(out io.Writer, entries []journal.Summary, st journal.Status, offset, limit, total int, fields []string) int {
	// A failed read is not reported as an empty quarantine: a pruned list that
	// could not be read would read as a claim that nothing is recoverable.
	pruned, err := journal.Quarantined()
	if err != nil {
		return failLast(fmt.Sprintf("cannot read the pruned run list: %v", err))
	}
	pruned = nonNil(pruned)
	entries = nonNil(entries)
	// This document leaves the machine, so every path in it has the home
	// directory shortened: /home/<account> names the operator. The index
	// keeps rows resolved, since the listing and the history matcher resolve
	// against them.
	//
	// The definitions are counted from the tree this document reports on. A
	// file that cannot be parsed is an error, not a zero: that archive's
	// agents are unreadable, which is not the same as having none.
	home := journal.Home()
	definitions, defErr := agent.DefinitionsOnDisk(filepath.Join(home, "agents.json"))
	if defErr != nil {
		return failLast(fmt.Sprintf("cannot read the agent definitions: %v", defErr))
	}
	// The same goes for presets. A tree without the directory counts zero.
	presets, presetErr := presetsOnDisk(filepath.Join(home, "presets"))
	if presetErr != nil {
		return failLast(fmt.Sprintf("cannot read the dashboard presets: %v", presetErr))
	}
	rows := redactSummaryPaths(entries)
	records, rerr := presentSummaries(rows, fields)
	if rerr != nil {
		return failLast(fmt.Sprintf("cannot write the run listing: %v", rerr))
	}
	doc := runsJSON{
		Home:     normalize.RedactHome(home),
		Journals: normalize.RedactHome(filepath.Join(home, "runs")),
		Runs:     records,
		Pruned:   pruned,
		History: historyJSON{
			Journals:  st.Journals,
			Rows:      st.Rows,
			Disagreed: st.Disagreed,
			Pruned:    st.Pruned,
			Truncated: st.Truncated,
			Agents:    definitions,
			Presets:   presets,
		},
		Items:  records,
		Total:  total,
		Offset: offset,
		Limit:  limit,
		// Not offset+len(entries), which can overflow. Clamped as in
		// pageRuns.
		Truncated: len(entries) == limit && limit < max(total-max(offset, 0), 0),
	}
	if err := writeIndentedJSON(out, doc); err != nil {
		return failLast(fmt.Sprintf("cannot write the run listing: %v", err))
	}
	return exitOK
}

// redactSummaryPaths returns entries as they may leave the machine: the home
// directory shortened in the journal path and the reviewed directories, and
// the agents and arguments redacted as on write, since older or rebuilt rows
// hold them raw. The index rows stay resolved, because the listing and the
// history matcher resolve typed paths against them. A path outside the home
// directory comes out whole.
func redactSummaryPaths(entries []journal.Summary) []journal.Summary {
	out := make([]journal.Summary, len(entries))
	for i, e := range entries {
		e.Path = normalize.RedactHome(e.Path)
		e.Dirs = mapSlice(e.Dirs, normalize.RedactHome)
		// A model id can carry a home path or an address.
		e.Agents = mapSlice(e.Agents, redactJournalEntry)
		e.Args = mapSlice(e.Args, redactJournalEntry)
		out[i] = e
	}
	return out
}

// presentSummaries renders index rows for a consumer. JSON drops a false
// bool, so a row from before timeouts were counted encodes like one with
// none. timeouts_known tells them apart, and an unknown count is left out
// rather than shown as zero. The marker is not stored: written back, it
// would make every old row claim the split.
//
// Rows decode to raw messages, since boxing every value only to marshal it
// again was the whole cost of a long listing.
//
// fields keeps only the named keys; empty keeps them all. A named field the
// row left out stays absent.
func presentSummaries(entries []journal.Summary, fields []string) ([]map[string]json.RawMessage, error) {
	out := make([]map[string]json.RawMessage, 0, len(entries))
	for _, e := range entries {
		raw, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, err
		}
		if _, known := e.TimeoutsCounted(); known {
			obj["timeouts_known"] = json.RawMessage("true")
		} else {
			obj["timeouts_known"] = json.RawMessage("false")
			delete(obj, "timeouts")
		}
		delete(obj, "timeouts_folded")
		if len(fields) > 0 {
			maps.DeleteFunc(obj, func(key string, _ json.RawMessage) bool { return !slices.Contains(fields, key) })
		}
		out = append(out, obj)
	}
	return out, nil
}

// restoreRun puts a pruned journal back in the listing.
//
// Refused while the run has a checkpoint: `gauntlet resume` can still
// continue it, and the listing would show as finished what resume then goes
// on with. Finishing the resumed run drops the checkpoint.
func restoreRun(out io.Writer, pal report.Palette, runID string, asJSON bool) int {
	if path, err := checkpointPath(runID); err == nil {
		if _, err := os.Stat(path); err == nil {
			return failExit("conflict", fmt.Sprintf("run %s has a checkpoint (%s): resume it or let it finish before restoring it to the listing", runID, path))
		}
	}
	if err := journal.Restore(runID); err != nil {
		switch {
		case errors.Is(err, journal.ErrNotPruned):
			return failExit("not_found", err.Error())
		case errors.Is(err, journal.ErrAlreadyListed):
			return failExit("conflict", err.Error())
		case errors.Is(err, journal.ErrInvalidRunID):
			return failExit("usage", err.Error())
		default:
			return failExit("failed", fmt.Sprintf("cannot restore run %s: %v", runID, err))
		}
	}
	if asJSON {
		if err := writeIndentedJSON(out, struct {
			Restored string `json:"restored"`
		}{runID}); err != nil {
			return failExit("failed", fmt.Sprintf("cannot write the restore result: %v", err))
		}
		return exitOK
	}
	if _, err := fmt.Fprintf(out, "Restored %s; %s\n", runID,
		pal.Dim("gauntlet show "+runID)); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the restore result: %v", err))
	}
	return exitOK
}

// runsColumn is one column of the listing, as wide as its widest cell: a run
// id ends in the pid in unpadded hex, so a fixed width misplaced every
// column after RUN. Numbers are right-aligned.
type runsColumn struct {
	head  string
	right bool
	cells []string
	ws    []int // each cell's terminal width, measured once
	w     int   // the widest of head and cells
}

func (c *runsColumn) measure() {
	c.w = report.Cells(c.head)
	c.ws = make([]int, len(c.cells))
	for i, cell := range c.cells {
		c.ws[i] = report.Cells(cell)
		c.w = max(c.w, c.ws[i])
	}
}

// pad pads text, which prints measured cells wide, to the column.
func (c runsColumn) pad(text string, measured int) string {
	gap := strings.Repeat(" ", c.w-measured)
	if c.right {
		return gap + text
	}
	return text + gap
}

// field is one padded cell. FAILED is coloured after the padding: fmt counts
// a colour escape as width.
func (c runsColumn) field(row int, pal report.Palette) string {
	padded := c.pad(c.cells[row], c.ws[row])
	if c.head == "FAILED" && c.cells[row] != "0" {
		return pal.Red(padded)
	}
	return padded
}

func (c runsColumn) headField() string { return c.pad(c.head, report.Cells(c.head)) }

// runsColumns is the whole table, columns in print order.
type runsColumns []runsColumn

// newRunsColumns lays the runs out into cells, one slice per column.
func newRunsColumns(entries []journal.Summary) runsColumns {
	cols := runsColumns{
		{head: "RUN"},
		{head: "STARTED"},
		{head: "DURATION", right: true},
		{head: "LOOPS", right: true},
		{head: "OK", right: true},
		{head: "FAILED", right: true},
		{head: "TOKENS", right: true},
		{head: "LINES", right: true},
		{head: "DIRS"},
	}
	for i := range cols {
		cols[i].cells = make([]string, 0, len(entries))
	}
	loc := time.Local
	for _, e := range entries {
		dur := "n/a"
		if d, ok := e.Duration(); ok {
			dur = humanize.Duration(d)
		}
		// The reviewed tree picks these names, and an escape sequence in one
		// would repaint or hide the row. ValidRunID keeps RUN safe.
		dirs := mapSlice(e.Dirs, func(d string) string { return normalize.Sanitize(filepath.Base(d)) })
		// A row from before timeouts were counted has them inside Failed
		// already.
		timeouts, _ := e.TimeoutsCounted()
		// Saturating: a hand-written or newer row can hold counts near
		// MaxInt, and a wrapped sum prints negative.
		bad := e.Failed
		for _, n := range [...]int{timeouts, e.Conflicts, e.Other} {
			runner.AddSaturating(&bad, n)
		}
		// A run that reported no tokens says so, rather than showing zero.
		tokens := "n/a"
		if e.Tokens > 0 {
			tokens = humanize.Count(e.Tokens)
		}
		lines := fmt.Sprintf("+%d/-%d", e.Ins, e.Del)
		if !e.LinesMeasured {
			// No git, or no attribution among concurrent reviews: +0/-0
			// would claim that nothing changed.
			lines = "n/a"
		}
		started := "n/a"
		if !e.Start.IsZero() {
			started = startCell(e.Start, loc)
		}
		for i, v := range [...]string{
			e.RunID, started, dur, strconv.Itoa(e.Loops), strconv.Itoa(e.OK),
			strconv.Itoa(bad), tokens, lines, strings.Join(dirs, ","),
		} {
			cols[i].cells = append(cols[i].cells, v)
		}
	}
	for i := range cols {
		cols[i].measure()
	}
	return cols
}

// runsGap is the space between two columns: two, so the eye separates values
// it might otherwise read as one.
const runsGap = "  "

func (cs runsColumns) joinLine(cell func(int) string) string {
	var b strings.Builder
	for i := range cs {
		if i > 0 {
			b.WriteString(runsGap)
		}
		b.WriteString(cell(i))
	}
	// The last column's padding, and the gap before an empty last cell.
	return strings.TrimRight(b.String(), " ")
}

func (cs runsColumns) header() string {
	return cs.joinLine(func(i int) string { return cs[i].headField() })
}

func (cs runsColumns) row(i int, pal report.Palette) string {
	return cs.joinLine(func(j int) string { return cs[j].field(i, pal) })
}

// startCell renders a run's start as local wall clock with the zone offset.
// Without the offset, two runs an hour apart at a fall-back print the same
// STARTED: in Europe/Warsaw on 2026-10-25, 00:30 and 01:30 UTC are both
// 02:30:00.
func startCell(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("2006-01-02 15:04:05-0700")
}

// showTime renders a journal timestamp as local wall clock and its offset.
// UnmarshalText is the exact inverse of how encoding/json wrote it;
// Parse(RFC3339Nano) is not.
func showTime(s string) string {
	return showTimeBytes([]byte(s))
}

func appendShowTime(dst, b []byte) []byte {
	var t time.Time
	if err := t.UnmarshalText(b); err != nil || t.IsZero() {
		return dst
	}
	return humanize.AppendClock(dst, t)
}

func showTimeBytes(b []byte) string {
	var buf [16]byte
	return string(appendShowTime(buf[:0], b))
}

// showRedact is how cmdShow redacts the strings in a member of a replayed event,
// by the member's quoted name. dir names the account, and a directory can be
// named like an address or a URL. Older and hand-written journals hold the
// agents and the control changes raw.
var showRedact = map[string]func(string) string{
	`"dir"`:     redactJournalEntry,
	`"text"`:    redactJournalEntry,
	`"agent"`:   redactJournalEntry,
	`"agents"`:  redactJournalEntry,
	`"url"`:     redactJournalEntry,
	`"branch"`:  redactJournalEntry,
	`"base"`:    redactJournalEntry,
	`"review"`:  redactJournalEntry,
	`"control"`: redactControlText,
}

// redactJSON applies redact to every string value in v.
func redactJSON(v jsontext.Value, redact func(string) string, scratch *[]byte) jsontext.Value {
	if v.Kind() == '"' {
		b := jsonStringBytesInto(scratch, v)
		s := unsafe.String(unsafe.SliceData(b), len(b))
		if clean := redact(s); clean != s {
			v, _ = json.Marshal(clean) // a string always marshals
		}
		return v
	}
	var out bytes.Buffer
	enc := jsontext.NewEncoder(&out, jsontext.AllowDuplicateNames(true), jsontext.EscapeForHTML(true), jsontext.EscapeForJS(true))
	dec := jsontext.NewDecoder(bytes.NewReader(v), jsontext.AllowDuplicateNames(true))
	for tok, err := dec.ReadToken(); err == nil; tok, err = dec.ReadToken() {
		in, at := dec.StackIndex(dec.StackDepth())
		if isName := in == '{' && at%2 == 1; tok.Kind() == '"' && !isName {
			tok = jsontext.String(redact(tok.String()))
		}
		_ = enc.WriteToken(tok) // a copy of valid JSON is valid
	}
	return bytes.TrimSpace(out.Bytes())
}

// jsonStringBytesInto decodes v into *dst when v contains escapes, returning
// a slice of v directly when it does not, or nil when v is not a string.
func jsonStringBytesInto(dst *[]byte, v jsontext.Value) []byte {
	if v.Kind() != '"' {
		return nil
	}
	if bytes.IndexByte(v, '\\') < 0 {
		return v[1 : len(v)-1]
	}
	s, _ := jsontext.AppendUnquote((*dst)[:0], v)
	*dst = s
	return s
}

const showKindPad = "             "

// cmdShow replays one run's journal: a timestamp, the event kind, and the
// remaining fields, or with JSON one object per event. The encoder's HTML
// escaping stays on, since it quotes directory names bound for a terminal.
func cmdShow(out io.Writer, runID string, asJSON bool) int {
	// One event in memory at a time: a long run's journal can be far larger
	// than the screen it is being replayed onto.
	bw := bufio.NewWriter(out)
	var werr error
	events := 0
	var src bytes.Reader
	var dec jsontext.Decoder
	var line []byte
	var unescBuf []byte
	var kindBuf []byte
	var tsBuf [32]byte
	err := journal.Events(runID, func(event jsontext.Value) {
		if werr != nil {
			return
		}
		events++
		src.Reset(event)
		dec.Reset(&src, jsontext.AllowDuplicateNames(true))
		_, _ = dec.ReadToken()
		line = append(line[:0], '{')
		ts := tsBuf[:0]
		var kind string
		for dec.PeekKind() == '"' {
			start := len(line)
			if start > len("{") {
				line = append(line, ',')
			}
			name, _ := dec.ReadValue()
			line = append(append(line, name...), ':')
			switch {
			case !asJSON && string(name) == `"ts"`:
				value, _ := dec.ReadValue()
				ts = appendShowTime(ts[:0], jsonStringBytesInto(&unescBuf, value))
				line = line[:start]
			case !asJSON && string(name) == `"ev"`:
				value, _ := dec.ReadValue()
				b := jsonStringBytesInto(&kindBuf, value)
				if len(b) > 0 && (len(kindBuf) == 0 || &b[0] != &kindBuf[0]) {
					kindBuf = append(kindBuf[:0], b...)
					b = kindBuf
				}
				kind, line = normalize.Sanitize(unsafe.String(unsafe.SliceData(b), len(b))), line[:start]
			default:
				redact := showRedact[string(name)]
				value, _ := dec.ReadValue()
				if redact != nil {
					value = redactJSON(value, redact, &unescBuf)
				}
				line = append(line, value...)
			}
		}
		line = append(line, '}')
		// Event text can quote a hostile repository, and JSON escapes control
		// bytes but not bidi overrides or other formatting characters.
		safe := normalize.Sanitize(unsafe.String(unsafe.SliceData(line), len(line)))
		if asJSON {
			_, werr = bw.WriteString(safe)
			if werr == nil {
				werr = bw.WriteByte('\n')
			}
		} else {
			if _, werr = bw.Write(ts); werr == nil {
				_, werr = bw.WriteString("  ")
			}
			if werr == nil {
				_, werr = bw.WriteString(kind)
			}
			if werr == nil {
				if pad := len(showKindPad) - utf8.RuneCountInString(kind); pad > 0 {
					_, werr = bw.WriteString(showKindPad[:pad])
				}
			}
			if werr == nil {
				werr = bw.WriteByte(' ')
			}
			if werr == nil {
				_, werr = bw.WriteString(safe)
			}
			if werr == nil {
				werr = bw.WriteByte('\n')
			}
		}
	})
	if flushErr := bw.Flush(); err == nil && werr == nil && flushErr != nil {
		werr = flushErr
	}
	if err == nil && werr != nil {
		err = fmt.Errorf("cannot write the journal: %w", werr)
	}
	if err != nil {
		// An id outside the safe charset never named a run: usage, as resume
		// and restore answer. A valid one that names nothing is not_found,
		// and both exit 2. A journal that cannot be read is a general
		// failure.
		if !journal.ValidRunID(runID) {
			return failExit("usage", fmt.Sprintf("invalid run id: %q", runID))
		}
		if errors.Is(err, journal.ErrNoJournal) {
			// The listing names a pruned run only in its quarantine note.
			if journal.Pruned(runID) {
				return failExit("not_found", fmt.Sprintf("%v (restore it with: gauntlet runs --restore %s)", err, runID))
			}
			return failExit("not_found", fmt.Sprintf("%v (see: gauntlet runs)", err))
		}
		return failExit("failed", err.Error())
	}
	// Such a run has a journal, so it is not a miss, and silence would read
	// as a replay. Both formats fail, with the note on stderr.
	if events == 0 {
		return failExit("failed", fmt.Sprintf("run %s has recorded no events: its first review is still running, or it was cut off before that ended", runID))
	}
	return exitOK
}
