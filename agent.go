package main

import (
	"os"
	"path/filepath"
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
