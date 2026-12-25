package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	reviewInlineLines  = 40 // longer reviews go to a file the agent reads
	reviewSnippetLines = 6
	reviewPickSlack    = 2 * time.Second
)

// reviewRange is what tuicr shows: Commits commits after Base, plus the working tree when Work,
// limited to Path; or File alone as it is now. Line is where its cursor starts.
type reviewRange struct {
	Base    string
	Commits int
	Work    bool
	Path    string // relative to the checkout
	File    string // absolute; a file reviewed as it is, without a diff
	Line    int
}

func (r reviewRange) args() []string {
	var a []string
	switch {
	case r.File != "":
		a = append(a, "--file", r.File)
	default:
		if r.Commits > 0 {
			a = append(a, "-r", r.Base+"..HEAD")
		}
		if r.Work {
			a = append(a, "-w")
		}
		if r.Path != "" {
			a = append(a, "-p", r.Path)
		}
	}
	if r.Line > 0 {
		a = append(a, "--line", strconv.Itoa(r.Line))
	}
	return a
}

// scope is the file a review is limited to, "" for the whole range.
func (r reviewRange) scope() string { return cmp.Or(r.File, r.Path) }

// oldRev is the revision the old side of the diff comes from.
func (r reviewRange) oldRev() string {
	if r.Commits > 0 {
		return r.Base
	}
	return "HEAD"
}

func (r reviewRange) String() string {
	if r.File != "" {
		return "the file " + shortPath(r.File)
	}
	var parts []string
	if r.Commits > 0 {
		parts = append(parts, plural(r.Commits, "commit")+" since "+shortRev(r.Base))
	}
	if r.Work {
		parts = append(parts, "uncommitted changes")
	}
	s := strings.Join(parts, " + ")
	if r.Path != "" {
		s += " in " + r.Path
	}
	return s
}

// rangeSince reviews commits after base plus the dirty working tree; false when that is nothing.
func rangeSince(base string, commits int, dirty bool) (reviewRange, bool) {
	if base == "" {
		commits = 0
	}
	r := reviewRange{Base: base, Commits: commits, Work: dirty}
	if commits == 0 {
		r.Base = ""
	}
	return r, r.Commits > 0 || r.Work
}

// sessionRange is everything the session changed: its commits and what is still uncommitted.
func sessionRange(g *GitInfo) (reviewRange, bool) {
	return rangeSince(g.SessionBase, g.Commits, g.Dirty > 0)
}

// newRange is what came after the last review round, whose HEAD was lastHead.
func newRange(g *GitInfo, lastHead, head string, commits int) (reviewRange, bool) {
	if head == lastHead {
		commits = 0
	}
	return rangeSince(lastHead, commits, g.Dirty > 0)
}

// reviewRound is one review sent to an agent.
type reviewRound struct {
	Head     string    `json:"head"`
	Base     string    `json:"base"`
	At       time.Time `json:"at"`
	Comments int       `json:"comments"`
	IDs      []string  `json:"ids"`
	File     string    `json:"file"`
	Repo     string    `json:"repo,omitempty"`  // checkout reviewed; a session may edit several
	Scope    string    `json:"scope,omitempty"` // the one file reviewed, "" for the whole range
}

type reviewLog struct {
	Rounds []reviewRound `json:"rounds"`
}

// reviewStore holds the rounds per session transcript (pane path without one).
type reviewStore map[string]*reviewLog

func reviewKey(p *Pane) string {
	if p.Sess != nil && p.Sess.File != "" {
		return p.Sess.File
	}
	return p.Path
}

// last is the session's latest round over all of repo; rounds recorded without a repo match
// any, and a round on one file reviewed only that file.
func (s reviewStore) last(key, repo string) *reviewRound {
	if l := s[key]; l != nil {
		for i := len(l.Rounds) - 1; i >= 0; i-- {
			if r := &l.Rounds[i]; r.Scope == "" && (r.Repo == repo || r.Repo == "") {
				return r
			}
		}
	}
	return nil
}

