package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
)

// Only the transcript tail is fully decoded on first read; todo results and cost lines are
// cheap to spot by prefix, so those are taken from the whole file.
const fullWindow = 8 << 20

type pendingCall struct {
	name string
	at   time.Time
}

// piTailer follows a pi-coding-agent session jsonl; omp, a pi fork, writes the same format.
type piTailer struct {
	lf      lineFile
	pending map[string]pendingCall
	s       Session
	first   time.Time // Started until the first prompt
}

func newPiTailer(path string) *piTailer {
	return &piTailer{lf: lineFile{path: path}, pending: map[string]pendingCall{}, s: Session{File: path}}
}

func (t *piTailer) update() error {
	return t.lf.follow(func() { *t = *newPiTailer(t.s.File) }, t.handle)
}

var (
	pfxUsage      = []byte(`{"type":"model_usage"`)
	pfxMessage    = []byte(`{"type":"message"`)
	pfxModel      = []byte(`{"type":"model_change"`)
	pfxCompaction = []byte(`{"type":"compaction"`)
	keyTodo       = []byte(`"toolName":"todo"`)
	keyAssistant  = []byte(`"role":"assistant"`)
	keyUser       = []byte(`"role":"user"`)
	keyTS         = []byte(`"timestamp":"`)
)

func lineTime(line []byte) time.Time {
	i := bytes.Index(line, keyTS)
	if i < 0 {
		return time.Time{}
	}
	rest := line[i+len(keyTS):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return time.Time{}
	}
	ts, _ := time.Parse(time.RFC3339Nano, string(rest[:j]))
	return ts
}

// msgUsage is pi-ai's normalized usage: input excludes cached tokens for every provider.
type msgUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Reasoning  int64 `json:"reasoningTokens"` // omp only, part of output
	Cost       struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

func (u msgUsage) tokens() Usage {
	return Usage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Reasoning: u.Reasoning}
}

type part struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Intent    string          `json:"intent"`
	Arguments json.RawMessage `json:"arguments"`
}

type msgLine struct {
	Message struct {
		Role        string          `json:"role"`
		Model       string          `json:"model"`
		Content     json.RawMessage `json:"content"`
		StopReason  string          `json:"stopReason"`
		ToolCallID  string          `json:"toolCallId"`
		ToolName    string          `json:"toolName"`
		IsError     bool            `json:"isError"`
		Attribution string          `json:"attribution"`
		Details     json.RawMessage `json:"details"`
		Usage       msgUsage        `json:"usage"`
	} `json:"message"`
}

// piKnown are the record types pi and omp write that the parser reads or knowingly skips; a
// message counts by its role.
var piKnown = map[string]bool{
	"session": true, "model_change": true, "thinking_level_change": true, "compaction": true,
	"custom": true, "custom_message": true, "model_usage": true, "title": true, "title_change": true,
	"credential_pin": true, "ttsr_injection": true, "branch_summary": true, "label": true, "session_info": true,
	"message/user": true, "message/assistant": true, "message/toolResult": true, "message/bashExecution": true,
	"message/custom": true, "message/developer": true, "message/fileMention": true,
	"message/branchSummary": true, "message/compactionSummary": true,
}

// piTopType is the record's type: pi and omp write it as the first key.
func piTopType(line []byte) string {
	rest, ok := bytes.CutPrefix(line, pfxType)
	if !ok {
		return ""
	}
	typ, _, _ := bytes.Cut(rest, []byte{'"'})
	return string(typ)
}

func (t *piTailer) handle(line []byte, inWindow bool) {
	ts := lineTime(line)
	if !ts.IsZero() {
		t.s.LastEvent = ts
		if t.first.IsZero() {
			t.first = ts
		}
	}
	if inWindow {
		if typ := piTopType(line); typ != "message" {
			t.s.note(typ, piKnown[typ], 1)
		}
	}
	// Cost is assistant message usage plus omp's model_usage lines (its background calls).
	// Tokens and context count only the conversation's own responses.
	switch {
	case bytes.HasPrefix(line, pfxUsage):
		var u struct {
			Usage msgUsage `json:"usage"`
		}
		if json.Unmarshal(line, &u) == nil {
			t.s.Cost += u.Usage.Cost.Total
		}
	case bytes.HasPrefix(line, pfxModel):
		// pi writes provider and modelId; omp writes "provider/model".
		var c struct {
			ModelID string `json:"modelId"`
			Model   string `json:"model"`
		}
		if json.Unmarshal(line, &c) != nil {
			return
		}
		if c.ModelID != "" {
			t.s.Model = c.ModelID
		} else if _, m, ok := strings.Cut(c.Model, "/"); ok {
			t.s.Model = m
		} else if c.Model != "" {
			t.s.Model = c.Model
		}
	case bytes.HasPrefix(line, pfxCompaction):
		t.s.compacted(ts)
	case bytes.HasPrefix(line, pfxMessage):
		// Before the window only prompts and responses are read, for turns, tokens and files.
		full := inWindow || bytes.Contains(line, keyTodo)
		if !full && !bytes.Contains(line, keyAssistant) && !bytes.Contains(line, keyUser) {
			return
		}
		var m msgLine
		if json.Unmarshal(line, &m) != nil {
			return
		}
		if inWindow {
			key := "message/" + m.Message.Role
			t.s.note(key, piKnown[key], 1)
		}
		t.message(&m, ts, full)
	}
}

