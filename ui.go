package main

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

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
	modeComment
)

var statusLabel = map[Status]string{
	StStuck: "stuck", StNeed: "needs you", StBlocked: "blocked", StTurn: "your turn",
	StWorking: "working", StDone: "done", StIdle: "idle", StShell: "pane", StUnknown: "unknown",
}

const reset = "\x1b[0m"

type tickMsg struct{}

type previewMsg struct {
	id    string
	lines []string
}

type model struct {
	st           State
	view         []int
	cur, top     int
	selID        string
	mode         uiMode
	in           textinput.Model
	filter       string
	agentsOnly   bool
	preview      previewMsg
	hits         []hit
	hcur, htop   int
	texts        map[string][]string
	query        string
	note         string
	w, h         int
	jumpID       string
	jumpQuery    string
	lineOwner    []int // list line on screen → view index, from the last render
	scroll       int   // preview lines scrolled back into history
	screenFull   bool  // s: the screen preview fills the detail pane
	screenRows   int   // rows of the screen preview at the last render, what ctrl+u/ctrl+d page by
	help         bool
	ta           textarea.Model
	reply        replyCtx
	be           backend
	diff         diffMsg // shown in place of the screen while diff.id is selected
	diffTop      int     // first diff line on screen
	diffCur      int     // a file's diff in e: the row c comments on
	diffMark     int     // where a range started, while marking
	marking      bool    // v: c comments on the rows from diffMark to diffCur
	files        filesView
	msg          msgView   // what c opened while diff.msg
	notes        noteStore // comments written in e or on the agent's message, per session
	noteFor      fileNote  // the lines the comment editor is for
	cta          textarea.Model
	noteState    map[string]noteState // by comment id: what became of a sent comment's lines
	notesChecked map[string]time.Time
	reviews      reviewStore
	review       reviewChoice
	marked       map[string]bool // pane IDs marked with space for one reply to all of them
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
	files(p Pane) ([]fileEntry, error)
	fileDiff(f fileEntry) (string, error)
	reviewReady() error
	reviewHead(dir, since string) (head string, commits int, err error)
	repoState(dir string, since time.Time) (*GitInfo, error)
	reviewCmd(dir string, args []string) (*exec.Cmd, error)
	collectReview(job reviewJob) (reviewResult, error)
	reviews() (reviewStore, error)
	saveReview(key string, r reviewRound) error
	writeReview(path, text string) error
	notes() (noteStore, error)
	saveNotes(key string, list []fileNote) error
	fileLines(path string) ([]string, error)
}

type liveBackend struct{}

func (liveBackend) state() (State, error) { return loadState() }

func (liveBackend) screen(id string, back int, escapes bool) []string {
	text, _ := capture(id, escapes, -back)
	return strings.Split(strings.TrimRight(text, "\n "), "\n")
}

func (liveBackend) input(a Adapter, id string) (string, bool) { return inputLine(a, id) }

func (liveBackend) send(a Adapter, id, text string) error { return sendPrompt(a, id, text) }

func (liveBackend) approve(id string, keys []string) error { return approve(id, keys) }

func (liveBackend) ack(p *Pane) error { return toggleAck(p) }

func (liveBackend) snooze(p *Pane, until time.Time) error {
	return setStamp(snoozesPath(), p.ID, until)
}

func (liveBackend) record(a action) error { return recordAction(a) }

func (liveBackend) canJump() bool { return true }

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
	m := &model{in: in, ta: newComposer(), cta: newComposer(), agentsOnly: true, be: be}
	if cfgErr != nil {
		m.note = cfgErr.Error()
	}
	var err error
	if m.reviews, err = be.reviews(); err != nil {
		m.note = "reviews: " + err.Error()
	}
	if m.notes, err = be.notes(); err != nil {
		m.note = "comments: " + err.Error()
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
	if m.files.id != "" && m.files.id != m.selID {
		m.files = filesView{}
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

// page is how far ctrl+u/ctrl+d move: half the screen preview, or half the window for the diff.
func (m *model) page() int {
	if m.diff.id == "" && m.screenRows > 0 {
		return max(m.screenRows/2, 1)
	}
	return max(m.h/2, 1)
}

// scrollPreview moves the screen preview into scrollback; d > 0 goes back in history.
func (m *model) scrollPreview(d int) tea.Cmd {
	if m.commentable() {
		m.moveCursor(-d)
		return nil
	}
	if m.diff.id != "" {
		m.diffTop = max(m.diffTop-d, 0)
		return nil
	}
	if m.files.id != "" {
		return m.moveFile(-d)
	}
	m.scroll = max(m.scroll+d, 0)
	return m.previewCmd()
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
		var check tea.Cmd
		if p := m.selected(); p != nil && time.Since(m.notesChecked[reviewKey(p)]) >= notesCheckEvery {
			check = m.checkNotes(reviewKey(p))
		}
		return m, tea.Batch(tick(), m.previewCmd(), check)
	case noteStateMsg:
		if m.noteState == nil {
			m.noteState = map[string]noteState{}
		}
		maps.Copy(m.noteState, msg.states)
		return m, nil
	case previewMsg:
		m.preview = msg
		return m, nil
	case filesMsg:
		if msg.id != m.files.id {
			return m, nil
		}
		if msg.err != nil {
			m.files, m.note = filesView{}, "files: "+msg.err.Error()
			return m, nil
		}
		m.files.load(msg.list)
		return m, nil
	case diffMsg:
		if msg.id != m.diff.id || msg.path != m.diff.path || m.diff.msg {
			return m, nil
		}
		if msg.err != nil {
			m.diff, m.note = diffMsg{}, "diff: "+msg.err.Error()
			return m, nil
		}
		m.diff = msg
		if msg.refs != nil {
			m.diffCur = firstRef(msg.refs)
		}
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
		case modeComment:
			return m.updateComment(msg)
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
	if m.files.id != "" {
		if ok, cmd := m.updateFiles(msg.String()); ok {
			return m, cmd
		}
	}
	if m.diff.msg {
		if ok, cmd := m.updateMessage(msg.String()); ok {
			return m, cmd
		}
	}
	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "c":
		m.openMessage()
		return m, nil
	case "esc":
		if m.diff.id != "" {
			m.diff = diffMsg{}
			return m, nil
		}
		if m.screenFull {
			m.screenFull = false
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
	case "s":
		m.screenFull, m.diff, m.files = !m.screenFull, diffMsg{}, filesView{}
		return m, nil
	case "e":
		return m, m.toggleFiles()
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
		return m, m.scrollPreview(m.page())
	case "ctrl+d", "shift+down":
		return m, m.scrollPreview(-m.page())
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
