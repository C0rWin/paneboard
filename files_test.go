package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestRepoFiles reads a real checkout: a commit since the session's base, an uncommitted edit,
// a committed binary and an untracked file.
func TestRepoFiles(t *testing.T) {
	tmp, git, write := gitEnv(t)
	dir := filepath.Join(tmp, "repo")
	write(filepath.Join(dir, "a.txt"), "1\n2\n3\n")
	write(filepath.Join(dir, "b.txt"), "b\n")
	git(dir, "init", "-q")
	git(dir, "add", ".")
	git(dir, "commit", "-qm", "base")
	base := git(dir, "rev-parse", "HEAD")

	write(filepath.Join(dir, "a.txt"), "1\nX\n3\n4\n")
	if err := os.WriteFile(filepath.Join(dir, "logo.bin"), []byte{0, 1, 2, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	git(dir, "add", ".")
	git(dir, "commit", "-qm", "session")
	write(filepath.Join(dir, "b.txt"), "b\nc\n")
	write(filepath.Join(dir, "notes/c.txt"), "x\ny\nz\n")

	got, err := repoFiles(&GitInfo{Root: dir, SessionBase: base})
	if err != nil {
		t.Fatal(err)
	}
	want := []fileEntry{
		{Repo: dir, Base: base, Path: "a.txt", Added: 2, Deleted: 1, State: "committed"},
		{Repo: dir, Base: base, Path: "b.txt", Added: 1, Deleted: 0, State: "modified"},
		{Repo: dir, Base: base, Path: "logo.bin", Added: -1, Deleted: -1, State: "committed"},
		{Repo: dir, Base: base, Path: "notes/c.txt", Added: 3, State: "new"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d: got %+v, want %+v", i, got[i], want[i])
		}
	}

	for _, c := range []struct {
		f    fileEntry
		want string
	}{{want[0], "+X"}, {want[3], "+z"}} {
		out, err := liveBackend{}.fileDiff(c.f)
		if err != nil || !strings.Contains(ansi.Strip(out), c.want) || strings.Contains(out, "b.txt") {
			t.Errorf("diff of %s: %v\n%s", c.f.Path, err, out)
		}
	}
}

// A repository with no commit yet has no HEAD to diff against: everything in it is new.
func TestRepoFilesNoCommitYet(t *testing.T) {
	tmp, git, write := gitEnv(t)
	dir := filepath.Join(tmp, "fresh")
	write(filepath.Join(dir, "main.go"), "package main\n")
	git(dir, "init", "-q")
	got, err := repoFiles(&GitInfo{Root: dir})
	if err != nil || len(got) != 1 || got[0].State != "new" || got[0].Added != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	git(dir, "add", "main.go")
	got, err = repoFiles(&GitInfo{Root: dir})
	if err != nil || len(got) != 1 || got[0].State != "modified" || got[0].Base != emptyTree {
		t.Fatalf("staged in a repo with no commit: got %+v, %v", got, err)
	}
	if out, err := (liveBackend{}).fileDiff(got[0]); err != nil || !strings.Contains(ansi.Strip(out), "+package main") {
		t.Fatalf("diff: %v\n%s", err, out)
	}
	if out, err := (liveBackend{}).diff(Pane{Path: dir, Git: &GitInfo{Root: dir}}); err != nil || !strings.Contains(ansi.Strip(out), "+package main") {
		t.Fatalf("session diff: %v\n%s", err, out)
	}
}

func TestMarkOverlaps(t *testing.T) {
	list := []fileEntry{{Path: "src/checkout/PaymentFrame.tsx"}, {Path: "Frame.tsx"}, {Path: "package.json"}}
	markOverlaps(list, []Overlap{{Target: "w:8.1", Files: []string{"~/src/shop-web/src/checkout/PaymentFrame.tsx", "package.json"}}})
	if !list[0].Overlap || list[1].Overlap || !list[2].Overlap {
		t.Fatalf("got %+v", list)
	}
}

// TestFilesMode drives e on the demo: pick a file, read its diff, flip to the next, back out.
func TestFilesMode(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now())}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	for i := range m.view {
		if strings.Contains(m.st.Panes[m.view[i]].Task, "Terraform") {
			m.cur = i
		}
	}
	m.syncSel()
	run := func(cmd tea.Cmd) {
		t.Helper()
		if cmd == nil {
			t.Fatal("expected a command")
		}
		m.Update(cmd())
	}
	key := func(k string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		return cmd
	}
	special := func(t tea.KeyType) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: t})
		return cmd
	}
	view := func() string { return ansi.Strip(m.View()) }

	run(key("e"))
	if v := view(); !strings.Contains(v, "files work:6.1 · 11 files") || !strings.Contains(v, "▶ README.md") || strings.Contains(v, "REQUEST") {
		t.Fatalf("e should list the files over the details:\n%s", v)
	}
	special(tea.KeyDown)
	if !strings.Contains(view(), "▶ envs/staging/backend.tf") {
		t.Fatalf("↓ should move to the next file, not the next session:\n%s", view())
	}
	run(special(tea.KeyEnter))
	if v := view(); !strings.Contains(v, "diff work:6.1 · envs/staging/backend.tf") || !strings.Contains(v, "+++ b/envs/staging/backend.tf") {
		t.Fatalf("enter should show that file's diff:\n%s", v)
	}
	run(special(tea.KeyDown))
	if v := view(); !strings.Contains(v, "diff work:6.1 · envs/staging/imports.tf") {
		t.Fatalf("↓ in a diff should flip to the next file's:\n%s", v)
	}
	special(tea.KeyEsc)
	if v := view(); !strings.Contains(v, "▶ envs/staging/imports.tf") || strings.Contains(v, "+++ b/") {
		t.Fatalf("esc should go back to the list on the same file:\n%s", v)
	}
	special(tea.KeyEsc)
	if v := view(); m.files.id != "" || !strings.Contains(v, "REQUEST") {
		t.Fatalf("a second esc should go back to the details:\n%s", v)
	}

	run(key("e"))
	key("s")
	if m.files.id != "" || !m.screenFull {
		t.Fatal("s should leave the files for the full screen")
	}
	key("s")
	run(key("e"))
	m.cur = 0
	m.syncSel()
	if m.files.id != "" {
		t.Fatal("moving to another session closes its files")
	}
}
