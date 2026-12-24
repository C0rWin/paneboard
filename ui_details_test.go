package main

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestContextText(t *testing.T) {
	cases := []struct {
		s    Session
		text string
		pct  int
	}{
		{Session{Model: "claude-sonnet-4-5", Context: 142_000}, "ctx 142k/200k 71%", 71},
		{Session{Model: "gpt-5-codex", ContextMax: 272_000, Context: 250_000}, "ctx 250k/272k 91%", 91},
		{Session{Model: "some-local-model", Context: 142_000}, "ctx 142k", -1},
		{Session{Model: "claude-sonnet-4-5"}, "", -1}, // just compacted: no request since
	}
	for _, c := range cases {
		if got := contextText(&c.s); got != c.text {
			t.Errorf("contextText(%+v) = %q, want %q", c.s, got, c.text)
		}
		if got := ctxPercent(&c.s); got != c.pct {
			t.Errorf("ctxPercent(%+v) = %d, want %d", c.s, got, c.pct)
		}
	}
	if ctxPercent(nil) != -1 {
		t.Error("ctxPercent(nil) should be -1")
	}
	for pct, want := range map[int]Status{0: StWorking, 79: StWorking, 80: StNeed, 89: StNeed, 90: StStuck, 130: StStuck} {
		if got := ctxColor(pct); got != statusColor[want] {
			t.Errorf("ctxColor(%d) = %v, want the %s color", pct, got, want)
		}
	}
	if bar := ansi.Strip(ctxBar(130, 10)); bar != strings.Repeat("▰", 10) {
		t.Errorf("an overfull bar should be full, got %q", bar)
	}
}

func TestTokensAndUsage(t *testing.T) {
	for n, want := range map[int64]string{999: "999", 84_321: "84k", 1_234_567: "1.2M", 9_800_000: "9.8M", 999_960_000: "1.0B", 3_947_500_000: "3.9B"} {
		if got := tokens(n); got != want {
			t.Errorf("tokens(%d) = %q, want %q", n, got, want)
		}
	}
	u := Usage{Input: 100_000, Output: 84_000, CacheRead: 890_000, CacheWrite: 10_000}
	if got := cacheHit(u); got != 89 {
		t.Errorf("cacheHit = %d, want 89", got)
	}
	if got := cacheHit(Usage{Output: 5}); got != -1 {
		t.Errorf("cacheHit without prompts = %d, want -1", got)
	}
	if got, want := usageText(u), "in 100k · out 84k · cache 890k (89% hit)"; got != want {
		t.Errorf("usageText = %q, want %q", got, want)
	}
	u.Reasoning = 12_000
	if got := usageText(u); !strings.HasSuffix(got, " · think 12k") {
		t.Errorf("usageText with reasoning = %q", got)
	}
}

