package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPiMatches(t *testing.T) {
	for args, want := range map[string]bool{
		"pi":                        true,
		"pi -c":                     true,
		"node /opt/homebrew/bin/pi": true,
		"node --no-warnings /usr/local/bin/pi --model x": true,
		"/opt/homebrew/bin/omp":                          false,
		"omp: idle interpreter":                          false,
		"node /usr/lib/node_modules/foo/pip.js":          false,
		"pip install pi":                                 false,
		"vim pi":                                         false,
	} {
		if got := (piAdapter{}).Matches(args); got != want {
			t.Errorf("pi.Matches(%q) = %v, want %v", args, got, want)
		}
	}
	for _, args := range []string{"pi", "node /opt/homebrew/bin/pi"} {
		if (ompAdapter{}).Matches(args) {
			t.Errorf("omp.Matches(%q) = true", args)
		}
	}
}

func TestPiParseTitle(t *testing.T) {
	type res struct {
		state TitleState
		task  string
		ok    bool
	}
	for title, want := range map[string]res{
		"π - garden":                  {StateUnknown, "", true},
		"π - carrots - plan - garden": {StateUnknown, "carrots - plan", true},
		"π ⠋ carrots - garden":        {StateWorking, "carrots", true},
		"π ⠼ garden":                  {StateWorking, "", true},
		"π ! carrots - garden":        {StateAttention, "carrots", true},
		"dev@host":                    {StateUnknown, "", false},
	} {
		if s, task, ok := (piAdapter{}).ParseTitle(title); (res{s, task, ok}) != want {
			t.Errorf("%q: got %v %q %v, want %+v", title, s, task, ok, want)
		}
	}
}

func TestPiTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	started := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	mk := func(rel string, mtime time.Time) string {
		t.Helper()
		p := filepath.Join(home, ".pi/agent/sessions", rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dir := "--home-dev-my.garden-C-x[1]--/"
	mk(dir+"old.jsonl", started.Add(-time.Hour))
	mk(dir+"earlier.jsonl", started.Add(time.Minute))
	want := mk(dir+"current.jsonl", started.Add(2*time.Minute))
	mk("--home-dev-other--/newest.jsonl", started.Add(time.Hour))

	cases := []struct {
		name, cwd string
		started   time.Time
		want      string
	}{
		{"newest since start", "/home/dev/my.garden/C:x[1]", started, want},
		{"all older than start", "/home/dev/my.garden/C:x[1]", started.Add(3 * time.Minute), ""},
		{"no session dir", "/home/dev/nowhere", started, ""},
		{"no cwd", "", started, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := (piAdapter{}).Transcript(nil, c.cwd, c.started); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestPiTranscriptByStart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".pi/agent/sessions/--home-dev-garden--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	mk := func(name, header string, mtime time.Time) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(header+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// A resumed session is the most recently written; A and B started 30s apart.
	resumed := mk("2026-12-19T17-00-00-000Z_0a1b-resumed.jsonl", "{}", t0.Add(90*time.Minute))
	a := mk("2026-12-20T08-00-03-412Z_0a1b-first.jsonl", "{}", t0.Add(10*time.Minute))
	b := mk("2026-12-20T08-00-31-907Z_0a1b-second.jsonl", "{}", t0.Add(11*time.Minute))
	// No timestamp in the name: the session header tells its start.
	c := mk("renamed.jsonl", `{"type":"session","version":3,"id":"0a1b","timestamp":"2026-12-20T09:00:02.000Z","cwd":"/home/dev/garden"}`, t0.Add(65*time.Minute))

	cases := []struct {
		name    string
		started time.Time
		want    string
	}{
		{"first process", t0, a},
		{"second process 30s later", t0.Add(30 * time.Second), b},
		{"session just before the whole-second start", t0.Add(4 * time.Second), a},
		{"slow startup within the window", t0.Add(-time.Minute), a},
		{"resumed, nothing started after it", t0.Add(5 * time.Minute), resumed},
		{"header timestamp", t0.Add(time.Hour), c},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := (piAdapter{}).Transcript(nil, "/home/dev/garden", tc.started); got != tc.want {
				t.Fatalf("got %q, want %q", filepath.Base(got), filepath.Base(tc.want))
			}
		})
	}
}

func TestPiTailer(t *testing.T) {
	data, err := os.ReadFile("testdata/pi/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	at := func(hms string) time.Time {
		ts, err := time.Parse(time.RFC3339, "2026-12-20T"+hms+"Z")
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	cases := []struct {
		name  string
		lines int
		want  Session
	}{
		{"tool call pending", 6, Session{
			Goal: "count the carrot beds", GoalAt: at("08:01:00"),
			Action: "bash · ls beds/ | grep carrot", ActionAt: at("08:01:04"),
			Pending: []string{"bash"}, PendingAt: at("08:01:04"),
			Cost: 0.25, LastEvent: at("08:01:04"),
			Model: "claude-sonnet-4-5", Started: at("08:01:00"), Turns: 1,
			Usage: Usage{Input: 900, Output: 40}, Context: 900,
		}},
		{"failed result", 7, Session{
			Goal: "count the carrot beds", GoalAt: at("08:01:00"),
			Action: "bash · ls beds/ | grep carrot", ActionAt: at("08:01:04"),
			ErrStreak: 1, Cost: 0.25, LastEvent: at("08:01:05"),
			Model: "claude-sonnet-4-5", Started: at("08:01:00"), Turns: 1,
			Usage: Usage{Input: 900, Output: 40}, Context: 900,
		}},
		{"turn ended", 10, Session{
			Goal: "count the carrot beds", GoalAt: at("08:01:00"),
			LastText: "There are 2 carrot beds.", LastTextAt: at("08:01:12"), TurnEnded: true,
			Action: "read · garden/plan.md", ActionAt: at("08:01:08"),
			Cost: 0.875, LastEvent: at("08:01:12"),
			Model: "claude-sonnet-4-5", Started: at("08:01:00"), Turns: 1,
			Usage: Usage{Input: 2980, Output: 82}, Context: 1100,
		}},
		{"extension messages are not prompts", 12, Session{
			Goal: "count the carrot beds", GoalAt: at("08:01:00"),
			LastText: "There are 2 carrot beds.", LastTextAt: at("08:01:12"), TurnEnded: true,
			Action: "read · garden/plan.md", ActionAt: at("08:01:08"),
			Cost: 0.875, LastEvent: at("08:02:01"),
			Model: "claude-sonnet-4-5", Started: at("08:01:00"), Turns: 1,
			Usage: Usage{Input: 2980, Output: 82}, Context: 1100,
		}},
		{"second turn", len(lines), Session{
			Goal: "now water them", GoalAt: at("08:03:00"),
			LastText: "Watering both beds.", LastTextAt: at("08:03:03"),
			Action: "bash · ./water --bed A", ActionAt: at("08:03:03"),
			Pending: []string{"bash"}, PendingAt: at("08:03:03"),
			Cost: 0.9375, LastEvent: at("08:03:03"),
			Model: "claude-sonnet-4-5", Started: at("08:01:00"), Turns: 2, Waited: 108 * time.Second,
			Usage: Usage{Input: 4180, Output: 107}, Context: 1200,
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(lines[:c.lines], "")), 0o644); err != nil {
				t.Fatal(err)
			}
			tl := (piAdapter{}).NewTailer(path)
			if err := tl.update(); err != nil {
				t.Fatal(err)
			}
			c.want.File = path
			if got := withoutDrift(*tl.snapshot()); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}

	// Lines before the decode window still count toward cost.
	tl := (piAdapter{}).NewTailer("unused").(*piTailer)
	tl.handle([]byte(strings.TrimSpace(lines[5])), false)
	if s := tl.snapshot(); s.Cost != 0.25 || s.Action != "" || len(s.Pending) != 0 {
		t.Fatalf("outside window: cost=%v action=%q pending=%v", s.Cost, s.Action, s.Pending)
	}
}

// sessionStats is the part of a Session the details tests compare.
type sessionStats struct {
	Model       string
	Usage       Usage
	Context     int64
	Compactions int
	CompactedAt time.Time
	Started     time.Time
	Turns       int
	Waited      time.Duration
	Files       []string
}

func statsOf(s *Session) sessionStats {
	return sessionStats{s.Model, s.Usage, s.Context, s.Compactions, s.CompactedAt, s.Started, s.Turns, s.Waited, s.Files}
}

// checkDetails tails the first n lines of a fixture per case, then feeds the whole fixture as
// if it all lay before the decode window: the totals must not depend on the window.
func checkDetails(t *testing.T, a Adapter, fixture string, cases []detailCase) {
	t.Helper()
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	lines = lines[:len(lines)-1] // empty after the final newline
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(lines[:c.lines], "")), 0o644); err != nil {
				t.Fatal(err)
			}
			tl := a.NewTailer(path)
			if err := tl.update(); err != nil {
				t.Fatal(err)
			}
			if got := statsOf(tl.snapshot()); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
	tl := a.NewTailer("unused").(*piTailer)
	for _, l := range lines {
		tl.handle([]byte(strings.TrimSpace(l)), false)
	}
	last := cases[len(cases)-1]
	if last.lines != len(lines) {
		t.Fatalf("last case covers %d of %d lines", last.lines, len(lines))
	}
	if got := statsOf(tl.snapshot()); !reflect.DeepEqual(got, last.want) {
		t.Fatalf("before window:\ngot  %+v\nwant %+v", got, last.want)
	}
}

type detailCase struct {
	name  string
	lines int
	want  sessionStats
}

