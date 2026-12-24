package main

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// reportDays parses day, week or <N>d into how many calendar days, today included, to report.
func reportDays(arg string) (int, error) {
	switch arg {
	case "", "day":
		return 1, nil
	case "week":
		return 7, nil
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(arg, "d")); err == nil && n > 0 && strings.HasSuffix(arg, "d") {
		return n, nil
	}
	return 0, errors.New("report window must be day, week or <N>d")
}

func runReport(arg string) error {
	days, err := reportDays(arg)
	if err != nil {
		return err
	}
	qs, err := readJSONL[question](questionsPath())
	if err != nil {
		return err
	}
	acts, err := readJSONL[action](actionsPath())
	if err != nil {
		return err
	}
	now := time.Now()
	fmt.Print(report(readRecords(historyPath()), days, now), repeatedQuestions(qs, acts, days, now))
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

func (t *tally) add(d dayStat) {
	t.sessions++
	t.cost += d.Cost
	t.tokens += d.Tokens
	t.waited += d.Waited
	t.stuck += d.Stuck
}

// report sums each record's day buckets from the last days calendar days, today included.
func report(recs []record, days int, now time.Time) string {
	now = now.Local()
	from, to := now.AddDate(0, 0, 1-days).Format(dayFormat), now.Format(dayFormat)
	var total tally
	agents, repos := map[string]*tally{}, map[string]*tally{}
	for i := range recs {
		r := &recs[i]
		var sum dayStat
		for day, d := range r.Days {
			if day >= from && day <= to {
				sum.Cost += d.Cost
				sum.Tokens += d.Tokens
				sum.Waited += d.Waited
				sum.Stuck += d.Stuck
			}
		}
		if sum.empty() {
			continue
		}
		total.add(sum)
		for _, g := range []struct {
			m   map[string]*tally
			key string
		}{{agents, r.Agent}, {repos, shortPath(r.Repo)}} {
			t := g.m[g.key]
			if t == nil {
				t = &tally{name: g.key}
				g.m[g.key] = t
			}
			t.add(sum)
		}
	}
	var b strings.Builder
	if days == 1 {
		b.WriteString("today: ")
	} else {
		fmt.Fprintf(&b, "last %d days: ", days)
	}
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
