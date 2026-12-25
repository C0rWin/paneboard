package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Parts of the agent's message a comment can be on.
const (
	msgPlan  = "plan"
	msgReply = "reply"
)

// msgView is the agent's plan and last reply as they were when c opened them, so comments
// quote what you read even after the agent moves on.
type msgView struct {
	plan  []Phase
	reply string
	width int // the reply is wrapped to it; 0 until first shown
}

// openMessage shows the selected agent's plan and last reply over the detail pane, with a line
// cursor to comment on them as on a file.
func (m *model) openMessage() {
	p := m.selected()
	if p == nil || p.Sess == nil {
		m.note = "not an agent session"
		return
	}
	s := p.Sess
	v := msgView{plan: s.Phases}
	if s.LastText != "" && !s.LastTextAt.Before(s.GoalAt) {
		v.reply = plain(s.LastText)
	}
	if v.reply == "" && planSteps(v.plan) == 0 {
		m.note = "nothing to comment on yet: no plan and no reply to your last request"
		return
	}
	m.msg, m.files, m.screenFull = v, filesView{}, false
	m.diff, m.diffTop, m.diffCur, m.marking = diffMsg{id: p.ID, msg: true}, 0, 0, false
	m.layoutMessage(m.w - listWidth(m.w) - 9) // as diffBox will: the list, its separator, the box
}

// updateMessage handles the keys that move and comment in the open message.
func (m *model) updateMessage(k string) (bool, tea.Cmd) {
	page := max(m.h/2, 1)
	moves := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -page, "pgdown": page,
		"home": -len(m.diff.refs), "g": -len(m.diff.refs), "end": len(m.diff.refs), "G": len(m.diff.refs)}
	if d, ok := moves[k]; ok {
		if len(m.diff.refs) > 0 {
			m.moveCursor(d)
		}
		return true, nil
	}
	switch k {
	case "v":
		m.marking, m.diffMark = !m.marking, m.diffCur
	case "c":
		if m.commentable() {
			return true, m.startComment()
		}
	case "esc":
		if m.marking {
			m.marking = false
			break
		}
		m.diff = diffMsg{}
	default:
		return false, nil
	}
	return true, nil
}

func planSteps(plan []Phase) int {
	n := 0
	for _, ph := range plan {
		for _, t := range ph.Tasks {
			if !dropped(t) {
				n++
			}
		}
	}
	return n
}

func dropped(t Task) bool {
	return t.Status == "abandoned" || t.Status == "dropped" || t.Status == "cancelled"
}

// layoutMessage lays the message out w columns wide: the plan's steps numbered, then the
// reply wrapped, each row a line a comment can be on.
func (m *model) layoutMessage(w int) {
	if m.msg.width == w && m.diff.lines != nil {
		return
	}
	first := m.msg.width == 0
	m.msg.width = w
	var lines []string
	var refs []lineRef
	add := func(l string, r lineRef) {
		lines, refs = append(lines, l), append(refs, r)
	}
	if planSteps(m.msg.plan) > 0 {
		add(sectionStyle.Render("PLAN"), lineRef{})
		n := 0
		for _, ph := range m.msg.plan {
			if len(m.msg.plan) > 1 && ph.Name != "" {
				add(dimStyle.Render(ph.Name), lineRef{})
			}
			for _, t := range ph.Tasks {
				if dropped(t) {
					continue
				}
				n++
				code := fmt.Sprintf("%d. %s", n, t.Content)
				add(stepMark(t.Status)+code, lineRef{Line: n, Code: code, Part: msgPlan})
			}
		}
	}
	if m.msg.reply != "" {
		if len(lines) > 0 {
			add("", lineRef{})
		}
		add(sectionStyle.Render("REPLY"), lineRef{})
		n := 0
		for _, para := range strings.Split(m.msg.reply, "\n") {
			para = strings.TrimRight(para, " ")
			if strings.TrimSpace(para) == "" {
				if refs[len(refs)-1].Line > 0 {
					add("", lineRef{})
				}
				continue
			}
			for _, l := range strings.Split(lipgloss.NewStyle().Width(max(w, 10)).Render(para), "\n") {
				n++
				l = strings.TrimRight(l, " ")
				add(l, lineRef{Line: n, Code: l, Part: msgReply})
			}
		}
	}
	m.diff.lines, m.diff.refs = lines, refs
	if first || m.diffCur >= len(refs) || refs[m.diffCur].Line == 0 {
		m.diffCur, m.diffTop, m.marking = firstRef(refs), 0, false
	}
}

func stepMark(status string) string {
	switch status {
	case "completed":
		return lipgloss.NewStyle().Foreground(statusColor[StWorking]).Render("✓ ")
	case "in_progress":
		return lipgloss.NewStyle().Foreground(statusColor[StNeed]).Bold(true).Render("▶ ")
	}
	return dimStyle.Render("○ ")
}

// msgNoteAt is a new comment on rows lo..hi of the message, quoting them; why says what is
// wrong when they are not lines of one part.
func msgNoteAt(refs []lineRef, lo, hi int) (n fileNote, why string) {
	var quote []string
	for _, r := range refs[lo : hi+1] {
		switch {
		case r.Line == 0:
			continue
		case n.Msg == "":
			n.Msg, n.Line = r.Part, r.Line
		case r.Part != n.Msg:
			return fileNote{}, "comment on the plan and on the reply separately"
		}
		n.End, quote = r.Line, append(quote, r.Code)
	}
	if n.Msg == "" {
		return n, "move to a line of the message to comment on it"
	}
	if n.End == n.Line {
		n.End = 0
	}
	n.Code = strings.Join(quote, "\n")
	return n, ""
}

// msgNotes is the message's comments by the row they sit under: the last row they quote, when
// it still reads the same.
func (m *model) msgNotes(p *Pane) map[int][]noteRow {
	rows := map[lineRef]int{}
	for i, r := range m.diff.refs {
		if r.Line > 0 {
			rows[lineRef{Line: r.Line, Part: r.Part, Code: r.Code}] = i
		}
	}
	var out map[int][]noteRow
	for _, n := range m.drafts(reviewKey(p)) {
		if n.Msg == "" {
			continue
		}
		quote := strings.Split(n.Code, "\n")
		if i, ok := rows[lineRef{Line: n.last(), Part: n.Msg, Code: quote[len(quote)-1]}]; ok {
			if out == nil {
				out = map[int][]noteRow{}
			}
			out[i] = append(out[i], noteRow{noteDraft, n.Text})
		}
	}
	return out
}