func TestPiSessionDetails(t *testing.T) {
	at := func(hms string) time.Time {
		ts, err := time.Parse(time.RFC3339, "2026-12-22T"+hms+"Z")
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	checkDetails(t, piAdapter{}, "testdata/pi/details.jsonl", []detailCase{
		{"no prompt yet", 2, sessionStats{Model: "claude-sonnet-4-5", Started: at("10:00:00")}},
		{"first turn", 9, sessionStats{
			Model:   "claude-sonnet-4-5",
			Usage:   Usage{Input: 6, Output: 220, CacheRead: 8300, CacheWrite: 4450},
			Context: 4451, Started: at("10:01:00"), Turns: 1,
			Files: []string{"garden/tomatoes.md", "garden/plan.md"},
		}},
		{"shell command and compaction", 11, sessionStats{
			Model:       "claude-sonnet-4-5",
			Usage:       Usage{Input: 6, Output: 220, CacheRead: 8300, CacheWrite: 4450},
			Compactions: 1, CompactedAt: at("10:05:00"), Started: at("10:01:00"), Turns: 1,
			Files: []string{"garden/tomatoes.md", "garden/plan.md"},
		}},
		{"model switch", 12, sessionStats{
			Model:       "gpt-5",
			Usage:       Usage{Input: 6, Output: 220, CacheRead: 8300, CacheWrite: 4450},
			Compactions: 1, CompactedAt: at("10:05:00"), Started: at("10:01:00"), Turns: 1,
			Files: []string{"garden/tomatoes.md", "garden/plan.md"},
		}},
		{"second turn", 17, sessionStats{
			Model:   "gpt-5",
			Usage:   Usage{Input: 956, Output: 560, CacheRead: 11600, CacheWrite: 4450},
			Context: 2150, Compactions: 1, CompactedAt: at("10:05:00"), Started: at("10:01:00"),
			Turns: 2, Waited: 4*time.Minute + 45*time.Second,
			Files: []string{"garden/plan.md", "garden/tomatoes.md", "garden/peppers.md"},
		}},
	})
}

func TestPiScreen(t *testing.T) {
	rule := strings.Repeat("─", 40)
	for name, c := range map[string]struct {
		screen string
		want   TitleState
	}{
		"working loader": {"count the beds\n\n ⠙ Working...\n" + rule + "\n\n" + rule + "\n/home/dev/garden", StateWorking},
		"trust prompt":   {rule + "\n Trust project folder?\n /home/dev/garden\n → Trust\n   Do not trust\n ↑↓ navigate  enter select  escape/ctrl+c cancel\n" + rule, StateAttention},
		"idle editor":    {"There are 2 carrot beds.\n" + rule + "\n\n" + rule + "\n/home/dev/garden", StateUnknown},
	} {
		if got := (piAdapter{}).Screen(c.screen); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestPiInput(t *testing.T) {
	rule := "\x1b[38;2;129;162;190m" + strings.Repeat("─", 40)
	footer := "\n\x1b[38;2;102;102;102m/home/dev/garden\x1b[39m\n\x1b[38;2;102;102;102m0.0%/200k (auto)"
	for name, c := range map[string]struct {
		screen string
		want   string
	}{
		"draft":     {"banner\n" + rule + "\n" + rule + "\n\x1b[39mwater the leeks\x1b[7m \x1b[0m\n" + rule + footer, "water the leeks"},
		"wrapped":   {rule + "\nwater the leeks and\nthe carrots\x1b[7m \x1b[0m\n" + rule + footer, "water the leeks and the carrots"},
		"scrolled":  {"─── ↑ 2 more " + strings.Repeat("─", 30) + "\nlast line\n" + rule + footer, "last line"},
		"empty":     {rule + "\n\x1b[7m \x1b[0m\n" + rule + footer, ""},
		"dialog":    {rule + "\n Trust project folder?\n ↑↓ navigate  enter select  escape cancel\n" + rule + footer, ""},
		"no editor": {"plain shell $ ", ""},
	} {
		if got, sugg := (piAdapter{}).Input(c.screen); got != c.want || sugg {
			t.Errorf("%s: got %q %v, want %q", name, got, sugg, c.want)
		}
	}
}

func TestPiApproveKeys(t *testing.T) {
	cases := []struct {
		name, file string
		want       []string
	}{
		{"default", "", []string{"Enter"}},
		{"list", `{"tui.select.confirm": ["ctrl+y", "enter"]}`, []string{"C-y"}},
		{"string", `{"tui.select.confirm": "y"}`, []string{"-l", "y"}},
		{"unsendable falls through", `{"tui.select.confirm": ["shift+enter", "return"]}`, []string{"Enter"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			if c.file != "" {
				dir := filepath.Join(home, ".pi/agent")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "keybindings.json"), []byte(c.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := (piAdapter{}).ApproveKeys(); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}
