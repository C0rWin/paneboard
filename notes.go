package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// fileNote is a comment on a line or a range of lines of a file the session changed: a draft
// until it is sent, then kept to show whether the agent changed what it is about.
type fileNote struct {
	ID     string    `json:"id,omitempty"`
	File   string    `json:"file"` // as the agent reads it: relative to the pane's directory, else ~/…
	Abs    string    `json:"abs,omitempty"`
	Line   int       `json:"line"`
	End    int       `json:"end,omitempty"` // the range's last line
	Old    bool      `json:"old,omitempty"` // removed lines, counted in the file before the change
	Code   string    `json:"code,omitempty"`
	Text   string    `json:"text"`
	Snap   []string  `json:"snap,omitempty"` // the file's lines around it when written
	SnapAt int       `json:"snap_at,omitempty"`
	Sent   time.Time `json:"sent,omitzero"`
	Msg    string    `json:"msg,omitempty"` // on the agent's plan or reply instead of a file; Code quotes it
}

// id names the comment; comments from 0.7.0 have none and are told apart by place.
func (n fileNote) id() string {
	return cmp.Or(n.ID, n.File+":"+strconv.Itoa(n.Line)+":"+strconv.FormatBool(n.Old))
}

func (n fileNote) draft() bool { return n.Sent.IsZero() }

func (n fileNote) last() int { return max(n.End, n.Line) }

func (n fileNote) loc() string {
	if n.Msg != "" {
		return "your " + n.Msg
	}
	s := n.File + ":" + strconv.Itoa(n.Line)
	if n.End > n.Line {
		s += "-" + strconv.Itoa(n.End)
	}
	return s
}

func (n fileNote) sameLines(o fileNote) bool {
	if n.Msg != "" || o.Msg != "" {
		return n.Msg == o.Msg && n.Code == o.Code // the message may have moved on; the quote has not
	}
	return n.File == o.File && n.Line == o.Line && n.last() == o.last() && n.Old == o.Old
}

// noteStore holds the comments per session, keyed like the review rounds.
type noteStore map[string][]fileNote

// noteState is what became of a sent comment's lines.
type noteState struct {
	Changed bool // the lines around it are gone from the file, or the file is
	Line    int  // where its first line is now, while unchanged
}

type noteStateMsg struct{ states map[string]noteState }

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

