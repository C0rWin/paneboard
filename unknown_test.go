package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// withoutDrift drops the record window, which tests of what a transcript says do not pin.
func withoutDrift(s Session) Session {
	s.recent, s.records = 0, 0
	return s
}

func TestSessionUnreadable(t *testing.T) {
	type step struct {
		known bool
		n     int
	}
	repeat := func(n int, steps ...step) []step {
		var out []step
		for range n {
			out = append(out, steps...)
		}
		return out
	}
	cases := []struct {
		name  string
		steps []step
		want  bool
	}{
		{"a new type now and then", repeat(3, step{true, 13}, step{false, 1}), false},
		{"a renamed record between known ones", repeat(20, step{true, 1}, step{false, 1}), true},
		{"too few to judge", []step{{false, 3}}, false},
		{"only unknown", []step{{false, 4}}, true},
		{"recovers once known records follow", []step{{false, 10}, {true, 64}}, false},
		{"a batch counts whole", []step{{true, 20}, {false, 100}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var s Session
			for _, st := range c.steps {
				s.note("x", st.known, st.n)
			}
			if got := s.unreadable(); got != c.want {
				t.Fatalf("unreadable = %v, want %v (recent %064b, records %d)", got, c.want, s.recent, s.records)
			}
		})
	}

	var s Session
	for i := range maxUnknown + 3 {
		s.note(string(rune('a'+i)), false, 2)
	}
	s.note("a", false, 5)
	if len(s.Unknown) != maxUnknown || s.Unknown[0] != (Unknown{"a", 7}) {
		t.Fatalf("unknown = %v", s.Unknown)
	}
}

// A CLI update that renames a record must turn the pane unknown, not leave it working.
func TestFormatDriftIsUnknown(t *testing.T) {
	rewrite := func(t *testing.T, fixture string, renames []string) string {
		t.Helper()
		b, err := os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(renames); i += 2 {
			if !strings.Contains(string(b), renames[i]) {
				t.Fatalf("%s has no %s", fixture, renames[i])
			}
		}
		path := filepath.Join(t.TempDir(), filepath.Base(fixture))
		if err := os.WriteFile(path, []byte(strings.NewReplacer(renames...).Replace(string(b))), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cases := []struct {
		agent, fixture string
		renames        []string
		tailer         func(string) Tailer
		reason         string
	}{
		{"claude", "testdata/claude/working.jsonl", []string{`"type":"assistant"`, `"type":"model_turn"`},
			func(p string) Tailer { return newClaudeTailer(p) }, `"model_turn" ×`},
		{"codex", "testdata/codex/rollout.jsonl", []string{`"type":"response_item"`, `"type":"response_entry"`},
			func(p string) Tailer { return newCodexTailer(p) }, `"response_entry" ×`},
		{"pi", "testdata/pi/session.jsonl", []string{`"role":"assistant"`, `"role":"model"`},
			func(p string) Tailer { return newPiTailer(p) }, `"message/model" ×`},
		// The fixture is one short turn: below four unread messages it would not count yet.
		{"gemini", "testdata/gemini/working.jsonl", []string{`"type":"gemini"`, `"type":"model"`, `"type":"user"`, `"type":"human"`},
			func(p string) Tailer { return newGeminiTailer(p) }, `"model" ×`},
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	for _, c := range cases {
		t.Run(c.agent, func(t *testing.T) {
			for _, drift := range []bool{false, true} {
				path := c.fixture
				if drift {
					path = rewrite(t, c.fixture, c.renames)
				}
				tl := c.tailer(path)
				if err := tl.update(); err != nil {
					t.Fatal(err)
				}
				p := Pane{Agent: c.agent, TitleState: string(StateWorking), Sess: tl.snapshot()}
				st, reason := classify(&p, now)
				if drift != (st == StUnknown) {
					t.Fatalf("drift=%v: got %s %q", drift, st, reason)
				}
				if drift && !strings.Contains(reason, c.reason) {
					t.Fatalf("reason %q lacks %s", reason, c.reason)
				}
				// A title asking for you is still believed.
				p.TitleState = string(StateAttention)
				if st, _ := classify(&p, now); st != StNeed {
					t.Fatalf("drift=%v with attention title: got %s", drift, st)
				}
			}
		})
	}
}

func TestOpencodeUnknownTypes(t *testing.T) {
	db := filepath.Join(t.TempDir(), "opencode.db")
	sqliteExec(t, db, opencodeFixture(t, "schema.sql"), opencodeFixture(t, "session.sql"))
	tl := newOpencodeTailer(db + "#ses_garden")
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	if s := tl.snapshot(); len(s.Unknown) != 0 || s.Version != "2.5.1" {
		t.Fatalf("before: unknown %v, version %q", s.Unknown, s.Version)
	}
	var rows []string
	for i := range 12 {
		rows = append(rows, "('msg_05','ses_garden',"+strconv.Itoa(10+i)+",'canvas',NULL,1798000210000,1798000210000,'{}')")
	}
	sqliteExec(t, db, "INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data) VALUES "+strings.Join(rows, ",")+";")
	if err := tl.update(); err != nil {
		t.Fatal(err)
	}
	s := tl.snapshot()
	if len(s.Unknown) != 1 || s.Unknown[0] != (Unknown{"part/canvas", 12}) || !s.unreadable() {
		t.Fatalf("after: unknown %v, unreadable %v", s.Unknown, s.unreadable())
	}
}

func TestReadErrorIsUnknown(t *testing.T) {
	p := Pane{Agent: "pi", TitleState: string(StateWorking), Sess: &Session{
		LastEvent: time.Now(), ReadErr: "open s.jsonl: permission denied"}}
	if st, reason := classify(&p, time.Now()); st != StUnknown || reason != "can't read the transcript: open s.jsonl: permission denied" {
		t.Fatalf("got %s %q", st, reason)
	}
}
