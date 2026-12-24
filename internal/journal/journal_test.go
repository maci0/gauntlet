// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A run id is the key the index dedupes on and the journal file is opened by:
// two runs whose ids match share one event stream, and the second one's ending
// replaces the first one's row. The suffix has to carry the whole pid, since
// two live processes never share one, and truncating it makes a collision a
// question of a wrapped pid rather than of anything at all. The pids here are
// ones no live pair could hold, so the truncation this guards against cannot
// pass by luck.
func TestRunIDKeepsTheWholeProcessID(t *testing.T) {
	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	const stamp = "20260825T131500Z"
	for _, tc := range []struct {
		name string
		pid  int
	}{
		{name: "low", pid: 0x2340},
		{name: "one wrap above low", pid: 0x12340},
		{name: "two wraps above low", pid: 0x22340},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := runIDFor(now, tc.pid)
			if !strings.HasPrefix(id, stamp) {
				t.Fatalf("run id %q does not start with the start instant", id)
			}
			if !strings.HasSuffix(id, fmt.Sprintf("%x", tc.pid)) {
				t.Errorf("run id %q does not carry the whole pid %x", id, tc.pid)
			}
		})
	}
	if a, b := runIDFor(now, 0x2340), runIDFor(now, 0x12340); a == b {
		t.Fatalf("pids differing above bit 16 produced the same run id %q", a)
	}
	// A negative stated pid has no hex form: %x of -1 is "-1", so the id
	// would read "<stamp>--1" and isHexTail would refuse its tail. The clamp
	// reads as pid 0, which orders as the number it is.
	if got := runIDFor(now, -1); got != stamp+"-0" {
		t.Errorf("run id for pid -1 = %q, want %q", got, stamp+"-0")
	}
	if got := runIDFor(now, math.MinInt); got != stamp+"-0" {
		t.Errorf("run id for pid MinInt = %q, want %q", got, stamp+"-0")
	}
}

// The listing, the prune window, and the quarantine window are all ordered by
// run id, whose tail is the pid in unpadded hex. Text puts pid 4096 ("1000")
// below pid 4095 ("fff") of the same second, so the tail is read as a number.
func TestRunIDOrderReadsThePIDAsANumber(t *testing.T) {
	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	early, late := runIDFor(now, 0xfff), runIDFor(now, 0x1000)
	if early <= late {
		t.Fatalf("the text order of %q and %q no longer differs from the pids'", early, late)
	}
	const stamp = "20260825T131500Z-"
	for _, tc := range []struct{ name, older, newer string }{
		{"a wider pid", early, late},
		{"pids of one width", stamp + "1f4", stamp + "1f5"},
		{"capital digits", stamp + "9", stamp + "A"},
		{"a wider pid after a capital", stamp + "F", stamp + "10"},
		{"capital and small digits", stamp + "AB", stamp + "ac"},
		{"leading zeros", stamp + "00f", stamp + "10"},
		{"one pid spelled twice", stamp + "0001", stamp + "1"},
		{"a pid past 64 bits", stamp + strings.Repeat("f", 16), stamp + "1" + strings.Repeat("0", 16)},
		{"a later second", late, runIDFor(now.Add(time.Second), 1)},
		// A hand-named journal has no stamp and orders as text.
		{"a hand-named journal", early, "hand-named-run"},
		// A tail that is not hex is no pid, and comes after every one.
		{"a tail past the pid", early, early + "-zz"},
		{"a tail text puts first", stamp + "a", stamp + "G"},
		{"a digit's neighbors", stamp + "a", stamp + "1.2"},
		{"tails that are no pids", stamp + "G", stamp + "zz"},
	} {
		if got := runIDOrder(tc.older, tc.newer); got >= 0 {
			t.Errorf("%s: %q against %q orders %d, want before", tc.name, tc.older, tc.newer, got)
		}
		if got := runIDOrder(tc.newer, tc.older); got <= 0 {
			t.Errorf("%s: %q against %q orders %d, want after", tc.name, tc.newer, tc.older, got)
		}
	}
	if c := runIDOrder(early, early); c != 0 {
		t.Errorf("an id is not equal to itself: %d", c)
	}
}

// A stamp is one time.Parse accepts, and orders as the time it names.
func TestRunIDStampMatchesTimeParse(t *testing.T) {
	const layout = "20060102T150405Z"
	type parsed struct {
		at    time.Time
		stamp uint64
	}
	var all []parsed
	check := func(s string) {
		t.Helper()
		at, err := time.Parse(layout, s)
		stamp, ok := parseRunIDStamp(s + "-1f4")
		if ok != (err == nil) {
			t.Errorf("parseRunIDStamp(%q) = %t, time.Parse: %v", s, ok, err)
		}
		if ok {
			all = append(all, parsed{at, stamp})
		}
	}
	const base = "20240229T131500Z"
	check(base)
	for i := range base {
		for _, c := range []byte("0123456789/:-TZt \xff") {
			check(base[:i] + string([]byte{c}) + base[i+1:])
		}
	}
	for _, at := range []int{4, 6, 9, 11, 13} { // month, day, hour, minute, second
		for v := range 100 {
			check(fmt.Sprintf("%s%02d%s", base[:at], v, base[at+2:]))
		}
	}
	for _, year := range []string{"0000", "1900", "2000", "2023", "2100"} {
		check(year + base[4:])
	}
	slices.SortFunc(all, func(a, b parsed) int { return a.at.Compare(b.at) })
	for i, p := range all[1:] {
		if prev := all[i]; cmp.Compare(prev.stamp, p.stamp) != prev.at.Compare(p.at) {
			t.Errorf("stamps %d and %d do not order as %v and %v", prev.stamp, p.stamp, prev.at, p.at)
		}
	}
	for _, id := range []string{"", base, base + "-", base + "+1f4"} {
		if _, ok := parseRunIDStamp(id); ok {
			t.Errorf("parseRunIDStamp(%q) took an id with no tail", id)
		}
	}
}

// collect replays runID's journal through Events and returns what it visited,
// for tests that assert on whole streams.
func collect(runID string) (out []map[string]any, err error) {
	err = Events(runID, func(event jsontext.Value) {
		dec := json.NewDecoder(bytes.NewReader(event))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			panic(err) // Events passes on only what decodes
		}
		out = append(out, m)
	})
	return out, err
}

