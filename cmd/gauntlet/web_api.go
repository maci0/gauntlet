// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
)

// API for the Configure and Run screens (docs/WEB.md): configure, preview,
// argv, dry-run, launch, and the live run. History is a later phase. Launch
// returns acceptance without a run id; run() hands the id to the stream's
// control frames (setWebRunControls).

const webMaxBody = 4 << 20

// readWebBody reads a request body with the cap enforced as a 413, not a
// silent truncation that surfaces later as a confusing decode error.
func readWebBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, webMaxBody+1))
	if err != nil {
		writeWebError(w, http.StatusBadRequest, fmt.Sprintf("invalid body: %v", err))
		return nil, false
	}
	if len(body) > webMaxBody {
		writeWebError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, false
	}
	return body, true
}

func decodeWebStrict(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// Exactly one JSON value per body: Decode stops after the first, so a
	// second value would be silently ignored instead of refused.
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected JSON after the first value")
		}
		return err
	}
	return nil
}

func decodeWebJSON(w http.ResponseWriter, r *http.Request, v any, errPrefix string) ([]byte, bool) {
	body, ok := readWebBody(w, r)
	if !ok {
		return nil, false
	}
	if err := decodeWebStrict(body, v); err != nil {
		writeWebError(w, http.StatusBadRequest, errPrefix+err.Error())
		return nil, false
	}
	return body, true
}

// decodeWebState accepts the UI's {"state": {...}} wrapper and the flat
// shape identically, but STRICTLY: a type error inside either shape is a
// 400, never a silent fall-through to an all-zero state (which would
// launch the default directory with unlimited loops).
func decodeWebState(w http.ResponseWriter, r *http.Request) (webState, bool) {
	body, ok := readWebBody(w, r)
	if !ok {
		return webState{}, false
	}
	var probe map[string]json.RawMessage
	err := json.Unmarshal(body, &probe)
	var st webState
	if err == nil {
		if _, wrapped := probe["state"]; wrapped {
			var cw struct {
				State webState `json:"state"`
			}
			err = decodeWebStrict(body, &cw)
			st = cw.State
		} else {
			err = decodeWebStrict(body, &st)
		}
	}
	if err != nil {
		writeWebError(w, http.StatusBadRequest, fmt.Sprintf("invalid state: %v", err))
		// A refused decode leaves st half-filled (a bad seed pointer, a
		// +Inf usageLimit): hand back the zero state so no caller can act on a partial decode by mistake.
		return webState{}, false
	}
	return st, true
}

// argvForState builds the config context for the state's dir (normalizing
// st.Dir to the absolute dir the doc resolved, so -C is absolute exactly
// as resolvedDirs would make it) and renders argv+blocked from it.
func (s *webServer) argvForState(ctx context.Context, st webState) ([]string, string, bool, error) {
	doc, bctx, _, err := s.buildWebConfig(ctx, st.Dir, st.PromptDir)
	if err != nil {
		return nil, "", false, err
	}
	st.Dir = doc.Dir
	argv, blocked := buildWebArgv(st, bctx)
	return argv, blocked, bctx.Dirty, nil
}

// validateWebArgv runs the real flag parser in its pure mode: every
// validation a launch would refuse on, without loading or redefining any
// agent definition, so a keystroke preview can never mutate the registry
// a live run resolves agents from. The lock serializes the parser's own
// stderr writes (reportUsage), nothing more.
func (s *webServer) validateWebArgv(argv []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := parseFlagsMode(argv, false)
	return err
}

func (s *webServer) handleWebConfig(w http.ResponseWriter, r *http.Request) {
	if !webGetOnly(w, r) {
		return
	}
	q := r.URL.Query()
	doc, _, _, err := s.buildWebConfig(r.Context(), q.Get("dir"), cmp.Or(q.Get("prompt_dir"), q.Get("promptDir")))
	if err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeWebJSON(w, http.StatusOK, doc)
}

