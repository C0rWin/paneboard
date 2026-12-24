package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestLineRefs maps diff rows to file lines: new numbers on added and context rows, old ones on
// removed rows, nothing on headers, across two hunks and into the next file's header.
func TestLineRefs(t *testing.T) {
	lines := []string{
		"diff --git a/x.go b/x.go", "--- a/x.go", "\x1b[1m+++ b/x.go\x1b[0m",
		"\x1b[36m@@ -3,3 +3,3 @@ func f() {\x1b[0m", " a", "\x1b[31m-b\x1b[0m", "\x1b[32m+B\x1b[0m", " c",
		"@@ -20,1 +20,2 @@", " y", "+z", `\ No newline at end of file`,
		"diff --git a/w.go b/w.go", "+++ b/w.go",
	}
	want := []lineRef{
		{}, {}, {},
		{}, {Line: 3, Code: "a"}, {Line: 4, Old: true, Code: "b"}, {Line: 4, Code: "B"}, {Line: 5, Code: "c"},
		{}, {Line: 20, Code: "y"}, {Line: 21, Code: "z"}, {},
		{}, {},
	}
	got := lineRefs(lines, stateModified)
	if len(got) != len(want) {
		t.Fatalf("got %d refs", len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d %q: got %+v, want %+v", i, lines[i], got[i], want[i])
		}
	}

	text := lineRefs([]string{"one", "two", ""}, stateOutside)
	if len(text) != 3 || text[1] != (lineRef{Line: 2, Code: "two"}) || text[2].Line != 0 {
		t.Errorf("a file shown whole maps row to row, without the trailing empty row: %+v", text)
	}
	for _, st := range []string{stateUnchanged, stateGone} {
		if r := lineRefs([]string{"this file no longer exists"}, st); r != nil {
			t.Errorf("%s: a message has no lines, got %+v", st, r)
		}
	}
}

func TestNotesText(t *testing.T) {
	got := notesText([]fileNote{
		{File: "b.go", Line: 9, Code: "    return nil", Text: "handle the error"},
		{File: "a.go", Line: 4, Old: true, Code: "x := 1", Text: "why was this removed?"},
		{File: "a.go", Line: 2, Text: "two\nlines"},
	})
	want := "Comments on the files you changed. Address each one, then tell me what you changed.\n\n" +
		"1. `a.go:2`: two\n   lines\n" +
		"2. `a.go:4` (before your change): why was this removed?\n   ```\n   x := 1\n   ```\n" +
		"3. `b.go:9`: handle the error\n   ```\n       return nil\n   ```"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestStoreNotes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "comments.json")
	a, b := []fileNote{{File: "a.go", Line: 1, Text: "x"}}, []fileNote{{File: "b.go", Line: 2, Text: "y"}}
	if err := storeNotes(path, "s1", a); err != nil {
		t.Fatal(err)
	}
	if err := storeNotes(path, "s2", b); err != nil {
		t.Fatal(err)
	}
	if err := storeNotes(path, "s1", nil); err != nil {
		t.Fatal(err)
	}
	s, err := loadNotes(path)
	if err != nil || len(s) != 1 || len(s["s2"]) != 1 || s["s2"][0] != b[0] {
		t.Fatalf("clearing one session should keep the other: %+v, %v", s, err)
	}
}

// TestFileComments writes comments in a file's diff, edits and deletes one, then sends the rest
// with r and finds them cleared.
func TestFileComments(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now()), ta: newComposer(), in: textinput.New()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	for i := range m.view {
		if m.st.Panes[m.view[i]].ID == "%6" {
			m.cur = i
		}
	}
	m.syncSel()
	run := func(cmd tea.Cmd) {
		t.Helper()
		if cmd != nil {
			m.Update(cmd())
		}
	}
	key := func(k string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		return cmd
	}
	special := func(k tea.KeyType) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: k})
		return cmd
	}
	typeText := func(s string) {
		for _, r := range s {
			key(string(r))
		}
	}
	view := func() string { return ansi.Strip(m.View()) }
	comment := func(text string) {
		t.Helper()
		key("c")
		if m.mode != modeComment {
			t.Fatalf("c on a line should open the comment input, note %q", m.note)
		}
		m.in.SetValue("")
		typeText(text)
		special(tea.KeyEnter)
	}

	run(key("e"))
	special(tea.KeyDown) // envs/staging/backend.tf
	run(special(tea.KeyEnter))
	if v := view(); !strings.Contains(v, "▶  ") {
		t.Fatalf("the diff should open with the cursor on its first line:\n%s", v)
	}
	special(tea.KeyDown)
	special(tea.KeyDown) // the added cidr_block line, new line 11
	if v := view(); !strings.Contains(v, "▶ +  cidr_block           = var.cidr_block") {
		t.Fatalf("↓ should move the cursor line by line:\n%s", v)
	}
	comment("why a variable")
	if v := view(); !strings.Contains(v, "└ why a variable") || !strings.Contains(v, "● 1 comment") {
		t.Fatalf("the comment should show under its line and in the title:\n%s", v)
	}
	special(tea.KeyUp) // the removed line, old line 11
	comment("keep the old range in a note")
	run(special(tea.KeyRight)) // the next file
	comment("drop this")
	comment("") // empty deletes it
	sess := reviewKey(m.selected())
	if n := len(m.notes[sess]); n != 2 {
		t.Fatalf("got %d comments, want 2: %+v", n, m.notes)
	}

	special(tea.KeyEsc)
	if v := view(); !strings.Contains(v, "envs/staging/backend.tf") || !strings.Contains(v, "● 2") {
		t.Fatalf("the list should count the file's comments:\n%s", v)
	}
	key("r")
	text := m.ta.Value()
	for _, want := range []string{
		"1. `envs/staging/backend.tf:11`: why a variable\n   ```\n     cidr_block           = var.cidr_block\n   ```",
		"2. `envs/staging/backend.tf:11` (before your change): keep the old range in a note",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("r should prefill the comments, missing %q in:\n%s", want, text)
		}
	}
	special(tea.KeyEnter)
	if m.notes[sess] != nil || !strings.Contains(m.note, "sent to work:6.1") {
		t.Fatalf("sending should clear the comments: note %q, %+v", m.note, m.notes)
	}
}