// closedRun files a run that reached Close, so the index names it, and
// returns its run id.
func closedRun(t *testing.T, at time.Time, dir string, args ...string) string {
	t.Helper()
	id := NewRunID(at)
	j, err := Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{
		Dirs: []string{dir}, Start: at, End: at, Args: args,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestFlushRecordsTheLinesItWrote is the crash between a finished review and
// Close. The consumer flushes the journal on every finished review exactly so a
// process killed there keeps the work it finished, and a power cut is that same
// ending: the lines have to be on the platter, not only in the kernel's page
// cache. A flush that wrote and never synced would leave the file readable and
// still lose every event since the last close the moment the machine loses
// power, which is the outcome the flush exists to prevent.
//
// What is pinned is the contract, not the timing: a flush that wrote something
// syncs the file, a flush that wrote nothing does not, and a sync the file
// refuses fails the flush rather than being swallowed. The stand-in reports the
// syncs it was asked for, because whether the kernel recorded the bytes is not
// something a test can observe.
func TestFlushRecordsTheLinesItWrote(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	id := NewRunID(time.Now())
	j, err := Open(id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer j.CloseQuiet()
	// The recording step is counted here rather than trusted: the file reading
	// back only shows the bytes were written, and a flush that never asked the
	// kernel to store them reads back exactly the same until the power goes.
	// The stand-in is this journal's alone, so a test running beside this one
	// still syncs its own file for real.
	var syncs int
	var fail bool
	j.syncFile = func(f *os.File) error {
		syncs++
		if fail {
			return errors.New("cannot record the journal")
		}
		return f.Sync()
	}

	j.Flush()
	if syncs != 0 {
		t.Fatalf("a flush with nothing buffered synced the file %d times", syncs)
	}

	j.Write(map[string]any{"ev": "review_end", "review": "security", "status": "ok"})
	j.Flush()
	if syncs != 1 {
		t.Fatalf("the flush that wrote the finished review synced the file %d times, want 1", syncs)
	}
	j.Flush()
	if syncs != 1 {
		t.Fatalf("a second flush with nothing new synced again: %d syncs", syncs)
	}

	got, err := os.ReadFile(j.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"review":"security"`)) {
		t.Fatalf("the flushed review is not in the journal:\n%s", got)
	}

	// A sync the file refuses has to fail the flush. Close reports the first
	// error a flush hit, so this is the failure the run ends with.
	fail = true
	j.Write(map[string]any{"ev": "review_end", "review": "docs", "status": "ok"})
	j.Flush()
	if err := j.Close(Summary{}); err == nil {
		t.Fatal("a flush that wrote its lines and could not record them reported success")
	}
}

// TestFlushSyncsLinesTheBufferWroteThrough covers the size-triggered write:
// lines past the buffer size reach the file mid-run without any Flush, so
// the next Flush owes a sync for bytes it did not itself write. Reading
// the old wrote flag as that Flush's own write would leave those lines in
// the page cache until some later event happened to write again.
func TestFlushSyncsLinesTheBufferWroteThrough(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	id := NewRunID(time.Now())
	j, err := Open(id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer j.CloseQuiet()
	var syncs int
	j.syncFile = func(f *os.File) error {
		syncs++
		return f.Sync()
	}
	// Oversize one event so the buffer writes through on size, with no
	// Flush in between.
	j.Write(map[string]any{"ev": "review_end", "review": "security", "status": "ok",
		"text": strings.Repeat("x", journalBufferBytes)})
	if syncs != 0 {
		t.Fatalf("the size-triggered write synced %d times before any flush", syncs)
	}
	j.Flush()
	if syncs != 1 {
		t.Fatalf("the flush after a write-through synced %d times, want 1", syncs)
	}
	j.Flush()
	if syncs != 1 {
		t.Fatalf("a quiet flush after the write-through synced again: %d syncs", syncs)
	}
}

// orphanRun writes the journal a process that died before Close leaves: the
// file is on disk, flushed, and no index row names it, so a listing has to
// rebuild the row from the events. It returns the run id.
func orphanRun(t *testing.T, at time.Time, dir, review string) string {
	t.Helper()
	id := NewRunID(at)
	j, err := Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{
		"ev": "run_start", "ts": at, "dir": dir, "version": "test",
	})
	j.Write(map[string]any{
		"ev": "review_end", "ts": at.Add(time.Minute), "dir": dir,
		"review": review, "status": "ok", "loop": 1,
	})
	j.Flush()
	j.CloseQuiet()
	return id
}

// heldIndexLock takes the index lock in this process and returns the handle
// holding it next to a second handle on the same file, so a test can watch
// what a peer does while the lock is out of its reach. Both are released when
// the test ends.
func heldIndexLock(t *testing.T) (holder, other *os.File) {
	t.Helper()
	var err error
	if holder, err = os.OpenFile(indexLockPath(),
		syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Close() })
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("cannot hold the index lock: %v", err)
	}
	if other, err = os.OpenFile(indexLockPath(),
		syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	return holder, other
}

// A state root that resolves beside the working directory (no usable HOME)
// lands inside the reviewed repository, so a journal path there can be a
// symlink a repo committed. The append that reaches an already-existing file
// has no O_EXCL to prove the create, so it has to refuse the link itself.
func TestOpenRefusesAJournalSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Plant the link where Open will look, by opening once to learn the path.
	now := time.Now()
	first, err := Open("symlink-run", now)
	if err != nil {
		t.Fatal(err)
	}
	link := first.path
	if err := first.Close(Summary{Version: "test", Start: now, End: now}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Open("symlink-run", now); err == nil {
		t.Fatal("Open followed a symlink standing where a journal lives")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("the run wrote through the symlink: %q", got)
	}
}

// A journal being written must never end mid-line, or a live run reports as a
// journal cut short and doctor sends the operator after an archive that was
// never short. Journaled text well past the write buffer crosses it.
func TestJournalNeverEndsMidLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	now := time.Now()
	j, err := Open("whole-line-run", now)
	if err != nil {
		t.Fatal(err)
	}
	// One event far longer than the write buffer, so the buffer fills inside a
	// single line rather than between two.
	line := strings.Repeat("x", 3*journalBufferBytes)
	for i := range 3 {
		j.Write(map[string]string{"ev": "log", "text": line, "n": strconv.Itoa(i)})
		got, err := os.ReadFile(j.path)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 || got[len(got)-1] != '\n' {
			t.Fatalf("after event %d the journal ends mid-line, on %q", i, lastByte(got))
		}
	}
	if err := j.Close(Summary{Version: "test", Start: now, End: now}); err != nil {
		t.Fatal(err)
	}
	if st, err := Inspect(); err != nil {
		t.Fatal(err)
	} else if st.Truncated != 0 {
		t.Fatalf("a whole-line run reports %d cut journals", st.Truncated)
	}
}

func lastByte(b []byte) string {
	if len(b) == 0 {
		return "nothing"
	}
	return string(b[len(b)-1:])
}

// A flush retried after a partial write must not write the landed prefix a
// second time. A disk that fills mid-flush lands the first bytes and refuses
// the rest; the next flush (the size-triggered write and Close both retry
// through the same buffer) starts from the landed end, so the file holds
// each line once instead of a welded duplicate of its first half.
func TestFlushRetryAfterPartialWriteDoesNotDuplicate(t *testing.T) {
	var landed []byte
	calls := 0
	fail := errors.New("no space left on device")
	lb := &lineBuffer{
		buf: []byte("{\"ev\":\"one\"}\n{\"ev\":\"two\"}\n"),
		f: func(p []byte) (int, error) {
			calls++
			if calls == 1 {
				n := 5
				landed = append(landed, p[:n]...)
				return n, fail
			}
			landed = append(landed, p...)
			return len(p), nil
		},
	}
	if err := lb.Flush(); !errors.Is(err, fail) {
		t.Fatalf("the partial write reported %v, want the landing refusal", err)
	}
	if lb.wroteAt != 5 {
		t.Fatalf("the partial write recorded %d bytes landed, want 5", lb.wroteAt)
	}
	if err := lb.Flush(); err != nil {
		t.Fatal(err)
	}
	want := "{\"ev\":\"one\"}\n{\"ev\":\"two\"}\n"
	if string(landed) != want {
		t.Fatalf("the retried flush landed %q, want each line once", landed)
	}
	if lb.wroteAt != int64(len(want)) {
		t.Fatalf("the retried flush recorded %d bytes landed, want %d", lb.wroteAt, len(want))
	}
	if len(lb.buf) != 0 {
		t.Fatalf("the retried flush kept %q buffered", lb.buf)
	}
}

// A journal that cannot be written must not still look complete: the first
// write error survives to Close, which is where the run reports it.
func TestWriteErrorSurvivesToClose(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("broken-run", now)
	if err != nil {
		t.Fatal(err)
	}
	// Close the file under the writer: every later flush fails the way a full
	// disk does, without needing one.
	if err := j.f.Close(); err != nil {
		t.Fatal(err)
	}
	for range 4096 {
		j.Write(map[string]string{"ev": "log", "text": "a line long enough to fill the buffer"})
	}
	j.Flush()
	if closeErr := j.Close(Summary{Version: "test", Start: now, End: now}); closeErr == nil {
		t.Fatal("a journal that failed to write reported a clean close")
	}
}

func TestCloseJoinsJournalAndIndexErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	now := time.Now()
	j, err := Open("double-error-run", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.f.Close(); err != nil {
		t.Fatal(err)
	}
	for range 4096 {
		j.Write(map[string]string{"ev": "log", "text": "filling buffer"})
	}
	j.Flush()

	// Make index.jsonl unwriteable by creating it as a directory
	if err := os.MkdirAll(filepath.Join(home, "index.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}

	closeErr := j.Close(Summary{Version: "test", Start: now, End: now})
	if closeErr == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(closeErr.Error(), "append index:") {
		t.Fatalf("expected close error to mention append index, got: %v", closeErr)
	}
	// The write half is set up above and has to survive the join too: Close
	// taking the index error alone leaves the operator with a directory
	// complaint and no word about the closed file that actually broke.
	if !strings.Contains(closeErr.Error(), "file already closed") {
		t.Fatalf("close error dropped the journal write failure: %v", closeErr)
	}
}

func TestHomeHonorsOverride(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", "/somewhere/else")
	if got := Home(); got != "/somewhere/else" {
		t.Fatalf("GAUNTLET_HOME ignored: %q", got)
	}
	t.Setenv("GAUNTLET_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", t.TempDir())
	if got := Home(); !strings.HasSuffix(got, filepath.Join(".local", "state", "gauntlet")) {
		t.Fatalf("default home should be ~/.local/state/gauntlet, got %q", got)
	}
}

func TestEventsSkipMalformedLines(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.CloseQuiet()
	lines := []string{
		"{\"ev\":\"log\",\"text\":\"discarded\",\"text\":\"first\xff\",\"tokens\":9007199254740993}",
		`{"ev":"log"} {"ev":"log"}`,
		`{"ev":"log"} false`,
		`{"ev":"log"} junk`,
		`{"ev":"log"`,
		`{"ev":"log","text":"last"}  `,
	}
	if err := os.WriteFile(j.path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := collect(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["text"] != "first\ufffd" || got[1]["text"] != "last" {
		t.Fatalf("replayed malformed lines or lost valid ones: %+v", got)
	}
	if got[0]["tokens"] != json.Number("9007199254740993") {
		t.Fatalf("replay lost the exact token count: %#v", got[0]["tokens"])
	}
}

func TestWriteAndReplay(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	type ev struct {
		Kind   string    `json:"ev"`
		Time   time.Time `json:"ts"`
		Review string    `json:"review,omitempty"`
	}
	j.Write(ev{Kind: "run_start", Time: now})
	j.Write(ev{Kind: "review_end", Time: now, Review: "sec-review"})
	j.Flush()

	if err := j.Close(Summary{
		Version: "test", Dirs: []string{"/repo"}, Start: now,
		End: now.Add(time.Minute), Loops: 1, Reviews: 1, OK: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// Date-sharded path, one file per run.
	want := filepath.Join(home, "runs", "2026-08-25", id+".jsonl")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("journal not at %s: %v", want, err)
	}

	events, err := collect(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1]["review"] != "sec-review" {
		t.Fatalf("replay wrong: %+v", events)
	}

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RunID != id || runs[0].OK != 1 {
		t.Fatalf("index wrong: %+v", runs)
	}
	if runs[0].Path != want {
		t.Fatalf("index should point at the journal: %q", runs[0].Path)
	}
}

// Journal's contract is concurrent writers: parallel review lanes publish
// from their own goroutines while the loop end flushes from the consumer.
// Under that interleave every event must still land whole (one JSON object
// per line, none torn or interleaved mid-line by a racing encoder) and the
// close must write exactly one index row.
func TestJournalSurvivesConcurrentWriters(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}

	const (
		lanes   = 8
		perLane = 200
	)
	type ev struct {
		Kind string `json:"ev"`
		Lane int    `json:"lane"`
		Seq  int    `json:"seq"`
		Pad  string `json:"pad"`
	}
	// Pad enough bytes that a lane's write crosses the bufio boundary: a torn
	// encode would land here as an unparseable line and surface as a miss.
	pad := strings.Repeat("x", 512)

	var wg sync.WaitGroup
	for lane := range lanes {
		wg.Go(func() {
			for seq := range perLane {
				j.Write(ev{Kind: "review_end", Lane: lane, Seq: seq, Pad: pad})
			}
		})
	}
	wg.Go(func() {
		for range 20 {
			j.Flush()
			time.Sleep(time.Millisecond)
		}
	})
	wg.Wait()

	if err := j.Close(Summary{
		Version: "test", Start: now, End: now.Add(time.Minute),
		Reviews: lanes * perLane, OK: lanes * perLane,
	}); err != nil {
		t.Fatal(err)
	}

	events, err := collect(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != lanes*perLane {
		t.Fatalf("lost events: got %d of %d", len(events), lanes*perLane)
	}
	seqs := make([][]int, lanes)
	for _, e := range events {
		if e["ev"] != "review_end" || e["pad"] != pad {
			t.Fatalf("torn event: %+v", e)
		}
		lane, err := e["lane"].(json.Number).Int64()
		if err != nil {
			t.Fatal(err)
		}
		seq, err := e["seq"].(json.Number).Int64()
		if err != nil {
			t.Fatal(err)
		}
		seqs[lane] = append(seqs[lane], int(seq))
	}
	for lane, want := range seqs {
		if len(want) != perLane {
			t.Fatalf("lane %d recorded %d of %d events", lane, len(want), perLane)
		}
		for seq, n := range want {
			if n != seq {
				t.Fatalf("lane %d order broken at %d: %d", lane, seq, n)
			}
		}
	}

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Reviews != lanes*perLane {
		t.Fatalf("index wrong after concurrent writers: %+v", runs)
	}
}

// Concurrent Closes converge on one row: exactly one goroutine claims the
// append, the rest wait for its outcome, and a failed claim is retried by
// the next waiter rather than stranding the run unindexed.
func TestConcurrentCloseWritesOneIndexRow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "run_start"})

	const closers = 8
	var wg sync.WaitGroup
	for range closers {
		wg.Go(func() {
			_ = j.Close(Summary{Version: "test", Start: now, End: now})
		})
	}
	wg.Wait()

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RunID != id {
		t.Fatalf("concurrent Close wrote %d rows, want one: %+v", len(runs), runs)
	}
}

func TestOpenShardsByUTCNotLocalZone(t *testing.T) {
	// The shard must agree with the UTC date embedded in the run id no matter
	// which zone the host runs in. This instant is 2026-08-26 local and
	// 2026-08-25 UTC, so a local-dated shard would land one day off.
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	loc := time.FixedZone("test+2", 2*60*60)
	now := time.Date(2026, 8, 26, 0, 30, 0, 0, loc)
	id := NewRunID(now)
	if !strings.HasPrefix(id, "20260825T") {
		t.Fatalf("run id should carry the UTC date, got %q", id)
	}
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Close(Summary{Start: now.UTC(), End: now.UTC()})

	want := filepath.Join(home, "runs", "2026-08-25", id+".jsonl")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("journal not at %s: %v", want, err)
	}
}

func TestOpenResumesTheSameFileAcrossUTCMidnight(t *testing.T) {
	// A hot reload continues the same run in a new process. If the exec lands
	// past UTC midnight, deriving the shard from the successor's clock would
	// split one run's stream over two files and a replay by id would find only
	// the newer half. The run's existing file must be followed instead.
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	type ev struct{ Kind string }
	first := time.Date(2026, 8, 25, 23, 59, 40, 0, time.UTC)
	id := NewRunID(first)

	j, err := Open(id, first)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(ev{"run_start"})
	j.Flush()
	j.CloseQuiet()

	second := time.Date(2026, 8, 26, 0, 0, 10, 0, time.UTC)
	j2, err := Open(id, second)
	if err != nil {
		t.Fatal(err)
	}
	j2.Write(ev{"loop_end"})
	j2.Flush()
	want := filepath.Join(home, "runs", "2026-08-25", id+".jsonl")
	if err := j2.Close(Summary{Version: "test", Start: first.UTC(), End: second.UTC()}); err != nil {
		t.Fatal(err)
	}

	events, err := collect(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0]["Kind"] != "run_start" || events[1]["Kind"] != "loop_end" {
		t.Fatalf("replay lost or reordered events across the reload: %+v", events)
	}
	if _, err := os.Stat(filepath.Join(home, "runs", "2026-08-26")); err == nil {
		t.Fatal("a second shard must not be created for one run")
	}
	runs, err := Recent(1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("index should hold exactly one row: %v %v", runs, err)
	}
	if runs[0].Path != want {
		t.Fatalf("index should point at the one journal file: %q", runs[0].Path)
	}
}

func TestRecentIsNewestFirstAndSkipsGarbage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	for i := range 3 {
		now := time.Date(2026, 8, 25, 13, i, 0, 0, time.UTC)
		j, err := Open(NewRunID(now)+string(rune('a'+i)), now)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Close(Summary{Start: now, End: now, Loops: i}); err != nil {
			t.Fatal(err)
		}
	}
	// A truncated line (a killed process) must not break the listing.
	f, err := os.OpenFile(filepath.Join(home, "index.jsonl"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{\"run_id\": trunca\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	runs, err := Recent(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("want 2 entries, got %d", len(runs))
	}
	if runs[0].Loops != 2 || runs[1].Loops != 1 {
		t.Fatalf("not newest first: %+v", runs)
	}
}

func TestRecentOnEmptyHome(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	runs, err := Recent(5)
	if err != nil || len(runs) != 0 {
		t.Fatalf("a fresh home should be empty, got %v %v", runs, err)
	}
}

// The listing holds journals, and whether an entry is one is settled by the
// stat rather than by the type the directory entry carries. A directory named
// after a run id is what a restored backup or a mounted share leaves beside the
// real file, and it must not be listed as a run whose journal cannot be read.
func TestListingSkipsADirectoryNamedAfterARun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	start := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	real := NewRunID(start) + "aaaa"
	record(t, real, start)
	// A newer id, so the directory sorts first and cannot hide behind the
	// real journal in a listing that stops early.
	decoy := NewRunID(start.Add(time.Hour)) + "bbbb"
	if err := os.MkdirAll(filepath.Join(home, "runs", shardFromRunID(decoy), decoy+".jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}

	found, err := allJournals()
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range found {
		if j.id == decoy {
			t.Fatalf("a directory named %s.jsonl was listed as a journal: %+v", decoy, j)
		}
	}
	if len(found) != 1 || found[0].id != real {
		t.Fatalf("listing is %+v, want only %s", found, real)
	}
	if top, err := newestFirstN(runsDir(), 1); err != nil || len(top) != 1 || top[0].id != real {
		t.Fatalf("newestFirstN(1) = %+v (%v), want only %s", top, err, real)
	}
	if top, err := newestFirstN(runsDir(), 10); err != nil || len(top) != 1 || top[0].id != real {
		t.Fatalf("newestFirstN(10) = %+v (%v), want only %s", top, err, real)
	}
}

func TestRecentReadsPastTheFirstChunk(t *testing.T) {
	// An index bigger than one backward read must still yield the right tail,
	// including when n reaches across the slice boundary.
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	const total = 20000 // ~800 KB of index: forces the backward reads to widen
	var b strings.Builder
	for i := range total {
		b.WriteString(fmt.Sprintf(`{"run_id":"r%d","loops":%d,"dirs":["/d"]}`, i, i))
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(home, "index.jsonl"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, n := range []int{1, 10, total} {
		runs, err := Recent(n)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) != n {
			t.Fatalf("n=%d: got %d entries", n, len(runs))
		}
		if runs[0].RunID != fmt.Sprintf("r%d", total-1) || runs[0].Loops != total-1 {
			t.Fatalf("n=%d: newest entry wrong: %+v", n, runs[0])
		}
		if runs[n-1].Loops != total-n {
			t.Fatalf("n=%d: oldest entry wrong: %+v", n, runs[n-1])
		}
	}
}

func TestCloseAfterCloseQuietStillIndexesOnce(t *testing.T) {
	// A hot reload closes the journal quietly and execs into the new binary,
	// which was to write the one summary row. When that exec fails, the dying
	// process must finish its own run: exactly one index row, whatever was
	// closed before it, and no second row from a repeated Close. Without this
	// a failed swap strands the run unindexed and gauntlet runs never shows
	// it happened.
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "run_start"})
	j.CloseQuiet()

	want := filepath.Join(home, "runs", "2026-08-25", id+".jsonl")
	if err := j.Close(Summary{Version: "test", Start: now, End: now}); err != nil {
		t.Fatalf("closing after a quiet close should still index the run: %v", err)
	}
	if err := j.Close(Summary{Version: "test", Start: now, End: now}); err != nil {
		t.Fatalf("repeated close should be a no-op: %v", err)
	}

	events, err := collect(id)
	if err != nil || len(events) != 1 {
		t.Fatalf("events must survive the quiet close: %v %+v", err, events)
	}
	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RunID != id || runs[0].Path != want {
		t.Fatalf("index must hold exactly one row pointing at the journal: %+v (want %s)", runs, want)
	}
}

func TestNilJournalIsUsable(t *testing.T) {
	// Journaling is never load-bearing: a run whose journal could not be
	// opened must still work.
	var j *Journal
	j.Write(struct{}{})
	j.Flush()
	j.CloseQuiet()
	if err := j.Close(Summary{}); err != nil {
		t.Fatalf("closing a nil journal should be a no-op: %v", err)
	}
}

// FuzzParseTail feeds parseTail an arbitrary index image and pins the
// contract Recent relies on to list runs: at most n entries come back, a hit
// returns exactly n, a miss returns every summary the region holds, order is
// newest first regardless of n, and a truncated head line (dropFirst) is
// dropped rather than half-parsed.
func FuzzParseTail(f *testing.F) {
	seeds := []string{
		`{"run_id":"r2","loops":2}` + "\n" + `{"run_id":"r1","loops":1}`,
		`{"run_id":"r0","start":"2026-08-25T12:00:00Z","end":"2026-08-25T12:01:00Z"}`,
		"{\"run_id\": trunca\n",
		"\n\n{}",
		`garbage` + "\n" + `{"run_id":"ok"}` + "\n" + `also garbage`,
		strings.Repeat(`{"run_id":"x"}`+"\n", 50),
		"",
		"\nno trailing newline",
	}
	for _, s := range seeds {
		f.Add([]byte(s), false, 3)
		f.Add([]byte(s), true, 1)
	}
	// Regression: a negative count once panicked in make before the guard.
	f.Add([]byte(`{"run_id":"r"}`), true, -42)
	f.Add([]byte(`{"run_id":"r"}`), false, 0)
	f.Fuzz(func(t *testing.T, data []byte, dropFirst bool, n int) {
		if n <= 0 {
			// Below 1 is outside the contract Recent establishes (n > 0);
			// reaching here at all must merely be safe.
			parseTail(data, dropFirst, n)
			return
		}
		if n > 4096 {
			n = 4096
		}
		got, enough := parseTail(data, dropFirst, n)

		// Independent oracle: the summaries a reader can parse out of the
		// region, oldest last, with an incomplete head line removed. The
		// contract is that got is exactly its tail of length n.
		lines := strings.Split(string(data), "\n")
		first := 0
		if dropFirst && len(lines) > 0 {
			first = 1
		}
		var want []Summary
		for i := first; i < len(lines); i++ {
			s, ok := decodeSummary([]byte(strings.TrimSpace(lines[i])))
			if !ok {
				continue
			}
			want = append(want, s)
		}
		slices.Reverse(want)
		take := min(n, len(want))
		if len(got) != take {
			t.Fatalf("got %d entries, want %d", len(got), take)
		}
		if enough != (len(want) >= n) {
			t.Fatalf("enough=%v for %d entries and n=%d", enough, len(want), n)
		}
		for i := range got {
			if !reflect.DeepEqual(got[i], want[i]) {
				t.Fatalf("entry %d: got %+v, want %+v", i, got[i], want[i])
			}
		}

		// Ordering must not depend on n: a longer read extends the same list.
		longer, _ := parseTail(data, dropFirst, n+1)
		for i := range got {
			if i < len(longer) && !reflect.DeepEqual(longer[i], got[i]) {
				t.Fatalf("order changed with n: [%d] %+v vs %+v", i, got[i], longer[i])
			}
		}
	})
}

// n is a listing limit with no upper bound, so nothing may be sized by it:
// `runs --limit 100000000` on a small index used to reserve gigabytes before
// reading a line.
func TestReadIndexIsNotSizedByTheLimit(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	data := `{"run_id":"20260105T000001Z-1","reviews":1}` + "\n" +
		`{"run_id":"20260105T000002Z-2","reviews":1}` + "\n"
	if err := os.WriteFile(indexPath(), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readIndex(math.MaxInt)
	if err != nil {
		t.Fatal(err)
	}
	if cap(got) > 1024 {
		t.Fatalf("cap = %d for a two-line index", cap(got))
	}
	if len(got) != 2 || got[0].RunID != "20260105T000002Z-2" || got[1].RunID != "20260105T000001Z-1" {
		t.Fatalf("readIndex = %+v, want both rows, newest first", got)
	}
}

func TestShardFromRunID(t *testing.T) {
	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	if got := shardFromRunID(id); got != "2026-08-25" {
		t.Fatalf("generated id %q: shard %q, want 2026-08-25", id, got)
	}
	for _, id := range []string{
		"", "broken-run", "20260825", "20260825T131500",
		"20260825X131500Z-1", "abcdefghT131500Z-1", "20260825TxxxxxxZ-1",
		"20260230T131500Z-1", "20250229T131500Z-1", "20261301T131500Z-1",
		"20260001T131500Z-1", "20260100T131500Z-1", "20260431T131500Z-1",
	} {
		if got := shardFromRunID(id); got != "" {
			t.Errorf("%q: got shard %q, want empty so locateRun scans", id, got)
		}
	}
	if got := shardFromRunID("20240229T120000Z-1"); got != "2024-02-29" {
		t.Fatalf("leap day run id: shard %q, want 2024-02-29", got)
	}
}

// A generated id must resolve by opening its own date shard, not by listing
// every day directory: History and `gauntlet show` would otherwise pay one
// probe per day the install has ever run.
func TestLocateRunUsesTheDateInAGeneratedID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "run_start"})
	if err := j.Close(Summary{Start: now, End: now}); err != nil {
		t.Fatal(err)
	}

	// Decoy shards newer and older, including one that would win a newest-first
	// scan if the dated path were skipped. They stay empty so a wrong lookup
	// is a miss, not a silent hit on the wrong file.
	for _, day := range []string{"2020-01-01", "2026-08-24", "2026-08-26", "2026-12-31"} {
		if err := os.MkdirAll(filepath.Join(home, "runs", day), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	p, ok, err := locateRun(id)
	if err != nil || !ok {
		t.Fatalf("generated id missed: ok=%v err=%v", ok, err)
	}
	want := filepath.Join(home, "runs", "2026-08-25", id+".jsonl")
	if p != want {
		t.Fatalf("located %q, want the dated shard %q", p, want)
	}
}

// Open must file a run under its generated date shard even if now has crossed
// midnight before Open is called, so the file location always agrees with the
// id and fast-path lookup in locateRun hits.
func TestOpenUsesDateFromRunID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	runTime := time.Date(2026, 8, 25, 23, 59, 59, 0, time.UTC)
	id := NewRunID(runTime)
	nextDay := time.Date(2026, 8, 26, 0, 0, 1, 0, time.UTC)

	j, err := Open(id, nextDay)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "run_start"})
	if err := j.Close(Summary{Start: runTime, End: runTime}); err != nil {
		t.Fatal(err)
	}

	want := filepath.Join(home, "runs", "2026-08-25", id+".jsonl")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("journal not created in run ID's date shard: %v", err)
	}
	wrong := filepath.Join(home, "runs", "2026-08-26", id+".jsonl")
	if _, err := os.Stat(wrong); err == nil {
		t.Fatalf("journal should not be created in nextDay shard")
	}
}

func TestOpenRejectsInvalidRunID(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	for _, bad := range []string{"", ".", "../escape", "foo/bar", strings.Repeat("a", 129)} {
		if _, err := Open(bad, now); err == nil {
			t.Errorf("Open(%q) should have failed", bad)
		}
	}
}

func TestWithIndexLockRejectsSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	target := filepath.Join(home, "target.lock")
	if err := os.WriteFile(target, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".index.lock")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	err := withIndexLock(func() error { return nil })
	if err == nil {
		t.Fatal("withIndexLock should have failed on symlink")
	}
}

func TestEventsUnknownRun(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	err := Events("nope", nil)
	if err == nil {
		t.Fatal("unknown run should error")
	}
	// A fresh home has no runs/ directory yet; the miss must read as a miss,
	// not as the raw ENOENT of an internal path.
	if strings.Contains(err.Error(), "open ") {
		t.Errorf("missing journal tree leaked a raw filesystem error: %v", err)
	}
	if !strings.Contains(err.Error(), "no journal for run nope") {
		t.Errorf("error should name the run and where it looked: %v", err)
	}

	// Same message once the tree exists but the id is still wrong.
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "runs", "2026-08-25"), 0o700); err != nil {
		t.Fatal(err)
	}
	err = Events("nope", nil)
	if err == nil || !strings.Contains(err.Error(), "no journal for run nope") {
		t.Errorf("existing tree, unknown id: got %v", err)
	}
}

func TestEventsRejectsTraversalIDs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	// A file the lookup must never reach even though the id names it.
	outside := filepath.Join(home, "secret.jsonl")
	if err := os.WriteFile(outside, []byte(`{"ev":"leaked"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "runs", "2026-08-25"), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{
		"../secret",                         // climbs out of the shard
		"..%2Fsecret",                       // percent junk is not an id either
		filepath.Join("..", "..", "secret"), // separator-carrying
		"20260825T120000Z-0001/../../../../../secret", // mixed
		"",                                 // empty
		strings.Repeat("a", maxRunIDLen+1), // overlong
	} {
		events, err := collect(id)
		if err == nil || !errors.Is(err, ErrNoJournal) {
			t.Errorf("id %q: want ErrNoJournal, got %v (%+v)", id, err, events)
		}
	}

	// A generated id still resolves.
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "run_start"})
	if err := j.Close(Summary{Start: now, End: now}); err != nil {
		t.Fatal(err)
	}
	if err := Events(id, func(jsontext.Value) {}); err != nil {
		t.Errorf("generated id rejected: %v", err)
	}
}

// History is what a directory's own past runs said about each review: how
// often it ran there, and how often it left lines behind. It is per directory,
// so a run over several trees does not credit one with another's work.
func TestHistoryCountsPerDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	ins, del := 12, 3
	events := []map[string]any{
		{"ev": "review_end", "ts": now, "dir": "/w/one", "review": "sec-review", "ins": ins, "del": del},
		{"ev": "review_end", "ts": now.Add(time.Minute), "dir": "/w/one", "review": "sec-review"},
		{"ev": "review_end", "dir": "/w/one", "review": "doc-review"},
		{"ev": "review_end", "dir": "/w/two", "review": "sec-review", "ins": ins},
		{"ev": "loop_end", "dir": "/w/one"},
	}
	for _, e := range events {
		j.Write(e)
	}
	if err := j.Close(Summary{Dirs: []string{"/w/one", "/w/two"}}); err != nil {
		t.Fatal(err)
	}

	got, err := History("/w/one")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 2 || h.Changed != 1 {
		t.Fatalf("sec-review in /w/one = %+v, want 2 runs and 1 that changed something", h)
	}
	if h := got["doc-review"]; h.Runs != 1 || h.Changed != 0 {
		t.Fatalf("doc-review in /w/one = %+v, want one run that changed nothing", h)
	}
	if _, ok := got["loop_end"]; ok {
		t.Fatal("History counted an event that is not a review")
	}
	other, err := History("/w/two")
	if err != nil {
		t.Fatal(err)
	}
	if h := other["sec-review"]; h.Runs != 1 || h.Changed != 1 {
		t.Fatalf("sec-review in /w/two = %+v, want only that directory's own run", h)
	}
	if none, err := History("/w/three"); err != nil || len(none) != 0 {
		t.Fatalf("a directory with no runs got %v, %v", none, err)
	}
}

// A tree reached through a symlink and through its real path is one tree.
// macOS makes this ordinary: /tmp is a link into /private/tmp, so a run
// journaled under one spelling must still be found under the other.
func TestHistoryMatchesADirectoryThroughASymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	real := filepath.Join(t.TempDir(), "tree")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	j, err := Open(NewRunID(now), now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "review_end", "dir": real, "review": "sec-review", "ins": 4, "del": 1})
	if err := j.Close(Summary{Dirs: []string{real}}); err != nil {
		t.Fatal(err)
	}

	got, err := History(link)
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 || h.Changed != 1 {
		t.Fatalf("sec-review through the symlink = %+v, want the run journaled under %s", h, real)
	}
}

