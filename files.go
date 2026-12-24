package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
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

// File states: the first three have a diff, the rest come from the transcript alone.
const (
	stateCommitted = "committed"
	stateModified  = "modified"
	stateNew       = "new"
	stateUnchanged = "unchanged"   // in git with no diff: merged into the base or reverted
	stateIgnored   = "git-ignored" // inside a checkout, ignored by it
	stateOutside   = "not in git"
	stateGone      = "gone" // deleted, moved, or its worktree removed
)

// fileEntry is one file the session changed, in the checkout it lives in.
type fileEntry struct {
	Repo    string // checkout root, where git runs; "" outside any
	Base    string // what its diff compares against
	Path    string // relative to Repo, absolute when Repo is ""
	Added   int    // -1 for a binary file
	Deleted int
	State   string
	Overlap bool // another agent edited it too
}

// hasDiff says whether git has a diff for the file; otherwise it only shows in the transcript.
func (f fileEntry) hasDiff() bool {
	return f.State == stateCommitted || f.State == stateModified || f.State == stateNew
}

// editedPath resolves a path from a transcript: relative ones are from the pane's directory.
func editedPath(f, dir string) string {
	if rest, ok := strings.CutPrefix(f, "~/"); ok {
		f = filepath.Join(os.Getenv("HOME"), rest)
	}
	if !filepath.IsAbs(f) {
		f = filepath.Join(dir, f)
	}
	return filepath.Clean(f)
}

// filesView is the e mode: one session's changed files over the detail pane.
type filesView struct {
	id     string // the pane shown, "" when closed
	dir    string // the pane's directory, for files outside any checkout
	list   []fileEntry
	multi  bool // files from more than one checkout, so names carry the checkout's
	loaded bool
	cur    int
	top    int // first row on screen
}

// load takes the listed files.
func (fv *filesView) load(list []fileEntry) {
	repos := map[string]bool{}
	for _, f := range list {
		if f.Repo != "" {
			repos[f.Repo] = true
		}
	}
	fv.list, fv.multi, fv.loaded = list, len(repos) > 1, true
}

// label names a file in the list and the diff title; it is unique within the list.
func (fv *filesView) label(f fileEntry) string {
	switch {
	case f.Repo == "":
		return relPath(f.Path, fv.dir)
	case fv.multi:
		return filepath.Base(f.Repo) + "/" + f.Path
	}
	return f.Path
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

// files lists what changed in each checkout since the session started, committed or not, then
// the other files the transcript says the agent edited.
func (liveBackend) files(p Pane) ([]fileEntry, error) {
	repos := sessionRepos(&p)
	if _, err := lookTool("git"); err != nil && len(repos) > 0 {
		return nil, err
	}
	var since time.Time
	if p.Sess != nil {
		since = p.Sess.Started
	}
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
	if failed > 0 && failed == len(repos) && (p.Sess == nil || len(p.Sess.Files) == 0) {
		return nil, errs[0]
	}
	roots := make([]string, 0, len(repos))
	for i, r := range repos {
		if errs[i] == nil {
			roots = append(roots, r.Root)
		}
	}
	out = append(out, editedElsewhere(p, out, roots)...)
	markOverlaps(out, p.Overlap)
	return out, nil
}

// editedElsewhere is what the transcript says the agent edited beyond the diffs already listed:
// files with no diff left, ignored ones, files outside any checkout and ones since removed.
func editedElsewhere(p Pane, listed []fileEntry, roots []string) []fileEntry {
	if p.Sess == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, f := range listed {
		seen[filepath.Join(f.Repo, f.Path)] = true
	}
	var out []fileEntry
	inRepo := map[string][]int{} // root → indexes in out of existing files, for check-ignore
	for _, f := range p.Sess.Files {
		abs := editedPath(f, p.Path)
		e := fileEntry{Path: abs, State: stateGone}
		// git reports checkout roots with symlinks resolved, as in macOS's /var → /private/var.
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs, e.State = resolved, stateOutside
		}
		if seen[abs] {
			continue
		}
		seen[abs] = true
		for _, r := range roots {
			if rel, ok := strings.CutPrefix(abs, r+string(filepath.Separator)); ok {
				e.Repo, e.Path = r, rel
				if e.State == stateOutside {
					e.State = stateUnchanged
					inRepo[r] = append(inRepo[r], len(out))
				}
				break
			}
		}
		out = append(out, e)
	}
	for root, idx := range inRepo {
		paths := make([]string, len(idx))
		for i, j := range idx {
			paths[i] = out[j].Path
		}
		ignored := ignoredIn(root, paths)
		for _, j := range idx {
			if ignored[out[j].Path] {
				out[j].State = stateIgnored
			}
		}
	}
	rank := map[string]int{stateUnchanged: 0, stateIgnored: 1, stateOutside: 2, stateGone: 3}
	slices.SortStableFunc(out, func(a, b fileEntry) int {
		if rank[a.State] != rank[b.State] {
			return rank[a.State] - rank[b.State]
		}
		return strings.Compare(filepath.Join(a.Repo, a.Path), filepath.Join(b.Repo, b.Path))
	})
	return out
}

