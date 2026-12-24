package main

import (
	"math/bits"
	"time"
)

type Status string

const (
	StStuck   Status = "stuck"
	StNeed    Status = "need"
	StBlocked Status = "blocked"
	StTurn    Status = "turn"
	StWorking Status = "working"
	StDone    Status = "done"
	StIdle    Status = "idle"
	StShell   Status = "shell"
	// StUnknown is a transcript paneboard can no longer read, typically after a CLI update.
	StUnknown Status = "unknown"
)

type Task struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

type Phase struct {
	Name  string `json:"name"`
	Tasks []Task `json:"tasks"`
}

type Job struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
	Label  string `json:"label"`
	Stage  string `json:"stage,omitempty"`
}

// Session is what an agent's jsonl transcript says about its work.
type Session struct {
	File       string    `json:"file"`
	Goal       string    `json:"goal,omitempty"`
	GoalAt     time.Time `json:"goal_at"`
	LastText   string    `json:"last_text,omitempty"`
	LastTextAt time.Time `json:"last_text_at"`
	TurnEnded  bool      `json:"turn_ended"`
	Action     string    `json:"action,omitempty"`
	ActionAt   time.Time `json:"action_at"`
	Pending    []string  `json:"pending,omitempty"`
	PendingAt  time.Time `json:"pending_at"`
	ErrStreak  int       `json:"err_streak"`
	Phases     []Phase   `json:"phases,omitempty"`
	Jobs       []Job     `json:"jobs,omitempty"`
	JobsAt     time.Time `json:"jobs_at"`
	Cost       float64   `json:"cost"`
	Tokens     int64     `json:"tokens,omitempty"` // for agents whose transcript has tokens but no cost
	LastEvent  time.Time `json:"last_event"`

	Model       string        `json:"model,omitempty"`
	Context     int64         `json:"context,omitempty"`     // prompt tokens of the latest request
	ContextMax  int64         `json:"context_max,omitempty"` // window size when the transcript states it
	Usage       Usage         `json:"usage"`                 // whole session
	Limits      []Limit       `json:"limits,omitempty"`
	Compactions int           `json:"compactions,omitempty"`
	CompactedAt time.Time     `json:"compacted_at"`
	Started     time.Time     `json:"started"`
	Turns       int           `json:"turns,omitempty"`  // user prompts
	Waited      time.Duration `json:"waited,omitempty"` // time the agent sat finished before the next prompt
	Files       []string      `json:"files,omitempty"`  // edited paths as the agent wrote them, latest last

	Version string    `json:"version,omitempty"`  // the CLI's own version, when the transcript has it
	Unknown []Unknown `json:"unknown,omitempty"`  // record types the parser does not read
	ReadErr string    `json:"read_err,omitempty"` // the last read of the transcript failed
	recent  uint64    // the latest records, newest in bit 0: 1 = not understood
	records int       // records in recent, up to 64
}

// Unknown counts transcript records of one type the parser does not read.
type Unknown struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

const maxUnknown = 8

// note counts n records of typ; known is false for a type the parser does not read.
func (s *Session) note(typ string, known bool, n int) {
	if n <= 0 {
		return
	}
	for range min(n, 64) {
		s.recent <<= 1
		if !known {
			s.recent |= 1
		}
	}
	s.records = min(s.records+n, 64)
	if known {
		return
	}
	for i := range s.Unknown {
		if s.Unknown[i].Type == typ {
			s.Unknown[i].Count += n
			return
		}
	}
	if len(s.Unknown) < maxUnknown {
		s.Unknown = append(s.Unknown, Unknown{typ, n})
	}
}

// unreadable says a quarter or more of the latest records were not understood, so state read
// from the transcript would be a guess. One new record type now and then stays below that.
func (s *Session) unreadable() bool {
	n := bits.OnesCount64(s.recent)
	return n >= 4 && n*4 >= s.records
}

