package main

import (
	"fmt"
	"os"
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
	}{{"stuck", StStuck}, {"need", StNeed}, {"turn", StTurn}, {"working", StWorking}, {"done", StDone}}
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
	return h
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
	case modeReply:
		switch m.reply.kind {
		case replyApproval:
			return keys("y", "approve", "enter", "open pane", "esc", "back")
		case replyForm:
			return keys("enter", "open pane to answer there", "esc", "back")
		}
		k := []string{"enter", "send", "alt+enter", "new line"}
		if m.reply.suggestion != "" {
			k = append(k, "tab", "insert suggestion")
		}
		return keys(append(k, "ctrl+o", "open pane", "esc", "cancel")...)
	case modeResults:
		return keys("↑↓", fmt.Sprintf("%d matches for %q", len(m.hits), m.query), "enter", "open", "f", "new search", "esc", "back")
	}
	if m.note != "" {
		return " " + titleStyle.Render(m.note)
	}
	scope := "all panes"
	if !m.agentsOnly {
		scope = "agents only"
	}
	return keys("↑↓", "select", "enter", "open", "r", "reply", "n", "next waiting", "/", "filter", "f", "search", "a", "seen", "z", "snooze", "tab", scope, "?", "help", "q", "quit")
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
	head := "   " + lipgloss.NewStyle().Foreground(color).Render(padCells(statusIcon[p.Status], 2)) + " " + tagBadge(tag, color, 7)
	room := max(w-ansi.StringWidth(head)-ansi.StringWidth(meta)-1, 0)
	return head + padCells(ansi.Truncate(title, room, "…"), room) + " " + meta
}

// selectedRow is a card filled with the status color: title, then where it runs and what it does.
func (m *model) selectedRow(p *Pane, w int, now time.Time) []string {
	tag, title, meta := rowParts(p, now)
	color := groupOf(p).color
	plainMeta := ansi.Strip(meta)
	head := " ▶ " + padCells(statusIcon[p.Status], 2) + " " + padCells(clip(tag, 7), 7)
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

func (m *model) detailLines(w, h int) []string {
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
	if g := p.Git; g != nil {
		add(gitLine(g))
	}
	if p.Reason != "" {
		text(plain(p.Reason), 2, lipgloss.NewStyle().Foreground(statusColor[p.Status]))
	}
	composing := m.mode == modeReply && m.reply.kind == replyText

	if s := p.Sess; s != nil {
		if s.Goal != "" {
			section("REQUEST")
			text(plain(s.Goal), 3, lipgloss.NewStyle().Foreground(cFg))
		}
		if done, total, phase, _ := s.Progress(); total > 0 {
			section("PROGRESS")
			bar := miniBar(done, total, min(24, inner/3))
			label := fmt.Sprintf(" %d/%d", done, total)
			if phase != "" {
				label += " · " + phase
			}
			add("  " + bar + titleStyle.Render(label))
			for _, t := range todoWindow(s, 5) {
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
		if s.LastText != "" && !s.LastTextAt.Before(s.GoalAt) {
			section("AGENT REPLY")
			// While composing, the agent's message is what you answer: give it the space.
			limit := 6
			if composing {
				limit = max(h-len(out)-m.ta.Height()-6, 6)
			}
			text(plain(s.LastText), limit, lipgloss.NewStyle())
		}
	}
	if composing {
		return append(out, m.composer(w)...)
	}

	room := h - len(out) - 3
	if room < 3 || m.preview.id != p.ID {
		return out
	}
	add("")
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
	return append(out, box(boxTitle, lines, w)...)
}

func tokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprint(n)
}

// gitLine is "⎇ branch (worktree) · 3 changed · PR #12 open · checks ✓ · approved".
func gitLine(g *GitInfo) string {
	parts := []string{"⎇ " + g.Branch}
	if g.Worktree {
		parts[0] += " (worktree)"
	}
	if g.Dirty > 0 {
		parts = append(parts, fmt.Sprintf("%d changed", g.Dirty))
	}
	line := dimStyle.Render(strings.Join(parts, " · "))
	if pr := g.PR; pr != nil {
		line += dimStyle.Render(fmt.Sprintf(" · PR #%d %s", pr.Number, strings.ToLower(pr.State)))
		if pr.Checks != "" {
			line += dimStyle.Render(" · checks ") + prMark(g)
		}
		if pr.Review != "" {
			line += dimStyle.Render(" · " + strings.ToLower(strings.ReplaceAll(pr.Review, "_", " ")))
		}
	}
	return line
}

func (m *model) composer(w int) []string {
	m.ta.SetWidth(w - 4)
	out := []string{""}
	switch {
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
	{"n", "jump to the next session waiting on you"},
	{"a", "mark seen: quiet a waiting session until it changes"},
	{"z", "snooze a session for a while (z again wakes it)"},
	{"/", "filter by anything: task, request, reply, path, status"},
	{"f", "search the scrollback of every pane"},
	{"ctrl+u ctrl+d", "scroll the screen preview (or wheel over it)"},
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
