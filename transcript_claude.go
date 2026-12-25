package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"
)

// claudeTailer follows a Claude Code session jsonl. Message lines start with {"parentUuid";
// bookkeeping lines ({"type":"api-request-blob", ...) start with {"type" and are skipped unread.
type claudeTailer struct {
	lf      lineFile
	pending map[string]pendingCall
	calls   map[string]claudeCall // tool calls whose result matters: task and job tools
	costs   map[int64]float64     // cost-state total per process run, keyed by its startTime
	todos   []Task
	tasks   []claudeTask
	jobs    []claudeJob
	msgID   string // the latest response, whose usage its streamed lines repeat
	msgUse  Usage
	s       Session
}

type claudeCall struct {
	name   string
	target string // TaskCreate subject, Bash label, or the job id a TaskOutput/TaskStop names
}

type claudeTask struct {
	id string
	Task
}

type claudeJob struct {
	Job
	alias string // agentId / background task id that notifications and TaskOutput use
	async bool
}

// claudeMaxJobs bounds the finished jobs kept around.
const claudeMaxJobs = 20

func newClaudeTailer(path string) *claudeTailer {
	return &claudeTailer{lf: lineFile{path: path}, pending: map[string]pendingCall{}, calls: map[string]claudeCall{},
		costs: map[int64]float64{}, s: Session{File: path}}
}

func (t *claudeTailer) update() error {
	return t.lf.follow(func() { *t = *newClaudeTailer(t.s.File) }, t.handle)
}

var (
	pfxType        = []byte(`{"type":"`)
	pfxClaudeCost  = []byte(`{"type":"cost-state"`)
	pfxClaudeQueue = []byte(`{"type":"queue-operation","operation":"enqueue"`)
	keyTaskNotice  = []byte(`<task-notification>`)
	// Lines that build the todo/task list, read from the whole file.
	keysClaudePlan = [][]byte{[]byte(`"name":"TodoWrite"`), []byte(`"name":"TaskCreate"`), []byte(`"name":"TaskUpdate"`),
		[]byte(`"toolUseResult":{"task":`), []byte(`"toolUseResult":{"tasks":`)}
	// Lines that feed whole-session stats: responses, compactions, turn ends and prompts.
	keysClaudeStats = [][]byte{[]byte(`"usage":`), []byte(`"compact_boundary"`), []byte(`"turn_duration"`)}
	keyClaudeUser   = []byte(`"type":"user"`)
	keyClaudeResult = []byte(`"tool_use_id"`)
)

// claudeStatLine says whether a line before the read window still counts toward session
// stats; tool results, the bulk of a transcript, never do and name tool_use_id early.
func claudeStatLine(line []byte) bool {
	if bytes.Contains(line, keyClaudeResult) {
		return false
	}
	return bytes.Contains(line, keyClaudeUser) || containsAny(line, keysClaudeStats)
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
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
	Message       claudeMessage   `json:"message"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Version       string          `json:"version"`
}

// claudeKnown are the conversation records the parser reads or knowingly skips. The
// {"type":…} metadata lines change with every release and are not counted.
var claudeKnown = map[string]bool{
	"user": true, "assistant": true, "attachment": true,
	"system/turn_duration": true, "system/compact_boundary": true, "system/stop_hook_summary": true,
	"system/away_summary": true, "system/informational": true, "system/local_command": true,
	"system/api_error": true, "system/bridge_status": true, "system/agents_killed": true,
	"system/model_refusal_fallback": true, "system/model_refusal_no_fallback": true,
	"system/scheduled_task_fire": true,
}

type claudeMessage struct {
	ID         string          `json:"id"`
	Model      string          `json:"model"`
	Content    json.RawMessage `json:"content"`
	StopReason string          `json:"stop_reason"`
	Usage      *struct {
		Input      int64 `json:"input_tokens"`
		Output     int64 `json:"output_tokens"`
		CacheWrite int64 `json:"cache_creation_input_tokens"`
		CacheRead  int64 `json:"cache_read_input_tokens"`
		Details    *struct {
			Thinking int64 `json:"thinking_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
}

