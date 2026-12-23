package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// pi (pi-coding-agent) titles panes "π - [session - ]cwd" with no state; the Orca extension
// swaps "-" for a spinner frame or "!". pi appends to its transcript without keeping it open.
type piAdapter struct{}

func init() { register(piAdapter{}) }

func (piAdapter) Name() string { return "pi" }

// Matches sees "pi" once node sets process.title, "node …/bin/pi" before that.
func (piAdapter) Matches(args string) bool {
	return argv0(args) == "pi" || scriptName(args) == "pi"
}

func (piAdapter) ParseTitle(title string) (TitleState, string, bool) {
	i := strings.Index(title, "π ")
	if i < 0 {
		return StateUnknown, "", false
	}
	marker, rest, _ := strings.Cut(title[i+len("π "):], " ")
	var task string
	if j := strings.LastIndex(rest, " - "); j >= 0 {
		task = strings.TrimSpace(rest[:j])
	}
	switch r, _ := utf8.DecodeRuneInString(marker); {
	case marker == "!":
		return StateAttention, task, true
	case utf8.RuneCountInString(marker) == 1 && isBraille(r):
		return StateWorking, task, true
	}
	return StateUnknown, task, true
}

func isBraille(r rune) bool { return r > 0x2800 && r <= 0x28ff }

const (
	// ps start times are whole seconds; pi creates its session a few seconds after launch.
	piStartSlack  = 2 * time.Second
	piStartWindow = 2 * time.Minute
)

// Transcript takes the first session started after the process, so panes in one cwd keep their
// own; with none, it resumed one (pi -c, --resume): the newest written since start.
func (piAdapter) Transcript(_ []string, cwd string, started time.Time) string {
	if cwd == "" {
		return ""
	}
	glob := escapeGlob(piSessionDir(cwd)) + "*.jsonl"
	matches, _ := filepath.Glob(glob)
	var best string
	var bestStart time.Time
	for _, m := range matches {
		st := piSessionStart(m)
		if st.IsZero() || st.Before(started.Add(-piStartSlack)) || st.After(started.Add(piStartWindow)) {
			continue
		}
		if best == "" || st.Before(bestStart) {
			best, bestStart = m, st
		}
	}
	if best != "" {
		return best
	}
	return newestFile(glob, started)
}

// piSessionStart reads the start time from the file name ("2026-12-23T10-36-47-874Z_<id>"),
// else from the session header line.
func piSessionStart(path string) time.Time {
	name := filepath.Base(path)
	if len(name) > 24 && name[24] == '_' {
		b := []byte(name[:24])
		b[13], b[16], b[19] = ':', ':', '.'
		if ts, err := time.Parse(time.RFC3339Nano, string(b)); err == nil {
			return ts
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	line, _ := bufio.NewReader(f).ReadSlice('\n')
	var h struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
	}
	if json.Unmarshal(line, &h) != nil || h.Type != "session" {
		return time.Time{}
	}
	return h.Timestamp
}

// piSessionDir mirrors pi's getDefaultSessionDirPath: "--" + cwd without its leading
// separator, with separators and colons turned into "-", + "--".
func piSessionDir(cwd string) string {
	if cwd[0] == '/' || cwd[0] == '\\' {
		cwd = cwd[1:]
	}
	return homeDir(".pi/agent/sessions") + "--" + strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(cwd) + "--/"
}

func escapeGlob(s string) string {
	return strings.NewReplacer("*", `\*`, "?", `\?`, "[", `\[`).Replace(s)
}

func (piAdapter) NewTailer(path string) Tailer { return newPiTailer(path) }

// Screen spots pi's selector dialogs (project trust, extension confirms such as permission
// gates) by their key hint row, and the braille spinner of its "Working..." loader.
func (piAdapter) Screen(text string) TitleState {
	state := StateUnknown
	for _, line := range strings.Split(text, "\n") {
		if piDialogHint(line) {
			return StateAttention
		}
		s := strings.TrimSpace(line)
		if r, n := utf8.DecodeRuneInString(s); isBraille(r) && strings.HasPrefix(s[n:], " ") {
			state = StateWorking
		}
	}
	return state
}

func piDialogHint(line string) bool {
	return strings.Contains(line, "↑↓ navigate") && strings.Contains(line, "cancel")
}

// Input reads the editor: the rows between the last two full-width "─" rules. pi has no
// suggestion text.
func (piAdapter) Input(screen string) (string, bool) {
	lines := strings.Split(screen, "\n")
	bottom := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if !piRule(lines[i]) {
			continue
		}
		if bottom < 0 {
			bottom = i
			continue
		}
		var rows []string
		for _, l := range lines[i+1 : bottom] {
			s := strings.TrimSpace(ansi.Strip(l))
			if piDialogHint(s) {
				return "", false
			}
			if s != "" {
				rows = append(rows, s)
			}
		}
		// Wrapped rows lose the space at the break; hard newlines become spaces too.
		return strings.Join(rows, " "), false
	}
	return "", false
}

// piRule matches an editor border, including its "─── ↑ 3 more ───" scroll form.
func piRule(line string) bool {
	s := strings.TrimSpace(ansi.Strip(line))
	return strings.HasPrefix(s, "───") && strings.HasSuffix(s, "─")
}

// ApproveKeys confirms the highlighted option of a selector dialog: tui.select.confirm from
// keybindings.json, enter by default.
func (piAdapter) ApproveKeys() []string {
	for _, k := range piKeys(homeDir(".pi/agent")+"keybindings.json", "tui.select.confirm") {
		if keys := piTmuxKey(k); keys != nil {
			return keys
		}
	}
	return []string{"Enter"}
}

// piKeys reads one action's keys from pi's keybindings.json, a string or a list.
func piKeys(path, action string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	var keys []string
	if json.Unmarshal(m[action], &keys) == nil {
		return keys
	}
	var key string
	if json.Unmarshal(m[action], &key) == nil && key != "" {
		return []string{key}
	}
	return nil
}

func piTmuxKey(k string) []string {
	switch strings.ToLower(k) {
	case "enter", "return":
		return []string{"Enter"}
	case "space":
		return []string{"Space"}
	case "tab":
		return []string{"Tab"}
	}
	return tmuxKey(k)
}
