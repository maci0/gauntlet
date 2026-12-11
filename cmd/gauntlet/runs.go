// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runx"
)

// cmdRuns lists recent runs from the state root's index.jsonl, with a page
// offset and a field projection. A run id restores a pruned run instead of
// listing.
func cmdRuns(out io.Writer, pal report.Palette, limit, offset int, fields []string, restore string, asJSON bool) (code int) {
	if restore != "" {
		return restoreRun(out, pal, restore, asJSON)
	}
	// The first read sizes the page. Recent rebuilds a missing index while it
	// reads, so the history a restore compares is a second read, after that
	// rebuild. A journal cut mid-line is on the second read, and a listing
	// that cannot tell a whole archive from a short one is the answer a
	// restore cannot be checked against. The JSON form has always counted it;
	// the table reads the same number so the two views cannot disagree about
	// whether the history is complete.
	st, stErr := journal.Inspect()
	if stErr != nil {
		return failExit("failed", fmt.Sprintf("cannot read the run history: %v", stErr))
	}
	entries, total, listErr := pageRuns(limit, offset, st)
	if again, err := journal.Inspect(); err != nil {
		listErr = errors.Join(listErr, err)
	} else {
		st = again
	}
	short := errors.Join(listErr, truncatedError(st.Truncated))
	if short != nil {
		msg := fmt.Sprintf("run listing is incomplete: %v", short)
		fmt.Fprintln(os.Stderr, msg)
		noteExit("failed", msg, "")
	}
	if asJSON {
		if code := writeRunsJSON(out, entries, st, offset, limit, total, fields); code != 0 {
			if short != nil {
				// The envelope is the last stderr line, so it names the
				// write failure that ends the run, not the shortfall
				// noted above it. Both prose lines stay.
				if m := lastFailExit(); m != "" {
					replaceExit("failed", m, "")
				}
			}
			return code
		}
		return exitCodeFor(short)
	}
	// One resolution for every path this listing prints: journal.Home()
	// resolves the state root per call, and the table names it in up to
	// three places.
	home := journal.Home()
	bw := bufio.NewWriter(out)
	w := report.ErrWriter{Out: bw}
	defer func() {
		if err := bw.Flush(); w.Err == nil && err != nil {
			w.Err = err
		}
		if w.Err != nil {
			msg := fmt.Sprintf("cannot write the run listing: %v", w.Err)
			fmt.Fprintln(os.Stderr, msg)
			replaceExit("failed", msg, "")
			code = exitFail
		}
	}()
	if len(entries) == 0 {
		if offset > 0 {
			w.Printf("No runs in this page.\n")
		} else {
			w.Printf("No runs recorded yet under %s\n", normalize.RedactHome(home))
		}
	} else {
		cols := newRunsColumns(entries)
		w.Println(cols.header())
		// The column's name overstates what it counts; say so once, right where
		// it first appears, or a run whose only trouble was a conflict reads as clean.
		// It has to name every bucket, including the one that catches a terminal
		// status a newer journal wrote and this build cannot read.
		w.Println(pal.Dim("FAILED counts failures, timeouts, merge conflicts, and statuses this build does not recognize"))
		for i := range entries {
			w.Println(cols.row(i, pal))
		}
	}
	// Where the journals live is a fact about this machine, not a row of the
	// table, so it goes to stderr. The legend above stays on stdout: it heads
	// the table and a consumer skipping two lines knows where the rows start.
	// Without this the last line of `gauntlet runs | tail -1` was a path.
	//
	// Shortened, like every other path this command prints and like the two
	// the JSON form carries (see writeRunsJSON): a listing is a transcript
	// people paste into an issue or a chat, and a resolved path under
	// /Users/<account> names the operator in every copy of it. "~" is the
	// spelling the operator reads, and the one a shell expands for them.
	fmt.Fprintf(os.Stderr, "\nJournals: %s\n", normalize.RedactHome(filepath.Join(home, "runs")))
	// A prune is unattended, so the runs it moved out of the listing are
	// named where the user reads the listing: a dropped run is recoverable
	// only by someone who knows it is still on disk. The bound keeps a
	// large quarantine from printing two hundred ids. An empty listing says
	// it too, since an index that has been pruned to nothing is exactly the
	// case where the quarantine is the only place the history is.
	held, err := journal.Quarantined()
	if err != nil {
		// The JSON form reports this, so the table does too: a pruned list that
		// could not be read would otherwise read as a claim that nothing is
		// recoverable.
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
	// A journal cut mid-line is a silent loss the table cannot show: the run
	// still lists, and its counts look whole, because the half-line every
	// reader drops is the only evidence its tail is gone. The listing is where
	// an operator checks a restored tree against what it remembers, so the
	// shortfall is named there and reflected in the exit code beside the rows
	// that did read.
	if st.Truncated > 0 {
		w.Printf("%s\n", pal.Yellow(fmt.Sprintf(
			"%s end mid-line: the last events are missing, so those runs list as shorter than they were",
			humanize.Plural(st.Truncated, "journal ends", "journals end"))))
	}
	return exitCodeFor(short)
}

// truncatedError reports a mid-line journal as a listing shortfall, so the exit
// code says the answer is incomplete the same way it does for a journal that
// could not be read. Zero cut journals is not a shortfall.
func truncatedError(n int) error {
	if n <= 0 {
		return nil
	}
	return fmt.Errorf("%s end mid-line: the last events are missing",
		humanize.Plural(n, "journal ends", "journals end"))
}

// exitCodeFor turns a listing that came back short into a failing exit. The
// rows that did read are still printed: a listing that names what it missed
// beats no listing, and a script reading the exit code still learns the answer
// is not the whole answer.
func exitCodeFor(err error) int {
	if err != nil {
		return exitFail
	}
	return exitOK
}

// listedQuarantined is how many pruned run ids a listing names before it
// counts the rest.
const listedQuarantined = 5

// pageRuns returns one page of the newest runs. Offset 0 reads the newest
// limit, which is the listing this command has always printed. A later page
// reads only the rows it needs, and never more than the tree holds. total is
// the journal count when the tree has journals, and the index row count
// otherwise. An offset past that end is an empty page. Recent still runs,
// and its row is discarded, so a missing index is rebuilt before the history
// read the same way a page that returns rows rebuilds it. total stays the
// count from before that rebuild.
func pageRuns(limit, offset int, st journal.Status) (entries []journal.Summary, total int, err error) {
	// The flag contract (limit >= 1, offset >= 0, offset+limit fits) is
	// enforced upstream, but this arithmetic does not trust it: a negative
	// offset sends Recent(limit) and then reports len < total-offset with
	// the inflated remainder, so a complete first page reads truncated; a
	// negative limit panics on entries[:limit]; a negative total takes the
	// past-the-end branch for every page. Clamp to the valid domain here so
	// total-offset stays a real remainder in [0, total].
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
		// Saturate instead of offset+limit: a caller bypassing flag
		// validation (the offset guard lives in flags.go, out of scope
		// here) with offset near MaxInt wraps the sum negative, and
		// min(wrapped, total) then asks Recent for a negative count.
		// total-offset cannot overflow: offset < total just held, so the
		// difference is in (0, total].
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
	// The limit trims at offset 0 too: Recent is asked for n, and a journal
	// count read before an index rebuild can leave Recent returning more
	// rows than the page holds.
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, total, err
}

// runsJSON is what `gauntlet runs --json` prints. The table is for a person:
// fixed columns, a legend line above them, and a dim note whose width follows
// the terminal. A script wants the same facts under stable names and nothing
// else on the stream it parses, so the legend, the column layout, and the
// humanized durations stay behind, and every count is the number the run
// recorded. The runs are the index rows as journaled, so a field a future
// journal adds reaches the consumer without a flag change. The two state paths
// are the exception to "as journaled": they are not run data, and they carry
// the home directory shortened to "~" (see writeRunsJSON).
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

// historyJSON is what the state tree holds behind those rows: the journals the
// index is derived from, the rows the index could answer with, the runs the two
// copies tell apart, how many pruned journals are still restorable, and how
// many journals were cut short mid-line. It is
// what `gauntlet doctor` prints on its Run history line, carried here because
// a restore is checked against the tree rather than against the exit code of the
// run that wrote it, and doctor's exit code is about the agent inventory.
//
// Agents is the last member the documented archive carries, and it is here
// because every other one is counted: a tree restored without it runs, lists
// its history, and reads as whole, but the custom agent definitions it held are
// gone and the next run silently reviews with the built-in agents instead. It
// is a count rather than a path because the document is the one an archive job
// carries off the machine, and a resolved path under /home names the operator
// in every copy. Zero is the ordinary answer and is what a fresh install
// reports: nothing about the shape of this object is a finding on its own.
type historyJSON struct {
	Journals  int `json:"journals"`
	Rows      int `json:"rows"`
	Disagreed int `json:"disagreed"`
	Pruned    int `json:"pruned"`
	Truncated int `json:"truncated"`
	Agents    int `json:"agents"`
}

// writeRunsJSON prints the index for a consumer, and prints nothing else: the
// paths a human is told about on stderr are in the object, so a redirected
// stdout holds one document and a pipe is never split by a note. An empty
// listing is an empty array, never a null and never a message on the stream a
// caller is parsing.
//
// st is the tree after the listing rebuilt a missing index. total was sized
// from the read before that rebuild, so a page already taken is not resized.
// The counts here and the table's warning are that second read.
func writeRunsJSON(out io.Writer, entries []journal.Summary, st journal.Status, offset, limit, total int, fields []string) int {
	// A failed read is not reported as an empty quarantine: a pruned list that
	// could not be read would read as a claim that nothing is recoverable.
	pruned, err := journal.Quarantined()
	if err != nil {
		return failExit("failed", fmt.Sprintf("cannot read the pruned run list: %v", err))
	}
	if pruned == nil {
		pruned = []string{}
	}
	if entries == nil {
		entries = []journal.Summary{}
	}
	// The two state paths name where this install keeps its tree, which is a
	// fact about the machine and not about any run, so nothing matches on them
	// and no consumer needs the account to use them. The home directory is
	// shortened for the same reason the journal's free text is: this document is
	// the one an archive job or a script carries off the machine, and a resolved
	// path under /home/<account> names the operator in every copy. "~" is the
	// spelling the operator recognizes and can expand. A row's own paths are
	// shortened the same way (see redactSummaryPaths): the index keeps them
	// resolved because the listing and the history matcher resolve against
	// them, and nothing here does.
	//
	// The definitions file is read from the tree this document reports on, not
	// from this process's own state root, and it is counted rather than
	// named: the count is what a restore compares across two trees without
	// carrying a resolved path off the machine. A file that cannot be parsed
	// is an error rather than a zero, because a corrupt definitions file is
	// not a tree that had no agents, it is an archive whose copy of them
	// cannot be read, and the two need opposite responses.
	// One resolution for the three paths this document carries (see the
	// table form in cmdRuns).
	home := journal.Home()
	definitions, defErr := agent.DefinitionsOnDisk(filepath.Join(home, "agents.json"))
	if defErr != nil {
		return failExit("failed", fmt.Sprintf("cannot read the agent definitions: %v", defErr))
	}
	rows := redactSummaryPaths(entries)
	records, rerr := presentSummaries(rows, fields)
	if rerr != nil {
		return failExit("failed", fmt.Sprintf("cannot write the run listing: %v", rerr))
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
		},
		Items:  records,
		Total:  total,
		Offset: offset,
		Limit:  limit,
		// offset+len(entries) can wrap when offset is near MaxInt (see
		// pageRuns), reading as a fresh page that is not truncated. The
		// remainder is clamped the same way pageRuns clamps its inputs, so
		// a negative offset cannot inflate it past the rows that exist.
		Truncated: len(entries) < max(total-max(offset, 0), 0),
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the run listing: %v", err))
	}
	return exitOK
}

