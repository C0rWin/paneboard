package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// diffRows is a two-hunk diff: line 4 rewritten, then a line added at 21.
var diffRows = []string{
	"diff --git a/x.go b/x.go", "--- a/x.go", "\x1b[1m+++ b/x.go\x1b[0m",
	"\x1b[36m@@ -3,3 +3,3 @@ func f() {\x1b[0m", " a", "\x1b[31m-b\x1b[0m", "\x1b[32m+B\x1b[0m", " c",
	"@@ -20,1 +20,2 @@", " y", "+z", `\ No newline at end of file`,
	"diff --git a/w.go b/w.go", "+++ b/w.go",
}

// TestLineRefs maps diff rows to file lines: new numbers on added and context rows, old ones on
// removed rows, nothing on headers, across two hunks and into the next file's header.
func TestLineRefs(t *testing.T) {
	want := []lineRef{
		{}, {}, {},
		{}, {Line: 3, Code: "a"}, {Line: 4, Old: true, Code: "b"}, {Line: 4, Code: "B"}, {Line: 5, Code: "c"},
		{}, {Line: 20, Code: "y"}, {Line: 21, Code: "z"}, {},
		{}, {},
	}
	got := lineRefs(diffRows, stateModified)
	if len(got) != len(want) {
		t.Fatalf("got %d refs", len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d %q: got %+v, want %+v", i, diffRows[i], got[i], want[i])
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

// TestNoteAt picks the lines a comment is about: one line, a range over a change that keeps
// its new side, the removed line alone; with the lines around each to find later.
func TestNoteAt(t *testing.T) {
	refs := lineRefs(diffRows, stateModified)
	cases := []struct {
		name   string
		lo, hi int
		want   fileNote
	}{
		{"one line", 6, 6, fileNote{Line: 4, Code: "B", Snap: []string{"a", "B", "c"}, SnapAt: 3}},
		{"range over a change", 4, 7, fileNote{Line: 3, End: 5, Code: "a\nB\nc", Snap: []string{"a", "B", "c"}, SnapAt: 3}},
		{"removed line", 5, 5, fileNote{Line: 4, Old: true, Code: "b", Snap: []string{"a", "B"}, SnapAt: 3}},
		{"across hunks", 6, 10, fileNote{Line: 4, End: 21, Code: "B\nc\ny\nz"}},
	}
	for _, c := range cases {
		got, ok := noteAt(refs, c.lo, c.hi)
		if !ok || got.Line != c.want.Line || got.End != c.want.End || got.Old != c.want.Old || got.Code != c.want.Code ||
			strings.Join(got.Snap, "|") != strings.Join(c.want.Snap, "|") || got.SnapAt != c.want.SnapAt {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
	if _, ok := noteAt(refs, 0, 3); ok {
		t.Error("headers alone are not lines to comment on")
	}
}

// TestLocate finds a sent comment's lines where they moved, tabs or not, and reports them
// changed once they are gone.
func TestLocate(t *testing.T) {
	n := fileNote{Line: 4, End: 5, Snap: []string{"a", "    B", "c"}, SnapAt: 3}
	cases := []struct {
		name string
		cur  []string
		want noteState
	}{
		{"as it was", []string{"x", "y", "a", "    B", "c"}, noteState{Line: 4}},
		{"moved down two lines, tabs for spaces", []string{"x", "y", "1", "2", "a", "\tB", "c  "}, noteState{Line: 6}},
		{"the nearest of two copies", []string{"a", "    B", "c", "x", "x", "x", "x", "a", "    B", "c"}, noteState{Line: 2}},
		{"rewritten", []string{"x", "y", "a", "    B2", "c"}, noteState{Changed: true}},
		{"file emptied", []string{}, noteState{Changed: true}},
	}
	for _, c := range cases {
		if got, ok := locate(n, c.cur); !ok || got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
	if _, ok := locate(fileNote{Line: 4}, []string{"a"}); ok {
		t.Error("a comment with no snapshot has nothing to compare")
	}
	if snap, _ := snapshot([]lineRef{{Line: 1}, {Line: 2}}, fileNote{Line: 1}, 0, 0); snap != nil {
		t.Errorf("blank lines alone match anywhere, got %q", snap)
	}
}

// TestSentNoteLive comments on a real diff, then edits the file the way an agent would: lines
// added above keep the comment open, rewriting its line or deleting the file marks it changed.
func TestSentNoteLive(t *testing.T) {
	tmp, git, write := gitEnv(t)
	dir := filepath.Join(tmp, "repo")
	write(filepath.Join(dir, "main.go"), "package main\n\nfunc f() int {\n\treturn 1\n}\n")
	git(dir, "init", "-q")
	git(dir, "add", ".")
	git(dir, "commit", "-qm", "base")
	base := git(dir, "rev-parse", "HEAD")
	write(filepath.Join(dir, "main.go"), "package main\n\nfunc f() int {\n\treturn 2\n}\n")

	f := fileEntry{Repo: dir, Base: base, Path: "main.go", State: stateModified}
	text, err := liveBackend{}.fileDiff(f)
	if err != nil {
		t.Fatal(err)
	}
	lines := diffLines(text)
	refs := lineRefs(lines, f.State)
	row := slices.IndexFunc(refs, func(r lineRef) bool { return !r.Old && strings.Contains(r.Code, "return 2") })
	n, ok := noteAt(refs, row, row)
	if !ok || n.Line != 4 || len(n.Snap) == 0 {
		t.Fatalf("got %+v from rows %q", n, lines)
	}
	n.ID, n.Abs, n.Sent = "n1", filepath.Join(dir, "main.go"), time.Now()
	m := &model{be: liveBackend{}, notes: noteStore{"s": {n}}}
	check := func() noteState {
		t.Helper()
		msg, _ := m.checkNotes("s")().(noteStateMsg)
		return msg.states["n1"]
	}

	if st := check(); st != (noteState{Line: 4}) {
		t.Errorf("untouched: got %+v", st)
	}
	write(filepath.Join(dir, "main.go"), "package main\n\n// f is two.\n// Really.\nfunc f() int {\n\treturn 2\n}\n")
	if st := check(); st != (noteState{Line: 6}) {
		t.Errorf("lines added above: got %+v", st)
	}
	write(filepath.Join(dir, "main.go"), "package main\n\nfunc f() int {\n\treturn 3\n}\n")
	if st := check(); !st.Changed {
		t.Errorf("line rewritten: got %+v", st)
	}
	if err := os.Remove(filepath.Join(dir, "main.go")); err != nil {
		t.Fatal(err)
	}
	if st := check(); !st.Changed {
		t.Errorf("file deleted: got %+v", st)
	}
}

func TestNotesText(t *testing.T) {
	got := notesText([]fileNote{
		{File: "b.go", Line: 9, Code: "    return nil", Text: "handle the error"},
		{File: "a.go", Line: 4, Old: true, Code: "x := 1", Text: "why was this removed?"},
		{File: "a.go", Line: 2, End: 3, Code: "one\ntwo", Text: "two\nlines"},
	})
	want := "Comments on the files you changed. Address each one, then tell me what you changed.\n\n" +
		"1. `a.go:2-3`: two\n   lines\n   ```\n   one\n   two\n   ```\n" +
		"2. `a.go:4` (before your change): why was this removed?\n   ```\n   x := 1\n   ```\n" +
		"3. `b.go:9`: handle the error\n   ```\n       return nil\n   ```"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestStoreNotes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "comments.json")
	sent := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	a := []fileNote{{File: "a.go", Line: 1, Text: "x"}}
	b := []fileNote{{ID: "n1", File: "b.go", Line: 2, End: 4, Text: "y", Snap: []string{"p", "q"}, SnapAt: 1, Sent: sent}}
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
	if err != nil || len(s) != 1 || len(s["s2"]) != 1 {
		t.Fatalf("clearing one session should keep the other: %+v, %v", s, err)
	}
	if g := s["s2"][0]; g.ID != "n1" || g.End != 4 || !g.Sent.Equal(sent) || strings.Join(g.Snap, "|") != "p|q" || g.draft() {
		t.Errorf("a sent comment should round-trip, got %+v", g)
	}
}

// TestFileComments writes a two-line comment, one on a removed line and one on a range, sends
// them, and follows what the demo agent does: the lines it rewrites turn ✓, the rest stay ○.
func TestFileComments(t *testing.T) {
	be := newDemo(time.Now())
	be.answer = time.Hour
	m := &model{agentsOnly: true, be: be, ta: newComposer(), cta: newComposer()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	pick := func() {
		for i := range m.view {
			if m.st.Panes[m.view[i]].ID == "%6" {
				m.cur = i
			}
		}
		m.syncSel()
	}
	pick()
	var run func(cmd tea.Cmd)
	run = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				run(c)
			}
		default:
			m.Update(msg)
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
	view := func() string { return ansi.Strip(m.View()) }
	comment := func(lines ...string) {
		t.Helper()
		key("c")
		if m.mode != modeComment {
			t.Fatalf("c on a line should open the comment editor, note %q", m.note)
		}
		m.cta.Reset()
		for i, l := range lines {
			if i > 0 {
				m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
			}
			for _, r := range l {
				key(string(r))
			}
		}
		special(tea.KeyEnter)
	}

	run(key("e"))
	special(tea.KeyDown) // envs/staging/backend.tf
	run(special(tea.KeyEnter))
	special(tea.KeyDown)
	special(tea.KeyDown) // the added cidr_block line, new line 11
	key("c")
	if v := view(); m.mode != modeComment || !strings.Contains(v, "comment on envs/staging/backend.tf:11") {
		t.Fatalf("c should open the editor under the diff:\n%s", v)
	}
	special(tea.KeyEsc)
	comment("why a variable", "and not a literal?")
	if v := view(); !strings.Contains(v, "└ why a variable") || !strings.Contains(v, "      and not a literal?") {
		t.Fatalf("a two-line comment should show both lines under its line:\n%s", v)
	}
	special(tea.KeyUp) // the removed line, old line 11
	comment("keep the old range in a note")

	run(special(tea.KeyRight)) // envs/staging/imports.tf, cursor on line 10
	key("v")
	for range 3 {
		special(tea.KeyDown)
	}
	if v := view(); !strings.Contains(v, "┃ ") || !strings.Contains(v, "comment on these lines") {
		t.Fatalf("v should mark a range as the cursor moves:\n%s", v)
	}
	comment("one block, one comment")
	special(tea.KeyDown)
	comment("drop this")
	comment() // empty deletes it
	sess := reviewKey(m.selected())
	if d := m.drafts(sess); len(d) != 3 || d[2].loc() != "envs/staging/imports.tf:10-12" {
		t.Fatalf("got drafts %+v", d)
	}

	special(tea.KeyEsc)
	if v := view(); !strings.Contains(v, "● 3 comments") {
		t.Fatalf("the list should count the drafts:\n%s", v)
	}
	key("r")
	text := m.ta.Value()
	for _, want := range []string{
		"1. `envs/staging/backend.tf:11`: why a variable\n   and not a literal?\n   ```\n     cidr_block           = var.cidr_block\n   ```",
		"2. `envs/staging/backend.tf:11` (before your change): keep the old range in a note",
		"3. `envs/staging/imports.tf:10-12`: one block, one comment",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("r should prefill the comments, missing %q in:\n%s", want, text)
		}
	}
	run(special(tea.KeyEnter))
	if len(m.drafts(sess)) != 0 || len(m.notes[sess]) != 3 || !strings.Contains(m.note, "sent to work:6.1") {
		t.Fatalf("sending should keep the comments as sent: note %q, %+v", m.note, m.notes[sess])
	}
	if c, o, u, _ := m.sentSummary(sess); c != 0 || o != 3 || u != 0 {
		t.Fatalf("right after sending nothing is changed yet: changed %d open %d unknown %d", c, o, u)
	}

	be.mu.Lock()
	for _, fx := range be.fixes {
		fx.at = time.Now().Add(-time.Second) // the agent rewrote backend.tf line 11
	}
	be.mu.Unlock()
	pick()
	run(m.checkNotes(sess))
	if v := view(); !strings.Contains(v, "comments sent") || !strings.Contains(v, "✓ 2 changed") || !strings.Contains(v, "○ 1 not changed yet") {
		t.Fatalf("the details should count the comments the agent changed:\n%s", v)
	}
	run(key("e"))
	if v := view(); !strings.Contains(v, "envs/staging/backend.tf") || !strings.Contains(v, "✓ 2") || !strings.Contains(v, "○ 1") {
		t.Fatalf("the list should mark files by what became of their comments:\n%s", v)
	}
	special(tea.KeyDown)
	special(tea.KeyDown) // imports.tf
	run(special(tea.KeyEnter))
	if v := view(); !strings.Contains(v, "○ one block, one comment") {
		t.Fatalf("an unchanged comment should stay under its lines:\n%s", v)
	}
	run(special(tea.KeyLeft))
	if v := view(); !strings.Contains(v, "✓ why a variable") || !strings.Contains(v, `"10.20.0.0/16"`) {
		t.Fatalf("a changed comment should show under the rewritten line:\n%s", v)
	}

	// A new round drops the earlier comments the agent dealt with, keeping the open one.
	comment("one more")
	key("r")
	run(special(tea.KeyEnter))
	if n := len(m.notes[sess]); n != 2 {
		t.Errorf("after a second round want the open comment and the new one, got %+v", m.notes[sess])
	}
}
