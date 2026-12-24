package main

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

type uiMode int

const (
	modeList uiMode = iota
	modeFilter
	modeSearchInput
	modeResults
	modeReply
	modeSnooze
	modeReviewChoice
	modeReviewRepo
)

type replyKind int

const (
	replyText     replyKind = iota
	replyApproval           // omp shows an approval dialog: y approves
	replyForm               // an ask form or other dialog that only the pane can answer
)

type replyCtx struct {
	id          string
	target      string
	adapter     Adapter
	kind        replyKind
	approveKeys []string
	suggestion  string // the agent's grey next-message guess, insertable with tab
	draft       bool   // composer was prefilled with text already typed in the pane
	review      *reviewResult
	reviewKey   string
	many        []string // pane IDs of a reply to every marked session
}

// isQuestionTool reports tools that open a question form only the pane can answer.
func isQuestionTool(name string) bool {
	switch name {
	case "ask", "AskUserQuestion", "request_user_input", "question":
		return true
	}
	return false
}

var statusLabel = map[Status]string{
	StStuck: "stuck", StNeed: "needs you", StBlocked: "blocked", StTurn: "your turn",
	StWorking: "working", StDone: "done", StIdle: "idle", StShell: "pane",
}

const reset = "\x1b[0m"

type hit struct {
	pane Pane
	line int
	text string
}

type tickMsg struct{}

type previewMsg struct {
	id    string
	lines []string
}

type searchMsg struct {
	query string
	hits  []hit
	texts map[string][]string
}

type model struct {
	st         State
	view       []int
	cur, top   int
	selID      string
	mode       uiMode
	in         textinput.Model
	filter     string
	agentsOnly bool
	preview    previewMsg
	hits       []hit
	hcur, htop int
	texts      map[string][]string
	query      string
	note       string
	w, h       int
	jumpID     string
	jumpQuery  string
	lineOwner  []int // list line on screen → view index, from the last render
	scroll     int   // preview lines scrolled back into history
	help       bool
	ta         textarea.Model
	reply      replyCtx
	be         backend
	diff       diffMsg // shown in place of the screen while diff.id is selected
	diffTop    int     // first diff line on screen
	reviews    reviewStore
	review     reviewChoice
	marked     map[string]bool // pane IDs marked with space for one reply to all of them
}

// reviewChoice is a review about to launch: everything since the session started, or only
// what came after the last round; repos are offered first when the session edited several.
type reviewChoice struct {
	repos          []*GitInfo
	cur            int // highlighted repository
	job            reviewJob
	all, fresh     reviewRange
	allOK, freshOK bool
}

// backend is where the dashboard reads state and acts: tmux plus the daemon, or the demo.
type backend interface {
	state() (State, error)
	screen(id string, back int, escapes bool) []string
	input(a Adapter, id string) (text string, suggestion bool)
	send(a Adapter, id, text string) error
	approve(id string, keys []string) error
	ack(p *Pane) error
	snooze(p *Pane, until time.Time) error
	record(a action) error
	canJump() bool
	adapter(name string) Adapter
	diff(p Pane) (string, error)
	reviewReady() error
	reviewHead(dir, since string) (head string, commits int, err error)
	repoState(dir string, since time.Time) (*GitInfo, error)
	reviewCmd(dir string, args []string) (*exec.Cmd, error)
	collectReview(job reviewJob) (reviewResult, error)
	reviews() (reviewStore, error)
	saveReview(key string, r reviewRound) error
}

type liveBackend struct{}

func (liveBackend) state() (State, error) { return loadState() }

func (liveBackend) screen(id string, back int, escapes bool) []string {
	text, _ := capture(id, escapes, -back)
	return strings.Split(strings.TrimRight(text, "\n "), "\n")
}