// Usage counts tokens Anthropic-style: Input excludes cached tokens, so OpenAI-style
// totals need cached_input subtracted first.
type Usage struct {
	Input      int64 `json:"input,omitempty"`
	Output     int64 `json:"output,omitempty"` // includes Reasoning where the agent reports both
	CacheRead  int64 `json:"cache_read,omitempty"`
	CacheWrite int64 `json:"cache_write,omitempty"`
	Reasoning  int64 `json:"reasoning,omitempty"`
}

// Limit is a subscription rate-limit window, e.g. Codex's 5h and weekly ones.
type Limit struct {
	Name   string    `json:"name"` // "5h", "week"
	Used   float64   `json:"used"` // percent
	Resets time.Time `json:"resets"`
}

const maxFiles = 40

// prompt records a user prompt; call it before clearing TurnEnded.
func (s *Session) prompt(at time.Time) {
	if s.Started.IsZero() {
		s.Started = at
	}
	s.Turns++
	if s.TurnEnded && !s.LastTextAt.IsZero() && at.After(s.LastTextAt) {
		// Past the idle threshold you were away, not keeping the agent waiting.
		s.Waited += min(at.Sub(s.LastTextAt), cfg.Stuck.Idle.Duration)
	}
}

// addUsage adds one response's usage; its prompt size becomes the current context.
func (s *Session) addUsage(u Usage, model string) {
	s.Usage.Input += u.Input
	s.Usage.Output += u.Output
	s.Usage.CacheRead += u.CacheRead
	s.Usage.CacheWrite += u.CacheWrite
	s.Usage.Reasoning += u.Reasoning
	if ctx := u.Input + u.CacheRead + u.CacheWrite; ctx > 0 {
		s.Context = ctx
	}
	if model != "" {
		s.Model = model
	}
}

// compacted records a context compaction; the next response sets the new context size.
func (s *Session) compacted(at time.Time) {
	s.Compactions++
	s.CompactedAt = at
	s.Context = 0
}

// edited moves path to the end of Files, keeping the newest maxFiles.
func (s *Session) edited(path string) {
	if path == "" {
		return
	}
	for i, f := range s.Files {
		if f == path {
			s.Files = append(s.Files[:i], s.Files[i+1:]...)
			break
		}
	}
	s.Files = append(s.Files, path)
	if len(s.Files) > maxFiles {
		s.Files = s.Files[len(s.Files)-maxFiles:]
	}
}

// ContextWindow is the model's window: the transcript's own figure, else the table.
func (s *Session) ContextWindow() int64 {
	if s.ContextMax > 0 {
		return s.ContextMax
	}
	w := contextWindow(s.Model)
	// Model ids do not say when the 1M variant runs; a prompt past the table proves it.
	if w > 0 && w < 1_000_000 && s.Context > w {
		return 1_000_000
	}
	return w
}

// GitInfo is the repository state of a pane's working directory.
type GitInfo struct {
	Root     string  `json:"root"`
	Common   string  `json:"-"` // git common dir: one per repository, shared by its worktrees
	Branch   string  `json:"branch"`
	Worktree bool    `json:"worktree,omitempty"` // a linked worktree, not the main checkout
	Dirty    int     `json:"dirty,omitempty"`    // changed files
	Files    int     `json:"files,omitempty"`    // session-edited files in it, in Pane.Repos
	PR       *PRInfo `json:"pr,omitempty"`

	Upstream   string `json:"upstream,omitempty"` // "" when the branch tracks nothing
	Ahead      int    `json:"ahead,omitempty"`    // vs upstream
	Behind     int    `json:"behind,omitempty"`
	Base       string `json:"base,omitempty"` // default branch, e.g. origin/main
	BaseBehind int    `json:"base_behind,omitempty"`

	// Since the session started: SessionBase is the last commit before it.
	SessionBase string `json:"session_base,omitempty"`
	Commits     int    `json:"commits,omitempty"`
	Added       int    `json:"added,omitempty"`
	Deleted     int    `json:"deleted,omitempty"`
}

// Unsaved says whether finished work is not yet pushed: uncommitted files, commits
// ahead of upstream, or session commits on a branch with no upstream.
func (g *GitInfo) Unsaved() bool {
	return g != nil && (g.Dirty > 0 || g.Ahead > 0 || (g.Upstream == "" && g.Commits > 0))
}

