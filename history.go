package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	historySaveEvery = 30 * time.Second
	dayFormat        = "2006-01-02"
)

// record is one transcript's summary, kept for `paneboard report`. The totals are the last
// cumulative values seen; Days holds what happened on each local date.
type record struct {
	recordInfo
	Days map[string]dayStat `json:"days,omitempty"`
}

// recordInfo is the comparable part of a record: Days only moves when a total does.
type recordInfo struct {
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

type dayStat struct {
	Cost   float64       `json:"cost,omitempty"`
	Tokens int64         `json:"tokens,omitempty"`
	Waited time.Duration `json:"waited,omitempty"`
	Stuck  int           `json:"stuck,omitempty"`
}

func (d dayStat) empty() bool { return d == dayStat{} }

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

// observe updates the record for p's transcript and puts what grew since the last look into
// now's day; call it once p.Status is set.
func (h *history) observe(p *Pane, now time.Time) {
	s := p.Sess
	if s == nil || s.File == "" {
		return
	}
	r := h.recs[s.File]
	seen := r != nil
	if !seen {
		r = &record{recordInfo: recordInfo{File: s.File}}
		h.recs[s.File] = r
	}
	before := r.recordInfo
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
	r.LastEvent = s.LastEvent
	u := s.Usage
	toks := u.Input + u.Output + u.CacheRead + u.CacheWrite
	if toks == 0 {
		toks = s.Tokens
	}
	today := now.Local().Format(dayFormat)
	var d dayStat
	switch {
	case seen:
		d = dayStat{Cost: grown(r.Cost, s.Cost), Tokens: grown(r.Tokens, toks), Waited: grown(r.Waited, s.Waited)}
	case r.Started.Local().Format(dayFormat) == today:
		d = dayStat{Cost: s.Cost, Tokens: toks, Waited: s.Waited}
	}
	// An older session seen for the first time is only a baseline: its past days are unknown.
	r.Cost, r.Tokens, r.Waited = s.Cost, toks, s.Waited
	// Only transitions this daemon saw count, so a restart does not count a stuck pane twice.
	if prev, ok := h.status[s.File]; ok && prev != StStuck && p.Status == StStuck {
		r.Stuck++
		d.Stuck = 1
	}
	h.status[s.File] = p.Status
	if !d.empty() {
		if r.Days == nil {
			r.Days = map[string]dayStat{}
		}
		day := r.Days[today]
		day.Cost += d.Cost
		day.Tokens += d.Tokens
		day.Waited += d.Waited
		day.Stuck += d.Stuck
		r.Days[today] = day
	}
	if !seen || r.recordInfo != before {
		h.dirty = true
	}
}

// grown is what a cumulative total added; a smaller total (a reset transcript) adds nothing.
func grown[T int64 | float64 | time.Duration](prev, cur T) T {
	return max(cur-prev, 0)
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
