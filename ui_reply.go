package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
	notesKey    string   // the session whose comments from e the text carries, marked sent on send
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
	text, suggestion := m.be.input(a, p.ID)
	if suggestion {
		m.reply.suggestion, text = text, ""
	}
	m.reply.draft = text != ""
	if text = m.withNotes(p, text); text != "" {
		m.ta.SetValue(text)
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
		review, key, notesKey := r.review, r.reviewKey, r.notesKey
		m.finishReply(err, "sent to "+r.target, action{Kind: "reply", Text: text})
		if err == nil && review != nil {
			m.recordReview(key, review.round)
		}
		if err == nil && notesKey != "" {
			if err := m.markSent(notesKey); err != nil {
				m.note += " (comments: " + err.Error() + ")"
			}
			return m, tea.Batch(m.previewCmd(), m.checkNotes(notesKey))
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
	if m.diff.msg {
		m.diff = diffMsg{} // answered; the next message is another one
	}
	if err := m.be.record(a); err != nil {
		m.note += " (action log: " + err.Error() + ")"
	}
	m.nextWaiting(m.reply.id)
}