// parseWebBool reads a query bool the way the CLI spells one:
// strconv.ParseBool (1, t, T, true, TRUE, True, 0, f, F, false, FALSE,
// False) plus the yes/no and on/off words, with the empty value reading
// false as an unset flag would. A value no spelling covers is an error
// so a mistyped toggle is refused instead of quietly reading false.
func parseWebBool(raw string) (bool, error) {
	switch raw {
	case "":
		return false, nil
	case "yes", "on":
		return true, nil
	case "no", "off":
		return false, nil
	}
	return strconv.ParseBool(raw)
}

func (s *webServer) handleWebPromptPreview(w http.ResponseWriter, r *http.Request) {
	if !webGetOnly(w, r) {
		return
	}
	q := r.URL.Query()
	name := q.Get("name")
	if name == "" {
		writeWebError(w, http.StatusBadRequest, "name is required")
		return
	}
	promptDir := cmp.Or(q.Get("prompt_dir"), q.Get("promptDir"))
	// The caller's own parameters are validated before the review
	// lookup, as the missing-name refusal above and the live-controls
	// handler validate theirs: a malformed timeout, paths entry, or
	// over-cap append is a 400 whoever the name resolves to, never
	// masked by the 404 below.
	timeout := defaultTimeout
	if raw := q.Get("timeout"); raw != "" {
		d, err := parseDuration(raw)
		if err != nil {
			writeWebError(w, http.StatusBadRequest, fmt.Sprintf("invalid timeout: %v", err))
			return
		}
		// The --timeout flag refuses zero (durationFlag without
		// allowZero), so a zero preview is no launchable run's prompt:
		// refuse it with the same sentence, not a prompt composed with
		// no deadline the CLI would never send.
		if d <= 0 {
			writeWebError(w, http.StatusBadRequest, fmt.Sprintf("duration must be positive: %q", raw))
			return
		}
		timeout = d
	}
	// The page sends 1/0; strconv.ParseBool's spellings (plus yes/on,
	// the words the form uses) select the same way. Any other value
	// is refused below rather than silently previewing the guarded
	// prompt for a caller who asked for the yolo one.
	yolo, err := parseWebBool(q.Get("yolo"))
	if err != nil {
		writeWebError(w, http.StatusBadRequest, fmt.Sprintf("invalid yolo: %q", q.Get("yolo")))
		return
	}
	limits := prompt.DefaultFixLimits()
	for _, limit := range []struct {
		key string
		dst *int
	}{{"max_fixes", &limits.Fixes}, {"max_fix_lines", &limits.Lines}} {
		raw := q.Get(limit.key)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeWebError(w, http.StatusBadRequest, fmt.Sprintf("invalid %s: %q", limit.key, raw))
			return
		}
		*limit.dst = n
	}
	if blocked := fixLimitsBlocked(limits, yolo); blocked != "" {
		writeWebError(w, http.StatusBadRequest, blocked)
		return
	}
	paths := splitNames(q.Get("paths"))
	// Preview only what a launchable run would send: the parser refuses
	// unsafe path entries and over-cap appends (flags.go), so refuse them
	// here with the same sentences' shape.
	for _, p := range paths {
		if !prompt.PathEntrySafe(p) {
			writeWebError(w, http.StatusBadRequest, fmt.Sprintf("invalid paths entry %q", p))
			return
		}
	}
	if n := len(q.Get("append")); n > prompt.AppendInstructionMax {
		writeWebError(w, http.StatusBadRequest,
			fmt.Sprintf("--append is %d bytes, over the %d-byte cap", n, prompt.AppendInstructionMax))
		return
	}
	_, _, set, err := s.buildWebConfig(r.Context(), q.Get("dir"), promptDir)
	if err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	rev, hint, ok := resolveReview(set, name)
	if !ok {
		writeWebError(w, http.StatusNotFound, fmt.Sprintf("unknown review: %s%s", name, hint))
		return
	}
	body, err := rev.Body()
	if err != nil {
		writeWebError(w, http.StatusInternalServerError, fmt.Sprintf("cannot read prompt for %s: %v", rev.Name, err))
		return
	}
	// The exact composition --show-prompt prints, Document form included:
	// what the browser shows is what the agent would receive.
	text := normalize.Document(
		prompt.Compose(body, timeout, rev.Name, yolo, limits, toolsFor(rev.Name), paths, q.Get("append")))
	writeWebJSON(w, http.StatusOK, map[string]any{"name": rev.Name, "prompt": text})
}

