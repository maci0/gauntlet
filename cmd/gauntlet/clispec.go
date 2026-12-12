// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
)

// clispecVersion is the candidate this binary describes itself against.
// v0.3 is not frozen: the document names it so a consumer can read the
// contract, and nothing in the binary claims a badge.
const clispecVersion = "0.3"

// flaggedError is a usage failure whose envelope kind is narrower than usage.
// confirmation_bypass_arg is deliberately unset: that key promises every
// prompt refuses without a terminal, and not every prompt does.
type flaggedError struct {
	error
	kind string
	hint string
}

func (e flaggedError) Unwrap() error { return e.error }

// exitRecord is what the process-exit envelope is built from. run resets it
// on entry so one test's failure cannot leak into the next call. exitMu
// guards it: the checkpoint writer and the deferred envelope read it while
// a run's goroutines may still call failExit or noteExit, and resetExit on
// entry would otherwise race their writes.
type exitRecord struct {
	json bool
	kind string
	msg  string
	hint string
	// lastWrite is the most recent failExit sentence, kept even when
	// noteExit refuses to overwrite the first.
	lastWrite string
}

var (
	exitMu    sync.Mutex
	exitState exitRecord
)

func resetExit() {
	exitMu.Lock()
	exitState = exitRecord{}
	exitMu.Unlock()
}

func noteExit(kind, msg, hint string) {
	exitMu.Lock()
	defer exitMu.Unlock()
	if exitState.kind != "" {
		return
	}
	exitState.kind = kind
	exitState.msg = msg
	exitState.hint = hint
}

// replaceExit overwrites a noted exit. Only a later failure that happened
// after the noted one was printed may use it: the envelope is the last
// stderr line, so it has to name the failure that made the exit nonzero
// last, not the first warning on the way to it.
func replaceExit(kind, msg, hint string) {
	exitMu.Lock()
	defer exitMu.Unlock()
	exitState.kind = kind
	exitState.msg = msg
	exitState.hint = hint
}

// lastFailExit returns the most recent failExit sentence.
func lastFailExit() string {
	exitMu.Lock()
	defer exitMu.Unlock()
	return exitState.lastWrite
}

// failExit prints msg to stderr and records it as the JSON error of kind.
// Text mode still ends in the prose; JSON appends the same sentence as the
// last line of stderr instead of a generic "command failed" that names a
// different failure than the line above it.
func failExit(kind, msg string) int {
	fmt.Fprintln(os.Stderr, msg)
	exitMu.Lock()
	exitState.lastWrite = msg
	exitMu.Unlock()
	noteExit(kind, msg, "")
	switch kind {
	case "usage", "tty_required", "confirmation_required", "not_found", "conflict":
		return exitUsage
	case "locked":
		return exitLocked
	case "interrupted":
		return exitInterrupted
	default:
		return exitFail
	}
}

func (o *options) wantsJSON() bool { return o != nil && o.output == "json" }

// flagProbeSet is the one flagset jsonRequested consults. Building it
// registers ~70 flags; jsonRequested runs on the error path of every
// invocation before any parse, so rebuilding it per call only to ask
// "is this name boolean" is pure startup waste. The flagset is never
// parsed and never mutated after construction, so sharing it is safe.
var flagProbeSet = sync.OnceValue(func() *flag.FlagSet {
	fs, _ := buildFlagSet(&options{})
	return fs
})

// jsonRequested reports whether argv asked for JSON even when parsing did
// not finish. The envelope is owed whenever that request is visible. One
// dash and two are the same flag, the last --json and the last --output
// win, and a token that belongs to another flag is that flag's value.
// --output json still asks for JSON when a later --json=false only clears
// the alias, which is how the parsed flags resolve.
func jsonRequested(argv []string) bool {
	fs := flagProbeSet()
	var jsonSet, jsonOn, outputSet bool
	var output string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			break
		}
		if len(a) < 2 || a[0] != '-' {
			continue
		}
		dashes := 1
		if strings.HasPrefix(a, "--") {
			dashes = 2
		}
		body := a[dashes:]
		name, value, attached := strings.Cut(body, "=")
		// -ojson is the short flag with its value glued on. The flag parser
		// sees that form only after the attached value is split.
		if !attached && dashes == 1 && len(name) > 1 && name[0] < utf8.RuneSelf {
			if f := fs.Lookup(name[:1]); f != nil && !isBoolFlag(f) {
				name, value, attached = name[:1], name[1:], true
			}
		}
		switch name {
		case "json":
			jsonSet = true
			if !attached {
				jsonOn = true
			} else if v, err := strconv.ParseBool(value); err == nil {
				jsonOn = v
			}
		case "output", "o":
			v := value
			if !attached {
				if i+1 >= len(argv) {
					break
				}
				v = argv[i+1]
			}
			outputSet = true
			output = v
		}
		if takesNextArg(fs, name, attached) && i+1 < len(argv) {
			i++
		}
	}
	if outputSet && output == "json" {
		return true
	}
	return jsonSet && jsonOn
}

