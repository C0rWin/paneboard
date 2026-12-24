package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// TitleState is what an agent's terminal title (or screen) says it is doing.
type TitleState string

const (
	StateUnknown   TitleState = ""
	StateWorking   TitleState = "working"
	StateIdle      TitleState = "idle"
	StateAttention TitleState = "attention" // waiting on an approval dialog or a question form
)

// Adapter teaches paneboard one coding agent. Each lives in agent_<name>.go and registers
// itself from init; detection tries adapters in registration order.
type Adapter interface {
	// Name is the short id shown in the UI ("omp", "claude").
	Name() string
	// Matches reports whether a process, given its full argv, is this agent.
	Matches(args string) bool
	// ParseTitle reads the pane title the agent sets; ok is false when the title is not the
	// agent's or carries no state.
	ParseTitle(title string) (state TitleState, task string, ok bool)
	// Transcript picks the agent's session file. open lists files the agent process holds
	// open, cwd is the pane's directory and started the process start time. "" if unknown.
	Transcript(open []string, cwd string, started time.Time) string
	// NewTailer follows one transcript file incrementally.
	NewTailer(path string) Tailer
}

// Optional adapter capabilities.
type (
	// screenReader inspects the visible pane text for what transcripts cannot show, such as
	// an approval dialog. Called only while a tool call is pending or no transcript is known.
	screenReader interface{ Screen(text string) TitleState }
	// inputReader finds the agent's editor in a screen captured with escapes and returns what
	// sits there: a typed draft, or (suggestion=true) the agent's own grey placeholder.
	inputReader interface {
		Input(screen string) (text string, suggestion bool)
	}
	// approver gives `tmux send-keys` arguments that accept a pending approval.
	approver interface{ ApproveKeys() []string }
	// liveStater reads a state the agent publishes for its process (e.g. a pid file); ok=false
	// when it has none. It overrides the title but not a screen-detected dialog.
	liveStater interface {
		LiveState(pid int) (state TitleState, ok bool)
	}
)

// Tailer incrementally reads one transcript.
type Tailer interface {
	update() error
	snapshot() *Session
}

var adapters []Adapter

func register(a Adapter) { adapters = append(adapters, a) }

func adapterByName(name string) Adapter {
	for _, a := range adapters {
		if a.Name() == name {
			return a
		}
	}
	return nil
}

// session is one transcript an agent wrote for a directory.
type session struct {
	path         string
	created, mod time.Time
	rank         int // higher wins: codex prefers interactive sessions to `codex exec` runs
}

// sessionLister is for agents whose transcript is found by directory and time rather than by a
// file the process holds: the daemon shares a directory's sessions among all panes there.
type sessionLister interface {
	// Sessions lists the sessions for cwd last written at or after since.
	Sessions(cwd string, since time.Time) []session
	policy() sessionPolicy
}

type sessionPolicy struct {
	// window bounds how long after its start a process creates its session; 0 means any time.
	window time.Duration
	// latest: the process switches among the sessions it created (opencode, Gemini), so it shows
	// the one written last rather than the first.
	latest bool
}

type claim struct {
	pid     int
	started time.Time
}

// startSlack covers ps start times, which are whole seconds.
const startSlack = 2 * time.Second

// assignSessions gives each process at most one session and no session to two processes.
// Sessions created after a process started are its own, unless a later process started before
// them too, so a pane never shows a neighbor's new session. A process without one resumed an
// older session; the oldest process picks first, the newest written since its start.
func assignSessions(ss []session, ps []claim, pol sessionPolicy) map[int]string {
	ps = slices.Clone(ps)
	slices.SortFunc(ps, func(a, b claim) int {
		if c := b.started.Compare(a.started); c != 0 {
			return c
		}
		return a.pid - b.pid
	})
	ranks := []int{}
	for _, s := range ss {
		if !slices.Contains(ranks, s.rank) {
			ranks = append(ranks, s.rank)
		}
	}
	slices.Sort(ranks)
	first := func(s, b *session) bool { return s.created.Before(b.created) }
	newest := func(s, b *session) bool { return s.mod.After(b.mod) }
	fresh := first
	if pol.latest {
		fresh = newest
	}
	out, owned := map[int]string{}, map[string]bool{}
	pick := func(p claim, rank int, ok func(*session) bool, better func(s, best *session) bool) {
		var best *session
		for i := range ss {
			s := &ss[i]
			if s.rank != rank || owned[s.path] || !ok(s) {
				continue
			}
			if best == nil || better(s, best) {
				best = s
			}
		}
		if best != nil {
			out[p.pid], owned[best.path] = best.path, true
		}
	}
	for _, rank := range slices.Backward(ranks) {
		for _, p := range ps {
			if _, done := out[p.pid]; done {
				continue
			}
			lo, hi := p.started.Add(-startSlack), p.started.Add(pol.window)
			mine := func(s *session) bool { return !s.created.Before(lo) && (pol.window == 0 || !s.created.After(hi)) }
			pick(p, rank, mine, fresh)
			for i := range ss {
				if ss[i].rank == rank && mine(&ss[i]) {
					owned[ss[i].path] = true
				}
			}
		}
		for _, p := range slices.Backward(ps) {
			if _, done := out[p.pid]; !done {
				pick(p, rank, func(s *session) bool { return !s.mod.Before(p.started) }, newest)
			}
		}
	}
	return out
}

// soleSession picks a session for one process as if no other pane ran in its directory.
func soleSession(l sessionLister, cwd string, started time.Time) string {
	if cwd == "" {
		return ""
	}
	return assignSessions(l.Sessions(cwd, started.Add(-startSlack)), []claim{{started: started}}, l.policy())[0]
}

// newestFile returns the most recently modified file matching glob, ignoring files last
// written before since (a transcript older than its process belongs to another run).
func newestFile(glob string, since time.Time) string {
	matches, _ := filepath.Glob(glob)
	var best string
	var bestTime time.Time
	for _, m := range matches {
		st, err := os.Stat(m)
		if err != nil || st.IsDir() || st.ModTime().Before(since) {
			continue
		}
		if st.ModTime().After(bestTime) {
			best, bestTime = m, st.ModTime()
		}
	}
	return best
}

// openUnder returns the open file under dir (any depth) with the given suffix, preferring
// the most recently modified one.
func openUnder(open []string, dir, suffix string) string {
	var best string
	var bestTime time.Time
	for _, f := range open {
		if !strings.HasPrefix(f, dir) || !strings.HasSuffix(f, suffix) {
			continue
		}
		if st, err := os.Stat(f); err == nil && st.ModTime().After(bestTime) {
			best, bestTime = f, st.ModTime()
		}
	}
	return best
}

func homeDir(rel string) string { return filepath.Join(os.Getenv("HOME"), rel) + "/" }