// message applies one transcript message; without full it leaves out tool calls in flight and
// tool results, which the part of the file before the decode window cannot pair up.
func (t *piTailer) message(m *msgLine, ts time.Time, full bool) {
	msg := &m.Message
	switch msg.Role {
	case "user":
		if msg.Attribution != "" && msg.Attribution != "user" {
			return
		}
		if text := contentText(msg.Content); text != "" {
			t.s.prompt(ts)
			t.s.Goal, t.s.GoalAt = text, ts
			t.s.TurnEnded, t.s.ErrStreak = false, 0
		}
	case "assistant":
		t.s.Cost += msg.Usage.Cost.Total
		t.s.addUsage(msg.Usage.tokens(), msg.Model)
		var parts []part
		_ = json.Unmarshal(msg.Content, &parts)
		for _, p := range parts {
			switch p.Type {
			case "text":
				if s := strings.TrimSpace(p.Text); s != "" {
					t.s.LastText, t.s.LastTextAt = s, ts
				}
			case "toolCall":
				t.call(p, ts, full)
			}
		}
		t.s.TurnEnded = msg.StopReason != "toolUse"
		if t.s.TurnEnded {
			clear(t.pending)
		}
	case "toolResult":
		if !full {
			return
		}
		delete(t.pending, msg.ToolCallID)
		if msg.IsError {
			t.s.ErrStreak++
		} else {
			t.s.ErrStreak = 0
		}
		if len(msg.Details) == 0 {
			return
		}
		var d struct {
			Phases []Phase `json:"phases"`
			Jobs   []Job   `json:"jobs"`
		}
		if json.Unmarshal(msg.Details, &d) != nil {
			return
		}
		if msg.ToolName == "todo" && d.Phases != nil {
			t.s.Phases = d.Phases
		}
		if len(d.Jobs) > 0 {
			t.s.Jobs, t.s.JobsAt = d.Jobs, ts
		}
	}
}

func (t *piTailer) call(p part, ts time.Time, full bool) {
	t.editedBy(p)
	if !full {
		return
	}
	t.pending[p.ID] = pendingCall{p.Name, ts}
	t.s.Action, t.s.ActionAt = p.Name, ts
	if desc := callIntent(p); desc != "" {
		t.s.Action += " · " + desc
	}
}

// editedBy records the files an edit or write call names: pi and omp's write take a path, omp's
// edit takes an input with one header per file.
func (t *piTailer) editedBy(p part) {
	if p.Name != "edit" && p.Name != "write" {
		return
	}
	var a struct {
		Path  string `json:"path"`
		Input string `json:"input"`
	}
	if json.Unmarshal(p.Arguments, &a) != nil {
		return
	}
	if a.Path != "" {
		t.edited(a.Path)
		return
	}
	for line := range strings.Lines(a.Input) {
		if path := editHeader(strings.TrimRight(line, "\r\n")); path != "" {
			t.edited(path)
		}
	}
}

// edited skips omp's internal URLs (local://…), which are session artifacts, not files.
func (t *piTailer) edited(path string) {
	if !strings.Contains(path, "://") {
		t.s.edited(path)
	}
}

var patchHeaders = []string{"*** Update File: ", "*** Add File: ", "*** Delete File: ", "*** Move to: "}

// editHeader returns the file an omp edit input line opens: "@@:open path", a hashline
// "[path#1A2B]" section, or an apply_patch "*** Update File: path".
func editHeader(l string) string {
	if p, ok := strings.CutPrefix(l, "@@:open "); ok {
		return strings.TrimSpace(p)
	}
	for _, h := range patchHeaders {
		if p, ok := strings.CutPrefix(l, h); ok {
			return strings.TrimSpace(p)
		}
	}
	if len(l) > 3 && l[0] == '[' && l[len(l)-1] == ']' {
		if i := strings.LastIndexByte(l, '#'); i > 1 && isHex(l[i+1:len(l)-1]) {
			return l[1:i]
		}
	}
	return ""
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return s != ""
}

// callIntent describes a tool call: omp's intent, else the call's main argument, which is
// all pi records.
func callIntent(p part) string {
	if p.Intent != "" {
		return p.Intent
	}
	var a struct {
		I       string `json:"i"`
		Command string `json:"command"`
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
	}
	_ = json.Unmarshal(p.Arguments, &a)
	for _, s := range []string{a.I, a.Command, a.Pattern, a.Path} {
		if s = strings.TrimSpace(s); s != "" {
			first, _, _ := strings.Cut(s, "\n")
			return clip(first, 120)
		}
	}
	return ""
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []part
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

// snapshot returns a copy safe to publish, with pending calls ordered by start time.
func (t *piTailer) snapshot() *Session {
	s := t.s
	if s.Started.IsZero() {
		s.Started = t.first
	}
	s.Files = slices.Clone(s.Files)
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
	s.Goal = clip(s.Goal, 600)
	s.LastText = clip(s.LastText, replyChars)
	return &s
}

// replyChars is how much of the agent's last reply the state keeps: enough to comment on it
// with c, while the details show a few lines.
const replyChars = 16000

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
