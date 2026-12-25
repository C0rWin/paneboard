package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// group is one section of the list; need and blocked share "waiting on you".
type group struct {
	key   string
	title string
	color lipgloss.Color
}

func groupOf(p *Pane) group {
	if !p.Snoozed.IsZero() {
		return group{"snoozed", "💤 SNOOZED", statusColor[StIdle]}
	}
	if p.Acked && p.Status.waitsOnUser() {
		return group{"seen", "SEEN", statusColor[StIdle]}
	}
	switch p.Status {
	case StStuck:
		return group{"stuck", "⚠  STUCK", statusColor[StStuck]}
	case StNeed, StBlocked:
		return group{"need", "❓ NEEDS YOU", statusColor[StNeed]}
	case StTurn:
		return group{"turn", "💬 YOUR TURN", statusColor[StTurn]}
	case StUnknown:
		return group{"unknown", "?  UNKNOWN", statusColor[StUnknown]}
	case StWorking:
		return group{"working", "⠋  WORKING", statusColor[StWorking]}
	case StDone:
		return group{"done", "✓  DONE", statusColor[StDone]}
	case StIdle:
		return group{"idle", "·  IDLE", statusColor[StIdle]}
	}
	return group{"shell", "   PANES", statusColor[StShell]}
}

var tagRe = regexp.MustCompile(`^(?:\S\s+)?([A-Z0-9][A-Z0-9_-]{1,9}):\s*(.*)$`)

// splitTask turns omp's "<icon> TAG: title" into a short tag and the title.
func splitTask(p *Pane) (tag, title string) {
	t := firstNonEmpty(p.Task, p.Window)
	if p.Agent == "" {
		return "", p.Window + " · " + p.Cmd
	}
	if m := tagRe.FindStringSubmatch(t); m != nil {
		return m[1], m[2]
	}
	return "", t
}

func tagBadge(tag string, color lipgloss.Color, w int) string {
	if tag == "" {
		return strings.Repeat(" ", w)
	}
	return lipgloss.NewStyle().Foreground(color).Bold(true).Render(padCells(clip(tag, w), w))
}

func statusBadge(s Status) string {
	return lipgloss.NewStyle().Background(statusColor[s]).Foreground(cDark).Bold(true).
		Render(" " + statusIcon[s] + " " + strings.ToUpper(statusLabel[s]) + " ")
}

func miniBar(done, total, w int) string {
	if total == 0 {
		return strings.Repeat(" ", w)
	}
	n := done * w / total
	return lipgloss.NewStyle().Foreground(statusColor[StWorking]).Render(strings.Repeat("▰", n)) +
		dimStyle.Render(strings.Repeat("▱", w-n))
}

// ── frame ───────────────────────────────────────────────────────────────────

func (m *model) View() string {
	if m.w == 0 || m.h < 8 {
		return ""
	}
	bodyH := m.h - 3
	lw := listWidth(m.w)
	rw := max(m.w-lw-3, 0)
	var left, right []string
	switch {
	case m.help:
		left, right = m.listLines(lw, bodyH), helpLines(rw)
	case m.mode == modeResults:
		left, right = m.resultLines(lw, bodyH), m.contextLines(rw, bodyH)
	case m.mode == modeReviewRepo:
		left, right = m.listLines(lw, bodyH), m.repoPickLines(rw)
	default:
		left, right = m.listLines(lw, bodyH), m.detailLines(rw, bodyH)
	}
	var b strings.Builder
	b.WriteString(fit(m.header(), m.w) + "\n\n")
	sep := dimStyle.Render(" │ ")
	for i := range bodyH {
		b.WriteString(fit(at(left, i), lw) + sep + fit(at(right, i), rw) + "\n")
	}
	b.WriteString(fit(m.footer(), m.w))
	return b.String()
}

func listWidth(w int) int { return min(max(w*40/100, 50), w) }

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}

// fit truncates or pads an ANSI string to exactly w cells and resets colors after it.
func fit(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s + reset
}

func padCells(s string, w int) string {
	if pad := w - ansi.StringWidth(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

func (m *model) header() string {
	n := map[string]int{}
	for i := range m.st.Panes {
		p := &m.st.Panes[i]
		if p.Agent != "" {
			n[groupOf(p).key]++
		}
	}
	parts := []string{lipgloss.NewStyle().Background(cAccent).Foreground(cDark).Bold(true).Render(" paneboard ")}
	chips := []struct {
		key string
		st  Status
	}{{"stuck", StStuck}, {"need", StNeed}, {"turn", StTurn}, {"unknown", StUnknown}, {"working", StWorking}, {"done", StDone}}
	for _, c := range chips {
		if n[c.key] > 0 {
			parts = append(parts, lipgloss.NewStyle().Foreground(statusColor[c.st]).Bold(true).
				Render(fmt.Sprintf("%s %d %s", statusIcon[c.st], n[c.key], statusLabel[c.st])))
		}
	}
	h := strings.Join(parts, "   ")
	if age := time.Since(m.st.Updated); m.st.Updated.IsZero() || age > staleAfter {
		h += "   " + statusBadge(StStuck) + dimStyle.Render(" daemon not responding")
	}
	if right := totalsText(sumTotals(m.st.Panes)); right != "" {
		if gap := m.w - ansi.StringWidth(h) - ansi.StringWidth(right) - 1; gap >= 3 {
			h += strings.Repeat(" ", gap) + right
		}
	}
	return h
}

// totals sums the agent sessions for the header.
type totals struct {
	cost    float64
	tokens  int64
	ctx     int   // fullest context window in percent, -1 when none is known
	ctxPane *Pane // the session it belongs to
}

func sumTotals(panes []Pane) totals {
	t := totals{ctx: -1}
	for i := range panes {
		p := &panes[i]
		if p.Agent == "" || p.Sess == nil {
			continue
		}
		t.cost += p.Sess.Cost
		t.tokens += sessionTokens(p.Sess)
		if pct := ctxPercent(p.Sess); pct > t.ctx {
			t.ctx, t.ctxPane = pct, p
		}
	}
	return t
}

// totalsText is "$14.41 · 23.4M tok · ctx 87% AUTH".
func totalsText(t totals) string {
	var parts []string
	if t.cost > 0 {
		parts = append(parts, fmt.Sprintf("$%.2f", t.cost))
	}
	if t.tokens > 0 {
		parts = append(parts, tokens(t.tokens)+" tok")
	}
	out := dimStyle.Render(strings.Join(parts, " · "))
	if t.ctxPane != nil {
		tag, _ := splitTask(t.ctxPane)
		text := fmt.Sprintf("ctx %d%% %s", t.ctx, firstNonEmpty(tag, t.ctxPane.Target))
		style := dimStyle
		if t.ctx >= 80 {
			style = lipgloss.NewStyle().Foreground(ctxColor(t.ctx)).Bold(true)
		}
		if len(parts) > 0 {
			out += dimStyle.Render(" · ")
		}
		out += style.Render(text)
	}
	if len(parts) == 0 && t.ctxPane == nil {
		return ""
	}
	return out
}

// sessionTokens is everything a session sent and received, cache included.
func sessionTokens(s *Session) int64 {
	u := s.Usage
	if n := u.Input + u.Output + u.CacheRead + u.CacheWrite; n > 0 {
		return n
	}
	return s.Tokens
}

func keys(pairs ...string) string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, keyStyle.Render(" "+pairs[i]+" ")+dimStyle.Render(" "+pairs[i+1]))
	}
	return " " + strings.Join(out, "  ")
}

