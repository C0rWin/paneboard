package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type broadcastFake struct {
	*demoBackend
	drafts map[string]string
	sent   []string
	logged []string
}

func (f *broadcastFake) input(_ Adapter, id string) (string, bool) { return f.drafts[id], false }

func (f *broadcastFake) send(a Adapter, id, text string) error {
	f.sent = append(f.sent, id+"="+text)
	return f.demoBackend.send(a, id, text)
}

func (f *broadcastFake) record(a action) error {
	f.logged = append(f.logged, a.Pane)
	return nil
}

func TestReplyToMarked(t *testing.T) {
	f := &broadcastFake{demoBackend: newDemo(time.Now()), drafts: map[string]string{"%7": "half-typed"}}
	m := &model{agentsOnly: true, be: f, ta: newComposer()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	press := func(k tea.KeyMsg) tea.Cmd { _, cmd := m.Update(k); return cmd }
	space := tea.KeyMsg{Type: tea.KeySpace}
	mark := func(id string) {
		m.selID = id
		m.refreshView()
		press(space)
	}

	mark("%5")
	mark("%5")
	if len(m.marked) != 0 {
		t.Fatalf("space twice should unmark, marked %v", m.marked)
	}
	// %3 waits on an approval dialog, %7 has a half-typed draft in its pane.
	for _, id := range []string{"%5", "%6", "%3", "%7"} {
		mark(id)
	}
	press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if m.mode != modeReply || len(m.reply.many) != 4 {
		t.Fatalf("r with marks should open one composer for 4 sessions, mode %v many %v", m.mode, m.reply.many)
	}
	m.ta.SetValue("commit and stop")
	press(tea.KeyMsg{Type: tea.KeyEnter})

	slices.Sort(f.sent)
	if want := []string{"%5=commit and stop", "%6=commit and stop"}; !slices.Equal(f.sent, want) {
		t.Errorf("sent %v, want %v", f.sent, want)
	}
	slices.Sort(f.logged)
	if !slices.Equal(f.logged, []string{"%5", "%6"}) {
		t.Errorf("action log has %v, want only the panes it reached", f.logged)
	}
	if len(m.marked) != 2 || !m.marked["%3"] || !m.marked["%7"] {
		t.Errorf("skipped panes should stay marked for another try, marked %v", m.marked)
	}
	if !strings.Contains(m.note, "dialog open") || !strings.Contains(m.note, "has a draft") {
		t.Errorf("note should say why panes were skipped: %q", m.note)
	}

	if cmd := press(tea.KeyMsg{Type: tea.KeyEsc}); cmd != nil || len(m.marked) != 0 {
		t.Errorf("esc should clear the marks without quitting, marked %v", m.marked)
	}
}