func TestSessionLines(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	s := &Session{
		Model: "claude-opus-4-5", Context: 174_000, Compactions: 2, CompactedAt: now.Add(-14 * time.Minute),
		Usage:   Usage{Input: 1_200_000, Output: 84_000, CacheRead: 9_800_000},
		Limits:  []Limit{{Name: "5h", Used: 63, Resets: now.Add(3 * time.Hour)}, {Name: "week", Used: 21, Resets: now.Add(72 * time.Hour)}},
		Started: now.Add(-2 * time.Hour), Turns: 12, Cost: 4.2, Waited: 72 * time.Minute,
	}
	var got []string
	for _, l := range sessionLines(s, now) {
		got = append(got, ansi.Strip(l))
	}
	want := []string{
		"claude-opus-4-5 · ctx 174k/200k 87% ▰▰▰▰▰▰▰▰▱▱ · compacted 2× · 14m ago",
		"in 1.2M · out 84k · cache 9.8M (89% hit)",
		"5h 63% resets 15:00 · week 21% resets Sat 12:00",
		"2h · 12 turns · $2.10/h · waited 1h12m",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sessionLines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if lines := sessionLines(&Session{}, now); len(lines) != 0 {
		t.Errorf("an empty session has no SESSION block, got %q", lines)
	}
}

func TestFilesList(t *testing.T) {
	t.Setenv("HOME", "/home/dev")
	files := []string{"/home/dev/src/app/old.go", "README.md", "/etc/hosts", "/home/dev/src/app/api/auth.go", "/home/dev/src/application/x.go"}
	got := filesList(files, "/home/dev/src/app/", 3)
	want := []string{"~/src/application/x.go", "api/auth.go", "/etc/hosts", "+2 more"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("filesList = %q, want %q", got, want)
	}
	if got := relPath("~/src/app/db/schema.sql", "~/src/app"); got != "db/schema.sql" {
		t.Errorf("relPath with ~ = %q", got)
	}
	if got := filesList(files[:2], "/home/dev/src/app", 8); len(got) != 2 || got[0] != "README.md" || got[1] != "old.go" {
		t.Errorf("short list = %q", got)
	}
	o := Overlap{Target: "work:3.1", Files: []string{"/home/dev/src/app/api/auth.go", "a.go", "b.go"}}
	if got, want := overlapText(o, "/home/dev/src/app"), "⚠ also edited in work:3.1: api/auth.go, +2"; got != want {
		t.Errorf("overlapText = %q, want %q", got, want)
	}
}

func TestHeaderTotals(t *testing.T) {
	panes := []Pane{
		{Agent: "claude", Target: "w:1.1", Task: "AUTH: device flow", Sess: &Session{Cost: 2.5, Model: "claude-x", Context: 174_000,
			Usage: Usage{Input: 1000, Output: 2000, CacheRead: 1_000_000, CacheWrite: 7000}}},
		{Agent: "codex", Target: "w:2.1", Sess: &Session{Tokens: 500_000, ContextMax: 272_000, Context: 100_000}},
		{Agent: "omp", Target: "w:3.1", Sess: &Session{Cost: 1.25}},
		{Target: "w:4.1", Cmd: "zsh", Sess: &Session{Cost: 99}}, // not an agent
		{Agent: "pi", Target: "w:5.1"},
	}
	tot := sumTotals(panes)
	if tot.cost != 3.75 || tot.tokens != 1_510_000 || tot.ctx != 87 || tot.ctxPane != &panes[0] {
		t.Fatalf("sumTotals = %+v", tot)
	}
	if got, want := ansi.Strip(totalsText(tot)), "$3.75 · 1.5M tok · ctx 87% AUTH"; got != want {
		t.Errorf("totalsText = %q, want %q", got, want)
	}
	if got := totalsText(sumTotals(panes[3:])); got != "" {
		t.Errorf("no agent sessions should leave the header alone, got %q", got)
	}
	if got := ansi.Strip(totalsText(sumTotals(panes[1:2]))); got != "500k tok · ctx 36% w:2.1" {
		t.Errorf("untagged session = %q", got)
	}
}

func TestUnsaved(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cases := []struct {
		g    GitInfo
		want string
	}{
		{GitInfo{Dirty: 3, Upstream: "origin/x", Ahead: 2}, "3 files uncommitted · 2 commits not pushed"},
		{GitInfo{Dirty: 1, Upstream: "origin/x"}, "1 file uncommitted"},
		{GitInfo{Commits: 4}, "4 commits not pushed, no upstream"},
	}
	for _, c := range cases {
		if got := unsavedText(&c.g); got != c.want {
			t.Errorf("unsavedText(%+v) = %q, want %q", c.g, got, c.want)
		}
	}
	p := Pane{Status: StDone, Git: &GitInfo{Ahead: 1, Upstream: "origin/x"}}
	cfg.Git.Unpushed = "mark"
	if !showUnsaved(&p) {
		t.Error("finished with a commit ahead should be marked")
	}
	p.Status = StWorking
	if showUnsaved(&p) {
		t.Error("a working agent is not marked")
	}
	p.Status, p.Git = StTurn, &GitInfo{Upstream: "origin/x"}
	if showUnsaved(&p) {
		t.Error("a clean, pushed branch is not marked")
	}
	p.Git.Dirty = 1
	cfg.Git.Unpushed = "off"
	if showUnsaved(&p) {
		t.Error("unpushed = off hides the mark")
	}
	p.Git = nil
	cfg.Git.Unpushed = "mark"
	if showUnsaved(&p) {
		t.Error("no repository, no mark")
	}
}

func TestGitLines(t *testing.T) {
	now := time.Now()
	g := &GitInfo{Branch: "feat/x", Upstream: "origin/feat/x", Ahead: 2, Behind: 1, Dirty: 3, Base: "origin/main", BaseBehind: 14,
		Commits: 3, Added: 412, Deleted: 88,
		PR: &PRInfo{Number: 12, State: "OPEN", Checks: "fail", Failing: []string{"e2e", "lint"}, Review: "APPROVED", Comments: 2, CommentAt: now.Add(-5 * time.Minute)}}
	var got []string
	for _, l := range gitLines(g, now) {
		got = append(got, ansi.Strip(l))
	}
	want := []string{
		"⎇ feat/x · ↑2 ↓1 · 3 changed · +3 commits · +412 −88 · behind origin/main by 14",
		"PR #12 open · checks ✗ e2e, lint · approved · 2 comments · latest 5m ago",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("gitLines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	g = &GitInfo{Branch: "main", Base: "origin/main", BaseBehind: 9}
	if got := gitLines(g, now); len(got) != 1 || ansi.Strip(got[0]) != "⎇ main" {
		t.Errorf("a quiet branch = %q", got)
	}
}

func TestDemoDiff(t *testing.T) {
	d := newDemo(time.Now())
	st, _ := d.state()
	byID := map[string]Pane{}
	for _, p := range st.Panes {
		byID[p.ID] = p
	}
	text, err := d.diff(byID["%1"])
	if err != nil {
		t.Fatal(err)
	}
	plainText := ansi.Strip(text)
	for _, want := range []string{" db/schema.sql ", "6 files changed", "untracked: db/fixtures/invoices.csv", "diff --git a/internal/store/invoices.go b/internal/store/invoices.go", "+\tif errors.Is"} {
		if !strings.Contains(plainText, want) {
			t.Errorf("demo diff lacks %q:\n%s", want, plainText)
		}
	}
	if strings.Contains(plainText, "~/src/billing") {
		t.Error("demo diff paths should be relative to the repository")
	}
	for _, l := range diffLines(text) {
		if strings.Contains(l, "\t") {
			t.Fatalf("diffLines should expand tabs: %q", l)
		}
	}
	empty, err := d.diff(Pane{ID: "x", Git: &GitInfo{SessionBase: "e7d2b19f4c3a5e6d"}, Sess: &Session{}})
	if err != nil || empty != "no changes against e7d2b19" {
		t.Errorf("empty demo diff = %q, %v", empty, err)
	}
}

func TestDiffLinesCap(t *testing.T) {
	lines := diffLines(strings.Repeat("+x\n", maxDiffLines+10))
	if len(lines) != maxDiffLines+1 || lines[maxDiffLines] != "… 11 more lines" {
		t.Errorf("got %d lines, last %q", len(lines), lines[len(lines)-1])
	}
}

// TestDemoViewRenders draws every demo pane at a wide and a narrow size, then opens,
// scrolls and closes the diff view through the key handlers.
func TestDemoViewRenders(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now())}
	m.reload()
	for _, size := range [][2]int{{200, 60}, {80, 24}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for i := range m.view {
			m.cur = i
			m.syncSel()
			out := m.View()
			if n := strings.Count(out, "\n") + 1; n != size[1] {
				t.Fatalf("%dx%d pane %d: %d lines", size[0], size[1], i, n)
			}
			for _, l := range strings.Split(out, "\n") {
				if w := ansi.StringWidth(l); w > size[0] {
					t.Fatalf("%dx%d: line wider than the screen (%d): %q", size[0], size[1], w, ansi.Strip(l))
				}
			}
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	if !strings.Contains(ansi.Strip(m.View()), "ctx 87% AUTH") {
		t.Error("header should name the session closest to its context limit")
	}
	m.cur = 0
	for i, pi := range m.view {
		if m.st.Panes[pi].ID == "%6" {
			m.cur = i
		}
	}
	m.syncSel()
	press := func(k string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		return cmd
	}
	cmd := press("d")
	if cmd == nil || m.diff.id != "%6" {
		t.Fatal("d should start a diff for the selected pane")
	}
	if !strings.Contains(ansi.Strip(m.View()), "running git diff") {
		t.Error("the diff box should say it is loading")
	}
	m.Update(cmd())
	view := ansi.Strip(m.View())
	for _, want := range []string{"diff work:6.1 since the session started (9a41c07)", "11 files changed", "modules/vpc/main.tf"} {
		if !strings.Contains(view, want) {
			t.Errorf("diff view lacks %q", want)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if m.diffTop == 0 {
		t.Error("ctrl+d should scroll the diff")
	}
	m.View()
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc}); m.diff.id != "" || cmd != nil {
		t.Error("esc should close the diff, not quit")
	}
	press("d")
	m.move(1)
	if m.diff.id != "" {
		t.Error("moving the selection closes the diff")
	}
}

// screenRowsShown counts the rows inside the screen box of a rendered view, -1 without one.
func screenRowsShown(view string) int {
	top := -1
	for i, l := range strings.Split(ansi.Strip(view), "\n") {
		switch {
		case top < 0 && strings.Contains(l, "╭─ screen"):
			top = i
		case top >= 0 && strings.HasSuffix(strings.TrimRight(l, " "), "╯"):
			// The box's own bottom border; agents draw ╰ inside their screens too.
			return i - top - 1
		}
	}
	return -1
}

// TestScreenPreviewKeepsItsRows: long sessions shrink their sections instead of pushing the
// screen off the pane, s gives the screen the whole pane, and ctrl+u pages by half of it (#1).
func TestScreenPreviewKeepsItsRows(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now())}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 38})
	press := func(k tea.KeyMsg) { m.Update(k) }
	for i := range m.view {
		m.cur = i
		m.syncSel()
		m.Update(m.previewCmd()())
		p := m.selected()
		view := m.View()
		if want, got := min(screenMinRows, len(m.preview.lines)), screenRowsShown(view); got < want {
			t.Errorf("%s: screen shows %d rows, want at least %d", p.Target, got, want)
		}
		if s := p.Sess; s != nil {
			if !strings.Contains(ansi.Strip(view), "SESSION") {
				t.Errorf("%s: the session section should stay above the screen", p.Target)
			}
			if s.LastText != "" && !s.LastTextAt.Before(s.GoalAt) && !strings.Contains(ansi.Strip(view), "AGENT REPLY") {
				t.Errorf("%s: the agent's reply should keep a line above the screen", p.Target)
			}
		}

		press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
		view = m.View()
		if want, got := min(len(m.preview.lines), m.screenRows), screenRowsShown(view); got != want || m.screenRows < 20 {
			t.Errorf("%s: s should fill the detail pane (%d rows of %d), got %d", p.Target, m.screenRows, len(m.preview.lines), got)
		}
		if strings.Contains(ansi.Strip(view), "AGENT REPLY") {
			t.Errorf("%s: s should leave the detail pane to the screen", p.Target)
		}
		press(tea.KeyMsg{Type: tea.KeyEsc})
		if m.screenFull {
			t.Fatalf("%s: esc should go back to the details", p.Target)
		}
	}

	m.scroll = 0
	m.View()
	rows := m.screenRows
	press(tea.KeyMsg{Type: tea.KeyCtrlU})
	if rows < 2 || m.scroll != rows/2 {
		t.Errorf("ctrl+u should go back half the screen box (%d rows): scroll %d", rows, m.scroll)
	}
}