func (m *model) footer() string {
	switch m.mode {
	case modeFilter:
		return keyStyle.Render(" / ") + " " + m.in.View() + dimStyle.Render("   enter done · esc clear")
	case modeSearchInput:
		return keyStyle.Render(" search screens ") + " " + m.in.View() + dimStyle.Render("   enter search · esc cancel")
	case modeSnooze:
		return keyStyle.Render(" snooze for ") + " " + m.in.View() + dimStyle.Render("   30m, 2h or minutes · enter snooze · esc cancel")
	case modeComment:
		return keys("enter", "save (empty deletes)", "alt+enter", "new line", "esc", "cancel")
	case modeReply:
		switch m.reply.kind {
		case replyApproval:
			return keys("y", "approve", "enter", "open pane", "esc", "back")
		case replyForm:
			return keys("enter", "open pane to answer there", "esc", "back")
		}
		if len(m.reply.many) > 0 {
			return keys("enter", fmt.Sprintf("send to all %d", len(m.reply.many)), "alt+enter", "new line", "esc", "cancel")
		}
		k := []string{"enter", "send", "alt+enter", "new line"}
		if m.reply.suggestion != "" {
			k = append(k, "tab", "insert suggestion")
		}
		return keys(append(k, "ctrl+o", "open pane", "esc", "cancel")...)
	case modeResults:
		return keys("↑↓", fmt.Sprintf("%d matches for %q", len(m.hits), m.query), "enter", "open", "f", "new search", "esc", "back")
	case modeReviewChoice:
		return " " + titleStyle.Render(m.reviewPrompt())
	case modeReviewRepo:
		return keys("↑↓", "select", "enter", "review", fmt.Sprintf("1-%d", len(m.review.repos)), "pick", "esc", "cancel")
	}
	if m.note != "" {
		return " " + titleStyle.Render(m.note)
	}
	if m.diff.msg {
		switch {
		case m.marking:
			return keys("↑↓", "extend", "c", "comment on these lines", "v esc", "cancel")
		case m.commentable():
			return keys("↑↓", "line", "v", "range", "c", "comment", "r", m.sendLabel(m.diff.id), "esc", "back")
		}
		return keys("esc", "back")
	}
	if m.files.id != "" {
		send := m.sendLabel(m.files.id)
		switch {
		case m.marking:
			return keys("↑↓", "extend", "c", "comment on these lines", "v esc", "cancel")
		case m.commentable():
			return keys("↑↓", "line", "v", "range", "c", "comment", "←→", "previous / next file", "r", send, "R", "tuicr here", "esc", "back")
		case m.diff.id != "":
			return keys("↑↓", "scroll", "←→", "previous / next file", "r", send, "esc", "back to the list")
		}
		return keys("↑↓", "choose a file", "enter", "open it", "R", "tuicr on it", "r", send, "esc", "back to details")
	}
	if m.diff.id != "" {
		return keys("ctrl+u ctrl+d", "scroll diff", "d esc", "close diff", "↑↓", "select", "enter", "open")
	}
	if m.screenFull {
		return keys("ctrl+u ctrl+d", "scroll screen", "s esc", "back to details", "↑↓", "select", "enter", "open")
	}
	if n := len(m.marked); n > 0 {
		return keys("space", "mark", "r", fmt.Sprintf("reply to %d marked", n), "esc", "clear marks", "↑↓", "select", "?", "help")
	}
	scope := "all panes"
	if !m.agentsOnly {
		scope = "agents only"
	}
	return keys("↑↓", "select", "enter", "open", "r", "reply", "d", "diff", "e", "files", "s", "screen", "R", "review", "n", "next waiting", "/", "filter", "f", "search", "a", "seen", "z", "snooze", "tab", scope, "?", "help", "q", "quit")
}

// ── list ────────────────────────────────────────────────────────────────────

func (m *model) listLines(w, h int) []string {
	now := time.Now()
	var lines []string
	var owner []int // view index behind each line, -1 for headers and gaps
	selLine := 0
	prev := ""
	for vi, i := range m.view {
		p := &m.st.Panes[i]
		g := groupOf(p)
		if g.key != prev {
			if prev != "" {
				lines = append(lines, "")
				owner = append(owner, -1)
			}
			count := 0
			for _, j := range m.view[vi:] {
				if groupOf(&m.st.Panes[j]).key == g.key {
					count++
				}
			}
			lines = append(lines, lipgloss.NewStyle().Foreground(g.color).Bold(true).Render(fmt.Sprintf(" %s  %d", g.title, count)))
			owner = append(owner, -1)
			prev = g.key
		}
		if vi == m.cur {
			selLine = len(lines)
			lines = append(lines, m.selectedRow(p, w, now)...)
			owner = append(owner, vi, vi)
		} else {
			lines = append(lines, m.row(p, w, now))
			owner = append(owner, vi)
		}
		for _, j := range runningJobs(p, 3) {
			lines = append(lines, jobRow(j, w))
			owner = append(owner, vi)
		}
	}
	if len(lines) == 0 {
		m.lineOwner = nil
		return []string{dimStyle.Render("  nothing matches")}
	}
	// Keep the selection's group header in view when scrolling up to it.
	if selLine < m.top+2 {
		m.top = max(selLine-2, 0)
	}
	if selLine+3 > m.top+h {
		m.top = selLine + 3 - h
	}
	m.top = min(m.top, max(len(lines)-h, 0))
	m.lineOwner = owner[m.top:]
	return lines[m.top:]
}

// age is how long a working agent has been on the current request, or how long a
// waiting one has been quiet.
func age(p *Pane, now time.Time) string {
	if p.Agent == "" {
		return ""
	}
	if s := p.Sess; s != nil {
		if (p.Status == StWorking || p.Status == StStuck) && !s.GoalAt.IsZero() {
			return ago(now.Sub(s.GoalAt))
		}
		return ago(now.Sub(s.LastEvent))
	}
	return ago(now.Sub(p.Activity))
}

