package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClaudeMatches(t *testing.T) {
	for args, want := range map[string]bool{
		"claude": true,
		"/Users/dev/.local/bin/claude --resume abc":                                                              true,
		"/Users/dev/.local/share/claude/versions/bundles/2.1.355@x/claude.app/Contents/MacOS/claude --continue":  true,
		"node /usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js":                                      true,
		"/Applications/Claude.app/Contents/MacOS/Claude":                                                         false,
		"/Applications/Claude.app/Contents/Frameworks/Claude Helper.app/Contents/MacOS/Claude Helper --type=gpu": false,
		"/Users/dev/Library/Application Support/Claude/claude-code/2.1.355/claude --args-from-env":               false,
		"/opt/claude/Claude.app/Contents/MacOS/claude":                                                           false,
		"claude-squad":         false,
		"node /srv/app/cli.js": false,
		"omp --resume x.jsonl": false,
	} {
		if got := (claudeAdapter{}).Matches(args); got != want {
			t.Errorf("Matches(%q) = %v, want %v", args, got, want)
		}
	}
}

func TestClaudeParseTitle(t *testing.T) {
	type res struct {
		state TitleState
		task  string
		ok    bool
	}
	for title, want := range map[string]res{
		"✳ Claude Code":             {StateUnknown, "", true},
		"✳ Fix flaky fetcher tests": {StateUnknown, "Fix flaky fetcher tests", true},
		"π > idle":                  {StateUnknown, "", false},
		"user@host:~":               {StateUnknown, "", false},
	} {
		if s, task, ok := (claudeAdapter{}).ParseTitle(title); (res{s, task, ok}) != want {
			t.Errorf("%q: got %v %q %v, want %+v", title, s, task, ok, want)
		}
	}
}

