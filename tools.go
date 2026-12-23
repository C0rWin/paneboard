package main

import (
	"fmt"
	"os/exec"
	"runtime"
	"slices"
)

// tool is an external program paneboard runs. Optional ones can be turned off with
// [tools] disabled; the feature they serve then says so instead of running them.
type tool struct {
	name     string
	use      string // what it gives you
	install  string
	required bool
	network  bool   // talks to a server on your behalf
	goos     string // "" on every system
}

var tools = []tool{
	{name: "tmux", use: "the panes paneboard watches (3.2+ for the popup)", install: "brew install tmux / apt install tmux", required: true},
	{name: "ps", use: "finds the agent process under each pane", install: "part of the OS", required: true},
	{name: "lsof", use: "finds the transcript an agent has open", install: "part of macOS / apt install lsof", required: true},
	{name: "git", use: "branch, commits and changes per session, d diff, R review", install: "brew install git / apt install git"},
	{name: "gh", use: "pull request, checks and review comments of the branch", install: "brew install gh, then gh auth login", network: true},
	{name: "tuicr", use: "R: side-by-side review with comments sent back to the agent", install: "brew install tuicr"},
	{name: "sqlite3", use: "opencode sessions (opencode keeps them in SQLite)", install: "part of macOS / apt install sqlite3"},
	{name: "terminal-notifier", use: "notifications that jump to the pane when clicked", install: "brew install terminal-notifier", goos: "darwin"},
	{name: "osascript", use: "plain notifications when terminal-notifier is missing", install: "part of macOS", goos: "darwin"},
	{name: "notify-send", use: "notifications", install: "apt install libnotify-bin", goos: "linux"},
	{name: "kitten", use: "raises the kitty window when jumping to a pane", install: "comes with kitty"},
}

func findTool(name string) (tool, bool) {
	i := slices.IndexFunc(tools, func(t tool) bool { return t.name == name })
	if i < 0 {
		return tool{}, false
	}
	return tools[i], true
}

// checkTools rejects names that are not optional tools, so a typo does not silently keep
// a program in use.
func checkTools(disabled []string) error {
	for _, name := range disabled {
		t, ok := findTool(name)
		switch {
		case !ok:
			return fmt.Errorf("[tools] disabled: unknown tool %q", name)
		case t.required:
			return fmt.Errorf("[tools] disabled: %s is required and cannot be disabled", name)
		}
	}
	return nil
}

func toolOn(name string) bool { return !slices.Contains(cfg.Tools.Disabled, name) }

// lookTool finds an enabled tool on PATH; the error says how to get it back.
func lookTool(name string) (string, error) {
	if !toolOn(name) {
		return "", fmt.Errorf("%s is disabled in %s", name, configPath())
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t, _ := findTool(name)
		return "", fmt.Errorf("%s is not installed (%s)", name, t.install)
	}
	return path, nil
}

// doctorTools prints a line per tool for this system and counts the missing required ones.
func doctorTools() (failed int) {
	for _, t := range tools {
		if t.goos != "" && t.goos != runtime.GOOS {
			continue
		}
		mark, state := "✓", ""
		_, err := exec.LookPath(t.name)
		switch {
		case !toolOn(t.name):
			mark, state = "–", "disabled in config"
		case err != nil && t.required:
			mark, state = "✗", "not installed: "+t.install
			failed++
		case err != nil:
			mark, state = "–", "not installed, so this is off: "+t.install
		}
		kind := "optional"
		if t.required {
			kind = "required"
		}
		if t.network {
			kind += ", network"
		}
		fmt.Printf("%s %-18s %s (%s)\n", mark, t.name, t.use, kind)
		if state != "" {
			fmt.Printf("    %s\n", state)
		}
	}
	return failed
}
