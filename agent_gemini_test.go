package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGeminiMatches(t *testing.T) {
	for args, want := range map[string]bool{
		"node /opt/homebrew/bin/gemini": true,
		"/Users/dev/.nvm/versions/node/v22.1.0/bin/node --max-old-space-size=49152 /opt/homebrew/bin/gemini": true,
		"node /opt/homebrew/lib/node_modules/@google/gemini-cli/bundle/gemini.js --resume latest":            true,
		"node /usr/local/lib/node_modules/@google/gemini-cli/dist/index.js":                                  true,
		"/Users/dev/.npm/_npx/1a2b3c/node_modules/.bin/gemini":                                               true,
		"gemini -m gemini-2.5-pro":                                          true,
		"node /srv/bot/gemini.js":                                           false,
		"node /srv/app/dist/index.js":                                       false,
		"node /opt/homebrew/bin/gemini-mcp-server":                          false,
		"node /usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js": false,
		"omp --resume x.jsonl":                                              false,
	} {
		if got := (geminiAdapter{}).Matches(args); got != want {
			t.Errorf("Matches(%q) = %v, want %v", args, got, want)
		}
	}
}

func TestGeminiParseTitle(t *testing.T) {
	type res struct {
		state TitleState
		task  string
		ok    bool
	}
	pad := func(s string) string { return s + strings.Repeat(" ", 30) }
	for title, want := range map[string]res{
		pad("◇  Ready (demo)"):                   {StateIdle, "", true},
		pad("✋  Action Required (demo)"):         {StateAttention, "", true},
		pad("⏲  Working… (demo)"):                {StateWorking, "", true},
		pad("✦  Planning the retry loop (demo)"): {StateWorking, "", true},
		"✦  Weighing whether the fetcher should back off exponentially or linearly bef…": {StateWorking, "", true},
		pad("Gemini CLI (demo)"): {StateUnknown, "", true},
		"◇ Ready (demo)":         {StateUnknown, "", false},
		"✳ Claude Code":          {StateUnknown, "", false},
		"π > idle":               {StateUnknown, "", false},
		"user@host:~":            {StateUnknown, "", false},
	} {
		if s, task, ok := (geminiAdapter{}).ParseTitle(title); (res{s, task, ok}) != want {
			t.Errorf("%q: got %v %q %v, want %+v", title, s, task, ok, want)
		}
	}
}

