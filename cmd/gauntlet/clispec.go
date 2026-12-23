// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/fuzzy"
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

// noteExit records the envelope's error. The first one noted stays.
func noteExit(kind, msg, hint string) {
	exitMu.Lock()
	defer exitMu.Unlock()
	if exitState.kind == "" {
		exitState.kind, exitState.msg, exitState.hint = kind, msg, hint
	}
}

// lastFailExit returns the most recent failExit sentence.
func lastFailExit() string {
	exitMu.Lock()
	defer exitMu.Unlock()
	return exitState.lastWrite
}

// notedExit returns the noted error's message, "" when none was noted.
func notedExit() string {
	exitMu.Lock()
	defer exitMu.Unlock()
	return exitState.msg
}

// failExit prints msg to stderr and records it as the JSON error of kind.
// Text mode still ends in the prose; JSON appends the same sentence as the
// last line of stderr instead of a generic "command failed" that names a
// different failure than the line above it. msg can quote git, a reviewed tree,
// or a remote answer, so the terminal gets it sanitized. A kind already noted,
// which may carry a hint, keeps the envelope.
func failExit(kind, msg string) int {
	fmt.Fprintln(os.Stderr, normalize.Document(msg))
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

// failLast is failExit("failed", msg) for a failure that can follow a noted
// one: the envelope is the last stderr line, so it names the failure that ended
// the command, not the first warning on the way to it.
func failLast(msg string) int {
	replaceExit("")
	return failExit("failed", msg)
}

// replaceExit drops the noted error for one of kind, without a message or a
// hint. An empty kind leaves the next noteExit to name it.
func replaceExit(kind string) {
	exitMu.Lock()
	exitState.kind, exitState.msg, exitState.hint = kind, "", ""
	exitMu.Unlock()
}

func (o *options) wantsJSON() bool { return o != nil && o.output == "json" }

// jsonRequested reports whether argv asked for JSON even when parsing did
// not finish. The envelope is owed whenever that request is visible. One
// dash and two are the same flag, the last --json and the last --output
// win, and a token that belongs to another flag is that flag's value.
// --output json still asks for JSON when a later --json=false only clears
// the alias, which is how the parsed flags resolve.
func jsonRequested(argv []string) bool {
	fs := schemaFlagSet()
	var jsonOn bool
	var output string
	for i := 0; i < len(argv) && argv[i] != "--"; i++ {
		name, attached, ok := flagToken(argv[i])
		if !ok {
			continue
		}
		_, value, _ := strings.Cut(argv[i], "=")
		if short, glued, ok := gluedValue(fs, argv[i]); ok {
			name, value, attached = short, glued, true
		}
		if takesNextArg(fs, name, attached) && i+1 < len(argv) {
			i++
			value, attached = argv[i], true
		}
		switch name {
		case "json":
			if !attached {
				jsonOn = true
			} else if v, err := strconv.ParseBool(value); err == nil {
				jsonOn = v
			}
		case "output", "o":
			if attached {
				output = value
			}
		}
	}
	return jsonOn || output == "json"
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

// defaultExitMessages is the envelope's sentence for a failure nothing noted,
// by the kind its exit code maps to.
var defaultExitMessages = map[string]string{
	"usage":       "usage error",
	"failed":      "command failed",
	"locked":      "another instance holds the lock",
	"interrupted": "interrupted",
	"internal":    "internal error",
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
	kind := cmp.Or(snap.kind, kindForCode(code))
	msg := cmp.Or(snap.msg, defaultExitMessages[kind])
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
	// scanned is the offset in buf below which no '\n' waits, so a partial
	// line is not scanned again by every Write that extends it.
	scanned int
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
		n.buf, n.scanned = n.buf[i+1:], 0
		if err := n.emit(line); err != nil {
			return len(p), err
		}
	}
	// No newline: emit oldest chunks past the cap rather than holding
	// an ever-growing partial line.
	for len(n.buf) > ndjsonPendingMax {
		chunk := n.buf[:ndjsonPendingMax]
		n.buf, n.scanned = n.buf[ndjsonPendingMax:], 0
		if err := n.emit(chunk); err != nil {
			return len(p), err
		}
	}
	n.scanned = len(n.buf)
	if n.scanned == 0 {
		n.buf = nil
	}
	return len(p), nil
}

func (n *ndjsonText) Flush() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	line := n.buf
	n.buf, n.scanned = nil, 0
	return n.emit(line)
}