func (s reviewStore) sent(key string) map[string]bool {
	ids := map[string]bool{}
	if l := s[key]; l != nil {
		for _, r := range l.Rounds {
			for _, id := range r.IDs {
				ids[id] = true
			}
		}
	}
	return ids
}

func (s reviewStore) add(key string, r reviewRound) {
	if s[key] == nil {
		s[key] = &reviewLog{}
	}
	s[key].Rounds = append(s[key].Rounds, r)
}

func reviewsPath() string { return filepath.Join(filepath.Dir(actionsPath()), "reviews.json") }

// loadReviews reads the store; a missing file is an empty store.
func loadReviews(path string) (reviewStore, error) {
	s := reviewStore{}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// addReviewRound appends r on disk, re-reading first so other dashboards' rounds survive.
func addReviewRound(path, key string, r reviewRound) error {
	s, err := loadReviews(path)
	if err != nil {
		return err
	}
	s.add(key, r)
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writePrivate(path, b)
}

// tuicrSession is one entry of `tuicr review list`.
type tuicrSession struct {
	Slug         string    `json:"slug"`
	Kind         string    `json:"kind"`
	Path         string    `json:"path"`
	UpdatedAt    time.Time `json:"updated_at"`
	CommentCount int       `json:"comment_count"`
	Active       bool      `json:"active"`
}

// tuicrComment is one entry of `tuicr review comments`; null fields read as zero values.
type tuicrComment struct {
	ID             string    `json:"id"`
	Location       string    `json:"location"`
	Path           string    `json:"path"`
	StartLine      int       `json:"start_line"`
	EndLine        int       `json:"end_line"`
	Side           string    `json:"side"`
	CommentType    string    `json:"comment_type"`
	Author         string    `json:"author"`
	LifecycleState string    `json:"lifecycle_state"`
	CreatedAt      time.Time `json:"created_at"`
	Content        string    `json:"content"`
}

func parseTuicrSessions(b []byte) ([]tuicrSession, error) {
	var s []tuicrSession
	err := json.Unmarshal(b, &s)
	return s, err
}

func parseTuicrComments(b []byte) ([]tuicrComment, error) {
	var c []tuicrComment
	err := json.Unmarshal(b, &c)
	return c, err
}

// pickTuicrSession is the local session saved during this launch, newest first.
func pickTuicrSession(list []tuicrSession, launched time.Time) (tuicrSession, bool) {
	var best tuicrSession
	found := false
	for _, s := range list {
		if s.Kind != "local" || s.UpdatedAt.Before(launched.Add(-reviewPickSlack)) {
			continue
		}
		if !found || s.UpdatedAt.After(best.UpdatedAt) {
			best, found = s, true
		}
	}
	return best, found
}

// newComments drops comments already sent in an earlier round.
func newComments(cs []tuicrComment, sent map[string]bool) []tuicrComment {
	var out []tuicrComment
	for _, c := range cs {
		if !sent[c.ID] && strings.TrimSpace(c.Content) != "" {
			out = append(out, c)
		}
	}
	return out
}

// fileLines returns a file's lines on the old (before) or new side; nil when it is missing.
type fileLines func(old bool, path string) []string

// buildReview lays out the comments as markdown: file comments by path and line, review-level
// ones last as "Overall:" paragraphs.
func buildReview(r reviewRange, cs []tuicrComment, lines fileLines) string {
	var files, overall []tuicrComment
	for _, c := range cs {
		if c.Path == "" {
			overall = append(overall, c)
		} else {
			files = append(files, c)
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].Path != files[j].Path {
			return files[i].Path < files[j].Path
		}
		return files[i].StartLine < files[j].StartLine
	})
	cache := map[string][]string{}
	get := func(old bool, path string) []string {
		k := strconv.FormatBool(old) + "\x00" + path
		if l, ok := cache[k]; ok {
			return l
		}
		l := lines(old, path)
		cache[k] = l
		return l
	}
	items := make([]reviewItem, len(files))
	for i, c := range files {
		loc := c.Path
		if c.StartLine > 0 {
			loc += ":" + strconv.Itoa(c.StartLine)
			if c.EndLine > c.StartLine {
				loc += "-" + strconv.Itoa(c.EndLine)
			}
		}
		old := c.Side == "old"
		items[i] = reviewItem{loc: loc, old: old, text: typeTag(c) + strings.TrimSpace(c.Content)}
		if c.StartLine > 0 {
			items[i].snip = snippet(get(old, c.Path), c.StartLine, max(c.EndLine, c.StartLine))
		}
	}
	notes := make([]string, len(overall))
	for i, c := range overall {
		notes[i] = typeTag(c) + strings.TrimSpace(c.Content)
	}
	return layoutReview(fmt.Sprintf("Code review of your changes (%s). Address each comment, then tell me what you changed.", r), items, notes)
}