func (liveBackend) input(a Adapter, id string) (string, bool) { return inputLine(a, id) }
func (liveBackend) send(a Adapter, id, text string) error     { return sendPrompt(a, id, text) }
func (liveBackend) approve(id string, keys []string) error    { return approve(id, keys) }
func (liveBackend) ack(p *Pane) error                         { return toggleAck(p) }
func (liveBackend) snooze(p *Pane, until time.Time) error {
	return setStamp(snoozesPath(), p.ID, until)
}
func (liveBackend) record(a action) error       { return recordAction(a) }
func (liveBackend) canJump() bool               { return true }
func (liveBackend) adapter(name string) Adapter { return adapterByName(name) }

func runUI() error {
	ensureDaemon()
	return runModel(liveBackend{})
}

func runModel(be backend) error {
	// termenv treats any CI=… as "not a terminal" and drops all colors; tmux's global
	// environment here carries CI=true from the agent that started the server.
	lipgloss.SetColorProfile(termenv.NewOutput(os.Stdout, termenv.WithUnsafe()).EnvColorProfile())
	cfgErr := loadConfig()
	applyTheme(cfg.Theme.Name, cfg.Theme.Colors)
	in := textinput.New()
	in.Prompt = ""
	m := &model{in: in, ta: newComposer(), agentsOnly: true, be: be}
	if cfgErr != nil {
		m.note = cfgErr.Error()
	}
	var err error
	if m.reviews, err = be.reviews(); err != nil {
		m.note = "reviews: " + err.Error()
	}
	m.reload()
	res, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	if err != nil {
		return err
	}
	if fm := res.(*model); fm.jumpID != "" {
		return jump(fm.jumpID, fm.jumpQuery)
	}
	return nil
}

const composerRows = 5 // the reply box's height until its text needs more

