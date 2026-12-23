package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCodexMatches(t *testing.T) {
	cases := []struct {
		args string
		want bool
	}{
		{"/home/u/.nvm/versions/node/v22/lib/node_modules/@openai/codex/node_modules/@openai/codex-darwin-arm64/vendor/aarch64-apple-darwin/bin/codex -s read-only", true},
		{"codex", true},
		{"node /home/u/.nvm/versions/node/v22/bin/codex --model gpt-x", true},
		{"node /usr/local/lib/node_modules/@openai/codex/bin/codex.js resume --last", true},
		{"/home/u/.codex/packages/app-server-daemon/releases/0.167.0/bin/codex app-server --listen unix:// --managed-daemon", false},
		{"/home/u/.codex/packages/app-server-daemon/releases/0.167.0/bin/codex app-server daemon pid-update-loop", false},
		{"/home/u/.codex/packages/app-server-daemon/releases/0.167.0/bin/codex-code-mode-host", false},
		{"/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex exec --json", false},
		{"/Applications/ChatGPT.app/Contents/Frameworks/Codex Framework.framework/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif) --type=gpu-process", false},
		{"vim codex.go", false},
		{"node /srv/app/server.js", false},
		{"/bin/zsh -l", false},
	}
	for _, c := range cases {
		if got := (codexAdapter{}).Matches(c.args); got != c.want {
			t.Errorf("Matches(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

// One pane runs either the node wrapper above the native binary (older node spawns it) or the
// native binary alone (newer node execs it); both resolve to a single agent pid.
func TestCodexOneAgentPerPane(t *testing.T) {
	native := "/home/u/.nvm/versions/node/v22/lib/node_modules/@openai/codex/vendor/aarch64-apple-darwin/bin/codex"
	pt := procTable{
		children: map[int][]int{100: {101}, 101: {102}, 102: {103}, 200: {201}},
		procs: map[int]proc{
			100: {args: "-zsh"},
			101: {args: "node /home/u/.nvm/versions/node/v22/bin/codex"},
			102: {args: native},
			103: {args: native + " app-server --listen unix:// --managed-daemon"},
			200: {args: native + " -a on-request"},
			201: {args: native + " app-server --listen unix://"},
		},
	}
	if got := pt.find(100, codexAdapter{}.Matches); got != 101 {
		t.Errorf("wrapper pane: got pid %d, want the wrapper 101", got)
	}
	if got := pt.find(200, codexAdapter{}.Matches); got != 200 {
		t.Errorf("exec'd pane: got pid %d, want 200", got)
	}
}

func TestCodexParseTitle(t *testing.T) {
	type res struct {
		state TitleState
		task  string
		ok    bool
	}
	for title, want := range map[string]res{
		"[ ! ] Action Required | Fix flaky test | widget": {StateAttention, "Fix flaky test", true},
		"[ . ] Action Required | Fix flaky test | widget": {StateAttention, "Fix flaky test", true},
		"[ ! ] Action Required | widget":                  {StateAttention, "", true},
		"⠴ Fix flaky test | widget":                       {StateUnknown, "Fix flaky test", true},
		"⠴ widget":                                        {StateUnknown, "", false},
		"Fix flaky test | widget":                         {StateUnknown, "", false},
		"widget":                                          {StateUnknown, "", false},
		"":                                                {StateUnknown, "", false},
	} {
		if s, task, ok := (codexAdapter{}).ParseTitle(title); (res{s, task, ok}) != want {
			t.Errorf("%q: got %v %q %v, want %+v", title, s, task, ok, want)
		}
	}
}

func writeCodexRollout(t *testing.T, path, cwd, originator, source string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"timestamp":"2026-12-23T09:00:00.000Z","type":"session_meta","payload":{"id":"x","cwd":"` + cwd +
		`","originator":"` + originator + `","source":` + source + `}}` + "\n"
	if err := os.WriteFile(path, []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestCodexTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	proj := filepath.Join(home, "widget")
	other := filepath.Join(home, "other")
	for _, d := range []string{proj, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Date(2026, 12, 23, 9, 0, 0, 0, time.Local)
	at := func(m int) time.Time { return started.Add(time.Duration(m) * time.Minute) }
	day := filepath.Join(home, ".codex/sessions/2026/12/23")
	old := filepath.Join(home, ".codex/sessions/2026/12/20")
	f := func(dir, name string) string { return filepath.Join(dir, "rollout-"+name+".jsonl") }

	tui := f(day, "tui")
	writeCodexRollout(t, tui, proj, "codex-tui", `"vscode"`, at(5))
	resumed := f(old, "resumed") // a resumed session keeps appending to its old day's file
	writeCodexRollout(t, resumed, other, "codex-tui", `"cli"`, at(7))
	writeCodexRollout(t, f(day, "sub"), proj, "codex-tui", `{"subagent":{"thread_spawn":{"depth":1}}}`, at(9))
	writeCodexRollout(t, f(day, "exec"), proj, "codex_exec", `"exec"`, at(9))
	writeCodexRollout(t, f(day, "desktop"), proj, "Codex Desktop", `"vscode"`, at(9))
	writeCodexRollout(t, f(day, "before"), proj, "codex-tui", `"cli"`, at(-5))
	if err := os.WriteFile(filepath.Join(day, "rollout-done.jsonl.zst"), []byte("zstd"), 0o644); err != nil {
		t.Fatal(err)
	}
	execOnly := filepath.Join(home, "execonly")
	writeCodexRollout(t, f(day, "exec2"), execOnly, "codex_exec", `"exec"`, at(3))

	a := codexAdapter{}
	cases := []struct {
		name string
		open []string
		cwd  string
		want string
	}{
		{"interactive beats newer exec, subagent and desktop", nil, proj, tui},
		{"cwd through a symlink", nil, filepath.Join(home, "link"), tui},
		{"resumed file in an older day dir", nil, other, resumed},
		{"exec session when nothing else", nil, execOnly, f(day, "exec2")},
		{"unknown cwd", nil, filepath.Join(home, "nowhere"), ""},
		{"open rollout wins, subagent skipped", []string{f(day, "sub"), resumed, "/tmp/x.log"}, proj, resumed},
	}
	if err := os.Symlink(proj, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := a.Transcript(c.open, c.cwd, started); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}

	t.Run("CODEX_HOME", func(t *testing.T) {
		ch := filepath.Join(home, "alt")
		alt := f(filepath.Join(ch, "sessions/2026/12/23"), "alt")
		writeCodexRollout(t, alt, proj, "codex-tui", `"cli"`, at(1))
		t.Setenv("CODEX_HOME", ch)
		if got := a.Transcript(nil, proj, started); got != alt {
			t.Fatalf("got %q, want %q", got, alt)
		}
	})
}

// codexReplay feeds a fixture to a tailer in pieces, splitting one line mid-way.
func codexReplay(t *testing.T, fixture string, stops []int, check func(stop int, s *Session)) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata/codex", fixture))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	tl := newCodexTailer(path)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	done := 0
	for _, stop := range stops {
		chunk := bytes.Join(lines[done:stop], nil)
		// Half of the next line arrives first; it must not count until complete.
		half := 0
		if stop < len(lines) {
			half = len(lines[stop]) / 2
			chunk = append(chunk, lines[stop][:half]...)
		}
		if _, err := f.Write(chunk); err != nil {
			t.Fatal(err)
		}
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		check(stop, tl.snapshot())
		if half > 0 {
			if _, err := f.Write(lines[stop][half:]); err != nil {
				t.Fatal(err)
			}
			stop++
		}
		done = stop
	}
}

func TestCodexTailer(t *testing.T) {
	ts := func(sec, ms int) time.Time { return time.Date(2026, 12, 23, 9, 0, sec, ms*1e6, time.UTC) }
	plan := func(a, b string) []Phase {
		return []Phase{{Name: "Plan", Tasks: []Task{{"Rename loader", a}, {`Run "go test"`, b}}}}
	}
	type want struct {
		goal      string
		goalAt    time.Time
		lastText  string
		ended     bool
		action    string
		pending   []string
		errStreak int
		phases    []Phase
		lastEvent time.Time
	}
	const goal = "Rename the config loader and keep tests green"
	expect := map[int]want{
		// Injected AGENTS.md and the raw user message item do not count; the UserMessage event does.
		5: {lastEvent: ts(1, 300)},
		7: {goal: goal, goalAt: ts(1, 500), lastEvent: ts(1, 500)},
		9: {goal: goal, goalAt: ts(1, 500), lastText: "I'll plan this, then rename.", action: "update_plan · Two steps",
			pending: []string{"update_plan"}, phases: plan("in_progress", "pending"), lastEvent: ts(4, 0)},
		12: {goal: goal, goalAt: ts(1, 500), lastText: "I'll plan this, then rename.", action: "exec · go test ./...",
			pending: []string{"exec"}, phases: plan("in_progress", "pending"), lastEvent: ts(5, 100)},
		15: {goal: goal, goalAt: ts(1, 500), lastText: "I'll plan this, then rename.", action: "exec_command · go vet ./...",
			errStreak: 2, phases: plan("in_progress", "pending"), lastEvent: ts(11, 0)},
		16: {goal: goal, goalAt: ts(1, 500), lastText: "I'll plan this, then rename.", action: "exec · go test ./...",
			pending: []string{"exec"}, errStreak: 2, phases: plan("completed", "in_progress"), lastEvent: ts(12, 0)},
		21: {goal: goal, goalAt: ts(1, 500), lastText: "Renamed and tested.\n\nDONE: loader renamed", ended: true,
			action: "exec · go test ./...", phases: plan("completed", "in_progress"), lastEvent: ts(16, 300)},
	}
	codexReplay(t, "rollout.jsonl", []int{5, 7, 9, 12, 15, 16, 21}, func(stop int, s *Session) {
		w := expect[stop]
		got := want{s.Goal, s.GoalAt, s.LastText, s.TurnEnded, s.Action, s.Pending, s.ErrStreak, s.Phases, s.LastEvent}
		if got.goal != w.goal || !got.goalAt.Equal(w.goalAt) || got.lastText != w.lastText || got.ended != w.ended ||
			got.action != w.action || !slices.Equal(got.pending, w.pending) || got.errStreak != w.errStreak ||
			!codexPhasesEqual(got.phases, w.phases) || !got.lastEvent.Equal(w.lastEvent) {
			t.Errorf("after %d lines:\n got  %+v\n want %+v", stop, got, w)
		}
	})
}

func codexPhasesEqual(a, b []Phase) bool {
	return slices.EqualFunc(a, b, func(x, y Phase) bool { return x.Name == y.Name && slices.Equal(x.Tasks, y.Tasks) })
}

func TestCodexTailerLegacy(t *testing.T) {
	codexReplay(t, "legacy.jsonl", []int{5, 6, 7}, func(stop int, s *Session) {
		switch stop {
		case 5:
			if s.Goal != "List the repo files" || s.ErrStreak != 1 || s.Action != "shell · ls -la" || len(s.Pending) != 0 {
				t.Errorf("after 5: %+v", s)
			}
		case 6:
			if !slices.Equal(s.Pending, []string{"shell"}) || s.TurnEnded {
				t.Errorf("after 6: pending=%v ended=%v", s.Pending, s.TurnEnded)
			}
		case 7:
			if len(s.Pending) != 0 || !s.TurnEnded {
				t.Errorf("aborted turn: pending=%v ended=%v", s.Pending, s.TurnEnded)
			}
		}
	})
}

func TestCodexTailerRestartsOnShrink(t *testing.T) {
	data, err := os.ReadFile("testdata/codex/rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "r.jsonl")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	tl := newCodexTailer(path)
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	head := data[:bytes.Index(data, []byte(`"ordinal":7`))]
	head = head[:bytes.LastIndexByte(head, '\n')+1]
	if err := os.WriteFile(path, head, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	if s := tl.snapshot(); s.TurnEnded || s.LastText != "" || s.Phases != nil || s.Goal == "" {
		t.Fatalf("after shrink: %+v", s)
	}
}

const codexApproval = `• Running printf 'hi' > notes.txt

  Would you like to run the following command?

  Environment: local

  Reason: May I create notes.txt in this read-only workspace?

  $ printf 'hi' > notes.txt

› 1. Yes, proceed (y)
  2. Yes, and don't ask again for commands that start with ` + "`printf 'hi' > notes.txt`" + ` (p)
  3. No, and tell Codex what to do differently (esc)

  Press enter to confirm or esc to cancel
`

func TestCodexScreen(t *testing.T) {
	cases := []struct {
		name, text string
		want       TitleState
	}{
		{"command approval", codexApproval, StateAttention},
		{"edit approval", "  Would you like to make the following edits?\n\n  notes.txt (+1 -0)\n\n› 1. Yes, proceed (y)\n  2. No, and tell Codex what to do differently (esc)\n", StateAttention},
		{"network approval", "  Do you want to approve network access to \"example.com\"?\n\n› 1. Yes, just this once\n  Press enter to confirm or esc to cancel\n", StateAttention},
		{"answered", "✔ You approved codex to run printf 'hi' > notes.txt this time\n\n• Ran printf 'hi' > notes.txt\n  └ (no output)\n\n› Ask Codex to do anything\n", StateUnknown},
		{"question in chat only", "• Would you like to rename it too?\n\n› Ask Codex to do anything\n", StateUnknown},
	}
	for _, c := range cases {
		if got := (codexAdapter{}).Screen(c.text); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCodexInput(t *testing.T) {
	const (
		footer  = "\n\n  \x1b[38;2;246;226;183mgpt-x low\x1b[39m · \x1b[38;2;171;223;167m~/widget\x1b[39m\n  \x1b[1m←\x1b[0m for agents · \x1b[1m?\x1b[0m for shortcuts\n"
		history = "\x1b[1;2m› \x1b[0m\x1b[48;5;8mRename the loader\x1b[0m\n\n• Done.\n\n"
	)
	cases := []struct {
		name, screen string
		text         string
		suggestion   bool
	}{
		{"placeholder", history + "\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m" + footer, "Ask Codex to do anything", true},
		{"draft", history + "\x1b[1m›\x1b[0m fix the flaky test" + footer, "fix the flaky test", false},
		{"multi-line draft", history + "\x1b[1m›\x1b[0m first line\n  second line   " + footer, "first line\nsecond line", false},
		{"approval menu hides composer", history + strings.ReplaceAll(codexApproval, "› 1.", "\x1b[1;7m› 1."), "", false},
		{"empty", "", "", false},
	}
	for _, c := range cases {
		text, sug := (codexAdapter{}).Input(c.screen)
		if text != c.text || sug != c.suggestion {
			t.Errorf("%s: got %q %v, want %q %v", c.name, text, sug, c.text, c.suggestion)
		}
	}
}
