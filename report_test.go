package main

import (
	"testing"
	"time"
)

func TestReportWindow(t *testing.T) {
	day := 24 * time.Hour
	for arg, want := range map[string]time.Duration{"": day, "day": day, "week": 7 * day, "3d": 3 * day, "30d": 30 * day} {
		if got, err := reportWindow(arg); err != nil || got != want {
			t.Errorf("reportWindow(%q) = %v, %v, want %v", arg, got, err, want)
		}
	}
	for _, arg := range []string{"d", "0d", "-2d", "3h", "month", "2"} {
		if _, err := reportWindow(arg); err == nil {
			t.Errorf("reportWindow(%q) accepted", arg)
		}
	}
}

func TestReport(t *testing.T) {
	t.Setenv("HOME", "/home/dev")
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	recs := []record{
		{File: "a", Agent: "claude", Repo: "/home/dev/src/app", LastEvent: now.Add(-time.Hour), Cost: 2.5, Tokens: 1_200_000, Waited: 30 * time.Minute, Stuck: 1},
		{File: "b", Agent: "claude", Repo: "/home/dev/src/lib", LastEvent: now.Add(-3 * time.Hour), Cost: 0.75, Tokens: 300_000, Waited: 45 * time.Minute},
		{File: "c", Agent: "codex", Repo: "/home/dev/src/app", LastEvent: now.Add(-20 * time.Hour), Tokens: 2_000_000, Waited: 5 * time.Minute, Stuck: 2},
		{File: "d", Agent: "gemini", Repo: "/home/dev/src/app", LastEvent: now.Add(-3 * 24 * time.Hour), Cost: 9, Tokens: 50_000},
		{File: "e", Agent: "pi", Repo: "/home/dev/src/app", LastEvent: now.Add(-9 * 24 * time.Hour), Cost: 100},
	}
	want := `last 24h: 3 sessions · $3.25 · 3.5M tokens · waited 1h20m · stuck 3

agent   sessions   cost  tokens  waited  stuck
claude         2  $3.25    1.5M   1h15m      1
codex          1  $0.00    2.0M      5m      2

repo       sessions   cost  tokens  waited  stuck
~/src/app         2  $2.50    3.2M     35m      3
~/src/lib         1  $0.75    300k     45m      0
`
	if got := report(recs, 24*time.Hour, now); got != want {
		t.Errorf("day report:\n%s\nwant:\n%s", got, want)
	}

	week := report(recs, 7*24*time.Hour, now)
	if want := "last 7 days: 4 sessions · $12.25 · 3.5M tokens · waited 1h20m · stuck 3\n"; week[:len(want)] != want {
		t.Errorf("week totals: %q", week)
	}
	if got := report(recs, 24*time.Hour, now.Add(30*24*time.Hour)); got != "last 24h: no sessions\n" {
		t.Errorf("empty window: %q", got)
	}
}