func newComposer() textarea.Model {
	ta := textarea.New()
	ta.Prompt = ""
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.SetHeight(composerRows)
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	return ta
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// capturePreview grabs the visible screen plus back lines of scrollback.
func capturePreview(be backend, id string, back int) tea.Cmd {
	return func() tea.Msg { return previewMsg{id, be.screen(id, back, true)} }
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(tick(), m.previewCmd())
}

func (m *model) reload() {
	if st, err := m.be.state(); err == nil {
		m.st = st
		for id := range m.marked {
			if m.pane(id) == nil {
				delete(m.marked, id)
			}
		}
	}
	m.refreshView()
}

func (m *model) pane(id string) *Pane {
	for i := range m.st.Panes {
		if m.st.Panes[i].ID == id {
			return &m.st.Panes[i]
		}
	}
	return nil
}

func (m *model) refreshView() {
	m.view = m.view[:0]
	tokens := strings.Fields(strings.ToLower(m.filter))
	for i := range m.st.Panes {
		p := &m.st.Panes[i]
		if m.agentsOnly && p.Agent == "" {
			continue
		}
		if len(tokens) > 0 && !matchAll(haystack(p), tokens) {
			continue
		}
		m.view = append(m.view, i)
	}
	m.cur = 0
	for vi, i := range m.view {
		if m.st.Panes[i].ID == m.selID {
			m.cur = vi
		}
	}
	m.syncSel()
}

func (m *model) syncSel() {
	if m.cur >= len(m.view) {
		m.cur = max(len(m.view)-1, 0)
	}
	if len(m.view) > 0 {
		m.selID = m.st.Panes[m.view[m.cur]].ID
	}
	if m.diff.id != "" && m.diff.id != m.selID {
		m.diff = diffMsg{}
	}
}

func haystack(p *Pane) string {
	parts := []string{p.Target, p.Window, p.Cmd, p.Path, p.Task, p.Title, p.Reason, statusLabel[p.Status], string(p.Status)}
	if s := p.Sess; s != nil {
		_, _, phase, cur := s.Progress()
		parts = append(parts, s.Goal, clip(s.LastText, 400), s.Action, phase, cur)
	}
	return strings.ToLower(strings.Join(parts, "\x00"))
}

func matchAll(h string, tokens []string) bool {
	for _, t := range tokens {
		if !strings.Contains(h, t) {
			return false
		}
	}
	return true
}

func (m *model) selected() *Pane {
	if m.mode == modeResults {
		if m.hcur < len(m.hits) {
			return &m.hits[m.hcur].pane
		}
		return nil
	}
	if m.cur < len(m.view) {
		return &m.st.Panes[m.view[m.cur]]
	}
	return nil
}

func (m *model) previewCmd() tea.Cmd {
	if p := m.selected(); p != nil && m.mode != modeResults {
		if p.ID != m.preview.id {
			m.scroll = 0
		}
		return capturePreview(m.be, p.ID, m.scroll)
	}
	return nil
}

// scrollPreview moves the screen preview into scrollback; d > 0 goes back in history.
func (m *model) scrollPreview(d int) tea.Cmd {
	if m.diff.id != "" {
		m.diffTop = max(m.diffTop-d, 0)
		return nil
	}
	m.scroll = max(m.scroll+d, 0)
	return m.previewCmd()
}

// toggleDiff opens the selected agent's diff in the preview area, or closes it.
func (m *model) toggleDiff() tea.Cmd {
	p := m.selected()
	switch {
	case m.diff.id != "":
		m.diff = diffMsg{}
		return nil
	case p == nil || p.Agent == "":
		m.note = "not an agent session"
		return nil
	case !toolOn("git"):
		m.note = "diff is off: git is disabled in " + configPath()
		return nil
	case p.Git == nil:
		m.note = "no git repository at " + shortPath(p.Path)
		return nil
	}
	m.diff, m.diffTop = diffMsg{id: p.ID}, 0
	be, pane := m.be, *p
	return func() tea.Msg {
		text, err := be.diff(pane)
		return diffMsg{id: pane.ID, lines: diffLines(text), err: err}
	}
}

// startReview opens tuicr on the selected agent's changes, first asking which repository
// when the session edited several.
func (m *model) startReview() tea.Cmd {
	p := m.selected()
	if p == nil || p.Agent == "" {
		m.note = "not an agent session"
		return nil
	}
	if err := m.be.reviewReady(); err != nil {
		m.note = "review is off: " + err.Error()
		return nil
	}
	repos := slices.Clone(p.Repos)
	if p.Git != nil && !slices.ContainsFunc(repos, func(g *GitInfo) bool { return g.Root == p.Git.Root }) {
		repos = append(repos, p.Git)
	}
	switch len(repos) {
	case 0:
		m.note = "no git repository at " + shortPath(p.Path) + " or around the files it edited"
		return nil
	case 1:
		return m.reviewIn(p, repos[0].Root)
	}
	m.review = reviewChoice{repos: repos[:min(len(repos), 9)]} // picked with keys 1-9
	m.mode, m.note = modeReviewRepo, ""
	return nil
}

func (m *model) updateReviewRepo(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	pick := -1
	switch k := msg.String(); k {
	case "esc":
		m.mode = modeList
		return m, nil
	case "up", "k":
		m.review.cur = max(m.review.cur-1, 0)
	case "down", "j":
		m.review.cur = min(m.review.cur+1, len(m.review.repos)-1)
	case "enter":
		pick = m.review.cur
	default:
		if n, err := strconv.Atoi(k); err == nil && n >= 1 && n <= len(m.review.repos) {
			pick = n - 1
		}
	}
	if pick < 0 {
		return m, nil
	}
	m.mode = modeList
	if p := m.selected(); p != nil {
		return m, m.reviewIn(p, m.review.repos[pick].Root)
	}
	return m, nil
}

// reviewIn reviews the session's changes in the repository at root; after a first round
// there it asks whether to review only what came since.
func (m *model) reviewIn(p *Pane, root string) tea.Cmd {
	key := reviewKey(p)
	since := ""
	if last := m.reviews.last(key, root); last != nil {
		since = last.Head
	}
	head, n, err := m.be.reviewHead(root, since)
	if err != nil {
		m.note = "review: " + err.Error()
		return nil
	}
	// The daemon keeps only the pane's main repository fresh; read this one now.
	var started time.Time
	if p.Sess != nil {
		started = p.Sess.Started
	}
	g, err := m.be.repoState(root, started)
	if err != nil {
		m.note = "review: " + err.Error()
		return nil
	}
	m.review = reviewChoice{job: reviewJob{pane: p.ID, target: p.Target, key: key, dir: g.Root, head: head, sent: m.reviews.sent(key)}}
	m.review.all, m.review.allOK = sessionRange(g)
	if since == "" {
		return m.launchReview(m.review.all, m.review.allOK, "nothing to review: no commits or changes since the session started")
	}
	m.review.fresh, m.review.freshOK = newRange(g, since, head, n)
	m.mode, m.note = modeReviewChoice, ""
	return nil
}

func (m *model) updateReviewChoice(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "n":
		return m, m.launchReview(m.review.fresh, m.review.freshOK, "nothing new since the last review")
	case "a":
		return m, m.launchReview(m.review.all, m.review.allOK, "nothing to review since the session started")
	case "esc":
		m.mode = modeList
	}
	return m, nil
}