func TestClaudeTranscript(t *testing.T) {
	started := time.Date(2026, 12, 23, 9, 0, 0, 0, time.Local)
	procStart := started.UTC().Format("Mon Jan _2 15:04:05 2006")
	const id = "0b6f2c1e-1111-4a2b-9c3d-000000000001"
	type file struct {
		path string
		age  time.Duration // modified this long after started; negative means before
	}
	cases := []struct {
		name    string
		cwd     string
		reg     string // ~/.claude/sessions/4242.json, "" for none
		files   []file
		want    string
		startAt time.Time
	}{
		{"registered session", "/work/demo",
			`{"pid":4242,"sessionId":"` + id + `","cwd":"/work/demo","procStart":"` + procStart + `"}`,
			[]file{{"projects/-work-demo/" + id + ".jsonl", time.Second}, {"projects/-work-demo/other.jsonl", time.Minute}},
			"projects/-work-demo/" + id + ".jsonl", started},
		{"registered under the session's own cwd", "/work/demo/sub",
			`{"pid":4242,"sessionId":"` + id + `","cwd":"/work/demo","procStart":"` + procStart + `"}`,
			[]file{{"projects/-work-demo/" + id + ".jsonl", time.Second}},
			"projects/-work-demo/" + id + ".jsonl", started},
		{"registered, folder unknown", "/elsewhere",
			`{"pid":4242,"sessionId":"` + id + `","procStart":"` + procStart + `"}`,
			[]file{{"projects/-moved-dir/" + id + ".jsonl", time.Second}},
			"projects/-moved-dir/" + id + ".jsonl", started},
		{"registered, nothing written yet", "/work/demo",
			`{"pid":4242,"sessionId":"` + id + `","cwd":"/work/demo","procStart":"` + procStart + `"}`,
			[]file{{"projects/-work-demo/other.jsonl", time.Minute}},
			"", started},
		{"startedAt when procStart is missing", "/work/demo",
			`{"pid":4242,"sessionId":"` + id + `","cwd":"/work/demo","startedAt":` + strconv.FormatInt(started.Add(3*time.Second).UnixMilli(), 10) + `}`,
			[]file{{"projects/-work-demo/" + id + ".jsonl", time.Second}, {"projects/-work-demo/other.jsonl", time.Minute}},
			"projects/-work-demo/" + id + ".jsonl", started},
		{"other process's registration falls back to newest", "/work/my_app.v2",
			`{"pid":4242,"sessionId":"` + id + `","cwd":"/work/my_app.v2","procStart":"Mon Dec 21 08:00:00 2026"}`,
			[]file{{"projects/-work-my-app-v2/new.jsonl", 2 * time.Second}, {"projects/-work-my-app-v2/old.jsonl", -time.Hour}},
			"projects/-work-my-app-v2/new.jsonl", started},
		{"no registration, transcript older than process", "/work/demo", "",
			[]file{{"projects/-work-demo/old.jsonl", -time.Minute}},
			"", started},
		{"long folder name is cut and hashed", "/" + strings.Repeat("a", 220), "",
			[]file{{"projects/-" + strings.Repeat("a", 199) + "-1x2y3z/s.jsonl", time.Second}},
			"projects/-" + strings.Repeat("a", 199) + "-1x2y3z/s.jsonl", started},
		{"unknown start time", "/work/demo",
			`{"pid":4242,"sessionId":"` + id + `","cwd":"/work/demo","procStart":"` + procStart + `"}`,
			nil, "", time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			root := filepath.Join(home, ".claude")
			if c.reg != "" {
				claudeWriteFile(t, filepath.Join(root, "sessions", "4242.json"), c.reg)
				claudeWriteFile(t, filepath.Join(root, "sessions", "4242.abc.key"), "x")
			}
			for _, f := range c.files {
				p := filepath.Join(root, f.path)
				claudeWriteFile(t, p, "{}\n")
				mt := started.Add(f.age)
				if err := os.Chtimes(p, mt, mt); err != nil {
					t.Fatal(err)
				}
			}
			want := ""
			if c.want != "" {
				want = filepath.Join(root, c.want)
			}
			if got := (claudeAdapter{}).Transcript(nil, c.cwd, c.startAt); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func claudeWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeTailer(t *testing.T) {
	at := func(s string) time.Time {
		ts, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	cases := []struct {
		fixture string
		want    Session
	}{
		{"working.jsonl", Session{
			Version: "2.1.355",
			Goal:    "add a retry to the weather fetcher", GoalAt: at("2026-12-23T09:00:00Z"),
			LastText: "I'll track this with a short plan.", LastTextAt: at("2026-12-23T09:00:02.1Z"),
			Action: "Read · /work/demo/fetch/client.go", ActionAt: at("2026-12-23T09:00:14Z"),
			Pending: []string{"Read"}, PendingAt: at("2026-12-23T09:00:14Z"), ErrStreak: 2,
			Phases: []Phase{{Name: "Todos", Tasks: []Task{
				{"Read the fetcher", "completed"}, {"Add retry loop", "in_progress"}, {"Run tests", "pending"}}}},
			Cost: 2, LastEvent: at("2026-12-23T09:00:14Z"),
			Model: "claude-opus-5-5", Context: 10, Usage: Usage{Input: 40, Output: 80},
			Started: at("2026-12-23T09:00:00Z"), Turns: 1,
		}},
		{"ended.jsonl", Session{
			Goal: "rename the config flag", GoalAt: at("2026-12-23T10:00:00Z"),
			LastText: "Renamed `--cfg` to `--config`.\n\n**DONE:** flag renamed", LastTextAt: at("2026-12-23T10:00:06Z"),
			TurnEnded: true, Action: "Edit · /work/demo/config.go", ActionAt: at("2026-12-23T10:00:03Z"),
			LastEvent: at("2026-12-23T10:00:06.5Z"),
			Started:   at("2026-12-23T10:00:00Z"), Turns: 1, Files: []string{"/work/demo/config.go"},
		}},
		{"interrupted.jsonl", Session{
			Goal: "delete the build cache", GoalAt: at("2026-12-23T11:00:00Z"),
			TurnEnded: true, Action: "Bash · Remove the build cache", ActionAt: at("2026-12-23T11:00:02Z"),
			ErrStreak: 1, LastEvent: at("2026-12-23T11:00:20Z"),
			Started: at("2026-12-23T11:00:00Z"), Turns: 1,
		}},
		{"commands.jsonl", Session{
			Goal: "/review:pr 42 --strict", GoalAt: at("2026-12-23T12:00:03Z"),
			LastEvent: at("2026-12-23T12:00:05Z"),
			Started:   at("2026-12-23T12:00:00Z"), Turns: 2,
		}},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			path := filepath.Join("testdata", "claude", c.fixture)
			tl := newClaudeTailer(path)
			if err := tl.update(); err != nil {
				t.Fatal(err)
			}
			got := withoutDrift(*tl.snapshot())
			c.want.File = path
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// Lines arrive in pieces while Claude Code writes; a rewritten file restarts parsing.
func TestClaudeTailerIncremental(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "claude", "ended.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	tl := newClaudeTailer(path)
	step := func(content []byte) *Session {
		t.Helper()
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		return tl.snapshot()
	}
	lines := strings.SplitAfter(string(data), "\n")
	upToCall := len(lines[0]) + len(lines[1])
	if s := step(data[:upToCall-30]); len(s.Pending) != 0 || s.Goal != "rename the config flag" {
		t.Fatalf("half a call line: pending=%v goal=%q", s.Pending, s.Goal)
	}
	if s := step(data[:upToCall]); len(s.Pending) != 1 || s.Pending[0] != "Edit" || s.TurnEnded {
		t.Fatalf("call line complete: pending=%v ended=%v", s.Pending, s.TurnEnded)
	}
	if s := step(data); len(s.Pending) != 0 || !s.TurnEnded {
		t.Fatalf("whole file: pending=%v ended=%v", s.Pending, s.TurnEnded)
	}
	if s := step([]byte(lines[0])); s.Action != "" || s.TurnEnded || s.Goal != "rename the config flag" {
		t.Fatalf("after rewrite: %+v", s)
	}
}

func TestClaudeScreen(t *testing.T) {
	for fixture, want := range map[string]TitleState{
		"dialog.txt":   StateAttention,
		"question.txt": StateAttention,
		"working.txt":  StateUnknown,
	} {
		b, err := os.ReadFile(filepath.Join("testdata", "claude", fixture))
		if err != nil {
			t.Fatal(err)
		}
		if got := (claudeAdapter{}).Screen(string(b)); got != want {
			t.Errorf("%s: got %q, want %q", fixture, got, want)
		}
	}
}

func TestClaudeInput(t *testing.T) {
	rule := "\x1b[38;5;244m" + strings.Repeat("─", 40)
	status := "\x1b[39m  \x1b[36mOpus 5.6 \x1b[38;5;248m│ \x1b[2mdemo\x1b[0m"
	box := func(rows ...string) string {
		return strings.Join(append(append([]string{"\x1b[48;5;236m❯ \x1b[38;5;231mold prompt\x1b[39m", "", rule}, rows...), rule, status), "\n")
	}
	cases := []struct {
		name       string
		screen     string
		text       string
		suggestion bool
	}{
		{"typed draft", box("\x1b[39m❯\u00a0fix the login test   "), "fix the login test", false},
		{"multi-line draft", box("\x1b[39m❯\u00a0first line", "  second line   "), "first line\nsecond line", false},
		{"suggestion", box("\x1b[39m❯\u00a0\x1b[2mrun the tests again\x1b[0m   "), "run the tests again", true},
		{"placeholder", box("\x1b[39m❯\u00a0\x1b[2mTry \"refactor <file> to…\"\x1b[0m"), "", false},
		{"empty", box("\x1b[39m❯\u00a0      "), "", false},
		{"dialog instead of box", " Do you want to proceed?\n \x1b[38;5;153m❯ \x1b[38;5;248m1. \x1b[38;5;153mYes", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, sugg := (claudeAdapter{}).Input(c.screen)
			if text != c.text || sugg != c.suggestion {
				t.Fatalf("got %q %v, want %q %v", text, sugg, c.text, c.suggestion)
			}
		})
	}
}

func claudeFixture(t *testing.T, name string) *Session {
	t.Helper()
	tl := newClaudeTailer(filepath.Join("testdata", "claude", name))
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	return tl.snapshot()
}

// Streamed lines of one response repeat its usage; tool results, meta lines, the compact
// summary and sidechain lines are not prompts or usage.
func TestClaudeSessionStats(t *testing.T) {
	at := func(sec int) time.Time { return time.Date(2026, 12, 23, 13, 0, sec, 0, time.UTC) }
	type stats struct {
		Model       string
		Context     int64
		ContextMax  int64
		Usage       Usage
		Compactions int
		CompactedAt time.Time
		Started     time.Time
		Turns       int
		Waited      time.Duration
		Files       []string
	}
	want := stats{
		Model: "claude-opus-5-5", Context: 4005,
		Usage:       Usage{Input: 13, Output: 400, CacheRead: 36300, CacheWrite: 5650, Reasoning: 25},
		Compactions: 1, CompactedAt: at(90), Started: at(0), Turns: 2, Waited: time.Minute,
		Files: []string{"/work/cache/lru_test.go", "/work/cache/lru.go", "/work/notes/bench.ipynb"},
	}
	check := func(t *testing.T, s *Session) {
		t.Helper()
		got := stats{s.Model, s.Context, s.ContextMax, s.Usage, s.Compactions, s.CompactedAt, s.Started, s.Turns, s.Waited, s.Files}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got  %+v\nwant %+v", got, want)
		}
		if s.ContextWindow() != 200_000 {
			t.Fatalf("window %d, want 200000", s.ContextWindow())
		}
	}
	t.Run("in window", func(t *testing.T) { check(t, claudeFixture(t, "stats.jsonl")) })
	// The same lines followed by more than the read window of tool output still count.
	t.Run("before window", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("testdata", "claude", "stats.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		pad := `{"parentUuid":"m7","isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_pad","type":"tool_result","content":"` +
			strings.Repeat("x", 1<<20) + `"}]},"uuid":"pad","timestamp":"2026-12-23T13:02:00.000Z"}` + "\n"
		path := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(path, append(data, strings.Repeat(pad, fullWindow>>20+1)...), 0o644); err != nil {
			t.Fatal(err)
		}
		tl := newClaudeTailer(path)
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		check(t, tl.snapshot())
	})
}

// Model ids do not tell the 1M-context variant; a prompt larger than 200k does.
func TestClaudeLongContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	line := `{"parentUuid":"u1","isSidechain":false,"message":{"model":"claude-opus-5-5","id":"msg_x","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"cache_creation_input_tokens":6000,"cache_read_input_tokens":250000,"output_tokens":12}},"type":"assistant","uuid":"m1","timestamp":"2026-12-23T14:00:00.000Z"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	tl := newClaudeTailer(path)
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	if s := tl.snapshot(); s.Context != 256_004 || s.ContextWindow() != 1_000_000 {
		t.Fatalf("context %d of %d, want 256004 of 1000000", s.Context, s.ContextWindow())
	}
}

func TestClaudeTaskPhases(t *testing.T) {
	cases := []struct {
		fixture string
		want    []Phase
	}{
		{"tasks.jsonl", []Phase{{Name: "Tasks", Tasks: []Task{
			{"Measure hit rate", "completed"}, {"Enable in staging (eu)", "in_progress"}, {"Roll out to prod", "pending"}}}}},
		// A finished list is cleared by the next TaskCreate; deleted tasks go; TaskGet refreshes status.
		{"tasks_reset.jsonl", []Phase{{Name: "Tasks", Tasks: []Task{{"gamma", "in_progress"}}}}},
		// TaskList replaces the list; a TodoWrite list stays beside it.
		{"tasklist.jsonl", []Phase{
			{Name: "Todos", Tasks: []Task{{"Draft the email", "in_progress"}}},
			{Name: "Tasks", Tasks: []Task{{"Pick a venue", "completed"}, {"Book catering", "pending"}}}}},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			if got := claudeFixture(t, c.fixture).Phases; !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestClaudeJobs(t *testing.T) {
	cases := []struct {
		fixture string
		jobs    []Job
		jobsAt  string
	}{
		{"jobs.jsonl", []Job{
			{ID: "toolu_ag1", Type: "agent", Status: "completed", Label: "Survey call sites"},
			{ID: "toolu_ag2", Type: "agent", Status: "completed", Label: "Review docs config", Stage: `Agent "Review docs config" finished`},
			{ID: "toolu_bg1", Type: "bash", Status: "running", Label: "Watch the docs build", Stage: "built 9 of 12"},
			{ID: "toolu_bg2", Type: "bash", Status: "killed", Label: "Tail server log"},
			{ID: "toolu_bg3", Type: "bash", Status: "running", Label: "python3 -m http.server 8000"},
			{ID: "toolu_mon", Type: "monitor", Status: "running", Label: "PR 12 checks", Stage: "lint: pass"},
			{ID: "bold55", Type: "task", Status: "failed", Label: "Sync assets", Stage: `Background command "Sync assets" failed with exit code 2`},
		}, "2026-12-23T16:00:32Z"},
		{"jobs_interrupted.jsonl", []Job{
			{ID: "toolu_ag9", Type: "agent", Status: "killed", Label: "Bisect the regression"},
		}, "2026-12-23T17:00:09Z"},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			s := claudeFixture(t, c.fixture)
			if !reflect.DeepEqual(s.Jobs, c.jobs) {
				t.Fatalf("jobs\ngot  %+v\nwant %+v", s.Jobs, c.jobs)
			}
			if want, _ := time.Parse(time.RFC3339, c.jobsAt); !s.JobsAt.Equal(want) {
				t.Fatalf("jobs at %v, want %v", s.JobsAt, want)
			}
			if len(s.Pending) != 0 {
				t.Fatalf("pending = %v", s.Pending)
			}
		})
	}
}

func TestClaudeLiveState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".claude", "sessions", "4242.json")
	mtime := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	write := func(content string) {
		claudeWriteFile(t, path, content)
		mtime = mtime.Add(time.Second)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	type res struct {
		state TitleState
		ok    bool
	}
	cases := []struct {
		name, content string
		want          res
	}{
		{"busy", `{"pid":4242,"status":"busy"}`, res{StateWorking, true}},
		{"idle", `{"pid":4242,"status":"idle"}`, res{StateIdle, true}},
		{"permission prompt", `{"pid":4242,"status":"waiting","waitingFor":"permission prompt"}`, res{StateAttention, true}},
		{"turn over, background shell running", `{"pid":4242,"status":"shell"}`, res{StateIdle, true}},
		{"unknown status", `{"pid":4242,"status":"compacting"}`, res{StateUnknown, false}},
		{"half-written file", `{"pid":4242,"sta`, res{StateUnknown, false}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			write(c.content)
			if s, ok := (claudeAdapter{}).LiveState(4242); (res{s, ok}) != c.want {
				t.Fatalf("got %v %v, want %+v", s, ok, c.want)
			}
		})
	}
	t.Run("unchanged mtime is served from cache", func(t *testing.T) {
		write(`{"pid":4242,"status":"busy"}`)
		_, _ = (claudeAdapter{}).LiveState(4242)
		claudeWriteFile(t, path, `{"pid":4242,"status":"idle"}`)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if s, _ := (claudeAdapter{}).LiveState(4242); s != StateWorking {
			t.Fatalf("got %v, want cached working", s)
		}
	})
	t.Run("no registration", func(t *testing.T) {
		if s, ok := (claudeAdapter{}).LiveState(1); ok || s != StateUnknown {
			t.Fatalf("got %v %v", s, ok)
		}
	})
}
