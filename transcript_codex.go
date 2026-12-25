package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// codexScanEvery paces the search for new sub-agent rollouts; their own files are followed every poll.
const codexScanEvery = 10 * time.Second

var codexZstd, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))

// codexTailer follows a Codex rollout: {"timestamp":…,"type":"response_item"|"event_msg"|…,"payload":{…}}.
type codexTailer struct {
	lf      lineFile
	zstRead bool // a .jsonl.zst is a finished session: read once
	child   bool // a sub-agent's rollout, which does not look for agents of its own
	id      string
	created time.Time
	pending map[string]pendingCall
	calls   map[string]codexCall
	cells   []Job
	cellsAt time.Time
	subs    map[string]*codexSub // by rollout path without .zst
	notSub  map[string]bool
	scanAt  time.Time
	total   int64 // thread token total of the last token_count, to skip repeats
	asked   string
	askedAt time.Time
	idle    bool // task_started opened a turn after a finished one; its prompt is still to come
	s       Session
}

// codexCall is an open exec call (its intent) or a wait on a background cell.
type codexCall struct{ intent, cell string }

type codexSub struct {
	label   string
	created time.Time
	t       *codexTailer
}

func newCodexTailer(path string) *codexTailer {
	return &codexTailer{
		lf:      lineFile{path: path},
		pending: map[string]pendingCall{},
		calls:   map[string]codexCall{},
		subs:    map[string]*codexSub{},
		notSub:  map[string]bool{},
		s:       Session{File: path},
	}
}

func (t *codexTailer) update() error {
	var err error
	if strings.HasSuffix(t.s.File, ".zst") {
		if !t.zstRead {
			err = t.readZst()
			t.zstRead = err == nil
		}
	} else {
		err = t.lf.follow(func() {
			child := t.child
			*t = *newCodexTailer(t.s.File)
			t.child = child
		}, t.handle)
	}
	if err != nil {
		return err
	}
	if !t.child {
		t.updateSubs()
	}
	t.jobs()
	return nil
}

func (t *codexTailer) readZst() error {
	raw, err := os.ReadFile(t.s.File)
	if err != nil {
		return err
	}
	data, err := codexZstd.DecodeAll(raw, nil)
	if err != nil {
		return err
	}
	window := len(data) - fullWindow
	for off := 0; off < len(data); {
		end := bytes.IndexByte(data[off:], '\n')
		if end < 0 {
			end = len(data) - off
		}
		t.handle(data[off:off+end], off >= window)
		off += end + 1
	}
	return nil
}

// updateSubs follows rollouts of agents this session spawned.
func (t *codexTailer) updateSubs() {
	if t.id == "" {
		return
	}
	if time.Since(t.scanAt) >= codexScanEvery {
		t.scanAt = time.Now()
		t.scanSubs()
	}
	for key, sub := range t.subs {
		// Finished sub-agent rollouts get compressed; the next scan finds the .zst.
		if err := sub.t.update(); errors.Is(err, os.ErrNotExist) {
			delete(t.subs, key)
		}
	}
}

func (t *codexTailer) scanSubs() {
	root, ok := codexSessionsRoot(t.s.File)
	if !ok {
		return
	}
	plain, _ := filepath.Glob(root + "/*/*/*/rollout-*.jsonl")
	zst, _ := filepath.Glob(root + "/*/*/*/rollout-*.jsonl.zst")
	for _, f := range append(plain, zst...) {
		key := strings.TrimSuffix(f, ".zst")
		if key == t.s.File || t.subs[key] != nil || t.notSub[key] {
			continue
		}
		// Written before this session began, it cannot be one of its agents.
		if st, err := os.Stat(f); err != nil || st.ModTime().Before(t.created) {
			t.notSub[key] = true
			continue
		}
		m, ok := readCodexMeta(f)
		if !ok {
			continue // possibly still being written; look again next scan
		}
		sp := m.spawn()
		if sp == nil || sp.ParentThreadID != t.id {
			t.notSub[key] = true
			continue
		}
		label := strings.TrimPrefix(sp.AgentPath, "/root/")
		if sp.AgentNickname != "" {
			label = strings.TrimSpace(label + " (" + sp.AgentNickname + ")")
		}
		c := newCodexTailer(f)
		c.child = true
		t.subs[key] = &codexSub{label: label, created: m.created(f), t: c}
	}
}

