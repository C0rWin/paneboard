package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOpencodeMatches(t *testing.T) {
	for args, want := range map[string]bool{
		"opencode":                         true,
		"opencode -c":                      true,
		"opencode ~/garden":                true,
		"opencode -s ses_abc":              true,
		"opencode --prompt serve the soup": true,
		"opencode run water the beds":      true,
		"opencode mini":                    true,
		"/opt/homebrew/Cellar/opencode/2.5.1/bin/opencode serve --service": false,
		"opencode acp":               false,
		"opencode auth login":        false,
		"opencode --log-level debug": true,
		"node /usr/local/lib/node_modules/opencode-ai/bin/opencode":       true,
		"node /usr/local/lib/node_modules/opencode-ai/bin/opencode serve": false,
		"/home/dev/.cache/opencode-ai/bin/.opencode --continue":           true,
		"vim opencode.json":          false,
		"node /srv/app/opencodes.js": false,
		"claude":                     false,
	} {
		if got := (opencodeAdapter{}).Matches(args); got != want {
			t.Errorf("Matches(%q) = %v, want %v", args, got, want)
		}
	}
}

func TestOpencodeParseTitle(t *testing.T) {
	type res struct {
		state TitleState
		task  string
		ok    bool
	}
	for title, want := range map[string]res{
		"OpenCode":            {StateUnknown, "", true},
		"OC | Water the beds": {StateUnknown, "Water the beds", true},
		"dev@host: ~/garden":  {StateUnknown, "", false},
	} {
		if s, task, ok := (opencodeAdapter{}).ParseTitle(title); (res{s, task, ok}) != want {
			t.Errorf("%q: got %v %q %v, want %+v", title, s, task, ok, want)
		}
	}
}

// sqliteExec builds a database from SQL; the adapter reads through the same sqlite3 CLI.
func sqliteExec(t *testing.T, db string, sql ...string) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not installed")
	}
	cmd := exec.Command("sqlite3", db)
	cmd.Stdin = strings.NewReader(strings.Join(sql, "\n"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 %s: %v\n%s", db, err, out)
	}
}

func opencodeFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "opencode", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOpencodeTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	data := filepath.Join(home, ".local/share/opencode")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	garden, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "garden-link")
	if err := os.Symlink(garden, link); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return started.Add(d).UnixMilli() }
	row := func(id, parent, dir string, updated int64, archived string) string {
		return fmt.Sprintf(`INSERT INTO session_v2 (id, project_id, parent_id, slug, directory, version, time_created, time_updated, time_archived)
VALUES ('%s', 'prj', %s, 'slug', '%s', '2.5.1', %d, %d, %s);`, id, parent, dir, updated, updated, archived)
	}
	schema := opencodeFixture(t, "schema.sql")
	mainDB := filepath.Join(data, "opencode.db")
	sqliteExec(t, mainDB, schema,
		row("ses_old", "NULL", garden, ms(-time.Hour), "NULL"),
		row("ses_now", "NULL", garden, ms(2*time.Minute), "NULL"),
		row("ses_child", "'ses_now'", garden, ms(3*time.Minute), "NULL"),
		row("ses_archived", "NULL", garden, ms(4*time.Minute), fmt.Sprint(ms(4*time.Minute))),
		row("ses_shed", "NULL", "/home/dev/shed", ms(5*time.Minute), "NULL"),
	)
	beta := filepath.Join(data, "opencode-beta.db")
	sqliteExec(t, beta, schema, row("ses_beta", "NULL", "/home/dev/beta", ms(time.Minute), "NULL"))

	cases := []struct {
		name, cwd string
		started   time.Time
		want      string
	}{
		{"newest top-level since start", garden, started, mainDB + "#ses_now"},
		{"cwd through a symlink", link, started, mainDB + "#ses_now"},
		{"all older than start", garden, started.Add(10 * time.Minute), ""},
		{"other channel database", "/home/dev/beta", started, beta + "#ses_beta"},
		{"no session for cwd", "/home/dev/nowhere", started, ""},
		{"no cwd", "", started, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := (opencodeAdapter{}).Transcript(nil, c.cwd, c.started); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestOpencodeTailer(t *testing.T) {
	db := filepath.Join(t.TempDir(), "opencode.db")
	sqliteExec(t, db, opencodeFixture(t, "schema.sql"), opencodeFixture(t, "session.sql"))
	ms := func(v int64) time.Time { return time.UnixMilli(v) }

	tl := newOpencodeTailer(db + "#ses_garden")
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	want := Session{
		File:       db + "#ses_garden",
		Goal:       "now water the beds",
		GoalAt:     ms(1798000200000),
		LastText:   "Watering now.",
		LastTextAt: ms(1798000201100),
		Action:     "shell · Turn the garden hose on",
		ActionAt:   ms(1798000203500),
		Pending:    []string{"shell"},
		PendingAt:  ms(1798000203500),
		ErrStreak:  2,
		Phases:     []Phase{{Name: "Todos", Tasks: []Task{{"Water beds", "pending"}, {"Plant tomatoes", "in_progress"}}}},
		Jobs:       []Job{{ID: "sh_1", Type: "shell", Status: "running", Label: "sprinkler --watch"}},
		JobsAt:     ms(1798000200000),
		Cost:       0.42,
		Tokens:     1250,
		LastEvent:  ms(1798000209000),
		Model:      "claude-sonnet-4-5",
		Context:    5700,
		Usage:      Usage{Input: 1000, Output: 250, CacheRead: 9000, CacheWrite: 1200, Reasoning: 50},
		Started:    ms(1798000100000),
		Turns:      2,
		Waited:     51 * time.Second,
		Files:      []string{"beds.md"},
	}
	if got := tl.snapshot(); !reflect.DeepEqual(*got, want) {
		t.Fatalf("working:\n got %+v\nwant %+v", *got, want)
	}

	// Nothing changed on disk: no query, same state.
	tl.since = -1
	if err := tl.update(); err != nil || tl.since != -1 {
		t.Fatalf("unchanged database was queried again (since=%d, err=%v)", tl.since, err)
	}
	tl.since = 1798000209000

	sqliteExec(t, db, opencodeFixture(t, "answered.sql"))
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	want.LastText, want.LastTextAt = "The beds are watered.\n\nDONE: tomatoes planted and watered", ms(1798000211000)
	want.TurnEnded, want.Pending, want.PendingAt = true, nil, time.Time{}
	want.ErrStreak, want.Jobs, want.Cost = 0, nil, 0.5
	want.JobsAt, want.LastEvent = ms(1798000120000), ms(1798000211100)
	if got := tl.snapshot(); !reflect.DeepEqual(*got, want) {
		t.Fatalf("answered:\n got %+v\nwant %+v", *got, want)
	}

	// A turn that failed before any reply: no busy/idle stamps, the idle marker ends it.
	broke := newOpencodeTailer(db + "#ses_broke")
	if err := broke.update(); err != nil {
		t.Fatal(err)
	}
	s := broke.snapshot()
	if s.Goal != "sharpen the shears" || !s.TurnEnded || s.LastText != "Error: Invalid API key" || s.Action != "" {
		t.Fatalf("failed turn: %+v", s)
	}
}

// Edits through patch, edit and write, a compaction that streams before it completes, and a
// later turn; re-reading every row counts nothing twice.
func TestOpencodeTailerCompaction(t *testing.T) {
	db := filepath.Join(t.TempDir(), "opencode.db")
	stages := strings.Split(opencodeFixture(t, "compacted.sql"), "\n-- next\n")
	sqliteExec(t, db, opencodeFixture(t, "schema.sql"), stages[0])
	tl := newOpencodeTailer(db + "#ses_tidy")
	ms := func(v int64) time.Time { return time.UnixMilli(v) }
	type view struct {
		Model       string
		Context     int64
		Usage       Usage
		Compactions int
		CompactedAt time.Time
		Started     time.Time
		Turns       int
		Waited      time.Duration
		Files       []string
	}
	check := func(name string, want view) {
		t.Helper()
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		s := tl.snapshot()
		got := view{s.Model, s.Context, s.Usage, s.Compactions, s.CompactedAt, s.Started, s.Turns, s.Waited, s.Files}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	want := view{
		Model: "gpt-5", Context: 2000,
		Usage:   Usage{Input: 1200, Output: 400, CacheRead: 800, Reasoning: 100},
		Started: ms(1798001000000), Turns: 1,
		Files: []string{"shelves/labels.txt", "notes/old.txt", "notes/new.txt", "shelves/top.txt"},
	}
	check("compaction running", want)

	sqliteExec(t, db, stages[1])
	want.Compactions, want.CompactedAt, want.Context = 1, ms(1798001020000), 0
	want.Usage.Input, want.Usage.Output = 3200, 550
	check("compacted", want)

	sqliteExec(t, db, stages[2])
	want.Context, want.Turns, want.Waited = 900, 2, 21*time.Second
	want.Usage = Usage{Input: 3800, Output: 600, CacheRead: 1100, Reasoning: 110}
	want.Files = append(want.Files, "bins/nails.txt")
	check("next turn", want)

	tl.stamp, tl.since = "", 0
	check("everything read again", want)
}

func TestOpencodeScreen(t *testing.T) {
	for fixture, want := range map[string]TitleState{
		"permission.txt": StateAttention,
		"question.txt":   StateAttention,
		"working.txt":    StateWorking,
		"idle.txt":       StateUnknown,
	} {
		if got := (opencodeAdapter{}).Screen(opencodeFixture(t, fixture)); got != want {
			t.Errorf("%s: got %q, want %q", fixture, got, want)
		}
	}
}

func TestOpencodeInput(t *testing.T) {
	const (
		bar  = "\x1b[38;2;118;153;254m┃\x1b[38;2;255;255;255m\x1b[48;2;32;32;32m"
		end  = "                    \x1b[48;2;8;8;8m"
		grey = "\x1b[38;2;128;128;128m"
	)
	box := func(rows ...string) string {
		lines := []string{"  " + bar + "  old message in the transcript" + end, ""}
		lines = append(lines, "  "+bar+end)
		for _, r := range rows {
			lines = append(lines, "  "+bar+"  "+r+end)
		}
		lines = append(lines, "  "+bar+end,
			"  "+bar+"  \x1b[38;2;118;153;254mBuild\x1b[38;2;255;255;255m "+grey+"·\x1b[38;2;255;255;255m Garden Model 2 "+grey+"Local"+end,
			"  \x1b[38;2;118;153;254m╹\x1b[38;2;32;32;32m"+strings.Repeat("▀", 40)+"\x1b[38;2;255;255;255m",
			"  "+grey+"/home/dev/garden:main\x1b[38;2;255;255;255m       shift+tab "+grey+"agents")
		return strings.Join(lines, "\n")
	}
	cases := []struct {
		name, screen, text string
	}{
		{"typed draft", box("water the beds"), "water the beds"},
		{"wrapped draft", box("water the beds and then", "plant the tomatoes"), "water the beds and then plant the tomatoes"},
		{"placeholder", box(grey + "Ask anything… \"Fix broken tests\"\x1b[38;2;255;255;255m"), ""},
		{"empty", box(), ""},
		{"permission dialog instead of box", opencodeFixture(t, "permission.txt"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, sugg := (opencodeAdapter{}).Input(c.screen)
			if text != c.text || sugg {
				t.Fatalf("got %q %v, want %q false", text, sugg, c.text)
			}
		})
	}
}

func TestOpencodeApproveKeys(t *testing.T) {
	if got := (opencodeAdapter{}).ApproveKeys(); !reflect.DeepEqual(got, []string{"Enter"}) {
		t.Fatalf("got %q", got)
	}
}
