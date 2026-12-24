package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestReviewRanges(t *testing.T) {
	base, last, head := "3b9e0c41d2f7a8e5", "5c6d7e8f9a0b1c2d", "9a41c07e5b2d3f8e"
	for _, tc := range []struct {
		name string
		r    reviewRange
		ok   bool
		args string
		desc string
	}{
		{"first round, commits and dirty", must(sessionRange(&GitInfo{SessionBase: base, Commits: 3, Dirty: 2})), true,
			"-r 3b9e0c41d2f7a8e5..HEAD -w", "3 commits since 3b9e0c4 + uncommitted changes"},
		{"first round, commits only", must(sessionRange(&GitInfo{SessionBase: base, Commits: 1})), true,
			"-r 3b9e0c41d2f7a8e5..HEAD", "1 commit since 3b9e0c4"},
		{"later round, new commits", must(newRange(&GitInfo{SessionBase: base, Commits: 5}, last, head, 2)), true,
			"-r 5c6d7e8f9a0b1c2d..HEAD", "2 commits since 5c6d7e8"},
		{"later round, same head but dirty", must(newRange(&GitInfo{SessionBase: base, Commits: 5, Dirty: 1}, head, head, 0)), true,
			"-w", "uncommitted changes"},
		{"dirty only, no session base", must(sessionRange(&GitInfo{Dirty: 4})), true, "-w", "uncommitted changes"},
	} {
		if got := strings.Join(tc.r.args(), " "); got != tc.args {
			t.Errorf("%s: args %q, want %q", tc.name, got, tc.args)
		}
		if got := tc.r.String(); got != tc.desc {
			t.Errorf("%s: desc %q, want %q", tc.name, got, tc.desc)
		}
	}
	if _, ok := sessionRange(&GitInfo{SessionBase: base}); ok {
		t.Error("no commits and a clean tree is nothing to review")
	}
	if _, ok := sessionRange(&GitInfo{Commits: 2}); ok {
		t.Error("commits without a session base cannot form a range")
	}
	if _, ok := newRange(&GitInfo{SessionBase: base, Commits: 3}, head, head, 0); ok {
		t.Error("same head and a clean tree is nothing new")
	}
	if r := must(sessionRange(&GitInfo{Dirty: 1})); r.oldRev() != "HEAD" {
		t.Errorf("working-tree-only review compares against HEAD, got %q", r.oldRev())
	}
}

func must(r reviewRange, ok bool) reviewRange {
	if !ok {
		panic("empty range")
	}
	return r
}

const tuicrListJSON = `[
  {"slug": "repo@main/commits/aaa..bbb", "kind": "local", "path": "/store/old.json", "updated_at": "2026-12-23T14:00:00.5+00:00", "comment_count": 4, "reviewed_count": 0, "file_count": 2, "anchor": "main", "active": false},
  {"slug": "owner/repo#12", "kind": "pr", "path": "/store/pr.json", "updated_at": "2026-12-23T15:10:00+00:00", "comment_count": 1, "active": false},
  {"slug": "repo@main/staged-and-unstaged-and-commits/ccc..ddd", "kind": "local", "path": "/store/new.json", "updated_at": "2026-12-23T15:05:30.122616+00:00", "comment_count": 2, "active": true},
  {"slug": "repo@main/unstaged", "kind": "local", "path": "/store/mid.json", "updated_at": "2026-12-23T15:04:59+00:00", "comment_count": 1, "active": false}
]`

