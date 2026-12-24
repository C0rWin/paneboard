package main

import (
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// reviewChoice is a review about to launch: everything since the session started, or only
// what came after the last round; repos are offered first when the session edited several.
type reviewChoice struct {
	repos          []*GitInfo
	cur            int // highlighted repository
	job            reviewJob
	all, fresh     reviewRange
	allOK, freshOK bool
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
	m.diff, m.diffTop, m.screenFull = diffMsg{id: p.ID}, 0, false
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