// Journals are read whole, so History stops after a fixed number of matching
// runs. The cap has to land on historyMatches: one more run is one more full
// journal read, and the weighting it feeds is not an audit.
func TestHistoryMatchesADirectoryAcrossNormalizationForms(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	nfdTree := filepath.Join("cafe\u0301", "tree")
	nfcTree := filepath.Join("caf\u00e9", "tree")
	if nfdTree == nfcTree {
		t.Skip("fixture spellings coincide")
	}

	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	j, err := Open(NewRunID(now), now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "review_end", "dir": nfdTree, "review": "sec-review", "ins": 4, "del": 1})
	if err := j.Close(Summary{Dirs: []string{nfdTree}}); err != nil {
		t.Fatal(err)
	}
	got, err := History(nfcTree)
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 {
		t.Fatalf("across forms = %+v", h)
	}
}
func TestHistoryStopsAtTheMatchCap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	for i := range historyMatches + 3 {
		now := time.Date(2026, 1, 5, 0, 0, i, 0, time.UTC)
		j, err := Open(NewRunID(now), now)
		if err != nil {
			t.Fatal(err)
		}
		j.Write(map[string]any{"ev": "review_end", "dir": "/w/cap", "review": "sec-review"})
		if err := j.Close(Summary{Dirs: []string{"/w/cap"}}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := History("/w/cap")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != historyMatches {
		t.Fatalf("sec-review in /w/cap = %+v, want %d runs and no more", h, historyMatches)
	}
}

// A worktree-mode review journals its lines on the merge event, not on
// review_end: the review_end publishes before the review's own commit exists.
// History must read the counts where the run actually wrote them, or every
// isolated review looks like it never changed a line.
func TestHistoryCountsAMergedReviewsLines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{
		// An isolated review: review_end without counts, then the merge that
		// carried its work into the main tree.
		{"ev": "review_end", "dir": "/w/iso", "review": "sec-review", "status": "ok"},
		{"ev": "merge", "dir": "/w/iso", "review": "sec-review", "status": "ok",
			"branch": "gauntlet/r/sec-review", "ins": 7, "del": 2},
		// A review whose branch did not merge: no counts, nothing changed.
		{"ev": "review_end", "dir": "/w/iso", "review": "perf-review", "status": "ok"},
		{"ev": "merge", "dir": "/w/iso", "review": "perf-review", "status": "conflict",
			"branch": "gauntlet/r/perf-review"},
		// The loop-step merge into --merge-into names a branch and carries no
		// counts; it is not a review.
		{"ev": "merge", "dir": "/w/iso", "review": "main", "status": "ok"},
	}
	for _, e := range events {
		j.Write(e)
	}
	if err := j.Close(Summary{Dirs: []string{"/w/iso"}}); err != nil {
		t.Fatal(err)
	}

	got, err := History("/w/iso")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 || h.Changed != 1 {
		t.Fatalf("sec-review in /w/iso = %+v, want one run whose merge landed lines", h)
	}
	if h := got["perf-review"]; h.Runs != 1 || h.Changed != 0 {
		t.Fatalf("perf-review in /w/iso = %+v, want one run that never merged", h)
	}
	if h, ok := got["main"]; ok {
		t.Fatalf("the loop-step merge was counted as a review: %+v", h)
	}
}

// A stacked-PR review journals its lines on the pull_request event, not on
// review_end: the review_end publishes before the layer's commit exists.
func TestHistoryCountsAPullRequestReviewsLines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{
		{"ev": "review_end", "dir": "/w/stack", "review": "sec-review", "status": "ok"},
		{"ev": "pull_request", "dir": "/w/stack", "review": "sec-review", "status": "ok",
			"branch": "gauntlet/s/sec-review", "ins": 9, "del": 3},
		{"ev": "review_end", "dir": "/w/stack", "review": "perf-review", "status": "ok"},
		{"ev": "pull_request", "dir": "/w/stack", "review": "perf-review", "status": "fail"},
	}
	for _, e := range events {
		j.Write(e)
	}
	if err := j.Close(Summary{Dirs: []string{"/w/stack"}}); err != nil {
		t.Fatal(err)
	}

	got, err := History("/w/stack")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 || h.Changed != 1 {
		t.Fatalf("sec-review in /w/stack = %+v, want one run whose PR opened with lines", h)
	}
	if h := got["perf-review"]; h.Runs != 1 || h.Changed != 0 {
		t.Fatalf("perf-review in /w/stack = %+v, want one run whose PR failed", h)
	}
}

// History must ignore duplicate merge and pull_request events so replayed or
// retried publication does not inflate Changed beyond the number of runs.
func TestHistoryIdempotentOnDuplicateEvents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{
		{"ev": "review_end", "dir": "/w/dup", "review": "sec-review", "status": "ok"},
		{"ev": "pull_request", "dir": "/w/dup", "review": "sec-review", "status": "ok",
			"branch": "gauntlet/s/sec-review", "ins": 9, "del": 3},
		{"ev": "pull_request", "dir": "/w/dup", "review": "sec-review", "status": "ok",
			"branch": "gauntlet/s/sec-review", "ins": 9, "del": 3},
		{"ev": "review_end", "dir": "/w/dup", "review": "perf-review", "status": "ok"},
		{"ev": "merge", "dir": "/w/dup", "review": "perf-review", "status": "ok",
			"branch": "gauntlet/p/perf-review", "ins": 4, "del": 1},
		{"ev": "merge", "dir": "/w/dup", "review": "perf-review", "status": "ok",
			"branch": "gauntlet/p/perf-review", "ins": 4, "del": 1},
	}
	for _, e := range events {
		j.Write(e)
	}
	if err := j.Close(Summary{Dirs: []string{"/w/dup"}}); err != nil {
		t.Fatal(err)
	}

	got, err := History("/w/dup")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 || h.Changed != 1 {
		t.Fatalf("sec-review in /w/dup = %+v, want Runs:1 Changed:1", h)
	}
	if h := got["perf-review"]; h.Runs != 1 || h.Changed != 1 {
		t.Fatalf("perf-review in /w/dup = %+v, want Runs:1 Changed:1", h)
	}
}

