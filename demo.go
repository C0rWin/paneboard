package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// demoBackend drives the dashboard with invented sessions: for screenshots, the README GIF and
// trying paneboard without agents running. Replies and approvals change its state.
type demoBackend struct {
	mu    sync.Mutex
	panes []Pane
}

func runDemo() error {
	return runModel(newDemo(time.Now()))
}

type demoSpec struct {
	id, target, agent, title, path string
	status                         Status
	reason, goal, action, reply    string
	ago, actionAgo                 time.Duration
	todo                           []string // "x done", "> current", "- pending"
	pending                        []string
	cost                           float64
	jobs                           []Job
}

var demoSpecs = []demoSpec{
	{id: "%1", target: "work:1.1", agent: "claude", title: "API: Migrate billing service to Postgres 16", path: "~/src/billing",
		status: StStuck, reason: "no events for 34m · Bash · Running the integration suite",
		goal:   "Move billing to Postgres 16 and keep the old read path behind a flag until the backfill finishes.",
		action: "Bash · Running the integration suite", actionAgo: 34 * time.Minute, ago: 52 * time.Minute, pending: []string{"Bash"},
		todo: []string{"x Dump schema", "x Port migrations", "> Run integration suite", "- Backfill invoices", "- Flip read flag"}, cost: 4.12},
	{id: "%2", target: "work:2.1", agent: "omp", title: "AUTH: Add OAuth device flow to the CLI", path: "~/src/cli",
		status: StNeed, reason: "pick where tokens live: macOS keychain or ~/.config file?",
		goal:   "Add the OAuth device flow to `cli login`, with refresh and a logout that revokes.",
		action: "edit · Wiring token refresh", actionAgo: 3 * time.Minute, ago: 3 * time.Minute,
		reply: "Device flow works end to end against staging: code shown, browser opens, token arrives.\n\nNEED YOU: pick where tokens live: macOS keychain or ~/.config file? Keychain is safer, the file works over ssh.",
		todo:  []string{"x Device code request", "x Poll for token", "x Store token", "> Refresh on 401", "- Logout revokes", "- Docs"}, cost: 2.37},
	{id: "%3", target: "work:3.1", agent: "codex", title: "WEB: Fix flaky checkout e2e test", path: "~/src/shop-web",
		status: StNeed, reason: "waiting for you · shell · npm run test:e2e -- checkout",
		goal:   "The checkout e2e test fails one run in five on CI. Find out why and fix it without retries.",
		action: "shell · npm run test:e2e -- checkout", actionAgo: time.Minute, ago: time.Minute, pending: []string{"shell"},
		todo: []string{"x Reproduce locally", "> Confirm the race in the payment iframe", "- Fix the wait", "- Run 50 times"}},
	{id: "%4", target: "work:4.1", agent: "omp", title: "SEC: Rotate the leaked staging token", path: "~/src/infra",
		status: StBlocked, reason: "need admin on the vault namespace staging/ci to revoke the old token",
		goal:   "Rotate the staging deploy token that leaked in the CI log and make sure nothing still uses it.",
		action: "bash · vault token revoke", actionAgo: 18 * time.Minute, ago: 18 * time.Minute,
		reply: "New token is issued and CI uses it. The old one is still valid.\n\nBLOCKED: need admin on the vault namespace staging/ci to revoke the old token.", cost: 0.91},
	{id: "%5", target: "work:5.1", agent: "pi", title: "DOCS: Rewrite the getting started guide", path: "~/src/docs",
		status: StTurn, reason: "your turn",
		goal:   "Rewrite getting-started.md for people who have never used the CLI.",
		action: "write · Saving getting-started.md", actionAgo: 6 * time.Minute, ago: 6 * time.Minute,
		reply: "Draft is in docs/getting-started.md: install, first login, first deploy, where to get help. 640 words, down from 1900. Want screenshots for each step?", cost: 0.44},
	{id: "%6", target: "work:6.1", agent: "omp", title: "INFRA: Terraform module for the staging VPC", path: "~/src/infra",
		status: StWorking, reason: "bash · Running terraform plan",
		goal:   "Turn the hand-made staging VPC into a Terraform module and import the existing resources.",
		action: "bash · Running terraform plan", actionAgo: 20 * time.Second, ago: 41 * time.Minute, pending: []string{"bash"},
		todo: []string{"x Inventory resources", "x Write module", "x Import subnets", "> Plan shows no changes", "- Import NAT", "- Import routes", "- PR"}, cost: 3.05},
	{id: "%7", target: "work:7.1", agent: "claude", title: "PERF: Profile the slow search endpoint", path: "~/src/search",
		status: StWorking, reason: "Task · Benchmarking the new index",
		goal:   "/search p99 is 2.4s. Find the hot path and get it under 300ms.",
		action: "Task · Benchmarking the new index", actionAgo: 2 * time.Minute, ago: 17 * time.Minute, pending: []string{"Task"},
		todo: []string{"x Profile", "x Add trigram index", "> Benchmark", "- Rollout plan"}, cost: 1.86,
		jobs: []Job{{ID: "bench", Type: "task", Status: "running", Label: "bench-search", Stage: "run 3 of 5, p99 280ms so far"}}},
	{id: "%8", target: "work:8.1", agent: "codex", title: "DEPS: Bump React to 19 across packages", path: "~/src/shop-web",
		status: StDone, reason: "all 14 packages build and pass; PR #482 is open",
		goal:   "Upgrade React to 19 in every package of the monorepo.",
		action: "shell · gh pr create", actionAgo: 25 * time.Minute, ago: 25 * time.Minute,
		reply: "DONE: all 14 packages build and pass; PR #482 is open. Two packages needed the new ref-as-prop change."},
	{id: "%9", target: "lab:1.1", agent: "pi", title: "SPIKE: Evaluate SQLite for the edge cache", path: "~/src/edge",
		status: StIdle, reason: "quiet 3h",
		goal:   "Is SQLite with WAL fast enough for the edge cache? Write down numbers, not opinions.",
		action: "write · notes/sqlite-spike.md", actionAgo: 3 * time.Hour, ago: 3 * time.Hour,
		reply: "Numbers are in notes/sqlite-spike.md: 41k reads/s, 6k writes/s on the small box.", cost: 0.63},
}

