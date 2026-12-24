package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Claude Code (the `claude` CLI). It does not keep its transcript open; instead it registers
// each process in ~/.claude/sessions/<pid>.json with the current session id.
type claudeAdapter struct{}

func init() { register(claudeAdapter{}) }

func (claudeAdapter) Name() string { return "claude" }

func (claudeAdapter) Matches(args string) bool {
	// The desktop app (Claude.app, "Claude Helper") and the CLI copy it bundles are not terminal agents.
	for _, s := range []string{"/Claude.app/", "Claude Helper", "Application Support/Claude/"} {
		if strings.Contains(args, s) {
			return false
		}
	}
	return argv0(args) == "claude" || scriptName(args) == "cli.js" && strings.Contains(args, "/claude-code/")
}

// ParseTitle reads "✳ <session name>". Claude Code keeps the ✳ while working too, so the title
// names the task but carries no state.
func (claudeAdapter) ParseTitle(title string) (TitleState, string, bool) {
	rest, ok := strings.CutPrefix(title, "✳ ")
	if !ok {
		return StateUnknown, "", false
	}
	if rest = strings.TrimSpace(rest); rest == "Claude Code" {
		rest = ""
	}
	return StateUnknown, rest, true
}

func (claudeAdapter) Transcript(_ []string, cwd string, started time.Time) string {
	root := homeDir(".claude")
	if id, dir := claudeSessionID(root+"sessions", cwd, started); id != "" {
		if dir == "" {
			dir = cwd
		}
		p := filepath.Join(root, "projects", claudeProjectDir(dir), id+".jsonl")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		if m, _ := filepath.Glob(filepath.Join(root, "projects", "*", id+".jsonl")); len(m) > 0 {
			return m[0]
		}
		// Registered but nothing written yet: a newer file in the folder belongs to another process.
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = resolved
	}
	dir := claudeProjectDir(cwd)
	if len(dir) > claudeDirMax {
		dir = dir[:claudeDirMax] + "-*"
	}
	return newestFile(filepath.Join(root, "projects", dir, "*.jsonl"), started)
}

// claudeDirMax is where Claude Code cuts a long project folder name and appends a hash.
const claudeDirMax = 200

var claudeDirRe = regexp.MustCompile(`[^a-zA-Z0-9]`)

// claudeProjectDir is the folder name Claude Code files a cwd's transcripts under.
func claudeProjectDir(cwd string) string { return claudeDirRe.ReplaceAllString(cwd, "-") }

// claudeSessionID finds the registration of the process started at started and returns its
// session id and cwd; a cwd match breaks ties between processes started in the same second.
func claudeSessionID(dir, cwd string, started time.Time) (id, sessCwd string) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var r struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
			ProcStart string `json:"procStart"`
			StartedAt int64  `json:"startedAt"`
		}
		if json.Unmarshal(b, &r) != nil || r.SessionID == "" || !claudeSameStart(r.ProcStart, r.StartedAt, started) {
			continue
		}
		if id == "" || r.Cwd == cwd {
			id, sessCwd = r.SessionID, r.Cwd
		}
	}
	return id, sessCwd
}

// claudeSameStart compares procStart (ps lstart in UTC) with the process start time, falling
// back to startedAt, which Claude Code takes a few seconds after the process starts.
func claudeSameStart(procStart string, startedAt int64, started time.Time) bool {
	if started.IsZero() {
		return false
	}
	if t, err := time.Parse("Mon Jan _2 15:04:05 2006", procStart); err == nil {
		return math.Abs(t.Sub(started).Seconds()) < 1.5
	}
	d := time.UnixMilli(startedAt).Sub(started)
	return startedAt > 0 && d > -2*time.Second && d < 30*time.Second
}

func (claudeAdapter) NewTailer(path string) Tailer { return newClaudeTailer(path) }

// claudeLive caches each process's registration by mtime, so a tick costs one stat.
var claudeLive = struct {
	sync.Mutex
	m map[string]claudeLiveEntry // by file path
}{m: map[string]claudeLiveEntry{}}

type claudeLiveEntry struct {
	mtime time.Time
	state TitleState
}

// LiveState reads `status` from ~/.claude/sessions/<pid>.json: "busy", "idle", "shell" (turn over,
// background shells still running) or "waiting" (waitingFor "permission prompt") on a dialog.
func (claudeAdapter) LiveState(pid int) (TitleState, bool) {
	path := homeDir(".claude") + "sessions/" + strconv.Itoa(pid) + ".json"
	st, err := os.Stat(path)
	if err != nil {
		return StateUnknown, false
	}
	claudeLive.Lock()
	defer claudeLive.Unlock()
	if e, ok := claudeLive.m[path]; ok && e.mtime.Equal(st.ModTime()) {
		return e.state, e.state != StateUnknown
	}
	var r struct {
		Status string `json:"status"`
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &r) != nil {
		return StateUnknown, false
	}
	state := map[string]TitleState{"busy": StateWorking, "idle": StateIdle, "waiting": StateAttention, "shell": StateIdle}[r.Status]
	if len(claudeLive.m) > 256 {
		clear(claudeLive.m)
	}
	claudeLive.m[path] = claudeLiveEntry{st.ModTime(), state}
	return state, state != StateUnknown
}

// A selection list ("❯ 1. Yes") with an "Esc to cancel" hint below it is a permission dialog or
// an AskUserQuestion form.
var claudeChoiceRe = regexp.MustCompile(`^\s*❯ \d+\. `)

func (claudeAdapter) Screen(text string) TitleState {
	choice := false
	for _, l := range strings.Split(text, "\n") {
		if claudeChoiceRe.MatchString(l) {
			choice = true
		} else if choice && strings.Contains(strings.ToLower(l), "esc to cancel") {
			return StateAttention
		}
	}
	return StateUnknown
}

// ApproveKeys picks option 1 ("Yes") directly; Enter would take whatever option is highlighted.
func (claudeAdapter) ApproveKeys() []string { return []string{"-l", "1"} }

// Input reads the prompt box: "❯ " plus continuation lines between two ─ rules. A next-message
// suggestion and the "Try "…"" placeholder are drawn dim (SGR 2); typed text is not.
func (claudeAdapter) Input(screen string) (string, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i > 0; i-- {
		plain := ansi.Strip(lines[i])
		first, ok := strings.CutPrefix(plain, "❯")
		if !ok || !claudeRule(lines[i-1]) {
			continue
		}
		parts := []string{strings.TrimSpace(first)}
		for _, l := range lines[i+1:] {
			if claudeRule(l) {
				break
			}
			parts = append(parts, strings.TrimSpace(ansi.Strip(l)))
		}
		text := strings.TrimSpace(strings.Join(parts, "\n"))
		_, raw, _ := strings.Cut(lines[i], "❯")
		dim := strings.HasPrefix(strings.TrimLeft(raw, " \u00a0"), "\x1b[2m")
		if text == "" || dim && strings.HasPrefix(text, `Try "`) {
			return "", false
		}
		return text, dim
	}
	return "", false
}

func claudeRule(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(ansi.Strip(line)), "───")
}