// A layer's publication can reach the journal twice: a hot-reload successor
// re-records a layer its predecessor published before the handoff. The
// rebuilt summary must count the diff once, and must still add a later loop's
// layer, which is a different branch.
func TestSummaryCountsAReplayedLayerOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{
		{"ev": "review_end", "dir": "/w/layer", "review": "sec-review", "status": "ok"},
		{"ev": "merge", "dir": "/w/layer", "review": "sec-review", "loop": 1,
			"branch": "gauntlet/1-1/sec-review", "status": "ok", "ins": 9, "del": 3},
		// The same layer, published a second time by the successor.
		{"ev": "merge", "dir": "/w/layer", "review": "sec-review", "loop": 1,
			"branch": "gauntlet/1-1/sec-review", "status": "ok", "ins": 9, "del": 3},
		// The next loop's layer: same review, another branch, real work.
		{"ev": "merge", "dir": "/w/layer", "review": "sec-review", "loop": 2,
			"branch": "gauntlet/2-1/sec-review", "status": "ok", "ins": 4, "del": 1},
	}
	for _, e := range events {
		j.Write(e)
	}
	// No Close: the index row is missing, so the listing below has to rebuild
	// the summary from the event stream, which is the path that adds the lines.
	j.Flush()

	rows, err := Recent(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("Recent(1) = %d rows, want the one unindexed run", len(rows))
	}
	if got := rows[0]; got.Ins != 13 || got.Del != 4 {
		t.Fatalf("rebuilt summary = +%d/-%d, want +13/-4: the replayed layer counted twice",
			got.Ins, got.Del)
	}
}

// A journal is a file the tool reads, so a count in it is whatever the bytes
// held. Every other parse path in the tree bounds what a counter may claim
// (agent.maxMatch, gitx.parseCount, streamjson.parseCounter); the rebuilt summary
// was the one that did not, so two events each claiming a figure near the
// int64 ceiling carried the total past its end and the run reported a
// negative number of deleted lines.
func TestSummaryDoesNotWrapOnAbsurdCounts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 6, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	// Past the bound on its own, and at the int64 ceiling so the second
	// event is what carries the sum over the end. Written as json.Number so
	// the journal holds the integer a hostile or corrupt writer would, rather
	// than a float the encoder would write in exponent form.
	huge := json.Number("9223372036854775807")
	events := []map[string]any{
		{"ev": "review_end", "ts": now, "dir": "/w/huge", "review": "sec-review", "status": "ok",
			"ins": huge},
		{"ev": "review_end", "ts": now.Add(time.Minute), "dir": "/w/huge", "review": "sec-review", "status": "ok",
			"ins": huge, "del": huge, "tokens": huge},
		// A real count in the same run, which has to survive the two above.
		{"ev": "merge", "dir": "/w/huge", "review": "sec-review", "loop": 2,
			"branch": "gauntlet/2-1/sec-review", "status": "ok", "ins": 7, "del": 2},
	}
	for _, e := range events {
		j.Write(e)
	}
	j.Flush()

	rows, err := Recent(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("Recent(1) = %d rows, want the one unindexed run", len(rows))
	}
	got := rows[0]
	if got.Ins < 0 || got.Del < 0 || got.Tokens < 0 {
		t.Fatalf("rebuilt summary = +%d/-%d and %d tokens: a counted figure carried the total past its end",
			got.Ins, got.Del, got.Tokens)
	}
	// The two absurd figures claim nothing; the measured one is the whole.
	if got.Ins != 7 || got.Del != 2 || got.Tokens != 0 {
		t.Errorf("rebuilt summary = +%d/-%d and %d tokens, want +7/-2 and none: a misparse is still being counted",
			got.Ins, got.Del, got.Tokens)
	}
	if !got.LinesMeasured {
		t.Error("LinesMeasured = false, want true: the run's lines were measured")
	}

	// History reads the same fields and decides on ins+del, so the same bytes
	// must not tell it a review changed nothing.
	h, err := History("/w/huge")
	if err != nil {
		t.Fatal(err)
	}
	if got := h["sec-review"]; got.Runs != 2 || got.Changed != 1 {
		t.Errorf("sec-review history = %+v, want 2 runs and 1 that changed something", got)
	}
}

// A journal that cannot be read to its end has already been tallied for every
// line before the failure. Replaying it by id on top of that counted the same
// review twice, and the suggester read a directory where every review always
// lands.
func TestHistoryDoesNotReplayAPartlyReadJournal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "review_end", "dir": "/w/tail", "review": "sec-review", "status": "ok"})
	if err := j.Close(Summary{Dirs: []string{"/w/tail"}}); err != nil {
		t.Fatal(err)
	}

	// One line past what the reader buffers: the scan stops there, after the
	// events above have been handed over.
	f, err := os.OpenFile(journalPath(id), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(bytes.Repeat([]byte("x"), 8<<20)); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := History("/w/tail")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 || h.Changed != 0 {
		t.Fatalf("sec-review in /w/tail = %+v, want 1 run counted once", h)
	}
}

// A review that never finished is not a run the suggester should learn from.
// Counting failures, timeouts, and interrupts as "finished without changing a
// line" would demote reviews the operator cancelled or that never launched.
// Older journals with no status still count, as they did. A skip counts when
// the review launched: its agent looked and found nothing to work on, which is
// a finished run that changed nothing. A skip with no prompt fingerprint is an
// older journal's review that never launched.
func TestHistoryIgnoresUnfinishedReviews(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{
		{"ev": "review_end", "dir": "/w", "review": "ok-review", "status": "ok"},
		{"ev": "review_end", "dir": "/w", "review": "skip-review", "status": "skipped"},
		{"ev": "review_end", "dir": "/w", "review": "declined-review", "status": "skipped", "prompt_sha256": "abc"},
		{"ev": "review_end", "dir": "/w", "review": "fail-review", "status": "fail", "prompt_sha256": "abc"},
		{"ev": "review_end", "dir": "/w", "review": "timeout-review", "status": "timeout", "prompt_sha256": "abc"},
		{"ev": "review_end", "dir": "/w", "review": "interrupt-review", "status": "interrupted", "prompt_sha256": "abc"},
		{"ev": "review_end", "dir": "/w", "review": "legacy-review"},
	}
	for _, e := range events {
		j.Write(e)
	}
	if err := j.Close(Summary{Dirs: []string{"/w"}}); err != nil {
		t.Fatal(err)
	}

	got, err := History("/w")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["ok-review"]; h.Runs != 1 || h.Changed != 0 {
		t.Fatalf("ok-review = %+v, want one finished run", h)
	}
	if h := got["legacy-review"]; h.Runs != 1 || h.Changed != 0 {
		t.Fatalf("legacy-review = %+v, want one finished run (no status)", h)
	}
	if h := got["declined-review"]; h.Runs != 1 || h.Changed != 0 {
		t.Fatalf("declined-review = %+v, want one finished run that changed nothing", h)
	}
	for _, name := range []string{"skip-review", "fail-review", "timeout-review", "interrupt-review"} {
		if h, ok := got[name]; ok {
			t.Fatalf("%s was counted as a finished run: %+v", name, h)
		}
	}
}

// The journals are the durable copy. Deleting the derived index must not hide
// a finished run: Recent rebuilds the listing from the event stream.
func TestRecentRebuildsMissingIndex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	ins, del := 4, 1
	j.Write(map[string]any{
		"ev": "run_start", "ts": now, "dir": "/repo", "version": "test",
		"agents": []string{"claude"},
	})
	j.Write(map[string]any{
		"ev": "review_end", "ts": now.Add(time.Minute), "dir": "/repo",
		"review": "sec-review", "status": "ok", "ins": ins, "del": del,
		"tokens": 12, "loop": 1,
	})
	if err := j.Close(Summary{
		Version: "test", Dirs: []string{"/repo"}, Agents: []string{"claude"},
		Args: []string{"--once"}, Start: now, End: now.Add(time.Minute),
		Loops: 1, Reviews: 1, OK: 1, Ins: ins, Del: del, Tokens: 12,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(indexPath()); err != nil {
		t.Fatal(err)
	}

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RunID != id {
		t.Fatalf("deleted index should rebuild from the journal: %+v", runs)
	}
	got := runs[0]
	if got.OK != 1 || got.Reviews != 1 || got.Ins != ins || got.Del != del || got.Tokens != 12 {
		t.Fatalf("rebuilt summary counts wrong: %+v", got)
	}
	if got.Version != "test" || !slices.Equal(got.Dirs, []string{"/repo"}) ||
		!slices.Equal(got.Agents, []string{"claude"}) {
		t.Fatalf("rebuilt summary lost run_start fields: %+v", got)
	}
	if len(got.Args) != 0 {
		t.Fatalf("a reconstructed row has no args: %+v", got)
	}
	if _, err := os.Stat(indexPath()); err != nil {
		t.Fatalf("rebuild should write the index back: %v", err)
	}
}

// Close writes Args onto the index only. Rebuilding a healthy index would
// drop them, so Recent must leave a matching index alone.
func TestRecentPreservesSummariesWhenRunsCloseOutOfOrder(t *testing.T) {
	for _, removeAnchor := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove-anchor=%v", removeAnchor), func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			now := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
			older, err := Open(NewRunID(now), now)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = older.CloseQuiet() })
			later := now.Add(time.Hour)
			newer, err := Open(NewRunID(later), later)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = newer.CloseQuiet() })
			newer.Write(map[string]any{"ev": "run_start", "ts": later, "dir": "/newer"})
			want := Summary{
				Dirs: []string{"/newer"}, Args: []string{"--once"},
				Start: later, End: later.Add(time.Minute), Elapsed: 60, ExitCode: new(1),
			}
			if err := newer.Close(want); err != nil {
				t.Fatal(err)
			}
			if err := older.Close(Summary{Dirs: []string{"/older"}, Start: now}); err != nil {
				t.Fatal(err)
			}
			if removeAnchor {
				if err := os.Remove(older.path); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				runs, err := Recent(1)
				if err != nil {
					t.Fatal(err)
				}
				if len(runs) != 1 || runs[0].RunID != newer.runID {
					t.Fatalf("newest run missing: %+v", runs)
				}
				got := runs[0]
				if !slices.Equal(got.Args, want.Args) || got.ExitCode == nil || want.ExitCode == nil || *got.ExitCode != *want.ExitCode || got.Elapsed != want.Elapsed {
					t.Fatalf("recovery replaced the completed summary: %+v", got)
				}
			}
			rows, err := readIndex(10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 2 {
				t.Fatalf("listing appended duplicate summaries: %+v", rows)
			}
		})
	}
}

func TestRecentKeepsIndexArgsWhenHealthy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": now, "dir": "/repo"})
	if err := j.Close(Summary{
		Dirs: []string{"/repo"}, Args: []string{"--once", "--tui"},
		Start: now, End: now, ExitCode: new(1),
	}); err != nil {
		t.Fatal(err)
	}

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RunID != id {
		t.Fatalf("healthy index should list the closed run: %+v", runs)
	}
	if !slices.Equal(runs[0].Args, []string{"--once", "--tui"}) || runs[0].ExitCode == nil || *runs[0].ExitCode != 1 {
		t.Fatalf("a matching index must not be rebuilt: %+v", runs[0])
	}
}

// A process that flushed the journal then died before Close leaves a file
// with no index row. The next listing must pick that run up without
// rewriting the rows Close already wrote.
func TestRecentIndexesAJournalNeverClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	first := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	idA := closedRun(t, first, "/a", "--once")

	second := time.Date(2026, 8, 25, 14, 0, 0, 0, time.UTC)
	idB := orphanRun(t, second, "/b", "doc-review")

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("the unindexed journal should list: %+v", runs)
	}
	if runs[0].RunID != idB || runs[1].RunID != idA {
		t.Fatalf("want the orphan newest, then the closed run: %+v", runs)
	}
	if runs[0].OK != 1 || len(runs[0].Dirs) != 1 || runs[0].Dirs[0] != "/b" {
		t.Fatalf("orphan summary wrong: %+v", runs[0])
	}
	if !slices.Equal(runs[1].Args, []string{"--once"}) {
		t.Fatalf("appending an orphan must not rebuild the healthy rows: %+v", runs[1])
	}
}

// Reconstructing an unindexed journal must not hide it when the index cannot
// be written: a listing without that run would look complete.
func TestRecentReportsAnUnwritableIndexWhenReconstructing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	first := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	idA := NewRunID(first)
	jA, err := Open(idA, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := jA.Close(Summary{
		Dirs: []string{"/a"}, Start: first, End: first,
	}); err != nil {
		t.Fatal(err)
	}

	second := time.Date(2026, 8, 25, 14, 0, 0, 0, time.UTC)
	idB := NewRunID(second)
	jB, err := Open(idB, second)
	if err != nil {
		t.Fatal(err)
	}
	jB.Write(map[string]any{"ev": "run_start", "ts": second, "dir": "/b"})
	jB.Flush()
	jB.CloseQuiet()

	idx := indexPath()
	if os.Geteuid() == 0 {
		t.Skip("root ignores mode bits, so the index cannot be made unwritable here")
	}
	if err := os.Chmod(idx, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(idx, 0o600) })

	if _, err := Recent(10); err == nil {
		t.Fatal("a reconstructed run that cannot be written to the index must be an error, not a listing that hides it")
	}
}

// Open must not start a second shard for an existing run when it cannot list
// the journals: a listing failure is not proof that the file is gone.
func TestOpenDoesNotSplitARunWhenListingFails(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	first := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	j, err := Open("custom-run", first)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "run_start"})
	j.Flush()
	j.CloseQuiet()

	runs := filepath.Join(home, "runs")
	if os.Geteuid() == 0 {
		t.Skip("root ignores mode bits, so the runs directory cannot be made unlistable here")
	}
	if err := os.Chmod(runs, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(runs, 0o700) })

	second := time.Date(2026, 8, 26, 0, 0, 0, 0, time.UTC)
	if _, err := Open("custom-run", second); err == nil {
		t.Fatal("Open must not invent a second shard when it cannot list the first")
	}
}

// An open journal is held as a stream for exactly its lifetime: Prune skips a
// stream it cannot take exclusively, and forgetStream is the only thing that
// takes the entry out again. A release that did not run would leave the run
// unreadable by a prune for the life of the process.
func TestOpenHoldsTheStreamUntilTheJournalIsClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 30, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "runs", shardFromRunID(id), id+".jsonl")
	if !holdsStream(path) {
		t.Fatal("an open journal must be held, or a prune renames a live stream aside")
	}
	j.Write(map[string]string{"ev": "run_start"})
	j.CloseQuiet()
	if holdsStream(path) {
		t.Fatal("closing the journal must release the stream it held")
	}
}

// Two handles on one stream are two writers of the same run, the case
// lockWriter's shared lock exists for. Closing one must not release the
// stream while the other is still appending: holdsStream would then read
// idle and a prune in this process would quarantine a live journal.
func TestOpenHoldsTheStreamWhileAnyHandleIsOpen(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 30, 0, 0, time.UTC)
	id := NewRunID(now)
	first, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "runs", shardFromRunID(id), id+".jsonl")
	if !holdsStream(path) {
		t.Fatal("an open journal must be held, or a prune renames a live stream aside")
	}
	if err := first.CloseQuiet(); err != nil {
		t.Fatal(err)
	}
	if !holdsStream(path) {
		t.Fatal("closing one handle released a stream another handle is still writing")
	}
	second.Write(map[string]string{"ev": "loop_end"})
	if err := second.CloseQuiet(); err != nil {
		t.Fatal(err)
	}
	if holdsStream(path) {
		t.Fatal("closing the last handle must release the stream it held")
	}
}

// Recovering an in-flight journal writes a reconstructed row; Close then
// appends the real one. The listing is newest first, so the Close row wins.
func TestRecentPrefersTheCloseRowOverAReconstructedOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": now, "dir": "/repo"})
	j.Flush()
	j.CloseQuiet()

	if _, err := Recent(1); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{
		Dirs: []string{"/repo"}, Args: []string{"--once"}, Start: now, End: now,
		OK: 3, Reviews: 3, ExitCode: new(1),
	}); err != nil {
		t.Fatal(err)
	}
	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("the close row and the reconstructed row are one run: %+v", runs)
	}
	if !slices.Equal(runs[0].Args, []string{"--once"}) || runs[0].OK != 3 || runs[0].ExitCode == nil || *runs[0].ExitCode != 1 {
		t.Fatalf("the close row should win: %+v", runs[0])
	}
}