// runningJobs are the subagents and background jobs started for the current request.
func runningJobs(p *Pane, limit int) []Job {
	s := p.Sess
	if s == nil || s.JobsAt.Before(s.GoalAt) {
		return nil
	}
	var out []Job
	for _, j := range s.Jobs {
		if j.Status == "running" && len(out) < limit {
			out = append(out, j)
		}
	}
	return out
}

func jobRow(j Job, w int) string {
	text := "      └ ⠋ " + firstNonEmpty(j.Label, j.ID)
	if j.Stage != "" {
		text += " · " + j.Stage
	}
	return dimStyle.Render(ansi.Truncate(text, w, "…"))
}

// prMark is the pull request's checks at a glance: ✓ pass, ✗ fail, ● pending, merged ⇡.
func prMark(g *GitInfo) string {
	if g == nil || g.PR == nil {
		return ""
	}
	switch {
	case g.PR.State == "MERGED":
		return lipgloss.NewStyle().Foreground(statusColor[StDone]).Render("⇡")
	case g.PR.Checks == "fail":
		return lipgloss.NewStyle().Foreground(statusColor[StStuck]).Render("✗")
	case g.PR.Checks == "pending":
		return lipgloss.NewStyle().Foreground(statusColor[StNeed]).Render("●")
	case g.PR.Checks == "pass":
		return lipgloss.NewStyle().Foreground(statusColor[StWorking]).Render("✓")
	}
	return dimStyle.Render("#")
}

func rowParts(p *Pane, now time.Time) (tag, title, meta string) {
	tag, title = splitTask(p)
	if p.Sess != nil {
		if done, total, _, _ := p.Sess.Progress(); total > 0 && done < total {
			meta = miniBar(done, total, 6) + " "
		}
	}
	if mark := prMark(p.Git); mark != "" {
		meta += mark + " "
	}
	if showUnsaved(p) {
		meta += lipgloss.NewStyle().Foreground(statusColor[StNeed]).Render("↑") + " "
	}
	if pct := ctxPercent(p.Sess); pct >= 80 {
		meta += lipgloss.NewStyle().Foreground(ctxColor(pct)).Render(fmt.Sprintf("%d%%", pct)) + " "
	}
	when := age(p, now)
	if !p.Snoozed.IsZero() {
		when = "→" + p.Snoozed.Local().Format("15:04")
	}
	return tag, title, meta + dimStyle.Render(padLeft(when, 4))
}

func padLeft(s string, w int) string {
	if pad := w - ansi.StringWidth(s); pad > 0 {
		return strings.Repeat(" ", pad) + s
	}
	return s
}

func (m *model) row(p *Pane, w int, now time.Time) string {
	tag, title, meta := rowParts(p, now)
	color := groupOf(p).color
	lead := "   "
	if m.marked[p.ID] {
		lead = " " + lipgloss.NewStyle().Foreground(cAccent).Bold(true).Render("●") + " "
	}
	head := lead + lipgloss.NewStyle().Foreground(color).Render(padCells(statusIcon[p.Status], 2)) + " " + tagBadge(tag, color, 7)
	room := max(w-ansi.StringWidth(head)-ansi.StringWidth(meta)-1, 0)
	return head + padCells(ansi.Truncate(title, room, "…"), room) + " " + meta
}

// selectedRow is a card filled with the status color: title, then where it runs and what it does.
func (m *model) selectedRow(p *Pane, w int, now time.Time) []string {
	tag, title, meta := rowParts(p, now)
	color := groupOf(p).color
	plainMeta := ansi.Strip(meta)
	lead := " ▶ "
	if m.marked[p.ID] {
		lead = "▶● "
	}
	head := lead + padCells(statusIcon[p.Status], 2) + " " + padCells(clip(tag, 7), 7)
	room := max(w-ansi.StringWidth(head)-ansi.StringWidth(plainMeta)-1, 0)
	l1 := lipgloss.NewStyle().Background(color).Foreground(cDark).Bold(true).
		Render(head + padCells(ansi.Truncate(title, room, "…"), room) + " " + plainMeta)
	sub := p.Target
	if p.Git != nil {
		sub += " ⎇ " + p.Git.Branch
	}
	if p.Reason != "" {
		sub += " · " + p.Reason
	}
	l2 := lipgloss.NewStyle().Background(cSel).Foreground(cFg).
		Render(padCells("       "+ansi.Truncate(sub, w-9, "…"), w))
	return []string{l1, l2}
}

// ── detail ──────────────────────────────────────────────────────────────────

var (
	mdBold   = regexp.MustCompile(`\*\*|__|` + "`")
	mdBullet = regexp.MustCompile(`^(\s*)[-*] `)
	mdHead   = regexp.MustCompile(`^#+\s*`)
	mdLink   = regexp.MustCompile(`\[([^\]]+)\]\([^)\s]+\)`)
	mdRule   = regexp.MustCompile(`^\s*\|?(\s*:?-{3,}:?\s*\|)+\s*:?-*:?\s*\|?\s*$`)
)

// plain strips the markdown that only adds noise in a terminal column.
func plain(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if mdRule.MatchString(l) {
			continue
		}
		l = mdLink.ReplaceAllString(l, "$1")
		l = mdHead.ReplaceAllString(l, "")
		l = mdBullet.ReplaceAllString(l, "$1• ")
		out = append(out, mdBold.ReplaceAllString(l, ""))
	}
	return strings.Join(out, "\n")
}

func wrap(text string, w, maxLines int) []string {
	if w <= 0 {
		return nil
	}
	var out []string
	for _, para := range strings.Split(text, "\n") {
		para = strings.TrimRight(para, " ")
		if strings.TrimSpace(para) == "" {
			continue
		}
		for _, l := range strings.Split(lipgloss.NewStyle().Width(w).Render(para), "\n") {
			if len(out) == maxLines {
				out[maxLines-1] = ansi.Truncate(out[maxLines-1], w-1, "") + "…"
				return out
			}
			out = append(out, strings.TrimRight(l, " "))
		}
	}
	return out
}

func shortPath(p string) string {
	if home := os.Getenv("HOME"); strings.HasPrefix(p, home) {
		return "~" + p[len(home):]
	}
	return p
}

// todoWindow lists the tasks of the active phase around the current one.
func todoWindow(s *Session, limit int) []Task {
	for _, ph := range s.Phases {
		for i, t := range ph.Tasks {
			if t.Status == "in_progress" || t.Status == "pending" {
				start := max(min(i-1, len(ph.Tasks)-limit), 0)
				return ph.Tasks[start:min(start+limit, len(ph.Tasks))]
			}
		}
	}
	return nil
}

// screenMinRows is the least the screen preview keeps when the sections above it are long.
const screenMinRows = 8

// sectionLimits caps the session sections above the screen preview; todos < 0 drops PROGRESS.
type sectionLimits struct{ session, request, todos, reply, files int }

