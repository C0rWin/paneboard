package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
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
	off     int64
	partial []byte
	pending map[string]pendingCall
	s       Session
	// msgCost sums assistant message usage: pi has no model_usage lines, omp counts those.
	msgCost bool
}

func newPiTailer(path string) *piTailer {
	return &piTailer{pending: map[string]pendingCall{}, s: Session{File: path}}
}

func (t *piTailer) update() error {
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
		msgCost := t.msgCost
		*t = *newPiTailer(t.s.File)
		t.msgCost = msgCost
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
	t.consume(bufio.NewReaderSize(f, 1<<20), window)
	return nil
}

// consume reads complete lines; a trailing partial line is kept for the next call.
func (t *piTailer) consume(r *bufio.Reader, window int64) {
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
			return
		}
	}
}

var (
	pfxUsage     = []byte(`{"type":"model_usage"`)
	pfxMessage   = []byte(`{"type":"message"`)
	keyTodo      = []byte(`"toolName":"todo"`)
	keyAssistant = []byte(`"role":"assistant"`)
	keyTS        = []byte(`"timestamp":"`)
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

type msgUsage struct {
	Cost struct {
		Total float64 `json:"total"`
	} `json:"cost"`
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

func (t *piTailer) handle(line []byte, inWindow bool) {
	ts := lineTime(line)
	if !ts.IsZero() {
		t.s.LastEvent = ts
	}
	switch {
	case bytes.HasPrefix(line, pfxUsage):
		var u struct {
			Usage msgUsage `json:"usage"`
		}
		if json.Unmarshal(line, &u) == nil {
			t.s.Cost += u.Usage.Cost.Total
		}
	case bytes.HasPrefix(line, pfxMessage):
		if !inWindow && !bytes.Contains(line, keyTodo) {
			if t.msgCost && bytes.Contains(line, keyAssistant) {
				var u struct {
					Message struct {
						Usage msgUsage `json:"usage"`
					} `json:"message"`
				}
				if json.Unmarshal(line, &u) == nil {
					t.s.Cost += u.Message.Usage.Cost.Total
				}
			}
			return
		}
		var m msgLine
		if json.Unmarshal(line, &m) != nil {
			return
		}
		t.message(&m, ts)
	}
}

func (t *piTailer) message(m *msgLine, ts time.Time) {
	msg := &m.Message
	switch msg.Role {
	case "user":
		if msg.Attribution != "" && msg.Attribution != "user" {
			return
		}
		if text := contentText(msg.Content); text != "" {
			t.s.Goal, t.s.GoalAt = text, ts
			t.s.TurnEnded, t.s.ErrStreak = false, 0
		}
	case "assistant":
		if t.msgCost {
			t.s.Cost += msg.Usage.Cost.Total
		}
		var parts []part
		_ = json.Unmarshal(msg.Content, &parts)
		for _, p := range parts {
			switch p.Type {
			case "text":
				if s := strings.TrimSpace(p.Text); s != "" {
					t.s.LastText, t.s.LastTextAt = s, ts
				}
			case "toolCall":
				t.pending[p.ID] = pendingCall{p.Name, ts}
				t.s.Action, t.s.ActionAt = p.Name, ts
				if desc := callIntent(p); desc != "" {
					t.s.Action += " · " + desc
				}
			}
		}
		t.s.TurnEnded = msg.StopReason != "toolUse"
		if t.s.TurnEnded {
			clear(t.pending)
		}
	case "toolResult":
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