// reviewItem is one comment on a file: where, what it says, and the code it is about.
type reviewItem struct {
	loc   string // path, path:line or path:start-end
	old   bool   // about the code before the change
	text  string
	snip  []string
	quote bool // snip is the agent's own words, quoted before the comment
}

// layoutReview is the text the agent gets: intro, the numbered file comments with their code,
// then the overall ones.
func layoutReview(intro string, items []reviewItem, overall []string) string {
	var b strings.Builder
	b.WriteString(intro + "\n")
	if len(items) > 0 {
		b.WriteString("\n")
	}
	for i, it := range items {
		head := fmt.Sprintf("%d. ", i+1)
		indent := strings.Repeat(" ", len(head))
		if it.quote {
			b.WriteString(head + it.loc + ":\n")
			for _, l := range it.snip {
				b.WriteString(strings.TrimRight(indent+"> "+l, " \t") + "\n")
			}
			b.WriteString(indent + indentRest(it.text, indent) + "\n")
			continue
		}
		b.WriteString(head + "`" + it.loc + "`")
		if it.old {
			b.WriteString(" (before your change)")
		}
		b.WriteString(": " + indentRest(it.text, indent) + "\n")
		if len(it.snip) > 0 {
			b.WriteString(indent + "```\n")
			for _, l := range it.snip {
				b.WriteString(strings.TrimRight(indent+l, " \t") + "\n")
			}
			b.WriteString(indent + "```\n")
		}
	}
	for _, o := range overall {
		b.WriteString("\nOverall: " + o + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func typeTag(c tuicrComment) string {
	if c.CommentType == "" || c.CommentType == "none" {
		return ""
	}
	return "[" + strings.ToUpper(c.CommentType) + "] "
}

// indentRest indents every line after the first so a multi-line comment stays in its list item.
func indentRest(s, indent string) string {
	return strings.ReplaceAll(s, "\n", "\n"+indent)
}

// snippet is lines start..end (1-based), at most reviewSnippetLines, nil when out of range.
func snippet(lines []string, start, end int) []string {
	if start < 1 || start > len(lines) {
		return nil
	}
	end = min(end, len(lines))
	if end-start+1 > reviewSnippetLines {
		return append(append([]string(nil), lines[start-1:start-1+reviewSnippetLines]...), "…")
	}
	return lines[start-1 : end]
}

// reviewFilePath names the file a long review is written to.
func reviewFilePath(dir string, now time.Time, target string) string {
	name := strings.NewReplacer(":", "-", ".", "-").Replace(target)
	return filepath.Join(dir, now.Format("20060102-150405")+"-"+name+".md")
}

// reviewDelivery is what goes into the composer: the review itself when short, else a pointer
// to file, which then has to hold the text.
func reviewDelivery(text, file string) (prefill string, toFile bool) {
	if strings.Count(text, "\n")+1 <= reviewInlineLines {
		return text, false
	}
	return "Please read the code review in " + file + " and address every comment, then tell me what you changed.", true
}

// reviewJob is a launched tuicr run, carried until its comments are sent.
type reviewJob struct {
	pane, target, key string
	dir               string
	rng               reviewRange
	head              string
	started           time.Time
	sent              map[string]bool
}

// reviewResult is a finished tuicr run: the text for the agent and the round to record on send.
type reviewResult struct {
	text    string // the full review, also when prefill only points to its file
	prefill string
	round   reviewRound
}

type reviewExitMsg struct{ err error }

type reviewMsg struct {
	job reviewJob
	res reviewResult
	err error
}

// reviewReady says why R cannot run, before anything is asked or read.
func (liveBackend) reviewReady() error {
	if _, err := lookTool("git"); err != nil {
		return err
	}
	_, err := lookTool("tuicr")
	return err
}

func (liveBackend) repoState(dir string, since time.Time) (*GitInfo, error) {
	return repoState(dir, since)
}

func (liveBackend) reviewHead(dir, since string) (string, int, error) {
	out, err := runCmd(dir, "git", "rev-parse", "HEAD")
	if err != nil {
		return "", 0, nil // a repository without commits: only the working tree to review
	}
	head := strings.TrimSpace(string(out))
	if since == "" || since == head {
		return head, 0, nil
	}
	out, err = runCmd(dir, "git", "rev-list", "--count", since+"..HEAD")
	if err != nil {
		return head, 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	return head, n, err
}

func (liveBackend) reviewCmd(dir string, args []string) (*exec.Cmd, error) {
	bin, err := lookTool("tuicr")
	if err != nil {
		return nil, err
	}
	// tuicr's default follows the macOS appearance, not the terminal it draws in.
	appearance := "light"
	if darkTheme {
		appearance = "dark"
	}
	cmd := exec.Command(bin, append([]string{"--no-update-check", "--appearance", appearance}, args...)...)
	cmd.Dir = dir
	return cmd, nil
}

// collectReview reads the comments of the tuicr session job saved and builds the review.
func (liveBackend) collectReview(job reviewJob) (reviewResult, error) {
	out, err := runCmd(job.dir, "tuicr", "review", "list", "--repo", job.dir)
	if err != nil {
		return reviewResult{}, err
	}
	list, err := parseTuicrSessions(out)
	if err != nil {
		return reviewResult{}, fmt.Errorf("tuicr review list: %w", err)
	}
	s, ok := pickTuicrSession(list, job.started)
	if !ok {
		return reviewResult{}, nil
	}
	if out, err = runCmd(job.dir, "tuicr", "review", "comments", "--session", s.Path); err != nil {
		return reviewResult{}, err
	}
	all, err := parseTuicrComments(out)
	if err != nil {
		return reviewResult{}, fmt.Errorf("tuicr review comments: %w", err)
	}
	cs := newComments(all, job.sent)
	if len(cs) == 0 {
		return reviewResult{}, nil
	}
	text := buildReview(job.rng, cs, gitFileLines(job.dir, job.rng))
	now := time.Now()
	file := reviewFilePath(filepath.Join(filepath.Dir(actionsPath()), "reviews"), now, job.target)
	prefill, toFile := reviewDelivery(text, file)
	if toFile {
		if err := writePrivate(file, []byte(text+"\n")); err != nil {
			return reviewResult{}, err
		}
	} else {
		file = ""
	}
	ids := make([]string, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
	}
	round := reviewRound{Head: job.head, Base: job.rng.Base, At: now, Comments: len(cs), IDs: ids, File: file, Scope: job.rng.scope()}
	return reviewResult{text: text, prefill: prefill, round: round}, nil
}

// gitFileLines reads the new side from the working tree when r includes it, else HEAD; the old
// side from the range base.
func gitFileLines(dir string, r reviewRange) fileLines {
	return func(old bool, path string) []string {
		var b []byte
		var err error
		switch {
		case old:
			b, err = runCmd(dir, "git", "show", r.oldRev()+":"+path)
		case r.Work:
			b, err = os.ReadFile(filepath.Join(dir, path))
		default:
			b, err = runCmd(dir, "git", "show", "HEAD:"+path)
		}
		if err != nil {
			return nil
		}
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
}

func (liveBackend) reviews() (reviewStore, error) { return loadReviews(reviewsPath()) }

func (liveBackend) saveReview(key string, r reviewRound) error {
	return addReviewRound(reviewsPath(), key, r)
}
