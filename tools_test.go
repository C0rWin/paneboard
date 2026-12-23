package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func writeConfig(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "paneboard"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "paneboard", "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := cfg
	t.Cleanup(func() { cfg = saved })
}

// TestToolsConfig: a typo or a required program in [tools] disabled is an error rather
// than a switch that silently does nothing.
func TestToolsConfig(t *testing.T) {
	for body, want := range map[string]string{
		`disabled = ["gh", "tuicr"]`: "",
		`disabled = ["tuicrr"]`:      `unknown tool "tuicrr"`,
		`disabled = ["tmux"]`:        "tmux is required",
	} {
		writeConfig(t, "[tools]\n"+body+"\n")
		err := loadConfig()
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: err = %v, want %q", body, err, want)
		}
	}
}

// TestToolsDisabled: a disabled program is never looked up or run, and what needs it says
// why it is off.
func TestToolsDisabled(t *testing.T) {
	writeConfig(t, "[tools]\ndisabled = [\"git\", \"gh\", \"sqlite3\"]\n")
	if err := loadConfig(); err != nil {
		t.Fatal(err)
	}
	if _, err := lookTool("git"); err == nil || !strings.Contains(err.Error(), "git is disabled in "+configPath()) {
		t.Errorf("lookTool(git) = %v", err)
	}
	if newGitCache().gh {
		t.Error("gh is disabled but the git cache would call it")
	}
	if err := sqliteJSON("/nonexistent.db", "select 1", new([]any)); err == nil || !strings.Contains(err.Error(), "sqlite3 is disabled") {
		t.Errorf("sqliteJSON = %v", err)
	}
	if err := (liveBackend{}).reviewReady(); err == nil || !strings.Contains(err.Error(), "git is disabled") {
		t.Errorf("reviewReady = %v", err)
	}

	m := &model{agentsOnly: true, be: newDemo(time.Now())}
	m.reload()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if !strings.HasPrefix(m.note, "diff is off: git is disabled") {
		t.Errorf("d note = %q", m.note)
	}
}
