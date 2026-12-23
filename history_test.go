package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestHistoryRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "sessions.json")
	h := loadHistory(path)
	if len(h.recs) != 0 {
		t.Fatalf("missing file loaded %d records", len(h.recs))
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	start := now.Add(-time.Hour)
	claude := &Pane{Agent: "claude", Path: "/src/app/sub", Task: "fix login", Git: &GitInfo{Root: "/src/app"}, Sess: &Session{
		File: "/t/claude.jsonl", Model: "claude-sonnet-4-5", Started: start, GoalAt: start.Add(time.Minute),
		LastEvent: now.Add(-time.Minute), Cost: 1.5, Waited: 4 * time.Minute,
		Usage: Usage{Input: 1000, Output: 500, CacheRead: 20000, CacheWrite: 3000, Reasoning: 100}}}
	gemini := &Pane{Agent: "gemini", Path: "/tmp/scratch", Sess: &Session{
		File: "/t/gemini.json", Goal: "write a script", GoalAt: start, LastEvent: now, Tokens: 4200}}

	// Stuck counts only transitions seen by this daemon: the first sighting does not count.
	for _, st := range []Status{StStuck, StWorking, StStuck, StStuck, StTurn, StStuck} {
		claude.Status = st
		h.observe(claude)
	}
	gemini.Status = StWorking
	h.observe(gemini)
	h.observe(&Pane{Agent: "omp", Status: StWorking}) // no transcript: ignored
	if err := h.save(now); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", st.Mode().Perm())
	}

	want := []record{
		{File: "/t/claude.jsonl", Agent: "claude", Repo: "/src/app", Task: "fix login", Model: "claude-sonnet-4-5", Started: start,
			LastEvent: now.Add(-time.Minute), Cost: 1.5, Tokens: 24500, Waited: 4 * time.Minute, Stuck: 2},
		{File: "/t/gemini.json", Agent: "gemini", Repo: "/tmp/scratch", Task: "write a script", Started: start, LastEvent: now, Tokens: 4200},
	}
	if got := readRecords(path); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved records:\n got %+v\nwant %+v", got, want)
	}

	// A change within 30s waits for the next window; an unchanged tick never writes.
	claude.Sess.Cost = 2
	h.observe(claude)
	if err := h.save(now.Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := readRecords(path); got[0].Cost != 1.5 {
		t.Errorf("saved again within 30s: cost %v", got[0].Cost)
	}
	if err := h.save(now.Add(31 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := readRecords(path); got[0].Cost != 2 {
		t.Errorf("not saved after 30s: cost %v", got[0].Cost)
	}
	h.observe(claude)
	if h.dirty {
		t.Error("unchanged observation marked the history dirty")
	}

	// A restarted daemon keeps the records and continues counting from them.
	h2 := loadHistory(path)
	claude.Status = StWorking
	h2.observe(claude)
	claude.Status = StStuck
	h2.observe(claude)
	if r := h2.recs["/t/claude.jsonl"]; r == nil || r.Stuck != 3 || r.Cost != 2 {
		t.Errorf("after reload: %+v", r)
	}
	if len(h2.recs) != 2 {
		t.Errorf("records after reload = %d, want 2", len(h2.recs))
	}
}