func kindForCode(code int) string {
	switch code {
	case exitUsage:
		return "usage"
	case exitLocked:
		return "locked"
	case exitInterrupted:
		return "interrupted"
	case exitFail:
		return "failed"
	default:
		return "internal"
	}
}

func defaultExitMessage(kind string, code int) string {
	switch kind {
	case "usage":
		return "usage error"
	case "failed":
		return "command failed"
	case "locked":
		return "another instance holds the lock"
	case "interrupted":
		return "interrupted"
	case "tty_required":
		return "a terminal is required"
	case "confirmation_required":
		return "confirmation required"
	case "internal":
		return "internal error"
	default:
		return fmt.Sprintf("exit %d", code)
	}
}

// writeExitEnvelope appends the structured error as the last line of stderr
// when the caller asked for JSON (exitState.json) and the process is failing.
// run defers it, so it fires after the ndjson flush defer above it: a flush
// failure printed in that defer ("cannot write JSON output") therefore lands
// before the envelope, which stays last. Text mode keeps the prose already
// written. Exit 0 writes nothing.
func writeExitEnvelope(code int) {
	exitMu.Lock()
	snap := exitState
	exitMu.Unlock()
	if code == 0 || !snap.json {
		return
	}
	kind := snap.kind
	if kind == "" {
		kind = kindForCode(code)
	}
	msg := snap.msg
	if msg == "" {
		msg = defaultExitMessage(kind, code)
	}
	msg = normalize.Sanitize(strings.ReplaceAll(msg, "\n", "; "))
	errObj := map[string]any{"kind": kind, "message": msg}
	if hint := normalize.Sanitize(snap.hint); hint != "" {
		errObj["hint"] = hint
	}
	enc := json.NewEncoder(os.Stderr)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"error": errObj})
}

// ndjsonText turns the review command's existing lines into one JSON object
// per line. The log file still receives the bytes that were written, because
// the wrapper sits on the console side of the tee.
type ndjsonText struct {
	mu  sync.Mutex
	dst io.Writer
	buf []byte
	// scanned is the offset in buf below which no '\n' waits: the tail of
	// the previous Write held no newline there, so the next scan resumes
	// instead of re-reading a partial line every Write already paid for.
	// The emit loops below reset it whenever they drop bytes from buf.
	scanned int
	enc     bytes.Buffer
	// jenc is set once, on first emit: a *json.Encoder over n.enc holds no
	// per-line state beyond its writer and indent, so reusing it with the
	// buffer's Reset per line beats a fresh encoder allocation per line on
	// the JSON feed, the one writer that runs per log line for a whole run.
	jenc *json.Encoder
}

// ndjsonPendingMax bounds a partial line with no newline yet. Without it a
// producer streaming one endless line (no '\n') grows buf without bound
// before emit ever runs; past the cap the oldest chunk is emitted as a line,
// matching normalize.DisplayWriter and runner.scanLines.
const ndjsonPendingMax = 1 << 20

func (n *ndjsonText) Write(p []byte) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.buf = append(n.buf, p...)
	for {
		i := bytes.IndexByte(n.buf[n.scanned:], '\n')
		if i < 0 {
			break
		}
		i += n.scanned
		line := n.buf[:i]
		if err := n.emit(line); err != nil {
			n.buf = n.buf[i+1:]
			n.scanned = 0
			return len(p), err
		}
		n.buf = n.buf[i+1:]
		n.scanned = 0
	}
	n.scanned = len(n.buf)
	// No newline: emit oldest chunks past the cap rather than holding
	// an ever-growing partial line. emit skips blank lines, so a long
	// whitespace-only run still drains here. The chunks go first and the
	// tail compacts once afterwards: compacting per chunk copied the
	// remainder (up to len(p)) after every max-sized emit, quadratic in
	// one oversized write.
	if excess := len(n.buf) - ndjsonPendingMax; excess > 0 {
		drain := (excess + ndjsonPendingMax - 1) / ndjsonPendingMax * ndjsonPendingMax
		var err error
		for off := 0; off < drain; off += ndjsonPendingMax {
			if err = n.emit(n.buf[off : off+ndjsonPendingMax]); err != nil {
				drain = off + ndjsonPendingMax
				break
			}
		}
		n.buf = append(n.buf[:0], n.buf[drain:]...)
		n.scanned = 0
		if err != nil {
			return len(p), err
		}
		// The kept tail was shifted to the front; it holds no newline
		// (the emit loop above already settled that), so it is scanned.
		n.scanned = len(n.buf)
	}
	if len(n.buf) == 0 {
		n.buf = nil
		n.scanned = 0
	}
	return len(p), nil
}