// redactSummaryPaths returns entries with the home directory shortened in the
// two path fields a row carries: where its journal sits, and the directories
// the run reviewed. Both are resolved paths under the operator's account in
// every case where the tree lives in their home, and this document is the copy
// that leaves the machine, so a resolved one puts the account name in every
// archive and every dashboard payload that keeps it.
//
// The index rows themselves stay resolved, because the listing and the history
// matcher resolve a path the person typed against them. Only the rendered copy
// is shortened, and only where there is an account to take out: a
// GAUNTLET_HOME outside the home directory, or a reviewed tree on another
// mount, has no account in it and comes out whole.
func redactSummaryPaths(entries []journal.Summary) []journal.Summary {
	out := make([]journal.Summary, len(entries))
	for i, e := range entries {
		e.Path = normalize.RedactHome(e.Path)
		if e.Dirs != nil {
			dirs := make([]string, len(e.Dirs))
			for j, d := range e.Dirs {
				dirs[j] = normalize.RedactHome(d)
			}
			e.Dirs = dirs
		}
		// Agents is tool:model@effort: a model id can carry a home
		// path or an address, and an index row written before the
		// write-side pass, or rebuilt from a journal, carries it raw.
		// The rendered copy is redacted here; the row on disk that
		// writeSummary writes passes the same redaction first.
		if e.Agents != nil {
			agents := make([]string, len(e.Agents))
			for j, a := range e.Agents {
				agents[j] = redactJournalText(runx.RedactSecrets(a))
			}
			e.Agents = agents
		}
		out[i] = e
	}
	return out
}