func newDemo(now time.Time) *demoBackend {
	d := &demoBackend{}
	for _, sp := range demoSpecs {
		p := Pane{ID: sp.id, Target: sp.target, Window: sp.agent, Cmd: sp.agent, Path: sp.path, Agent: sp.agent,
			Task: sp.title, Status: sp.status, Reason: sp.reason, Activity: now.Add(-sp.ago)}
		s := &Session{Goal: sp.goal, GoalAt: now.Add(-sp.ago - 10*time.Minute), Action: sp.action, ActionAt: now.Add(-sp.actionAgo),
			Pending: sp.pending, LastEvent: now.Add(-sp.ago), Cost: sp.cost, Jobs: sp.jobs, JobsAt: now.Add(-time.Minute)}
		if sp.reply != "" {
			s.LastText, s.LastTextAt, s.TurnEnded = sp.reply, now.Add(-sp.ago), true
		}
		if sp.status == StNeed && len(sp.pending) > 0 {
			p.TitleState = string(StateAttention)
		}
		if len(sp.todo) > 0 {
			ph := Phase{Name: "Plan"}
			for _, t := range sp.todo {
				st := map[byte]string{'x': "completed", '>': "in_progress", '-': "pending"}[t[0]]
				ph.Tasks = append(ph.Tasks, Task{Content: t[2:], Status: st})
			}
			s.Phases = []Phase{ph}
		}
		p.Sess = s
		d.panes = append(d.panes, p)
	}
	d.panes = append(d.panes, Pane{ID: "%10", Target: "lab:2.1", Window: "logs", Cmd: "tail", Path: "~/src/edge", Status: StShell, Activity: now})
	git := map[string]*GitInfo{
		"%1": {Branch: "billing-pg16", Worktree: true, Dirty: 7, PR: &PRInfo{Number: 470, State: "OPEN", Checks: "fail", Review: "REVIEW_REQUIRED"}},
		"%2": {Branch: "feat/device-flow", Dirty: 2, PR: &PRInfo{Number: 477, State: "OPEN", Checks: "pending"}},
		"%3": {Branch: "fix/checkout-flake", Worktree: true},
		"%6": {Branch: "infra/staging-vpc", Dirty: 3},
		"%7": {Branch: "perf/search-index", PR: &PRInfo{Number: 479, State: "OPEN", Checks: "pass", Review: "APPROVED"}},
		"%8": {Branch: "deps/react-19", PR: &PRInfo{Number: 482, State: "OPEN", Checks: "pass", Review: "REVIEW_REQUIRED"}},
	}
	for i := range d.panes {
		d.panes[i].Git = git[d.panes[i].ID]
		if d.panes[i].ID == "%9" {
			d.panes[i].Snoozed = now.Add(90 * time.Minute)
		}
	}
	return d
}