// fullSections is what the sections show when there is room: every SESSION line, the rest capped.
var fullSections = sectionLimits{session: math.MaxInt, request: 3, todos: 5, reply: 6, files: 8}

// sectionTrims shrink the sections in turn, least useful first, until the screen fits under them.
// The agent's reply keeps a line to the end: it is what the screen alone doesn't say.
var sectionTrims = []func(*sectionLimits){
	func(l *sectionLimits) { l.files = 3 },
	func(l *sectionLimits) { l.reply = 3 },
	func(l *sectionLimits) { l.todos = 2 },
	func(l *sectionLimits) { l.files = 0 },
	func(l *sectionLimits) { l.todos = 0 },
	func(l *sectionLimits) { l.session = 1 },
	func(l *sectionLimits) { l.request = 1 },
	func(l *sectionLimits) { l.todos = -1 },
	func(l *sectionLimits) { l.reply = 1 },
}

func (m *model) detailLines(w, h int) []string {
	m.screenRows = 0
	p := m.selected()
	if p == nil {
		return nil
	}
	now := time.Now()
	inner := w - 2
	var out []string
	add := func(s string) { out = append(out, s) }
	section := func(name string) {
		add("")
		add(sectionStyle.Render(name))
	}
	text := func(s string, maxLines int, style lipgloss.Style) {
		for _, l := range wrap(s, inner, maxLines) {
			add("  " + style.Render(l))
		}
	}

	tag, title := splitTask(p)
	color := groupOf(p).color
	if tag != "" {
		add(lipgloss.NewStyle().Foreground(color).Bold(true).Render(tag) + "  " + titleStyle.Render(title))
	} else {
		add(titleStyle.Render(title))
	}
	meta := []string{p.Target, shortPath(p.Path)}
	if a := age(p, now); a != "" {
		meta = append([]string{a}, meta...)
	}
	if s := p.Sess; s != nil && s.Cost > 0 {
		meta = append(meta, fmt.Sprintf("$%.2f", s.Cost))
	} else if s != nil && s.Tokens > 0 {
		meta = append(meta, tokens(s.Tokens)+" tok")
	}
	if !p.Snoozed.IsZero() {
		meta = append(meta, "snoozed until "+p.Snoozed.Local().Format("15:04"))
	}
	add(statusBadge(p.Status) + "  " + dimStyle.Render(strings.Join(meta, " · ")))
	warn := lipgloss.NewStyle().Foreground(statusColor[StNeed])
	if l := reposLine(p); l != "" {
		add(dimStyle.Render(ansi.Truncate(l, w, "…")))
	}
	if g := p.Git; g != nil {
		for _, l := range gitLines(g, now) {
			add(ansi.Truncate(l, w, "…"))
		}
	}
	for _, o := range p.Overlap {
		add(warn.Render(ansi.Truncate(overlapText(o, p.Path), w, "…")))
	}
	if showUnsaved(p) {
		add(warn.Render(ansi.Truncate("↑ "+unsavedText(p.Git), w, "…")))
	}
	if l := m.reviews[reviewKey(p)]; l != nil && len(l.Rounds) > 0 {
		add(dimStyle.Render(ansi.Truncate(reviewLine(l, now), w, "…")))
	}
	if n := len(m.drafts(reviewKey(p))); n > 0 {
		add(lipgloss.NewStyle().Foreground(cAccent).Render(ansi.Truncate("● "+countWord(n, "comment")+" not sent yet: r sends them", w, "…")))
	}
	if l := m.sentLine(reviewKey(p), now); l != "" {
		add(ansi.Truncate(l, w, "…"))
	}
	if p.Reason != "" {
		text(plain(p.Reason), 2, lipgloss.NewStyle().Foreground(statusColor[p.Status]))
	}
	composing := m.mode == modeReply && m.reply.kind == replyText
	header := len(out)
	if composing {
		m.fitComposer(w, h-header-m.composerChrome())
	}
	if m.diff.id == p.ID && !composing {
		if m.mode == modeComment {
			ed := m.noteEditor(w)
			return append(append(out, m.diffBox(p, w, h-len(out)-len(ed))...), ed...)
		}
		return append(out, m.diffBox(p, w, h-len(out))...)
	}
	if m.files.id == p.ID && !composing {
		return append(out, m.filesBox(p, w, h-len(out))...)
	}
	if m.screenFull && !composing {
		return append(out, m.screenBox(p, w, h-len(out))...)
	}

	sections := func(lim sectionLimits) {
		s := p.Sess
		if s == nil {
			return
		}
		if lines := sessionLines(s, now); len(lines) > 0 {
			section("SESSION")
			for _, l := range lines[:min(len(lines), lim.session)] {
				add("  " + ansi.Truncate(l, inner, "…"))
			}
		}
		if s.Goal != "" {
			section("REQUEST")
			text(plain(s.Goal), lim.request, lipgloss.NewStyle().Foreground(cFg))
		}
		if done, total, phase, _ := s.Progress(); total > 0 && lim.todos >= 0 {
			section("PROGRESS")
			bar := miniBar(done, total, min(24, inner/3))
			label := fmt.Sprintf(" %d/%d", done, total)
			if phase != "" {
				label += " · " + phase
			}
			add("  " + bar + titleStyle.Render(label))
			for _, t := range todoWindow(s, lim.todos) {
				switch t.Status {
				case "completed":
					add("  " + lipgloss.NewStyle().Foreground(statusColor[StWorking]).Render("✓ ") + dimStyle.Render(ansi.Truncate(t.Content, inner-2, "…")))
				case "in_progress":
					add("  " + lipgloss.NewStyle().Foreground(statusColor[StNeed]).Bold(true).Render("▶ "+ansi.Truncate(t.Content, inner-2, "…")))
				case "abandoned", "dropped", "cancelled":
				default:
					add("  " + dimStyle.Render("○ ") + ansi.Truncate(t.Content, inner-2, "…"))
				}
			}
		}
		if s.Action != "" {
			name := "LAST STEP"
			if len(s.Pending) > 0 {
				name = "NOW"
			}
			section(name)
			text(s.Action+dimStyle.Render(" · "+ago(now.Sub(s.ActionAt))+" ago"), 2, lipgloss.NewStyle())
		}
		if !s.JobsAt.Before(s.GoalAt) {
			var running []string
			for _, j := range s.Jobs {
				if j.Status == "running" {
					running = append(running, "⠋ "+firstNonEmpty(j.Label, j.ID)+dimStyle.Render(" — "+firstNonEmpty(j.Stage, j.Type)))
				}
			}
			if len(running) > 0 {
				section(fmt.Sprintf("BACKGROUND  %d", len(running)))
				for _, r := range running[:min(len(running), 3)] {
					add("  " + ansi.Truncate(r, inner, "…"))
				}
			}
		}
		if rv := m.reply.review; composing && rv != nil && rv.round.File != "" {
			// The composer only points to the file; show what it holds.
			section("REVIEW  " + shortPath(rv.round.File))
			text(rv.text, max(h-len(out)-m.ta.Height()-6, 6), lipgloss.NewStyle())
		} else if s.LastText != "" && !s.LastTextAt.Before(s.GoalAt) {
			section("AGENT REPLY")
			// While composing, the agent's message is what you answer: give it the space.
			limit := lim.reply
			if composing {
				limit = max(h-len(out)-m.ta.Height()-6, 6)
			}
			text(plain(s.LastText), limit, lipgloss.NewStyle())
		}
		if len(s.Files) > 0 && lim.files > 0 && !composing {
			section(fmt.Sprintf("FILES  %d", len(s.Files)))
			for _, f := range filesList(s.Files, p.Path, lim.files) {
				add("  " + dimStyle.Render(ansi.Truncate(f, inner, "…")))
			}
		}
	}
	sections(fullSections)
	if composing {
		// The sections above give way so the composer is never cut off at the bottom.
		c := m.composer(w)
		return append(out[:min(len(out), max(h-len(c), header))], c...)
	}
	if m.preview.id != p.ID {
		return out
	}

	// The screen keeps its rows: the sections give way instead of pushing it off the pane.
	budget := h - 3 - min(max(screenMinRows, h/3), len(m.preview.lines))
	lim := fullSections
	for _, trim := range sectionTrims {
		if len(out) <= budget {
			break
		}
		trim(&lim)
		out = out[:header]
		sections(lim)
	}
	out = out[:min(len(out), max(budget, header))]
	return append(out, m.screenBox(p, w, h-len(out))...)
}

