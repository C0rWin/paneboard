package main

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Two pi panes in one directory: the one opened later has not written yet and must not show
// the busy pane's session, which alone would look like one it resumed.
func TestResolveTranscriptsSharesDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	dir := filepath.Join(home, ".pi/agent/sessions/--home-dev-garden--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	busy := filepath.Join(dir, "2026-12-24T10-00-03-000Z_0a1b-busy.jsonl")
	if err := os.WriteFile(busy, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(busy, t0.Add(31*time.Minute), t0.Add(31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	raw := []rawPane{{Pane: Pane{ID: "%1", Path: "/home/dev/garden"}}, {Pane: Pane{ID: "%2", Path: "/home/dev/garden"}}}
	found := map[string]agentProc{"%1": {piAdapter{}, 101}, "%2": {piAdapter{}, 102}}
	procs := procTable{procs: map[int]proc{101: {started: t0}, 102: {started: t0.Add(30 * time.Minute)}}}

	if f := (piAdapter{}).Transcript(nil, "/home/dev/garden", t0.Add(30*time.Minute)); f != busy {
		t.Fatalf("setup: alone the new pane should match the busy session, got %q", f)
	}
	got := resolveTranscripts(raw, found, nil, procs)
	if got[101] != busy || got[102] != "" {
		t.Fatalf("got %v, want the busy session for 101 only", got)
	}
}

func TestAssignSessions(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	s := func(path string, created, mod int) session {
		return session{path: path, created: at(created), mod: at(mod)}
	}
	cases := []struct {
		name string
		ss   []session
		ps   []claim
		pol  sessionPolicy
		want map[int]string
	}{{
		// The bug: a pane opened next to a busy one has no session yet and took the neighbor's.
		name: "new pane does not take its neighbor's session",
		ss:   []session{s("a", 0, 31)},
		ps:   []claim{{1, at(0)}, {2, at(30)}},
		want: map[int]string{1: "a"},
	}, {
		name: "older idle pane does not take a new pane's session",
		ss:   []session{s("b", 31, 32)},
		ps:   []claim{{1, at(0)}, {2, at(30)}},
		pol:  sessionPolicy{latest: true},
		want: map[int]string{2: "b"},
	}, {
		name: "each pane keeps the first session it created",
		ss:   []session{s("a", 0, 40), s("b", 30, 41)},
		ps:   []claim{{1, at(0)}, {2, at(30)}},
		want: map[int]string{1: "a", 2: "b"},
	}, {
		name: "latest: a pane shows the session it wrote last",
		ss:   []session{s("a1", 1, 5), s("a2", 10, 25), s("b", 21, 22)},
		ps:   []claim{{1, at(0)}, {2, at(20)}},
		pol:  sessionPolicy{latest: true},
		want: map[int]string{1: "a2", 2: "b"},
	}, {
		name: "resumed session goes to the pane that was already running",
		ss:   []session{s("old", -600, 45)},
		ps:   []claim{{1, at(0)}, {2, at(30)}},
		want: map[int]string{1: "old"},
	}, {
		name: "a session created past the window is a resume, not the pane's own",
		ss:   []session{s("resumed", -600, 70), s("later", 60, 61)},
		ps:   []claim{{1, at(0)}},
		pol:  sessionPolicy{window: 2 * time.Minute},
		want: map[int]string{1: "resumed"},
	}, {
		name: "interactive sessions rank above exec runs",
		ss:   []session{{path: "exec", created: at(1), mod: at(2), rank: 1}, {path: "tui", created: at(3), mod: at(4), rank: 2}},
		ps:   []claim{{1, at(0)}},
		want: map[int]string{1: "tui"},
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := assignSessions(c.ss, c.ps, c.pol); !maps.Equal(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}