func (t *claudeTailer) handle(line []byte, inWindow bool) {
	switch {
	case bytes.HasPrefix(line, pfxClaudeCost):
		t.cost(line)
		return
	case bytes.HasPrefix(line, pfxClaudeQueue):
		// A notification is queued the moment a job ends, before the model reads it.
		if inWindow && bytes.Contains(line, keyTaskNotice) {
			var q struct {
				Timestamp time.Time `json:"timestamp"`
				Content   string    `json:"content"`
			}
			if json.Unmarshal(line, &q) == nil {
				t.notification(q.Content, q.Timestamp)
			}
		}
		return
	case bytes.HasPrefix(line, pfxType):
		return
	case !inWindow && !claudeStatLine(line) && !containsAny(line, keysClaudePlan):
		return
	}
	var l claudeLine
	if json.Unmarshal(line, &l) != nil || l.IsSidechain {
		return
	}
	if !l.Timestamp.IsZero() {
		t.s.LastEvent = l.Timestamp
	}
	if l.Version != "" {
		t.s.Version = l.Version
	}
	if inWindow {
		key := l.Type
		if key == "system" {
			key += "/" + l.Subtype
		}
		t.s.note(key, claudeKnown[key], 1)
	}
	switch l.Type {
	case "user":
		t.user(&l, inWindow)
	case "assistant":
		t.assistant(&l, inWindow)
	case "system":
		switch l.Subtype {
		case "turn_duration":
			t.endTurn(l.Timestamp)
		case "compact_boundary":
			t.s.compacted(l.Timestamp)
		}
	}
}

// usage counts a response once: Claude Code writes one line per content block, each
// repeating the response's usage, so only growth over the previous line adds up.
func (t *claudeTailer) usage(m *claudeMessage) {
	if m.Usage == nil || m.Model == "<synthetic>" {
		return
	}
	u := Usage{Input: m.Usage.Input, Output: m.Usage.Output, CacheRead: m.Usage.CacheRead, CacheWrite: m.Usage.CacheWrite}
	if m.Usage.Details != nil {
		u.Reasoning = m.Usage.Details.Thinking
	}
	var prev Usage
	if m.ID != "" && m.ID == t.msgID {
		prev = t.msgUse
		u = Usage{max(u.Input, prev.Input), max(u.Output, prev.Output), max(u.CacheRead, prev.CacheRead),
			max(u.CacheWrite, prev.CacheWrite), max(u.Reasoning, prev.Reasoning)}
	}
	t.msgID, t.msgUse = m.ID, u
	t.s.addUsage(Usage{u.Input - prev.Input, u.Output - prev.Output, u.CacheRead - prev.CacheRead,
		u.CacheWrite - prev.CacheWrite, u.Reasoning - prev.Reasoning}, m.Model)
	if ctx := u.Input + u.CacheRead + u.CacheWrite; ctx > 0 {
		t.s.Context = ctx
	}
	// Model ids do not name the 1M-context variant; a prompt past the table's window does.
	if w := contextWindow(t.s.Model); w > 0 && t.s.Context > w && t.s.ContextMax < 1_000_000 {
		t.s.ContextMax = 1_000_000
	}
}

func containsAny(line []byte, keys [][]byte) bool {
	for _, k := range keys {
		if bytes.Contains(line, k) {
			return true
		}
	}
	return false
}

func (t *claudeTailer) cost(line []byte) {
	var c struct {
		StartTime int64   `json:"startTime"`
		Total     float64 `json:"totalCostUSD"`
	}
	if json.Unmarshal(line, &c) != nil {
		return
	}
	t.costs[c.StartTime] = c.Total
	t.s.Cost = 0
	for _, v := range t.costs {
		t.s.Cost += v
	}
}

