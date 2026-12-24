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

// TestFilesEditedElsewhere lists the files a session edited that git shows no diff for: one
// reverted, one ignored, one outside any checkout and one since deleted.
func TestFilesEditedElsewhere(t *testing.T) {
	tmp, git, write := gitEnv(t)
	dir := filepath.Join(tmp, "repo")
	write(filepath.Join(dir, "a.txt"), "a\n")
	write(filepath.Join(dir, "b.txt"), "b\n")
	write(filepath.Join(dir, ".gitignore"), "*.log\n")
	git(dir, "init", "-q")
	git(dir, "add", ".")
	git(dir, "commit", "-qm", "base")
	base := git(dir, "rev-parse", "HEAD")
	write(filepath.Join(dir, "b.txt"), "b\nc\n")
	write(filepath.Join(dir, "run.log"), "ok\n")
	write(filepath.Join(tmp, "notes", "plan.md"), "# plan\nstep one\n")

	p := Pane{Path: dir, Git: &GitInfo{Root: dir, SessionBase: base}, Sess: &Session{Files: []string{
		"a.txt", "b.txt", filepath.Join(dir, "run.log"), filepath.Join(tmp, "notes", "plan.md"),
		filepath.Join(tmp, "gone-worktree", "main.go"),
	}}}
	got, err := liveBackend{}.files(p)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ repo, path, state string }{
		{dir, "b.txt", stateModified},
		{dir, "a.txt", stateUnchanged},
		{dir, "run.log", stateIgnored},
		{"", filepath.Join(tmp, "notes", "plan.md"), stateOutside},
		{"", filepath.Join(tmp, "gone-worktree", "main.go"), stateGone},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if g := got[i]; g.Repo != w.repo || g.Path != w.path || g.State != w.state {
			t.Errorf("file %d: got %+v, want %+v", i, g, w)
		}
	}
	for i, sub := range map[int]string{1: "no changes since", 2: "ok", 3: "step one", 4: "no longer exists"} {
		if out, err := (liveBackend{}).fileDiff(got[i]); err != nil || !strings.Contains(out, sub) {
			t.Errorf("%s: got %q, %v; want %q", got[i].State, out, err, sub)
		}
	}

	// With no checkout at all, the edits alone open the list.
	p = Pane{Path: tmp, Sess: &Session{Files: []string{"notes/plan.md"}}}
	if got, err := (liveBackend{}).files(p); err != nil || len(got) != 1 || got[0].State != stateOutside {
		t.Fatalf("outside git: got %+v, %v", got, err)
	}
}

// TestFilesMode drives e on the demo: pick a file, read its diff, scroll it, step to the next
// file, reach the ones git has no diff for, back out.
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
	if v := view(); !strings.Contains(v, "files work:6.1 · 13 files") || !strings.Contains(v, "▶ README.md") || strings.Contains(v, "REQUEST") {
		t.Fatalf("e should list the files over the details:\n%s", v)
	}
	special(tea.KeyDown)
	if !strings.Contains(view(), "▶ envs/staging/backend.tf") {
		t.Fatalf("↓ should move to the next file, not the next session:\n%s", view())
	}
	run(special(tea.KeyEnter))
	if v := view(); !strings.Contains(v, "diff work:6.1 · 2/13 · envs/staging/backend.tf") || !strings.Contains(v, "+++ b/envs/staging/backend.tf") {
		t.Fatalf("enter should show that file's diff:\n%s", v)
	}
	if special(tea.KeyDown) != nil || special(tea.KeyEnter) != nil || !strings.Contains(view(), "2/13 · envs/staging/backend.tf") {
		t.Fatalf("↓ and enter in a diff should keep it open on the same file:\n%s", view())
	}
	run(special(tea.KeyRight))
	if v := view(); !strings.Contains(v, "diff work:6.1 · 3/13 · envs/staging/imports.tf") {
		t.Fatalf("→ in a diff should step to the next file's:\n%s", v)
	}
	special(tea.KeyEsc)
	if v := view(); !strings.Contains(v, "▶ envs/staging/imports.tf") || strings.Contains(v, "+++ b/") {
		t.Fatalf("esc should go back to the list on the same file:\n%s", v)
	}
	special(tea.KeyEnd)
	if v := view(); !strings.Contains(v, "▶ ~/src/infra-old/staging/main.tf") || !strings.Contains(v, "gone") || !strings.Contains(v, "not in git") {
		t.Fatalf("the list should end with the files git has no diff for:\n%s", v)
	}
	run(special(tea.KeyEnter))
	if v := view(); !strings.Contains(v, "13/13") || !strings.Contains(v, "no longer exists") {
		t.Fatalf("a removed file should say so:\n%s", v)
	}
	run(special(tea.KeyLeft))
	if v := view(); !strings.Contains(v, "file work:6.1 · 12/13 · ~/notes/vpc-import-plan.md") || !strings.Contains(v, "terraform import the VPC") {
		t.Fatalf("a file outside git should show its text:\n%s", v)
	}
	special(tea.KeyEsc)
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
