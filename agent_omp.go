package main

import (
	"bufio"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// omp (oh-my-pi, a pi-coding-agent fork) titles panes "π <state> <title>": ">" idle,
// "!" attention, ":" or a spinner frame while working. Its transcript stays open while it runs.
type ompAdapter struct{}

func init() { register(ompAdapter{}) }

func (ompAdapter) Name() string { return "omp" }

func (ompAdapter) Matches(args string) bool {
	return argv0(args) == "omp" && !strings.Contains(args, "__omp_worker")
}

func (ompAdapter) ParseTitle(title string) (TitleState, string, bool) { return parsePiTitle(title) }

// parsePiTitle reads the "π <state> <title>" form omp uses.
func parsePiTitle(title string) (TitleState, string, bool) {
	i := strings.Index(title, "π ")
	if i < 0 {
		return StateUnknown, "", false
	}
	rest := title[i+len("π "):]
	tok, after, _ := strings.Cut(rest, " ")
	if utf8.RuneCountInString(tok) != 1 {
		return StateUnknown, strings.TrimSpace(rest), true
	}
	switch tok {
	case ">":
		return StateIdle, strings.TrimSpace(after), true
	case "!":
		return StateAttention, strings.TrimSpace(after), true
	}
	return StateWorking, strings.TrimSpace(after), true
}

func (ompAdapter) Transcript(open []string, _ string, _ time.Time) string {
	return topLevelSession(open, homeDir(".omp/agent/sessions"))
}

// topLevelSession picks <root>/<project>/<file>.jsonl; subagent transcripts sit one level deeper.
func topLevelSession(open []string, root string) string {
	var top []string
	for _, f := range open {
		if rel, ok := strings.CutPrefix(f, root); ok && strings.Count(rel, "/") == 1 {
			top = append(top, f)
		}
	}
	return openUnder(top, root, ".jsonl")
}

func (ompAdapter) NewTailer(path string) Tailer { return newPiTailer(path) }

// Input reads omp's editor row "╰─ …" with no cursor to go by: its text counts as typed.
func (a ompAdapter) Input(screen string) (string, bool) { return a.InputAt(screen, -1, -1) }

// InputAt reads omp's editor row "╰─ …". Its next-message suggestion fills an empty editor, so
// the cursor stays where typing starts; typed text puts it after the text. Color can't tell
// them apart: omp 19 draws both in truecolor, from the theme.
func (ompAdapter) InputAt(screen string, x, y int) (string, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		lead, rest, ok := strings.Cut(lines[i], "╰─ ")
		if !ok {
			continue
		}
		text := ompInputText(rest)
		return text, text != "" && i == y && x <= ansi.StringWidth(lead)+3
	}
	return "", false
}

// ompInputText is the text on the input row, without the " ─╯" that newer omp draws to close
// the box; read as text, that corner made an empty editor look like a draft.
func ompInputText(rest string) string {
	s := strings.TrimRightFunc(ansi.Strip(rest), unicode.IsSpace)
	if t, ok := strings.CutSuffix(s, "╯"); ok {
		s = strings.TrimRight(t, "─")
	}
	return strings.TrimSpace(s)
}

// ApproveKeys uses the first app.approval.approve key from keybindings.yml that tmux can
// send, falling back to omp's default ctrl+q.
func (ompAdapter) ApproveKeys() []string {
	for _, k := range ompKeys(homeDir(".omp/agent")+"keybindings.yml", "app.approval.approve") {
		if keys := tmuxKey(k); keys != nil {
			return keys
		}
	}
	return []string{"C-q"}
}

// ompKeys reads one action's keys from omp's keybindings.yml, either "action: key" or a list.
func ompKeys(path, action string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var keys []string
	inList := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if inList {
			if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok {
				keys = append(keys, strings.Trim(item, `"'`))
				continue
			}
			break
		}
		if v, ok := strings.CutPrefix(line, action+":"); ok {
			if v = strings.Trim(strings.TrimSpace(v), `"'`); v != "" {
				return []string{v}
			}
			inList = true
		}
	}
	return keys
}

// tmuxKey converts an omp key spec ("y", "ctrl+q") to send-keys arguments.
func tmuxKey(k string) []string {
	if utf8.RuneCountInString(k) == 1 {
		return []string{"-l", k}
	}
	if c, ok := strings.CutPrefix(strings.ToLower(k), "ctrl+"); ok && len(c) == 1 {
		return []string{"C-" + c}
	}
	return nil
}