// screenBox shows the end of the pane's screen, or m.scroll lines further back, in h rows.
func (m *model) screenBox(p *Pane, w, h int) []string {
	room := h - 3 // the blank line and the box borders
	if room < 3 || m.preview.id != p.ID {
		return nil
	}
	m.screenRows = room
	lines := m.preview.lines
	end := max(len(lines)-m.scroll, min(room, len(lines)))
	lines = lines[max(end-room, 0):end]
	boxTitle := "screen " + p.Target
	if m.scroll > 0 {
		boxTitle += fmt.Sprintf("  ↑ %d lines back", m.scroll)
	}
	if m.mode == modeReply {
		boxTitle = map[replyKind]string{replyApproval: "approval in " + p.Target, replyForm: "question in " + p.Target}[m.reply.kind]
	}
	return append([]string{""}, box(boxTitle, lines, w)...)
}

// diffBox shows the selected pane's diff where the screen preview usually is.
func (m *model) diffBox(p *Pane, w, h int) []string {
	room := h - 3 // the blank line and the box borders
	if room < 1 {
		return nil
	}
	base := shortRev(diffBase(p.Git))
	title := "diff " + p.Target + " vs " + base
	if p.Git != nil && p.Git.SessionBase != "" {
		title = "diff " + p.Target + " since the session started (" + base + ")"
	}
	if m.diff.msg {
		m.layoutMessage(w - 6) // the box borders and the cursor's gutter
		title = "message " + p.Target
	}
	if m.diff.path != "" {
		title = "diff " + p.Target + " · " + m.diff.path
		if fv := m.files; fv.id == p.ID && fv.cur < len(fv.list) {
			f := fv.list[fv.cur]
			verb := "diff"
			if f.State == stateOutside || f.State == stateIgnored {
				verb = "file"
			}
			title = fmt.Sprintf("%s %s · %d/%d · %s", verb, p.Target, fv.cur+1, len(fv.list), m.diff.path)
		}
	}
	lines := m.diff.lines
	if lines == nil {
		lines = []string{dimStyle.Render("running git diff…")}
	}
	m.diffTop = min(m.diffTop, max(len(lines)-room, 0))
	if !m.commentable() {
		end := min(m.diffTop+room, len(lines))
		if len(lines) > room {
			title += fmt.Sprintf("  %d–%d of %d", m.diffTop+1, end, len(lines))
		}
		return append([]string{""}, box(title, lines[m.diffTop:end], w)...)
	}
	rows, end := m.cursorRows(p, lines, room, w-4)
	if n := len(m.drafts(reviewKey(p))); n > 0 {
		title += " · ● " + countWord(n, "comment")
	}
	if len(lines) > room {
		title += fmt.Sprintf("  %d–%d of %d", m.diffTop+1, end, len(lines))
	}
	return append([]string{""}, box(title, rows, w)...)
}

// noteLines is a comment under its line: its first row marked by kind, at most four rows.
func noteLines(n noteRow, w int) []string {
	mark, st := noteMark(n.kind)
	if n.kind == noteDraft {
		mark = "└"
	}
	text := strings.Split(n.text, "\n")
	if len(text) > 4 {
		text = append(text[:3], "…")
	}
	out := make([]string, len(text))
	for i, t := range text {
		lead := "      "
		if i == 0 {
			lead = "    " + mark + " "
		}
		out[i] = st.Render(ansi.Truncate(lead+t, w, "…"))
	}
	return out
}

// cursorRows lays out a file's diff with its line cursor in view, a marked range, and each
// comment under its last line; end is the row after the last one shown.
func (m *model) cursorRows(p *Pane, lines []string, room, w int) (rows []string, end int) {
	notes := map[int][]string{}
	byRow := m.fileNotes
	if m.diff.msg {
		byRow = m.msgNotes
	}
	for i, ns := range byRow(p) {
		for _, n := range ns {
			notes[i] = append(notes[i], noteLines(n, w)...)
		}
	}
	height := func(i int) int { return 1 + len(notes[i]) }
	lo, hi := m.selection()
	cur := min(m.diffCur, len(lines)-1)
	m.diffTop = min(m.diffTop, cur)
	used := 0
	for i := m.diffTop; i <= cur; i++ {
		used += height(i)
	}
	for used > room && m.diffTop < cur {
		used -= height(m.diffTop)
		m.diffTop++
	}
	mark := lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	end = m.diffTop
	for i := m.diffTop; i < len(lines) && len(rows) < room; i++ {
		gutter := "  "
		switch {
		case i == cur:
			gutter = mark.Render("▶ ")
		case m.marking && i >= lo && i <= hi:
			gutter = mark.Render("┃ ")
		case notes[i] != nil:
			gutter = mark.Render("● ")
		}
		rows = append(rows, gutter+lines[i])
		for _, l := range notes[i] {
			if len(rows) < room {
				rows = append(rows, l)
			}
		}
		end = i + 1
	}
	return rows, end
}

// sendLabel is what r does in the session's files or message: send its comments, or reply.
func (m *model) sendLabel(id string) string {
	if p := m.pane(id); p != nil {
		if n := len(m.drafts(reviewKey(p))); n > 0 {
			return "send " + countWord(n, "comment")
		}
	}
	return "reply"
}