// fileLines reads a file to compare with a comment's lines; tabs expand as in a shown diff.
func (liveBackend) fileLines(path string) ([]string, error) {
	if fi, err := os.Stat(path); err != nil {
		return nil, err
	} else if fi.Size() > 4<<20 {
		return nil, fmt.Errorf("%s is too large to compare", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"), nil
}

// sameText compares lines as a diff shows them: tabs as four spaces, trailing blanks dropped.
func sameText(a, b string) bool { return normLine(a) == normLine(b) }

func normLine(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\t", "    "), " \r") }

// snapshot is the new side's lines around comment n on rows lo..hi of a diff, from the line
// before to the line after; around removed lines, the lines on either side of them. Nil when
// they do not sit in one run of lines, as across two hunks.
func snapshot(refs []lineRef, n fileNote, lo, hi int) (snap []string, at int) {
	lines := map[int]string{}
	for _, r := range refs {
		if r.Line > 0 && !r.Old {
			lines[r.Line] = normLine(r.Code)
		}
	}
	// near is the closest new-side line from row i stepping by d, within its hunk.
	near := func(i, d int) int {
		for ; i >= 0 && i < len(refs) && refs[i].Line > 0; i += d {
			if !refs[i].Old {
				return refs[i].Line
			}
		}
		return 0
	}
	first, last := n.Line, n.last()
	if n.Old {
		top, bottom := -1, -1
		for i := lo; i <= hi; i++ {
			if refs[i].Line > 0 && refs[i].Old {
				if top < 0 {
					top = i
				}
				bottom = i
			}
		}
		first, last = near(top, -1), near(bottom, 1)
		if first == 0 || last == 0 {
			first, last = max(first, last), max(first, last)
		}
	} else {
		if _, ok := lines[first-1]; ok {
			first--
		}
		if _, ok := lines[last+1]; ok {
			last++
		}
	}
	if first == 0 {
		return nil, 0
	}
	blank := true
	for l := first; l <= last; l++ {
		s, ok := lines[l]
		if !ok {
			return nil, 0
		}
		snap, blank = append(snap, s), blank && s == ""
	}
	if blank {
		return nil, 0 // blank lines alone match anywhere
	}
	return snap, first
}

// locate finds a sent comment's snapshot in the file as it is now, nearest where it was; when it
// is gone the agent changed those lines. False for a comment with nothing to compare.
func locate(n fileNote, cur []string) (noteState, bool) {
	if len(n.Snap) == 0 {
		return noteState{}, false
	}
	best := -1
	for i := 0; i+len(n.Snap) <= len(cur); i++ {
		if !slices.EqualFunc(cur[i:i+len(n.Snap)], n.Snap, sameText) {
			continue
		}
		if best < 0 || abs(i+1-n.SnapAt) < abs(best+1-n.SnapAt) {
			best = i
		}
	}
	if best < 0 {
		return noteState{Changed: true}, true
	}
	return noteState{Line: n.Line + best + 1 - n.SnapAt}, true
}

func abs(n int) int { return max(n, -n) }

// checkNotes reads the files of a session's sent comments to tell which ones the agent changed.
func (m *model) checkNotes(key string) tea.Cmd {
	var sent []fileNote
	for _, n := range m.notes[key] {
		if !n.draft() && n.Abs != "" {
			sent = append(sent, n)
		}
	}
	if m.notesChecked == nil {
		m.notesChecked = map[string]time.Time{}
	}
	m.notesChecked[key] = time.Now()
	if len(sent) == 0 {
		return nil
	}
	be := m.be
	return func() tea.Msg {
		files, states := map[string][]string{}, map[string]noteState{}
		for _, n := range sent {
			cur, read := files[n.Abs]
			if !read {
				var err error
				cur, err = be.fileLines(n.Abs)
				if errors.Is(err, fs.ErrNotExist) {
					cur = []string{} // the file is gone: every comment on it was dealt with
				}
				files[n.Abs] = cur
			}
			if cur == nil {
				continue
			}
			if st, ok := locate(n, cur); ok {
				states[n.id()] = st
			}
		}
		return noteStateMsg{states}
	}
}

// markSent turns the session's drafts into sent comments, dropping earlier ones the agent has
// since changed.
func (m *model) markSent(key string) error {
	now := time.Now()
	var keep []fileNote
	for _, n := range m.notes[key] {
		switch {
		case n.draft() && n.Msg != "":
			continue // nothing in a file to follow
		case n.draft():
			n.Sent = now
		case m.noteState[n.id()].Changed:
			continue
		}
		keep = append(keep, n)
	}
	return m.setNotes(key, keep)
}

// drafts is the session's comments not sent yet.
func (m *model) drafts(key string) []fileNote {
	var out []fileNote
	for _, n := range m.notes[key] {
		if n.draft() {
			out = append(out, n)
		}
	}
	return out
}

// sentSummary counts the session's sent comments by what became of them, and when the last went.
func (m *model) sentSummary(key string) (changed, open, unknown int, at time.Time) {
	for _, n := range m.notes[key] {
		if n.draft() {
			continue
		}
		if n.Sent.After(at) {
			at = n.Sent
		}
		switch st, ok := m.noteState[n.id()]; {
		case !ok:
			unknown++
		case st.Changed:
			changed++
		default:
			open++
		}
	}
	return changed, open, unknown, at
}

// notePath names a listed file the way a comment on it shows to the agent.
func notePath(f fileEntry, dir string) string {
	return relPath(filepath.Join(f.Repo, f.Path), dir)
}

// lineRef is the file line a row of a shown diff stands for; Line 0 for the rows around them
// (headers, hunk marks, messages). In the agent's message Part says plan or reply.
type lineRef struct {
	Line int
	Old  bool
	Code string
	Part string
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

// notesText lays the comments out for the agent: on its message first, then by file and line.
func notesText(list []fileNote) string {
	part := map[string]int{msgPlan: 0, msgReply: 1, "": 2}
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b fileNote) int {
		return cmp.Or(cmp.Compare(part[a.Msg], part[b.Msg]), strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	items := make([]reviewItem, len(list))
	onFiles, onMsg := 0, 0
	for i, n := range list {
		items[i] = reviewItem{loc: n.loc(), old: n.Old, text: n.Text}
		if n.Msg != "" {
			items[i].loc, items[i].quote = "On "+n.loc(), true
			onMsg++
		} else {
			onFiles++
		}
		if strings.TrimSpace(n.Code) != "" {
			items[i].snip = strings.Split(n.Code, "\n")
		}
		if len(items[i].snip) > reviewSnippetLines {
			items[i].snip = append(items[i].snip[:reviewSnippetLines:reviewSnippetLines], "…")
		}
	}
	intro := "Comments on the files you changed. Address each one, then tell me what you changed."
	switch {
	case onFiles == 0:
		intro = "Comments on your last message. Address each one."
	case onMsg > 0:
		intro = "Comments on your last message and the files you changed. Address each one, then tell me what you changed."
	}
	return layoutReview(intro, items, nil)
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

// withNotes adds the session's unsent comments to a composer text, remembering to mark them
// sent once it is.
func (m *model) withNotes(p *Pane, text string) string {
	list := m.drafts(reviewKey(p))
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

// commentable says whether the open diff or message has a line cursor, which is when c can
// comment.
func (m *model) commentable() bool {
	return (m.files.id != "" || m.diff.msg) && len(m.diff.refs) > 0
}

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

// selection is the rows a comment is about: the marked range, or the cursor's row.
func (m *model) selection() (lo, hi int) {
	if !m.marking {
		return m.diffCur, m.diffCur
	}
	return min(m.diffMark, m.diffCur), max(m.diffMark, m.diffCur)
}

// noteAt is a new comment on rows lo..hi: on the new side when any of them is a new line, so a
// range over a change takes its result; the removed lines alone otherwise.
func noteAt(refs []lineRef, lo, hi int) (fileNote, bool) {
	var n fileNote
	var code []string
	old := !slices.ContainsFunc(refs[lo:hi+1], func(r lineRef) bool { return r.Line > 0 && !r.Old })
	for _, r := range refs[lo : hi+1] {
		if r.Line == 0 || r.Old != old {
			continue
		}
		if n.Line == 0 {
			n.Line = r.Line
		}
		n.End, code = r.Line, append(code, strings.TrimRight(r.Code, " "))
	}
	if n.Line == 0 {
		return n, false
	}
	if n.End == n.Line {
		n.End = 0
	}
	n.Old, n.Code = old, strings.Join(code, "\n")
	n.Snap, n.SnapAt = snapshot(refs, n, lo, hi)
	return n, true
}

// startComment opens the comment editor for the selected lines, holding their comment if they
// have one.
func (m *model) startComment() tea.Cmd {
	p := m.pane(m.diff.id)
	if p == nil || m.diffCur >= len(m.diff.refs) {
		return nil
	}
	lo, hi := m.selection()
	var n fileNote
	if m.diff.msg {
		var why string
		if n, why = msgNoteAt(m.diff.refs, lo, hi); why != "" {
			m.note = why
			return nil
		}
	} else {
		var ok bool
		if n, ok = noteAt(m.diff.refs, lo, hi); !ok || m.files.cur >= len(m.files.list) {
			m.note = "move to a line of the file to comment on it"
			return nil
		}
		f := m.files.list[m.files.cur]
		n.File, n.Abs = notePath(f, p.Path), filepath.Join(f.Repo, f.Path)
	}
	m.noteFor = n
	m.cta.Reset()
	for _, d := range m.drafts(reviewKey(p)) {
		if d.sameLines(n) {
			m.noteFor.ID = d.ID
			m.cta.SetValue(d.Text)
		}
	}
	m.mode, m.note = modeComment, ""
	return m.cta.Focus()
}

func (m *model) updateComment(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeList
		m.cta.Blur()
		return m, nil
	case "enter":
		m.mode = modeList
		m.cta.Blur()
		m.saveComment(strings.TrimSpace(m.cta.Value()))
		return m, nil
	}
	var cmd tea.Cmd
	m.cta, cmd = m.cta.Update(msg)
	return m, cmd
}

// saveComment keeps the comment written for m.noteFor; an empty one deletes it.
func (m *model) saveComment(text string) {
	p := m.pane(m.diff.id)
	if p == nil {
		m.note = "the session is gone"
		return
	}
	m.marking = false
	key := reviewKey(p)
	list := slices.Clone(m.notes[key])
	i := slices.IndexFunc(list, func(n fileNote) bool { return n.draft() && n.sameLines(m.noteFor) })
	switch {
	case text == "" && i < 0:
		return
	case text == "":
		list = slices.Delete(list, i, i+1)
	case i >= 0:
		list[i].Text = text
	default:
		n := m.noteFor
		n.ID, n.Text = strconv.FormatInt(time.Now().UnixNano(), 36), text
		list = append(list, n)
	}
	if err := m.setNotes(key, list); err != nil {
		m.note = "comments: " + err.Error()
		return
	}
	switch left := len(m.drafts(key)); {
	case left == 0:
		m.note = "comment deleted"
	case text == "":
		m.note = fmt.Sprintf("comment deleted · %s waiting, r sends them", countWord(left, "comment"))
	default:
		m.note = fmt.Sprintf("comment saved · %s waiting, r sends them", countWord(left, "comment"))
	}
}

// Kinds of comment under a line of a file's diff.
const (
	noteDraft   = iota
	noteChanged // sent, and the agent changed its lines
	noteOpen    // sent, its lines as they were
	noteSent    // sent, nothing to compare
)

type noteRow struct {
	kind int
	text string
}

// fileNotes is the open file's comments by the diff row they sit under: the last of their
// lines, or where those lines moved to.
func (m *model) fileNotes(p *Pane) map[int][]noteRow {
	if !m.commentable() || m.files.cur >= len(m.files.list) {
		return nil
	}
	file := notePath(m.files.list[m.files.cur], p.Path)
	rows := map[lineRef]int{}
	for i, r := range m.diff.refs {
		if r.Line > 0 {
			rows[lineRef{Line: r.Line, Old: r.Old}] = i
		}
	}
	var out map[int][]noteRow
	for _, n := range m.notes[reviewKey(p)] {
		if n.File != file {
			continue
		}
		kind, last := noteDraft, n.last()
		if !n.draft() {
			switch st, ok := m.noteState[n.id()]; {
			case !ok:
				kind = noteSent
			case st.Changed:
				kind = noteChanged
			default:
				kind = noteOpen
				if !n.Old {
					last += st.Line - n.Line
				}
			}
		}
		if i, ok := rows[lineRef{Line: last, Old: n.Old}]; ok {
			if out == nil {
				out = map[int][]noteRow{}
			}
			out[i] = append(out[i], noteRow{kind, n.Text})
		}
	}
	return out
}

const notesCheckEvery = 3 * time.Second

// noteMark is how a comment of a kind shows: drafts in the accent, sent ones green once the
// agent changed their lines and amber while it has not.
func noteMark(kind int) (string, lipgloss.Style) {
	switch kind {
	case noteChanged:
		return "✓", lipgloss.NewStyle().Foreground(statusColor[StWorking])
	case noteOpen:
		return "○", lipgloss.NewStyle().Foreground(statusColor[StNeed])
	case noteSent:
		return "·", dimStyle
	}
	return "●", lipgloss.NewStyle().Foreground(cAccent)
}

// noteMarks counts a file's comments by kind, for its row in the list.
func noteMarks(drafts, changed, open int) string {
	var s string
	for _, c := range [][2]int{{noteDraft, drafts}, {noteChanged, changed}, {noteOpen, open}} {
		if c[1] > 0 {
			mark, st := noteMark(c[0])
			s += st.Render(fmt.Sprintf("  %s %d", mark, c[1]))
		}
	}
	return s
}

// noteCounts is the session's comments on f: drafts, and sent ones changed or not.
func (m *model) noteCounts(key string, f fileEntry, dir string) (drafts, changed, open int) {
	file := notePath(f, dir)
	for _, n := range m.notes[key] {
		if n.File != file {
			continue
		}
		switch st, ok := m.noteState[n.id()]; {
		case n.draft():
			drafts++
		case ok && st.Changed:
			changed++
		case ok:
			open++
		}
	}
	return drafts, changed, open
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