// Overlap is another agent pane that edited some of the same files.
type Overlap struct {
	Target string   `json:"target"`
	Files  []string `json:"files"`
}

// PRInfo is the pull request for the branch, as gh reports it.
type PRInfo struct {
	Number int    `json:"number"`
	State  string `json:"state"`  // OPEN, MERGED, CLOSED
	Checks string `json:"checks"` // pass, fail, pending, or "" without checks
	Review string `json:"review"` // APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED, ""
	URL    string `json:"url"`

	Failing   []string  `json:"failing,omitempty"` // names of failed checks
	Comments  int       `json:"comments,omitempty"`
	CommentAt time.Time `json:"comment_at"` // latest comment or review
}

type Pane struct {
	ID         string     `json:"id"`
	Target     string     `json:"target"`
	Window     string     `json:"window"`
	Cmd        string     `json:"cmd"`
	Path       string     `json:"path"`
	Title      string     `json:"title"`
	Agent      string     `json:"agent,omitempty"`
	TitleState string     `json:"title_state,omitempty"`
	Task       string     `json:"task,omitempty"`
	Need       string     `json:"need,omitempty"`
	Active     bool       `json:"active"`
	Activity   time.Time  `json:"activity"`
	Status     Status     `json:"status"`
	Reason     string     `json:"reason,omitempty"`
	Acked      bool       `json:"acked,omitempty"`
	Snoozed    time.Time  `json:"snoozed,omitempty"` // muted until then
	Sess       *Session   `json:"session,omitempty"`
	Git        *GitInfo   `json:"git,omitempty"`   // the pane path's repository, else the newest edited one
	Repos      []*GitInfo `json:"repos,omitempty"` // repositories the session edited, newest edit first
	Overlap    []Overlap  `json:"overlap,omitempty"`
	Proc       *ToolProc  `json:"proc,omitempty"` // processes of the tool call in flight
}

// ToolProc is what the processes a pending tool call started are doing.
type ToolProc struct {
	Cmd   string        `json:"cmd"`           // the busiest one, or the newest when none is
	CPU   time.Duration `json:"cpu"`           // their CPU time so far
	CPUAt time.Time     `json:"cpu_at"`        // when that last grew
	Net   bool          `json:"net,omitempty"` // one holds a network connection: waiting on a server
	pids  []int
}

type State struct {
	Updated time.Time `json:"updated"`
	Panes   []Pane    `json:"panes"`
}

// Progress summarizes the latest todo list: done/total, the active phase and its current item.
func (s *Session) Progress() (done, total int, phase, current string) {
	for _, ph := range s.Phases {
		for _, t := range ph.Tasks {
			switch t.Status {
			case "abandoned", "dropped", "cancelled":
				continue
			case "completed":
				done++
			case "in_progress":
				if current == "" {
					phase, current = ph.Name, t.Content
				}
			}
			total++
		}
	}
	if current == "" {
		for _, ph := range s.Phases {
			for _, t := range ph.Tasks {
				if t.Status == "pending" {
					return done, total, ph.Name, t.Content
				}
			}
		}
	}
	return done, total, phase, current
}

// waitsOnUser marks statuses an ack can quiet down.
func (s Status) waitsOnUser() bool {
	return s == StNeed || s == StBlocked || s == StTurn || s == StDone
}

// muted is true for a seen waiting pane or a snoozed one: it leaves counters and alerts.
func (p *Pane) muted() bool {
	return !p.Snoozed.IsZero() || p.Acked && p.Status.waitsOnUser()
}

func sortKey(p *Pane) int {
	k := map[Status]int{StStuck: 0, StNeed: 10, StBlocked: 20, StTurn: 30, StUnknown: 35, StWorking: 40, StDone: 50, StIdle: 60, StShell: 70}[p.Status]
	switch {
	case !p.Snoozed.IsZero():
		k = 55
	case p.Acked && p.Status.waitsOnUser():
		k = 45
	}
	return k
}