type webSuggestPreviewRequest struct {
	Dir            string   `json:"dir"`
	PromptDir      string   `json:"prompt_dir"`
	PromptDirCamel string   `json:"promptDir"`
	Exclude        []string `json:"exclude"`
}

type webSuggestion struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Weight int    `json:"weight"`
}

func (s *webServer) handleWebSuggestPreview(w http.ResponseWriter, r *http.Request) {
	if !webPostOnly(w, r) {
		return
	}
	var req webSuggestPreviewRequest
	if _, ok := decodeWebJSON(w, r, &req, "invalid request: "); !ok {
		return
	}
	doc, _, set, err := s.buildWebConfig(r.Context(), req.Dir, cmp.Or(req.PromptDir, req.PromptDirCamel))
	if err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	pool := set.Names()
	if len(req.Exclude) > 0 {
		d := &dirRun{dir: doc.Dir, set: set}
		excluded, err := excludedIn(d, &options{exclude: strings.Join(req.Exclude, ",")})
		if err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		pool = filterExcluded(pool, excluded)
	}
	// The file-signal suggester, previewed for free: same call the runner
	// makes at launch (internal/runner/suggest.go), pool minus excludes.
	suggestions, serr := evidence.Reviews(doc.Dir, pool, set, s.clock())
	// A scan that never ran (the directory cannot be listed) fails the
	// request as the sibling build refusal above answers, never a 200
	// whose data mixes suggestions with an error string the page cannot
	// show beside results. A partial scan (suggestions with a joined
	// history error) still answers 200 below, its error field kept.
	if serr != nil && len(suggestions) == 0 {
		writeWebError(w, http.StatusBadRequest, serr.Error())
		return
	}
	out := make([]webSuggestion, 0, len(suggestions))
	for _, sug := range suggestions {
		out = append(out, webSuggestion{Name: sug.Name, Reason: sug.Reason, Weight: sug.Weight})
	}
	errStr := ""
	if serr != nil {
		errStr = serr.Error()
	}
	writeWebJSON(w, http.StatusOK, map[string]any{"suggestions": out, "error": errStr})
}

func (s *webServer) handleWebArgv(w http.ResponseWriter, r *http.Request) {
	if !webPostOnly(w, r) {
		return
	}
	st, ok := decodeWebState(w, r)
	if !ok {
		return
	}
	argv, blocked, dirty, err := s.argvForState(r.Context(), st)
	if err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	if blocked == "" {
		if verr := s.validateWebArgv(argv); verr != nil {
			blocked = verr.Error()
		}
	}
	// dirty is the probe this answer's blocked reason was derived from. The
	// page shows the tree state from its config load, which goes stale the
	// moment a file changes; without this it can say "clean" beside a
	// refusal that says the tree is not.
	writeWebJSON(w, http.StatusOK, map[string]any{"argv": argv, "blocked": blocked, "dirty": dirty})
}

