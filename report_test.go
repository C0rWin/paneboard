package main

import (
	"strings"
	"testing"
	"time"
)

func TestReportDays(t *testing.T) {
	for arg, want := range map[string]int{"": 1, "day": 1, "week": 7, "3d": 3, "30d": 30} {
		if got, err := reportDays(arg); err != nil || got != want {
			t.Errorf("reportDays(%q) = %v, %v, want %v", arg, got, err, want)
		}
	}
	for _, arg := range []string{"d", "0d", "-2d", "3h", "month", "2"} {
		if _, err := reportDays(arg); err == nil {
			t.Errorf("reportDays(%q) accepted", arg)
		}
	}
}

func TestReport(t *testing.T) {
	t.Setenv("HOME", "/home/dev")
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.Local)
	day := func(back int) string { return now.AddDate(0, 0, -back).Format(dayFormat) }
	recs := []record{
		// A weeks-long session: its lifetime totals must not leak into the report.
		{recordInfo: recordInfo{File: "a", Agent: "claude", Repo: "/home/dev/src/app", Cost: 1700, Tokens: 3_900_000_000}, Days: map[string]dayStat{
			day(0): {Cost: 2.5, Tokens: 1_200_000, Waited: 30 * time.Minute, Stuck: 1},
			day(1): {Cost: 7, Tokens: 2_000_000_000},
			day(9): {Cost: 100}}},
		{recordInfo: recordInfo{File: "b", Agent: "claude", Repo: "/home/dev/src/lib"}, Days: map[string]dayStat{
			day(0): {Cost: 0.75, Tokens: 300_000, Waited: 45 * time.Minute}}},
		{recordInfo: recordInfo{File: "c", Agent: "codex", Repo: "/home/dev/src/app"}, Days: map[string]dayStat{
			day(0): {Tokens: 2_000_000, Waited: 5 * time.Minute, Stuck: 2}}},
		{recordInfo: recordInfo{File: "d", Agent: "gemini", Repo: "/home/dev/src/app"}, Days: map[string]dayStat{
			day(3): {Cost: 2, Tokens: 50_000}}},
		{recordInfo: recordInfo{File: "e", Agent: "pi", Repo: "/home/dev/src/app"}, Days: map[string]dayStat{day(0): {}}}, // empty bucket
		{recordInfo: recordInfo{File: "f", Agent: "pi", Repo: "/home/dev/src/app", Cost: 9}},                              // baseline only
		{recordInfo: recordInfo{File: "g", Agent: "omp", Repo: "/home/dev/src/app"}, Days: map[string]dayStat{
			now.AddDate(0, 0, 1).Format(dayFormat): {Cost: 5}}}, // clock skew: tomorrow is out
	}
	want := `today: 3 sessions · $3.25 · 3.5M tokens · waited 1h20m · stuck 3

agent   sessions   cost  tokens  waited  stuck
claude         2  $3.25    1.5M   1h15m      1
codex          1  $0.00    2.0M      5m      2

repo       sessions   cost  tokens  waited  stuck
~/src/app         2  $2.50    3.2M     35m      3
~/src/lib         1  $0.75    300k     45m      0
`
	if got := report(recs, 1, now); got != want {
		t.Errorf("today:\n%s\nwant:\n%s", got, want)
	}

	cases := []struct {
		days int
		head string
	}{
		{2, "last 2 days: 3 sessions · $10.25 · 2.0B tokens · waited 1h20m · stuck 3\n"},
		{7, "last 7 days: 4 sessions · $12.25 · 2.0B tokens · waited 1h20m · stuck 3\n"},
		{10, "last 10 days: 4 sessions · $112.25 · 2.0B tokens · waited 1h20m · stuck 3\n"},
	}
	for _, tc := range cases {
		if got := report(recs, tc.days, now); !strings.HasPrefix(got, tc.head) {
			t.Errorf("%d days: %q, want prefix %q", tc.days, got, tc.head)
		}
	}
	if got := report(recs, 1, now.AddDate(0, 0, 30)); got != "today: no sessions\n" {
		t.Errorf("empty window: %q", got)
	}
}
