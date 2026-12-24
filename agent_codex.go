package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/klauspost/compress/zstd"
)

// Codex CLI. The npm wrapper (`node …/bin/codex`) execs or spawns the native binary; newer
// builds hand the session to a detached `codex app-server` daemon, which then holds the rollout.
type codexAdapter struct{}

func init() { register(codexAdapter{}) }

func (codexAdapter) Name() string { return "codex" }

func (codexAdapter) Matches(args string) bool {
	if argv0(args) != "codex" && scriptName(args) != "codex" && scriptName(args) != "codex.js" {
		return false
	}
	if strings.Contains(args, "/ChatGPT.app/") || strings.Contains(args, "Codex (Aperitif)") {
		return false
	}
	for _, f := range strings.Fields(args) {
		switch f {
		case "app-server", "exec-server", "mcp-server":
			return false
		}
	}
	return true
}

// ParseTitle reads "[ ! ] Action Required | <thread> | <project>" (the "!" blinks to ".")
// as attention. The spinner title "⠴ <thread> | <project>" can outlive the turn by minutes,
// so it yields only the task and the transcript decides working vs idle.
func (codexAdapter) ParseTitle(title string) (TitleState, string, bool) {
	if _, rest, ok := strings.Cut(title, "] Action Required"); ok {
		return StateAttention, codexTitleTask(strings.TrimPrefix(rest, " | ")), true
	}
	r, size := codexFirstRune(title)
	rest, sp := strings.CutPrefix(title[size:], " ")
	if r < 0x2800 || r > 0x28ff || !sp || !strings.Contains(rest, " | ") {
		return StateUnknown, "", false
	}
	return StateUnknown, codexTitleTask(rest), true
}

func codexFirstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

// codexTitleTask drops the trailing " | <project>" segment.
func codexTitleTask(s string) string {
	i := strings.LastIndex(s, " | ")
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(s[:i])
}

func codexHome() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return filepath.Clean(h) + "/"
	}
	return homeDir(".codex")
}

// Transcript prefers a rollout the process holds open (in-process sessions). With the
// app-server daemon nothing is open here, so it searches the live rollouts for this cwd.
func (a codexAdapter) Transcript(open []string, cwd string, started time.Time) string {
	root := codexHome() + "sessions/"
	var own []string
	for _, f := range open {
		if strings.HasPrefix(f, root) && isCodexRollout(f) {
			own = append(own, f)
		}
	}
	if len(own) > 0 {
		return assignSessions(codexSessions(own, "", started.Add(-startSlack)), []claim{{started: started}}, sessionPolicy{})[0]
	}
	return soleSession(a, cwd, started)
}

func (codexAdapter) policy() sessionPolicy { return sessionPolicy{} }

func (codexAdapter) Sessions(cwd string, since time.Time) []session {
	root := codexHome() + "sessions/"
	files, _ := filepath.Glob(root + "*/*/*/rollout-*.jsonl")
	zst, _ := filepath.Glob(root + "*/*/*/rollout-*.jsonl.zst")
	return codexSessions(append(files, zst...), cwd, since)
}

func isCodexRollout(f string) bool {
	return strings.HasPrefix(filepath.Base(f), "rollout-") && (strings.HasSuffix(f, ".jsonl") || strings.HasSuffix(f, ".jsonl.zst"))
}

// codexSessions lists top-level rollouts (sub-agents and Codex Desktop left out) written since
// a time, interactive ones ranked above `codex exec` runs. cwd, if set, must match the session's.
func codexSessions(files []string, cwd string, since time.Time) []session {
	if cwd != "" {
		cwd = codexRealPath(cwd)
	}
	plain := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, ".jsonl") {
			plain[f] = true
		}
	}
	var out []session
	for _, f := range files {
		zst := strings.HasSuffix(f, ".zst")
		if zst && plain[strings.TrimSuffix(f, ".zst")] {
			continue
		}
		st, err := os.Stat(f)
		if err != nil || st.IsDir() || st.ModTime().Before(since) {
			continue
		}
		m, ok := readCodexMeta(f)
		if !ok || m.spawn() != nil || m.Payload.Originator == "Codex Desktop" {
			continue
		}
		if cwd != "" && codexRealPath(m.Payload.Cwd) != cwd {
			continue
		}
		s := session{path: f, created: m.created(f), mod: st.ModTime(), rank: 2}
		// Compression rewrites old sessions; only a live (plain) file can be a resumed one.
		if zst && s.created.Before(since) {
			continue
		}
		if m.Payload.Originator == "codex_exec" {
			s.rank = 1
		}
		out = append(out, s)
	}
	return out
}

func codexRealPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

type codexMeta struct {
	Type    string `json:"type"`
	Payload struct {
		ID         string          `json:"id"`
		Timestamp  time.Time       `json:"timestamp"`
		Cwd        string          `json:"cwd"`
		Originator string          `json:"originator"`
		Source     json.RawMessage `json:"source"`
		CLIVersion string          `json:"cli_version"`
	} `json:"payload"`
}

type codexSpawn struct {
	ParentThreadID string `json:"parent_thread_id"`
	AgentPath      string `json:"agent_path"`
	AgentNickname  string `json:"agent_nickname"`
}

// spawn is set for agents a session spawned: source is {"subagent":{"thread_spawn":…}}.
func (m *codexMeta) spawn() *codexSpawn {
	if len(m.Payload.Source) == 0 || m.Payload.Source[0] != '{' {
		return nil
	}
	var s struct {
		Subagent *struct {
			ThreadSpawn codexSpawn `json:"thread_spawn"`
		} `json:"subagent"`
	}
	if json.Unmarshal(m.Payload.Source, &s) != nil || s.Subagent == nil {
		return nil
	}
	return &s.Subagent.ThreadSpawn
}

// created is when the session began, from session_meta or else the file name
// (rollout-2026-12-23T14-22-36-<id>, local time).
func (m *codexMeta) created(path string) time.Time {
	if !m.Payload.Timestamp.IsZero() {
		return m.Payload.Timestamp
	}
	name := strings.TrimPrefix(filepath.Base(path), "rollout-")
	if len(name) >= 19 {
		if t, err := time.ParseInLocation("2006-01-02T15-04-05", name[:19], time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// readCodexMeta decodes the session_meta record that opens every rollout.
func readCodexMeta(path string) (codexMeta, bool) {
	var m codexMeta
	f, err := os.Open(path)
	if err != nil {
		return m, false
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".zst") {
		zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return m, false
		}
		defer zr.Close()
		r = zr
	}
	if json.NewDecoder(r).Decode(&m) != nil || m.Type != "session_meta" {
		return m, false
	}
	return m, true
}

func (codexAdapter) NewTailer(path string) Tailer { return newCodexTailer(path) }

// Screen spots the approval dialog: "Would you like to run the following command?" (or make
// edits, grant permissions, send input) above "› 1. Yes, proceed (y)".
func (codexAdapter) Screen(text string) TitleState {
	var asked, options bool
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, "Would you like to ") || strings.Contains(l, "Do you want to approve network access") {
			asked = true
		} else if asked && (strings.Contains(l, "Press enter to confirm") || strings.Contains(l, " Yes, ")) {
			options = true
		}
	}
	if asked && options {
		return StateAttention
	}
	return StateUnknown
}

// codexPrompt opens the composer row. History rows draw "›" bold+dim, menus bold+reverse.
const codexPrompt = "\x1b[1m›\x1b[0m"

// Input reads the composer: "› " plus the draft, continuation rows indented two spaces; the
// placeholder ("Ask Codex to do anything") is dim.
func (codexAdapter) Input(screen string) (string, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		rest, ok := strings.CutPrefix(lines[i], codexPrompt)
		if !ok {
			continue
		}
		text := strings.TrimSpace(ansi.Strip(rest))
		if strings.HasPrefix(strings.TrimLeft(rest, " "), "\x1b[2m") {
			return text, text != ""
		}
		for _, l := range lines[i+1:] {
			cont, ok := strings.CutPrefix(ansi.Strip(l), "  ")
			if !ok || strings.TrimSpace(cont) == "" {
				break
			}
			text += "\n" + strings.TrimRight(cont, " ")
		}
		return text, false
	}
	return "", false
}

// ApproveKeys picks "1. Yes, proceed (y)".
func (codexAdapter) ApproveKeys() []string { return []string{"-l", "y"} }
