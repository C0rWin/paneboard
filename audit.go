package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// action is one thing the dashboard sent into a pane; kept so you can see what was answered
// on an agent's behalf and when.
type action struct {
	Time   time.Time `json:"time"`
	Kind   string    `json:"kind"` // reply, approve
	Pane   string    `json:"pane"`
	Target string    `json:"target"`
	Agent  string    `json:"agent"`
	Text   string    `json:"text,omitempty"`
}

func actionsPath() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".local", "state")
	}
	return filepath.Join(dir, "paneboard", "actions.jsonl")
}

func recordAction(a action) error {
	path := actionsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	b, err := json.Marshal(a)
	if err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	return errors.Join(err, f.Close())
}

// printActions shows the last n recorded actions, oldest first.
func printActions(n int) error {
	f, err := os.Open(actionsPath())
	if os.IsNotExist(err) {
		fmt.Println("nothing sent from the dashboard yet")
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	var all []action
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var a action
		if json.Unmarshal(sc.Bytes(), &a) == nil {
			all = append(all, a)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	for _, a := range all[max(len(all)-n, 0):] {
		text := strings.Join(strings.Fields(a.Text), " ")
		fmt.Printf("%s  %-7s %-12s %-7s %s\n", a.Time.Local().Format("2006-01-02 15:04"), a.Kind, a.Target, a.Agent, clip(text, 100))
	}
	return nil
}