// codexSessionsRoot finds <sessions> in <sessions>/YYYY/MM/DD/rollout-….jsonl.
func codexSessionsRoot(path string) (string, bool) {
	dir := filepath.Dir(path)
	for _, n := range []int{2, 2, 4} {
		base := filepath.Base(dir)
		if len(base) != n || strings.Trim(base, "0123456789") != "" {
			return "", false
		}
		dir = filepath.Dir(dir)
	}
	return dir, true
}

// jobs lists sub-agents (oldest first), then background exec cells.
func (t *codexTailer) jobs() {
	if len(t.subs) == 0 && len(t.cells) == 0 {
		return
	}
	subs := make([]*codexSub, 0, len(t.subs))
	for _, s := range t.subs {
		subs = append(subs, s)
	}
	sort.Slice(subs, func(i, j int) bool {
		if !subs[i].created.Equal(subs[j].created) {
			return subs[i].created.Before(subs[j].created)
		}
		return subs[i].t.id < subs[j].t.id
	})
	jobs := make([]Job, 0, len(subs)+len(t.cells))
	at := t.cellsAt
	for _, sub := range subs {
		cs := &sub.t.s
		j := Job{ID: sub.t.id, Type: "subagent", Status: "running", Label: sub.label, Stage: cs.Action}
		if cs.TurnEnded {
			j.Status = "completed"
		}
		if cs.LastTextAt.After(cs.ActionAt) {
			j.Stage = firstLine(cs.LastText)
		}
		jobs = append(jobs, j)
		if cs.LastEvent.After(at) {
			at = cs.LastEvent
		}
	}
	jobs = append(jobs, t.cells...)
	t.s.Jobs, t.s.JobsAt = jobs, at
}

// cell tracks background exec cells: an exec that answers "Script running with cell ID N"
// keeps running until a wait on cell N returns anything else.
func (t *codexTailer) cell(c codexCall, out string, ts time.Time) {
	m := codexCellRe.FindStringSubmatch(out)
	switch {
	case m != nil && c.cell == "":
		t.cells = append(t.cells, Job{ID: "cell " + m[1], Type: "exec", Status: "running", Label: "exec cell " + m[1], Stage: c.intent})
		t.cellsAt = ts
	case m == nil && c.cell != "":
		for i := range t.cells {
			if t.cells[i].ID == "cell "+c.cell && t.cells[i].Status == "running" {
				t.cells[i].Status, t.cellsAt = "completed", ts
			}
		}
	}
}

var codexCellRe = regexp.MustCompile(`^\s*Script running with cell ID (\S+)`)

const codexPatchBegin = "*** Begin Patch"

var (
	codexKeyType      = []byte(`"type":"`)
	codexKeyPlan      = []byte(`update_plan`)
	codexKeyPatch     = []byte(codexPatchBegin)
	codexKeyUserItem  = []byte(`"UserMessage"`)
	codexKeyAssistant = []byte(`"role":"assistant"`)
)

// codexEarly picks the lines before the tail window that still matter: the plan, prompts,
// edits and what feeds session stats. The payload's own type follows the record's.
func codexEarly(line []byte) bool {
	_, rest, _ := bytes.Cut(line, codexKeyType)
	_, rest, _ = bytes.Cut(rest, codexKeyType)
	end := bytes.IndexByte(rest, '"')
	if end < 0 {
		return false
	}
	switch string(rest[:end]) {
	case "token_count", "context_compacted", "task_started", "task_complete", "turn_aborted", "user_message":
		return true
	case "item_completed":
		return bytes.Contains(rest, codexKeyUserItem)
	case "message":
		return bytes.Contains(rest, codexKeyAssistant)
	case "function_call", "custom_tool_call", "local_shell_call":
		return bytes.Contains(rest, codexKeyPlan) || bytes.Contains(rest, codexKeyPatch)
	}
	return false
}

