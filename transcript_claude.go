package main

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// claudeTailer follows a Claude Code session jsonl. Message lines start with {"parentUuid";
// bookkeeping lines ({"type":"api-request-blob", ...) start with {"type" and are skipped unread.
type claudeTailer struct {
	lf      lineFile
	pending map[string]pendingCall
	costs   map[int64]float64 // cost-state total per process run, keyed by its startTime
	s       Session
}

func newClaudeTailer(path string) *claudeTailer {
	return &claudeTailer{lf: lineFile{path: path}, pending: map[string]pendingCall{}, costs: map[int64]float64{}, s: Session{File: path}}
}

func (t *claudeTailer) update() error {
	return t.lf.follow(func() { *t = *newClaudeTailer(t.s.File) }, t.handle)
}

var (
	pfxClaudeMeta = []byte(`{"type":"`)
	pfxClaudeCost = []byte(`{"type":"cost-state"`)
	keyTodoWrite  = []byte(`"name":"TodoWrite"`)
)

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
}

type claudeLine struct {
	Type             string    `json:"type"`
	Subtype          string    `json:"subtype"`
	Timestamp        time.Time `json:"timestamp"`
	IsMeta           bool      `json:"isMeta"`
	IsSidechain      bool      `json:"isSidechain"`
	IsCompactSummary bool      `json:"isCompactSummary"`
	Origin           *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message struct {
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
	} `json:"message"`
}

func (t *claudeTailer) handle(line []byte, inWindow bool) {
	if bytes.HasPrefix(line, pfxClaudeCost) {
		var c struct {
			StartTime int64   `json:"startTime"`
			Total     float64 `json:"totalCostUSD"`
		}
		if json.Unmarshal(line, &c) == nil {
			t.costs[c.StartTime] = c.Total
			t.s.Cost = 0
			for _, v := range t.costs {
				t.s.Cost += v
			}
		}
		return
	}
	if bytes.HasPrefix(line, pfxClaudeMeta) || !inWindow && !bytes.Contains(line, keyTodoWrite) {
		return
	}
	var l claudeLine
	if json.Unmarshal(line, &l) != nil || l.IsSidechain {
		return
	}
	if !l.Timestamp.IsZero() {
		t.s.LastEvent = l.Timestamp
	}
	switch l.Type {
	case "user":
		if inWindow {
			t.user(&l)
		}
	case "assistant":
		t.assistant(&l, inWindow)
	case "system":
		if l.Subtype == "turn_duration" {
			t.endTurn()
		}
	}
}

func (t *claudeTailer) user(l *claudeLine) {
	if l.IsMeta || l.IsCompactSummary {
		return
	}
	var text string
	if json.Unmarshal(l.Message.Content, &text) != nil {
		var blocks []claudeBlock
		_ = json.Unmarshal(l.Message.Content, &blocks)
		var b strings.Builder
		for _, bl := range blocks {
			switch bl.Type {
			case "tool_result":
				delete(t.pending, bl.ToolUseID)
				if bl.IsError {
					t.s.ErrStreak++
				} else {
					t.s.ErrStreak = 0
				}
			case "text":
				b.WriteString(bl.Text)
			}
		}
		text = b.String()
	}
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return
	case strings.HasPrefix(text, "[Request interrupted by user"):
		t.endTurn()
		return
	case l.Origin != nil && l.Origin.Kind != "human":
		// Task notifications, peer messages and auto-continuations are not the user's request.
		return
	}
	if goal := claudeGoal(text, l.Origin != nil); goal != "" {
		t.s.Goal, t.s.GoalAt = goal, l.Timestamp
		t.s.TurnEnded, t.s.ErrStreak = false, 0
	}
}

// claudeGoal turns a user prompt into a goal. A prompt slash command shows as "/name args";
// local commands, shell escapes and other <tag> injections carry no goal.
func claudeGoal(text string, human bool) string {
	switch {
	case strings.HasPrefix(text, "<command-message>"):
		return strings.TrimSpace(tagText(text, "command-name") + " " + tagText(text, "command-args"))
	case strings.HasPrefix(text, "<command-name>"):
		return ""
	case strings.HasPrefix(text, "<") && !human:
		return ""
	}
	return text
}

func tagText(s, tag string) string {
	_, rest, ok := strings.Cut(s, "<"+tag+">")
	if !ok {
		return ""
	}
	body, _, _ := strings.Cut(rest, "</"+tag+">")
	return strings.TrimSpace(body)
}

// assistant handles one content block per line; outside the read window only todo lists count.
func (t *claudeTailer) assistant(l *claudeLine, inWindow bool) {
	var blocks []claudeBlock
	_ = json.Unmarshal(l.Message.Content, &blocks)
	for _, b := range blocks {
		if b.Type == "tool_use" && b.Name == "TodoWrite" {
			t.todos(b.Input)
		}
	}
	if !inWindow {
		return
	}
	ts := l.Timestamp
	call := false
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if s := strings.TrimSpace(b.Text); s != "" {
				t.s.LastText, t.s.LastTextAt = s, ts
			}
		case "tool_use":
			call = true
			t.pending[b.ID] = pendingCall{b.Name, ts}
			t.s.Action, t.s.ActionAt = b.Name, ts
			if intent := claudeIntent(b.Input); intent != "" {
				t.s.Action += " · " + intent
			}
		}
	}
	if call || l.Message.StopReason == "tool_use" {
		t.s.TurnEnded = false
	} else {
		t.endTurn()
	}
}

// todos maps a TodoWrite call, which always carries the whole list, to a single phase.
func (t *claudeTailer) todos(input json.RawMessage) {
	var in struct {
		Todos []Task `json:"todos"`
	}
	if json.Unmarshal(input, &in) == nil && in.Todos != nil {
		t.s.Phases = []Phase{{Name: "Todos", Tasks: in.Todos}}
	}
}

func (t *claudeTailer) endTurn() {
	t.s.TurnEnded = true
	clear(t.pending)
}

// claudeIntent picks the most descriptive input field of a tool call.
func claudeIntent(raw json.RawMessage) string {
	var a struct {
		Description string `json:"description"`
		Command     string `json:"command"`
		FilePath    string `json:"file_path"`
		Pattern     string `json:"pattern"`
		Query       string `json:"query"`
		URL         string `json:"url"`
		Skill       string `json:"skill"`
		Prompt      string `json:"prompt"`
	}
	_ = json.Unmarshal(raw, &a)
	for _, s := range []string{a.Description, a.Command, a.FilePath, a.Pattern, a.Query, a.URL, a.Skill, a.Prompt} {
		if s = strings.TrimSpace(s); s != "" {
			first, _, _ := strings.Cut(s, "\n")
			return clip(first, 80)
		}
	}
	return ""
}

// snapshot returns a copy safe to publish, with pending calls ordered by start time.
func (t *claudeTailer) snapshot() *Session {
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