func TestRecentReconstructsCompletedLoops(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []indexEvent
		want   int
	}{
		{
			name: "multiple directories",
			events: []indexEvent{
				{Ev: "loop_end", Dir: "/one", Loop: 1},
				{Ev: "loop_end", Dir: "/two", Loop: 1},
				{Ev: "loop_end", Dir: "/one", Loop: 2},
				{Ev: "run_end", Dir: "/one", Loop: 2},
				{Ev: "run_end", Dir: "/two", Loop: 1},
			},
			want: 3,
		},
		{
			name: "reload restarts loop numbering",
			events: []indexEvent{
				{Ev: "run_start", Dir: "/one"},
				{Ev: "loop_end", Dir: "/one", Loop: 1},
				{Ev: "run_end", Dir: "/one", Loop: 1},
				{Ev: "run_start", Dir: "/one"},
				{Ev: "loop_end", Dir: "/one", Loop: 1},
				{Ev: "run_end", Dir: "/one", Loop: 1},
			},
			want: 2,
		},
		{
			name: "unfinished loop",
			events: []indexEvent{
				{Ev: "loop_end", Dir: "/one", Loop: 1},
				{Ev: "loop_start", Dir: "/one", Loop: 2},
				{Ev: "review_end", Dir: "/one", Loop: 2, Status: "ok"},
				{Ev: "run_end", Dir: "/one", Loop: 1},
			},
			want: 1,
		},
		{
			name: "no completed loops",
			events: []indexEvent{
				{Ev: "loop_start", Dir: "/one", Loop: 1},
				{Ev: "review_end", Dir: "/one", Loop: 1, Status: "interrupted"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
			j, err := Open(NewRunID(now), now)
			if err != nil {
				t.Fatal(err)
			}
			defer j.CloseQuiet()
			for _, e := range tc.events {
				j.Write(e)
			}
			j.CloseQuiet()
			for range 2 {
				runs, err := Recent(1)
				if err != nil {
					t.Fatal(err)
				}
				if len(runs) != 1 || runs[0].Loops != tc.want {
					t.Fatalf("recovered runs = %+v, want %d completed loops", runs, tc.want)
				}
			}
		})
	}
}

func TestRecentPreservesStartAcrossRepeatedRunStarts(t *testing.T) {
	for _, dir := range []string{"/one", "/two"} {
		t.Run(dir, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			start := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
			end := start.Add(90 * time.Minute)
			j, err := Open(NewRunID(start), start)
			if err != nil {
				t.Fatal(err)
			}
			defer j.CloseQuiet()
			j.Write(indexEvent{Ev: "run_start", Dir: "/one", TS: start})
			j.Write(indexEvent{Ev: "run_start", Dir: dir, TS: start.Add(time.Hour)})
			j.Write(indexEvent{Ev: "run_end", Dir: dir, TS: end})
			j.CloseQuiet()
			for range 2 {
				runs, err := Recent(1)
				if err != nil {
					t.Fatal(err)
				}
				if len(runs) != 1 {
					t.Fatalf("recovered runs = %+v, want one run", runs)
				}
				if !runs[0].Start.Equal(start) || !runs[0].End.Equal(end) {
					t.Fatalf("recovered interval = %s to %s, want %s to %s",
						runs[0].Start, runs[0].End, start, end)
				}
			}
		})
	}
}

// A hot reload execs a successor that restarts loop numbering at 1 and
// re-runs whatever its predecessor was interrupted on, so one review ends
// twice in one stream under the same key. The run's row is a statement about
// the run, and the run ran that review once: counting the second end would
// inflate the review count, its status bucket, its tokens, and the lines it
// left, against the budget the run reconciles them with.
func TestSummarizeFileCountsAReviewThatEndsTwiceOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	end := func(status string, tokens int) map[string]any {
		return map[string]any{"ev": "review_end", "dir": "/w", "loop": 1,
			"review": "sec-review", "status": status, "tokens": tokens,
			"ins": 10, "del": 2}
	}
	// The predecessor's loop, then the successor replaying it: same key.
	for _, e := range []map[string]any{end("fail", 100), end("ok", 100)} {
		j.Write(e)
	}
	// A different loop, a different lane, and a different directory are
	// three more reviews, and none of them may be folded into the first.
	for _, e := range []map[string]any{
		{"ev": "review_end", "dir": "/w", "loop": 2, "review": "sec-review", "status": "ok"},
		{"ev": "review_end", "dir": "/w", "loop": 1, "review": "sec-review", "branch": "lane-1", "status": "ok"},
		{"ev": "review_end", "dir": "/other", "loop": 1, "review": "sec-review", "status": "ok"},
	} {
		j.Write(e)
	}
	j.Flush()
	j.CloseQuiet()

	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	// The first of the repeated pair wins: a run that was interrupted and
	// resumed did not pass the review, it did it.
	if s.Reviews != 4 || s.OK != 3 || s.Failed != 1 {
		t.Fatalf("a review that ended twice was counted twice: %+v", s)
	}
	if s.Tokens != 100 {
		t.Fatalf("tokens = %d, want the repeated end's 100 counted once", s.Tokens)
	}
	if !s.LinesMeasured || s.Ins != 10 || s.Del != 2 {
		t.Fatalf("lines = +%d -%d measured=%t, want the repeated end counted once",
			s.Ins, s.Del, s.LinesMeasured)
	}
}

// A review ends ok before its work is merged or published. When that fails, the
// run counts the failure in place of the pass (runner.Event.NotLanded), and so
// does the row rebuilt from its journal.
func TestSummarizeFileCountsAReviewThatDidNotLandByItsPublication(t *testing.T) {
	end := func(review string, lane int, branch, status string) map[string]any {
		return map[string]any{"ev": "review_end", "dir": "/w", "loop": 1, "review": review,
			"agent": "claude", "lane": lane, "branch": branch, "status": status}
	}
	publish := func(kind, review string, lane int, branch, agent, status string) map[string]any {
		ev := map[string]any{"ev": kind, "dir": "/w", "loop": 1, "review": review,
			"lane": lane, "branch": branch, "status": status}
		if agent != "" {
			ev["agent"] = agent
		}
		return ev
	}
	run := map[string]any{"ev": "run_start"}
	for _, tt := range []struct {
		name   string
		events []map[string]any
		want   Summary
	}{
		{"conflict", []map[string]any{
			end("a", 1, "b1", "ok"), end("b", 2, "b2", "ok"),
			publish("merge", "a", 1, "b1", "claude", "conflict"), publish("merge", "b", 2, "b2", "", "ok"),
		}, Summary{Reviews: 2, OK: 1, Conflicts: 1}},
		{"commit that failed", []map[string]any{
			end("a", 1, "b1", "ok"), publish("merge", "a", 1, "b1", "claude", "fail"),
		}, Summary{Reviews: 1, Failed: 1}},
		{"layer renamed before its push failed", []map[string]any{
			end("a", 0, "provisional", "ok"), publish("pull_request", "a", 0, "final", "claude", "fail"),
		}, Summary{Reviews: 1, Failed: 1}},
		{"layer whose push was interrupted", []map[string]any{
			end("a", 0, "b1", "ok"), publish("pull_request", "a", 0, "b1", "claude", "interrupted"),
		}, Summary{Reviews: 1, Interrupted: 1}},
		{"one review on two workers", []map[string]any{
			end("a", 1, "b1", "ok"), end("a", 2, "b2", "fail"),
			publish("merge", "a", 1, "b1", "claude", "conflict"),
		}, Summary{Reviews: 2, Failed: 1, Conflicts: 1}},
		{"failure recorded twice", []map[string]any{
			end("a", 1, "b1", "ok"), end("a", 1, "b2", "ok"),
			publish("merge", "a", 1, "b2", "claude", "conflict"), publish("merge", "a", 1, "b2", "claude", "conflict"),
		}, Summary{Reviews: 2, OK: 1, Conflicts: 1}},
		{"branch that does not merge into another", []map[string]any{
			end("work", 0, "", "ok"), publish("merge", "work", 0, "main", "", "conflict"),
		}, Summary{Reviews: 1, OK: 1}},
		{"layer that never ran", []map[string]any{
			end("a", 0, "", "fail"), publish("pull_request", "a", 0, "b1", "", "fail"),
		}, Summary{Reviews: 1, Failed: 1}},
		{"replay of a review that landed", []map[string]any{
			run, end("a", 1, "b1", "ok"), publish("merge", "a", 1, "b1", "", "ok"),
			run, end("a", 1, "b1", "ok"), publish("merge", "a", 1, "b1", "claude", "conflict"),
		}, Summary{Reviews: 1, OK: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stream []byte
			at := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
			for i, ev := range tt.events {
				ev["ts"] = at.Add(time.Duration(i) * time.Second)
				line, err := json.Marshal(ev)
				if err != nil {
					t.Fatal(err)
				}
				stream = append(append(stream, line...), '\n')
			}
			path := filepath.Join(t.TempDir(), "run.jsonl")
			if err := os.WriteFile(path, stream, 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := summarizeFile("run", path)
			if err != nil {
				t.Fatal(err)
			}
			got := Summary{Reviews: s.Reviews, OK: s.OK, Failed: s.Failed, Timeouts: s.Timeouts, Skipped: s.Skipped,
				Conflicts: s.Conflicts, Interrupted: s.Interrupted, Other: s.Other}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("rebuilt row counts %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The counterpart of the replay case above, and the one a review scheduled
// twice depends on. A weighted review is one name on the schedule twice, so
// one loop runs it twice, and in place the two passes share every field the
// summary's key is built from: a directory, a loop, a review, and an empty
// branch. The key alone cannot tell them apart, and folding them together
// reports a run that did less than it did, with one pass's tokens and lines
// and failure status missing from the row the budget and the exit code
// reconcile with.
func TestSummarizeFileCountsAWeightedReviewTwice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	at := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(at)
	j, err := Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": at, "version": "test"})
	// Both passes sit in one loop of one process, in place, so nothing but
	// the instant separates them.
	for i, pass := range []struct {
		tokens, ins, del int
	}{{100, 3, 1}, {200, 7, 2}} {
		ts := at.Add(time.Duration(i) * time.Minute)
		j.Write(map[string]any{"ev": "review_start", "ts": ts, "dir": "/w",
			"loop": 1, "review": "sec-review"})
		j.Write(map[string]any{"ev": "review_end", "ts": ts, "dir": "/w",
			"loop": 1, "review": "sec-review", "status": "ok",
			"tokens": pass.tokens, "ins": pass.ins, "del": pass.del})
	}
	j.Flush()
	j.CloseQuiet()

	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 2 || s.OK != 2 {
		t.Fatalf("a weighted review's two passes were folded into one: %+v", s)
	}
	if s.Tokens != 300 {
		t.Errorf("tokens = %d, want both passes' 300", s.Tokens)
	}
	if !s.LinesMeasured || s.Ins != 10 || s.Del != 3 {
		t.Errorf("lines = +%d -%d measured=%t, want +10 -%d from both passes",
			s.Ins, s.Del, s.LinesMeasured, 3)
	}
}

// The replay guard the weighted pass has to sit beside. A hot reload execs a
// successor that appends its own run_start to the same journal and re-runs
// whatever its predecessor was interrupted on, so the key repeats from a
// process of its own, stamped later than the ending that already claimed it.
// That is the one repeat that is not a second review, and it has to keep
// counting once: the run did that review once, and the row the budget and the
// exit code reconcile with cannot carry it twice.
func TestSummarizeFileCountsAReplayedEndingOnceAcrossProcesses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	at := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(at)
	j, err := Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	// The predecessor's loop, then the successor's: a run_start between them,
	// and the ending re-stamped because it is a new launch in a new process.
	j.Write(map[string]any{"ev": "run_start", "ts": at, "version": "test"})
	j.Write(map[string]any{"ev": "review_end", "ts": at, "dir": "/w", "loop": 1,
		"review": "sec-review", "status": "ok", "tokens": 100})
	j.Write(map[string]any{"ev": "run_start", "ts": at.Add(time.Hour), "version": "test"})
	j.Write(map[string]any{"ev": "review_end", "ts": at.Add(time.Hour), "dir": "/w",
		"loop": 1, "review": "sec-review", "status": "ok", "tokens": 100})
	j.Flush()
	j.CloseQuiet()

	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 1 || s.OK != 1 {
		t.Fatalf("a successor's replayed ending was counted as a second review: %+v", s)
	}
	if s.Tokens != 100 {
		t.Errorf("tokens = %d, want the replayed ending's 100 counted once", s.Tokens)
	}
}

func TestSummarizeFileTalliesReviewStatuses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	// One event per review: the summary counts a repeated review_end key
	// once, so seven events that named the same review would be one review.
	// The last carries no status at all: an ending cut short, or one written
	// before the outcome was named. It is not a pass.
	for i, e := range []map[string]any{
		{"ev": "review_end", "status": "ok"},
		{"ev": "review_end", "status": "fail"},
		{"ev": "review_end", "status": "timeout"},
		{"ev": "review_end", "status": "skipped"},
		{"ev": "review_end", "status": "conflict"},
		{"ev": "review_end", "status": "interrupted"},
		{"ev": "review_end"},
	} {
		e["review"] = fmt.Sprintf("review-%d", i)
		j.Write(e)
	}
	j.Flush()
	j.CloseQuiet()

	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 7 || s.OK != 1 || s.Failed != 1 || s.Timeouts != 1 || s.Skipped != 1 || s.Conflicts != 1 {
		t.Fatalf("status tally wrong: %+v", s)
	}
	if s.Folded {
		t.Fatal("a row rebuilt from a journal folded timeouts into failed")
	}
	if s.Other != 1 {
		t.Fatalf("a status-less ending was not counted as unrecognized: %+v", s)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["interrupted"]) != "1" {
		t.Fatalf("interrupted count missing from recovered summary: %s", data)
	}
}

// A review_end with no status is not a pass. The switch used to fold the
// empty string in beside "ok", so an ending cut short by a power cut, or one
// written before the outcome was named, put a review in the OK column of
// `gauntlet runs` that nothing ever recorded passing. Every path that decides
// a status publishes one, so an empty one reaches the summary only from a
// journal that is damaged or older than the field; neither is a result. It
// lands in other with the statuses this build does not recognize, which is
// what keeps Reviews reconciling against the buckets and stops the row
// claiming a clean sweep.
func TestSummarizeFileDoesNotCountAMissingStatusAsAPass(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	at := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(at)
	j, err := Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": at, "version": "test"})
	// One real pass beside the ending that never named its outcome, so the
	// row is two reviews and the FAILED column still explains the second.
	j.Write(map[string]any{"ev": "review_end", "ts": at, "dir": "/w", "loop": 1,
		"review": "sec-review", "status": "ok"})
	j.Write(map[string]any{"ev": "review_end", "ts": at, "dir": "/w", "loop": 1,
		"review": "cut-review"})
	j.Flush()
	j.CloseQuiet()

	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.OK != 1 {
		t.Fatalf("a review_end with no status was counted as a pass: %+v", s)
	}
	if s.Other != 1 {
		t.Fatalf("a review_end with no status did not reconcile into other: %+v", s)
	}
	// The invariant the whole switch exists to keep: every review the row
	// counts sits in exactly one bucket, so FAILED explains the exit code.
	if s.Reviews != s.OK+s.Failed+s.Timeouts+s.Skipped+s.Conflicts+s.Interrupted+s.Other {
		t.Fatalf("the row does not reconcile against its own buckets: %+v", s)
	}
}

// Isolated reviews publish line counts on merge, not review_end. Sequential
// reviews put them on review_end. Summing both would double-count neither
// shape if the other field is absent, and a --merge-into event carries none.
func TestSummarizeFileTakesIsolatedLinesFromMerge(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	ins, del := 7, 2
	j.Write(map[string]any{"ev": "review_end", "dir": "/w", "review": "sec-review", "status": "ok"})
	j.Write(map[string]any{
		"ev": "merge", "dir": "/w", "review": "sec-review", "status": "ok",
		"ins": ins, "del": del,
	})
	j.Write(map[string]any{"ev": "merge", "dir": "/w", "review": "main", "status": "ok"})
	j.Flush()
	j.CloseQuiet()

	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 1 || s.OK != 1 || s.Ins != ins || s.Del != del {
		t.Fatalf("isolated lines should come from merge once: %+v", s)
	}
}

// Stacked PR reviews publish line counts on pull_request, not review_end.
func TestSummarizeFileTakesIsolatedLinesFromPullRequest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	ins, del := 12, 4
	j.Write(map[string]any{"ev": "review_end", "dir": "/w", "review": "sec-review", "status": "ok"})
	j.Write(map[string]any{
		"ev": "pull_request", "dir": "/w", "review": "sec-review", "status": "ok",
		"ins": ins, "del": del,
	})
	j.Flush()
	j.CloseQuiet()

	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 1 || s.OK != 1 || s.Ins != ins || s.Del != del {
		t.Fatalf("stacked PR lines should come from pull_request: %+v", s)
	}
}

// An isolated review publishes its own diffstat on review_end *and* on the
// merge (or pull_request) that landed it, both under the same
// {dir, review, branch, loop} key: publishReviewEnd and publishMerge (and
// publishPullRequest) attach the same res.Ins/res.Del. The two are separate
// tallies in summarizeFile (the review case adds unconditionally, the
// publication case adds under its own `counted` map), so the same diff is
// summed once per event and a --jobs run reports twice the lines it changed.
// The publications exist for the sequential shape, where review_end carries
// none, so the fix is to let review_end's own figures claim the key and a
// publication that repeats them add nothing.
func TestSummarizeFileCountsAnIsolatedDiffOnceWhenBothEventsCarryIt(t *testing.T) {
	for _, tc := range []struct{ name, ev string }{
		{"merge", "merge"},
		{"pull_request", "pull_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("GAUNTLET_HOME", home)

			now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
			id := NewRunID(now)
			j, err := Open(id, now)
			if err != nil {
				t.Fatal(err)
			}
			ins, del := 7, 2
			// Exactly what the runner writes for one isolated review that
			// changed something and merged cleanly.
			j.Write(map[string]any{"ev": "review_end", "dir": "/w", "loop": 1,
				"review": "sec-review", "branch": "rev-1", "status": "ok",
				"ins": ins, "del": del})
			j.Write(map[string]any{"ev": tc.ev, "dir": "/w", "loop": 1,
				"review": "sec-review", "branch": "rev-1", "status": "ok",
				"ins": ins, "del": del})
			j.Flush()
			j.CloseQuiet()

			s, err := summarizeFile(id, j.path)
			if err != nil {
				t.Fatal(err)
			}
			if s.Ins != ins || s.Del != del {
				t.Fatalf("an isolated diff was counted more than once: ins=%d del=%d, want %d/%d: %+v",
					s.Ins, s.Del, ins, del, s)
			}
		})
	}
}

func TestHistorySurvivesADeletedIndex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	ins, del := 12, 3
	j.Write(map[string]any{
		"ev": "review_end", "dir": "/w/one", "review": "sec-review",
		"status": "ok", "ins": ins, "del": del,
	})
	if err := j.Close(Summary{Dirs: []string{"/w/one"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(indexPath()); err != nil {
		t.Fatal(err)
	}

	got, err := History("/w/one")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 || h.Changed != 1 {
		t.Fatalf("history after a deleted index = %+v", h)
	}
}

// Two processes that flushed then died before Close must both list.
// Recovering only the newest journal would hide the older crash until
// something deleted the index.
func TestRecentIndexesTheWholeUnindexedTail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	first := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	idA := closedRun(t, first, "/a", "--once")

	second := time.Date(2026, 8, 25, 14, 0, 0, 0, time.UTC)
	idB := orphanRun(t, second, "/b", "doc-review")

	third := time.Date(2026, 8, 25, 15, 0, 0, 0, time.UTC)
	idC := orphanRun(t, third, "/c", "sec-review")

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 3 {
		t.Fatalf("both unindexed journals should list: %+v", runs)
	}
	if runs[0].RunID != idC || runs[1].RunID != idB || runs[2].RunID != idA {
		t.Fatalf("want newest crash, older crash, then the closed run: %+v", runs)
	}
	if runs[0].OK != 1 || len(runs[0].Dirs) != 1 || runs[0].Dirs[0] != "/c" {
		t.Fatalf("newest orphan summary wrong: %+v", runs[0])
	}
	if runs[1].OK != 1 || len(runs[1].Dirs) != 1 || runs[1].Dirs[0] != "/b" {
		t.Fatalf("older orphan summary wrong: %+v", runs[1])
	}
	if !slices.Equal(runs[2].Args, []string{"--once"}) {
		t.Fatalf("appending the tail must not rebuild the healthy rows: %+v", runs[2])
	}
}

// A crash that is not at the tail, because a later run Closed, used to stay
// off the listing: the repair compared only the newest journal to the
// newest index row, and that later Close made them match.
func TestRecentIndexesAHoleBehindALaterClose(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	first := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	idA := closedRun(t, first, "/a", "--once")

	second := time.Date(2026, 8, 25, 14, 0, 0, 0, time.UTC)
	idB := orphanRun(t, second, "/b", "doc-review")

	third := time.Date(2026, 8, 25, 15, 0, 0, 0, time.UTC)
	idC := NewRunID(third)
	jC, err := Open(idC, third)
	if err != nil {
		t.Fatal(err)
	}
	jC.Write(map[string]any{
		"ev": "run_start", "ts": third, "dir": "/c", "version": "test",
	})
	if err := jC.Close(Summary{
		Dirs: []string{"/c"}, Start: third, End: third, Args: []string{"--tui"},
		ExitCode: new(0),
	}); err != nil {
		t.Fatal(err)
	}

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 3 {
		t.Fatalf("the crashed run behind a later close should list: %+v", runs)
	}
	if runs[0].RunID != idC || runs[1].RunID != idB || runs[2].RunID != idA {
		t.Fatalf("want closed newest, the hole, then the older close: %+v", runs)
	}
	if runs[1].OK != 1 || len(runs[1].Dirs) != 1 || runs[1].Dirs[0] != "/b" {
		t.Fatalf("hole summary wrong: %+v", runs[1])
	}
	if !slices.Equal(runs[0].Args, []string{"--tui"}) {
		t.Fatalf("the later close row must keep its args: %+v", runs[0])
	}
	if !slices.Equal(runs[2].Args, []string{"--once"}) {
		t.Fatalf("appending the hole must not rebuild the healthy rows: %+v", runs[2])
	}
}

// A Close that cannot append the index row must not mark the run indexed:
// the next Close is the retry, and without it the run stays off the listing
// until something else recovers the journal.
func TestCloseRetriesAFailedIndexWrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": now, "dir": "/repo"})
	j.Flush()

	if err := os.Mkdir(indexPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{
		Dirs: []string{"/repo"}, Args: []string{"--once"}, Start: now, End: now,
		OK: 1, Reviews: 1, ExitCode: new(1),
	}); err == nil {
		t.Fatal("index write should fail while the path is a directory")
	}
	if err := os.Remove(indexPath()); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{
		Dirs: []string{"/repo"}, Args: []string{"--once"}, Start: now, End: now,
		OK: 1, Reviews: 1, ExitCode: new(1),
	}); err != nil {
		t.Fatalf("retry should index the run: %v", err)
	}

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RunID != id {
		t.Fatalf("retried close should list the run: %+v", runs)
	}
	if !slices.Equal(runs[0].Args, []string{"--once"}) || runs[0].ExitCode == nil || *runs[0].ExitCode != 1 {
		t.Fatalf("retried close should keep the close row: %+v", runs[0])
	}
}

