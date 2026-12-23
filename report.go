package main

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// reportWindow parses day, week or <N>d into how far back the report looks.
func reportWindow(arg string) (time.Duration, error) {
	switch arg {
	case "", "day":
		return 24 * time.Hour, nil
	case "week":
		return 7 * 24 * time.Hour, nil
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(arg, "d")); err == nil && n > 0 && strings.HasSuffix(arg, "d") {
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return 0, errors.New("report window must be day, week or <N>d")
}

func runReport(arg string) error {
	window, err := reportWindow(arg)
	if err != nil {
		return err
	}
	fmt.Print(report(readRecords(historyPath()), window, time.Now()))
	return nil
}

type tally struct {
	name     string
	sessions int
	cost     float64
	tokens   int64
	waited   time.Duration
	stuck    int
}

func (t *tally) add(r *record) {
	t.sessions++
	t.cost += r.Cost
	t.tokens += r.Tokens
	t.waited += r.Waited
	t.stuck += r.Stuck
}

// report sums the records whose last event falls within window before now.
func report(recs []record, window time.Duration, now time.Time) string {
	from := now.Add(-window)
	var total tally
	agents, repos := map[string]*tally{}, map[string]*tally{}
	for i := range recs {
		r := &recs[i]
		if r.LastEvent.Before(from) || r.LastEvent.After(now) {
			continue
		}
		total.add(r)
		for _, g := range []struct {
			m   map[string]*tally
			key string
		}{{agents, r.Agent}, {repos, shortPath(r.Repo)}} {
			t := g.m[g.key]
			if t == nil {
				t = &tally{name: g.key}
				g.m[g.key] = t
			}
			t.add(r)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "last %s: ", windowName(window))
	if total.sessions == 0 {
		b.WriteString("no sessions\n")
		return b.String()
	}
	fmt.Fprintf(&b, "%s · $%.2f · %s tokens · waited %s · stuck %d\n",
		countWord(total.sessions, "session"), total.cost, tokens(total.tokens), span(total.waited), total.stuck)
	reportTable(&b, "agent", agents)
	reportTable(&b, "repo", repos)
	return b.String()
}

func windowName(d time.Duration) string {
	if days := int(d / (24 * time.Hour)); days != 1 {
		return fmt.Sprintf("%d days", days)
	}
	return "24h"
}

// reportTable prints one row per key, costliest first: name left-aligned, numbers right.
func reportTable(b *strings.Builder, title string, m map[string]*tally) {
	rows := make([]*tally, 0, len(m))
	for _, t := range m {
		rows = append(rows, t)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].cost != rows[j].cost {
			return rows[i].cost > rows[j].cost
		}
		return rows[i].name < rows[j].name
	})
	cells := [][]string{{title, "sessions", "cost", "tokens", "waited", "stuck"}}
	for _, t := range rows {
		cells = append(cells, []string{firstNonEmpty(t.name, "?"), strconv.Itoa(t.sessions), fmt.Sprintf("$%.2f", t.cost),
			tokens(t.tokens), span(t.waited), strconv.Itoa(t.stuck)})
	}
	width := make([]int, len(cells[0]))
	for _, row := range cells {
		for i, c := range row {
			width[i] = max(width[i], len([]rune(c)))
		}
	}
	b.WriteString("\n")
	for _, row := range cells {
		fmt.Fprintf(b, "%-*s", width[0], row[0])
		for i, c := range row[1:] {
			fmt.Fprintf(b, "  %*s", width[i+1], c)
		}
		b.WriteString("\n")
	}
}

// span is "45s", "12m", "3h05m".
func span(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}