// emit writes one record, skipping a blank line.
func (n *ndjsonText) emit(line []byte) error {
	s := strings.TrimRight(string(line), "\r")
	if strings.TrimSpace(s) == "" {
		return nil
	}
	// Encode hands dst the whole record in one Write.
	enc := json.NewEncoder(n.dst)
	enc.SetEscapeHTML(false)
	return enc.Encode(struct {
		Text string `json:"text"`
	}{normalize.Sanitize(s)})
}

type schemaArg struct {
	Name        string   `json:"name"`
	Short       string   `json:"short,omitempty"`
	Type        string   `json:"type"`
	Enum        []string `json:"enum,omitempty"`
	Default     any      `json:"default"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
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
	Style     string `json:"style"`
	OffsetArg string `json:"offset_arg,omitempty"`
	LimitArg  string `json:"limit_arg,omitempty"`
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

// buildSchema describes this build: the flag tables, their real defaults, and
// the journal's summary fields.
func buildSchema() schemaDoc {
	return schemaDoc{
		Clispec:     clispecVersion,
		Name:        "gauntlet",
		Version:     version,
		Description: "Run a codebase through bundled review prompts on installed coding-agent CLIs.",
		Output:      map[string]string{"tty": "text", "piped": "text"},
		GlobalArgs: []schemaArg{
			{
				Name: "--output", Short: "-o", Type: "string",
				Enum: []string{"auto", "text", "json"}, Default: "auto",
				Description: "Output format. auto keeps text on a terminal and when piped. Explicit json or --json selects JSON.",
			},
			{Name: "--json", Type: "boolean", Default: false, Description: "Alias of --output json."},
			{Name: "--no-color", Type: "boolean", Default: false, Description: "Disable color. NO_COLOR does the same."},
			{Name: "--log", Type: "path", Description: "Also write output to FILE."},
			{Name: "--help", Short: "-h", Type: "boolean", Default: false, Description: "Show help and exit."},
			{Name: "--version", Short: "-V", Type: "boolean", Default: false, Description: "Print the version and exit."},
		},
		Commands: []schemaCommand{
			reviewCommand(),
			{
				Name: "pick", Effects: "non_idempotent", OutputKind: "opaque",
				MediaType: "text/plain", RequiresTTY: true,
				Description: "Compose a run on a terminal, then run the command it built. The format flag does not re-encode a successful launch.",
				Errors:      []string{"usage", "tty_required", "failed", "interrupted"},
				Args:        argsByName(subcommandFlags["pick"]),
			},
			{
				Name: "doctor", Effects: "read_only", OutputKind: "data", Cardinality: "single",
				Description:  "Report which agent CLIs and helper tools are installed, and whether the state root can hold a journal.",
				OutputFields: doctorOutputFields(),
				Errors:       []string{"failed", "usage", "interrupted"},
				Args:         argsByName(subcommandFlags["doctor"]),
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
				Args:   argsByName(subcommandFlags["update"]),
			},
			runsCommand(),
			{
				Name: "show", Effects: "read_only", OutputKind: "stream", StreamFormat: "ndjson",
				Description: "Replay one run's journal. The run id is a required positional argument. Text mode prints a timestamp, the event kind, and the remaining fields. JSON mode prints one object per event, including ts and ev.",
				Errors:      []string{"usage", "not_found", "failed", "interrupted"},
			},
			{
				Name: "resume", Effects: "non_idempotent", OutputKind: "data", Cardinality: "bounded",
				StdoutSchema: json.RawMessage("{}"),
				Description:  "With no id, list runs a crash cut off. With an id, continue that run. The two successes have different shapes, so the stdout schema accepts either document.",
				Errors:       []string{"usage", "not_found", "failed", "locked", "interrupted"},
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
				Args:   argsByName(subcommandFlags["web"]),
			},
			{
				Name: "schema", Effects: "read_only", OutputKind: "opaque", MediaType: "application/json",
				Description: "Print this clispec document. The format flag does not re-encode a successful print. An optional command path narrows commands and keeps the top-level fields. A write that fails is failed, the same way version reports a write it cannot finish.",
				Errors:      []string{"usage", "failed", "interrupted"},
			},
			{
				Name: "version", Effects: "read_only", OutputKind: "data", Cardinality: "single",
				Description: "Print the program name and version.",
				OutputFields: []schemaField{
					{Name: "name", Type: "string"},
					{Name: "version", Type: "string"},
					{Name: "build_mode", Type: "string"},
				},
				Errors: []string{"usage", "failed", "interrupted"},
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
			{Kind: "conflict", ExitCode: exitUsage, Description: "A restore named a run held in both the listing and the quarantine, or one that has a crash checkpoint."},
			{Kind: "failed", ExitCode: exitFail, Description: "The command ran and did not succeed."},
			{Kind: "internal", ExitCode: exitFail, Description: "The process failed in a way that has no more specific kind."},
			{Kind: "locked", ExitCode: exitLocked, Retryable: true, Description: "Another instance holds the lock of the checkout."},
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
		Description:  "List recent runs. Listing is read-only. --restore writes a pruned journal back into the listing and exits 2 when that run is held in both the listing and the quarantine or has a crash checkpoint, so the command is idempotent. The run id identifies the mutation.",
		OutputFields: summaryFieldDocs(),
		Errors:       []string{"usage", "not_found", "conflict", "failed", "interrupted"},
		Args:         argsByName(subcommandFlags["runs"]),
		Extensions: map[string]any{
			"restore":  "Listing is read-only. --restore is the mutation. A second restore of a run already back in the listing succeeds without moving anything; a run held in both trees, or with a crash checkpoint, exits 2.",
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
		{Name: "agents_json_error", Type: "string", Nullable: true},
		{Name: "ok", Type: "boolean"},
	}
}

// summaryFieldDocs describes the keys of a rendered `runs --json` record
// (presentSummaries drops timeouts_folded and adds timeouts_known).
func summaryFieldDocs() []schemaField {
	var out []schemaField
	typ := reflect.TypeFor[journal.Summary]()
	for field := range typ.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" || name == "timeouts_folded" {
			continue
		}
		out = append(out, schemaFieldFor(name, field.Type))
	}
	return append(out, schemaField{Name: "timeouts_known", Type: "boolean"})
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
	case reflect.Slice:
		f.Type = "array"
		elem := schemaFieldFor("", t.Elem())
		f.Items = &schemaItems{Type: elem.Type}
	default:
		f.Type = "string"
	}
	return f
}

// schemaFlagSet is the real flag set over the real defaults, for callers that
// only look flags up. It is shared: never Parse it.
var schemaFlagSet = sync.OnceValue(func() *flag.FlagSet {
	fs, _ := buildFlagSet(defaultOptions())
	return fs
})

func collectSchemaArgs(include func(string) bool) []schemaArg {
	fs := schemaFlagSet()
	var out []schemaArg
	for _, g := range helpGroups {
		for _, f := range g.Flags {
			if include(f.Long) {
				out = append(out, flagArg(fs, f))
			}
		}
	}
	return out
}

func reviewArgs() []schemaArg { return collectSchemaArgs(reviewFlag) }

func argsByName(names []string) []schemaArg {
	return collectSchemaArgs(func(name string) bool { return slices.Contains(names, name) })
}

func flagArg(fs *flag.FlagSet, f flagDoc) schemaArg {
	a := schemaArg{Name: "--" + f.Long, Type: "string", Description: f.Help}
	if f.Short != "" {
		a.Short = "-" + f.Short
	}
	rf := fs.Lookup(f.Long)
	// The flag's own value kind decides the type, never the spelling of its
	// default: a duration reads "0s" and a consumer must not pass a bare 0.
	switch v := rf.Value.(type) {
	case *listFlag, *pairList:
		a.Type = "string[]"
	case intFlag:
		a.Type, a.Default = "integer", *v.dst
	case durationFlag:
		a.Default = durationSpelling(*v.d)
	default:
		switch {
		case isBoolFlag(rf):
			a.Type = "boolean"
			if rf.DefValue == "true" {
				a.Default = true
			}
		case f.Long == "sandbox-write":
			a.Type = "string[]"
		case rf.DefValue != "":
			a.Default = rf.DefValue
		}
	}
	return a
}

// durationSpelling renders d in whole seconds and one unit, the spelling the
// documentation uses and parseDuration reads: the largest of days, hours,
// minutes, and seconds that divides it evenly. A negative d is "0s", because
// parseDuration refuses a sign.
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
	var valid []string
	for _, f := range summaryFieldDocs() {
		valid = append(valid, f.Name)
	}
	for _, f := range fields {
		if !slices.Contains(valid, f) {
			fuzzy.Sort(valid)
			return fmt.Errorf("--fields: unknown field %q%s (valid: %s)",
				f, closestHint(f, valid), strings.Join(valid, ", "))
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
			msg := fmt.Sprintf("no such command: %q%s (see: gauntlet schema)",
				filter[0], closestHint(filter[0], commandNames))
			noteExit("usage", msg, "Run gauntlet schema with no path to list every command.")
			return failExit("usage", msg)
		}
		doc.Commands = kept
	}
	if err := writeIndentedJSON(out, doc); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the schema: %v", err))
	}
	return exitOK
}

// writeIndentedJSON encodes v as two-space indented JSON without HTML escaping.
// Strings in it come from reviewed repositories, so the control and format
// characters json leaves raw (C1 controls, bidi overrides) are written as \u
// escapes: a parser reads the same value and a terminal is not driven by it.
func writeIndentedJSON(w io.Writer, v any) error {
	var doc bytes.Buffer
	enc := json.NewEncoder(&doc)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(escapeUnprintable(doc.Bytes()))
	return err
}

// escapeUnprintable replaces every control and format character in a JSON
// document but its line breaks with the \u escape of the same character.
func escapeUnprintable(doc []byte) []byte {
	unprintable := func(r rune) bool { return r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) }
	if !bytes.ContainsFunc(doc, unprintable) {
		return doc
	}
	out := make([]byte, 0, len(doc)+16)
	for _, r := range string(doc) {
		if !unprintable(r) {
			out = utf8.AppendRune(out, r)
			continue
		}
		for _, unit := range utf16.AppendRune(nil, r) {
			out = fmt.Appendf(out, `\u%04x`, unit)
		}
	}
	return out
}

func writeVersionJSON(out io.Writer) int {
	// BuildMode rides beside the version so a figure taken from this binary
	// (or recorded next to it) carries the mode that produced it; a
	// race-detector build and a release build share a version string.
	// Omitempty drops it only when no build info was recorded, never for a
	// plain build, which records "plain".
	if err := writeIndentedJSON(out, struct {
		Name      string `json:"name"`
		Version   string `json:"version"`
		BuildMode string `json:"build_mode,omitempty"`
	}{"gauntlet", version, buildModeOf()}); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the version: %v", err))
	}
	return exitOK
}