func (s *webServer) handleWebDryRun(w http.ResponseWriter, r *http.Request) {
	if !webPostOnly(w, r) {
		return
	}
	st, ok := decodeWebState(w, r)
	if !ok {
		return
	}
	argv, _, _, err := s.argvForState(r.Context(), st)
	if err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	argv = append(argv, "--dry-run")

	// One pipeline at a time. The parse itself is pure (no agent registry
	// mutation); the one mutating step is configuring agents for an agent
	// suggester, targeted and restored below. The pipeline is run()'s
	// informational path replicated against buffers (following main.go's mode
	// dispatch and modes.go's planReviews/dryRun), never run() itself with a
	// redirected stdout.
	s.pipeline.Lock()
	defer s.pipeline.Unlock()
	if r.Context().Err() != nil {
		return
	}
	s.mu.Lock()
	running := s.running
	opts, err := parseFlagsMode(argv, false)
	s.mu.Unlock()
	if err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	agents, _, errMsg := resolveRunAgents(opts)
	if errMsg != "" {
		writeWebError(w, http.StatusBadRequest, errMsg)
		return
	}
	// An agent suggester is launched by planReviews and resolves its
	// definition from the registry, so this one path configures agents,
	// only the names this argv defines, and restores them right after. A live
	// run reads the same registry each time it launches a review.
	if opts.suggest && opts.suggestAgent != nil && opts.suggestAgent.Tool != evidence.AgentName {
		cmds := webPairs(st.AgentCmds)
		if running && len(cmds) > 0 {
			writeWebError(w, http.StatusConflict, "a run is in progress, and --agent-cmd would change the agents it launches")
			return
		}
		restore, err := s.configureDryRunAgents(cmds)
		if err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		defer restore()
	}
	var runs []*dirRun
	for _, dir := range opts.resolvedDirs {
		d := &dirRun{dir: dir}
		set, _, err := prompt.Discover(r.Context(), opts.promptDir, dir)
		if err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		if set.Len() == 0 {
			writeWebError(w, http.StatusBadRequest, fmt.Sprintf("no reviews found for %s", dir))
			return
		}
		d.set = set
		runs = append(runs, d)
	}
	var suggestLog bytes.Buffer
	if err := planReviews(r.Context(), runs, opts, agents, &suggestLog, report.Palette{}, s.clock(), s.after); err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out bytes.Buffer
	if err := dryRun(&out, report.Palette{}, runs, agents, opts); err != nil {
		writeWebError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeWebJSON(w, http.StatusOK, map[string]any{
		"argv":        argv,
		"output":      out.String(),
		"suggest_log": suggestLog.String(),
		// suggestLog is the pre-rename spelling, kept as an alias so a
		// client pinned to it keeps reading the same line.
		"suggestLog": suggestLog.String(),
	})
}

// webLaunchRecord is one accepted launch's idempotency ledger entry: the
// fingerprint of the argv it launched and the response body it returned.
// A repeat of the same Idempotency-Key with the same argv replays that
// response without launching again; with a different argv it is refused,
// because the key already names a different logical operation.
type webLaunchRecord struct {
	fingerprint [32]byte
	status      int
	body        []byte
}

const (
	// webLaunchKeyMax bounds one Idempotency-Key; a longer value is
	// refused rather than truncated into a collision.
	webLaunchKeyMax = 128
	// webLaunchLedgerMax bounds the dedup ledger. Entries expire in
	// arrival order past it, so the state a retry can reach is bounded
	// by construction: a key older than the last 128 launches is a new
	// launch again, which is the documented retention window.
	webLaunchLedgerMax = 128
)

func fingerprintArgv(argv []string) [32]byte {
	h := sha256.New()
	for _, a := range argv {
		fmt.Fprintf(h, "%d:%s\x00", len(a), a)
	}
	var fp [32]byte
	copy(fp[:], h.Sum(nil))
	return fp
}

// webIdempotencyLedger deduplicates POSTs by Idempotency-Key, evicting the
// oldest entries past webLaunchLedgerMax so retention is bounded by
// construction. Caller holds s.mu.
type webIdempotencyLedger struct {
	records map[string]webLaunchRecord
	seq     []string
}

func (l *webIdempotencyLedger) replay(key string, fp [32]byte) (status int, body []byte, handled bool, conflict bool) {
	if key == "" {
		return 0, nil, false, false
	}
	rec, ok := l.records[key]
	if !ok {
		return 0, nil, false, false
	}
	if rec.fingerprint != fp {
		return http.StatusConflict, nil, true, true
	}
	return rec.status, rec.body, true, false
}

func (l *webIdempotencyLedger) record(key string, fp [32]byte, status int, body []byte) {
	if key == "" {
		return
	}
	if l.records == nil {
		l.records = make(map[string]webLaunchRecord)
	}
	if _, dup := l.records[key]; !dup {
		l.seq = append(l.seq, key)
	}
	l.records[key] = webLaunchRecord{fingerprint: fp, status: status, body: body}
	for len(l.seq) > webLaunchLedgerMax {
		oldest := l.seq[0]
		l.seq = slices.Delete(l.seq, 0, 1)
		delete(l.records, oldest)
	}
}

func webIdempotencyKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) > webLaunchKeyMax {
		writeWebError(w, http.StatusBadRequest, "Idempotency-Key too long")
		return "", false
	}
	return key, true
}

