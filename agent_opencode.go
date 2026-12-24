package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// opencode (sst/opencode, v2). The TUI talks to a detached `opencode serve --service` daemon,
// which keeps every session in a sqlite database, so nothing is held open by the pane's process.
// A transcript is named "<db>#<session id>".
type opencodeAdapter struct{}

func init() { register(opencodeAdapter{}) }

func (opencodeAdapter) Name() string { return "opencode" }

// opencodeTools are subcommands that manage opencode rather than run an agent.
var opencodeTools = map[string]bool{
	"serve": true, "service": true, "acp": true, "api": true, "web": true, "mcp": true, "auth": true,
	"models": true, "stats": true, "session": true, "plugin": true, "machine": true, "pair": true,
	"reload": true, "debug": true, "upgrade": true, "update": true, "uninstall": true,
	"export": true, "import": true, "github": true,
}

func (opencodeAdapter) Matches(args string) bool {
	f := strings.Fields(args)
	switch {
	case argv0(args) == "opencode" || argv0(args) == ".opencode":
		f = f[1:]
	case scriptName(args) == "opencode":
		f = f[1:]
		for len(f) > 0 && argv0(f[0]) != "opencode" {
			f = f[1:]
		}
		if len(f) > 0 {
			f = f[1:]
		}
	default:
		return false
	}
	for i := 0; i < len(f); i++ {
		switch a := f[i]; {
		case a == "-s" || a == "--session" || a == "-p" || a == "--prompt" || a == "--server" || a == "--log-level":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return !opencodeTools[a]
		}
	}
	return true
}

// ParseTitle reads "OC | <session title>", or "OpenCode" before the first prompt. The title
// never shows whether a turn runs.
func (opencodeAdapter) ParseTitle(title string) (TitleState, string, bool) {
	if title == "OpenCode" {
		return StateUnknown, "", true
	}
	rest, ok := strings.CutPrefix(title, "OC | ")
	if !ok {
		return StateUnknown, "", false
	}
	return StateUnknown, strings.TrimSpace(rest), true
}

// opencodeDataDir follows xdg-basedir, which opencode uses on every OS.
func opencodeDataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "opencode")
	}
	return filepath.Join(os.Getenv("HOME"), ".local", "share", "opencode")
}

// Transcript picks the first top-level session for cwd created after the process started, else
// the newest written since. See assignSessions.
func (a opencodeAdapter) Transcript(_ []string, cwd string, started time.Time) string {
	return soleSession(a, cwd, started)
}

func (opencodeAdapter) policy() sessionPolicy { return sessionPolicy{latest: true} }

// Sessions asks every database: release channels other than latest keep their own
// opencode-<channel>.db.
func (opencodeAdapter) Sessions(cwd string, since time.Time) []session {
	dirs := sqlQuote(cwd)
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil && resolved != cwd {
		dirs += "," + sqlQuote(resolved)
	}
	var from int64
	if !since.IsZero() {
		from = since.UnixMilli()
	}
	q := fmt.Sprintf(`SELECT id, time_created c, time_updated u FROM session_v2 WHERE parent_id IS NULL
AND time_archived IS NULL AND directory IN (%s) AND time_updated >= %d`, dirs, from)
	dbs, _ := filepath.Glob(filepath.Join(opencodeDataDir(), "opencode*.db"))
	var out []session
	for _, db := range dbs {
		var rows []struct {
			ID string `json:"id"`
			C  int64  `json:"c"`
			U  int64  `json:"u"`
		}
		if sqliteJSON(db, q, &rows) != nil {
			continue
		}
		for _, r := range rows {
			out = append(out, session{path: db + "#" + r.ID, created: time.UnixMilli(r.C), mod: time.UnixMilli(r.U)})
		}
	}
	return out
}

func (opencodeAdapter) NewTailer(path string) Tailer { return newOpencodeTailer(path) }

// sqliteJSON runs a read-only query with the sqlite3 CLI (no cgo, no driver in go.mod) and
// decodes its JSON rows into v; an empty result leaves v untouched.
func sqliteJSON(db, query string, v any) error {
	bin, err := lookTool("sqlite3")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-readonly", "-json", db, query).Output()
	if err != nil {
		if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
			return fmt.Errorf("sqlite3: %s", bytes.TrimSpace(ee.Stderr))
		}
		return err
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return nil
	}
	return json.Unmarshal(out, v)
}

func sqlQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// Screen spots the permission dialog ("△ Permission required" over Allow once / Always allow /
// Reject) and the question dialog by its key hints; "esc interrupt" under the prompt means busy.
func (opencodeAdapter) Screen(text string) TitleState {
	state := StateUnknown
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.Contains(l, "△ Permission required"),
			strings.Contains(l, "Allow once") && strings.Contains(l, "Reject"),
			strings.Contains(l, "enter submit") && strings.Contains(l, "esc dismiss"):
			return StateAttention
		case strings.Contains(l, "esc interrupt"):
			state = StateWorking
		}
	}
	return state
}

// ApproveKeys confirms the highlighted option, which a new dialog sets to "Allow once"; the
// dialog has no direct key for it.
func (opencodeAdapter) ApproveKeys() []string { return []string{"Enter"} }

// Input reads the prompt box: "┃" rows above the agent/model row that sits on the "╹▀▀▀" bottom
// edge. Its grey placeholder (Ask anything… "Fix broken tests") is not a draft.
func (opencodeAdapter) Input(screen string) (string, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i > 1; i-- {
		if !strings.HasPrefix(strings.TrimSpace(ansi.Strip(lines[i])), "╹▀") {
			continue
		}
		var rows []string
		for j := i - 2; j >= 0; j-- {
			row, ok := strings.CutPrefix(strings.TrimSpace(ansi.Strip(lines[j])), "┃")
			if !ok {
				break
			}
			if row = strings.TrimSpace(row); row != "" {
				rows = append([]string{row}, rows...)
			}
		}
		// Wrapped rows lose the space at the break.
		text := strings.Join(rows, " ")
		if strings.HasPrefix(text, "Ask anything… \"") {
			return "", false
		}
		return text, false
	}
	return "", false
}
