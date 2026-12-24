package main

import (
	"strings"
	"testing"
	"time"
)

func TestAskedText(t *testing.T) {
	goal := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reply := goal.Add(time.Minute)
	cases := []struct {
		name string
		pane Pane
		want string
	}{
		{"ask tool", Pane{Status: StNeed, Sess: &Session{GoalAt: goal, Pending: []string{"ask"},
			Action: "ask · Which service owns pricing?"}}, "Which service owns pricing?"},
		{"need you line", Pane{Status: StNeed, Sess: &Session{GoalAt: goal, LastTextAt: reply,
			LastText: "The migration is ready.\n**NEED YOU:** approve the push to main"}}, "approve the push to main"},
		{"a tool approval is not a question", Pane{Status: StNeed, Sess: &Session{GoalAt: goal, LastTextAt: reply,
			Pending: []string{"bash"}, Action: "bash · rm -rf build", LastText: "NEED YOU: old"}}, ""},
		{"reply ending on a question", Pane{Status: StTurn, Sess: &Session{GoalAt: goal, LastTextAt: reply,
			LastText: "Tests pass on all three packages. Want me to open the PR?"}}, "Want me to open the PR?"},
		{"a path is not a sentence end", Pane{Status: StTurn, Sess: &Session{GoalAt: goal, LastTextAt: reply,
			LastText: "Draft is ready.\n\n**Should tokens live in ~/.config/cli or the keychain?**"}},
			"Should tokens live in ~/.config/cli or the keychain?"},
		{"reply older than the request", Pane{Status: StTurn, Sess: &Session{GoalAt: goal, LastTextAt: goal.Add(-time.Minute),
			LastText: "Shall I go on?"}}, ""},
		{"done", Pane{Status: StDone, Sess: &Session{GoalAt: goal, LastTextAt: reply, LastText: "Shall I go on?"}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := askedText(&c.pane); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestRepeatedQuestions(t *testing.T) {
	now := time.Date(2026, 12, 24, 18, 0, 0, 0, time.Local)
	at := func(d time.Duration) time.Time { return now.Add(-d) }
	q := func(ago time.Duration, file, pane, repo, agent, text string) question {
		return question{Time: at(ago), File: file, Pane: pane, Repo: repo, Agent: agent, Text: text}
	}
	qs := []question{
		q(3*time.Hour, "a", "%1", "/src/billing", "claude", "Which service owns pricing?"),
		// The daemon restarted while the question was still open.
		q(2*time.Hour+59*time.Minute, "a", "%1", "/src/billing", "claude", "Which service owns pricing?"),
		q(2*time.Hour, "b", "%2", "/src/cli", "omp", "Who owns the pricing service, billing or catalog?"),
		q(time.Hour, "c", "%3", "/src/web", "codex", "Which service is the owner of pricing?"),
		// Answered in between, then asked again: that counts.
		q(30*time.Minute, "a", "%1", "/src/billing", "claude", "Which service owns pricing?"),
		q(4*time.Hour, "d", "%4", "/src/shop", "pi", "Какой сервис отвечает за цены?"),
		q(3*time.Hour, "e", "%5", "/src/shop", "omp", "Кто отвечает за цены в каталоге?"),
		q(2*time.Hour, "f", "%6", "/src/cli", "omp", "Should I squash the commits before merging?"),
		// Yesterday: outside a one-day report.
		q(30*time.Hour, "g", "%7", "/src/cli", "omp", "Squash the commits before merging?"),
	}
	acts := []action{
		{Time: at(50 * time.Minute), Kind: "reply", Pane: "%3", Text: "billing-svc, it's in\ndocs/services.md"},
		{Time: at(2*time.Hour + 50*time.Minute), Kind: "reply", Pane: "%1", Text: "billing owns pricing"},
	}
	out := repeatedQuestions(qs, acts, 1, now)
	for _, want := range []string{
		"  4×  Which service owns pricing?\n      /src/billing, /src/cli, /src/web · claude, codex, omp\n      last answer: billing-svc, it's in docs/services.md\n",
		"  2×  Кто отвечает за цены в каталоге?\n      /src/shop · omp, pi\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks\n%s\ngot\n%s", want, out)
		}
	}
	if strings.Contains(out, "squash") {
		t.Errorf("a question asked once today should not be listed:\n%s", out)
	}
	if strings.Index(out, "4×") > strings.Index(out, "2×") {
		t.Errorf("the most asked question comes first:\n%s", out)
	}
	if got := repeatedQuestions(qs[5:7], nil, 1, now.AddDate(0, 0, 3)); got != "" {
		t.Errorf("nothing in the window: got %q", got)
	}
}

func TestNoteQuestion(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	d := &daemon{asked: map[string]string{}}
	p := Pane{ID: "%1", Target: "w:1.1", Agent: "omp", Path: "/src/billing", Status: StNeed,
		Sess: &Session{File: "s.jsonl", Pending: []string{"ask"}, Action: "ask · Which service owns pricing?"}}
	now := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	d.noteQuestion(&p, now)
	d.noteQuestion(&p, now.Add(2*time.Second))
	p.Status, p.Sess.Pending = StWorking, nil
	d.noteQuestion(&p, now.Add(4*time.Second))
	p.Status, p.Sess.Pending = StNeed, []string{"ask"}
	d.noteQuestion(&p, now.Add(6*time.Second))
	got, err := readJSONL[question](questionsPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Text != "Which service owns pricing?" || got[0].Repo != "/src/billing" || got[0].File != "s.jsonl" {
		t.Fatalf("logged %+v", got)
	}
}