// reviewPrompt is the choice offered from the second round on.
func (m *model) reviewPrompt() string {
	fresh := "nothing new"
	if m.review.freshOK {
		var parts []string
		if m.review.fresh.Commits > 0 {
			parts = append(parts, plural(m.review.fresh.Commits, "commit"))
		}
		if m.review.fresh.Work {
			parts = append(parts, "uncommitted changes")
		}
		fresh = strings.Join(parts, " + ")
	}
	return "review: [n]ew since last review (" + fresh + ") · [a]ll since session start · esc"
}

// launchReview hands the terminal to tuicr; the dashboard resumes when it exits.
func (m *model) launchReview(r reviewRange, ok bool, empty string) tea.Cmd {
	m.mode = modeList
	if !ok {
		m.note = empty
		return nil
	}
	cmd, err := m.be.reviewCmd(m.review.job.dir, r.args())
	if err != nil {
		m.note = err.Error()
		return nil
	}
	m.review.job.rng, m.review.job.started = r, time.Now()
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return reviewExitMsg{err} })
}

// composeReview opens the reply composer for the reviewed pane, prefilled with the review.
func (m *model) composeReview(msg reviewMsg) tea.Cmd {
	m.note = ""
	switch {
	case msg.err != nil:
		m.note = "review: " + msg.err.Error()
		return nil
	case msg.res.prefill == "":
		m.note = "review: no comments"
		return nil
	}
	var p *Pane
	for i := range m.st.Panes {
		if m.st.Panes[i].ID == msg.job.pane {
			p = &m.st.Panes[i]
		}
	}
	var a Adapter
	if p != nil {
		a = m.be.adapter(p.Agent)
	}
	if a == nil {
		m.note = "review: " + msg.job.target + " is gone"
		if msg.res.round.File != "" {
			m.note += "; the review is in " + shortPath(msg.res.round.File)
		}
		return nil
	}
	m.selID, m.filter = p.ID, ""
	m.refreshView()
	m.diff = diffMsg{}
	msg.res.round.Repo = msg.job.dir
	m.reply = replyCtx{id: p.ID, target: p.Target, adapter: a, review: &msg.res, reviewKey: msg.job.key}
	m.mode = modeReply
	m.ta.Reset()
	m.ta.SetValue(msg.res.prefill)
	return tea.Batch(m.ta.Focus(), m.previewCmd())
}

