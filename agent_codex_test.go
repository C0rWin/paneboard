package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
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

type codexRollout struct {
	path, cwd, originator, source string
	created, mod                  time.Time // zero created: no timestamp in session_meta
}

func codexZstdBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	out := enc.EncodeAll(data, nil)
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

func writeCodexRollout(t *testing.T, r codexRollout) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		t.Fatal(err)
	}
	ts := ""
	if !r.created.IsZero() {
		ts = `"timestamp":"` + r.created.UTC().Format(time.RFC3339Nano) + `",`
	}
	data := []byte(`{"timestamp":"2026-12-23T09:00:00.000Z","type":"session_meta","payload":{"id":"x",` + ts + `"cwd":"` + r.cwd +
		`","originator":"` + r.originator + `","source":` + r.source + `}}` + "\n")
	if strings.HasSuffix(r.path, ".zst") {
		data = codexZstdBytes(t, data)
	}
	if err := os.WriteFile(r.path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(r.path, r.mod, r.mod); err != nil {
		t.Fatal(err)
	}
}

func TestCodexTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	dir := func(name string) string {
		d := filepath.Join(home, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	proj, other, zipped, both, execOnly, named := dir("widget"), dir("other"), dir("zipped"), dir("both"), dir("execonly"), dir("named")
	if err := os.Symlink(proj, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 23, 9, 0, 0, 0, time.Local)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	day := filepath.Join(home, ".codex/sessions/2026/12/23")
	old := filepath.Join(home, ".codex/sessions/2026/12/20")
	f := func(dir, name string) string { return filepath.Join(dir, "rollout-"+name+".jsonl") }
	const tui, cli, sub = `"vscode"`, `"cli"`, `{"subagent":{"thread_spawn":{"parent_thread_id":"x","depth":1}}}`

	paneA, paneB := f(day, "a"), f(day, "b")
	resumed := f(old, "resumed") // a resumed session keeps appending to its old day's file
	for _, r := range []codexRollout{
		// Two panes in one cwd, started at t0 and t0+30s; B's file is the newest written.
		{paneA, proj, "codex-tui", tui, at(5), at(120)},
		{paneB, proj, "codex-tui", tui, at(35), at(180)},
		{f(day, "sub"), proj, "codex-tui", sub, at(6), at(240)},
		{f(day, "exec"), proj, "codex_exec", `"exec"`, at(1), at(240)},
		{f(day, "desktop"), proj, "Codex Desktop", tui, at(2), at(240)},
		{f(day, "before"), proj, "codex-tui", cli, at(-3600), at(-300)},
		{resumed, other, "codex-tui", cli, at(-7200), at(70)},
		{f(old, "compressed") + ".zst", other, "codex-tui", cli, at(-10800), at(80)},
		{f(day, "zipped") + ".zst", zipped, "codex-tui", cli, at(10), at(300)},
		{f(day, "both"), both, "codex-tui", cli, at(10), at(200)},
		{f(day, "both") + ".zst", both, "codex-tui", cli, at(10), at(300)},
		{f(day, "exec2"), execOnly, "codex_exec", `"exec"`, at(3), at(60)},
		{f(day, "2026-12-23T09-00-40-n2"), named, "codex-tui", cli, time.Time{}, at(90)},
		{f(day, "2026-12-23T09-00-20-n1"), named, "codex-tui", cli, time.Time{}, at(100)},
	} {
		writeCodexRollout(t, r)
	}

	a := codexAdapter{}
	cases := []struct {
		name    string
		open    []string
		cwd     string
		started time.Time
		want    string
	}{
		{"first of two panes in one cwd", nil, proj, at(0), paneA},
		{"second pane 30s later", nil, proj, at(30), paneB},
		{"cwd through a symlink", nil, filepath.Join(home, "link"), at(30), paneB},
		{"resumed session, not a freshly compressed old one", nil, other, at(60), resumed},
		{"compressed session when it is the only file", nil, zipped, at(0), f(day, "zipped") + ".zst"},
		{"plain file over its compressed twin", nil, both, at(0), f(day, "both")},
		{"exec session when nothing else", nil, execOnly, at(0), f(day, "exec2")},
		{"file name time without a meta timestamp", nil, named, at(30), f(day, "2026-12-23T09-00-40-n2")},
		{"unknown cwd", nil, filepath.Join(home, "nowhere"), at(0), ""},
		{"open rollout wins, subagent skipped", []string{f(day, "sub"), resumed, "/tmp/x.log"}, proj, at(0), resumed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := a.Transcript(c.open, c.cwd, c.started); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}

	t.Run("CODEX_HOME", func(t *testing.T) {
		ch := filepath.Join(home, "alt")
		alt := f(filepath.Join(ch, "sessions/2026/12/23"), "alt")
		writeCodexRollout(t, codexRollout{alt, proj, "codex-tui", cli, at(1), at(60)})
		t.Setenv("CODEX_HOME", ch)
		if got := a.Transcript(nil, proj, at(0)); got != alt {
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
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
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
		tokens    int64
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
			action: "exec · go test ./...", phases: plan("completed", "in_progress"), lastEvent: ts(16, 300), tokens: 340},
		// A rate-limit-only token_count keeps the last total.
		22: {goal: goal, goalAt: ts(1, 500), lastText: "Renamed and tested.\n\nDONE: loader renamed", ended: true,
			action: "exec · go test ./...", phases: plan("completed", "in_progress"), lastEvent: ts(17, 0), tokens: 340},
	}
	codexReplay(t, "rollout.jsonl", []int{5, 7, 9, 12, 15, 16, 21, 22}, func(stop int, s *Session) {
		w := expect[stop]
		got := want{s.Goal, s.GoalAt, s.LastText, s.TurnEnded, s.Action, s.Pending, s.ErrStreak, s.Phases, s.LastEvent, s.Tokens}
		if got.goal != w.goal || !got.goalAt.Equal(w.goalAt) || got.lastText != w.lastText || got.ended != w.ended ||
			got.action != w.action || !slices.Equal(got.pending, w.pending) || got.errStreak != w.errStreak ||
			!codexPhasesEqual(got.phases, w.phases) || !got.lastEvent.Equal(w.lastEvent) || got.tokens != w.tokens {
			t.Errorf("after %d lines:\n got  %+v\n want %+v", stop, got, w)
		}
	})
}

// Usage comes from each request's last_token_usage with cached input split off; repeated
// totals add nothing, and a prompt recorded as both event and item counts once.
func TestCodexSessionStats(t *testing.T) {
	at := func(m, sec, ms int) time.Time { return time.Date(2026, 12, 23, 10, m, sec, ms*1e6, time.UTC) }
	limitsEqual := func(a, b []Limit) bool {
		return slices.EqualFunc(a, b, func(x, y Limit) bool { return x.Name == y.Name && x.Used == y.Used && x.Resets.Equal(y.Resets) })
	}
	first := Usage{Input: 4000, CacheRead: 8000, Output: 300, Reasoning: 120}
	firstLimits := []Limit{{"5h", 12.5, time.Unix(1798029000, 0)}, {"week", 40, at(0, 6, 100).Add(24 * time.Hour)}}
	files := []string{"cmd/main.go", "cmd/retry.go", "old/name.go", "new/name.go", "legacy/retry_test.go"}
	check := func(t *testing.T, stop int, s *Session) {
		t.Helper()
		switch stop {
		case 12:
			if s.Usage != first || s.Context != 12000 || s.Tokens != 12300 || s.Turns != 1 || !s.Started.Equal(at(0, 1, 500)) ||
				!limitsEqual(s.Limits, firstLimits) || !slices.Equal(s.Files, files) {
				t.Errorf("after 12 lines: usage %+v context %d tokens %d turns %d started %v limits %+v files %v",
					s.Usage, s.Context, s.Tokens, s.Turns, s.Started, s.Limits, s.Files)
			}
		case 21:
			want := Usage{Input: 9000, CacheRead: 18000, Output: 500, Reasoning: 150}
			limits := []Limit{{"5h", 14, time.Unix(1798029000, 0)}, {"week", 41, time.Unix(1798500000, 0)}}
			if s.Model != "gpt-6-sol" || s.Usage != want || s.Tokens != 27500 || s.Context != 3000 || s.ContextWindow() != 258400 ||
				s.Compactions != 1 || !s.CompactedAt.Equal(at(1, 20, 0)) || s.Turns != 2 || s.Waited != time.Minute ||
				!limitsEqual(s.Limits, limits) || !slices.Equal(s.Files, files) {
				t.Errorf("whole file: %+v", s)
			}
		}
	}
	codexReplay(t, "stats.jsonl", []int{12, 21}, func(stop int, s *Session) { check(t, stop, s) })
	// Followed by more than the read window of tool output, the same lines still count.
	t.Run("before window", func(t *testing.T) {
		data, err := os.ReadFile("testdata/codex/stats.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		pad := `{"timestamp":"2026-12-23T10:02:00.000Z","ordinal":30,"type":"token_usage_record","payload":{"thread_id":"th","note":"` +
			strings.Repeat("x", 1<<20) + `"}}` + "\n"
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		if err := os.WriteFile(path, append(data, strings.Repeat(pad, fullWindow>>20+1)...), 0o644); err != nil {
			t.Fatal(err)
		}
		tl := newCodexTailer(path)
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		check(t, 21, tl.snapshot())
	})
}

func TestCodexLimitName(t *testing.T) {
	for minutes, want := range map[int64]string{300: "5h", 10080: "week", 120: "2h", 45: "45m"} {
		if got := (&codexLimit{Minutes: minutes}).limit(time.Time{}).Name; got != want {
			t.Errorf("%d minutes: got %q, want %q", minutes, got, want)
		}
	}
}

func codexPhasesEqual(a, b []Phase) bool {
	return slices.EqualFunc(a, b, func(x, y Phase) bool { return x.Name == y.Name && slices.Equal(x.Tasks, y.Tasks) })
}

func TestCodexTailerLegacy(t *testing.T) {
	codexReplay(t, "legacy.jsonl", []int{5, 6, 7, 9}, func(stop int, s *Session) {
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
		case 9:
			if s.Tokens != 250 { // the latest cumulative counter, not a sum
				t.Errorf("tokens = %d, want 250", s.Tokens)
			}
		}
	})
}

// A compressed rollout is a finished session: read once, same result as the plain file.
func TestCodexTailerZst(t *testing.T) {
	data, err := os.ReadFile("testdata/codex/rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	plain, zst := filepath.Join(dir, "r.jsonl"), filepath.Join(dir, "r.jsonl.zst")
	if err := os.WriteFile(plain, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zst, codexZstdBytes(t, data), 0o644); err != nil {
		t.Fatal(err)
	}
	want, got := newCodexTailer(plain), newCodexTailer(zst)
	for _, tl := range []*codexTailer{want, got} {
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
	}
	w, g := want.snapshot(), got.snapshot()
	w.File = zst
	if g.Goal != w.Goal || g.LastText != w.LastText || g.TurnEnded != w.TurnEnded || g.Action != w.Action ||
		g.Tokens != w.Tokens || g.Tokens != 340 || !codexPhasesEqual(g.Phases, w.Phases) || !g.LastEvent.Equal(w.LastEvent) {
		t.Fatalf("zst session differs:\n got  %+v\n want %+v", g, w)
	}
	// Corrupting the file must not matter: it is never read again.
	if err := os.WriteFile(zst, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := got.update(); err != nil || got.snapshot().Goal != w.Goal {
		t.Fatalf("second read: err=%v goal=%q", err, got.snapshot().Goal)
	}
}

func TestCodexJobs(t *testing.T) {
	day := filepath.Join(t.TempDir(), "sessions/2026/12/23")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	mod := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	put := func(fixture, name string, compress bool) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("testdata/codex", fixture))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(day, "rollout-2026-12-23T11-00-00-"+name+".jsonl")
		if compress {
			path += ".zst"
			data = codexZstdBytes(t, data)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
		return path
	}
	parent := put("jobs.jsonl", "parent", false)
	running := put("sub-running.jsonl", "running", false)
	put("sub-done.jsonl", "done", true)
	put("sub-other.jsonl", "other", false)

	tl := newCodexTailer(parent)
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	s := tl.snapshot()
	want := []Job{
		{ID: "01a2a300-0000-7000-8000-00000000cccc", Type: "subagent", Status: "completed", Label: "lint_fix (Turing)", Stage: "Fixed 3 lint warnings."},
		{ID: "01a2a300-0000-7000-8000-00000000bbbb", Type: "subagent", Status: "running", Label: "docs_review (Ada)", Stage: "exec · rg TODO docs"},
		{ID: "cell 7", Type: "exec", Status: "running", Label: "exec cell 7", Stage: "npm run build"},
		{ID: "cell 8", Type: "exec", Status: "completed", Label: "exec cell 8", Stage: "sleep 40"},
	}
	if !slices.Equal(s.Jobs, want) {
		t.Fatalf("jobs:\n got  %+v\n want %+v", s.Jobs, want)
	}
	if wantAt := time.Date(2026, 12, 23, 9, 1, 21, 0, time.UTC); !s.JobsAt.Equal(wantAt) {
		t.Fatalf("jobs at = %v, want %v", s.JobsAt, wantAt)
	}

	// The running sub-agent finishes; a new one appears and is found on the next scan.
	f, err := os.OpenFile(running, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"timestamp":"2026-12-23T09:02:00.000Z","ordinal":4,"type":"event_msg","payload":{"type":"task_complete","turn_id":"s1"}}` + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	late := strings.NewReplacer("cccc", "eeee", "lint_fix", "late_check", `"timestamp":"2026-12-23T09:00:10.000Z","cwd"`, `"timestamp":"2026-12-23T09:00:50.000Z","cwd"`).Replace(codexFixture(t, "sub-done.jsonl"))
	if err := os.WriteFile(filepath.Join(day, "rollout-2026-12-23T11-05-00-late.jsonl"), []byte(late), 0o644); err != nil {
		t.Fatal(err)
	}
	tl.scanAt = time.Time{}
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	s = tl.snapshot()
	if len(s.Jobs) != 5 || s.Jobs[1].Status != "completed" || s.Jobs[2].Label != "late_check (Turing)" {
		t.Fatalf("after update: %+v", s.Jobs)
	}
	if wantAt := time.Date(2026, 12, 23, 9, 2, 0, 0, time.UTC); !s.JobsAt.Equal(wantAt) {
		t.Fatalf("jobs at = %v, want %v", s.JobsAt, wantAt)
	}
}

func codexFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata/codex", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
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
	cut := bytes.Index(data, []byte(`"ordinal":7`))
	if cut < 0 {
		t.Fatal("fixture has no ordinal 7")
	}
	head := data[:cut]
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
