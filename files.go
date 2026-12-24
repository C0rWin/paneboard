package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// fileEntry is one file the session changed, in the checkout it lives in.
type fileEntry struct {
	Repo    string // checkout root, where git runs
	Base    string // what its diff compares against
	Path    string // relative to Repo
	Added   int    // -1 for a binary file
	Deleted int
	State   string // committed, modified or new
	Overlap bool   // another agent edited it too
}

// filesView is the e mode: one session's changed files over the detail pane.
type filesView struct {
	id     string // the pane shown, "" when closed
	list   []fileEntry
	loaded bool
	cur    int
	top    int // first row on screen
}

type filesMsg struct {
	id   string
	list []fileEntry
	err  error
}

// sessionRepos is every checkout the session touched: the pane's own and the ones its edits are in.
func sessionRepos(p *Pane) []*GitInfo {
	repos := slices.Clone(p.Repos)
	if p.Git != nil && !slices.ContainsFunc(repos, func(g *GitInfo) bool { return g.Root == p.Git.Root }) {
		repos = append(repos, p.Git)
	}
	return repos
}

// files lists what changed in each checkout since the session started, committed or not.
func (liveBackend) files(p Pane) ([]fileEntry, error) {
	if _, err := lookTool("git"); err != nil {
		return nil, err
	}
	var since time.Time
	if p.Sess != nil {
		since = p.Sess.Started
	}
	repos := sessionRepos(&p)
	lists, errs := make([][]fileEntry, len(repos)), make([]error, len(repos))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, r := range repos {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			g, err := repoState(r.Root, since)
			if err == nil {
				lists[i], err = repoFiles(g)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	// One unreadable checkout should not hide the others.
	var out []fileEntry
	failed := 0
	for i := range repos {
		if errs[i] != nil {
			failed++
			continue
		}
		out = append(out, lists[i]...)
	}
	if failed > 0 && failed == len(repos) {
		return nil, errs[0]
	}
	markOverlaps(out, p.Overlap)
	return out, nil
}

// repoFiles reads one checkout's changes against diffBase: tracked files from numstat, marked
// modified while still uncommitted, and untracked files as new.
func repoFiles(g *GitInfo) ([]fileEntry, error) {
	base := usableBase(g.Root, diffBase(g))
	num, err := runCmd(g.Root, "git", "diff", "--no-ext-diff", "--no-renames", "--numstat", base)
	if err != nil {
		return nil, err
	}
	status, err := runCmd(g.Root, "git", "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	dirty, untracked := map[string]bool{}, []string(nil)
	for _, l := range strings.Split(string(status), "\n") {
		if len(l) < 4 {
			continue
		}
		path := l[3:]
		if _, to, ok := strings.Cut(path, " -> "); ok {
			path = to
		}
		if l[:2] == "??" {
			untracked = append(untracked, path)
		} else {
			dirty[path] = true
		}
	}
	var out []fileEntry
	for _, l := range strings.Split(string(num), "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) < 3 {
			continue
		}
		e := fileEntry{Repo: g.Root, Base: base, Path: f[2], State: "committed"}
		e.Added, e.Deleted = numstat(f[0]), numstat(f[1])
		if dirty[e.Path] {
			e.State = "modified"
		}
		out = append(out, e)
	}
	for _, path := range untracked {
		out = append(out, fileEntry{Repo: g.Root, Base: base, Path: path, Added: countLines(filepath.Join(g.Root, path)), State: "new"})
	}
	slices.SortFunc(out, func(a, b fileEntry) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// numstat reads a numstat count; git prints "-" for binary files.
func numstat(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}

// countLines counts a new file's lines, up to its first megabyte; -1 for a binary one.
func countLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	n, _ := f.Read(buf)
	if bytes.IndexByte(buf[:n], 0) >= 0 {
		return -1
	}
	return bytes.Count(buf[:n], []byte{'\n'})
}

// markOverlaps flags the files another agent edited too.
func markOverlaps(list []fileEntry, overlaps []Overlap) {
	for i := range list {
		for _, o := range overlaps {
			if slices.ContainsFunc(o.Files, func(f string) bool {
				f = filepath.Clean(f)
				return f == list[i].Path || strings.HasSuffix(f, "/"+list[i].Path)
			}) {
				list[i].Overlap = true
			}
		}
	}
}

// fileDiff is one file's diff against its base; a new file shows as all added.
func (liveBackend) fileDiff(f fileEntry) (string, error) {
	if f.State == "new" {
		out, err := runCmd(f.Repo, "git", "diff", "--no-ext-diff", "--no-index", "--color=always", "--", "/dev/null", f.Path)
		// --no-index exits 1 when the files differ, as they always do here.
		if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() == 1 {
			err = nil
		}
		return string(out), err
	}
	out, err := runCmd(f.Repo, "git", "diff", "--no-ext-diff", "--color=always", f.Base, "--", f.Path)
	return string(out), err
}

// toggleFiles opens the selected session's changed files over the detail pane, or closes them.
func (m *model) toggleFiles() tea.Cmd {
	p := m.selected()
	switch {
	case m.files.id != "":
		m.files, m.diff = filesView{}, diffMsg{}
		return nil
	case p == nil || p.Agent == "":
		m.note = "not an agent session"
		return nil
	case !toolOn("git"):
		m.note = "files are off: git is disabled in " + configPath()
		return nil
	case p.Git == nil && len(p.Repos) == 0:
		m.note = "no git repository at " + shortPath(p.Path) + " or around the files it edited"
		return nil
	}
	m.files, m.diff, m.screenFull = filesView{id: p.ID}, diffMsg{}, false
	be, pane := m.be, *p
	return func() tea.Msg {
		list, err := be.files(pane)
		return filesMsg{id: pane.ID, list: list, err: err}
	}
}

// updateFiles handles the keys that mean something else while the files are open.
func (m *model) updateFiles(k string) (bool, tea.Cmd) {
	switch k {
	case "up", "k":
		return true, m.moveFile(-1)
	case "down", "j":
		return true, m.moveFile(1)
	case "pgup":
		return true, m.moveFile(-max(m.h/2, 1))
	case "pgdown":
		return true, m.moveFile(max(m.h/2, 1))
	case "home", "g":
		return true, m.moveFile(-len(m.files.list))
	case "end", "G":
		return true, m.moveFile(len(m.files.list))
	case "enter", "d":
		if m.diff.id != "" {
			m.diff = diffMsg{}
			return true, nil
		}
		return true, m.openFileDiff()
	case "esc":
		if m.diff.id != "" {
			m.diff = diffMsg{}
		} else {
			m.files = filesView{}
		}
		return true, nil
	case "e":
		m.files, m.diff = filesView{}, diffMsg{}
		return true, nil
	}
	return false, nil
}

// moveFile moves the highlight; with a file's diff open it follows to the new file.
func (m *model) moveFile(d int) tea.Cmd {
	if len(m.files.list) == 0 {
		return nil
	}
	cur := min(max(m.files.cur+d, 0), len(m.files.list)-1)
	if cur == m.files.cur {
		return nil
	}
	m.files.cur = cur
	if m.diff.id != "" {
		return m.openFileDiff()
	}
	return nil
}

func (m *model) openFileDiff() tea.Cmd {
	if len(m.files.list) == 0 {
		return nil
	}
	f := m.files.list[m.files.cur]
	id := m.files.id
	m.diff, m.diffTop = diffMsg{id: id, path: f.Path}, 0
	be := m.be
	return func() tea.Msg {
		text, err := be.fileDiff(f)
		return diffMsg{id: id, path: f.Path, lines: diffLines(text), err: err}
	}
}

// filesBox lists the session's changed files with the highlighted one marked, in h rows.
func (m *model) filesBox(p *Pane, w, h int) []string {
	room := h - 3 // the blank line and the box borders
	if room < 1 {
		return nil
	}
	fv := &m.files
	title := "files " + p.Target
	if !fv.loaded {
		return append([]string{""}, box(title, []string{dimStyle.Render("reading git…")}, w)...)
	}
	if len(fv.list) == 0 {
		return append([]string{""}, box(title, []string{dimStyle.Render("no changes since " + shortRev(diffBase(p.Git)))}, w)...)
	}
	adds, dels, repos := 0, 0, map[string]bool{}
	for _, f := range fv.list {
		adds, dels, repos[f.Repo] = adds+max(f.Added, 0), dels+max(f.Deleted, 0), true
	}
	title += fmt.Sprintf(" · %s · +%d −%d", countWord(len(fv.list), "file"), adds, dels)
	if fv.cur < fv.top {
		fv.top = fv.cur
	}
	if fv.cur >= fv.top+room {
		fv.top = fv.cur - room + 1
	}
	fv.top = min(fv.top, max(len(fv.list)-room, 0))
	name := func(f fileEntry) string {
		if len(repos) > 1 {
			return filepath.Base(f.Repo) + "/" + f.Path
		}
		return f.Path
	}
	width := 0
	for _, f := range fv.list {
		width = max(width, ansi.StringWidth(name(f)))
	}
	width = min(width, max(w-34, 10))
	add, del := lipgloss.NewStyle().Foreground(statusColor[StWorking]), lipgloss.NewStyle().Foreground(statusColor[StStuck])
	stateStyle := map[string]lipgloss.Style{
		"committed": dimStyle, "modified": lipgloss.NewStyle().Foreground(statusColor[StNeed]), "new": add,
	}
	var rows []string
	for i := fv.top; i < min(fv.top+room, len(fv.list)); i++ {
		f := fv.list[i]
		counts := add.Render(fmt.Sprintf("+%d", f.Added)) + " " + del.Render(fmt.Sprintf("−%d", f.Deleted))
		if f.Added < 0 {
			counts = dimStyle.Render("binary")
		}
		path := ansi.Truncate(name(f), width, "…")
		path += strings.Repeat(" ", width-ansi.StringWidth(path))
		mark, style := "  ", lipgloss.NewStyle()
		if i == fv.cur {
			mark, style = "▶ ", titleStyle.Foreground(cAccent)
		}
		row := mark + style.Render(path) + "  " + counts + "  " + stateStyle[f.State].Render(f.State)
		if f.Overlap {
			row += lipgloss.NewStyle().Foreground(statusColor[StNeed]).Render("  ⚠ also edited elsewhere")
		}
		rows = append(rows, row)
	}
	return append([]string{""}, box(title, rows, w)...)
}
