package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Only markdown may precede the status word, as in workmux-status.ts.
var markRe = regexp.MustCompile("(?m)^[\\s*_>#`~-]*(NEED YOU|BLOCKED|DONE|WAITING)\\s*:\\**\\s*(.*)$")

// lastMark finds the last status line the agent wrote, e.g. "NEED YOU: approve push".
func lastMark(text string) (mark, rest string) {
	m := markRe.FindAllStringSubmatch(text, -1)
	if len(m) == 0 {
		return "", ""
	}
	last := m[len(m)-1]
	return last[1], strings.TrimSpace(last[2])
}

func classify(p *Pane, now time.Time) (Status, string) {
	st, reason := classifyAgent(p, now)
	if (st == StDone || st == StTurn) && cfg.Git.Unpushed == "needs-you" && p.Git.Unsaved() {
		return StNeed, "finished, " + unsaved(p.Git)
	}
	return st, reason
}

// unsaved is "3 files uncommitted, 2 commits not pushed".
func unsaved(g *GitInfo) string {
	var parts []string
	if g.Dirty > 0 {
		parts = append(parts, countWord(g.Dirty, "file")+" uncommitted")
	}
	if n := g.Ahead; n > 0 || g.Upstream == "" && g.Commits > 0 {
		if n == 0 {
			n = g.Commits
		}
		parts = append(parts, countWord(n, "commit")+" not pushed")
	}
	return strings.Join(parts, ", ")
}

func countWord(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func classifyAgent(p *Pane, now time.Time) (Status, string) {
	if p.Agent == "" {
		return StShell, ""
	}
	s := p.Sess
	state := TitleState(p.TitleState)
	if state == StateUnknown && s != nil && !s.GoalAt.IsZero() {
		// No title signal: the transcript says whether the turn is still open.
		state = StateWorking
		if s.TurnEnded {
			state = StateIdle
		}
	}
	// A title asking for you is still right; anything read from a transcript we can't parse is not.
	if s != nil && state != StateAttention {
		if s.ReadErr != "" {
			return StUnknown, "can't read the transcript: " + s.ReadErr
		}
		if s.unreadable() {
			return StUnknown, unreadableReason(p)
		}
	}
	if state == StateUnknown {
		// Nothing but pane output to go on.
		quiet := now.Sub(p.Activity)
		switch {
		case quiet < 15*time.Second:
			return StWorking, "printing output"
		case quiet > cfg.Stuck.Idle.Duration:
			return StIdle, "quiet " + ago(quiet)
		}
		return StTurn, "quiet " + ago(quiet)
	}

	switch state {
	case StateAttention:
		if s != nil && len(s.Pending) > 0 {
			return StNeed, "waiting for you · " + s.Action
		}
		return StNeed, "waiting for you"
	case StateWorking:
		if s == nil {
			return StWorking, ""
		}
		quiet := now.Sub(s.LastEvent)
		if s.ErrStreak >= 3 {
			return StStuck, fmt.Sprintf("%d errors in a row · %s", s.ErrStreak, s.Action)
		}
		if len(s.Pending) > 0 {
			limit := cfg.Stuck.Tool.Duration
			wait := slices.ContainsFunc(s.Pending, isWaitTool)
			if wait {
				limit = cfg.Stuck.Wait.Duration
			}
			// The tool's own processes tell a slow build (CPU still growing) from a hung one, such
			// as a prompt waiting for input: no CPU and no connection to wait on.
			if pr, hung := p.Proc, cfg.Stuck.Hung.Duration; pr != nil && !wait && hung > 0 {
				idle := now.Sub(pr.CPUAt)
				if idle > hung && quiet > hung && !pr.Net {
					return StStuck, fmt.Sprintf("%s idle, no CPU for %s · %s", pr.Cmd, ago(idle), s.Action)
				}
				if idle <= hung && quiet > limit {
					return StWorking, fmt.Sprintf("%s · %s busy for %s", s.Action, pr.Cmd, ago(quiet))
				}
			}
			if quiet > limit {
				return StStuck, "no events for " + ago(quiet) + " · " + s.Action
			}
			return StWorking, s.Action
		}
		if quiet > cfg.Stuck.Quiet.Duration {
			return StStuck, "model silent for " + ago(quiet)
		}
		return StWorking, "thinking"
	}

	quiet := now.Sub(p.Activity)
	var mark, rest string
	switch p.Need {
	case "❓":
		mark = "NEED YOU"
	case "⛔":
		mark = "BLOCKED"
	}
	if s != nil {
		quiet = now.Sub(s.LastEvent)
		if !s.LastTextAt.Before(s.GoalAt) {
			if m, r := lastMark(s.LastText); m != "" && (mark == "" || m == mark) {
				mark, rest = m, r
			}
		}
		if rest == "" {
			rest = firstLine(s.LastText)
		}
	}
	switch mark {
	case "NEED YOU":
		return StNeed, rest
	case "BLOCKED":
		return StBlocked, rest
	case "DONE":
		return StDone, rest
	case "WAITING":
		if quiet > cfg.Stuck.Wait.Duration {
			return StStuck, "WAITING, no events for " + ago(quiet)
		}
		return StWorking, "waiting on background jobs · " + rest
	}
	if quiet > cfg.Stuck.Idle.Duration {
		return StIdle, "quiet " + ago(quiet)
	}
	return StTurn, "your turn"
}

// isWaitTool marks tools that wait on subagents or background jobs; they get the long limit.
func isWaitTool(name string) bool {
	switch name {
	case "wait", "task", "Task", "Agent", "subagent":
		return true
	}
	return false
}

func firstLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if l = strings.Trim(l, " *_#>`-"); l != "" {
			return clip(l, 160)
		}
	}
	return ""
}

// unreadableReason names the record types most to blame and the CLI version that wrote them.
func unreadableReason(p *Pane) string {
	r := "unrecognized transcript: " + unknownTypes(p.Sess, 2)
	if v := p.Sess.Version; v != "" {
		r += " · " + p.Agent + " " + v
	}
	return r
}

// unknownTypes is `"model_turn" ×12, "x" ×3`: the n most frequent unread record types.
func unknownTypes(s *Session, n int) string {
	u := slices.Clone(s.Unknown)
	slices.SortStableFunc(u, func(a, b Unknown) int { return b.Count - a.Count })
	parts := make([]string, 0, n)
	for _, x := range u[:min(len(u), n)] {
		parts = append(parts, fmt.Sprintf("%q ×%d", x.Type, x.Count))
	}
	return strings.Join(parts, ", ")
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
