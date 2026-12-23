package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// codexTailer follows a Codex rollout: {"timestamp":…,"type":"response_item"|"event_msg"|…,"payload":{…}}.
type codexTailer struct {
	off     int64
	partial []byte
	pending map[string]pendingCall
	s       Session
}

func newCodexTailer(path string) *codexTailer {
	return &codexTailer{pending: map[string]pendingCall{}, s: Session{File: path}}
}

func (t *codexTailer) update() error {
	f, err := os.Open(t.s.File)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < t.off {
		*t = *newCodexTailer(t.s.File)
	}
	if st.Size() == t.off {
		return nil
	}
	window := int64(0)
	if t.off == 0 {
		window = st.Size() - fullWindow
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if n := len(line); n > 0 {
			start := t.off - int64(len(t.partial))
			t.off += int64(n)
			if line[n-1] == '\n' {
				if len(t.partial) > 0 {
					line = append(t.partial, line...)
					t.partial = nil
				}
				t.handle(bytes.TrimSuffix(line, []byte("\n")), start >= window)
			} else {
				t.partial = append(t.partial, line...)
			}
		}
		if err != nil {
			return nil
		}
	}
}

var (
	codexKeyType      = []byte(`"type":"`)
	codexKeyPlan      = []byte(`update_plan`)
	codexKeyUserItem  = []byte(`"UserMessage"`)
	codexKeyUserEvent = []byte(`"user_message"`)
)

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
	} `json:"payload"`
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

func (t *codexTailer) handle(line []byte, inWindow bool) {
	ts := lineTime(line)
	if !ts.IsZero() {
		t.s.LastEvent = ts
	}
	typ := codexTopType(line)
	if typ != "response_item" && typ != "event_msg" {
		return
	}
	// Before the tail window only the plan and the last request matter.
	if !inWindow && !bytes.Contains(line, codexKeyPlan) && !bytes.Contains(line, codexKeyUserItem) && !bytes.Contains(line, codexKeyUserEvent) {
		return
	}
	var l codexLine
	var typeErr *json.UnmarshalTypeError
	if err := json.Unmarshal(line, &l); err != nil && !errors.As(err, &typeErr) {
		return
	}
	p := &l.Payload
	if typ == "event_msg" {
		switch p.Type {
		case "task_started":
			t.s.TurnEnded = false
		case "task_complete", "turn_aborted":
			t.s.TurnEnded = true
			clear(t.pending)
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
		t.pending[p.CallID] = pendingCall{name, ts}
		t.s.Action, t.s.ActionAt = name+" · "+codexIntent(args), ts
		if ph := codexCallPlan(name, args); ph != nil {
			t.s.Phases = ph
		}
	case "function_call_output", "custom_tool_call_output":
		delete(t.pending, p.CallID)
		if codexFailed(codexOutput(p.Output)) {
			t.s.ErrStreak++
		} else {
			t.s.ErrStreak = 0
		}
	}
}

func (t *codexTailer) goal(text string, ts time.Time) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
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
	codexPlanRe  = regexp.MustCompile(`"?step"?\s*:\s*("(?:[^"\\]|\\.)*")\s*,\s*"?status"?\s*:\s*"(\w+)"`)
	codexCmdRe   = regexp.MustCompile(`"?\bcmd"?\s*:\s*("(?:[^"\\]|\\.)*")`)
	codexPatchRe = regexp.MustCompile(`\*\*\* (?:Update|Add|Delete) File: (\S+)`)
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
	s.Goal = clip(s.Goal, 600)
	s.LastText = clip(s.LastText, 2000)
	return &s
}