const tuicrCommentsJSON = `[
  {"id": "c-review", "location": "review", "path": null, "start_line": null, "end_line": null, "side": null, "comment_type": "none", "author": "user", "lifecycle_state": "local_draft", "created_at": "2026-12-23T15:05:37.269922+00:00", "content": "tests missing"},
  {"id": "c-line", "location": "f.txt:2", "path": "f.txt", "start_line": 2, "end_line": 2, "side": "new", "comment_type": "none", "author": "user", "lifecycle_state": "local_draft", "created_at": "2026-12-23T15:05:29.59981+00:00", "content": "Why uppercase B?"},
  {"id": "c-old", "location": "f.txt:1-2 [old]", "path": "f.txt", "start_line": 1, "end_line": 2, "side": "old", "comment_type": "none", "author": "user", "lifecycle_state": "local_draft", "created_at": "2026-12-23T15:05:37.199165+00:00", "content": "old range note"},
  {"id": "c-file", "location": "g.txt", "path": "g.txt", "start_line": null, "end_line": null, "side": null, "comment_type": "none", "author": "user", "lifecycle_state": "local_draft", "created_at": "2026-12-23T15:05:37.234923+00:00", "content": "Is this file needed?"},
  {"id": "c-issue", "location": "a.go:3-10", "path": "a.go", "start_line": 3, "end_line": 10, "side": "new", "comment_type": "issue", "author": "user", "lifecycle_state": "local_draft", "created_at": "2026-12-23T15:05:38+00:00", "content": "this loop leaks\nclose the file"},
  {"id": "c-gone", "location": "gone.txt:1", "path": "gone.txt", "start_line": 1, "end_line": 1, "side": "new", "comment_type": "none", "author": "user", "lifecycle_state": "local_draft", "created_at": "2026-12-23T15:05:39+00:00", "content": "deleted since?"}
]`

func TestParseAndPickTuicrSession(t *testing.T) {
	list, err := parseTuicrSessions([]byte(tuicrListJSON))
	if err != nil || len(list) != 4 {
		t.Fatalf("parse list: %d sessions, %v", len(list), err)
	}
	if list[2].Path != "/store/new.json" || list[2].CommentCount != 2 || !list[2].Active || list[2].Kind != "local" {
		t.Errorf("list entry = %+v", list[2])
	}
	launched := time.Date(2026, 12, 23, 15, 5, 0, 0, time.UTC)
	s, ok := pickTuicrSession(list, launched)
	if !ok || s.Path != "/store/new.json" {
		t.Errorf("picked %+v %v, want the newest local session saved since launch", s, ok)
	}
	// mid.json was saved one second before the launch time: inside the slack, and the only one left.
	s, ok = pickTuicrSession(slices.Delete(slices.Clone(list), 2, 3), launched)
	if !ok || s.Path != "/store/mid.json" {
		t.Errorf("picked %+v %v, want the session within the 2s slack", s, ok)
	}
	if _, ok := pickTuicrSession(list, launched.Add(time.Hour)); ok {
		t.Error("sessions older than the launch, and PR sessions, must not be picked")
	}
	if _, err := parseTuicrSessions([]byte("not json")); err == nil {
		t.Error("garbage should be an error")
	}
}

func TestParseTuicrCommentsAndFilter(t *testing.T) {
	cs, err := parseTuicrComments([]byte(tuicrCommentsJSON))
	if err != nil || len(cs) != 6 {
		t.Fatalf("parse comments: %d, %v", len(cs), err)
	}
	if c := cs[0]; c.Path != "" || c.StartLine != 0 || c.Side != "" || c.Content != "tests missing" {
		t.Errorf("review-level comment = %+v", c)
	}
	if c := cs[2]; c.Path != "f.txt" || c.StartLine != 1 || c.EndLine != 2 || c.Side != "old" || c.Location != "f.txt:1-2 [old]" {
		t.Errorf("old range comment = %+v", c)
	}
	got := newComments(cs, map[string]bool{"c-line": true, "c-gone": true})
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	if want := []string{"c-review", "c-old", "c-file", "c-issue"}; !slices.Equal(ids, want) {
		t.Errorf("new comments %v, want %v", ids, want)
	}
}