type codexText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type codexLine struct {
	Payload struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   []codexText     `json:"content"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		CallID    string          `json:"call_id"`
		Output    json.RawMessage `json:"output"`
		Message   string          `json:"message"`
		Item      struct {
			Type    string      `json:"type"`
			Content []codexText `json:"content"`
		} `json:"item"`
		Info *struct {
			Total  codexTokens `json:"total_token_usage"`
			Last   codexTokens `json:"last_token_usage"`
			Window int64       `json:"model_context_window"`
		} `json:"info"`
		RateLimits *struct {
			Primary   *codexLimit `json:"primary"`
			Secondary *codexLimit `json:"secondary"`
		} `json:"rate_limits"`
	} `json:"payload"`
}

// codexTokens is OpenAI-style: input_tokens includes the cached ones.
type codexTokens struct {
	Input     int64 `json:"input_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Output    int64 `json:"output_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
	Tokens    int64 `json:"total_tokens"`
}

type codexLimit struct {
	Used     float64 `json:"used_percent"`
	Minutes  int64   `json:"window_minutes"`
	ResetsAt int64   `json:"resets_at"`
	ResetsIn int64   `json:"resets_in_seconds"`
}

func (c codexTokens) usage() Usage {
	return Usage{Input: max(c.Input-c.Cached, 0), CacheRead: c.Cached, Output: c.Output, Reasoning: c.Reasoning}
}

// limit names a window by its length; resets_in_seconds counts from the event's time.
func (c *codexLimit) limit(ts time.Time) Limit {
	l := Limit{Used: c.Used}
	switch {
	case c.Minutes == 300:
		l.Name = "5h"
	case c.Minutes == 10080:
		l.Name = "week"
	case c.Minutes%60 == 0:
		l.Name = strconv.FormatInt(c.Minutes/60, 10) + "h"
	default:
		l.Name = strconv.FormatInt(c.Minutes, 10) + "m"
	}
	switch {
	case c.ResetsAt > 0:
		l.Resets = time.Unix(c.ResetsAt, 0)
	case c.ResetsIn > 0 && !ts.IsZero():
		l.Resets = ts.Add(time.Duration(c.ResetsIn) * time.Second)
	}
	return l
}

