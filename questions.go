package main

import (
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// question is something an agent asked you; the report groups the ones that keep coming back.
type question struct {
	Time   time.Time `json:"time"`
	File   string    `json:"file"` // the session's transcript
	Pane   string    `json:"pane"`
	Target string    `json:"target"`
	Agent  string    `json:"agent"`
	Repo   string    `json:"repo"`
	Text   string    `json:"text"`
}

func questionsPath() string { return filepath.Join(filepath.Dir(actionsPath()), "questions.jsonl") }

// askedText is the question a waiting session puts to you, "" when it isn't asking one: an ask
// tool's question, a NEED YOU or BLOCKED line, or a reply that ends on a question. Tool
// approvals are not questions.
func askedText(p *Pane) string {
	s := p.Sess
	if s == nil {
		return ""
	}
	replied := !s.LastTextAt.IsZero() && !s.LastTextAt.Before(s.GoalAt)
	switch p.Status {
	case StNeed, StBlocked:
		if slices.ContainsFunc(s.Pending, isQuestionTool) {
			_, q, _ := strings.Cut(s.Action, " · ")
			return clip(strings.TrimSpace(q), 300)
		}
		if m, rest := lastMark(s.LastText); replied && len(s.Pending) == 0 && (m == "NEED YOU" || m == "BLOCKED") {
			return clip(rest, 300)
		}
	case StTurn:
		if replied {
			return trailingQuestion(s.LastText)
		}
	}
	return ""
}

// trailingQuestion is the sentence a reply ends on when it asks something, from its last three
// lines, or "".
func trailingQuestion(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= max(len(lines)-3, 0); i-- {
		l := strings.Trim(strings.TrimSpace(lines[i]), "*_`># -")
		if !strings.HasSuffix(l, "?") {
			continue
		}
		body := strings.TrimSuffix(l, "?")
		if j := max(strings.LastIndex(body, ". "), strings.LastIndex(body, "! "), strings.LastIndex(body, "? ")); j >= 0 {
			l = strings.TrimSpace(l[j+2:])
		}
		return clip(l, 300)
	}
	return ""
}

// noteQuestion logs a question the first tick a pane asks it. Once the pane stops asking, the
// same question later counts again.
func (d *daemon) noteQuestion(p *Pane, now time.Time) {
	q := askedText(p)
	if q == d.asked[p.ID] {
		return
	}
	if q == "" {
		delete(d.asked, p.ID)
		return
	}
	d.asked[p.ID] = q
	repo := p.Path
	if p.Git != nil {
		repo = p.Git.Root
	}
	rec := question{Time: now, File: p.Sess.File, Pane: p.ID, Target: p.Target, Agent: p.Agent, Repo: repo, Text: q}
	if err := appendJSONL(questionsPath(), rec); err != nil {
		log.Printf("questions: %v", err)
	}
}

// stopWords carry no topic in English or Russian questions.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for you are should can could would will does did has have had was were
		which what where when who whom whose why how this that these those there here then than with from into onto
		about any all not but its our your their them they his her one also just only now yet still more most
		some such each other use using want need like let get got make made being been please okay
		что как где или это для мне нам вам вас нас его её надо нужно если тебе какой какая какие каким чтобы можно
		будет есть все уже ещё еще так там тут сейчас когда кто чем при над под без про оно они она этот эта эти`) {
		stopWords[w] = true
	}
}

// questionWords is the set of topic words in a question, three letters or longer.
func questionWords(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	}) {
		w = strings.Trim(w, "_-")
		if utf8.RuneCountInString(w) >= 3 && !stopWords[w] {
			set[w] = true
		}
	}
	return set
}

// similar says two questions share at least two topic words and most of the shorter one's.
func similar(a, b map[string]bool) bool {
	shared := 0
	for w := range a {
		if b[w] {
			shared++
		}
	}
	return shared >= 2 && shared*5 >= min(len(a), len(b))*3
}

// distinctQuestions drops a session asking the same thing again before you answered it from the
// dashboard, as happens when the daemon restarts; the result is sorted by time.
func distinctQuestions(qs []question, acts []action) []question {
	qs = slices.Clone(qs)
	sort.SliceStable(qs, func(i, j int) bool { return qs[i].Time.Before(qs[j].Time) })
	last := map[string]question{}
	out := qs[:0:0]
	for _, q := range qs {
		key := q.File + "\x00" + q.Text
		if prev, ok := last[key]; ok && !slices.ContainsFunc(acts, func(a action) bool {
			return a.Pane == q.Pane && a.Time.After(prev.Time) && a.Time.Before(q.Time)
		}) {
			continue
		}
		last[key] = q
		out = append(out, q)
	}
	return out
}

// answerTo is the first reply sent from the dashboard to the question's pane within a day of it.
func answerTo(q question, acts []action) string {
	for _, a := range acts {
		if a.Kind == "reply" && a.Pane == q.Pane && a.Time.After(q.Time) && a.Time.Sub(q.Time) < 24*time.Hour {
			return a.Text
		}
	}
	return ""
}

// repeatedQuestions lists the questions asked more than once in the last days calendar days,
// grouped by their words, with where they came from and the answer you last sent.
func repeatedQuestions(qs []question, acts []action, days int, now time.Time) string {
	from := now.Local().AddDate(0, 0, 1-days).Format(dayFormat)
	acts = slices.Clone(acts)
	sort.SliceStable(acts, func(i, j int) bool { return acts[i].Time.Before(acts[j].Time) })
	type group struct {
		words map[string]bool
		qs    []question
	}
	var groups []*group
	for _, q := range distinctQuestions(qs, acts) {
		w := questionWords(q.Text)
		if q.Time.Local().Format(dayFormat) < from || len(w) == 0 {
			continue
		}
		i := slices.IndexFunc(groups, func(g *group) bool { return similar(g.words, w) })
		if i < 0 {
			groups = append(groups, &group{words: w})
			i = len(groups) - 1
		}
		groups[i].qs = append(groups[i].qs, q)
	}
	groups = slices.DeleteFunc(groups, func(g *group) bool { return len(g.qs) < 2 })
	if len(groups) == 0 {
		return ""
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if len(groups[i].qs) != len(groups[j].qs) {
			return len(groups[i].qs) > len(groups[j].qs)
		}
		return groups[i].qs[len(groups[i].qs)-1].Time.After(groups[j].qs[len(groups[j].qs)-1].Time)
	})
	var b strings.Builder
	b.WriteString("\nasked more than once\n")
	for _, g := range groups[:min(len(groups), 10)] {
		latest := g.qs[len(g.qs)-1]
		var repos, agents []string
		answer := ""
		for i := len(g.qs) - 1; i >= 0; i-- {
			q := g.qs[i]
			repos, agents = append(repos, shortPath(q.Repo)), append(agents, q.Agent)
			if answer == "" {
				answer = answerTo(q, acts)
			}
		}
		slices.Sort(repos)
		slices.Sort(agents)
		fmt.Fprintf(&b, "  %d×  %s\n", len(g.qs), clip(oneLine(latest.Text), 100))
		fmt.Fprintf(&b, "      %s · %s\n", strings.Join(slices.Compact(repos), ", "), strings.Join(slices.Compact(agents), ", "))
		if answer != "" {
			fmt.Fprintf(&b, "      last answer: %s\n", clip(oneLine(answer), 100))
		}
	}
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
