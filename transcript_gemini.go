package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"
)

// geminiTailer follows a Gemini CLI session. The jsonl form starts with a metadata line and
// then appends message records; a message is appended again under the same id whenever it
// changes (tool calls scheduled, then finished), {"$set":…} updates metadata,
// {"$rewindTo":id} drops a message and everything after it and {"$patch":…} syncs records
// with the model's history. Older releases rewrote one .json document holding the same
// messages, which is re-read only when its size or mtime changes.
type geminiTailer struct {
	path    string
	lf      *lineFile // nil for a .json document
	size    int64
	mod     time.Time
	order   []string
	msgs    map[string]*geminiMsg
	updated time.Time
	dirty   bool
	s       Session
}

// geminiMsg keeps what a session needs of one message.
type geminiMsg struct {
	typ    string
	at     time.Time
	text   string
	shown  bool // text is what the user typed, not the expanded prompt
	reply  bool // a user record carrying only tool results
	calls  []geminiCall
	tokens int64
	usage  Usage
	model  string
}

type geminiCall struct {
	name, intent, status string
	file                 string // what an edit tool writes to
	at                   time.Time
	todos                []Task
}

// geminiEdits are the tools that change a file named by their file_path argument.
var geminiEdits = map[string]bool{"write_file": true, "replace": true, "edit": true}

func newGeminiTailer(path string) *geminiTailer {
	t := &geminiTailer{path: path, msgs: map[string]*geminiMsg{}, s: Session{File: path}}
	if strings.HasSuffix(path, ".jsonl") {
		t.lf = &lineFile{path: path}
	}
	return t
}

func (t *geminiTailer) update() error {
	var err error
	if t.lf != nil {
		err = t.lf.follow(t.reset, func(line []byte, _ bool) { t.line(line) })
	} else {
		err = t.document()
	}
	if t.dirty {
		t.dirty = false
		t.derive()
	}
	return err
}

func (t *geminiTailer) reset() {
	t.order, t.updated, t.dirty = nil, time.Time{}, true
	clear(t.msgs)
}

type geminiPart struct {
	Text             string          `json:"text"`
	Thought          bool            `json:"thought"`
	FunctionResponse json.RawMessage `json:"functionResponse"`
}

type geminiRecord struct {
	ID             string          `json:"id"`
	Timestamp      time.Time       `json:"timestamp"`
	Type           string          `json:"type"`
	Content        json.RawMessage `json:"content"`
	DisplayContent json.RawMessage `json:"displayContent"`
	ToolCalls      []struct {
		Name        string          `json:"name"`
		DisplayName string          `json:"displayName"`
		Status      string          `json:"status"`
		Timestamp   time.Time       `json:"timestamp"`
		Args        json.RawMessage `json:"args"`
	} `json:"toolCalls"`
	Tokens *struct {
		Input    int64 `json:"input"`
		Output   int64 `json:"output"`
		Cached   int64 `json:"cached"`
		Thoughts int64 `json:"thoughts"`
		Tool     int64 `json:"tool"`
		Total    int64 `json:"total"`
	} `json:"tokens"`
	Model       string    `json:"model"`
	LastUpdated time.Time `json:"lastUpdated"`
	Set         *struct {
		LastUpdated time.Time      `json:"lastUpdated"`
		Messages    []geminiRecord `json:"messages"`
	} `json:"$set"`
	RewindTo string `json:"$rewindTo"`
	Patch    *struct {
		Updates []struct {
			ID      string          `json:"id"`
			Content json.RawMessage `json:"content"`
		} `json:"updates"`
		OrderIDs []string `json:"orderIds"`
	} `json:"$patch"`
}

func (t *geminiTailer) line(line []byte) {
	var r geminiRecord
	if json.Unmarshal(line, &r) != nil {
		return
	}
	t.dirty = true
	t.touch(r.LastUpdated)
	switch {
	case r.Set != nil:
		t.touch(r.Set.LastUpdated)
		if r.Set.Messages != nil {
			t.order = nil
			clear(t.msgs)
			for i := range r.Set.Messages {
				t.add(&r.Set.Messages[i])
			}
		}
	case r.RewindTo != "":
		// Rewinding to an unknown id empties the session, as the CLI's own loader does.
		i := slices.Index(t.order, r.RewindTo)
		if i < 0 {
			i = 0
		}
		for _, gone := range t.order[i:] {
			delete(t.msgs, gone)
		}
		t.order = t.order[:i]
	case r.Patch != nil:
		t.patch(r.Patch.OrderIDs)
		for _, u := range r.Patch.Updates {
			if m := t.msgs[u.ID]; m != nil && u.Content != nil && !m.shown {
				text, reply := geminiText(u.Content)
				m.text, m.reply = clip(text, 2000), m.typ == "user" && reply && text == ""
			}
		}
	case r.ID != "":
		t.add(&r)
	}
}