func (d *demoBackend) state() (State, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	panes := append([]Pane(nil), d.panes...)
	for i := range panes {
		if s := panes[i].Sess; s != nil {
			cp := *s
			panes[i].Sess = &cp
		}
	}
	sortPanes(panes)
	return State{Updated: time.Now(), Panes: panes}, nil
}

func (d *demoBackend) pane(id string) *Pane {
	for i := range d.panes {
		if d.panes[i].ID == id {
			return &d.panes[i]
		}
	}
	return nil
}

// screen draws a plausible agent screen from the pane's own session.
func (d *demoBackend) screen(id string, _ int, escapes bool) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.pane(id)
	if p == nil {
		return nil
	}
	c := func(code, s string) string {
		if !escapes {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	if p.Sess == nil {
		return []string{c("2", "12:04:11") + " edge-cache: hit ratio 0.93, p99 4ms", c("2", "12:04:12") + " edge-cache: compacted 1.2k entries"}
	}
	s := p.Sess
	out := []string{c("1;36", "› ") + s.Goal, ""}
	for _, ph := range s.Phases {
		for _, t := range ph.Tasks {
			mark := map[string]string{"completed": c("32", "✓"), "in_progress": c("33", "▶"), "pending": c("2", "○")}[t.Status]
			out = append(out, "  "+mark+" "+t.Content)
		}
	}
	out = append(out, "", c("35", "● ")+s.Action)
	if p.TitleState == string(StateAttention) {
		out = append(out, "", c("1;33", "  Allow this command?"), "    "+strings.SplitN(s.Action, " · ", 2)[1], "", c("1", "  [y] yes   [n] no   [a] always"))
	}
	if s.LastText != "" {
		out = append(out, "")
		for _, l := range strings.Split(s.LastText, "\n") {
			out = append(out, "  "+l)
		}
	}
	return append(out, "", c("2", "╭────────────────────────────────────────╮"), c("2", "│ > ")+c("2", fmt.Sprintf("%-37s", ""))+c("2", "│"), c("2", "╰────────────────────────────────────────╯"))
}

func (d *demoBackend) input(Adapter, string) (string, bool) { return "", false }

func (d *demoBackend) send(_ Adapter, id, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.pane(id); p != nil && p.Sess != nil {
		now := time.Now()
		p.Status, p.Reason, p.TitleState, p.Acked = StWorking, "thinking", "", false
		p.Sess.Goal, p.Sess.GoalAt, p.Sess.LastText, p.Sess.TurnEnded = text, now, "", false
		p.Sess.Action, p.Sess.ActionAt, p.Sess.LastEvent = "thinking", now, now
	}
	return nil
}

func (d *demoBackend) approve(id string, _ []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.pane(id); p != nil {
		p.Status, p.Reason, p.TitleState = StWorking, p.Sess.Action, ""
	}
	return nil
}

func (d *demoBackend) ack(p *Pane) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dp := d.pane(p.ID); dp != nil {
		dp.Acked = !dp.Acked
	}
	return nil
}

func (d *demoBackend) canJump() bool { return false }

func (d *demoBackend) record(action) error { return nil }

func (d *demoBackend) snooze(p *Pane, until time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dp := d.pane(p.ID); dp != nil {
		dp.Snoozed = until
	}
	return nil
}

func (d *demoBackend) adapter(name string) Adapter { return demoAdapter{name} }

// demoAdapter stands in for the real adapters in the reply flow; the demo only needs approvals.
type demoAdapter struct{ name string }

func (a demoAdapter) Name() string                                { return a.name }
func (demoAdapter) Matches(string) bool                           { return false }
func (demoAdapter) ParseTitle(string) (TitleState, string, bool)  { return StateUnknown, "", false }
func (demoAdapter) Transcript([]string, string, time.Time) string { return "" }
func (demoAdapter) NewTailer(string) Tailer                       { return nil }
func (demoAdapter) ApproveKeys() []string                         { return []string{"y"} }