// codexTopType is the record's "type"; it follows only timestamp and ordinal, so it is the first one.
func codexTopType(line []byte) string {
	i := bytes.Index(line, codexKeyType)
	if i < 0 {
		return ""
	}
	rest := line[i+len(codexKeyType):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return string(rest[:j])
}

// codexKnown are the record types the parser reads or knowingly skips; a response_item
// counts by its payload type, since that is where the conversation is.
var codexKnown = map[string]bool{
	"session_meta": true, "turn_context": true, "compacted": true, "event_msg": true,
	"token_usage_record": true, "world_state": true, "inter_agent_communication_metadata": true,
	"response_item/message": true, "response_item/reasoning": true,
	"response_item/function_call": true, "response_item/function_call_output": true,
	"response_item/custom_tool_call": true, "response_item/custom_tool_call_output": true,
	"response_item/local_shell_call": true, "response_item/web_search_call": true,
	"response_item/additional_tools": true, "response_item/agent_message": true,
	"response_item/ghost_snapshot": true,
}

func (t *codexTailer) handle(line []byte, inWindow bool) {
	ts := lineTime(line)
	if !ts.IsZero() {
		t.s.LastEvent = ts
	}
	typ := codexTopType(line)
	if inWindow && typ != "response_item" {
		t.s.note(typ, codexKnown[typ], 1)
	}
	switch typ {
	case "session_meta":
		if t.id == "" {
			var m codexMeta
			if json.Unmarshal(line, &m) == nil {
				t.id, t.created = m.Payload.ID, m.Payload.Timestamp
				t.s.Version = m.Payload.CLIVersion
			}
		}
		return
	case "turn_context":
		var c struct {
			Payload struct {
				Model string `json:"model"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &c) == nil && c.Payload.Model != "" {
			t.s.Model = c.Payload.Model
		}
		return
	case "compacted":
		t.s.compacted(ts)
		return
	case "response_item", "event_msg":
	default:
		return
	}
	if !inWindow && !codexEarly(line) {
		return
	}
	var l codexLine
	var typeErr *json.UnmarshalTypeError
	if err := json.Unmarshal(line, &l); err != nil && !errors.As(err, &typeErr) {
		return
	}
	p := &l.Payload
	if inWindow && typ == "response_item" {
		key := typ + "/" + p.Type
		t.s.note(key, codexKnown[key], 1)
	}
	if typ == "event_msg" {
		switch p.Type {
		case "task_started":
			t.idle = t.s.TurnEnded
			t.s.TurnEnded = false
		case "task_complete", "turn_aborted":
			t.s.TurnEnded = true
			clear(t.pending)
			clear(t.calls)
		case "token_count":
			t.tokens(&l, ts)
		case "context_compacted":
			// Rollouts that also write a compacted record have already counted this one.
			if ts.Sub(t.s.CompactedAt) > time.Minute {
				t.s.compacted(ts)
			}
		case "user_message":
			t.goal(p.Message, ts)
		case "item_completed":
			if p.Item.Type == "UserMessage" {
				t.goal(codexJoin(p.Item.Content), ts)
			}
		}
		return
	}
	switch p.Type {
	case "message":
		if p.Role == "assistant" {
			if s := codexJoin(p.Content); s != "" {
				t.s.LastText, t.s.LastTextAt = s, ts
				t.idle = false
			}
		}
	case "function_call", "custom_tool_call", "local_shell_call":
		name, args := p.Name, p.Arguments
		if p.Type == "custom_tool_call" {
			args = p.Input
		}
		if name == "" {
			name = "shell"
		}
		if ph := codexCallPlan(name, args); ph != nil {
			t.s.Phases = ph
		}
		if strings.Contains(args, codexPatchBegin) {
			for _, m := range codexPatchRe.FindAllStringSubmatch(args, -1) {
				t.s.edited(m[1])
			}
		}
		if !inWindow {
			break
		}
		intent := codexIntent(args)
		t.pending[p.CallID] = pendingCall{name, ts}
		t.s.Action, t.s.ActionAt = name+" · "+intent, ts
		switch name {
		case "exec":
			t.calls[p.CallID] = codexCall{intent: intent}
		case "wait":
			var w struct {
				CellID json.RawMessage `json:"cell_id"`
			}
			if json.Unmarshal([]byte(args), &w) == nil && len(w.CellID) > 0 {
				t.calls[p.CallID] = codexCall{cell: strings.Trim(string(w.CellID), `"`)}
			}
		}
	case "function_call_output", "custom_tool_call_output":
		delete(t.pending, p.CallID)
		out := codexOutput(p.Output)
		if codexFailed(out) {
			t.s.ErrStreak++
		} else {
			t.s.ErrStreak = 0
		}
		if c, ok := t.calls[p.CallID]; ok {
			delete(t.calls, p.CallID)
			t.cell(c, out, ts)
		}
	}
}

// tokens reads a token_count event: thread totals, the last request's usage and context,
// and the rate limits, which rate-limit-only events carry alone.
func (t *codexTailer) tokens(l *codexLine, ts time.Time) {
	p := &l.Payload
	if i := p.Info; i != nil {
		t.s.Tokens = i.Total.Tokens
		if i.Window > 0 {
			t.s.ContextMax = i.Window
		}
		// A repeated total re-reports the last request; after a compaction it carries the new context.
		if i.Total.Tokens != t.total {
			t.total = i.Total.Tokens
			t.s.addUsage(i.Last.usage(), "")
		} else if i.Last.Input > 0 {
			t.s.Context = i.Last.Input
		}
	}
	if r := p.RateLimits; r != nil && (r.Primary != nil || r.Secondary != nil) {
		var ls []Limit
		for _, c := range []*codexLimit{r.Primary, r.Secondary} {
			if c != nil {
				ls = append(ls, c.limit(ts))
			}
		}
		t.s.Limits = ls
	}
}

// goal takes a user prompt; some rollouts record one prompt both as an event and an item.
func (t *codexTailer) goal(text string, ts time.Time) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	if text != t.asked || ts.Sub(t.askedAt).Abs() > 5*time.Second {
		// The prompt lands after task_started, which already reopened the turn.
		t.s.TurnEnded = t.s.TurnEnded || t.idle
		t.s.prompt(ts)
	}
	t.asked, t.askedAt, t.idle = text, ts, false
	t.s.Goal, t.s.GoalAt = text, ts
	t.s.TurnEnded, t.s.ErrStreak = false, 0
}

func codexJoin(parts []codexText) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return strings.TrimSpace(b.String())
}

// codexOutput flattens a tool output: a string, or a list of {"type":"input_text","text":…}.
func codexOutput(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []codexText
	if json.Unmarshal(raw, &parts) == nil {
		return codexJoin(parts)
	}
	return string(raw)
}