func TestBuildReview(t *testing.T) {
	cs, err := parseTuicrComments([]byte(tuicrCommentsJSON))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]string{
		"new f.txt": {"a", "B", "c", "d"},
		"old f.txt": {"a", "b", "c"},
		"new a.go":  {"package a", "", "func f() {", "\tfor {", "\t\tx()", "\t}", "\ty()", "\tz()", "}", "// end"},
	}
	var asked []string
	lines := func(old bool, path string) []string {
		k := map[bool]string{true: "old ", false: "new "}[old] + path
		asked = append(asked, k)
		return files[k]
	}
	r := reviewRange{Base: "3b9e0c41d2f7", Commits: 2, Work: true}
	got := buildReview(r, cs, lines)
	want := "Code review of your changes (2 commits since 3b9e0c4 + uncommitted changes). Address each comment, then tell me what you changed.\n" +
		"\n" +
		"1. `a.go:3-10`: [ISSUE] this loop leaks\n" +
		"   close the file\n" +
		"   ```\n" +
		"   func f() {\n" +
		"   \tfor {\n" +
		"   \t\tx()\n" +
		"   \t}\n" +
		"   \ty()\n" +
		"   \tz()\n" +
		"   …\n" +
		"   ```\n" +
		"2. `f.txt:1-2` (before your change): old range note\n" +
		"   ```\n" +
		"   a\n" +
		"   b\n" +
		"   ```\n" +
		"3. `f.txt:2`: Why uppercase B?\n" +
		"   ```\n" +
		"   B\n" +
		"   ```\n" +
		"4. `g.txt`: Is this file needed?\n" +
		"5. `gone.txt:1`: deleted since?\n" +
		"\n" +
		"Overall: tests missing"
	if got != want {
		t.Errorf("buildReview:\n%s\n--- want:\n%s", got, want)
	}
	slices.Sort(asked)
	if want := []string{"new a.go", "new f.txt", "new gone.txt", "old f.txt"}; !slices.Equal(asked, want) {
		t.Errorf("fetched %v, want each file side once: %v", asked, want)
	}

	only := buildReview(reviewRange{Work: true}, cs[:1], lines)
	if want := "Code review of your changes (uncommitted changes). Address each comment, then tell me what you changed.\n\nOverall: tests missing"; only != want {
		t.Errorf("review-level only:\n%q\nwant\n%q", only, want)
	}
}

