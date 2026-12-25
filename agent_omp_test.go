package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestOmpInput reads the editor row of omp's input box as it is drawn, with and without the
// closing corner newer versions put on the right. Typed text and the suggestion are both
// truecolor in omp 19; only the cursor, after typed text and at the start for a suggestion,
// tells them apart.
func TestOmpInput(t *testing.T) {
	const (
		corner = "\x1b[38;2;49;141;255m ─╯"
		typed  = "\x1b[38;2;229;229;231m"
		ghost  = "\x1b[38;2;141;148;163m"
		pad    = "                                        "
		row    = 2 // the editor row in the screen below
	)
	cases := []struct {
		name, row, want string
		x, y            int
		suggestion      bool
	}{
		{"empty", "╰─ \x1b[39m" + pad + corner, "", 3, row, false},
		{"draft", "╰─ " + typed + "fix the flaky checkout test\x1b[39m" + pad + corner, "fix the flaky checkout test", 30, row, false},
		{"draft in the default color", "╰─ \x1b[39mship it" + pad + corner, "ship it", 10, row, false},
		{"suggestion", "╰─ " + ghost + "run the e2e suite again\x1b[39m" + pad + corner, "run the e2e suite again", 3, row, true},
		{"cursor on another row", "╰─ " + ghost + "run the e2e suite again\x1b[39m" + pad + corner, "run the e2e suite again", 3, 0, false},
		{"no cursor known", "╰─ " + typed + "fix it\x1b[39m" + pad + corner, "fix it", -1, -1, false},
		{"draft with a dash", "╰─ " + typed + "rename a ─ b\x1b[39m" + pad + corner, "rename a ─ b", 15, row, false},
		{"no corner, empty", "╰─ " + pad, "", 3, row, false},
		{"no corner, draft", "╰─ " + typed + "ship it", "ship it", 10, row, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			screen := "╭── ⠋ 1m · Opus ──╮\n│ last reply │\n" + c.row + "\n"
			if got, sugg := (ompAdapter{}).InputAt(screen, c.x, c.y); got != c.want || sugg != c.suggestion {
				t.Fatalf("got %q suggestion=%v, want %q suggestion=%v", got, sugg, c.want, c.suggestion)
			}
		})
	}
	if got, sugg := (ompAdapter{}).Input("╰─ " + typed + "fix it\x1b[39m"); got != "fix it" || sugg {
		t.Errorf("without a cursor the text should count as typed, got %q suggestion=%v", got, sugg)
	}
}

func TestOmpSessionDetails(t *testing.T) {
	at := func(hms string) time.Time {
		ts, err := time.Parse(time.RFC3339, "2026-12-21T"+hms+"Z")
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	firstTurn := Usage{Input: 4, Output: 550, CacheRead: 18500, CacheWrite: 9700, Reasoning: 120}
	checkDetails(t, ompAdapter{}, "testdata/omp/session.jsonl", []detailCase{
		{"no prompt yet", 2, sessionStats{Model: "claude-opus-4-5", Started: at("14:00:00")}},
		{"background call is not a response", 4, sessionStats{
			Model: "claude-opus-4-5", Started: at("14:01:00"), Turns: 1,
		}},
		{"first turn", 10, sessionStats{
			Model: "claude-opus-4-5", Usage: firstTurn, Context: 9701, Started: at("14:01:00"), Turns: 1,
			Files: []string{"seeds/notes.md", "seeds/index.md"},
		}},
		{"injected messages and compaction", 13, sessionStats{
			Model: "claude-opus-4-5", Usage: firstTurn, Compactions: 1, CompactedAt: at("14:20:00"),
			Started: at("14:01:00"), Turns: 1,
			Files: []string{"seeds/notes.md", "seeds/index.md"},
		}},
		{"steering prompt mid-turn", 18, sessionStats{
			Model:   "claude-opus-4-5",
			Usage:   Usage{Input: 9, Output: 690, CacheRead: 24500, CacheWrite: 15800, Reasoning: 120},
			Context: 6102, Compactions: 1, CompactedAt: at("14:20:00"), Started: at("14:01:00"),
			Turns: 3, Waited: 28*time.Minute + 40*time.Second,
			Files: []string{"seeds/notes.md", "seeds/index.md", "seeds/labels.md"},
		}},
	})

	// Cost still counts omp's background model calls.
	data, err := os.ReadFile("testdata/omp/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	tl := (ompAdapter{}).NewTailer(path)
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	if s := tl.snapshot(); s.Cost != 0.640625 {
		t.Fatalf("cost = %v", s.Cost)
	}
}

func TestEditHeader(t *testing.T) {
	for line, want := range map[string]string{
		"@@:open src/main.go":             "src/main.go",
		`\@@:open src/main.go`:            "",
		"[My Notes/plan v2.md#3F2A]":      "My Notes/plan v2.md",
		"[C:/dev/a#b.txt#00ff]":           "C:/dev/a#b.txt",
		"[seeds/index.md]":                "",
		`[ "$x" = y ] || exit 1`:          "",
		"[ -f a ] && echo [b#12]x":        "",
		"*** Update File: pkg/a.go":       "pkg/a.go",
		"*** Add File: pkg/b.go":          "pkg/b.go",
		"*** Move to: pkg/c.go":           "pkg/c.go",
		"*** Begin Patch":                 "",
		"+[added line#abcd]":              "",
		"@@:find":                         "",
		"   @@:open indented/is/body.txt": "",
	} {
		if got := editHeader(line); got != want {
			t.Errorf("editHeader(%q) = %q, want %q", line, got, want)
		}
	}
}