// projectSummaries keeps the named keys of each rendered row, in place of a
// second pass: presentSummaries applies it while it still holds each row, so
// a projection builds no kept-map copy and pays no second marshal. presentSummaries
// has already marshaled, which is what preserves omitempty: a requested field
// the row left out stays absent, and the keys are the ones a consumer of the
// unprojected document already reads. Filtering the raw keys here reuses the
// bytes presentSummaries decoded, so a projection pays no second marshal.
func projectSummaries(obj map[string]json.RawMessage, want map[string]bool) map[string]json.RawMessage {
	if len(want) == 0 {
		return obj
	}
	for k := range obj {
		if !want[k] {
			delete(obj, k)
		}
	}
	return obj
}

// presentSummaries renders index rows for a consumer. The row's own encoding
// cannot say whether its timeout count is known: json drops a false bool, so a
// row written before the field existed and a row this build wrote with no
// timeouts encode the same, and a consumer that subtracted them would read a
// deadline as an agent failure. timeouts_known says which of the two it is,
// and a folded row drops its timeouts key so the zero is not read as a count.
// The marker stays off this document because the index is what a later listing
// re-reads, and writing the rendered row back would make every old row claim
// the split.
//
// Rows decode to raw-message maps, not any-maps: the values are re-marshaled
// verbatim by the document encoder below, and decoding every number and
// string into an interface (the any form) boxed each one only to marshal it
// back — the listing's whole cost at a long --limit.
func presentSummaries(entries []journal.Summary, fields ...[]string) ([]map[string]json.RawMessage, error) {
	// A projection's want-set is built once for the page, not per row: each
	// row then deletes its unrequested keys in place instead of copying the
	// whole rendered map into a second allocation that is thrown away.
	var want map[string]bool
	if len(fields) > 0 && len(fields[0]) > 0 {
		want = make(map[string]bool, len(fields[0]))
		for _, f := range fields[0] {
			want[f] = true
		}
	}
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
		out = append(out, projectSummaries(obj, want))
	}
	return out, nil
}