// user handles tool results and prompts; outside the read window only task-list results count.
func (t *claudeTailer) user(l *claudeLine, inWindow bool) {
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
				t.toolResult(bl, l.ToolUseResult, l.Timestamp, inWindow)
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
		t.endTurn(l.Timestamp)
		return
	case l.Origin != nil && l.Origin.Kind == "task-notification":
		if inWindow {
			t.notification(text, l.Timestamp)
		}
		return
	case l.Origin != nil && l.Origin.Kind != "human":
		// Peer messages and auto-continuations are not the user's request.
		return
	}
	if goal := claudeGoal(text, l.Origin != nil); goal != "" {
		t.s.prompt(l.Timestamp)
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

// assistant handles one content block per line; outside the read window tools only feed the
// plan and the edited files.
func (t *claudeTailer) assistant(l *claudeLine, inWindow bool) {
	t.usage(&l.Message)
	var blocks []claudeBlock
	_ = json.Unmarshal(l.Message.Content, &blocks)
	ts := l.Timestamp
	call := false
	for _, b := range blocks {
		switch b.Type {
		case "tool_use":
			call = true
			t.toolUse(b, ts, inWindow)
		case "text":
			if s := strings.TrimSpace(b.Text); s != "" {
				t.s.LastText, t.s.LastTextAt = s, ts
			}
		}
	}
	if call || l.Message.StopReason == "tool_use" {
		t.s.TurnEnded = false
	} else {
		t.endTurn(ts)
	}
}

type claudeInput struct {
	Description string `json:"description"`
	Command     string `json:"command"`
	FilePath    string `json:"file_path"`
	Notebook    string `json:"notebook_path"`
	Pattern     string `json:"pattern"`
	Query       string `json:"query"`
	URL         string `json:"url"`
	Skill       string `json:"skill"`
	Prompt      string `json:"prompt"`
	Background  bool   `json:"run_in_background"`
	Subject     string `json:"subject"`
	TaskID      string `json:"taskId"`
	Status      string `json:"status"`
	JobID       string `json:"task_id"`
	BashID      string `json:"bash_id"`
	ShellID     string `json:"shell_id"`
	Todos       []Task `json:"todos"`
}

func (t *claudeTailer) toolUse(b claudeBlock, ts time.Time, inWindow bool) {
	var in claudeInput
	_ = json.Unmarshal(b.Input, &in)
	switch b.Name {
	case "TodoWrite":
		if in.Todos != nil {
			t.todos = in.Todos
			t.plan()
		}
	case "TaskCreate":
		t.calls[b.ID] = claudeCall{b.Name, in.Subject}
	case "TaskUpdate":
		t.updateTask(in.TaskID, in.Status, in.Subject)
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		t.s.edited(firstNonEmpty(in.FilePath, in.Notebook))
	}
	if !inWindow {
		return
	}
	t.pending[b.ID] = pendingCall{b.Name, ts}
	t.s.Action, t.s.ActionAt = b.Name, ts
	if intent := claudeIntent(&in); intent != "" {
		t.s.Action += " · " + intent
	}
	label := firstNonEmpty(in.Description, claudeHead(in.Command))
	switch b.Name {
	case "Agent", "Task":
		t.addJob(claudeJob{Job: Job{ID: b.ID, Type: "agent", Status: "running", Label: label}}, ts)
		t.calls[b.ID] = claudeCall{name: b.Name}
	case "Monitor":
		t.addJob(claudeJob{Job: Job{ID: b.ID, Type: "monitor", Status: "running", Label: label}, async: true}, ts)
		t.calls[b.ID] = claudeCall{name: b.Name}
	case "Bash":
		// Any Bash call can end up in the background (ctrl+b); its result tells.
		t.calls[b.ID] = claudeCall{b.Name, label}
	case "TaskOutput", "BashOutput", "TaskStop", "KillShell":
		t.calls[b.ID] = claudeCall{b.Name, firstNonEmpty(in.JobID, in.BashID, in.ShellID)}
	case "TaskList", "TaskGet":
		t.calls[b.ID] = claudeCall{name: b.Name}
	}
}

// claudeResult covers the toolUseResult shapes of the task and job tools.
type claudeResult struct {
	Task *struct {
		ID      string `json:"id"`
		JobID   string `json:"task_id"`
		Subject string `json:"subject"`
		Status  string `json:"status"`
		Output  string `json:"output"`
	} `json:"task"`
	Tasks []struct {
		ID      string `json:"id"`
		Subject string `json:"subject"`
		Status  string `json:"status"`
	} `json:"tasks"`
	Status       string `json:"status"`
	AgentID      string `json:"agentId"`
	BackgroundID string `json:"backgroundTaskId"`
	TaskID       string `json:"taskId"`
	Stdout       string `json:"stdout"`
}

var claudeCreatedRe = regexp.MustCompile(`^Task #(\w+) created`)

func (t *claudeTailer) toolResult(b claudeBlock, raw json.RawMessage, ts time.Time, inWindow bool) {
	if inWindow {
		delete(t.pending, b.ToolUseID)
		if b.IsError {
			t.s.ErrStreak++
		} else {
			t.s.ErrStreak = 0
		}
	}
	c, ok := t.calls[b.ToolUseID]
	if !ok {
		return
	}
	delete(t.calls, b.ToolUseID)
	var r claudeResult
	_ = json.Unmarshal(raw, &r)
	switch c.name {
	case "TaskCreate":
		id := ""
		if r.Task != nil {
			id = r.Task.ID
		} else if m := claudeCreatedRe.FindStringSubmatch(claudeResultText(b.Content)); m != nil {
			id = m[1]
		}
		if id != "" && !b.IsError {
			t.addTask(id, c.target)
		}
	case "TaskList":
		if r.Tasks != nil {
			t.tasks = t.tasks[:0]
			for _, x := range r.Tasks {
				t.tasks = append(t.tasks, claudeTask{x.ID, Task{x.Subject, x.Status}})
			}
			t.plan()
		}
	case "TaskGet":
		if r.Task != nil {
			t.updateTask(r.Task.ID, r.Task.Status, r.Task.Subject)
		}
	}
	if inWindow {
		t.jobResult(c, b, &r, ts)
	}
}

func (t *claudeTailer) jobResult(c claudeCall, b claudeBlock, r *claudeResult, ts time.Time) {
	switch c.name {
	case "Agent", "Task", "Monitor":
		j := t.job(b.ToolUseID)
		switch {
		case j == nil:
		case b.IsError:
			t.setJob(j, "failed", "", ts)
		case r.Status == "async_launched" || r.Status == "teammate_spawned" || r.TaskID != "":
			j.alias, j.async = firstNonEmpty(r.AgentID, r.TaskID), true
		default:
			t.setJob(j, "completed", "", ts)
		}
	case "Bash":
		if r.BackgroundID != "" {
			t.addJob(claudeJob{Job: Job{ID: b.ToolUseID, Type: "bash", Status: "running", Label: c.target},
				alias: r.BackgroundID, async: true}, ts)
		}
	case "TaskOutput", "BashOutput":
		status, out := r.Status, r.Stdout
		if r.Task != nil {
			status, out = r.Task.Status, r.Task.Output
		}
		if j := t.job(c.target); j != nil && status != "" {
			t.setJob(j, status, claudeTail(out), ts)
		}
	case "TaskStop", "KillShell":
		if j := t.job(c.target); j != nil && !b.IsError {
			t.setJob(j, "killed", "", ts)
		}
	}
}

// notification applies a <task-notification> Claude Code sends when a background job ends or
// a Monitor reports an event.
func (t *claudeTailer) notification(text string, ts time.Time) {
	id, callID := tagText(text, "task-id"), tagText(text, "tool-use-id")
	status, summary := tagText(text, "status"), tagText(text, "summary")
	stage := firstNonEmpty(tagText(text, "event"), summary)
	j := t.job(callID)
	if j == nil {
		j = t.job(id)
	}
	if j == nil {
		if id == "" {
			return
		}
		// Summaries read `Background command "label" completed …`.
		label := summary
		if _, rest, ok := strings.Cut(summary, `"`); ok {
			label, _, _ = strings.Cut(rest, `"`)
		}
		t.addJob(claudeJob{Job: Job{ID: id, Type: "task", Status: "running", Label: label}, alias: id, async: true}, ts)
		j = &t.jobs[len(t.jobs)-1]
	}
	t.setJob(j, firstNonEmpty(status, j.Status), stage, ts)
}

func (t *claudeTailer) job(id string) *claudeJob {
	if id == "" {
		return nil
	}
	for i := range t.jobs {
		if t.jobs[i].ID == id || t.jobs[i].alias == id {
			return &t.jobs[i]
		}
	}
	return nil
}

func (t *claudeTailer) addJob(j claudeJob, ts time.Time) {
	if old := t.job(j.ID); old != nil {
		*old = j
	} else {
		t.jobs = append(t.jobs, j)
	}
	// Drop the oldest finished jobs first.
	for i := 0; len(t.jobs) > claudeMaxJobs && i < len(t.jobs); {
		if t.jobs[i].Status != "running" {
			t.jobs = append(t.jobs[:i], t.jobs[i+1:]...)
		} else {
			i++
		}
	}
	t.s.JobsAt = ts
}

func (t *claudeTailer) setJob(j *claudeJob, status, stage string, ts time.Time) {
	j.Status = status
	if stage != "" {
		j.Stage = clip(stage, 160)
	}
	t.s.JobsAt = ts
}

func (t *claudeTailer) addTask(id, subject string) {
	// Claude Code clears a fully completed list when the next task is created.
	done := true
	for _, x := range t.tasks {
		done = done && x.Status == "completed"
	}
	if done {
		t.tasks = t.tasks[:0]
	}
	t.tasks = append(t.tasks, claudeTask{id, Task{subject, "pending"}})
	t.plan()
}

func (t *claudeTailer) updateTask(id, status, subject string) {
	for i := range t.tasks {
		if t.tasks[i].id != id {
			continue
		}
		switch {
		case status == "deleted":
			t.tasks = append(t.tasks[:i], t.tasks[i+1:]...)
		case status != "":
			t.tasks[i].Status = status
		}
		if subject != "" && status != "deleted" {
			t.tasks[i].Content = subject
		}
		t.plan()
		return
	}
}

// plan rebuilds Phases: TodoWrite's list and the TaskCreate list, each as one phase.
func (t *claudeTailer) plan() {
	t.s.Phases = nil
	if len(t.todos) > 0 {
		t.s.Phases = append(t.s.Phases, Phase{Name: "Todos", Tasks: t.todos})
	}
	if len(t.tasks) > 0 {
		tasks := make([]Task, len(t.tasks))
		for i, x := range t.tasks {
			tasks[i] = x.Task
		}
		t.s.Phases = append(t.s.Phases, Phase{Name: "Tasks", Tasks: tasks})
	}
}

// endTurn closes the turn; a foreground subagent still marked running was interrupted.
func (t *claudeTailer) endTurn(ts time.Time) {
	t.s.TurnEnded = true
	clear(t.pending)
	for i := range t.jobs {
		if j := &t.jobs[i]; !j.async && j.Status == "running" {
			t.setJob(j, "killed", "", ts)
		}
	}
}

// claudeIntent picks the most descriptive input field of a tool call.
func claudeIntent(a *claudeInput) string {
	for _, s := range []string{a.Description, a.Command, a.FilePath, a.Pattern, a.Query, a.URL, a.Skill, a.Prompt, a.Subject} {
		if s = claudeHead(s); s != "" {
			return clip(s, 80)
		}
	}
	return ""
}

func claudeHead(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

func claudeTail(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:])
}

// claudeResultText reads a tool_result content, a string or a list of text blocks.
func claudeResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []claudeBlock
	_ = json.Unmarshal(raw, &blocks)
	var b strings.Builder
	for _, bl := range blocks {
		b.WriteString(bl.Text)
	}
	return b.String()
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
	s.Jobs = make([]Job, len(t.jobs))
	for i, j := range t.jobs {
		s.Jobs[i] = j.Job
	}
	if len(s.Jobs) == 0 {
		s.Jobs = nil
	}
	s.Phases = append([]Phase(nil), s.Phases...)
	s.Files = append([]string(nil), s.Files...)
	s.Goal = clip(s.Goal, 600)
	s.LastText = clip(s.LastText, replyChars)
	return &s
}