func writeWebReplay(w http.ResponseWriter, status int, body []byte, conflict bool, conflictMsg string) {
	if conflict {
		writeWebError(w, http.StatusConflict, conflictMsg)
		return
	}
	writeWebLaunchResponse(w, status, body)
}

func (s *webServer) replayLocked(w http.ResponseWriter, l *webIdempotencyLedger, key string, fp [32]byte, conflictMsg string) bool {
	if key == "" {
		return false
	}
	s.mu.Lock()
	status, body, handled, conflict := l.replay(key, fp)
	s.mu.Unlock()
	if !handled {
		return false
	}
	writeWebReplay(w, status, body, conflict, conflictMsg)
	return true
}

// writeWebLaunchResponse writes a recorded launch response verbatim: the
// bytes are the exact envelope the first attempt returned, so a replay is
// indistinguishable from the lost original.
func writeWebLaunchResponse(w http.ResponseWriter, status int, body []byte) {
	writeWebJSONHeaders(w)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// answerOnce writes a control's success envelope and records it under key, so a
// retry that lost the answer gets the same bytes.
func (s *webServer) answerOnce(w http.ResponseWriter, l *webIdempotencyLedger, key string, fp [32]byte, data any) {
	body, err := marshalWebSuccess(data)
	if err != nil {
		writeWebError(w, http.StatusInternalServerError, "response encoding failed")
		return
	}
	s.mu.Lock()
	l.record(key, fp, http.StatusOK, body)
	s.mu.Unlock()
	writeWebLaunchResponse(w, http.StatusOK, body)
}

// fingerprintControlBody hashes one control POST body (runId, dir,
// command) so a same-key retry replays only when it is the same logical
// operation.
func fingerprintControlBody(body []byte) [32]byte {
	return sha256.Sum256(body)
}

func (s *webServer) handleWebLaunch(w http.ResponseWriter, r *http.Request) {
	if !webPostOnly(w, r) {
		return
	}
	key, ok := webIdempotencyKey(w, r)
	if !ok {
		return
	}
	st, ok := decodeWebState(w, r)
	if !ok {
		return
	}
	// A launch must name its directory explicitly: the default is the
	// form's dir, never a silent server-side guess at an unbounded run.
	if st.Dir == "" {
		writeWebError(w, http.StatusBadRequest, "dir is required")
		return
	}
	s.launch(w, r, key, st, nil)
}

// handleWebRelaunch starts the last run's command again. The body names the argv
// the page shows, so a page behind another's launch cannot start that one.
func (s *webServer) handleWebRelaunch(w http.ResponseWriter, r *http.Request) {
	if !webPostOnly(w, r) {
		return
	}
	key, ok := webIdempotencyKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Argv []string `json:"argv"`
	}
	if _, ok := decodeWebJSON(w, r, &req, "invalid relaunch: "); !ok {
		return
	}
	s.mu.Lock()
	webRun.mu.Lock()
	st, last := s.launched, webRun.argv
	webRun.mu.Unlock()
	s.mu.Unlock()
	if len(last) == 0 || !slices.Equal(last, req.Argv) {
		writeWebError(w, http.StatusConflict, "this is not the last run's command: reload the page")
		return
	}
	s.launch(w, r, key, st, last)
}

