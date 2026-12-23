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
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	today := now.Format(dayFormat)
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
		h.observe(claude, now)
	}
	gemini.Status = StWorking
	h.observe(gemini, now)
	h.observe(&Pane{Agent: "omp", Status: StWorking}, now) // no transcript: ignored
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
		{recordInfo: recordInfo{File: "/t/claude.jsonl", Agent: "claude", Repo: "/src/app", Task: "fix login", Model: "claude-sonnet-4-5",
			Started: start, LastEvent: now.Add(-time.Minute), Cost: 1.5, Tokens: 24500, Waited: 4 * time.Minute, Stuck: 2},
			Days: map[string]dayStat{today: {Cost: 1.5, Tokens: 24500, Waited: 4 * time.Minute, Stuck: 2}}},
		{recordInfo: recordInfo{File: "/t/gemini.json", Agent: "gemini", Repo: "/tmp/scratch", Task: "write a script",
			Started: start, LastEvent: now, Tokens: 4200},
			Days: map[string]dayStat{today: {Tokens: 4200}}},
	}
	got := readRecords(path)
	for i := range got { // JSON drops the monotonic clock and zone; compare instants
		if i < len(want) && got[i].Started.Equal(want[i].Started) && got[i].LastEvent.Equal(want[i].LastEvent) {
			got[i].Started, got[i].LastEvent = want[i].Started, want[i].LastEvent
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("saved records:\n got %+v\nwant %+v", got, want)
	}

	// A change within 30s waits for the next window; an unchanged tick never writes.
	claude.Sess.Cost = 2
	h.observe(claude, now)
	if err := h.save(now.Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := readRecords(path); got[0].Cost != 1.5 {
		t.Errorf("saved again within 30s: cost %v", got[0].Cost)
	}
	if err := h.save(now.Add(31 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := readRecords(path); got[0].Cost != 2 || got[0].Days[today].Cost != 2 {
		t.Errorf("not saved after 30s: %+v", got[0])
	}
	h.observe(claude, now)
	if h.dirty {
		t.Error("unchanged observation marked the history dirty")
	}

	// A restarted daemon re-reads the transcript from the start: same totals, nothing added.
	h2 := loadHistory(path)
	claude.Status = StWorking
	h2.observe(claude, now)
	claude.Status = StStuck
	h2.observe(claude, now)
	r := h2.recs["/t/claude.jsonl"]
	if r == nil || r.Stuck != 3 || r.Days[today] != (dayStat{Cost: 2, Tokens: 24500, Waited: 4 * time.Minute, Stuck: 3}) {
		t.Errorf("after reload: %+v", r)
	}
	if len(h2.recs) != 2 {
		t.Errorf("records after reload = %d, want 2", len(h2.recs))
	}
}

// sessAt sets the cumulative totals a tailer would report at some point of the session.
func sessAt(p *Pane, cost float64, toks int64, waited time.Duration) *Pane {
	p.Sess.Cost, p.Sess.Usage, p.Sess.Waited = cost, Usage{Input: toks}, waited
	return p
}

func TestHistoryDayDeltas(t *testing.T) {
	h := loadHistory(filepath.Join(t.TempDir(), "sessions.json"))
	day1 := time.Date(2026, 12, 22, 9, 0, 0, 0, time.Local)
	day2 := day1.AddDate(0, 0, 1)
	p := &Pane{Agent: "omp", Path: "/src/app", Status: StWorking, Sess: &Session{File: "/t/omp.jsonl", Started: day1}}

	h.observe(sessAt(p, 1, 1000, time.Minute), day1.Add(time.Hour)) // started today: all of it counts
	h.observe(sessAt(p, 3, 5000, 3*time.Minute), day1.Add(6*time.Hour))
	h.observe(sessAt(p, 4, 6000, 3*time.Minute), day2)
	h.observe(sessAt(p, 0.5, 200, 0), day2.Add(time.Hour)) // transcript reset: new baseline
	h.observe(sessAt(p, 1, 700, time.Minute), day2.Add(2*time.Hour))

	want := map[string]dayStat{
		day1.Format(dayFormat): {Cost: 3, Tokens: 5000, Waited: 3 * time.Minute},
		day2.Format(dayFormat): {Cost: 1.5, Tokens: 1500, Waited: time.Minute},
	}
	r := h.recs["/t/omp.jsonl"]
	if !reflect.DeepEqual(r.Days, want) {
		t.Errorf("days = %+v, want %+v", r.Days, want)
	}
	if r.Cost != 1 || r.Tokens != 700 || r.Waited != time.Minute {
		t.Errorf("baseline = %v %v %v, want the latest totals", r.Cost, r.Tokens, r.Waited)
	}
}

func TestHistoryBaseline(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	today := now.Format(dayFormat)

	// A weeks-old session first seen today only sets the baseline.
	h := loadHistory(filepath.Join(t.TempDir(), "sessions.json"))
	old := &Pane{Agent: "omp", Path: "/src/app", Status: StWorking, Sess: &Session{File: "/t/old.jsonl", Started: now.AddDate(0, 0, -20)}}
	h.observe(sessAt(old, 900, 3_000_000_000, time.Hour), now)
	if r := h.recs["/t/old.jsonl"]; len(r.Days) != 0 || r.Cost != 900 || !h.dirty {
		t.Fatalf("first sighting of an old session: %+v dirty=%v", r, h.dirty)
	}
	h.observe(sessAt(old, 902, 3_000_400_000, time.Hour), now.Add(time.Minute))
	if got := h.recs["/t/old.jsonl"].Days; !reflect.DeepEqual(got, map[string]dayStat{today: {Cost: 2, Tokens: 400_000}}) {
		t.Errorf("growth after the baseline = %+v", got)
	}

	// A sessions.json from before day buckets loads, and its totals act as the baseline.
	path := filepath.Join(t.TempDir(), "sessions.json")
	legacy := `[{"file":"/t/legacy.jsonl","agent":"codex","repo":"/src/lib","started":"2026-11-01T08:00:00Z",` +
		`"last_event":"2026-12-22T18:00:00Z","cost":50,"tokens":1000000,"waited":600000000000,"stuck":4}]`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	h = loadHistory(path)
	if got := report(readRecords(path), 7, now); got != "last 7 days: no sessions\n" {
		t.Errorf("legacy records reported: %q", got)
	}
	lp := &Pane{Agent: "codex", Path: "/src/lib", Status: StWorking, Sess: &Session{File: "/t/legacy.jsonl", Started: now.AddDate(0, -1, 0)}}
	h.observe(sessAt(lp, 52, 1_250_000, 11*time.Minute), now)
	if r := h.recs["/t/legacy.jsonl"]; r.Stuck != 4 || r.Days[today] != (dayStat{Cost: 2, Tokens: 250_000, Waited: time.Minute}) {
		t.Errorf("legacy record after an update: %+v", r)
	}
}