// patch reorders messages as the CLI does: ids missing from order keep their place in front.
// Its removeIds are not applied: they drop a cancelled call and the "Request cancelled."
// notice, which are what tell that the turn ended.
func (t *geminiTailer) patch(order []string) {
	if len(order) == 0 {
		return
	}
	listed := make(map[string]bool, len(order))
	for _, id := range order {
		if t.msgs[id] != nil {
			listed[id] = true
		}
	}
	kept := make([]string, 0, len(t.order))
	for _, id := range t.order {
		if !listed[id] {
			kept = append(kept, id)
		}
	}
	for _, id := range order {
		if listed[id] {
			kept = append(kept, id)
			delete(listed, id)
		}
	}
	t.order = kept
}

// document re-reads a whole-file session when it changed since the last read.
func (t *geminiTailer) document() error {
	st, err := os.Stat(t.path)
	if err != nil {
		return err
	}
	if st.Size() == t.size && st.ModTime().Equal(t.mod) {
		return nil
	}
	b, err := os.ReadFile(t.path)
	if err != nil {
		return err
	}
	var doc struct {
		LastUpdated time.Time      `json:"lastUpdated"`
		Messages    []geminiRecord `json:"messages"`
	}
	if json.Unmarshal(b, &doc) != nil {
		// Caught mid-write: keep the last good read and retry next time.
		return nil
	}
	t.size, t.mod = st.Size(), st.ModTime()
	t.reset()
	t.touch(doc.LastUpdated)
	for i := range doc.Messages {
		t.add(&doc.Messages[i])
	}
	return nil
}

func (t *geminiTailer) touch(at time.Time) {
	if at.After(t.updated) {
		t.updated = at
	}
}

// add stores a message, replacing an earlier version with the same id in place.
func (t *geminiTailer) add(r *geminiRecord) {
	if r.ID == "" {
		return
	}
	m := &geminiMsg{typ: r.Type, at: r.Timestamp}
	text, reply := geminiText(r.Content)
	if r.Type == "user" {
		if shown, _ := geminiText(r.DisplayContent); shown != "" {
			text, m.shown = shown, true
		}
		m.reply = reply && text == ""
	}
	m.text = clip(text, 2000)
	if tk := r.Tokens; tk != nil {
		m.tokens = tk.Total
		// Gemini's prompt count includes the cached part and its output leaves thoughts out;
		// tool-use prompt tokens are input too, so the parts add up to total.
		m.usage = Usage{Input: max(tk.Input-tk.Cached, 0) + tk.Tool, Output: tk.Output + tk.Thoughts,
			CacheRead: tk.Cached, Reasoning: tk.Thoughts}
	}
	m.model = r.Model
	for _, c := range r.ToolCalls {
		gc := geminiCall{name: c.DisplayName, intent: geminiIntent(c.Args), status: c.Status, at: c.Timestamp}
		if gc.name == "" {
			gc.name = c.Name
		}
		if geminiEdits[c.Name] {
			var a struct {
				FilePath string `json:"file_path"`
			}
			_ = json.Unmarshal(c.Args, &a)
			gc.file = a.FilePath
		}
		if c.Name == "write_todos" {
			gc.todos = geminiTodos(c.Args)
		}
		m.calls = append(m.calls, gc)
	}
	if _, ok := t.msgs[r.ID]; !ok {
		t.order = append(t.order, r.ID)
	}
	t.msgs[r.ID] = m
}

// geminiText joins the text parts of a content field (a string or a part list), leaving out
// thoughts; reply reports parts that carry tool results.
func geminiText(raw json.RawMessage) (text string, reply bool) {
	if len(raw) == 0 {
		return "", false
	}
	if raw[0] == '"' {
		_ = json.Unmarshal(raw, &text)
		return strings.TrimSpace(text), false
	}
	var parts []geminiPart
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		if p.FunctionResponse != nil {
			reply = true
		}
		if !p.Thought {
			b.WriteString(p.Text)
		}
	}
	return strings.TrimSpace(b.String()), reply
}

