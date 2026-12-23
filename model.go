package main

import "time"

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
}

// GitInfo is the repository state of a pane's working directory.
type GitInfo struct {
	Root     string  `json:"root"`
	Branch   string  `json:"branch"`
	Worktree bool    `json:"worktree,omitempty"` // a linked worktree, not the main checkout
	Dirty    int     `json:"dirty,omitempty"`    // changed files
	PR       *PRInfo `json:"pr,omitempty"`
}

// PRInfo is the pull request for the branch, as gh reports it.
type PRInfo struct {
	Number int    `json:"number"`
	State  string `json:"state"`  // OPEN, MERGED, CLOSED
	Checks string `json:"checks"` // pass, fail, pending, or "" without checks
	Review string `json:"review"` // APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED, ""
	URL    string `json:"url"`
}

type Pane struct {
	ID         string    `json:"id"`
	Target     string    `json:"target"`
	Window     string    `json:"window"`
	Cmd        string    `json:"cmd"`
	Path       string    `json:"path"`
	Title      string    `json:"title"`
	Agent      string    `json:"agent,omitempty"`
	TitleState string    `json:"title_state,omitempty"`
	Task       string    `json:"task,omitempty"`
	Need       string    `json:"need,omitempty"`
	Active     bool      `json:"active"`
	Activity   time.Time `json:"activity"`
	Status     Status    `json:"status"`
	Reason     string    `json:"reason,omitempty"`
	Acked      bool      `json:"acked,omitempty"`
	Snoozed    time.Time `json:"snoozed,omitempty"` // muted until then
	Sess       *Session  `json:"session,omitempty"`
	Git        *GitInfo  `json:"git,omitempty"`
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
	k := map[Status]int{StStuck: 0, StNeed: 10, StBlocked: 20, StTurn: 30, StWorking: 40, StDone: 50, StIdle: 60, StShell: 70}[p.Status]
	switch {
	case !p.Snoozed.IsZero():
		k = 55
	case p.Acked && p.Status.waitsOnUser():
		k = 45
	}
	return k
}