// TestSessionSectionShowsEveryLineWithRoom: with room to spare SESSION keeps every line,
// the pace and unrecognized-records lines included; only a cramped pane shortens it.
func TestSessionSectionShowsEveryLineWithRoom(t *testing.T) {
	m := &model{agentsOnly: true, be: newDemo(time.Now())}
	m.reload()
	m.Update(tea.WindowSizeMsg{Width: 240, Height: 80})
	checked := 0
	for i := range m.view {
		m.cur = i
		m.syncSel()
		m.Update(m.previewCmd()())
		s := m.selected().Sess
		if s == nil || len(s.Limits) == 0 {
			continue
		}
		s.Unknown = []Unknown{{Type: "turn_context_v2", Count: 3}}
		want := sessionLines(s, time.Now())
		got := 0
		lines := m.detailLines(140, 77)
		for j, l := range lines {
			if strings.TrimSpace(ansi.Strip(l)) != "SESSION" {
				continue
			}
			for _, r := range lines[j+1:] {
				if strings.TrimSpace(ansi.Strip(r)) == "" {
					break
				}
				got++
			}
		}
		if got != len(want) {
			t.Errorf("%s: SESSION shows %d of its %d lines", m.selected().Target, got, len(want))
		}
		if !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), `unrecognized records: "turn_context_v2" ×3`) {
			t.Errorf("%s: the unrecognized-records line is missing", m.selected().Target)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no demo session with rate limits to check")
	}
}