// TestGitFileLines checks where snippets come from: the working tree when the review includes
// it, HEAD otherwise, and the range base for the old side.
func TestGitFileLines(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := runCmd(dir, "git", append([]string{"-c", "user.email=t@t", "-c", "user.name=t", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("old\n")
	git("add", ".")
	git("commit", "-qm", "one")
	base := git("rev-parse", "HEAD")
	write("committed\n")
	git("commit", "-qam", "two")
	write("working\n")

	both := gitFileLines(dir, reviewRange{Base: base, Commits: 1, Work: true})
	commits := gitFileLines(dir, reviewRange{Base: base, Commits: 1})
	for _, tc := range []struct {
		name string
		got  []string
		want string
	}{
		{"new side with -w", both(false, "f.txt"), "working"},
		{"new side without -w", commits(false, "f.txt"), "committed"},
		{"old side", both(true, "f.txt"), "old"},
		{"old side of a work-only review", gitFileLines(dir, reviewRange{Work: true})(true, "f.txt"), "committed"},
	} {
		if strings.Join(tc.got, "\n") != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	if l := commits(false, "missing.txt"); l != nil {
		t.Errorf("missing file = %q, want nil", l)
	}
}

func TestReviewDelivery(t *testing.T) {
	file := reviewFilePath("/state/reviews", time.Date(2026, 12, 23, 9, 4, 5, 0, time.Local), "work:2.1")
	if file != "/state/reviews/20261223-090405-work-2-1.md" {
		t.Errorf("file = %q", file)
	}
	short := strings.TrimSuffix(strings.Repeat("x\n", reviewInlineLines), "\n")
	if pre, toFile := reviewDelivery(short, file); toFile || pre != short {
		t.Errorf("%d lines should go inline", reviewInlineLines)
	}
	long := short + "\ny"
	pre, toFile := reviewDelivery(long, file)
	if !toFile || pre != "Please read the code review in "+file+" and address every comment, then tell me what you changed." {
		t.Errorf("%d lines should go to the file, got %v %q", reviewInlineLines+1, toFile, pre)
	}
}

func TestReviewStoreRoundTrip(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := reviewsPath()
	s, err := loadReviews(path)
	if err != nil || len(s) != 0 || s.last("k", "/r") != nil {
		t.Fatalf("missing store should read empty: %v %v", s, err)
	}
	at := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	r1 := reviewRound{Head: "h1", Base: "b0", At: at, Comments: 2, IDs: []string{"a", "b"}}
	r2 := reviewRound{Head: "h2", Base: "h1", At: at.Add(time.Hour), Comments: 1, IDs: []string{"c"}, File: "/x/review.md"}
	for _, r := range []reviewRound{r1, r2} {
		if err := addReviewRound(path, "/sess/one.jsonl", r); err != nil {
			t.Fatal(err)
		}
	}
	if err := addReviewRound(path, "/sess/two.jsonl", r1); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("reviews.json should be private: %v", err)
	}
	s, err = loadReviews(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s["/sess/one.jsonl"].Rounds; len(got) != 2 || !got[1].At.Equal(r2.At) || got[1].File != r2.File || got[1].Base != "h1" {
		t.Errorf("rounds = %+v", got)
	}
	if last := s.last("/sess/one.jsonl", "/repo"); last == nil || last.Head != "h2" {
		t.Errorf("last = %+v", last)
	}
	sent := s.sent("/sess/one.jsonl")
	if len(sent) != 3 || !sent["a"] || !sent["c"] {
		t.Errorf("sent = %v", sent)
	}
	if got := reviewLine(s["/sess/one.jsonl"], at.Add(time.Hour+14*time.Minute)); got != "review: round 2 · 1 comment sent 14m ago" {
		t.Errorf("reviewLine = %q", got)
	}
	if reviewKey(&Pane{Path: "/p", Sess: &Session{File: "/sess/one.jsonl"}}) != "/sess/one.jsonl" || reviewKey(&Pane{Path: "/p"}) != "/p" {
		t.Error("reviewKey should prefer the transcript, else the pane path")
	}
}

// TestCollectReviewFakeTuicr runs the live collect path against a stand-in tuicr script.
func TestCollectReviewFakeTuicr(t *testing.T) {
	state, bin := t.TempDir(), t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if err := os.WriteFile(filepath.Join(bin, "list.json"), []byte(tuicrListJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "comments.json"), []byte(tuicrCommentsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$2\" in\nlist) cat '" + bin + "/list.json' ;;\ncomments) [ \"$4\" = /store/new.json ] && cat '" + bin + "/comments.json' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "tuicr"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	job := reviewJob{target: "work:2.1", dir: t.TempDir(), rng: reviewRange{Work: true}, head: "h1",
		started: time.Date(2026, 12, 23, 15, 5, 0, 0, time.UTC), sent: map[string]bool{"c-review": true}}
	res, err := liveBackend{}.collectReview(job)
	if err != nil {
		t.Fatal(err)
	}
	if res.round.Comments != 5 || len(res.round.IDs) != 5 || res.round.Head != "h1" || res.round.File != "" {
		t.Errorf("round = %+v", res.round)
	}
	if res.prefill != res.text || strings.Contains(res.text, "tests missing") {
		t.Errorf("a short review goes inline without already-sent comments:\n%s", res.text)
	}

	job.sent = nil
	job.started = job.started.Add(time.Hour)
	if res, err := (liveBackend{}).collectReview(job); err != nil || res.prefill != "" {
		t.Errorf("no session saved since launch should be no comments, got %q %v", res.prefill, err)
	}
}

// reviewFake is the demo plus a scripted tuicr.
type reviewFake struct {
	*demoBackend
	head    string
	commits int
	args    [][]string
	dirs    []string
	repos   map[string]*GitInfo
	res     reviewResult
	saved   []reviewRound
	keys    []string
}

func (f *reviewFake) reviewReady() error                             { return nil }
func (f *reviewFake) reviewHead(string, string) (string, int, error) { return f.head, f.commits, nil }
func (f *reviewFake) repoState(dir string, _ time.Time) (*GitInfo, error) {
	if g := f.repos[dir]; g != nil {
		return g, nil
	}
	return nil, errors.New("no git repository at " + dir)
}
func (f *reviewFake) reviewCmd(dir string, args []string) (*exec.Cmd, error) {
	f.args, f.dirs = append(f.args, args), append(f.dirs, dir)
	return exec.Command("true"), nil
}
func (f *reviewFake) collectReview(reviewJob) (reviewResult, error) { return f.res, nil }
func (f *reviewFake) saveReview(key string, r reviewRound) error {
	f.keys, f.saved = append(f.keys, key), append(f.saved, r)
	return nil
}

// TestReviewFlow drives R → tuicr → composer → send, then a second round's choice.
func TestReviewFlow(t *testing.T) {
	f := &reviewFake{demoBackend: newDemo(time.Now()), head: "h1"}
	m := &model{agentsOnly: true, be: f, reviews: reviewStore{}, ta: newComposer()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	for i, pi := range m.view {
		if m.st.Panes[pi].ID == "%6" {
			m.cur = i
		}
	}
	m.syncSel()
	p := *m.selected()
	f.repos = map[string]*GitInfo{p.Git.Root: p.Git}
	press := func(k string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		return cmd
	}
	if cmd := press("R"); cmd == nil || len(f.args) != 1 || strings.Join(f.args[0], " ") != "-r "+p.Git.SessionBase+"..HEAD -w" {
		t.Fatalf("first R should launch tuicr on the session range, got %v", f.args)
	}

	// No comments: nothing to compose or record.
	_, cmd := m.Update(reviewExitMsg{})
	m.Update(cmd())
	if m.mode != modeList || m.note != "review: no comments" {
		t.Errorf("mode %v note %q", m.mode, m.note)
	}

	long := strings.Repeat("line\n", 50)
	f.res = reviewResult{text: long, prefill: "Please read the code review in /r.md", round: reviewRound{Head: "h1", Comments: 3, IDs: []string{"a", "b", "c"}, File: "/r.md"}}
	m.Update(reviewMsg{job: m.review.job, res: f.res})
	if m.mode != modeReply || m.reply.id != "%6" || m.ta.Value() != f.res.prefill {
		t.Fatalf("review should open the composer prefilled, mode %v value %q", m.mode, m.ta.Value())
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "REVIEW  /r.md") {
		t.Error("a review in a file should be shown while composing")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if len(f.saved) != 0 {
		t.Fatal("cancelling must not record the round")
	}

	m.Update(reviewMsg{job: m.review.job, res: f.res})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(f.saved) != 1 || f.keys[0] != reviewKey(&p) || f.saved[0].At.IsZero() || !slices.Equal(f.saved[0].IDs, []string{"a", "b", "c"}) {
		t.Fatalf("sending should record the round, got %v %+v", f.keys, f.saved)
	}
	if !strings.HasPrefix(m.note, "✓ sent to "+p.Target) {
		t.Errorf("note = %q", m.note)
	}

	m.selID = "%6"
	m.refreshView()
	if view := ansi.Strip(m.View()); !strings.Contains(view, "review: round 1 · 3 comments sent") {
		t.Error("the detail pane should show the last round")
	}
	f.head, f.commits = "h2", 2
	if cmd := press("R"); cmd != nil || m.mode != modeReviewChoice {
		t.Fatal("a second R should ask which range to review")
	}
	if got := ansi.Strip(m.footer()); !strings.Contains(got, "review: [n]ew since last review (2 commits + uncommitted changes) · [a]ll since session start · esc") {
		t.Errorf("prompt = %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if got := strings.Join(f.args[len(f.args)-1], " "); got != "-r h1..HEAD -w" || m.mode != modeList {
		t.Errorf("n should review what came after the last round, got %q", got)
	}
	if m.review.job.sent["a"] != true {
		t.Error("ids of the earlier round should be passed on to skip them")
	}
}

// TestReviewFile: R in e opens tuicr on the highlighted file alone, at the cursor's line once
// its diff is open, and on a file git has no diff for as it is now.
func TestReviewFile(t *testing.T) {
	f := &reviewFake{demoBackend: newDemo(time.Now()), head: "h1"}
	m := &model{agentsOnly: true, be: f, reviews: reviewStore{}, ta: newComposer()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	for i, pi := range m.view {
		if m.st.Panes[pi].ID == "%6" {
			m.cur = i
		}
	}
	m.syncSel()
	p := *m.selected()
	key := func(k string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		return cmd
	}
	special := func(k tea.KeyType) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: k})
		return cmd
	}
	m.Update(key("e")())
	f.repos = map[string]*GitInfo{m.files.list[0].Repo: p.Git}
	last := func() string { return strings.Join(f.args[len(f.args)-1], " ") }

	base := "-r " + p.Git.SessionBase + "..HEAD -w"
	if key("R") == nil || last() != base+" -p README.md" {
		t.Fatalf("R on a listed file should review the session's range of it, got %v (note %q)", f.args, m.note)
	}
	special(tea.KeyDown)
	m.Update(special(tea.KeyEnter)())
	special(tea.KeyDown)
	special(tea.KeyDown)
	if key("R"); last() != base+" -p envs/staging/backend.tf --line 11" {
		t.Errorf("R in a diff should start at the cursor's line, got %q", last())
	}
	special(tea.KeyEsc)
	special(tea.KeyEnd)
	special(tea.KeyUp)
	if key("R"); last() != "--file ~/notes/vpc-import-plan.md" || f.dirs[len(f.dirs)-1] != "~/notes" {
		t.Errorf("a file outside git should be reviewed as it is, from its directory: %q in %q", last(), f.dirs[len(f.dirs)-1])
	}
	special(tea.KeyDown)
	if n := len(f.args); key("R") != nil || len(f.args) != n || m.note != "this file no longer exists" {
		t.Errorf("a removed file has nothing to review: note %q", m.note)
	}

	s := reviewStore{}
	s.add("k", reviewRound{Head: "h1", Repo: "/r"})
	s.add("k", reviewRound{Head: "h2", Repo: "/r", Scope: "a.go"})
	if r := s.last("k", "/r"); r == nil || r.Head != "h1" {
		t.Errorf("a review of one file must not move the session's last round, got %+v", r)
	}
}

// TestReviewPicksRepo: a session that edited several checkouts asks which one to review,
// and keeps the rounds of each apart.
func TestReviewPicksRepo(t *testing.T) {
	f := &reviewFake{demoBackend: newDemo(time.Now()), head: "h1"}
	m := &model{agentsOnly: true, be: f, reviews: reviewStore{}, ta: newComposer()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	for i, pi := range m.view {
		if m.st.Panes[pi].ID == "%6" {
			m.cur = i
		}
	}
	m.syncSel()
	p := m.selected()
	a := &GitInfo{Root: "/w/worktrees/feat-a", Branch: "fix/a", Files: 2, SessionBase: "b1", Commits: 1}
	b := &GitInfo{Root: "/w/worktrees/feat-b", Branch: "fix/b", Files: 1, Dirty: 3}
	p.Path, p.Git, p.Repos = "/w", a, []*GitInfo{a, b}
	f.repos = map[string]*GitInfo{a.Root: a, b.Root: b}
	press := func(k string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		return cmd
	}

	if cmd := press("R"); cmd != nil || m.mode != modeReviewRepo {
		t.Fatalf("R should ask for the repository first, mode %v", m.mode)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"REVIEW WHICH REPOSITORY?", "▶ 1  feat-a  ⎇ fix/a · 2 files", "  2  feat-b  ⎇ fix/b · 1 file", "/w/worktrees/feat-a"} {
		if !strings.Contains(view, want) {
			t.Errorf("picker lacks %q:\n%s", want, view)
		}
	}
	if press("7") != nil || m.mode != modeReviewRepo {
		t.Error("a number past the list should be ignored")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "▶ 2  feat-b") || !strings.Contains(view, "/w/worktrees/feat-b") {
		t.Errorf("down should move to feat-b and stop at the end:\n%s", view)
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil || f.dirs[0] != b.Root || strings.Join(f.args[0], " ") != "-w" {
		t.Fatalf("enter should review feat-b's working tree, got %v in %v", f.args, f.dirs)
	}

	f.res = reviewResult{text: "x", prefill: "x", round: reviewRound{Head: "h1", Comments: 1, IDs: []string{"c1"}}}
	m.Update(reviewMsg{job: m.review.job, res: f.res})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(f.saved) != 1 || f.saved[0].Repo != b.Root {
		t.Fatalf("the round should name its repository, got %+v", f.saved)
	}
	m.selID = "%6"
	m.refreshView()
	if view := ansi.Strip(m.View()); !strings.Contains(view, "repos: feat-a 2 · feat-b 1") || !strings.Contains(view, "ago · feat-b") {
		t.Errorf("the detail pane should list the edited repositories and the reviewed one:\n%s", view)
	}

	// The round in feat-b must not turn feat-a's first review into a "since last round" one.
	p = m.selected()
	p.Git, p.Repos = a, []*GitInfo{a, b}
	press("R")
	if cmd := press("1"); cmd == nil || m.mode != modeList || f.dirs[1] != a.Root || strings.Join(f.args[1], " ") != "-r b1..HEAD" {
		t.Errorf("feat-a should get its own first round, got %v in %v, mode %v", f.args, f.dirs, m.mode)
	}
}

func TestReviewDemo(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now())}
	m.reload()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("R")})
	if m.note != "review is off: tuicr does not run in the demo" {
		t.Errorf("demo note = %q", m.note)
	}
}

// TestReviewAppearance: tuicr follows the dashboard's palette, not the macOS appearance.
func TestReviewAppearance(t *testing.T) {
	if _, err := exec.LookPath("tuicr"); err != nil {
		t.Skip("tuicr not installed")
	}
	t.Cleanup(func() { applyTheme("dark", nil) })
	for _, theme := range []string{"light", "dark"} {
		applyTheme(theme, nil)
		cmd, err := (liveBackend{}).reviewCmd(t.TempDir(), []string{"-w"})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(cmd.Args[1:], " "); got != "--no-update-check --appearance "+theme+" -w" {
			t.Errorf("%s theme: tuicr args %q", theme, got)
		}
	}
}

// TestTuicrInstalled checks that the installed tuicr still speaks the JSON this reads.
func TestTuicrInstalled(t *testing.T) {
	if _, err := exec.LookPath("tuicr"); err != nil {
		t.Skip("tuicr not installed")
	}
	dir := t.TempDir()
	if _, err := runCmd(dir, "git", "init", "-q"); err != nil {
		t.Fatal(err)
	}
	out, err := runCmd(dir, "tuicr", "review", "list", "--repo", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseTuicrSessions(out); err != nil {
		t.Fatalf("tuicr review list output: %v: %s", err, out)
	}
}

// TestComposerGrowsWithReview: a prefilled review shows whole when the terminal has room,
// and is capped, borders intact, when it does not.
func TestComposerGrowsWithReview(t *testing.T) {
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("review line %02d", i))
	}
	text := strings.Join(lines, "\n")
	for _, tc := range []struct {
		h        int
		all      bool
		wantRows int
	}{{80, true, 30}, {30, false, 0}} {
		f := &reviewFake{demoBackend: newDemo(time.Now())}
		m := &model{agentsOnly: true, be: f, reviews: reviewStore{}, ta: newComposer()}
		m.reload()
		m.Update(tea.WindowSizeMsg{Width: 200, Height: tc.h})
		job := reviewJob{pane: "%6", target: "work:6.1"}
		m.Update(reviewMsg{job: job, res: reviewResult{text: text, prefill: text}})
		if m.mode != modeReply {
			t.Fatalf("h=%d: composer did not open", tc.h)
		}
		view := ansi.Strip(m.View())
		if n := strings.Count(view, "\n") + 1; n != tc.h {
			t.Fatalf("h=%d: view has %d lines", tc.h, n)
		}
		shown := strings.Count(view, "review line ")
		if !strings.Contains(view, "╭─ reply → work:6.1") || !strings.Contains(view, "╰") {
			t.Errorf("h=%d: composer box should be whole:\n%s", tc.h, view)
		}
		if !strings.Contains(view, "⎇ infra/staging-vpc") {
			t.Errorf("h=%d: the pane header should stay visible", tc.h)
		}
		switch {
		case tc.all && shown != 30:
			t.Errorf("h=%d: %d of 30 review lines shown:\n%s", tc.h, shown, view)
		case !tc.all && (shown >= 30 || shown <= composerRows || m.ta.Height() != shown):
			t.Errorf("h=%d: want the composer capped between %d and 30 rows, shows %d (height %d)", tc.h, composerRows, shown, m.ta.Height())
		}
	}
	// A normal reply keeps the usual height.
	m := &model{agentsOnly: true, be: newDemo(time.Now()), ta: newComposer()}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	m.selID = "%6"
	m.refreshView()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	if m.mode != modeReply || m.reply.kind != replyText {
		t.Fatal("r on %6 should open the text composer")
	}
	m.ta.SetValue("short")
	m.View()
	if m.ta.Height() != composerRows {
		t.Errorf("a short reply should keep %d rows, got %d", composerRows, m.ta.Height())
	}
}
