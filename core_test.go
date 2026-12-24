package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	lineUser   = `{"type":"message","id":"1","timestamp":"2026-12-23T09:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"fix the bug"}],"attribution":"user"}}`
	lineCall   = `{"type":"message","id":"2","timestamp":"2026-12-23T09:00:05.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"bash","arguments":{"command":"go test"},"intent":"Running tests"}],"stopReason":"toolUse"}}`
	lineTodo   = `{"type":"message","id":"3","timestamp":"2026-12-23T09:00:06.000Z","message":{"role":"toolResult","toolCallId":"t1","toolName":"todo","details":{"op":"done","phases":[{"name":"Fix","tasks":[{"content":"Patch","status":"completed"},{"content":"Verify","status":"in_progress"},{"content":"Old idea","status":"abandoned"}]}]}}}`
	lineResult = `{"type":"message","id":"4","timestamp":"2026-12-23T09:00:09.000Z","message":{"role":"toolResult","toolCallId":"c1","toolName":"bash","isError":false}}`
	lineDone   = `{"type":"message","id":"5","timestamp":"2026-12-23T09:00:10.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Fixed it.\n\n**NEED YOU:** approve the push"}],"stopReason":"stop"}}`
	lineUsage  = `{"type":"model_usage","id":"6","timestamp":"2026-12-23T09:00:11.000Z","usage":{"cost":{"total":0.25}}}`
)

func TestTailerFollowsPartialWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write := func(s string) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	tl := newPiTailer(path)
	step := func() *Session {
		t.Helper()
		if err := tl.update(); err != nil {
			t.Fatal(err)
		}
		return tl.snapshot()
	}

	// The call line arrives split across two writes; it must count only once complete.
	write(lineUser + "\n" + lineCall[:40])
	if s := step(); s.Goal != "fix the bug" || len(s.Pending) != 0 {
		t.Fatalf("after first write: goal=%q pending=%v", s.Goal, s.Pending)
	}
	write(lineCall[40:] + "\n" + lineTodo + "\n")
	s := step()
	if len(s.Pending) != 1 || s.Pending[0] != "bash" || s.Action != "bash · Running tests" {
		t.Fatalf("pending=%v action=%q", s.Pending, s.Action)
	}
	if done, total, phase, cur := s.Progress(); done != 1 || total != 2 || phase != "Fix" || cur != "Verify" {
		t.Fatalf("progress = %d/%d %q %q", done, total, phase, cur)
	}
	write(lineResult + "\n" + lineDone + "\n" + lineUsage + "\n")
	s = step()
	if len(s.Pending) != 0 || !s.TurnEnded || s.Cost != 0.25 {
		t.Fatalf("pending=%v ended=%v cost=%v", s.Pending, s.TurnEnded, s.Cost)
	}
	if want := time.Date(2026, 12, 23, 9, 0, 11, 0, time.UTC); !s.LastEvent.Equal(want) {
		t.Fatalf("last event = %v", s.LastEvent)
	}

	// A rewritten (shorter) file restarts parsing from scratch.
	if err := os.WriteFile(path, []byte(lineUser+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := step(); s.Cost != 0 || s.Action != "" || s.Goal != "fix the bug" {
		t.Fatalf("after truncate: %+v", s)
	}
}

func TestClassify(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	goal := now.Add(-20 * time.Minute)
	cases := []struct {
		name   string
		pane   Pane
		want   Status
		reason string
	}{
		{"shell", Pane{Cmd: "zsh"}, StShell, ""},
		{"attention", Pane{Agent: "omp", TitleState: "attention", Sess: &Session{}}, StNeed, "waiting for you"},
		{"working tool", Pane{Agent: "omp", TitleState: "working", Sess: &Session{
			LastEvent: now.Add(-time.Minute), Pending: []string{"bash"}, Action: "bash · x"}}, StWorking, "bash · x"},
		{"bash silent too long", Pane{Agent: "omp", TitleState: "working", Sess: &Session{
			LastEvent: now.Add(-31 * time.Minute), Pending: []string{"bash"}, Action: "bash · x"}}, StStuck, "no events for 31m · bash · x"},
		{"wait gets longer limit", Pane{Agent: "omp", TitleState: "working", Sess: &Session{
			LastEvent: now.Add(-31 * time.Minute), Pending: []string{"wait"}, Action: "wait · y"}}, StWorking, "wait · y"},
		{"model silent", Pane{Agent: "omp", TitleState: "working", Sess: &Session{
			LastEvent: now.Add(-11 * time.Minute)}}, StStuck, "model silent for 11m"},
		{"error loop", Pane{Agent: "omp", TitleState: "working", Sess: &Session{
			LastEvent: now, ErrStreak: 3, Action: "bash · z"}}, StStuck, "3 errors in a row · bash · z"},
		{"need you", Pane{Agent: "omp", TitleState: "idle", Sess: &Session{
			GoalAt: goal, LastTextAt: goal.Add(time.Minute), LastEvent: now.Add(-time.Minute),
			LastText: "work done\n**NEED YOU:** approve push"}}, StNeed, "approve push"},
		{"mark older than last request ignored", Pane{Agent: "omp", TitleState: "idle", Sess: &Session{
			GoalAt: goal, LastTextAt: goal.Add(-time.Minute), LastEvent: now.Add(-time.Minute),
			LastText: "DONE: shipped"}}, StTurn, "your turn"},
		{"window need mark wins", Pane{Agent: "omp", TitleState: "idle", Need: "⛔", Sess: &Session{
			GoalAt: goal, LastTextAt: goal.Add(time.Minute), LastEvent: now, LastText: "DONE: x"}}, StBlocked, "DONE: x"},
		{"waiting stale", Pane{Agent: "omp", TitleState: "idle", Sess: &Session{
			GoalAt: goal.Add(-time.Hour), LastTextAt: goal, LastEvent: now.Add(-46 * time.Minute),
			LastText: "WAITING: reviewer"}}, StStuck, "WAITING, no events for 46m"},
		{"idle", Pane{Agent: "omp", TitleState: "idle", Sess: &Session{LastEvent: now.Add(-2 * time.Hour)}}, StIdle, "quiet 2h"},
		{"claude quiet", Pane{Agent: "claude", Activity: now.Add(-time.Minute)}, StTurn, "quiet 1m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, reason := classify(&c.pane, now)
			if got != c.want || reason != c.reason {
				t.Fatalf("got %s %q, want %s %q", got, reason, c.want, c.reason)
			}
		})
	}
}

func TestParsePiTitle(t *testing.T) {
	type res struct {
		state TitleState
		task  string
		ok    bool
	}
	for title, want := range map[string]res{
		"π ⠋ K8S: fix it":      {StateWorking, "K8S: fix it", true},
		"π > idle task · #12":  {StateIdle, "idle task · #12", true},
		"🔵 π ! needs approval": {StateAttention, "needs approval", true},
		"π : static host":      {StateWorking, "static host", true},
		"user@host":            {StateUnknown, "", false},
	} {
		if s, task, ok := parsePiTitle(title); (res{s, task, ok}) != want {
			t.Errorf("%q: got %v %q %v, want %+v", title, s, task, ok, want)
		}
	}
}
