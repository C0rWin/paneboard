package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// fileNote is a comment on one line of a file the session changed, kept until it is sent.
type fileNote struct {
	File string `json:"file"` // as the agent reads it: relative to the pane's directory, else ~/…
	Line int    `json:"line"`
	Old  bool   `json:"old,omitempty"` // a removed line, counted in the file before the change
	Code string `json:"code,omitempty"`
	Text string `json:"text"`
}

func (n fileNote) at(o fileNote) bool { return n.File == o.File && n.Line == o.Line && n.Old == o.Old }

// noteStore holds the unsent comments per session, keyed like the review rounds.
type noteStore map[string][]fileNote

func notesPath() string { return filepath.Join(filepath.Dir(actionsPath()), "comments.json") }

// loadNotes reads the store; a missing file is an empty store.
func loadNotes(path string) (noteStore, error) {
	s := noteStore{}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// storeNotes replaces one session's comments on disk, re-reading first so other dashboards'
// sessions survive.
func storeNotes(path, key string, list []fileNote) error {
	s, err := loadNotes(path)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		delete(s, key)
	} else {
		s[key] = list
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writePrivate(path, b)
}

func (liveBackend) notes() (noteStore, error) { return loadNotes(notesPath()) }

func (liveBackend) saveNotes(key string, list []fileNote) error {
	return storeNotes(notesPath(), key, list)
}

func (liveBackend) writeReview(path, text string) error {
	return writePrivate(path, []byte(text+"\n"))
}

// notePath names a listed file the way a comment on it shows to the agent.
func notePath(f fileEntry, dir string) string {
	return relPath(filepath.Join(f.Repo, f.Path), dir)
}

// lineRef is the file line a row of a shown diff stands for; Line 0 for the rows around them
// (headers, hunk marks, messages).
type lineRef struct {
	Line int
	Old  bool
	Code string
}

var hunkHead = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// lineRefs maps each row of a file's diff to its line, counting new lines on added and
// context rows and old ones on removed rows; a file shown whole maps row to row. Nil when no
// row is a line, as for the messages about files with no diff.
func lineRefs(lines []string, state string) []lineRef {
	refs := make([]lineRef, len(lines))
	found := false
	switch state {
	case stateOutside, stateIgnored:
		for i, l := range lines {
			if (i == len(lines)-1 && l == "") || i >= maxDiffLines {
				break
			}
			refs[i], found = lineRef{Line: i + 1, Code: l}, true
		}
	case stateCommitted, stateModified, stateNew:
		inHunk, old, cur := false, 0, 0
		for i, l := range lines {
			s := ansi.Strip(l)
			if h := hunkHead.FindStringSubmatch(s); h != nil {
				old, _ = strconv.Atoi(h[1])
				cur, _ = strconv.Atoi(h[2])
				inHunk = true
				continue
			}
			if !inHunk {
				continue
			}
			switch {
			case strings.HasPrefix(s, "+"):
				refs[i] = lineRef{Line: cur, Code: s[1:]}
				cur++
			case strings.HasPrefix(s, "-"):
				refs[i] = lineRef{Line: old, Old: true, Code: s[1:]}
				old++
			case strings.HasPrefix(s, " "):
				refs[i] = lineRef{Line: cur, Code: s[1:]}
				old, cur = old+1, cur+1
			case strings.HasPrefix(s, `\`): // "\ No newline at end of file"
				continue
			default:
				inHunk = false
				continue
			}
			found = true
		}
	}
	if !found {
		return nil
	}
	return refs
}

// notesText lays the comments out for the agent, by file and line.
func notesText(list []fileNote) string {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b fileNote) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	items := make([]reviewItem, len(list))
	for i, n := range list {
		items[i] = reviewItem{loc: n.File + ":" + strconv.Itoa(n.Line), old: n.Old, text: n.Text}
		if strings.TrimSpace(n.Code) != "" {
			items[i].snip = []string{n.Code}
		}
	}
	return layoutReview("Comments on the files you changed. Address each one, then tell me what you changed.", items, nil)
}

// notesPrefill is what the composer gets for the session's comments: the comments themselves,
// or a pointer to the file they are written to when long.
func (m *model) notesPrefill(p *Pane, list []fileNote) (string, error) {
	text := notesText(list)
	file := reviewFilePath(filepath.Join(filepath.Dir(actionsPath()), "reviews"), time.Now(), p.Target)
	prefill, toFile := reviewDelivery(text, file)
	if toFile {
		if err := m.be.writeReview(file, text); err != nil {
			return "", err
		}
	}
	return prefill, nil
}

// withNotes adds the session's unsent comments to a composer text, remembering to clear them
// once it is sent.
func (m *model) withNotes(p *Pane, text string) string {
	list := m.notes[reviewKey(p)]
	if len(list) == 0 {
		return text
	}
	prefill, err := m.notesPrefill(p, list)
	if err != nil {
		m.note = "comments: " + err.Error()
		return text
	}
	m.reply.notesKey = reviewKey(p)
	if text == "" {
		return prefill
	}
	return prefill + "\n\n" + text
}

// setNotes keeps one session's comments, in memory and on disk.
func (m *model) setNotes(key string, list []fileNote) error {
	if m.notes == nil {
		m.notes = noteStore{}
	}
	if len(list) == 0 {
		delete(m.notes, key)
	} else {
		m.notes[key] = list
	}
	return m.be.saveNotes(key, list)
}

// commentable says whether the open diff has a line cursor, which is when c can comment.
func (m *model) commentable() bool { return m.files.id != "" && len(m.diff.refs) > 0 }

// moveCursor moves the diff's line cursor by d rows to the nearest row that is a line; past the
// first or last one it scrolls the rows around them into view instead.
func (m *model) moveCursor(d int) {
	refs := m.diff.refs
	t := min(max(m.diffCur+d, 0), len(refs)-1)
	step := 1
	if d < 0 {
		step = -1
	}
	for i := t; i >= 0 && i < len(refs); i += step {
		if refs[i].Line > 0 {
			m.diffCur = i
			return
		}
	}
	if d < 0 {
		m.diffTop = 0
	} else {
		m.diffTop += max(d, 1)
	}
}

// firstRef is the first row of refs that is a line.
func firstRef(refs []lineRef) int {
	return max(slices.IndexFunc(refs, func(r lineRef) bool { return r.Line > 0 }), 0)
}

// startComment opens the comment input for the cursor's line, holding its comment if it has one.
func (m *model) startComment() tea.Cmd {
	p := m.pane(m.files.id)
	if p == nil || m.diffCur >= len(m.diff.refs) || m.files.cur >= len(m.files.list) {
		return nil
	}
	ref := m.diff.refs[m.diffCur]
	if ref.Line == 0 {
		m.note = "move to a line of the file to comment on it"
		return nil
	}
	m.noteFor = fileNote{File: notePath(m.files.list[m.files.cur], p.Path), Line: ref.Line, Old: ref.Old, Code: strings.TrimRight(ref.Code, " ")}
	text := ""
	if i := slices.IndexFunc(m.notes[reviewKey(p)], m.noteFor.at); i >= 0 {
		text = m.notes[reviewKey(p)][i].Text
	}
	cmd := m.startInput(modeComment, text)
	m.in.Width = max(m.w-ansi.StringWidth(m.noteFor.File)-50, 20)
	return cmd
}

// saveComment keeps the comment written for m.noteFor; an empty one deletes it.
func (m *model) saveComment(text string) {
	p := m.pane(m.files.id)
	if p == nil {
		m.note = "the session is gone"
		return
	}
	key := reviewKey(p)
	list := slices.Clone(m.notes[key])
	i := slices.IndexFunc(list, m.noteFor.at)
	switch {
	case text == "" && i < 0:
		return
	case text == "":
		list = slices.Delete(list, i, i+1)
	case i >= 0:
		list[i].Text = text
	default:
		n := m.noteFor
		n.Text = text
		list = append(list, n)
	}
	if err := m.setNotes(key, list); err != nil {
		m.note = "comments: " + err.Error()
		return
	}
	switch {
	case len(list) == 0:
		m.note = "comment deleted"
	case text == "":
		m.note = fmt.Sprintf("comment deleted · %s waiting, r sends them", countWord(len(list), "comment"))
	default:
		m.note = fmt.Sprintf("comment saved · %s waiting, r sends them", countWord(len(list), "comment"))
	}
}

// fileNotes is the open file's comments by the diff row they sit on.
func (m *model) fileNotes(p *Pane) map[int][]string {
	if !m.commentable() || m.files.cur >= len(m.files.list) {
		return nil
	}
	file := notePath(m.files.list[m.files.cur], p.Path)
	byLine := map[lineRef][]string{}
	for _, n := range m.notes[reviewKey(p)] {
		if n.File == file {
			k := lineRef{Line: n.Line, Old: n.Old}
			byLine[k] = append(byLine[k], n.Text)
		}
	}
	if len(byLine) == 0 {
		return nil
	}
	out := map[int][]string{}
	for i, r := range m.diff.refs {
		if t := byLine[lineRef{Line: r.Line, Old: r.Old}]; r.Line > 0 && t != nil {
			out[i] = t
		}
	}
	return out
}

// reviewFile opens tuicr on the highlighted file, at the cursor's line when its diff is open:
// the session's range limited to the file when git has a diff for it, else the file as it is.
func (m *model) reviewFile() tea.Cmd {
	p := m.pane(m.files.id)
	if p == nil || m.files.cur >= len(m.files.list) {
		return nil
	}
	f := m.files.list[m.files.cur]
	if err := m.be.reviewReady(); err != nil {
		m.note = "review is off: " + err.Error()
		return nil
	}
	if f.State == stateGone {
		m.note = "this file no longer exists"
		return nil
	}
	key := reviewKey(p)
	job := reviewJob{pane: p.ID, target: p.Target, key: key, dir: f.Repo, sent: m.reviews.sent(key)}
	r := reviewRange{File: filepath.Join(f.Repo, f.Path), Work: true}
	if f.State == stateCommitted || f.State == stateModified {
		var started time.Time
		if p.Sess != nil {
			started = p.Sess.Started
		}
		g, err := m.be.repoState(f.Repo, started)
		if err != nil {
			m.note = "review: " + err.Error()
			return nil
		}
		if head, _, err := m.be.reviewHead(g.Root, ""); err == nil {
			job.head = head
		}
		if rng, ok := sessionRange(g); ok {
			r, job.dir = rng, g.Root
			r.Path = f.Path
		}
	}
	if job.dir == "" {
		job.dir = filepath.Dir(r.File) // where tuicr keeps a review of a file outside git
	}
	if m.diff.id != "" && m.diffCur < len(m.diff.refs) {
		if ref := m.diff.refs[m.diffCur]; ref.Line > 0 && !ref.Old {
			r.Line = ref.Line
		}
	}
	m.review = reviewChoice{job: job}
	return m.launchReview(r, true, "")
}