// ignoredIn is which of paths, relative to root, the checkout ignores.
func ignoredIn(root string, paths []string) map[string]bool {
	// check-ignore exits 1 when none is ignored; its output is the ignored ones either way.
	out, _ := runCmd(root, "git", append([]string{"check-ignore", "--"}, paths...)...)
	res := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l != "" {
			res[l] = true
		}
	}
	return res
}

// fileText is a file outside git shown as it is now, up to 256 KB.
func fileText(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, 256<<10)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", err
	}
	if bytes.IndexByte(buf[:n], 0) >= 0 {
		return "binary file, not shown", nil
	}
	return string(buf[:n]), nil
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
		e := fileEntry{Repo: g.Root, Base: base, Path: f[2], State: stateCommitted}
		e.Added, e.Deleted = numstat(f[0]), numstat(f[1])
		if dirty[e.Path] {
			e.State = stateModified
		}
		out = append(out, e)
	}
	for _, path := range untracked {
		out = append(out, fileEntry{Repo: g.Root, Base: base, Path: path, Added: countLines(filepath.Join(g.Root, path)), State: stateNew})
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

// fileDiff is one file's diff against its base; a new file shows as all added, and a file with
// no diff says why, or shows its text when it is outside git.
func (liveBackend) fileDiff(f fileEntry) (string, error) {
	switch f.State {
	case stateUnchanged:
		return "no changes since the session started: merged into the base branch, or reverted", nil
	case stateGone:
		return "this file no longer exists: deleted, moved, or its worktree was removed", nil
	case stateOutside, stateIgnored:
		return fileText(filepath.Join(f.Repo, f.Path))
	}
	if f.State == stateNew {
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
	case p.Git == nil && len(p.Repos) == 0 && (p.Sess == nil || len(p.Sess.Files) == 0):
		m.note = "no edited files, and no git repository at " + shortPath(p.Path)
		return nil
	}
	m.files, m.diff, m.screenFull = filesView{id: p.ID, dir: p.Path}, diffMsg{}, false
	be, pane := m.be, *p
	return tea.Batch(func() tea.Msg {
		list, err := be.files(pane)
		return filesMsg{id: pane.ID, list: list, err: err}
	}, m.checkNotes(reviewKey(p)))
}

// updateFiles handles the keys that mean something else while the files are open. In the list
// the arrows pick a file; in a file's diff they scroll it and ←→ step to the next file.
func (m *model) updateFiles(k string) (bool, tea.Cmd) {
	page := max(m.h/2, 1)
	switch k {
	case "R":
		return true, m.reviewFile()
	case "v":
		if m.commentable() {
			m.marking, m.diffMark = !m.marking, m.diffCur
		}
		return true, nil
	case "c":
		if m.diff.id == "" {
			m.note = "open a file with enter, then c comments on the highlighted line"
			return true, nil
		}
		if m.commentable() {
			return true, m.startComment()
		}
		m.note = "nothing to comment on here"
		return true, nil
	}
	if m.commentable() {
		moves := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -page, "pgdown": page,
			"home": -len(m.diff.refs), "g": -len(m.diff.refs), "end": len(m.diff.refs), "G": len(m.diff.refs)}
		if d, ok := moves[k]; ok {
			m.moveCursor(d)
			return true, nil
		}
	}
	if m.diff.id != "" {
		switch k {
		case "up", "k":
			m.diffTop = max(m.diffTop-1, 0)
		case "down", "j":
			m.diffTop++ // diffBox clamps it to the end
		case "pgup":
			m.diffTop = max(m.diffTop-page, 0)
		case "pgdown":
			m.diffTop += page
		case "home", "g":
			m.diffTop = 0
		case "end", "G":
			m.diffTop = math.MaxInt32
		case "left", "h", "[":
			return true, m.moveFile(-1)
		case "right", "l", "]":
			return true, m.moveFile(1)
		case "enter", "d": // already open; only esc steps back
		case "esc":
			if m.marking {
				m.marking = false
				break
			}
			m.diff = diffMsg{}
		case "e":
			m.files, m.diff = filesView{}, diffMsg{}
		default:
			return false, nil
		}
		return true, nil
	}
	switch k {
	case "up", "k":
		return true, m.moveFile(-1)
	case "down", "j":
		return true, m.moveFile(1)
	case "pgup":
		return true, m.moveFile(-page)
	case "pgdown":
		return true, m.moveFile(page)
	case "home", "g":
		return true, m.moveFile(-len(m.files.list))
	case "end", "G":
		return true, m.moveFile(len(m.files.list))
	case "left", "right", "h", "l", "[", "]":
		return true, nil
	case "enter", "d":
		return true, m.openFileDiff()
	case "esc", "e":
		m.files = filesView{}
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
	id, label := m.files.id, m.files.label(f)
	m.diff, m.diffTop, m.diffCur, m.marking = diffMsg{id: id, path: label}, 0, 0, false
	be := m.be
	return func() tea.Msg {
		text, err := be.fileDiff(f)
		lines := diffLines(text)
		return diffMsg{id: id, path: label, lines: lines, refs: lineRefs(lines, f.State), err: err}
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
	adds, dels := 0, 0
	for _, f := range fv.list {
		if f.hasDiff() {
			adds, dels = adds+max(f.Added, 0), dels+max(f.Deleted, 0)
		}
	}
	title += fmt.Sprintf(" · %s · +%d −%d", countWord(len(fv.list), "file"), adds, dels)
	if n := len(m.drafts(reviewKey(p))); n > 0 {
		title += " · ● " + countWord(n, "comment")
	}
	if fv.cur < fv.top {
		fv.top = fv.cur
	}
	if fv.cur >= fv.top+room {
		fv.top = fv.cur - room + 1
	}
	fv.top = min(fv.top, max(len(fv.list)-room, 0))
	counts := func(f fileEntry) (plain, styled string) {
		switch {
		case !f.hasDiff():
			return "", ""
		case f.Added < 0:
			return "binary", dimStyle.Render("binary")
		}
		a, d := fmt.Sprintf("+%d", f.Added), fmt.Sprintf("−%d", f.Deleted)
		return a + " " + d, lipgloss.NewStyle().Foreground(statusColor[StWorking]).Render(a) + " " +
			lipgloss.NewStyle().Foreground(statusColor[StStuck]).Render(d)
	}
	width, cw := 0, 0
	for _, f := range fv.list {
		plain, _ := counts(f)
		width, cw = max(width, ansi.StringWidth(fv.label(f))), max(cw, ansi.StringWidth(plain))
	}
	width = min(width, max(w-24-cw, 10))
	stateStyle := map[string]lipgloss.Style{
		stateModified: lipgloss.NewStyle().Foreground(statusColor[StNeed]),
		stateNew:      lipgloss.NewStyle().Foreground(statusColor[StWorking]),
		stateGone:     lipgloss.NewStyle().Foreground(statusColor[StStuck]),
	}
	var rows []string
	for i := fv.top; i < min(fv.top+room, len(fv.list)); i++ {
		f := fv.list[i]
		plain, styled := counts(f)
		path := ansi.Truncate(fv.label(f), width, "…")
		path += strings.Repeat(" ", width-ansi.StringWidth(path))
		mark, style := "  ", lipgloss.NewStyle()
		if i == fv.cur {
			mark, style = "▶ ", titleStyle.Foreground(cAccent)
		}
		st, ok := stateStyle[f.State]
		if !ok {
			st = dimStyle
		}
		row := mark + style.Render(path) + "  " + styled + strings.Repeat(" ", cw-ansi.StringWidth(plain)) + "  " + st.Render(f.State)
		row += noteMarks(m.noteCounts(reviewKey(p), f, p.Path))
		if f.Overlap {
			row += lipgloss.NewStyle().Foreground(statusColor[StNeed]).Render("  ⚠ also edited elsewhere")
		}
		rows = append(rows, row)
	}
	return append([]string{""}, box(title, rows, w)...)
}