// recordReview keeps a sent round so its comments are not sent again.
func (m *model) recordReview(key string, r reviewRound) {
	r.At = time.Now()
	if err := m.be.saveReview(key, r); err != nil {
		m.note += " (review log: " + err.Error() + ")"
	}
	if m.reviews == nil {
		m.reviews = reviewStore{}
	}
	m.reviews.add(key, r)
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tickMsg:
		if m.mode != modeResults {
			m.reload()
		}
		return m, tea.Batch(tick(), m.previewCmd())
	case previewMsg:
		m.preview = msg
		return m, nil
	case diffMsg:
		if msg.id != m.diff.id {
			return m, nil
		}
		if msg.err != nil {
			m.diff, m.note = diffMsg{}, "diff: "+msg.err.Error()
			return m, nil
		}
		m.diff = msg
		return m, nil
	case reviewExitMsg:
		if msg.err != nil {
			m.note = "tuicr: " + msg.err.Error()
			return m, nil
		}
		be, job := m.be, m.review.job
		m.note = "reading the review comments…"
		return m, func() tea.Msg {
			res, err := be.collectReview(job)
			return reviewMsg{job, res, err}
		}
	case reviewMsg:
		return m, m.composeReview(msg)
	case searchMsg:
		m.hits, m.texts, m.query, m.hcur, m.htop = msg.hits, msg.texts, msg.query, 0, 0
		m.mode = modeResults
		if len(m.hits) == 0 {
			m.mode, m.note = modeList, fmt.Sprintf("no matches for %q", msg.query)
		}
		return m, nil
	case tea.MouseMsg:
		return m.updateMouse(msg)
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.help {
			m.help = false
			return m, nil
		}
		switch m.mode {
		case modeFilter, modeSearchInput, modeSnooze:
			return m.updateInput(msg)
		case modeResults:
			return m.updateResults(msg)
		case modeReply:
			return m.updateReply(msg)
		case modeReviewChoice:
			return m.updateReviewChoice(msg)
		case modeReviewRepo:
			return m.updateReviewRepo(msg)
		}
		return m.updateList(msg)
	}
	return m, nil
}

func (m *model) startInput(mode uiMode, value string) tea.Cmd {
	m.mode, m.note = mode, ""
	m.in.SetValue(value)
	m.in.CursorEnd()
	return m.in.Focus()
}

func (m *model) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.note = ""
	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "esc":
		if m.diff.id != "" {
			m.diff = diffMsg{}
			return m, nil
		}
		if len(m.marked) > 0 {
			clear(m.marked)
			return m, nil
		}
		if m.filter != "" {
			m.filter = ""
			m.refreshView()
			return m, m.previewCmd()
		}
		return m, tea.Quit
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-(m.h - 3))
	case "pgdown":
		m.move(m.h - 3)
	case "home", "g":
		m.move(-len(m.view))
	case "end", "G":
		m.move(len(m.view))
	case "enter":
		if p := m.selected(); p != nil {
			return m, m.open(p.ID, "")
		}
	case "/":
		return m, m.startInput(modeFilter, m.filter)
	case "f", "ctrl+f":
		return m, m.startInput(modeSearchInput, m.query)
	case " ":
		m.toggleMark()
		return m, nil
	case "r":
		if len(m.marked) > 0 {
			return m, m.startBroadcast()
		}
		return m, m.startReply()
	case "d":
		return m, m.toggleDiff()
	case "R":
		return m, m.startReview()
	case "n":
		m.nextWaiting("")
	case "a":
		if p := m.selected(); p != nil {
			if err := m.be.ack(p); err != nil {
				m.note = err.Error()
			} else {
				p.Acked = !p.Acked
			}
		}
	case "tab":
		m.agentsOnly = !m.agentsOnly
		m.refreshView()
	case "z":
		if p := m.selected(); p != nil {
			if !p.Snoozed.IsZero() {
				m.setSnooze(p, time.Time{})
				return m, nil
			}
			return m, m.startInput(modeSnooze, "30m")
		}
	case "?":
		m.help = true
		return m, nil
	case "ctrl+u", "shift+up":
		return m, m.scrollPreview(max(m.h/2, 1))
	case "ctrl+d", "shift+down":
		return m, m.scrollPreview(-max(m.h/2, 1))
	default:
		return m, nil
	}
	return m, m.previewCmd()
}