func TestGeminiTranscript(t *testing.T) {
	started := time.Date(2026, 12, 23, 9, 0, 0, 0, time.Local)
	sum := sha256.Sum256([]byte("/work/demo"))
	legacy := hex.EncodeToString(sum[:])
	type file struct {
		path    string
		content string
		age     time.Duration // modified this long after started; negative means before
	}
	registry := file{"projects.json", `{"projects":{"/work/demo":"demo"}}`, -time.Hour}
	cases := []struct {
		name    string
		cwd     string
		cliHome bool // files live under $GEMINI_CLI_HOME instead of $HOME
		files   []file
		want    string
	}{
		{"registry slug, newest session", "/work/demo", false, []file{registry,
			{"tmp/demo/chats/session-2026-12-23T07-00-11111111.jsonl", "{}\n", 2 * time.Second},
			{"tmp/demo/chats/session-2026-12-22T07-00-22222222.jsonl", "{}\n", -time.Hour},
			{"tmp/demo/chats/session-2026-12-23T07-00-11111111.jsonl.tmp-123", "{}\n", time.Minute}},
			"tmp/demo/chats/session-2026-12-23T07-00-11111111.jsonl"},
		{"stale registry entry, owner marker", "/work/demo", false, []file{
			{"projects.json", `{"projects":{"/work/demo":"gone"}}`, -time.Hour},
			{"tmp/demo-1/.project_root", "/work/demo\n", -time.Hour},
			{"tmp/demo-1/chats/session-2026-12-23T07-00-33333333.jsonl", "{}\n", time.Second}},
			"tmp/demo-1/chats/session-2026-12-23T07-00-33333333.jsonl"},
		{"legacy hash folder and document", "/work/demo", false, []file{
			{"tmp/" + legacy + "/chats/session-2026-12-23T07-00-44444444.json", "{}", time.Second}},
			"tmp/" + legacy + "/chats/session-2026-12-23T07-00-44444444.json"},
		{"jsonl written after the document", "/work/demo", false, []file{registry,
			{"tmp/demo/chats/session-2026-12-23T07-00-55555555.json", "{}", time.Second},
			{"tmp/demo/chats/session-2026-12-23T07-00-55555555.jsonl", "{}\n", 3 * time.Second}},
			"tmp/demo/chats/session-2026-12-23T07-00-55555555.jsonl"},
		{"session older than the process", "/work/demo", false, []file{registry,
			{"tmp/demo/chats/session-2026-12-22T07-00-66666666.jsonl", "{}\n", -time.Minute}},
			""},
		{"another project", "/work/other", false, []file{registry,
			{"tmp/demo/chats/session-2026-12-23T07-00-77777777.jsonl", "{}\n", time.Second}},
			""},
		{"GEMINI_CLI_HOME", "/work/demo", true, []file{registry,
			{"tmp/demo/chats/session-2026-12-23T07-00-88888888.jsonl", "{}\n", time.Second}},
			"tmp/demo/chats/session-2026-12-23T07-00-88888888.jsonl"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("GEMINI_CLI_HOME", "")
			root := filepath.Join(home, ".gemini")
			if c.cliHome {
				cli := t.TempDir()
				t.Setenv("GEMINI_CLI_HOME", cli)
				root = filepath.Join(cli, ".gemini")
			}
			for _, f := range c.files {
				geminiWriteFile(t, filepath.Join(root, f.path), f.content, started.Add(f.age))
			}
			want := ""
			if c.want != "" {
				want = filepath.Join(root, c.want)
			}
			if got := (geminiAdapter{}).Transcript(nil, c.cwd, started); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

// The CLI keys a project by its real path, while tmux may report the pane's path via a symlink.
func TestGeminiTranscriptSymlinkedCwd(t *testing.T) {
	started := time.Now().Add(-time.Minute)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GEMINI_CLI_HOME", "")
	resolved, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(resolved, link); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".gemini")
	geminiWriteFile(t, filepath.Join(root, "projects.json"), `{"projects":{"`+resolved+`":"proj"}}`, started)
	want := filepath.Join(root, "tmp", "proj", "chats", "session-2026-12-23T07-00-99999999.jsonl")
	geminiWriteFile(t, want, "{}\n", time.Now())
	if got := (geminiAdapter{}).Transcript(nil, link, started); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func geminiWriteFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestGeminiTailer(t *testing.T) {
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
			Goal: "add a retry to the weather fetcher", GoalAt: at("2026-12-23T09:00:01Z"),
			LastText: "Found it; adding the loop.", LastTextAt: at("2026-12-23T09:00:06Z"),
			Action: "Shell · Run the fetcher tests", ActionAt: at("2026-12-23T09:00:06Z"),
			Pending: []string{"Shell"}, PendingAt: at("2026-12-23T09:00:06Z"), ErrStreak: 2,
			Phases: []Phase{{Name: "Todos", Tasks: []Task{
				{"Read the fetcher", "completed"}, {"Add retry loop", "in_progress"}, {"Run tests", "pending"}}}},
			Tokens: 3050, LastEvent: at("2026-12-23T09:00:06.1Z"),
			Model: "gemini-2.5-pro", Context: 1000, Usage: Usage{Input: 2850, Output: 200, Reasoning: 70},
			Started: at("2026-12-23T09:00:01Z"), Turns: 1,
		}},
		{"ended.jsonl", Session{
			Goal: "rename the config flag in @config.go", GoalAt: at("2026-12-23T10:00:00Z"),
			LastText: "Renamed `--cfg` to `--config`.\n\n**DONE:** flag renamed", LastTextAt: at("2026-12-23T10:00:05Z"),
			TurnEnded: true, Action: "Edit · /work/demo/config.go", ActionAt: at("2026-12-23T10:00:02Z"),
			Tokens: 1100, LastEvent: at("2026-12-23T10:00:05.5Z"),
			Model: "gemini-2.5-pro", Context: 500, Usage: Usage{Input: 600, Output: 200, CacheRead: 300, Reasoning: 30},
			Started: at("2026-12-23T10:00:00Z"), Turns: 1, Files: []string{"/work/demo/config.go"},
		}},
		{"cancelled.jsonl", Session{
			Goal: "delete the build cache", GoalAt: at("2026-12-23T11:00:00Z"),
			LastText: "Removing the cache.", LastTextAt: at("2026-12-23T11:00:01Z"),
			TurnEnded: true, Action: "Shell · Remove the build cache", ActionAt: at("2026-12-23T11:00:01Z"),
			Tokens: 320, LastEvent: at("2026-12-23T11:00:09.1Z"),
			Model: "gemini-2.5-flash", Context: 300, Usage: Usage{Input: 300, Output: 20},
			Started: at("2026-12-23T11:00:00Z"), Turns: 1,
		}},
		{"interrupted.jsonl", Session{
			Goal: "now translate it to French", GoalAt: at("2026-12-23T12:01:00Z"),
			LastText: "The README covers install and usage.", LastTextAt: at("2026-12-23T12:00:02Z"),
			TurnEnded: true, Tokens: 230, LastEvent: at("2026-12-23T12:01:04Z"),
			Model: "gemini-2.5-flash", Context: 200, Usage: Usage{Input: 200, Output: 30},
			Started: at("2026-12-23T12:00:00Z"), Turns: 2, Waited: 58 * time.Second,
		}},
		// The summary lands in front of the kept turn, so the reply after it sets the context.
		{"compressed.jsonl", Session{
			Goal: "mark them done", GoalAt: at("2026-12-23T13:03:00Z"),
			LastText: "Marked all three done.", LastTextAt: at("2026-12-23T13:03:02Z"),
			TurnEnded: true, Tokens: 445, LastEvent: at("2026-12-23T13:03:02.1Z"),
			Model: "gemini-2.5-flash", Context: 300, Usage: Usage{Input: 200, Output: 45, CacheRead: 200, Reasoning: 15},
			Compactions: 1, CompactedAt: at("2026-12-23T13:02:00Z"),
			Started: at("2026-12-23T13:00:01Z"), Turns: 2, Waited: 2*time.Minute + 57*time.Second,
		}},
		{"legacy.json", Session{
			Goal: "bump the go version", GoalAt: at("2026-12-23T14:00:00Z"),
			LastText: "Updating go.mod.", LastTextAt: at("2026-12-23T14:00:02Z"),
			Action: "WriteFile · /work/demo/go.mod", ActionAt: at("2026-12-23T14:00:02Z"),
			Pending: []string{"WriteFile"}, PendingAt: at("2026-12-23T14:00:02Z"),
			Tokens: 275, LastEvent: at("2026-12-23T14:00:04Z"),
			Model: "gemini-2.5-pro", Context: 150, Usage: Usage{Input: 180, Output: 45, CacheRead: 50, Reasoning: 5},
			Started: at("2026-12-23T14:00:00Z"), Turns: 1, Files: []string{"/work/demo/go.sum"},
		}},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			path := filepath.Join("testdata", "gemini", c.fixture)
			tl := newGeminiTailer(path)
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

// Records arrive in pieces, a call is appended again when it finishes, and a rewritten
// file restarts parsing.
func TestGeminiTailerIncremental(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "gemini", "working.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	tl := newGeminiTailer(path)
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
	upToCall := len(strings.Join(lines[:12], ""))
	if s := step(data[:upToCall-30]); len(s.Pending) != 0 || s.ErrStreak != 2 || s.LastText != "I'll plan this first." {
		t.Fatalf("half a call record: pending=%v errs=%d text=%q", s.Pending, s.ErrStreak, s.LastText)
	}
	if s := step(data[:upToCall]); len(s.Pending) != 1 || s.TurnEnded {
		t.Fatalf("call record complete: pending=%v ended=%v", s.Pending, s.TurnEnded)
	}
	done := strings.Replace(lines[11], `"status":"scheduled"`, `"status":"success"`, 1)
	final := `{"id":"g-4","timestamp":"2026-12-23T09:00:09.000Z","type":"gemini","content":"Retry added; tests pass."}` + "\n"
	if s := step([]byte(string(data) + done + final)); len(s.Pending) != 0 || !s.TurnEnded || s.ErrStreak != 0 || s.LastText != "Retry added; tests pass." {
		t.Fatalf("finished: pending=%v ended=%v errs=%d text=%q", s.Pending, s.TurnEnded, s.ErrStreak, s.LastText)
	}
	if s := step([]byte(strings.Join(lines[:4], ""))); s.Action != "" || s.Tokens != 0 || s.Phases != nil || s.Goal != "add a retry to the weather fetcher" {
		t.Fatalf("after rewrite: %+v", s)
	}
}

// Right after a compaction the context is unknown until the next reply; appending that reply
// counts the compaction once.
func TestGeminiTailerCompaction(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "gemini", "compressed.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Index(string(data), `{"id":"u-3"`)
	path := filepath.Join(t.TempDir(), "session.jsonl")
	tl := newGeminiTailer(path)
	for _, c := range []struct {
		content     []byte
		context     int64
		compactions int
	}{
		{data[:cut], 0, 1},
		{data, 300, 1},
	} {
		if err := os.WriteFile(path, c.content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		if s := tl.snapshot(); s.Context != c.context || s.Compactions != c.compactions {
			t.Fatalf("%d bytes: context=%d compactions=%d, want %d %d", len(c.content), s.Context, s.Compactions, c.context, c.compactions)
		}
	}
}

// A whole-document session is re-read when it changes; a read that catches it mid-write keeps
// the last good state.
func TestGeminiTailerDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	tl := newGeminiTailer(path)
	doc := func(goal string) string {
		return `{"sessionId":"s","lastUpdated":"2026-12-23T14:00:00.000Z","messages":[{"id":"u","timestamp":"2026-12-23T14:00:00.000Z","type":"user","content":"` + goal + `"}]}`
	}
	for i, c := range []struct{ content, goal string }{
		{doc("first goal"), "first goal"},
		{doc("second goal")[:40], "first goal"},
		{doc("third goal"), "third goal"},
	} {
		mt := time.Now().Add(time.Duration(i) * time.Second)
		geminiWriteFile(t, path, c.content, mt)
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		if got := tl.snapshot().Goal; got != c.goal {
			t.Fatalf("step %d: goal %q, want %q", i, got, c.goal)
		}
	}
}

func TestGeminiScreen(t *testing.T) {
	for fixture, want := range map[string]TitleState{
		"dialog.txt":  StateAttention,
		"working.txt": StateUnknown,
	} {
		b, err := os.ReadFile(filepath.Join("testdata", "gemini", fixture))
		if err != nil {
			t.Fatal(err)
		}
		if got := (geminiAdapter{}).Screen(string(b)); got != want {
			t.Errorf("%s: got %q, want %q", fixture, got, want)
		}
	}
}

func TestGeminiInput(t *testing.T) {
	top := "\x1b[38;2;95;95;95m" + strings.Repeat("▄", 40)
	bottom := "\x1b[38;2;95;95;95m\x1b[49m" + strings.Repeat("▀", 40)
	footer := "\x1b[39m \x1b[38;2;175;175;175mworkspace (/directory)\x1b[39m"
	row := func(marker, body string) string {
		return "\x1b[39m\x1b[48;2;95;95;95m \x1b[38;2;215;175;255m" + marker + " " + body
	}
	box := func(rows ...string) string {
		return strings.Join(append(append([]string{"\x1b[38;2;95;95;95m✦ \x1b[39mDone.", top}, rows...), bottom, footer), "\n")
	}
	cursor := "\x1b[7m\x1b[39m \x1b[0m\x1b[48;2;95;95;95m"
	dialog, err := os.ReadFile(filepath.Join("testdata", "gemini", "dialog.txt"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		screen string
		text   string
	}{
		{"typed draft", box(row(">", "\x1b[38;2;255;255;255mfix the login test"+cursor)), "fix the login test"},
		{"multi-line draft", box(row(">", "\x1b[38;2;255;255;255mfirst line\x1b[39m"), "   \x1b[38;2;255;255;255msecond line"+cursor), "first line\nsecond line"},
		{"placeholder", box(row(">", "\x1b[7m\x1b[39m \x1b[0m\x1b[38;2;175;175;175m\x1b[48;2;95;95;95m Type your message or @path/to/file\x1b[39m")), ""},
		{"shell mode", box(row("!", "\x1b[38;2;255;255;255mgit status"+cursor)), "git status"},
		{"rule instead of half blocks", strings.Join([]string{strings.Repeat("─", 40), " > fix it", footer}, "\n"), "fix it"},
		{"dialog instead of box", "✦ Removing the build folder.\n" + string(dialog[strings.Index(string(dialog), "╭"):]), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, sugg := (geminiAdapter{}).Input(c.screen)
			if text != c.text || sugg {
				t.Fatalf("got %q %v, want %q false", text, sugg, c.text)
			}
		})
	}
}
