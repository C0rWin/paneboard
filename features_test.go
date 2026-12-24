package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPushSendsToNtfyAndTelegram(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	var wg sync.WaitGroup
	wg.Add(2)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		defer wg.Done()
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/agents":
			got["ntfy"] = r.Header.Get("Title") + "|" + string(b)
		case "/botSECRET/sendMessage":
			form, _ := url.ParseQuery(string(b))
			got["telegram"] = form.Get("chat_id") + "|" + form.Get("text")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	old, oldAPI := cfg, telegramAPI
	defer func() { cfg, telegramAPI = old, oldAPI }()
	cfg.Push.Ntfy = srv.URL + "/agents"
	cfg.Push.TelegramToken, cfg.Push.TelegramChat = "SECRET", "42"
	telegramAPI = srv.URL

	push("stuck: work:1.1", "API — model silent for 11m")
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("push requests did not arrive")
	}
	mu.Lock()
	defer mu.Unlock()
	if want := "stuck: work:1.1|API — model silent for 11m"; got["ntfy"] != want {
		t.Errorf("ntfy got %q, want %q", got["ntfy"], want)
	}
	if want := "42|stuck: work:1.1\nAPI — model silent for 11m"; got["telegram"] != want {
		t.Errorf("telegram got %q, want %q", got["telegram"], want)
	}
}

func TestActionLogRoundTrip(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	at := time.Date(2026, 12, 23, 14, 2, 0, 0, time.Local)
	for _, a := range []action{
		{Time: at, Kind: "reply", Pane: "%2", Target: "work:2.1", Agent: "omp", Text: "use the\nkeychain"},
		{Time: at.Add(time.Minute), Kind: "approve", Pane: "%3", Target: "work:3.1", Agent: "codex"},
	} {
		if err := recordAction(a); err != nil {
			t.Fatal(err)
		}
	}
	st, err := os.Stat(actionsPath())
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("action log should be private: %v %v", st.Mode(), err)
	}
	out := captureStdout(t, func() {
		if err := printActions(1); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "approve") || strings.Contains(out, "keychain") {
		t.Fatalf("printActions(1) should show only the newest entry, got %q", out)
	}
	out = captureStdout(t, func() { _ = printActions(10) })
	if !strings.Contains(out, "use the keychain") {
		t.Fatalf("multi-line reply should print on one line, got %q", out)
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	f()
	os.Stdout = old
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	return string(b)
}

func TestSnoozeDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"30": 30 * time.Minute, "45m": 45 * time.Minute, "2h": 2 * time.Hour} {
		if got, err := snoozeDuration(in); err != nil || got != want {
			t.Errorf("%q: got %v %v, want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "0", "-5m", "soon"} {
		if _, err := snoozeDuration(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestSnoozedPaneIsMutedAndGrouped(t *testing.T) {
	stuck := Pane{Status: StStuck, Agent: "omp"}
	snoozed := stuck
	snoozed.Snoozed = time.Now().Add(time.Hour)
	if stuck.muted() || !snoozed.muted() {
		t.Fatal("only the snoozed pane should be muted")
	}
	if groupOf(&snoozed).key != "snoozed" || sortKey(&snoozed) <= sortKey(&Pane{Status: StWorking}) {
		t.Fatal("a snoozed pane belongs to its own group below working agents")
	}
}

func TestStampsSetAndClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	until := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	if err := setStamp(path, "%1", until); err != nil {
		t.Fatal(err)
	}
	if got := loadStamps(path)["%1"]; got != until.UnixMilli() {
		t.Fatalf("stamp = %d, want %d", got, until.UnixMilli())
	}
	if err := setStamp(path, "%1", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadStamps(path)["%1"]; ok {
		t.Fatal("zero time should remove the stamp")
	}
}

func TestThemeOverrides(t *testing.T) {
	defer applyTheme("dark", nil)
	applyTheme("light", map[string]string{"stuck": "#123456", "nonsense": "#000000"})
	if statusColor[StStuck] != "#123456" {
		t.Fatalf("override not applied: %v", statusColor[StStuck])
	}
	if statusColor[StWorking] != palettes["light"]["working"] {
		t.Fatalf("light palette not used: %v", statusColor[StWorking])
	}
}