// launch starts argv, or st's own command when argv is nil, unless something
// refuses st now.
func (s *webServer) launch(w http.ResponseWriter, r *http.Request, key string, st webState, argv []string) {
	built, blocked, _, err := s.argvForState(r.Context(), st)
	if err != nil {
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	if blocked != "" {
		writeWebError(w, http.StatusBadRequest, blocked)
		return
	}
	if argv == nil {
		argv = built
	}
	// Single-flight: run() installs process-wide signal handlers and
	// writes the process stdout, so two launches in one server process
	// are not supported. Claim the slot and validate (purely) under the
	// same lock acquisition; the goroutine's own full parse registers
	// agents for the run itself.
	fp := fingerprintArgv(argv)
	accepted, err := marshalWebSuccess(map[string]any{"accepted": true, "argv": argv})
	if err != nil {
		writeWebError(w, http.StatusInternalServerError, "response encoding failed")
		return
	}
	s.pipeline.Lock()
	defer s.pipeline.Unlock()
	if r.Context().Err() != nil {
		return
	}
	s.mu.Lock()
	// A retry of a launch that already landed replays its acceptance
	// whether the run is still going or long finished: the 202 was the
	// operation, and a second execution would start the reviews again.
	// Checking before the single-flight refusal keeps an in-progress
	// retry distinguishable from a genuinely new launch.
	if status, body, handled, conflict := s.launches.replay(key, fp); handled {
		s.mu.Unlock()
		writeWebReplay(w, status, body, conflict, "Idempotency-Key already used for a different launch")
		return
	}
	if s.running {
		s.mu.Unlock()
		writeWebError(w, http.StatusConflict, "a run is already in progress")
		return
	}
	if _, err := parseFlagsMode(argv, false); err != nil {
		s.mu.Unlock()
		writeWebError(w, http.StatusBadRequest, err.Error())
		return
	}
	gate := runner.NewPauseGate()
	setWebTap(s.onRunEvent, gate)
	webRun.start(argv, gate, s.clock()())
	s.running, s.launched = true, st
	// Recorded under the lock acquisition that claimed the slot, so a
	// concurrent duplicate cannot slip between the claim and the ledger entry.
	s.launches.record(key, fp, http.StatusAccepted, accepted)
	s.mu.Unlock()

	go func() {
		code := run(argv)
		s.mu.Lock()
		s.running = false
		setWebTap(nil, nil)
		webRun.finish(code, notedExit(), s.clock()())
		s.mu.Unlock()
		if s.out != nil {
			fmt.Fprintf(s.out, "gauntlet web: run finished (exit %d)\n", code)
		}
	}()
	writeWebLaunchResponse(w, http.StatusAccepted, accepted)
}

// configureDryRunAgents registers this dry run's --agent-cmd definitions
// (and the file's, idempotently) for a suggester launch, returning a
// restore that puts back exactly the names it touched. Caller holds
// s.pipeline.
func (s *webServer) configureDryRunAgents(cmds []string) (func(), error) {
	type pending struct {
		name string
		def  agent.Custom
	}
	var todo []pending
	saved := map[string]agent.Custom{}
	existed := map[string]bool{}
	// restore puts back exactly the names configureDryRunAgents touched.
	// A failed re-registration is named on s.out at the moment it happens:
	// the restore func itself returns nothing, and its caller cannot tell a
	// restored registry from one still holding the dry run's definition.
	restore := func() {
		for name, def := range saved {
			if existed[name] {
				if err := agent.ReplaceCustom(name, def); err != nil && s.out != nil {
					fmt.Fprintf(s.out, "gauntlet web: cannot restore custom agent %s: %v\n", name, err)
				}
			} else {
				agent.Unregister(name)
			}
		}
	}
	for _, raw := range cmds {
		name, def, err := agent.ParseAgentCmd(raw)
		if err != nil {
			return nil, fmt.Errorf("--agent-cmd %s: %w", raw, err)
		}
		if _, dup := saved[name]; !dup {
			old, ok := agent.CustomDef(name)
			saved[name] = old
			existed[name] = ok
		}
		todo = append(todo, pending{name, def})
	}
	if path := agent.CustomFilePath(); path != "" {
		if err := agent.LoadCustomFile(path); err != nil {
			restore()
			return nil, err
		}
	}
	for _, p := range todo {
		if err := agent.ReplaceCustom(p.name, p.def); err != nil {
			restore()
			return nil, fmt.Errorf("--agent-cmd: %w", err)
		}
	}
	return restore, nil
}