func (n *ndjsonText) Flush() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(bytes.TrimSpace(n.buf)) == 0 {
		n.buf = nil
		n.scanned = 0
		return nil
	}
	err := n.emit(n.buf)
	n.buf = nil
	n.scanned = 0
	return err
}

func (n *ndjsonText) emit(line []byte) error {
	// A clean line — printable ASCII once trailing '\r' is off, the shape
	// of every log line a run's own reporter prints — needs no string
	// copy and no Sanitize scan: json escaping over the bytes is the
	// whole job, and unsafe.String aliases line without copying it.
	// Blank detection reuses bytes.TrimSpace on the same bytes. Anything
	// else keeps the string path, whose Sanitize contract is unchanged
	// (tab becomes one space, controls drop, invalid bytes repair).
	trimmed := bytes.TrimRight(line, "\r")
	if isPlainNDJSONLine(trimmed) {
		if len(bytes.TrimSpace(trimmed)) == 0 {
			return nil
		}
		n.enc.Reset()
		if n.jenc == nil {
			n.jenc = json.NewEncoder(&n.enc)
			n.jenc.SetEscapeHTML(false)
		}
		if err := n.jenc.Encode(struct {
			Text string `json:"text"`
		}{unsafe.String(unsafe.SliceData(trimmed), len(trimmed))}); err != nil {
			return err
		}
		_, err := n.dst.Write(n.enc.Bytes())
		return err
	}
	s := strings.TrimRight(string(line), "\r")
	if strings.TrimSpace(s) == "" {
		return nil
	}
	n.enc.Reset()
	if n.jenc == nil {
		n.jenc = json.NewEncoder(&n.enc)
		n.jenc.SetEscapeHTML(false)
	}
	if err := n.jenc.Encode(struct {
		Text string `json:"text"`
	}{normalize.Sanitize(s)}); err != nil {
		return err
	}
	_, err := n.dst.Write(n.enc.Bytes())
	return err
}

// isPlainNDJSONLine reports whether line, already stripped of trailing
// '\r', would survive normalize.Sanitize unchanged and needs no repair:
// every byte printable ASCII (0x20-0x7e) except tab, which Sanitize
// rewrites to one space. Empty is plain (the blank check then drops it).
func isPlainNDJSONLine(line []byte) bool {
	for _, c := range line {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// schemaValue is a default that stays in the document when the value is
// false or 0. encoding/json treats those as empty inside an any field, and
// a default of 0 is still a default.
type schemaValue struct {
	v   any
	set bool
}

func (s schemaValue) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.v)
}

func (s schemaValue) IsZero() bool { return !s.set }

type schemaArg struct {
	Name        string      `json:"name"`
	Short       string      `json:"short,omitempty"`
	Type        string      `json:"type"`
	Enum        []string    `json:"enum,omitempty"`
	Default     schemaValue `json:"default"`
	Description string      `json:"description,omitempty"`
	Required    bool        `json:"required,omitempty"`
}

type schemaField struct {
	Name     string       `json:"name"`
	Type     string       `json:"type"`
	Nullable bool         `json:"nullable,omitempty"`
	Items    *schemaItems `json:"items,omitempty"`
}

type schemaItems struct {
	Type string `json:"type"`
}

type schemaPagination struct {
	Style       string `json:"style"`
	OffsetArg   string `json:"offset_arg,omitempty"`
	LimitArg    string `json:"limit_arg,omitempty"`
	CursorArg   string `json:"cursor_arg,omitempty"`
	CursorField string `json:"cursor_field,omitempty"`
}