// updateMouse: wheel moves the selection, a click selects, a click on the selection opens it.
func (m *model) updateMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.mode != modeList || msg.Action != tea.MouseActionPress {
		return m, nil
	}
	overPreview := msg.X >= listWidth(m.w)
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		if overPreview {
			return m, m.scrollPreview(3)
		}
		m.move(-1)
	case tea.MouseButtonWheelDown:
		if overPreview {
			return m, m.scrollPreview(-3)
		}
		m.move(1)
	case tea.MouseButtonLeft:
		y := msg.Y - 2 // header and the blank line under it
		if msg.X >= listWidth(m.w) || y < 0 || y >= len(m.lineOwner) || m.lineOwner[y] < 0 {
			return m, nil
		}
		if m.lineOwner[y] == m.cur {
			return m, m.open(m.selID, "")
		}
		m.cur = m.lineOwner[y]
		m.syncSel()
	default:
		return m, nil
	}
	return m, m.previewCmd()
}

// startReply opens the composer for the selected agent, or explains why the pane must be
// answered in place (forms) and offers y for approvals.
func (m *model) startReply() tea.Cmd {
	p := m.selected()
	if p == nil || p.Agent == "" {
		m.note = "not an agent session"
		return nil
	}
	a := m.be.adapter(p.Agent)
	if a == nil {
		m.note = "unknown agent " + p.Agent
		return nil
	}
	m.reply = replyCtx{id: p.ID, target: p.Target, adapter: a}
	m.mode, m.note = modeReply, ""
	if p.TitleState == string(StateAttention) {
		m.reply.kind = replyForm
		if ap, ok := a.(approver); ok && p.Sess != nil && len(p.Sess.Pending) > 0 && !slices.ContainsFunc(p.Sess.Pending, isQuestionTool) {
			m.reply.kind, m.reply.approveKeys = replyApproval, ap.ApproveKeys()
		}
		return m.previewCmd()
	}
	m.ta.Reset()
	if text, suggestion := m.be.input(a, p.ID); suggestion {
		m.reply.suggestion = text
	} else if text != "" {
		m.ta.SetValue(text)
		m.reply.draft = true
	}
	return m.ta.Focus()
}

func (m *model) toggleMark() {
	p := m.selected()
	if p == nil || p.Agent == "" {
		m.note = "not an agent session"
		return
	}
	if m.marked[p.ID] {
		delete(m.marked, p.ID)
		return
	}
	if m.marked == nil {
		m.marked = map[string]bool{}
	}
	m.marked[p.ID] = true
}

// startBroadcast opens one composer whose text goes to every marked session.
func (m *model) startBroadcast() tea.Cmd {
	var ids, names []string
	for i := range m.st.Panes {
		if p := &m.st.Panes[i]; m.marked[p.ID] {
			ids, names = append(ids, p.ID), append(names, p.Target)
		}
	}
	m.reply = replyCtx{many: ids, target: fmt.Sprintf("%d sessions: %s", len(ids), strings.Join(names, ", "))}
	m.mode, m.note = modeReply, ""
	m.ta.Reset()
	return m.ta.Focus()
}