// geminiIntent picks the most descriptive argument of a tool call.
func geminiIntent(raw json.RawMessage) string {
	var a struct {
		Description  string `json:"description"`
		Command      string `json:"command"`
		FilePath     string `json:"file_path"`
		AbsolutePath string `json:"absolute_path"`
		DirPath      string `json:"dir_path"`
		Pattern      string `json:"pattern"`
		Query        string `json:"query"`
		URL          string `json:"url"`
		Prompt       string `json:"prompt"`
		Name         string `json:"name"`
	}
	_ = json.Unmarshal(raw, &a)
	for _, s := range []string{a.Description, a.Command, a.FilePath, a.AbsolutePath, a.Pattern, a.Query, a.URL, a.Prompt, a.DirPath, a.Name} {
		if s = strings.TrimSpace(s); s != "" {
			first, _, _ := strings.Cut(s, "\n")
			return clip(first, 80)
		}
	}
	return ""
}

func geminiTodos(raw json.RawMessage) []Task {
	var in struct {
		Todos []struct {
			Description string `json:"description"`
			Status      string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(raw, &in) != nil || in.Todos == nil {
		return nil
	}
	tasks := make([]Task, len(in.Todos))
	for i, td := range in.Todos {
		tasks[i] = Task{Content: td.Description, Status: td.Status}
	}
	return tasks
}

// geminiGoal drops the context the CLI injects as user messages, such as <session_context>.
func geminiGoal(text string) string {
	if strings.HasPrefix(text, "<") {
		if tag, _, ok := strings.Cut(text[1:], ">"); ok && tag != "" &&
			strings.Trim(tag, "abcdefghijklmnopqrstuvwxyz_") == "" && strings.HasSuffix(text, "</"+tag+">") {
			return ""
		}
	}
	return text
}

// geminiKnown are the message types the CLI records; warnings are knowingly skipped.
var geminiKnown = map[string]bool{"user": true, "gemini": true, "error": true, "info": true, "warning": true}

// derive rebuilds the session from the messages in order; ids repeat as messages change, so
// replaying them is simpler than patching state.
func (t *geminiTailer) derive() {
	s := Session{File: t.path, LastEvent: t.updated}
	var pending []pendingCall
	// A compaction puts its summary in front of the turns it keeps, so the newest message
	// by time, not by order, sets the context.
	var ctx int64
	var ctxAt time.Time
	for _, id := range t.order {
		m := t.msgs[id]
		if m.at.After(s.LastEvent) {
			s.LastEvent = m.at
		}
		s.Tokens += m.tokens
		s.note(m.typ, geminiKnown[m.typ], 1)
		switch m.typ {
		case "user":
			switch {
			case m.reply:
				s.TurnEnded = false
			case strings.HasPrefix(m.text, "<state_snapshot>"):
				s.compacted(m.at)
				if !m.at.Before(ctxAt) {
					ctx, ctxAt = 0, m.at
				}
			default:
				if goal := geminiGoal(m.text); goal != "" {
					s.prompt(m.at)
					s.Goal, s.GoalAt = goal, m.at
					s.TurnEnded, s.ErrStreak, pending = false, 0, nil
				}
			}
		case "gemini":
			s.addUsage(m.usage, m.model)
			if c := m.usage.Input + m.usage.CacheRead; c > 0 && !m.at.Before(ctxAt) {
				ctx, ctxAt = c, m.at
			}
			if m.text != "" {
				s.LastText, s.LastTextAt = m.text, m.at
			}
			if len(m.calls) == 0 {
				// An empty record is the reply being created; its calls follow.
				s.TurnEnded = m.text != ""
				continue
			}
			cancelled := true
			for _, c := range m.calls {
				s.Action, s.ActionAt = c.name, m.at
				if c.intent != "" {
					s.Action += " · " + c.intent
				}
				if c.at.After(s.LastEvent) {
					s.LastEvent = c.at
				}
				switch c.status {
				case "success":
					s.ErrStreak = 0
					s.edited(c.file)
				case "error":
					s.ErrStreak++
				case "cancelled":
				default:
					pending = append(pending, pendingCall{c.name, m.at})
				}
				if c.status != "cancelled" {
					cancelled = false
					if c.todos != nil {
						s.Phases = []Phase{{Name: "Todos", Tasks: c.todos}}
					}
				}
			}
			// Declining a confirmation cancels the calls and ends the turn.
			s.TurnEnded = cancelled
		case "error":
			s.TurnEnded = true
		case "info":
			// Esc while the model streams leaves no call to cancel, only this notice.
			if m.text == "Request cancelled." {
				s.TurnEnded = true
			}
		}
	}
	if !s.TurnEnded {
		for _, c := range pending {
			s.Pending = append(s.Pending, c.name)
		}
		if len(pending) > 0 {
			s.PendingAt = pending[0].at
		}
	}
	s.Context = ctx
	s.Goal = clip(s.Goal, 600)
	t.s = s
}

func (t *geminiTailer) snapshot() *Session {
	s := t.s
	return &s
}