// A rebuild of a missing index and a Close racing each other must not let
// the rename overwrite the Close row. Args and ExitCode live only there.
func TestIndexRebuildDoesNotDropAConcurrentClose(t *testing.T) {
	for range 30 {
		home := t.TempDir()
		t.Setenv("GAUNTLET_HOME", home)

		first := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
		idA := NewRunID(first)
		jA, err := Open(idA, first)
		if err != nil {
			t.Fatal(err)
		}
		if err := jA.Close(Summary{
			Dirs: []string{"/a"}, Start: first, End: first, Args: []string{"--once"},
			ExitCode: new(0),
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(indexPath()); err != nil {
			t.Fatal(err)
		}

		second := time.Date(2026, 8, 25, 14, 0, 0, 0, time.UTC)
		idB := NewRunID(second)
		jB, err := Open(idB, second)
		if err != nil {
			t.Fatal(err)
		}
		jB.Write(map[string]any{"ev": "run_start", "ts": second, "dir": "/b"})
		jB.Flush()

		var wg sync.WaitGroup
		wg.Go(func() { _, _ = Recent(10) })
		wg.Go(func() {
			_ = jB.Close(Summary{
				Dirs: []string{"/b"}, Start: second, End: second,
				Args: []string{"--jobs", "2"}, ExitCode: new(2),
			})
		})
		wg.Wait()

		runs, err := Recent(10)
		if err != nil {
			t.Fatal(err)
		}
		var b Summary
		found := false
		for _, r := range runs {
			if r.RunID == idB {
				b = r
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("closed run missing after rebuild race: %+v", runs)
		}
		if !slices.Equal(b.Args, []string{"--jobs", "2"}) || b.ExitCode == nil || *b.ExitCode != 2 {
			t.Fatalf("Close row lost to rebuild: %+v", b)
		}
	}
}

func TestRebuildIndexSkipsACorruptJournal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(now)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "review_end", "dir": "/repo", "status": "ok"})
	if err := j.Close(Summary{Dirs: []string{"/repo"}, Start: now, End: now}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(home, "runs", "2026-08-25", "20260825T120000Z-0001.jsonl")
	if err := os.WriteFile(bad, []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(indexPath()); err != nil {
		t.Fatal(err)
	}

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("corrupt journal still lists as a row, good one must remain: %+v", runs)
	}
	var found bool
	for _, r := range runs {
		if r.RunID == id && r.OK == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("the readable journal vanished next to a corrupt one: %+v", runs)
	}
}

func TestSummaryDurationPrefersMeasuredElapsed(t *testing.T) {
	start := time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)
	// US spring-forward is 2:00 local this morning; a wall-clock End two
	// hours later is not the run's duration. The process measured 90 minutes
	// on its monotonic clock, and that is what the listing must print even
	// if NTP also stepped the wall clock forward during the run.
	s := Summary{
		Start:   start,
		End:     start.Add(3 * time.Hour),
		Elapsed: (90 * time.Minute).Seconds(),
	}
	d, ok := s.Duration()
	if !ok || d != 90*time.Minute {
		t.Fatalf("Duration() = %s, %v; want 90m, true", d, ok)
	}
}

func TestSummaryDurationRejectsUnrepresentableElapsed(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// A corrupt elapsed is missing, not a reason to print the wall-clock
	// span as the measured length: only a row with no elapsed at all falls
	// back, and that case is TestSummaryDurationFallsBackToInstants.
	for _, elapsed := range []float64{math.Inf(1), math.Inf(-1), math.NaN(), 1e20, -5} {
		s := Summary{Start: start, End: start.Add(time.Hour), Elapsed: elapsed}
		if d, ok := s.Duration(); ok {
			t.Fatalf("Duration() with elapsed %g = %s, true; want missing", elapsed, d)
		}
	}
}

// TestSummaryDurationRoundTripsMeasuredElapsed pins the writer/reader pair:
// a Duration the process measured, stored as float64 seconds, reads back as
// that Duration. 1ns is the smallest nonzero report a writer can make (see
// humanize.Seconds), and 1.001s is the value whose float64 product lands
// just below the measured nanoseconds and truncates a nanosecond short
// unless Seconds rounds.
func TestSummaryDurationRoundTripsMeasuredElapsed(t *testing.T) {
	for _, want := range []time.Duration{
		time.Nanosecond,
		1001 * time.Millisecond,
		123456789 * time.Nanosecond,
		time.Hour + time.Nanosecond,
		90 * time.Minute,
	} {
		s := Summary{Elapsed: want.Seconds()}
		if got, ok := s.Duration(); !ok || got != want {
			t.Fatalf("Duration() from %v seconds = %v, %v; want %v, true", s.Elapsed, got, ok, want)
		}
	}
}

func TestSummaryDurationFallsBackToInstants(t *testing.T) {
	est := time.FixedZone("EST", -5*3600)
	edt := time.FixedZone("EDT", -4*3600)
	// 01:30 EST -> 03:30 EDT is one hour of instants: 02:00 EST does not
	// exist on 2026-03-08. Subtracting clock faces would report two hours.
	start := time.Date(2026, 3, 8, 1, 30, 0, 0, est)
	end := time.Date(2026, 3, 8, 3, 30, 0, 0, edt)
	s := Summary{Start: start, End: end}
	d, ok := s.Duration()
	if !ok || d != time.Hour {
		t.Fatalf("Duration() = %s, %v; want 1h across the spring-forward gap", d, ok)
	}
}

func TestSummaryDurationMissingWhenClockSteppedBack(t *testing.T) {
	start := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)
	s := Summary{Start: start, End: start.Add(-time.Hour)}
	if d, ok := s.Duration(); ok {
		t.Fatalf("a wall-clock step back reported %s as a duration", d)
	}
	if d, ok := (Summary{}).Duration(); ok {
		t.Fatalf("a zero summary reported %s as a duration", d)
	}
}

// A non-finite elapsed cannot be marshaled to JSON, so a row carrying one
// must still be written, with the span absent, instead of failing the append
// or aborting the rewrite: one poisoned row is missing data, not a lost run.
func TestIndexWritesDropNonFiniteElapsed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	for _, elapsed := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		id := fmt.Sprintf("run-%v", elapsed)
		if err := appendIndex(Summary{RunID: id, Elapsed: elapsed}); err != nil {
			t.Fatalf("appendIndex(elapsed %v): %v", elapsed, err)
		}
		rows, err := Recent(10)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range rows {
			if r.RunID == id {
				found = true
				if r.Elapsed != 0 || math.IsNaN(r.Elapsed) || math.IsInf(r.Elapsed, 0) {
					t.Errorf("appended row %s elapsed = %v, want absent (0)", id, r.Elapsed)
				}
			}
		}
		if !found {
			t.Fatalf("Recent after appendIndex(%v) = %+v, want row %s", elapsed, rows, id)
		}
		if err := writeIndex([]Summary{{RunID: id, Elapsed: elapsed}}); err != nil {
			t.Fatalf("writeIndex(elapsed %v): %v", elapsed, err)
		}
		rows, err = Recent(10)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].Elapsed != 0 {
			t.Fatalf("Recent after writeIndex(%v) = %+v, want the one row with absent elapsed", elapsed, rows)
		}
	}
}