// A shell result reports its exit code as "Process exited with code N" or "exit_code":N.
var codexExitRe = regexp.MustCompile(`(?:Process exited with code|"exit_code":)\s*(-?\d+)`)

func codexFailed(out string) bool {
	if strings.HasPrefix(strings.TrimSpace(out), "Script failed") {
		return true
	}
	m := codexExitRe.FindStringSubmatch(out)
	return m != nil && m[1] != "0"
}

var (
	// Matches JSON ("step": "…") and JS object literals (step: "…") alike.
	codexPlanRe = regexp.MustCompile(`"?step"?\s*:\s*("(?:[^"\\]|\\.)*")\s*,\s*"?status"?\s*:\s*"(\w+)"`)
	codexCmdRe  = regexp.MustCompile(`"?\bcmd"?\s*:\s*("(?:[^"\\]|\\.)*")`)
	// A patch may sit in a JSON or JS string, so a path also ends at an escaped newline or a quote.
	codexPatchRe = regexp.MustCompile(`\*\*\* (?:Update File|Add File|Delete File|Move to): ([^\n"]+?)\s*(?:\\n|\n|"|$)`)
	codexSpaceRe = regexp.MustCompile(`\s+`)
)

// codexCallPlan reads an update_plan call, direct or from a code-mode script that runs
// `tools.update_plan({plan: [...]})`; the last call in a script wins.
func codexCallPlan(name, args string) []Phase {
	if name == "update_plan" {
		return codexPlan(args)
	}
	if i := strings.LastIndex(args, "update_plan("); i >= 0 {
		return codexPlan(args[i:])
	}
	return nil
}

func codexPlan(args string) []Phase {
	m := codexPlanRe.FindAllStringSubmatch(args, -1)
	if m == nil {
		return nil
	}
	ph := Phase{Name: "Plan"}
	for _, s := range m {
		ph.Tasks = append(ph.Tasks, Task{Content: codexUnquote(s[1]), Status: s[2]})
	}
	return []Phase{ph}
}

func codexUnquote(q string) string {
	var s string
	if json.Unmarshal([]byte(q), &s) == nil {
		return s
	}
	return strings.Trim(q, `"`)
}

// codexIntent summarizes a call's arguments: the shell command, the patched file, or the
// first line of a script.
func codexIntent(args string) string {
	var a struct {
		Cmd         string          `json:"cmd"`
		Command     json.RawMessage `json:"command"`
		Explanation string          `json:"explanation"`
		Message     string          `json:"message"`
	}
	var s string
	if json.Unmarshal([]byte(args), &a) == nil {
		var argv []string
		switch {
		case a.Cmd != "":
			s = a.Cmd
		case json.Unmarshal(a.Command, &argv) == nil && len(argv) > 0:
			s = argv[len(argv)-1]
		case json.Unmarshal(a.Command, &s) == nil:
		case a.Explanation != "":
			s = a.Explanation
		default:
			s = a.Message
		}
	} else if m := codexCmdRe.FindStringSubmatch(args); m != nil {
		s = codexUnquote(m[1])
	} else if m := codexPatchRe.FindStringSubmatch(args); m != nil {
		s = m[1]
	} else {
		for _, l := range strings.Split(args, "\n") {
			if s = strings.TrimSpace(l); s != "" {
				break
			}
		}
	}
	return clip(strings.TrimSpace(codexSpaceRe.ReplaceAllString(s, " ")), 120)
}

// snapshot returns a copy safe to publish, with pending calls ordered by start time.
func (t *codexTailer) snapshot() *Session {
	s := t.s
	calls := make([]pendingCall, 0, len(t.pending))
	for _, c := range t.pending {
		calls = append(calls, c)
	}
	sort.Slice(calls, func(i, j int) bool { return calls[i].at.Before(calls[j].at) })
	s.Pending, s.PendingAt = nil, time.Time{}
	for _, c := range calls {
		s.Pending = append(s.Pending, c.name)
	}
	if len(calls) > 0 {
		s.PendingAt = calls[0].at
	}
	s.Files = append([]string(nil), s.Files...)
	s.Goal = clip(s.Goal, 600)
	s.LastText = clip(s.LastText, replyChars)
	return &s
}