type schemaCommand struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Effects      string            `json:"effects"`
	OutputKind   string            `json:"output_kind,omitempty"`
	StreamFormat string            `json:"stream_format,omitempty"`
	MediaType    string            `json:"media_type,omitempty"`
	Cardinality  string            `json:"cardinality,omitempty"`
	Pagination   *schemaPagination `json:"pagination,omitempty"`
	FieldsArg    string            `json:"fields_arg,omitempty"`
	RequiresTTY  bool              `json:"requires_tty,omitempty"`
	Args         []schemaArg       `json:"args,omitempty"`
	OutputFields []schemaField     `json:"output_fields,omitempty"`
	StdoutSchema json.RawMessage   `json:"stdout_schema,omitempty"`
	Errors       []string          `json:"errors,omitempty"`
	Extensions   map[string]any    `json:"extensions,omitempty"`
}

type schemaError struct {
	Kind        string `json:"kind"`
	ExitCode    int    `json:"exit_code"`
	Retryable   bool   `json:"retryable"`
	Description string `json:"description,omitempty"`
}

type schemaDoc struct {
	Clispec     string            `json:"clispec"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Output      map[string]string `json:"output"`
	GlobalArgs  []schemaArg       `json:"global_args"`
	Commands    []schemaCommand   `json:"commands"`
	Errors      []schemaError     `json:"errors"`
	Extensions  map[string]any    `json:"extensions,omitempty"`
}

// schemaSkip are flags that are global, runs-only, or update-only, so the
// review command's argument list does not repeat them. update-repo stays:
// --auto-update reads it during a review.
var schemaSkip = map[string]bool{
	"h": true, "help": true, "V": true, "version": true,
	"log": true, "no-color": true, "o": true, "output": true, "json": true,
	"limit": true, "offset": true, "restore": true, "fields": true,
	"check": true, "port": true, "host": true, "no-open": true,
}

// buildSchema is rebuilt on every call by the concurrent-builds test and
// once per schema invocation in production; memoizing the result cuts the
// per-call reflection walk (30µs, 184 allocs) to a single build. Callers
// must not mutate the returned slices: cmdSchema filters Commands into a
// fresh slice before trimming, and tests only marshal.
var schemaOnce sync.Once
var schemaCached schemaDoc

func buildSchema() schemaDoc {
	schemaOnce.Do(func() { schemaCached = buildSchemaUncached() })
	return schemaCached
}

func buildSchemaUncached() schemaDoc {
	return schemaDoc{
		Clispec:     clispecVersion,
		Name:        "gauntlet",
		Version:     version,
		Description: "Run a codebase through bundled review prompts on installed coding-agent CLIs.",
		Output:      map[string]string{"tty": "text", "piped": "text"},
		GlobalArgs: []schemaArg{
			{
				Name: "--output", Short: "-o", Type: "string",
				Enum: []string{"auto", "text", "json"}, Default: schemaValue{v: "auto", set: true},
				Description: "Output format. auto keeps text on a terminal and when piped. Explicit json or --json selects JSON.",
			},
			{Name: "--json", Type: "boolean", Default: schemaValue{v: false, set: true}, Description: "Alias of --output json."},
			{Name: "--no-color", Type: "boolean", Default: schemaValue{v: false, set: true}, Description: "Disable color. NO_COLOR does the same."},
			{Name: "--log", Type: "path", Description: "Also write output to FILE."},
			{Name: "--help", Short: "-h", Type: "boolean", Default: schemaValue{v: false, set: true}, Description: "Show help and exit."},
			{Name: "--version", Short: "-V", Type: "boolean", Default: schemaValue{v: false, set: true}, Description: "Print the version and exit."},
		},
		Commands: []schemaCommand{
			reviewCommand(),
			{
				Name: "pick", Effects: "non_idempotent", OutputKind: "opaque",
				MediaType: "text/plain", RequiresTTY: true,
				Description: "Compose a run on a terminal, then run the command it built. The format flag does not re-encode a successful launch.",
				Errors:      []string{"usage", "tty_required", "failed", "interrupted"},
				Args:        argsByName([]string{"dir", "dirs", "target-dirs", "prompt-dir"}),
			},
			{
				Name: "doctor", Effects: "read_only", OutputKind: "data", Cardinality: "single",
				Description:  "Report which agent CLIs and helper tools are installed, and whether the state root can hold a journal.",
				OutputFields: doctorOutputFields(),
				Errors:       []string{"failed", "usage"},
				Args:         argsByName([]string{"agent-cmd", "bin"}),
			},
			{
				Name: "update", Effects: "idempotent", OutputKind: "data", Cardinality: "single",
				Description: "Replace this binary with the latest verified release. Also invocable as upgrade. A second run exits 0 when the binary is already current. --check prints the release and does not install.",
				OutputFields: []schemaField{
					{Name: "current", Type: "string"},
					{Name: "latest", Type: "string"},
					{Name: "changed", Type: "boolean"},
					{Name: "url", Type: "string"},
					{Name: "installed_to", Type: "string"},
				},
				Errors: []string{"failed", "usage", "interrupted"},
				Args:   argsByName([]string{"check", "update-repo"}),
			},
			runsCommand(),
			{
				Name: "show", Effects: "read_only", OutputKind: "stream", StreamFormat: "ndjson",
				Description: "Replay one run's journal. The run id is a required positional argument. Text mode prints a timestamp, the event kind, and the remaining fields. JSON mode prints one object per event, including ts and ev.",
				Errors:      []string{"usage", "not_found", "failed"},
			},
			{
				Name: "resume", Effects: "non_idempotent", OutputKind: "data", Cardinality: "bounded",
				StdoutSchema: json.RawMessage("{}"),
				Description:  "With no id, list runs a crash cut off. With an id, continue that run. The two successes have different shapes, so the stdout schema accepts either document.",
				Errors:       []string{"usage", "not_found", "failed", "locked"},
			},
			{
				Name: "web", Effects: "non_idempotent", OutputKind: "data", Cardinality: "single",
				Description: "Serve the browser UI on loopback: compose a run (the picker's argv rules), launch it, and dry-run it. The printed URL carries a one-time token that exchanges for a cookie; the bind address must be one concrete loopback IP. With --json, startup prints one ready JSON line and keeps serving.",
				OutputFields: []schemaField{
					{Name: "origin", Type: "string"},
					{Name: "url", Type: "string"},
					{Name: "token", Type: "string"},
					{Name: "protocol_version", Type: "integer"},
				},
				Errors: []string{"usage", "failed", "interrupted"},
				Args:   argsByName([]string{"port", "host", "no-open"}),
			},
			{
				Name: "schema", Effects: "read_only", OutputKind: "opaque", MediaType: "application/json",
				Description: "Print this clispec document. The format flag does not re-encode a successful print. An optional command path narrows commands and keeps the top-level fields. A write that fails is failed, the same way version reports a write it cannot finish.",
				Errors:      []string{"usage", "failed"},
			},
			{
				Name: "version", Effects: "read_only", OutputKind: "data", Cardinality: "single",
				Description: "Print the program name and version.",
				OutputFields: []schemaField{
					{Name: "name", Type: "string"},
					{Name: "version", Type: "string"},
					{Name: "build_mode", Type: "string"},
				},
				Errors: []string{"usage", "failed"},
			},
			{
				Name: "help", Effects: "read_only", OutputKind: "opaque", MediaType: "text/plain",
				Description: "Show the help screen. The format flag does not re-encode it. A write that fails is failed, the same way version reports a write it cannot finish.",
				Errors:      []string{"usage", "failed"},
			},
		},
		Errors: []schemaError{
			{Kind: "usage", ExitCode: exitUsage, Description: "The arguments were not a command this binary accepts."},
			{Kind: "tty_required", ExitCode: exitUsage, Description: "The command needs a terminal and does not have one."},
			{Kind: "confirmation_required", ExitCode: exitUsage, Description: "A confirmation that already refuses unattended input was not given."},
			{Kind: "not_found", ExitCode: exitUsage, Description: "The run id names no journal, no checkpoint, or no pruned run."},
			{Kind: "conflict", ExitCode: exitUsage, Description: "A restore named a run held in both the listing and the quarantine."},
			{Kind: "failed", ExitCode: exitFail, Description: "The command ran and did not succeed."},
			{Kind: "internal", ExitCode: exitFail, Description: "The process failed in a way that has no more specific kind."},
			{Kind: "locked", ExitCode: exitLocked, Retryable: true, Description: "Another instance holds the directory lock."},
			{Kind: "interrupted", ExitCode: exitInterrupted, Description: "The process was interrupted."},
		},
		Extensions: map[string]any{
			"clispec_status": "0.3 is a candidate (August 2026). This document follows https://clispec.dev. It is not a conformance badge.",
		},
	}
}

func reviewCommand() schemaCommand {
	return schemaCommand{
		Name: "review", Effects: "non_idempotent", OutputKind: "stream", StreamFormat: "ndjson",
		Description: "Run bundled review prompts on the working tree. The same command is a bare gauntlet. The tree is the input. --dry-run, --list, --once, and --seed are the safe moves. A retry can change more files, so there is no idempotency key.",
		Errors:      []string{"usage", "tty_required", "confirmation_required", "failed", "locked", "interrupted"},
		Args:        reviewArgs(),
		Extensions: map[string]any{
			"retry":        "The tree is the input. --dry-run, --list, --once, and --seed are the safe moves. A retry can change more files.",
			"confirmation": "Not every prompt refuses without a terminal. Commit confirmation and a stacked run's dirty-checkout exclusion refuse unless --yes or --yolo is set. confirmation_bypass_arg is omitted because it would promise that every prompt refuses without a terminal.",
			"invocation":   "Also invocable as a bare gauntlet, with no subcommand.",
			"stream":       "JSON mode emits one {\"text\": \"...\"} record per line of the existing human feed. Text mode stays that feed.",
		},
	}
}

func runsCommand() schemaCommand {
	return schemaCommand{
		Name: "runs", Effects: "idempotent", OutputKind: "data", Cardinality: "unbounded",
		FieldsArg:    "--fields",
		Pagination:   &schemaPagination{Style: "offset", OffsetArg: "--offset", LimitArg: "--limit"},
		Description:  "List recent runs. Listing is read-only. --restore writes a pruned journal back into the listing and exits 2 only when that run is held in both the listing and the quarantine, so the command is idempotent. The run id identifies the mutation.",
		OutputFields: summaryFieldDocs(),
		Errors:       []string{"usage", "not_found", "conflict", "failed"},
		Args:         argsByName([]string{"limit", "offset", "restore", "fields"}),
		Extensions: map[string]any{
			"restore":  "Listing is read-only. --restore is the mutation. A second restore of a run already back in the listing succeeds without moving anything; a run held in both trees exits 2.",
			"envelope": "The document keeps home, journals, runs, pruned, and history, and adds items, total, offset, limit, and truncated. items is the same records as runs after --fields.",
		},
	}
}

func doctorOutputFields() []schemaField {
	return []schemaField{
		{Name: "agents", Type: "array", Items: &schemaItems{Type: "object"}},
		{Name: "core", Type: "array", Items: &schemaItems{Type: "object"}},
		{Name: "git", Type: "object", Nullable: true},
		{Name: "sandbox", Type: "object"},
		{Name: "recommended_missing", Type: "array", Items: &schemaItems{Type: "string"}},
		{Name: "state", Type: "object"},
		{Name: "history", Type: "object", Nullable: true},
		{Name: "unlanded", Type: "array", Items: &schemaItems{Type: "string"}, Nullable: true},
		{Name: "unlanded_error", Type: "string", Nullable: true},
		{Name: "ok", Type: "boolean"},
	}
}

// summaryFieldDocs is a pure function of journal.Summary's fields, which
// never change at run time, so the reflection runs once. Callers only read.
var cachedSummaryFieldDocs = sync.OnceValues(func() ([]schemaField, error) {
	var out []schemaField
	typ := reflect.TypeFor[journal.Summary]()
	for field := range typ.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		out = append(out, schemaFieldFor(name, field.Type))
	}
	return out, nil
})

func summaryFieldDocs() []schemaField {
	v, _ := cachedSummaryFieldDocs()
	// Copy: the cached slice is shared across goroutines, and a caller that
	// sorts or edits its result would race every other reader. The copy
	// must be deep: an element's Items pointer still aliases the cached
	// element's, so editing through it would corrupt every later build.
	out := make([]schemaField, len(v))
	for i, f := range v {
		out[i] = f
		if f.Items != nil {
			items := *f.Items
			out[i].Items = &items
		}
	}
	return out
}

func summaryFieldNames() map[string]bool {
	names := map[string]bool{}
	for _, f := range summaryFieldDocs() {
		names[f.Name] = true
	}
	return names
}

func schemaFieldFor(name string, t reflect.Type) schemaField {
	f := schemaField{Name: name}
	if t.Kind() == reflect.Pointer {
		f.Nullable = true
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Bool:
		f.Type = "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		f.Type = "integer"
	case reflect.Float32, reflect.Float64:
		f.Type = "number"
	case reflect.String:
		f.Type = "string"
	case reflect.Slice:
		f.Type = "array"
		elem := schemaFieldFor("", t.Elem())
		f.Items = &schemaItems{Type: elem.Type}
	default:
		f.Type = "string"
	}
	return f
}

// schemaFlagSet registers the real flag defaults. Duration flags report
// whatever value they already hold as their default text, so this matches
// the options parseFlags builds before it registers them. The defaults are
// constants, so one set serves every schema build: buildSchema asks for
// args repeatedly, and registering the full flag set per ask re-pays the
// same registrations `gauntlet schema` does once per process.
var cachedSchemaFlagSet = sync.OnceValues(func() (*flag.FlagSet, error) {
	o := &options{
		bin:            map[string]string{},
		timeout:        defaultTimeout,
		suggestTimeout: defaultTimeout,
		jobs:           1,
		retries:        defaultRetries,
		hotReload:      true,
		stream:         true,
		runsLimit:      defaultRunsLimit,
		keepRuns:       defaultKeepRuns,
	}
	fs, _ := buildFlagSet(o)
	return fs, nil
})

func schemaFlagSet() *flag.FlagSet {
	fs, _ := cachedSchemaFlagSet()
	return fs
}

func reviewArgs() []schemaArg {
	fs := schemaFlagSet()
	var out []schemaArg
	for _, g := range helpGroups {
		for _, f := range g.Flags {
			if schemaSkip[f.Long] {
				continue
			}
			out = append(out, flagArg(fs, f))
		}
	}
	return out
}

func argsByName(names []string) []schemaArg {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	fs := schemaFlagSet()
	var out []schemaArg
	for _, g := range helpGroups {
		for _, f := range g.Flags {
			if want[f.Long] {
				out = append(out, flagArg(fs, f))
			}
		}
	}
	return out
}

func flagArg(fs *flag.FlagSet, f flagDoc) schemaArg {
	a := schemaArg{Name: "--" + f.Long, Type: "string", Description: f.Help}
	if f.Short != "" {
		a.Short = "-" + f.Short
	}
	rf := fs.Lookup(f.Long)
	if rf == nil {
		return a
	}
	if isBoolFlag(rf) {
		a.Type = "boolean"
		if rf.DefValue == "true" {
			a.Default = schemaValue{v: true, set: true}
		}
		return a
	}
	if _, ok := rf.Value.(*listFlag); ok {
		a.Type = "string[]"
		return a
	}
	// Type by the flag's own value kind, not by whether DefValue happens
	// to spell an integer: a duration flag whose default ever spelled
	// "0" (runtime already spells "0s"; a bare count default would spell
	// "30") would otherwise be published as integer with a numeric
	// default, inviting a consumer to pass 30 where the parser wants
	// "30s", and a float/uint flag would stay "string" forever.
	switch rf.Value.(type) {
	case intFlag:
		a.Type = "integer"
		// Parse at the destination width: ParseInt(..., 64) followed by
		// int(n) wraps a default past int's range on a 32-bit build
		// (2147483648 publishes as -2147483648) instead of refusing it.
		// Past 2^53 in magnitude (9007199254740993) the default cannot
		// round-trip through a JSON consumer reading numbers as
		// float64: it reads back 9007199254740992. Omit it, as the
		// uint case below does, rather than publish a number that
		// silently changes value at the boundary. 2^53 itself is
		// exact in float64 and stays.
		if n, err := strconv.ParseInt(rf.DefValue, 10, strconv.IntSize); err == nil && n >= -(1<<53) && n <= 1<<53 {
			a.Default = schemaValue{v: int(n), set: true}
		}
		return a
	case durationFlag:
		// DefValue is humanize.Duration's spelling ("30m00s", "1h05m",
		// "45s"), which parseDuration refuses: it takes one unit, so a
		// consumer passing the published default back gets a parse error.
		// Publish the whole-seconds spelling the parser accepts ("30m",
		// "1h", "45s", "0s"); humanize already drops sub-second parts,
		// so the seconds are exact, not a truncation.
		if rf.DefValue != "" {
			if d, err := time.ParseDuration(rf.DefValue); err == nil && d >= 0 {
				a.Default = schemaValue{v: durationSpelling(d), set: true}
			} else {
				a.Default = schemaValue{v: rf.DefValue, set: true}
			}
		}
		return a
	}
	if getter, ok := rf.Value.(interface{ Get() any }); ok {
		switch getter.Get().(type) {
		case float64, *float64:
			a.Type = "number"
			// ParseFloat accepts NaN/+Inf/-Inf, which encoding/json
			// refuses: a non-finite default would fail the whole
			// schema write instead of publishing the flag.
			if n, err := strconv.ParseFloat(rf.DefValue, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
				a.Default = schemaValue{v: n, set: true}
			}
			return a
		case uint64, *uint64, uint, *uint:
			a.Type = "integer"
			// A default past 2^53-1 cannot round-trip through a JSON
			// consumer reading numbers as float64 (9007199254740993
			// reads back 9007199254740992): omit it, as the float case
			// above omits a non-finite default, rather than publish a
			// number that silently changes value at the boundary.
			if n, err := strconv.ParseUint(rf.DefValue, 10, 64); err == nil && n <= 1<<53-1 {
				a.Default = schemaValue{v: n, set: true}
			}
			return a
		}
	}
	if rf.DefValue == "" {
		return a
	}
	// A Func flag has no typed Get (usage-limit, seed, sandbox-write):
	// infer from the default's shape only, never publish a non-finite
	// or out-of-range float default the parser would refuse.
	if n, err := strconv.Atoi(rf.DefValue); err == nil {
		a.Type = "integer"
		// Same 2^53 round-trip bound as the typed cases above: a
		// negative default below -2^53 reaches here (ParseUint below
		// misses negatives), and either sign past the bound reads
		// back one off through a float64 JSON consumer.
		if int64(n) >= -(1<<53) && int64(n) <= 1<<53 {
			a.Default = schemaValue{v: n, set: true}
		}
		return a
	}
	if n, err := strconv.ParseUint(rf.DefValue, 10, 64); err == nil {
		a.Type = "integer"
		if n <= 1<<53-1 {
			a.Default = schemaValue{v: n, set: true}
		}
		return a
	}
	if f, err := strconv.ParseFloat(rf.DefValue, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		a.Type = "number"
		a.Default = schemaValue{v: f, set: true}
		return a
	}
	a.Default = schemaValue{v: rf.DefValue, set: true}
	return a
}

// durationSpelling renders d in the one-unit syntax parseDuration
// takes, in whole seconds: days when the hours divide evenly, else
// hours, minutes, or seconds. d is a schema default parsed from
// humanize.Duration, which already dropped sub-second parts, so
// seconds are whole; the division is exact for every spelling
// humanize produces (a nonzero minute or second remainder falls
// through to the smaller unit rather than rounding). A negative d
// spells "0s", as humanize.Duration clamps it: parseDuration refuses
// negatives, so "-90s" or "-1d" from the modulo below would publish
// a default no consumer can pass back, and Go's truncating division
// would spell -1.5s as "-1s" besides.
func durationSpelling(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch secs := int64(d / time.Second); {
	case secs == 0:
		return "0s"
	case secs%86400 == 0:
		return strconv.FormatInt(secs/86400, 10) + "d"
	case secs%3600 == 0:
		return strconv.FormatInt(secs/3600, 10) + "h"
	case secs%60 == 0:
		return strconv.FormatInt(secs/60, 10) + "m"
	default:
		return strconv.FormatInt(secs, 10) + "s"
	}
}

func checkSummaryFields(fields []string) error {
	known := summaryFieldNames()
	for _, f := range fields {
		if !known[f] {
			return fmt.Errorf("--fields: unknown field %q", f)
		}
	}
	return nil
}

// cmdSchema prints the clispec document. It does not read the state root,
// the network, or a config file. An unknown command path is a usage error.
func cmdSchema(out io.Writer, filter []string) int {
	doc := buildSchema()
	if len(filter) == 1 {
		name := canonicalCommand(filter[0])
		kept := make([]schemaCommand, 0, len(doc.Commands))
		for _, c := range doc.Commands {
			if c.Name == name || strings.HasPrefix(c.Name, name+" ") {
				kept = append(kept, c)
			}
		}
		if len(kept) == 0 {
			msg := fmt.Sprintf("no such command: %q (see: gauntlet schema)", filter[0])
			fmt.Fprintln(os.Stderr, msg)
			noteExit("usage", msg, "Run gauntlet schema with no path to list every command.")
			return exitUsage
		}
		doc.Commands = kept
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the schema: %v", err))
	}
	return exitOK
}

func writeVersionJSON(out io.Writer) int {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	// BuildMode rides beside the version so a figure taken from this binary
	// (or recorded next to it) carries the mode that produced it; a
	// race-detector build and a release build share a version string.
	// Omitempty drops it only when no build info was recorded, never for a
	// plain build, which records "plain".
	if err := enc.Encode(struct {
		Name      string `json:"name"`
		Version   string `json:"version"`
		BuildMode string `json:"build_mode,omitempty"`
	}{"gauntlet", version, buildModeOf()}); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the version: %v", err))
	}
	return exitOK
}