// sendAll sends the reply to every marked session. A pane with a dialog open or an unsent
// draft is skipped and stays marked: typing there would answer the dialog or wipe the draft.
func (m *model) sendAll(text string) {
	var sent, skipped []string
	var logErr error
	for _, id := range m.reply.many {
		p := m.pane(id)
		if p == nil {
			delete(m.marked, id)
			continue
		}
		a := m.be.adapter(p.Agent)
		why := ""
		switch {
		case a == nil:
			why = "unknown agent"
		case p.TitleState == string(StateAttention):
			why = "dialog open"
		default:
			if draft, suggestion := m.be.input(a, id); draft != "" && !suggestion {
				why = "has a draft"
			} else if err := m.be.send(a, id, text); err != nil {
				why = err.Error()
			}
		}
		if why != "" {
			skipped = append(skipped, p.Target+" ("+why+")")
			continue
		}
		delete(m.marked, id)
		sent = append(sent, p.Target)
		if err := m.be.record(action{Time: time.Now(), Kind: "reply", Pane: id, Target: p.Target, Agent: a.Name(), Text: text}); err != nil {
			logErr = err
		}
	}
	m.mode = modeList
	m.ta.Blur()
	switch {
	case len(sent) == 0:
		m.note = "not sent: " + strings.Join(skipped, ", ")
	case len(skipped) == 0:
		m.note = fmt.Sprintf("✓ sent to %d sessions", len(sent))
	default:
		m.note = fmt.Sprintf("✓ sent to %d · skipped, still marked: %s", len(sent), strings.Join(skipped, ", "))
	}
	if logErr != nil {
		m.note += " (action log: " + logErr.Error() + ")"
	}
}

func (m *model) updateReply(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	r := &m.reply
	switch k := msg.String(); {
	case k == "esc":
		m.mode = modeList
		m.ta.Blur()
		return m, m.previewCmd()
	case len(r.many) > 0 && k == "ctrl+o":
		return m, nil
	case len(r.many) > 0 && k == "enter":
		if text := strings.TrimSpace(m.ta.Value()); text != "" {
			m.sendAll(text)
		}
		return m, m.previewCmd()
	case k == "ctrl+o" || (k == "enter" && r.kind != replyText):
		m.mode = modeList
		return m, m.open(r.id, "")
	case r.kind == replyApproval && k == "y":
		m.finishReply(m.be.approve(r.id, r.approveKeys), "approved in "+r.target, action{Kind: "approve"})
		return m, m.previewCmd()
	case r.kind != replyText:
		return m, nil
	case k == "enter":
		text := strings.TrimSpace(m.ta.Value())
		if text == "" {
			return m, nil
		}
		err := m.be.send(r.adapter, r.id, text)
		review, key := r.review, r.reviewKey
		m.finishReply(err, "sent to "+r.target, action{Kind: "reply", Text: text})
		if err == nil && review != nil {
			m.recordReview(key, review.round)
		}
		return m, m.previewCmd()
	case k == "tab" && r.suggestion != "" && m.ta.Value() == "":
		m.ta.SetValue(r.suggestion)
		return m, nil
	}
	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	return m, cmd
}

func (m *model) finishReply(err error, ok string, a action) {
	m.mode = modeList
	m.ta.Blur()
	if err != nil {
		m.note = "not sent: " + err.Error()
		return
	}
	a.Time, a.Pane, a.Target, a.Agent = time.Now(), m.reply.id, m.reply.target, m.reply.adapter.Name()
	m.note = "✓ " + ok
	if err := m.be.record(a); err != nil {
		m.note += " (action log: " + err.Error() + ")"
	}
	m.nextWaiting(m.reply.id)
}

// nextWaiting moves the selection to the next pane that waits on the user, wrapping around;
// skip is a pane just answered whose status the daemon has not refreshed yet.
func (m *model) nextWaiting(skip string) {
	for d := 1; d <= len(m.view); d++ {
		vi := (m.cur + d) % len(m.view)
		p := &m.st.Panes[m.view[vi]]
		if p.ID == skip {
			continue
		}
		if g := groupOf(p).key; g == "stuck" || g == "need" || g == "turn" {
			m.cur = vi
			m.syncSel()
			return
		}
	}
	if m.note == "" {
		m.note = "nobody else is waiting"
	}
}

// snoozeDuration reads "30m", "2h" or a bare number of minutes.
func snoozeDuration(s string) (time.Duration, error) {
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return time.Duration(n) * time.Minute, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("snooze for how long? try 30m or 2h, not %q", s)
	}
	return d, nil
}