func TestWriteIndexCleansStaleTemps(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	stale := filepath.Join(home, ".index.jsonl-stale")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	if err := writeIndex([]Summary{{RunID: "test-run"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale index temp file %s still exists", stale)
	}
}

// A run killed before Close has no outcome. The rebuilt row must say so
// rather than serialize the zero value, which is the success code.
func TestReconstructedRowRecordsNoExitCode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Now()
	j, err := Open("20260101T000000Z-abcd", now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": now, "version": "test"})
	j.Write(map[string]any{"ev": "review_end", "ts": now, "status": "ok", "ins": 3, "del": 1})
	j.CloseQuiet()

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("rebuilt runs = %d, want 1", len(runs))
	}
	if runs[0].ExitCode != nil {
		t.Errorf("a run that never closed reports exit %d, want none", *runs[0].ExitCode)
	}
	if !runs[0].LinesMeasured {
		t.Error("a run whose events carry ins was counted, want LinesMeasured")
	}
	if runs[0].Ins != 3 || runs[0].Del != 1 {
		t.Errorf("lines = +%d/-%d, want +3/-1", runs[0].Ins, runs[0].Del)
	}
}

// A run with no attributable line counts (git missing, or concurrent reviews
// sharing a tree) must not be listed as +0/-0.
func TestReconstructedRowWithoutLinesIsUnmeasured(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Now()
	j, err := Open("20260101T000000Z-abcd", now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": now})
	j.Write(map[string]any{"ev": "review_end", "ts": now, "status": "ok"})
	j.CloseQuiet()

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("rebuilt runs = %d, want 1", len(runs))
	}
	if runs[0].LinesMeasured {
		t.Error("no event carried ins, want LinesMeasured false")
	}
}

// A status this build does not know is neither a pass nor silence: every
// review counted has to land in exactly one bucket, or the FAILED column
// stops explaining the exit code.
func TestReconstructedRowBucketsUnknownStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	now := time.Now()
	j, err := Open("20260101T000000Z-abcd", now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": now})
	j.Write(map[string]any{"ev": "review_end", "ts": now, "status": "wedged"})
	j.CloseQuiet()

	runs, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("rebuilt runs = %d, want 1", len(runs))
	}
	got := runs[0]
	if got.OK != 0 || got.Failed != 0 || got.Other != 1 {
		t.Errorf("unknown status bucketed as ok=%d failed=%d other=%d, want 0/0/1",
			got.OK, got.Failed, got.Other)
	}
	if got.Reviews != got.OK+got.Failed+got.Timeouts+got.Skipped+got.Conflicts+got.Interrupted+got.Other {
		t.Errorf("reviews = %d, buckets do not account for it", got.Reviews)
	}
}

// FuzzDecodeEvents covers the two decoders a run journal is read through:
// indexEvent, which summarizesFile turns into a Summary, and historyEvent,
// which History counts from. Both read a file a killed process left half
// written, so the pair assertions matter: a field that drifts between the two
// structs (a wrong JSON tag, a widened type) makes the history signal disagree
// with the summary without either reader reporting a problem.
func FuzzDecodeEvents(f *testing.F) {
	seeds := []string{
		`{"ev":"run_start","ts":"2026-08-25T12:00:00Z","dir":"a","version":"1.0.0","agents":["claude"]}`,
		`{"ev":"review_end","ts":"2026-08-25T12:01:00Z","dir":"a","review":"sec","status":"ok","ins":3,"del":1,"tokens":900}`,
		`{"ev":"review_end","dir":"a","review":"sec","status":"weird","ins":-4,"del":-4,"tokens":-1}`,
		`{"ev":"loop_end"}` + "\n" + `{"ev":"merge","ins":10,"del":2}`,
		`{"ev":"pull_request","dir":"a","review":"sec","status":"ok","ins":1,"del":0}`,
		`{"ev":"run_start","ts":"bogus"}`,
		`{"ev":` + "\n" + `{"ev":"review_end","status":"conflict"}`,
		"{\"ev\":\"review_end\"}\n\nnot json\n{\"ev\":",
		"",
		strings.Repeat("{\"ev\":\"review_end\",\"status\":\"timeout\"}\n", 40),
		strings.Repeat("{\"a\":", 200) + strings.Repeat("}", 200),
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "events.jsonl")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}

		// A journal is read to tell the operator what happened. A torn
		// tail, a hand edit, or a line from a newer version must not fail
		// the listing: the readers skip what they cannot decode.
		s, err := summarizeFile("fuzz", path)
		if err != nil {
			t.Fatalf("summarizeFile rejected a journal: %v", err)
		}
		if s.RunID != "fuzz" || s.Path != path {
			t.Fatalf("summary lost its identity: %+v", s)
		}

		// Every review_end lands in one status bucket, so the buckets can
		// never account for more reviews than ran. A status from a newer
		// journal counts a review and no bucket, which is the other bound.
		if bucketed := s.OK + s.Failed + s.Timeouts + s.Skipped + s.Conflicts + s.Interrupted; bucketed > s.Reviews {
			t.Fatalf("buckets %d exceed reviews %d: %+v", bucketed, s.Reviews, s)
		}
		seen := map[string]bool{}
		for _, d := range s.Dirs {
			if seen[d] {
				t.Fatalf("dir %q counted twice: %+v", d, s.Dirs)
			}
			seen[d] = true
		}

		// The counts above come from indexEvent. History reads the same
		// lines as historyEvent; the two must see one event.
		var index indexEvent
		var historyLine historyEvent
		// Reviews are counted per execution, not per line: the summary
		// drops a review_end that repeats a claimed key, so the oracle has
		// to claim keys to compare against it. Loops have no such
		// rule, and a successor that restarts numbering at 1 really did
		// run a second loop, so those stay a line count.
		ended := map[layerKey]claim{}
		decoded, reviews, loops, proc := 0, 0, 0, 0
		if err := eventsFile(path, nil, func(line []byte) {
			decoded++
			index = indexEvent{}
			historyLine = historyEvent{}
			if err := json.Unmarshal(line, &index); err != nil {
				return
			}
			if err := json.Unmarshal(line, &historyLine); err != nil {
				t.Fatalf("indexEvent decoded what historyEvent cannot: %q", line)
			}
			if index.Ev != historyLine.Ev || index.Dir != historyLine.Dir ||
				index.Review != historyLine.Review || index.Status != historyLine.Status ||
				lines(index.Ins) != historyLine.Ins || lines(index.Del) != historyLine.Del {
				t.Fatalf("decoders disagree on %q: %+v vs %+v", line, index, historyLine)
			}
			switch index.Ev {
			case "review_end":
				key := layerKey{dir: index.Dir, review: index.Review,
					branch: index.Branch, loop: index.Loop}
				if claimEnding(ended, key, proc, index.TS) {
					reviews++
				}
			case "run_start":
				proc++
			case "loop_end":
				loops++
				maps.DeleteFunc(ended, func(k layerKey, _ claim) bool { return k.dir == index.Dir })
			}
		}); err != nil {
			t.Fatalf("eventsFile rejected a journal: %v", err)
		}
		if reviews != s.Reviews {
			t.Fatalf("summary counts %d reviews, the event stream holds %d: %+v", s.Reviews, reviews, s)
		}
		if loops != s.Loops {
			t.Fatalf("summary counts %d loops, the event stream holds %d: %+v", s.Loops, loops, s)
		}
		if decoded == 0 && (s.Reviews != 0 || s.Loops != 0 || len(s.Dirs) != 0 || s.Version != "" || len(s.Agents) != 0) {
			t.Fatalf("summary built from a journal with no lines: %+v", s)
		}
	})
}

// A run that is still going can be listed before it Closes: any other
// process reading the history reconstructs the missing row from the journal
// on disk. When the run then Closes, the index must still hold one row for
// it, carrying the Close's own fields, or a second execution of the same
// ending leaves a duplicate that only dedupeRunIDs hides from the listing.
func TestIndexHoldsOneRowWhenAStillRunningRunCloses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	start := time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)
	id := NewRunID(start)
	j, err := Open(id, start)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{
		"ev": "run_start", "ts": start, "dir": "/live", "version": "test",
	})
	j.Write(map[string]any{
		"ev": "review_end", "ts": start.Add(time.Minute), "dir": "/live",
		"review": "doc-review", "status": "ok", "loop": 1,
	})
	j.Flush()

	// A second process reads the history while the run is still in flight.
	if _, err := Recent(10); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{
		Dirs: []string{"/live"}, Start: start, End: start, Args: []string{"--once"},
		ExitCode: new(0),
	}); err != nil {
		t.Fatal(err)
	}

	rows := indexRows(t)
	if len(rows) != 1 {
		t.Fatalf("index rows = %d, want 1: %+v", len(rows), rows)
	}
	if rows[0].RunID != id {
		t.Fatalf("index row run = %q, want %q", rows[0].RunID, id)
	}
	if rows[0].ExitCode == nil || *rows[0].ExitCode != 0 {
		t.Errorf("the row must be the Close's own, not the reconstruction: %+v", rows[0])
	}
	if !slices.Equal(rows[0].Args, []string{"--once"}) {
		t.Errorf("args = %v, want the Close's own", rows[0].Args)
	}
}

// indexRows reads the index file itself, not the listing: the listing dedupes
// by run id, which is exactly what these tests must not rely on.
func indexRows(t *testing.T) []Summary {
	t.Helper()
	data, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	var rows []Summary
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var s Summary
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			t.Fatalf("decode index row %q: %v", line, err)
		}
		rows = append(rows, s)
	}
	return rows
}

// The duplicate check reads the index as a stream rather than as one buffer,
// so the cases a whole-file read used to hide have to hold: a row that does
// not decode survives the rewrite, a row longer than the read buffer is
// still read, and the dropped row is replaced where the run's other rows are
// left in the order the file had them.
func TestIndexRewriteKeepsUnreadableAndOversizedRows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	start := time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)
	id := NewRunID(start)
	j, err := Open(id, start)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": start, "dir": "/live", "version": "test"})

	// A row longer than the streaming buffer, and a row that is not JSON.
	long := Summary{RunID: "long-" + strings.Repeat("x", indexBufBytes*2), Start: start}
	longLine, err := json.Marshal(long)
	if err != nil {
		t.Fatal(err)
	}
	rows := []string{
		`{"run_id":"older","start":"2026-09-01T10:00:00Z"}`,
		"{not json at all",
		string(longLine),
		`{"run_id":"` + id + `","start":"2026-09-02T10:00:00Z"}`,
		`{"run_id":"newer","start":"2026-09-03T10:00:00Z"}`,
	}
	if err := os.WriteFile(indexPath(), []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{Start: start, End: start, ExitCode: new(0)}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	// The rows that named another run keep the order the file had them in,
	// and the Close's own row is the last one, replacing the one it dropped.
	want := []string{rows[0], rows[1], rows[2], rows[4]}
	if len(got) != len(want)+1 {
		t.Fatalf("index rows = %d, want %d: %q", len(got), len(want)+1, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %q, want %q", i, got[i], want[i])
		}
	}
	var last Summary
	if err := json.Unmarshal([]byte(got[len(got)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if last.RunID != id || last.ExitCode == nil || *last.ExitCode != 0 {
		t.Errorf("the closing row is not the Close's own: %+v", last)
	}
}

// The index lock is taken with LOCK_EX across processes, so a peer that never
// releases it would park every reader behind it. The acquisition is bounded
// instead, and the bound is visible as an error naming the lock file rather
// than as a wait with no end. The bound runs on the injected clock, so the
// test costs no real waiting and the retry count is fixed by that clock.
func TestIndexLockGivesUpOnAHeldLock(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	_, other := heldIndexLock(t)

	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	at := start
	polls := 0
	clock := func() time.Time { return at }
	sleep := func(d time.Duration) { polls++; at = at.Add(d) }

	err := lockIndex(int(other.Fd()), 10*time.Millisecond, clock, sleep)
	if err == nil {
		t.Fatal("a second acquisition succeeded while the lock was held")
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("the failure does not carry the cause: %v", err)
	}
	if !strings.Contains(err.Error(), indexLockPath()) {
		t.Errorf("the failure does not name the lock file: %v", err)
	}
	// The bound is 10ms and a poll is 50ms, so the first pause already
	// carries the clock past it: one poll, and no real time spent.
	if polls != 1 {
		t.Errorf("the wait polled %d times, want 1", polls)
	}
}

// A peer that releases mid-wait must not cost the waiter the lock: the retry
// after the pause takes it.
func TestIndexLockTakesALockReleasedWhileWaiting(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	holder, other := heldIndexLock(t)

	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	at := start
	clock := func() time.Time { return at }
	sleep := func(time.Duration) {
		holder.Close()
		at = at.Add(time.Millisecond)
	}

	if err := lockIndex(int(other.Fd()), time.Second, clock, sleep); err != nil {
		t.Fatalf("the lock released while waiting was not taken: %v", err)
	}
}

// A free lock is taken on the first attempt, so the bound only ever ends a
// wait that is genuinely contended.
func TestIndexLockTakesAFreeLock(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	fd, err := syscall.Open(indexLockPath(),
		syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return start }
	if err := lockIndex(fd, time.Second, clock, nil); err != nil {
		t.Fatalf("a free lock was not taken: %v", err)
	}
}

// The first run of an install creates index.jsonl, and the row it writes is
// durable only once the state root records the new file. A create that is not
// reported as one leaves the append unable to sync the directory, so a power
// cut drops a row the caller was told was written. The flag is what decides
// that, and a second open of the same file must report no create: a create
// reported for an existing file would sync a directory that has no entry to
// record, and the run that costs the most (the first, on a new install) is the
// one that has to be right.
func TestOpenIndexForAppendReportsTheCreate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	f, created, err := openIndexForAppend()
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Error("opening a missing index must report the create")
	}
	if _, err := f.WriteString("{\"run_id\":\"first\"}\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	again, created, err := openIndexForAppend()
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Error("opening an index that exists must not report a create")
	}
	if _, err := again.WriteString("{\"run_id\":\"second\"}\n"); err != nil {
		t.Fatal(err)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}

	// The append path has to stay an append: a second writer that truncated
	// would leave one row, and the listing would lose a run.
	rows := indexRows(t)
	if len(rows) != 2 {
		t.Fatalf("index rows = %d, want 2: %+v", len(rows), rows)
	}
}

// An append cut mid-line by a killed process leaves a fragment with no
// terminator. The next append must terminate it, not weld its row onto it:
// welded, both lines parse as neither, and the listing that rebuilds the
// welded run from its journal drops the fields only Close carries.
func TestAppendIndexTerminatesAPartialTail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)
	f, err := os.OpenFile(indexPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"run_id":"deadbeef`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	record(t, "20260825T100000Z-0002", base.Add(time.Hour))
	data, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatal(err)
	}
	var rows []Summary
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var s Summary
		if err := json.Unmarshal([]byte(line), &s); err == nil {
			rows = append(rows, s)
		}
	}
	if len(rows) != 2 {
		t.Fatalf("index rows = %d, want 2: %+v", len(rows), rows)
	}
	if rows[1].RunID != "20260825T100000Z-0002" || rows[1].ExitCode == nil {
		t.Errorf("the row after a partial tail is not the Close row: %+v", rows[1])
	}
}

