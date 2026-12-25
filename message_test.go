package main

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestMessageComments comments on a step of the agent's plan and a line of its reply, refuses a
// range over both, and sends them quoted; once sent they are gone, with nothing to follow.
func TestMessageComments(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now()), ta: newComposer(), cta: newComposer()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	for i := range m.view {
		if m.st.Panes[m.view[i]].ID == "%2" {
			m.cur = i
		}
	}
	m.syncSel()
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	special := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	view := func() string { return ansi.Strip(m.View()) }
	comment := func(text string) {
		t.Helper()
		key("c")
		if m.mode != modeComment {
			t.Fatalf("c on a line should open the comment editor, note %q", m.note)
		}
		m.cta.Reset()
		for _, r := range text {
			key(string(r))
		}
		special(tea.KeyEnter)
	}
	cursor := func() lineRef { return m.diff.refs[m.diffCur] }

	key("c")
	v := view()
	for _, want := range []string{"message work:2.1", "PLAN", "✓ 1. Device code request", "▶ 4. Refresh on 401", "REPLY", "Device flow works end to end"} {
		if !strings.Contains(v, want) {
			t.Fatalf("c should open the plan and the reply, missing %q:\n%s", want, v)
		}
	}
	for range 5 {
		special(tea.KeyDown)
	}
	if c := cursor(); c.Part != msgPlan || c.Code != "6. Docs" {
		t.Fatalf("the cursor should be on the last step, got %+v", c)
	}
	key("v")
	special(tea.KeyDown)
	key("c")
	if m.mode == modeComment || !strings.Contains(m.note, "separately") {
		t.Fatalf("a range over the plan and the reply should be refused, note %q", m.note)
	}
	special(tea.KeyEsc) // drops the range
	special(tea.KeyUp)
	comment("skip docs, the README covers login")
	if v := view(); !strings.Contains(v, "└ skip docs, the README covers login") {
		t.Fatalf("the comment should show under its step:\n%s", v)
	}

	for i := 0; i < 20 && !strings.Contains(cursor().Code, "Keychain"); i++ {
		special(tea.KeyDown)
	}
	keychain := cursor()
	if keychain.Part != msgReply {
		t.Fatalf("no reply row mentions the keychain: %+v", keychain)
	}
	comment("keychain, and the file only when there is none")

	special(tea.KeyEsc)
	if v := view(); m.diff.msg || !strings.Contains(v, "● 2 comments not sent yet") {
		t.Fatalf("esc should close the message and the details count the drafts:\n%s", v)
	}
	key("c")
	for range 5 {
		special(tea.KeyDown)
	}
	key("c")
	if got := m.cta.Value(); got != "skip docs, the README covers login" {
		t.Fatalf("c on a commented step should edit its comment, got %q", got)
	}
	special(tea.KeyEsc)

	key("r")
	text := m.ta.Value()
	for _, want := range []string{
		"Comments on your last message. Address each one.",
		"1. On your plan:\n   > 6. Docs\n   skip docs, the README covers login",
		"2. On your reply:\n   > " + keychain.Code + "\n   keychain, and the file only when there is none",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("r should prefill the quoted comments, missing %q in:\n%s", want, text)
		}
	}
	special(tea.KeyEnter)
	sess := reviewKey(m.pane("%2"))
	if !strings.Contains(m.note, "sent to work:2.1") || len(m.notes[sess]) != 0 || m.diff.msg {
		t.Fatalf("sent comments on a message should be gone: note %q, %+v", m.note, m.notes[sess])
	}
}

// TestMessageNothing refuses c for a session with no plan and no reply to its request.
func TestMessageNothing(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now()), ta: newComposer(), cta: newComposer()}
	m.reload()
	for i := range m.view {
		if m.st.Panes[m.view[i]].ID == "%6" {
			m.cur = i
		}
	}
	m.syncSel()
	p := m.selected()
	p.Sess.Phases, p.Sess.LastText = nil, ""
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	if m.diff.msg || !strings.Contains(m.note, "nothing to comment on") {
		t.Fatalf("got note %q, message open %v", m.note, m.diff.msg)
	}
}

func TestNotesTextMessage(t *testing.T) {
	got := notesText([]fileNote{
		{File: "a.go", Line: 4, Code: "x := 1", Text: "why one?"},
		{Msg: msgReply, Line: 2, End: 3, Code: "I'll drop the retries", Text: "keep them\nv2 still 503s"},
		{Msg: msgPlan, Line: 3, Code: "3. Migrate the schema", Text: "not needed"},
	})
	want := "Comments on your last message and the files you changed. Address each one, then tell me what you changed.\n\n" +
		"1. On your plan:\n   > 3. Migrate the schema\n   not needed\n" +
		"2. On your reply:\n   > I'll drop the retries\n   keep them\n   v2 still 503s\n" +
		"3. `a.go:4`: why one?\n   ```\n   x := 1\n   ```"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
