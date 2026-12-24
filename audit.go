package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

func recordAction(a action) error { return appendJSONL(actionsPath(), a) }

// appendJSONL adds v as one line to a file only you can read.
func appendJSONL(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	return errors.Join(err, f.Close())
}

// readJSONL decodes one T per line, skipping lines that don't parse; a missing file is empty.
func readJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var all []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var v T
		if json.Unmarshal(sc.Bytes(), &v) == nil {
			all = append(all, v)
		}
	}
	return all, sc.Err()
}

// printActions shows the last n recorded actions, oldest first.
func printActions(n int) error {
	all, err := readJSONL[action](actionsPath())
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Println("nothing sent from the dashboard yet")
		return nil
	}
	for _, a := range all[max(len(all)-n, 0):] {
		fmt.Printf("%s  %-7s %-12s %-7s %s\n", a.Time.Local().Format("2006-01-02 15:04"), a.Kind, a.Target, a.Agent, clip(oneLine(a.Text), 100))
	}
	return nil
}
