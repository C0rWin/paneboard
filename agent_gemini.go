package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Gemini CLI (`gemini`, a node script). It records each session in
// ~/.gemini/tmp/<project>/chats/session-<utc time>-<id8>.jsonl without keeping the file open.
type geminiAdapter struct{}

func init() { register(geminiAdapter{}) }

func (geminiAdapter) Name() string { return "gemini" }

// Matches the npm bin (`node …/bin/gemini`, which relaunches itself as a child with a larger
// heap), the bundle run directly, pre-bundle builds (dist/index.js) and standalone binaries.
func (geminiAdapter) Matches(args string) bool {
	switch scriptName(args) {
	case "gemini":
		return true
	case "gemini.js", "index.js":
		return strings.Contains(args, "gemini-cli/")
	}
	return argv0(args) == "gemini"
}

// ParseTitle reads the dynamic title "<glyph>  <status> (<folder>)", padded to 80 columns:
// ◇ Ready, ✋ Action Required, ⏲ Working… (silent) or ✦ <thought subject>. The static
// "Gemini CLI (<folder>)" carries no state. The folder is not a task, so task stays empty.
func (geminiAdapter) ParseTitle(title string) (TitleState, string, bool) {
	title = strings.TrimSpace(title)
	if strings.HasPrefix(title, "Gemini CLI (") {
		return StateUnknown, "", true
	}
	glyph, _, ok := strings.Cut(title, "  ")
	if !ok {
		return StateUnknown, "", false
	}
	switch glyph {
	case "◇":
		return StateIdle, "", true
	case "✋":
		return StateAttention, "", true
	case "⏲", "✦":
		return StateWorking, "", true
	}
	return StateUnknown, "", false
}

func (a geminiAdapter) Transcript(_ []string, cwd string, started time.Time) string {
	return soleSession(a, cwd, started)
}

func (geminiAdapter) policy() sessionPolicy { return sessionPolicy{latest: true} }

func (geminiAdapter) Sessions(cwd string, since time.Time) []session {
	dir := geminiProjectDir(geminiRoot(), cwd)
	if dir == "" {
		return nil
	}
	// Sessions from before the jsonl format are single .json documents.
	var out []session
	for _, ext := range []string{".jsonl", ".json"} {
		matches, _ := filepath.Glob(filepath.Join(dir, "chats", "session-*"+ext))
		for _, m := range matches {
			if st, err := os.Stat(m); err == nil && !st.ModTime().Before(since) {
				out = append(out, session{path: m, created: geminiStart(m), mod: st.ModTime()})
			}
		}
	}
	return out
}

// geminiStart reads startTime from the session header (the first line, or the whole legacy document).
func geminiStart(path string) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	var h struct {
		StartTime time.Time `json:"startTime"`
	}
	_ = json.NewDecoder(f).Decode(&h)
	return h.StartTime
}

// geminiRoot is ~/.gemini, or $GEMINI_CLI_HOME/.gemini when the CLI's home is overridden.
func geminiRoot() string {
	if h := os.Getenv("GEMINI_CLI_HOME"); h != "" {
		return filepath.Join(h, ".gemini")
	}
	return filepath.Join(os.Getenv("HOME"), ".gemini")
}

// geminiProjectDir finds the folder under root/tmp that holds a project's chats. The CLI keys
// projects by their real path: projects.json maps it to a short slug, each slug folder names
// its owner in .project_root, and older releases used the path's sha256 instead.
func geminiProjectDir(root, cwd string) string {
	paths := []string{filepath.Clean(cwd)}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil && resolved != paths[0] {
		paths = append([]string{resolved}, paths...)
	}
	tmp := filepath.Join(root, "tmp")
	isDir := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && st.IsDir()
	}
	var reg struct {
		Projects map[string]string `json:"projects"`
	}
	if b, err := os.ReadFile(filepath.Join(root, "projects.json")); err == nil && json.Unmarshal(b, &reg) == nil {
		for _, p := range paths {
			if slug := reg.Projects[p]; slug != "" && isDir(filepath.Join(tmp, slug)) {
				return filepath.Join(tmp, slug)
			}
		}
	}
	markers, _ := filepath.Glob(filepath.Join(tmp, "*", ".project_root"))
	for _, m := range markers {
		b, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		owner := strings.TrimSpace(string(b))
		for _, p := range paths {
			if owner == p {
				return filepath.Dir(m)
			}
		}
	}
	for _, p := range paths {
		sum := sha256.Sum256([]byte(p))
		if d := filepath.Join(tmp, hex.EncodeToString(sum[:])); isDir(d) {
			return d
		}
	}
	return ""
}

func (geminiAdapter) NewTailer(path string) Tailer { return newGeminiTailer(path) }

// Screen spots a tool confirmation ("Allow execution of [Shell]?" over "● 1. Allow once") or
// any other choice the CLI asks for, such as an ask_user question; all use the same radio list.
func (geminiAdapter) Screen(text string) TitleState {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimLeft(l, "│ ")
		if strings.HasPrefix(l, "● 1. ") {
			return StateAttention
		}
	}
	return StateUnknown
}

// ApproveKeys picks "1. Allow once"; Enter would take whatever option is highlighted.
func (geminiAdapter) ApproveKeys() []string { return []string{"-l", "1"} }

// Input reads the prompt box: " > " (or "!" in shell mode, "*" in YOLO mode) below a ▄ row,
// continuation rows indented three columns. The empty box shows the placeholder after an
// inverse cursor cell, and every placeholder starts with two spaces.
func (geminiAdapter) Input(screen string) (string, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i > 0; i-- {
		rest, ok := geminiPrompt(ansi.Strip(lines[i]))
		if !ok || !geminiBoxTop(ansi.Strip(lines[i-1])) {
			continue
		}
		if strings.HasPrefix(rest, "  ") {
			return "", false
		}
		parts := []string{strings.TrimRight(rest, " ")}
		for _, l := range lines[i+1:] {
			cont, ok := strings.CutPrefix(ansi.Strip(l), "   ")
			if !ok || strings.TrimSpace(cont) == "" {
				break
			}
			parts = append(parts, strings.TrimRight(cont, " "))
		}
		return strings.TrimSpace(strings.Join(parts, "\n")), false
	}
	return "", false
}

func geminiPrompt(line string) (string, bool) {
	for _, p := range []string{" > ", " ! ", " * ", " (r:) "} {
		if rest, ok := strings.CutPrefix(line, p); ok {
			return rest, true
		}
	}
	return "", false
}

// geminiBoxTop is the row above the prompt: half blocks, or a rule without background colors.
func geminiBoxTop(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "▄▄▄") || strings.HasPrefix(line, "───")
}