// A run whose journal was cut mid-line by a power cut or a full disk can be
// resumed. Its next event must not be welded onto the fragment: that event is
// the run_start, and without it the review the resumed run replays counts as a
// second one.
func TestResumedJournalTerminatesAPartialTail(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	const id = "20260825T090000Z-0001"
	process := func(at time.Time) string {
		t.Helper()
		j, err := Open(id, at)
		if err != nil {
			t.Fatal(err)
		}
		j.Write(map[string]any{"ev": "run_start", "ts": at, "dir": "/repo"})
		j.Write(map[string]any{
			"ev": "review_end", "ts": at.Add(time.Minute), "dir": "/repo",
			"review": "bug", "loop": 1, "status": "ok",
		})
		if err := j.CloseQuiet(); err != nil {
			t.Fatal(err)
		}
		return j.path
	}
	path := process(base)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"ev":"log","te`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	process(base.Add(time.Hour))
	process(base.Add(2 * time.Hour))

	events, err := collect(id)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e["ev"].(string))
	}
	want := []string{"run_start", "review_end", "run_start", "review_end", "run_start", "review_end"}
	if !slices.Equal(kinds, want) {
		t.Errorf("events = %q, want %q", kinds, want)
	}
	s, err := summarizeFile(id, path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 1 {
		t.Errorf("one review replayed by a resumed run counts as %d", s.Reviews)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("\n\n")) {
		t.Errorf("a journal that ended on a whole line was given a blank one:\n%s", data)
	}
}

// A backup that has only been written has not been proven restorable. The
// archive docs/RUNS.md tells an operator to take is runs/ and pruned/ and
// nothing derived, unpacked into an empty directory and read through
// GAUNTLET_HOME. This is that drill, in the tree: a state tree restored from
// the archive alone lists its runs, rebuilds the index, agrees with itself, and
// still holds what the retention bound had put aside. It is also what pins
// "the journals are the source of truth" to something a restore can rely on.
func TestRestoredTreeListsWhatSurvived(t *testing.T) {
	live := t.TempDir()
	t.Setenv("GAUNTLET_HOME", live)
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	ids := []string{runIDFor(base, 1), runIDFor(base.Add(time.Hour), 2)}
	for i, id := range ids {
		j, err := Open(id, base.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		j.Write(map[string]any{
			"ev": "run_start", "ts": base.Add(time.Duration(i) * time.Hour),
			"dir": "/repo", "version": "test", "agents": []string{"claude"},
		})
		j.Write(map[string]any{
			"ev": "review_end", "ts": base.Add(time.Duration(i)*time.Hour + time.Minute),
			"dir": "/repo", "review": "sec-review", "status": "ok", "loop": 1,
		})
		if err := j.Close(Summary{
			Version: "test", Dirs: []string{"/repo"}, Agents: []string{"claude"},
			Start: base.Add(time.Duration(i) * time.Hour),
			End:   base.Add(time.Duration(i)*time.Hour + time.Minute),
			Loops: 1, Reviews: 1, OK: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// One run past the bound, so the archive has to carry a pruned journal as
	// well as a listed one: the quarantine is state too.
	if _, err := Prune(1); err != nil {
		t.Fatal(err)
	}
	quarantined, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(quarantined) != 1 {
		t.Fatalf("quarantine after Prune(1) = %v, want one run", quarantined)
	}

	restored := t.TempDir()
	for _, dir := range []string{"runs", "pruned"} {
		if _, err := os.Stat(filepath.Join(live, dir)); err != nil {
			continue
		}
		copyTree(t, filepath.Join(live, dir), filepath.Join(restored, dir))
	}
	if err := os.WriteFile(filepath.Join(live, "agents.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	copyTree(t, filepath.Join(live, "agents.json"), filepath.Join(restored, "agents.json"))
	// Nothing derived came along: no index.jsonl, no lock, no handoff. That is
	// the archive as documented, and the restore has to stand on the journals.
	t.Setenv("GAUNTLET_HOME", restored)
	if _, err := os.Stat(indexPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("restored tree came with a derived index: %v", err)
	}

	rows, err := Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("restored tree lists %d runs, want the one inside the bound: %+v", len(rows), rows)
	}
	if rows[0].RunID != ids[1] || rows[0].OK != 1 || rows[0].Version != "test" {
		t.Fatalf("restored row is not the run that was archived: %+v", rows[0])
	}
	if _, err := os.Stat(indexPath()); err != nil {
		t.Fatalf("the listing should have rebuilt the index: %v", err)
	}
	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Disagreed != 0 || st.Journals != 1 || st.Pruned != 1 {
		t.Fatalf("restored tree does not agree with itself: %+v", st)
	}
	held, err := Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || held[0] != quarantined[0] {
		t.Fatalf("the archive lost the quarantined run: %v, want %v", held, quarantined)
	}
	if err := Restore(held[0]); err != nil {
		t.Fatalf("the restored tree cannot restore what it archived: %v", err)
	}
	rows, err = Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("restored tree lists %d runs, want both: %+v", len(rows), rows)
	}
}

// copyTree copies a file or a directory tree, which is what a restore from an
// archive does to the state tree.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	fi, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, fi.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(dst, fi.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		copyTree(t, filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
	}
}

// FuzzRunIDPath covers the run-id boundary: a run id arrives from the command
// line and is joined into a path under the state tree, so ValidRunID is the
// only thing between a typed argument and a file the tool opens. The pair
// assertions are the point: an id ValidRunID accepts must derive a path that
// stays under the root and ends in the id itself, and an id it refuses must
// not be usable to name a file. shardFromRunID is in the same chain, since a
// shard is the other path segment the id contributes.
func FuzzRunIDPath(f *testing.F) {
	for _, seed := range []string{
		NewRunID(time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)),
		"20240229T120000Z-1",
		"20260230T131500Z-1",
		"20260825T131500Z-",
		"broken-run",
		"",
		".",
		"..",
		"../escape",
		"a/b",
		`a\b`,
		"with\x00nul",
		"~root",
		strings.Repeat("a", maxRunIDLen),
		strings.Repeat("a", maxRunIDLen+1),
		strings.Repeat("../", 40),
		"/etc/passwd",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, id string) {
		t.Setenv("GAUNTLET_HOME", t.TempDir())
		root := Home()
		if !filepath.IsAbs(root) {
			t.Fatalf("GAUNTLET_HOME did not resolve to an absolute root: %q", root)
		}

		shard := shardFromRunID(id)
		if shard != "" {
			// A shard is a date directory. Anything else is a path segment
			// the id invented, and locateRun would probe it as one.
			if _, err := time.Parse("2006-01-02", shard); err != nil {
				t.Fatalf("shardFromRunID(%q) = %q, which is not a date", id, shard)
			}
			if strings.ContainsAny(shard, `/\`) {
				t.Fatalf("shardFromRunID(%q) = %q, which is not one segment", id, shard)
			}
		}

		valid := ValidRunID(id)
		for _, path := range []string{quarantinePath(id), journalPath(id)} {
			if !valid {
				continue
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				t.Fatalf("path %q for id %q is not relative to %q: %v", path, id, root, err)
			}
			if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				t.Fatalf("valid id %q escaped %q as %q", id, root, path)
			}
			if want := id + ".jsonl"; filepath.Base(path) != want {
				t.Fatalf("path for id %q ends in %q, want %q", id, filepath.Base(path), want)
			}
		}

		// Restore is the one caller that moves a file by a path derived from
		// the id, so a refused id must be refused there too rather than
		// naming a source to rename.
		if !valid {
			if err := Restore(id); !errors.Is(err, ErrInvalidRunID) {
				t.Fatalf("Restore(%q) = %v, want ErrInvalidRunID", id, err)
			}
		}
	})
}

// The state root can resolve beside the reviewed tree (no usable HOME), so
// index.jsonl and a run journal are paths the repository controls. A plain
// os.Open on either follows a planted symlink and blocks forever on a planted
// FIFO, which for a node with no writer is never.
func TestIndexAndJournalReadsRefuseAPlantedFIFO(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	if err := os.MkdirAll(Home(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(indexPath(), 0o600); err != nil {
		t.Skipf("cannot make a fifo: %v", err)
	}
	// A read that blocked would hang the test rather than fail it, so each
	// answer is taken on its own goroutine and given a deadline.
	blocked := func(what string, read func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- read() }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("%s read a fifo standing where index.jsonl lives", what)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s blocked on a fifo", what)
		}
	}
	blocked("indexNamesRun", func() error {
		_, err := indexNamesRun("fifo-run")
		return err
	})
	blocked("readAllIndex", func() error {
		_, err := readAllIndex()
		return err
	})
}

func TestSummarizeFileRefusesAJournalSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	target := filepath.Join(t.TempDir(), "elsewhere.jsonl")
	if err := os.WriteFile(target, []byte(`{"ev":"run_start","ts":"2026-01-01T00:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(Home(), "link-run.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := summarizeFile("link-run", link); err == nil {
		t.Fatal("summarizeFile followed a symlink standing where a journal lives")
	}
}

// A shard the walk cannot open is one bad entry, not an empty history. Recent
// reports it beside the runs that did read rather than replacing them with an
// error, so a listing stays a listing and names what it missed.
func TestRecentKeepsTheRunsAJournalItCannotReadCostItOnlyThatOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	base := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	readable := NewRunID(base)
	if _, err := finishRun(readable, base, "/readable"); err != nil {
		t.Fatal(err)
	}
	// A different UTC day, so the shard that goes dark is not the one the
	// run that has to stay listed is filed in.
	elsewhere := base.Add(24 * time.Hour)
	shut := NewRunID(elsewhere)
	if _, err := finishRun(shut, elsewhere, "/shut"); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores mode bits, so a shard cannot be made unreadable here")
	}
	shard := filepath.Join(runsDir(), shardFromRunID(shut))
	if err := os.Chmod(shard, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shard, 0o700) })

	runs, err := Recent(10)
	if err == nil {
		t.Fatal("Recent hid the journal it could not read")
	}
	found := false
	for _, r := range runs {
		if r.RunID == readable {
			found = true
		}
	}
	if !found {
		t.Fatalf("Recent dropped the run that did read, returning %+v", runs)
	}
}

// History weights a review by the runs it has seen. A listing that came back
// short still weights by the runs that did read, and says the weighting is
// thin rather than answering as if the missing runs had never happened.
func TestHistoryWeighsByTheRunsItCouldRead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	base := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	id := NewRunID(base)
	j, err := Open(id, base)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": base, "dir": "/repo"})
	j.Write(map[string]any{
		"ev": "review_end", "ts": base.Add(time.Minute), "dir": "/repo",
		"review": "sec-review", "status": "ok", "ins": 3, "del": 1,
	})
	if err := j.Close(Summary{
		Version: "test", Dirs: []string{"/repo"},
		Start: base, End: base.Add(time.Minute), Loops: 1, Reviews: 1, OK: 1,
		Ins: 3, Del: 1, LinesMeasured: true,
	}); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores mode bits, so a shard cannot be made unreadable here")
	}
	// A different UTC day, so the shard that goes dark is not the one the
	// run under test is filed in.
	elsewhere := base.Add(24 * time.Hour)
	shut := NewRunID(elsewhere)
	if _, err := finishRun(shut, elsewhere, "/elsewhere"); err != nil {
		t.Fatal(err)
	}
	shard := filepath.Join(runsDir(), shardFromRunID(shut))
	if err := os.Chmod(shard, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shard, 0o700) })

	got, err := History("/repo")
	if err == nil {
		t.Fatal("History hid the listing failure behind a confident answer")
	}
	if got["sec-review"].Runs != 1 {
		t.Fatalf("History = %+v, want the run it could read", got)
	}
}

// A state directory restored somewhere else keeps the paths its rows recorded.
// Such a run is read by its id, and one that cannot be read is named.
func TestHistoryReadsARunWhosePathIsStale(t *testing.T) {
	old := filepath.Join(t.TempDir(), "old")
	t.Setenv("GAUNTLET_HOME", old)
	at := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	var ids []string
	for i := range 2 {
		start := at.Add(time.Duration(i) * time.Hour)
		j, err := Open(NewRunID(start), start)
		if err != nil {
			t.Fatal(err)
		}
		j.Write(map[string]any{"ev": "review_end", "ts": start, "dir": "/w", "review": "sec-review", "status": "ok"})
		if err := j.Close(Summary{Dirs: []string{"/w"}, Start: start, End: start}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, j.runID)
	}
	home := filepath.Join(filepath.Dir(old), "restored")
	if err := os.Rename(old, home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAUNTLET_HOME", home)
	if got, err := History("/w"); err != nil || got["sec-review"].Runs != 2 {
		t.Fatalf("History = %+v, %v, want both runs", got, err)
	}

	// A link is a journal no reader follows.
	replaceWithDeadLink(t, journalPath(ids[0]))
	got, err := History("/w")
	if err == nil || !strings.Contains(err.Error(), ids[0]) {
		t.Errorf("History = %v, want an error naming run %s", err, ids[0])
	}
	if got["sec-review"].Runs != 1 {
		t.Errorf("History = %+v, want the run it could read", got)
	}
}

// finishRun writes and closes a one-directory run so a listing has something
// to find.
func finishRun(id string, start time.Time, dir string) (Summary, error) {
	j, err := Open(id, start)
	if err != nil {
		return Summary{}, err
	}
	j.Write(map[string]any{"ev": "run_start", "ts": start, "dir": dir})
	s := Summary{
		Version: "test", Dirs: []string{dir},
		Start: start, End: start.Add(time.Minute),
		Loops: 1, Reviews: 1, OK: 1,
	}
	return s, j.Close(s)
}

// A wall clock that steps backwards during the wait (an NTP correction)
// must not extend the bound without end: the wait is an elapsed duration,
// accumulated from the sleeps, so the bound is reached even when the
// injected clock never advances past the deadline it started from.
func TestIndexLockGivesUpWhenTheClockStepsBackwards(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	_, other := heldIndexLock(t)

	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	at := start
	polls := 0
	clock := func() time.Time { return at }
	sleep := func(d time.Duration) {
		polls++
		at = at.Add(-time.Hour)
	}

	err := lockIndex(int(other.Fd()), 20*time.Millisecond, clock, sleep)
	if err == nil {
		t.Fatal("a second acquisition succeeded while the lock was held")
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("the failure does not carry the cause: %v", err)
	}
	if polls == 0 {
		t.Fatal("the wait never polled")
	}
}

// A clock that steps back 20s and then forward again must not discard the
// sleeps already spent: the 30s bound is reached from the accumulated
// sleeps once the reading returns, not reset to zero by it.
func TestIndexLockBoundSurvivesAStepBackAndReturn(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	_, other := heldIndexLock(t)
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	at := start
	polls := 0
	clock := func() time.Time { return at }
	sleep := func(d time.Duration) {
		polls++
		if polls == 1 {
			at = at.Add(-20 * time.Second)
		} else {
			at = at.Add(50 * time.Millisecond)
		}
	}
	err := lockIndex(int(other.Fd()), 30*time.Second, clock, sleep)
	if err == nil {
		t.Fatal("a second acquisition succeeded while the lock was held")
	}
	slept := time.Duration(polls) * indexLockPoll
	if slept > 30*time.Second {
		t.Fatalf("the wait ran %v of sleeps past its 30s bound", slept)
	}
}

// StateSubdirs is what doctor checks to decide whether history can be
// written: it must name exactly the runs and pruned directories a run
// creates, by base name. A swapped or invented entry makes doctor probe a
// directory the run never writes (or miss one it does) and report the
// history writable when a component chain is not a directory.
func TestStateSubdirsNamesRunsAndPruned(t *testing.T) {
	got := StateSubdirs()
	if len(got) != 2 || got[0] != "runs" || got[1] != "pruned" {
		t.Fatalf("StateSubdirs() = %v, want [runs pruned]", got)
	}
	if got[0] != filepath.Base(runsDir()) || got[1] != filepath.Base(prunedDir()) {
		t.Fatalf("StateSubdirs() = %v, want bases of %q and %q", got, runsDir(), prunedDir())
	}
	// Mutating the returned slice must not poison a later call.
	got[0] = "evil"
	if again := StateSubdirs(); again[0] != "runs" {
		t.Fatalf("StateSubdirs() after mutating a prior result = %v", again)
	}
}