func (m *model) setSnooze(p *Pane, until time.Time) {
	if err := m.be.snooze(p, until); err != nil {
		m.note = err.Error()
		return
	}
	p.Snoozed = until
	if until.IsZero() {
		m.note = "unsnoozed " + p.Target
	} else {
		m.note = "snoozed " + p.Target + " until " + until.Format("15:04")
	}
}

// open quits into the pane, or says what would happen when the backend cannot jump (demo).
func (m *model) open(id, query string) tea.Cmd {
	if !m.be.canJump() {
		m.note = "demo: this would switch tmux to the pane"
		return nil
	}
	m.jumpID, m.jumpQuery = id, query
	return tea.Quit
}

func (m *model) move(d int) {
	m.cur = min(max(m.cur+d, 0), max(len(m.view)-1, 0))
	m.syncSel()
}

func (m *model) updateInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		if m.mode == modeFilter {
			m.filter = ""
			m.refreshView()
		}
		m.mode = modeList
		m.in.Blur()
		return m, m.previewCmd()
	case "enter":
		value := strings.TrimSpace(m.in.Value())
		mode := m.mode
		m.mode = modeList
		m.in.Blur()
		if mode == modeSearchInput && value != "" {
			m.note = fmt.Sprintf("searching for %q…", value)
			return m, searchPanes(m.be, value, m.st.Panes)
		}
		if p := m.selected(); mode == modeSnooze && p != nil {
			d, err := snoozeDuration(value)
			if err != nil {
				m.note = err.Error()
				return m, nil
			}
			m.setSnooze(p, time.Now().Add(d))
		}
		return m, m.previewCmd()
	}
	var cmd tea.Cmd
	m.in, cmd = m.in.Update(msg)
	if m.mode == modeFilter {
		m.filter = m.in.Value()
		m.refreshView()
	}
	return m, cmd
}

func (m *model) updateResults(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.mode = modeList
		m.reload()
		return m, m.previewCmd()
	case "up", "k":
		m.hcur = max(m.hcur-1, 0)
	case "down", "j":
		m.hcur = min(m.hcur+1, max(len(m.hits)-1, 0))
	case "pgup":
		m.hcur = max(m.hcur-(m.h-3), 0)
	case "pgdown":
		m.hcur = min(m.hcur+(m.h-3), max(len(m.hits)-1, 0))
	case "enter":
		if m.hcur < len(m.hits) {
			return m, m.open(m.hits[m.hcur].pane.ID, strings.TrimSpace(m.hits[m.hcur].text))
		}
	case "f", "/":
		return m, m.startInput(modeSearchInput, m.query)
	}
	return m, nil
}

// searchPanes greps every pane's scrollback; newest matches first within each pane.
func searchPanes(be backend, query string, panes []Pane) tea.Cmd {
	panes = append([]Pane(nil), panes...)
	return func() tea.Msg {
		q := strings.ToLower(query)
		texts := make([][]string, len(panes))
		done := make(chan struct{})
		sem := make(chan struct{}, 8)
		for i := range panes {
			go func() {
				sem <- struct{}{}
				defer func() { <-sem; done <- struct{}{} }()
				texts[i] = be.screen(panes[i].ID, 5000, false)
			}()
		}
		for range panes {
			<-done
		}
		res := searchMsg{query: query, texts: map[string][]string{}}
		for i, lines := range texts {
			var mine []hit
			seen := map[string]int{}
			// TUI redraws repeat lines in scrollback; keep the newest copy of each.
			for n, l := range lines {
				if !strings.Contains(strings.ToLower(l), q) {
					continue
				}
				t := strings.TrimSpace(l)
				if k, ok := seen[t]; ok {
					mine[k].line = n
					continue
				}
				seen[t] = len(mine)
				mine = append(mine, hit{pane: panes[i], line: n, text: l})
			}
			if len(mine) == 0 {
				continue
			}
			res.texts[panes[i].ID] = lines
			for k := len(mine) - 1; k >= 0 && len(res.hits) < 2000; k-- {
				res.hits = append(res.hits, mine[k])
			}
		}
		return res
	}
}
