package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const fieldSep = "\x1f"

var paneFormat = strings.Join([]string{
	"#{pane_id}", "#{session_name}:#{window_index}.#{pane_index}", "#{window_name}",
	"#{pane_current_command}", "#{pane_current_path}", "#{pane_title}", "#{pane_pid}",
	"#{@omp_need}", "#{window_activity}", "#{pane_active}", "#{window_active}", "#{session_attached}",
}, fieldSep)

type rawPane struct {
	Pane
	PID int
}

func tmux(args ...string) (string, error) {
	out, err := exec.Command("tmux", args...).Output()
	if err != nil {
		if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("tmux %s: %s", args[0], strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	return string(out), nil
}

func listPanes() ([]rawPane, error) {
	out, err := tmux("list-panes", "-a", "-F", paneFormat)
	if err != nil {
		return nil, err
	}
	var panes []rawPane
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		f := strings.Split(line, fieldSep)
		if len(f) != 12 {
			continue
		}
		pid, _ := strconv.Atoi(f[6])
		act, _ := strconv.ParseInt(f[8], 10, 64)
		attached, _ := strconv.Atoi(f[11])
		p := rawPane{PID: pid, Pane: Pane{
			ID: f[0], Target: f[1], Window: f[2], Cmd: f[3], Path: f[4], Title: f[5], Need: f[7],
			Activity: time.Unix(act, 0),
			Active:   f[9] == "1" && f[10] == "1" && attached > 0,
		}}
		panes = append(panes, p)
	}
	return panes, nil
}

// capture returns pane text; start < 0 includes that many lines of scrollback.
func capture(id string, escapes bool, start int) (string, error) {
	args := []string{"capture-pane", "-p", "-J", "-t", id}
	if escapes {
		args = append(args, "-e")
	}
	if start < 0 {
		args = append(args, "-S", strconv.Itoa(start))
	}
	return tmux(args...)
}

// inputLine reads the agent's editor in the pane: a typed draft or the agent's suggestion.
func inputLine(a Adapter, id string) (text string, suggestion bool) {
	ir, ok := a.(inputReader)
	if !ok {
		return "", false
	}
	out, err := capture(id, true, 0)
	if err != nil {
		return "", false
	}
	if cr, ok := a.(cursorReader); ok {
		if x, y, ok := cursorAt(id); ok {
			return cr.InputAt(out, x, y)
		}
	}
	return ir.Input(out)
}

// cursorReader is an inputReader that tells typed text from a suggestion by the cursor.
type cursorReader interface {
	InputAt(screen string, x, y int) (text string, suggestion bool)
}

// cursorAt is the pane's cursor: column and visible row, from 0.
func cursorAt(id string) (x, y int, ok bool) {
	out, err := tmux("display-message", "-p", "-t", id, "#{cursor_x} #{cursor_y}")
	if err != nil {
		return 0, 0, false
	}
	if _, err := fmt.Sscan(out, &x, &y); err != nil {
		return 0, 0, false
	}
	return x, y, true
}

// sendPrompt submits text to an agent pane: replaces a typed draft, pastes with bracketed
// paste so newlines don't submit early, then presses Enter.
func sendPrompt(a Adapter, id, text string) error {
	state, err := tmux("display-message", "-p", "-t", id, "#{pane_in_mode} #{bracket_paste_flag}")
	if err != nil {
		return err
	}
	inMode, bracketed, _ := strings.Cut(strings.TrimSpace(state), " ")
	if inMode != "0" {
		if _, err := tmux("send-keys", "-t", id, "-X", "cancel"); err != nil {
			return err
		}
	}
	if draft, suggestion := inputLine(a, id); draft != "" && !suggestion {
		// The row may show only the tail of a long draft; extra BSpace on an empty editor is a no-op.
		n := utf8.RuneCountInString(draft) + 64
		if _, err := tmux("send-keys", "-t", id, "-N", strconv.Itoa(n), "BSpace"); err != nil {
			return err
		}
	}
	if bracketed == "1" {
		if _, err := tmux("set-buffer", "-b", "paneboard", "--", text); err != nil {
			return err
		}
		if _, err := tmux("paste-buffer", "-p", "-d", "-b", "paneboard", "-t", id); err != nil {
			return err
		}
	} else if _, err := tmux("send-keys", "-t", id, "-l", "--", strings.Join(strings.Fields(text), " ")); err != nil {
		return err
	}
	_, err = tmux("send-keys", "-t", id, "Enter")
	return err
}

// approve sends the agent's approval keys (Adapter.ApproveKeys) to the pane.
func approve(id string, keys []string) error {
	_, err := tmux(append([]string{"send-keys", "-t", id}, keys...)...)
	return err
}

// jump focuses the pane; inside a popup tmux targets the popup's client, outside tmux
// (kitty quick-access) the most recently active client, whose kitty window is raised.
func jump(id, query string) error {
	var client []string
	outside := os.Getenv("TMUX") == ""
	var clientPID int
	if outside {
		name, pid, err := lastClient()
		if err != nil {
			return err
		}
		client, clientPID = []string{"-c", name}, pid
	}
	args := append([]string{"switch-client"}, client...)
	args = append(args, "-t", id, ";", "select-window", "-t", id, ";", "select-pane", "-t", id)
	if query != "" {
		args = append(args, ";", "copy-mode", "-t", id, ";", "send-keys", "-t", id, "-X", "search-backward-text", query)
	}
	if _, err := tmux(args...); err != nil {
		return err
	}
	if outside {
		focusKitty(clientPID)
	}
	return nil
}

func lastClient() (string, int, error) {
	out, err := tmux("list-clients", "-F", "#{client_activity}"+fieldSep+"#{client_name}"+fieldSep+"#{client_pid}")
	if err != nil {
		return "", 0, err
	}
	var best []string
	var bestAct int64 = -1
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, fieldSep)
		if len(f) != 3 {
			continue
		}
		if act, _ := strconv.ParseInt(f[0], 10, 64); act > bestAct {
			best, bestAct = f, act
		}
	}
	if best == nil {
		return "", 0, fmt.Errorf("no attached tmux client")
	}
	pid, _ := strconv.Atoi(best[2])
	return best[1], pid, nil
}

// focusKitty raises the kitty window that hosts the tmux client, via kitty remote control.
func focusKitty(clientPID int) {
	if !toolOn("kitten") {
		return
	}
	socks, _ := filepath.Glob("/tmp/kitty-*")
	sort.Strings(socks)
	for _, s := range socks {
		out, err := exec.Command("kitten", "@", "--to", "unix:"+s, "ls").Output()
		if err != nil {
			continue
		}
		if wid := kittyWindowFor(out, clientPID); wid != 0 {
			_ = exec.Command("kitten", "@", "--to", "unix:"+s, "focus-window", "--match", "id:"+strconv.Itoa(wid)).Run()
			if runtime.GOOS == "darwin" {
				_ = exec.Command("open", "-b", "net.kovidgoyal.kitty").Run()
			}
			return
		}
	}
}