// noteEditor is the box a comment is written in, under the diff, as tall as its text.
func (m *model) noteEditor(w int) []string {
	m.cta.SetWidth(w - 4)
	m.cta.SetHeight(min(max(m.cta.LineCount(), 2), 6))
	title := "comment on " + m.noteFor.loc()
	if m.noteFor.Old {
		title += " (removed)"
	}
	return append([]string{""}, box(title, strings.Split(m.cta.View(), "\n"), w)...)
}

// sentLine sums up the session's sent comments: how many the agent changed and how many not.
func (m *model) sentLine(key string, now time.Time) string {
	changed, open, unknown, at := m.sentSummary(key)
	if at.IsZero() {
		return ""
	}
	parts := []string{dimStyle.Render("comments sent " + ago(now.Sub(at)) + " ago:")}
	for _, c := range [][2]int{{noteChanged, changed}, {noteOpen, open}, {noteSent, unknown}} {
		if c[1] == 0 {
			continue
		}
		mark, st := noteMark(c[0])
		word := map[int]string{noteChanged: "changed", noteOpen: "not changed yet", noteSent: "not checked"}[c[0]]
		parts = append(parts, st.Render(fmt.Sprintf("%s %d %s", mark, c[1], word)))
	}
	return strings.Join(parts, " ")
}

// ── session details ─────────────────────────────────────────────────────────

// ctxPercent is how full the context window is, or -1 when its size or the window is unknown.
func ctxPercent(s *Session) int {
	if s == nil || s.Context <= 0 {
		return -1
	}
	win := s.ContextWindow()
	if win <= 0 {
		return -1
	}
	return int(s.Context * 100 / win)
}

// ctxColor warns from 80% and alarms from 90%, where agents start to compact.
func ctxColor(pct int) lipgloss.Color {
	switch {
	case pct >= 90:
		return statusColor[StStuck]
	case pct >= 80:
		return statusColor[StNeed]
	}
	return statusColor[StWorking]
}

// contextText is "ctx 142k/200k 71%", or "ctx 142k" when the window is unknown.
func contextText(s *Session) string {
	if s.Context <= 0 {
		return ""
	}
	pct := ctxPercent(s)
	if pct < 0 {
		return "ctx " + tokens(s.Context)
	}
	return fmt.Sprintf("ctx %s/%s %d%%", tokens(s.Context), tokens(s.ContextWindow()), pct)
}

func ctxBar(pct, w int) string {
	n := min(pct, 100) * w / 100
	return lipgloss.NewStyle().Foreground(ctxColor(pct)).Render(strings.Repeat("▰", n)) +
		dimStyle.Render(strings.Repeat("▱", w-n))
}

// cacheHit is the share of prompt tokens served from cache in percent, -1 without prompts.
func cacheHit(u Usage) int {
	all := u.Input + u.CacheRead + u.CacheWrite
	if all <= 0 {
		return -1
	}
	return int(u.CacheRead * 100 / all)
}

// usageText is "in 1.2M · out 84k · cache 9.8M (89% hit) · think 12k".
func usageText(u Usage) string {
	var parts []string
	if u.Input > 0 {
		parts = append(parts, "in "+tokens(u.Input))
	}
	if u.Output > 0 {
		parts = append(parts, "out "+tokens(u.Output))
	}
	if u.CacheRead+u.CacheWrite > 0 {
		parts = append(parts, fmt.Sprintf("cache %s (%d%% hit)", tokens(u.CacheRead), cacheHit(u)))
	}
	if u.Reasoning > 0 {
		parts = append(parts, "think "+tokens(u.Reasoning))
	}
	return strings.Join(parts, " · ")
}

// limitsText is "5h 63% resets 15:40 · week 21% resets Mon 09:00".
func limitsText(ls []Limit, now time.Time) string {
	var parts []string
	for _, l := range ls {
		pct := fmt.Sprintf("%s %.0f%%", l.Name, l.Used)
		if l.Used >= 80 {
			pct = lipgloss.NewStyle().Foreground(ctxColor(int(l.Used))).Render(pct)
		}
		if !l.Resets.IsZero() {
			pct += dimStyle.Render(" resets " + resetText(l.Resets, now))
		}
		parts = append(parts, pct)
	}
	return strings.Join(parts, dimStyle.Render(" · "))
}

func resetText(t, now time.Time) string {
	if t.Sub(now) < 24*time.Hour {
		return t.Local().Format("15:04")
	}
	return t.Local().Format("Mon 15:04")
}

// tempoText is "1h40m · 12 turns · $2.10/h · waited 1h12m".
func tempoText(s *Session, now time.Time) string {
	var parts []string
	var d time.Duration
	if !s.Started.IsZero() {
		d = now.Sub(s.Started)
		parts = append(parts, span(d))
	}
	if s.Turns > 0 {
		parts = append(parts, plural(s.Turns, "turn"))
	}
	if s.Cost > 0 && d >= time.Minute {
		parts = append(parts, fmt.Sprintf("$%.2f/h", s.Cost/d.Hours()))
	}
	if s.Waited >= time.Minute {
		parts = append(parts, "waited "+span(s.Waited))
	}
	return strings.Join(parts, " · ")
}

// span is a duration to the minute: "45s", "14m", "1h12m", "3d".
func span(d time.Duration) string {
	switch {
	case d < time.Hour:
		return ago(d)
	case d < 48*time.Hour:
		if m := int(d.Minutes()) % 60; m > 0 {
			return fmt.Sprintf("%dh%dm", int(d.Hours()), m)
		}
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return ago(d)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// sessionLines is the SESSION block: model and context, tokens, rate limits, tempo.
func sessionLines(s *Session, now time.Time) []string {
	sep := dimStyle.Render(" · ")
	var head []string
	if s.Model != "" {
		head = append(head, titleStyle.Render(s.Model))
	}
	if c := contextText(s); c != "" {
		if pct := ctxPercent(s); pct >= 0 {
			style := dimStyle
			if pct >= 80 {
				style = lipgloss.NewStyle().Foreground(ctxColor(pct)).Bold(true)
			}
			c = style.Render(c) + " " + ctxBar(pct, 10)
		} else {
			c = dimStyle.Render(c)
		}
		head = append(head, c)
	}
	if s.Compactions > 0 {
		c := fmt.Sprintf("compacted %d×", s.Compactions)
		if !s.CompactedAt.IsZero() {
			c += " · " + ago(now.Sub(s.CompactedAt)) + " ago"
		}
		head = append(head, dimStyle.Render(c))
	}
	var out []string
	if len(head) > 0 {
		out = append(out, strings.Join(head, sep))
	}
	if u := usageText(s.Usage); u != "" {
		out = append(out, dimStyle.Render(u))
	}
	if l := limitsText(s.Limits, now); l != "" {
		out = append(out, l)
	}
	if t := tempoText(s, now); t != "" {
		out = append(out, dimStyle.Render(t))
	}
	if len(s.Unknown) > 0 {
		t := "unrecognized records: " + unknownTypes(s, maxUnknown)
		if s.Version != "" {
			t += " · version " + s.Version
		}
		out = append(out, lipgloss.NewStyle().Foreground(statusColor[StUnknown]).Render(t))
	}
	return out
}

// relPath shows a file relative to the pane's directory when it lies inside it.
func relPath(f, base string) string {
	sf := shortPath(filepath.Clean(f))
	if base == "" {
		return sf
	}
	sb := strings.TrimSuffix(shortPath(filepath.Clean(base)), "/")
	if r, ok := strings.CutPrefix(sf, sb+"/"); ok {
		return r
	}
	return sf
}

// filesList is the newest limit edited files, newest first, then "+N more".
func filesList(files []string, base string, limit int) []string {
	var out []string
	for i := len(files) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, relPath(files[i], base))
	}
	if n := len(files) - limit; n > 0 {
		out = append(out, fmt.Sprintf("+%d more", n))
	}
	return out
}

