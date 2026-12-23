package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const historySaveEvery = 30 * time.Second

// record is one transcript's lifetime summary, kept for `paneboard report`.
type record struct {
	File      string        `json:"file"`
	Agent     string        `json:"agent"`
	Repo      string        `json:"repo"` // git root, else the pane's path
	Task      string        `json:"task,omitempty"`
	Model     string        `json:"model,omitempty"`
	Started   time.Time     `json:"started"`
	LastEvent time.Time     `json:"last_event"`
	Cost      float64       `json:"cost,omitempty"`
	Tokens    int64         `json:"tokens,omitempty"`
	Waited    time.Duration `json:"waited,omitempty"`
	Stuck     int           `json:"stuck,omitempty"` // times the session turned stuck
}

// history keeps a record per transcript file and persists them, all of them, to sessions.json.
type history struct {
	path    string
	recs    map[string]*record
	status  map[string]Status // last status per file, seen by this daemon
	dirty   bool
	savedAt time.Time
}

func historyPath() string { return filepath.Join(filepath.Dir(actionsPath()), "sessions.json") }

func loadHistory(path string) *history {
	h := &history{path: path, recs: map[string]*record{}, status: map[string]Status{}}
	for _, r := range readRecords(path) {
		h.recs[r.File] = &r
	}
	return h
}

// readRecords returns the saved records; a missing or unreadable file reads as none.
func readRecords(path string) []record {
	var recs []record
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &recs)
	}
	return recs
}

// observe updates the record for p's transcript; call it once p.Status is set.
func (h *history) observe(p *Pane) {
	s := p.Sess
	if s == nil || s.File == "" {
		return
	}
	old := h.recs[s.File]
	r := record{File: s.File}
	if old != nil {
		r = *old
	}
	r.Agent, r.Model = p.Agent, firstNonEmpty(s.Model, r.Model)
	r.Repo = p.Path
	if p.Git != nil {
		r.Repo = p.Git.Root
	}
	r.Task = firstNonEmpty(clip(firstNonEmpty(p.Task, s.Goal), 200), r.Task)
	for _, t := range []time.Time{s.Started, s.GoalAt} {
		if r.Started.IsZero() || !t.IsZero() && t.Before(r.Started) {
			r.Started = t
		}
	}
	r.LastEvent, r.Cost, r.Waited = s.LastEvent, s.Cost, s.Waited
	u := s.Usage
	if r.Tokens = u.Input + u.Output + u.CacheRead + u.CacheWrite; r.Tokens == 0 {
		r.Tokens = s.Tokens
	}
	// Only transitions this daemon saw count, so a restart does not count a stuck pane twice.
	if prev, seen := h.status[s.File]; seen && prev != StStuck && p.Status == StStuck {
		r.Stuck++
	}
	h.status[s.File] = p.Status
	if old == nil || *old != r {
		h.recs[s.File] = &r
		h.dirty = true
	}
}

// save writes the records when they changed, at most every historySaveEvery.
func (h *history) save(now time.Time) error {
	if !h.dirty || now.Sub(h.savedAt) < historySaveEvery {
		return nil
	}
	h.savedAt = now // a failing disk is retried, and logged, once per window
	recs := make([]record, 0, len(h.recs))
	for _, r := range h.recs {
		recs = append(recs, *r)
	}
	sort.Slice(recs, func(i, j int) bool {
		if !recs[i].Started.Equal(recs[j].Started) {
			return recs[i].Started.Before(recs[j].Started)
		}
		return recs[i].File < recs[j].File
	})
	b, err := json.Marshal(recs)
	if err != nil {
		return err
	}
	if err := writePrivate(h.path, b); err != nil {
		return err
	}
	h.dirty = false
	return nil
}

// writePrivate replaces path atomically with a 0600 file.
func writePrivate(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