// restoreRun puts a pruned journal back in the listing and says so plainly:
// a restore that failed has to read as a failure, not as a listing.
func restoreRun(out io.Writer, pal report.Palette, runID string, asJSON bool) int {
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
		// The same one fact a line said, under a name. The hint the human form
		// appends is already in every consumer's error path, and here it would
		// be a second string to parse.
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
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

// runsColumn is one column of the listing. A number is right-aligned and a
// name is not, and every column is as wide as its widest cell, not a width
// chosen when the flag was written: a run id is a 16-character stamp, a dash,
// and the pid in unpadded hex, so it is 18 characters at the shortest (pid 1)
// and grows with the pid from there, and a fixed width that lined up the
// header on the first shoved every column after RUN sideways on a longer one.
type runsColumn struct {
	head  string
	right bool
	cells []string
	// ws is each cell's measured terminal width, head first, parallel to
	// cells. Measuring per row made the listing quadratic in --limit:
	// every cell of every column was walked through a grapheme count once
	// for the header, again for each of the rows, and again when padding
	// re-measured it. Padding now reads the width measure() already took.
	ws []int
	// w is what the column prints at, the widest width in ws.
	w      int
	hw     int
	failed bool
}

func (c *runsColumn) measure() {
	c.hw = report.Cells(c.head)
	c.w = c.hw
	c.ws = make([]int, len(c.cells))
	for i, cell := range c.cells {
		c.ws[i] = report.Cells(cell)
		c.w = max(c.w, c.ws[i])
	}
	c.failed = c.head == "FAILED"
}

// field pads one cell to the column. The FAILED column is coloured, so it
// pads the number before the escape codes go on: fmt counts a colour escape
// as width, and a padded coloured cell shoves every later column off its
// header. When width is this column's measured width, padding reuses the
// per-cell width measure() already took instead of re-running Cells(cell)
// inside PadCells; any other width falls back to PadCells verbatim.
func (c runsColumn) field(row int, width int, pal report.Palette) string {
	cell := c.cells[row]
	padded := cell
	if width == c.w && row >= 0 && row < len(c.ws) && c.ws[row] <= width {
		gap := width - c.ws[row]
		if c.right {
			if gap > 0 {
				padded = strings.Repeat(" ", gap) + cell
			}
		} else if gap > 0 {
			padded = cell + strings.Repeat(" ", gap)
		}
	} else if c.right {
		padded = report.PadCellsLeft(cell, width)
	} else {
		padded = report.PadCells(cell, width)
	}
	if (c.failed || c.head == "FAILED") && strings.TrimSpace(padded) != "0" {
		return pal.Red(padded)
	}
	return padded
}

func (c runsColumn) headField(width int) string {
	if width == c.w && c.hw <= width {
		gap := width - c.hw
		if c.right {
			if gap > 0 {
				return strings.Repeat(" ", gap) + c.head
			}
			return c.head
		}
		if gap > 0 {
			return c.head + strings.Repeat(" ", gap)
		}
		return c.head
	}
	if c.right {
		return report.PadCellsLeft(c.head, width)
	}
	return report.PadCells(c.head, width)
}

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
	for _, e := range entries {
		dur := "n/a"
		if d, ok := e.Duration(); ok {
			dur = humanize.Duration(d)
		}
		// The reviewed tree picks these directory names, and the listing
		// writes them straight to a terminal: a name holding an escape
		// sequence or a control character would otherwise repaint, beep, or
		// hide part of the row. RUN needs no such care because ValidRunID
		// admits only a safe charset.
		dirs := make([]string, 0, len(e.Dirs))
		for _, d := range e.Dirs {
			dirs = append(dirs, normalize.Sanitize(filepath.Base(d)))
		}
		// TimeoutsCounted, not e.Timeouts: a folded (pre-field) row
		// already counted its deadlines inside Failed and its
		// Timeouts number is unrecoverable, so adding it would
		// count those reviews twice in FAILED.
		timeouts, _ := e.TimeoutsCounted()
		// Saturate like the stats folds that wrote these counts: a row
		// read from a journal/index a hand-written or newer build left
		// can carry near-MaxInt buckets, and a plain sum wraps negative,
		// printing a failed run as a negative FAILED count beside its
		// own OK column.
		bad := saturatingAdd(e.Failed, timeouts)
		bad = saturatingAdd(bad, e.Conflicts)
		bad = saturatingAdd(bad, e.Other)
		// A run that reported no tokens says so, rather than showing zero.
		tokens := "n/a"
		if e.Tokens > 0 {
			tokens = humanize.Count(e.Tokens)
		}
		lines := fmt.Sprintf("+%d/-%d", e.Ins, e.Del)
		if !e.LinesMeasured {
			// Git was missing, or concurrent reviews made attribution
			// impossible. An unmeasured run is not a run that changed
			// nothing, and +0/-0 says it was.
			lines = "n/a"
		}
		started := "n/a"
		if !e.Start.IsZero() {
			started = startCell(e.Start, time.Local)
		}
		for i, cell := range []string{
			e.RunID, started, dur,
			strconv.Itoa(e.Loops), strconv.Itoa(e.OK), strconv.Itoa(bad),
			tokens, lines, strings.Join(dirs, ","),
		} {
			cols[i].cells = append(cols[i].cells, cell)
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

func (cs runsColumns) header() string {
	out := make([]string, 0, len(cs))
	for i := range cs {
		out = append(out, cs[i].headField(cs[i].w))
	}
	return trimRunsGap(out)
}

func (cs runsColumns) row(i int, pal report.Palette) string {
	out := make([]string, 0, len(cs))
	for j := range cs {
		out = append(out, cs[j].field(i, cs[j].w, pal))
	}
	return trimRunsGap(out)
}

// trimRunsGap drops the padding the last column carries, so a line is not
// padded out to the width of the column below it.
func trimRunsGap(cells []string) string {
	if len(cells) == 0 {
		return ""
	}
	// The last column's padding is the only trailing space a joined line can
	// carry: inner columns are padded to a width their content fills at
	// least one cell of in the widest row, and a separator follows. Trimming
	// that one cell first lets the common case (its content reaches the
	// column width, or the column is the widest itself) join straight to the
	// result with no TrimRight scan of the whole line.
	last := strings.TrimRight(cells[len(cells)-1], " ")
	if last == cells[len(cells)-1] {
		return strings.Join(cells, runsGap)
	}
	if len(cells) == 1 {
		return last
	}
	out := make([]string, len(cells))
	copy(out, cells)
	out[len(out)-1] = last
	return strings.Join(out, runsGap)
}

// startCell renders a run's start for the listing: local wall clock with the
// zone offset, the same fields humanize.Clock carries for a log line.
//
// The offset is not decoration here either. Local wall clock names one instant
// per day unambiguously, so on each fall-back the listing prints two runs an
// hour apart under the same STARTED: in Europe/Warsaw on 2026-10-25 a run at
// 00:30 UTC and one at 01:30 UTC are both 02:30:00 locally, and the listing
// could not say which ran first. A run start is an instant, and the id beside
// it names the zone the offset came from.
func startCell(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("2006-01-02 15:04:05-0700")
}

// showTime renders a journal timestamp as local wall clock and its offset.
// UnmarshalText is the inverse of encoding/json's time.Time marshal, so a Z
// stamp, an offset, and a fractional second all round-trip; Parse(RFC3339Nano)
// is close but not that inverse, and a stamp the encoder wrote must replay.
func showTime(s string) string {
	var t time.Time
	if err := t.UnmarshalText([]byte(s)); err != nil || t.IsZero() {
		return ""
	}
	return humanize.Clock(t)
}

// cmdShow replays one run's journal. Text mode is a timestamp, the event
// kind, and the remaining fields. JSON mode is one object per event,
// including ts and ev. The encoder keeps HTML escaping on: a journaled
// directory name reaches a terminal through this line, and the encoder is
// what quotes it.
func cmdShow(out io.Writer, runID string, asJSON bool) int {
	// One event in memory at a time: a long run's journal can be far larger
	// than the screen it is being replayed onto.
	bw := bufio.NewWriter(out)
	var werr error
	events := 0
	err := journal.Events(runID, func(ev map[string]any) {
		if werr != nil {
			return
		}
		events++
		// The event carries the reviewed tree's absolute path because the run
		// matches its own locks and index rows against it. A replay is a copy
		// people paste into an issue or a chat, and a resolved path under
		// /home/<account> names the operator in every one of them, so the
		// rendered line says "~" where the field on disk stays resolved.
		if dir, ok := ev["dir"].(string); ok {
			ev["dir"] = normalize.RedactHome(dir)
		}
		for _, k := range []string{"text", "agent", "url", "branch", "base"} {
			if s, ok := ev[k].(string); ok {
				ev[k] = redactJournalText(runx.RedactSecrets(s))
			}
		}
		// A journal written before the write-side pass covered the run
		// list, or by hand, carries it unredacted: redact it here too,
		// or a replay pastes the home path or address back in.
		if agents, ok := ev["agents"].([]any); ok {
			for i, a := range agents {
				if s, ok := a.(string); ok {
					agents[i] = redactJournalText(runx.RedactSecrets(s))
				}
			}
		}
		if asJSON {
			rest, merr := json.Marshal(ev)
			if merr != nil {
				werr = merr
				return
			}
			// json.Marshal escapes controls. Sanitize strips bidi and the
			// other formatting characters the encoder leaves in place, and a
			// compact JSON line has no tab for it to widen.
			_, werr = fmt.Fprintln(bw, normalize.Sanitize(string(rest)))
			return
		}
		ts := ""
		if s, ok := ev["ts"].(string); ok {
			ts = showTime(s)
		}
		kind, _ := ev["ev"].(string)
		delete(ev, "ts")
		delete(ev, "ev")
		rest, merr := json.Marshal(ev)
		if merr != nil {
			werr = merr
			return
		}
		// The journal records events verbatim, and event text can carry
		// fragments of a hostile repository (git error output, merge-conflict
		// file names). json.Marshal escapes control bytes but lets bidi
		// overrides and other formatting characters through, and this line
		// goes straight to a terminal: strip them here, where every other
		// display surface already does.
		_, werr = fmt.Fprintf(bw, "%s  %-13s %s\n", ts, kind, normalize.Sanitize(string(rest)))
	})
	if flushErr := bw.Flush(); err == nil && werr == nil && flushErr != nil {
		werr = flushErr
	}
	if err == nil && werr != nil {
		err = fmt.Errorf("cannot write the journal: %w", werr)
	}
	if err != nil {
		// An id that names nothing is a bad argument, like an unknown review
		// name for --show-prompt: exit 2, kind not_found. A journal that
		// exists but cannot be read is a general failure. An id outside the
		// safe charset never named a run at all: usage, the kind resume and
		// restore give the same value, so a script need not learn two spellings
		// for one bad argument.
		if !journal.ValidRunID(runID) {
			return failExit("usage", fmt.Sprintf("invalid run id: %q", runID))
		}
		if errors.Is(err, journal.ErrNoJournal) {
			// A pruned journal is not missing, and sending its reader to
			// gauntlet runs shows the id only under the quarantine note, with
			// the command that brings it back unsaid. Name it instead.
			if journal.Pruned(runID) {
				return failExit("not_found", fmt.Sprintf("%v (restore it with: gauntlet runs --restore %s)", err, runID))
			}
			return failExit("not_found", fmt.Sprintf("%v (see: gauntlet runs)", err))
		}
		return failExit("failed", err.Error())
	}
	// A run that started and recorded nothing has a journal, so this is not a
	// miss, and silence reads as a successful replay of an empty run. It fails
	// in both modes, with the note on stderr and stdout carrying only the
	// replay, so a script sees the same exit whichever format it asked for.
	if events == 0 {
		msg := fmt.Sprintf("run %s recorded no events: it was interrupted before its first event was written", runID)
		return failExit("failed", msg)
	}
	return exitOK
}

// saturatingAdd is a+b clamped to [MinInt, MaxInt]: a journal row's
// buckets are counts, but nothing in the file guarantees they are small,
// and a wrapped sum would print a negative FAILED beside a positive OK.
func saturatingAdd(a, b int) int {
	if b > 0 && a > math.MaxInt-b {
		return math.MaxInt
	}
	if b < 0 && a < math.MinInt-b {
		return math.MinInt
	}
	return a + b
}