// overlapText is "⚠ also edited in work:3.1: api/auth.go, +2".
func overlapText(o Overlap, base string) string {
	s := "⚠ also edited in " + o.Target
	if len(o.Files) > 0 {
		s += ": " + relPath(o.Files[0], base)
	}
	if len(o.Files) > 1 {
		s += fmt.Sprintf(", +%d", len(o.Files)-1)
	}
	return s
}

// showUnsaved flags finished work that is not pushed yet.
func showUnsaved(p *Pane) bool {
	return cfg.Git.Unpushed != "off" && (p.Status == StDone || p.Status == StTurn) && p.Git.Unsaved()
}

// unsavedText is "3 files uncommitted · 2 commits not pushed".
func unsavedText(g *GitInfo) string {
	var parts []string
	if g.Dirty > 0 {
		parts = append(parts, plural(g.Dirty, "file")+" uncommitted")
	}
	switch {
	case g.Ahead > 0:
		parts = append(parts, plural(g.Ahead, "commit")+" not pushed")
	case g.Upstream == "" && g.Commits > 0:
		parts = append(parts, plural(g.Commits, "commit")+" not pushed, no upstream")
	}
	return strings.Join(parts, " · ")
}

func tokens(n int64) string {
	switch {
	case n >= 999_950_000: // so 999.96M reads 1.0B, not 1000.0M
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprint(n)
}

// gitLines are "⎇ branch (worktree) · ↑2 ↓1 · 3 changed · +3 commits · +412 −88 · behind
// origin/main by 14" and, with a PR, "PR #12 open · checks ✗ e2e · approved · 2 comments".
func gitLines(g *GitInfo, now time.Time) []string {
	sep := dimStyle.Render(" · ")
	head := "⎇ " + g.Branch
	if g.Worktree {
		head += " (worktree)"
	}
	parts := []string{dimStyle.Render(head)}
	var sync []string
	if g.Ahead > 0 {
		sync = append(sync, fmt.Sprintf("↑%d", g.Ahead))
	}
	if g.Behind > 0 {
		sync = append(sync, fmt.Sprintf("↓%d", g.Behind))
	}
	if len(sync) > 0 {
		parts = append(parts, dimStyle.Render(strings.Join(sync, " ")))
	}
	if g.Dirty > 0 {
		parts = append(parts, dimStyle.Render(fmt.Sprintf("%d changed", g.Dirty)))
	}
	if g.Commits > 0 {
		parts = append(parts, dimStyle.Render("+"+plural(g.Commits, "commit")))
	}
	if g.Added+g.Deleted > 0 {
		parts = append(parts, lipgloss.NewStyle().Foreground(statusColor[StWorking]).Render(fmt.Sprintf("+%d", g.Added))+" "+
			lipgloss.NewStyle().Foreground(statusColor[StStuck]).Render(fmt.Sprintf("−%d", g.Deleted)))
	}
	if g.Base != "" && g.BaseBehind >= 10 {
		parts = append(parts, lipgloss.NewStyle().Foreground(statusColor[StNeed]).Render(fmt.Sprintf("behind %s by %d", g.Base, g.BaseBehind)))
	}
	lines := []string{strings.Join(parts, sep)}
	pr := g.PR
	if pr == nil {
		return lines
	}
	line := dimStyle.Render(fmt.Sprintf("PR #%d %s", pr.Number, strings.ToLower(pr.State)))
	if pr.Checks != "" {
		line += sep + dimStyle.Render("checks ") + prMark(g)
		if len(pr.Failing) > 0 {
			line += " " + lipgloss.NewStyle().Foreground(statusColor[StStuck]).Render(strings.Join(pr.Failing, ", "))
		}
	}
	if pr.Review != "" {
		line += sep + dimStyle.Render(strings.ToLower(strings.ReplaceAll(pr.Review, "_", " ")))
	}
	if pr.Comments > 0 {
		c := plural(pr.Comments, "comment")
		if !pr.CommentAt.IsZero() {
			c += " · latest " + ago(now.Sub(pr.CommentAt)) + " ago"
		}
		line += sep + dimStyle.Render(c)
	}
	return append(lines, line)
}

// reviewLine is "review: round 2 · 5 comments sent 14m ago".
func reviewLine(l *reviewLog, now time.Time) string {
	last := l.Rounds[len(l.Rounds)-1]
	s := fmt.Sprintf("review: round %d · %s sent %s ago", len(l.Rounds), plural(last.Comments, "comment"), ago(now.Sub(last.At)))
	if last.Repo != "" {
		s += " · " + filepath.Base(last.Repo)
	}
	return s
}

// reposLine names where the git line below comes from when that is not the pane path:
// the repositories a session edited from outside them, newest first.
func reposLine(p *Pane) string {
	if len(p.Repos) == 0 || (len(p.Repos) == 1 && p.Git != nil && within(p.Path, p.Git.Root)) {
		return ""
	}
	parts := make([]string, len(p.Repos))
	for i, g := range p.Repos {
		parts[i] = fmt.Sprintf("%s %d", filepath.Base(g.Root), g.Files)
	}
	if len(parts) == 1 {
		return "repo: " + shortPath(p.Repos[0].Root)
	}
	return "repos: " + strings.Join(parts, " · ")
}

// repoPickLines lists the repositories the session edited, newest edit first, in place of
// the details.
func (m *model) repoPickLines(w int) []string {
	out := []string{sectionStyle.Render("REVIEW WHICH REPOSITORY?"), dimStyle.Render("the session edited files in several; newest edit first"), ""}
	nameW := 0
	for _, g := range m.review.repos {
		nameW = max(nameW, ansi.StringWidth(filepath.Base(g.Root)))
	}
	nameW = min(nameW, w/2)
	for i, g := range m.review.repos {
		var info []string
		if g.Branch != "" {
			info = append(info, "⎇ "+g.Branch)
		}
		if g.Files > 0 {
			info = append(info, plural(g.Files, "file"))
		}
		name := padCells(ansi.Truncate(filepath.Base(g.Root), nameW, "…"), nameW)
		mark := "  "
		if i == m.review.cur {
			mark, name = sectionStyle.Render("▶ "), titleStyle.Render(name)
		}
		out = append(out, fmt.Sprintf("%s%d  %s  %s", mark, i+1, name, dimStyle.Render(strings.Join(info, " · "))))
	}
	return append(out, "", dimStyle.Render(shortPath(m.review.repos[m.review.cur].Root)))
}

// within says whether path is root or below it.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// composerChrome counts the composer's lines around the text: blank, note, borders.
func (m *model) composerChrome() int {
	if m.reply.draft || m.reply.suggestion != "" {
		return 4
	}
	return 3
}

// fitComposer sizes the composer to its wrapped text, from composerRows up to room.
func (m *model) fitComposer(w, room int) {
	m.ta.SetWidth(w - 4)
	room = max(room, composerRows)
	// Render a copy at full room to count rows as the textarea itself wraps them.
	probe := m.ta
	probe.SetHeight(room)
	rows := strings.Split(ansi.Strip(probe.View()), "\n")
	n := len(rows)
	for n > 0 && strings.TrimSpace(rows[n-1]) == "" {
		n--
	}
	m.ta.SetHeight(min(max(n, composerRows), room))
}

func (m *model) composer(w int) []string {
	out := []string{""}
	switch {
	case len(m.reply.many) > 0:
		out = append(out, dimStyle.Render("goes to every marked session; ones with a dialog open or a typed draft are skipped"))
	case m.reply.draft:
		out = append(out, dimStyle.Render("the pane had a draft; it is loaded here and gets replaced on send"))
	case m.reply.suggestion != "":
		out = append(out, dimStyle.Render(m.reply.adapter.Name()+" suggests: ")+ansi.Truncate(m.reply.suggestion, w-20, "…")+dimStyle.Render("  (tab)"))
	}
	return append(out, box("reply → "+m.reply.target, strings.Split(m.ta.View(), "\n"), w)...)
}

var helpRows = [][2]string{
	{"↑↓ j k, wheel", "move selection"},
	{"enter, click", "open the pane (click the selected row)"},
	{"r", "reply: write to the agent, approve, or open its question"},
	{"space", "mark sessions; r then sends one reply to all marked (esc clears)"},
	{"d", "diff of the session's changes in the preview (d or esc closes)"},
	{"s", "the screen preview over the whole detail pane (s or esc goes back)"},
	{"e", "the session's files: ↑↓ choose, enter opens one (↑↓ pick a line, ←→ next file), R opens it in tuicr"},
	{"c", "the agent's plan and last reply, to comment on line by line like a file"},
	{"c v", "in a file from e or the message: c comments on the line, v marks a range first; r sends them"},
	{"✓ ○", "a sent comment whose lines the agent changed, or not yet"},
	{"R", "review the session's changes in tuicr; comments go to the composer"},
	{"n", "jump to the next session waiting on you"},
	{"a", "mark seen: quiet a waiting session until it changes"},
	{"z", "snooze a session for a while (z again wakes it)"},
	{"/", "filter by anything: task, request, reply, path, status"},
	{"f", "search the scrollback of every pane"},
	{"ctrl+u ctrl+d", "scroll the screen preview by half its height, or the diff (or wheel)"},
	{"tab", "show or hide plain shell panes"},
	{"q esc", "quit"},
	{"", ""},
	{"in reply", "enter send · alt+enter new line · tab insert suggestion"},
	{"", "ctrl+o open pane · esc cancel"},
}

func helpLines(w int) []string {
	lines := []string{sectionStyle.Render("KEYS"), ""}
	for _, r := range helpRows {
		lines = append(lines, "  "+keyStyle.Render(padCells(r[0], 15))+"  "+ansi.Truncate(r[1], w-21, "…"))
	}
	return append(lines, "", dimStyle.Render("  any key closes this help"))
}

func box(title string, lines []string, w int) []string {
	border := dimStyle
	top := border.Render("╭─ ") + sectionStyle.Render(title) + border.Render(" "+strings.Repeat("─", max(w-ansi.StringWidth(title)-5, 0))+"╮")
	out := []string{top}
	for _, l := range lines {
		out = append(out, border.Render("│ ")+fit(l, w-4)+border.Render(" │"))
	}
	return append(out, border.Render("╰"+strings.Repeat("─", max(w-2, 0))+"╯"))
}

// ── search results ──────────────────────────────────────────────────────────

func (m *model) resultLines(w, h int) []string {
	m.htop = scrollTop(m.htop, m.hcur, h)
	tw := 0
	for _, ht := range m.hits {
		tw = max(tw, ansi.StringWidth(ht.pane.Target))
	}
	var out []string
	for i := m.htop; i < len(m.hits) && len(out) < h; i++ {
		ht := m.hits[i]
		text := strings.TrimSpace(ht.text)
		if i == m.hcur {
			bar := lipgloss.NewStyle().Foreground(cAccent).Background(cSel).Render("▌")
			out = append(out, bar+lipgloss.NewStyle().Background(cSel).Foreground(cFg).Bold(true).
				Render(padCells(" "+padCells(ht.pane.Target, tw)+"  "+ansi.Truncate(text, w-tw-5, "…"), w-1)))
			continue
		}
		out = append(out, "  "+dimStyle.Render(padCells(ht.pane.Target, tw))+"  "+text)
	}
	return out
}

func scrollTop(top, cur, h int) int {
	if cur < top {
		return cur
	}
	if cur >= top+h {
		return cur - h + 1
	}
	return top
}

func (m *model) contextLines(w, h int) []string {
	if m.hcur >= len(m.hits) {
		return nil
	}
	ht := m.hits[m.hcur]
	tag, title := splitTask(&ht.pane)
	out := []string{
		lipgloss.NewStyle().Foreground(cAccent).Bold(true).Render(tag) + "  " + titleStyle.Render(title),
		dimStyle.Render(ht.pane.Target + " · " + shortPath(ht.pane.Path)),
		"",
	}
	lines := m.texts[ht.pane.ID]
	room := h - len(out) - 2
	start := max(min(ht.line-room/2, len(lines)-room), 0)
	var ctx []string
	for i := start; i < len(lines) && len(ctx) < room; i++ {
		if i == ht.line {
			ctx = append(ctx, hitStyle.Render(padCells(lines[i], w-4)))
		} else {
			ctx = append(ctx, lines[i])
		}
	}
	return append(out, box("match", ctx, w)...)
}
