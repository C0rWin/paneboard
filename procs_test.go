package main

import (
	"strings"
	"testing"
	"time"
)

func TestCPUTime(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"0:00.03":     30 * time.Millisecond,
		"1:02.53":     62530 * time.Millisecond,
		"00:01:02":    62 * time.Second,
		"12:34:56.50": 12*time.Hour + 34*time.Minute + 56500*time.Millisecond,
		"1-02:03:04":  26*time.Hour + 3*time.Minute + 4*time.Second,
	} {
		if got := cpuTime(in); got != want {
			t.Errorf("cpuTime(%q) = %v, want %v", in, got, want)
		}
	}
}

// psAt renders ps lines whose start times are offsets from base, in local time as ps prints them.
func psAt(base time.Time, rows ...string) []byte {
	var b strings.Builder
	for _, r := range rows {
		pid, rest, _ := strings.Cut(r, "|")
		ppid, rest, _ := strings.Cut(rest, "|")
		cpu, rest, _ := strings.Cut(rest, "|")
		off, args, _ := strings.Cut(rest, "|")
		d, _ := time.ParseDuration(off)
		b.WriteString(pid + " " + ppid + " " + cpu + " " + base.Add(d).Local().Format("Mon Jan _2 15:04:05 2006") + " " + args + "\n")
	}
	return []byte(b.String())
}

func TestToolProc(t *testing.T) {
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	procs := parseProcs(psAt(base,
		"100|1|0:05.00|0s|claude",
		"101|100|0:09.00|1s|node /opt/mcp/server.js", // an MCP server from before the call
		"102|100|0:00.01|5m|/bin/zsh -c go test ./...",
		"103|102|0:42.10|5m1s|go test ./...",
		"104|103|0:03.00|5m2s|/tmp/go-build1/pkg.test",
	))
	tp := procs.toolProc(100, base.Add(5*time.Minute+400*time.Millisecond))
	if tp == nil || tp.Cmd != "go" || tp.CPU != 45110*time.Millisecond {
		t.Fatalf("got %+v", tp)
	}
	if tp := procs.toolProc(100, base.Add(10*time.Minute)); tp != nil {
		t.Fatalf("no process started after the call: got %+v", tp)
	}

	// CPU that stops growing keeps the time it last grew; a new call starts over.
	d := &daemon{cpu: map[int]cpuMark{}}
	s := &Session{Pending: []string{"bash"}, PendingAt: base.Add(5 * time.Minute)}
	t1, t2, t3 := base.Add(6*time.Minute), base.Add(8*time.Minute), base.Add(9*time.Minute)
	if tp := d.toolProc(procs, 100, s, t1); tp.CPUAt != t1 {
		t.Fatalf("first sight: %+v", tp)
	}
	if tp := d.toolProc(procs, 100, s, t2); tp.CPUAt != t1 {
		t.Fatalf("unchanged CPU moved CPUAt: %+v", tp)
	}
	busier := parseProcs(psAt(base,
		"100|1|0:05.00|0s|claude",
		"102|100|0:00.01|5m|/bin/zsh -c go test ./...",
		"103|102|0:50.00|5m1s|go test ./...",
	))
	if tp := d.toolProc(busier, 100, s, t3); tp.CPUAt != t3 {
		t.Fatalf("growing CPU kept CPUAt: %+v", tp)
	}
	if tp := d.toolProc(busier, 100, &Session{}, t3); tp != nil || len(d.cpu) != 0 {
		t.Fatalf("no pending call: %+v, marks %v", tp, d.cpu)
	}

	// A quiet tool gets a network check, at most once a minute.
	defer func(f func([]int) bool) { hasNet = f }(hasNet)
	checks := 0
	hasNet = func(pids []int) bool { checks++; return len(pids) == 2 }
	d.toolProc(busier, 100, s, t3)
	for i, at := range []time.Duration{5 * time.Minute, 11 * time.Minute, 11*time.Minute + 30*time.Second, 13 * time.Minute} {
		tp := d.toolProc(busier, 100, s, t3.Add(at))
		if want := []int{0, 1, 1, 2}[i]; checks != want || tp.Net != (checks > 0) {
			t.Fatalf("after %v: %d checks, net %v; want %d", at, checks, tp.Net, want)
		}
	}
}

func TestClassifyToolCPU(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	pane := func(quiet, idle time.Duration, pending string) Pane {
		return Pane{Agent: "omp", TitleState: string(StateWorking),
			Sess: &Session{LastEvent: now.Add(-quiet), Pending: []string{pending}, Action: pending + " · go test"},
			Proc: &ToolProc{Cmd: "go", CPUAt: now.Add(-idle)}}
	}
	cases := []struct {
		name   string
		pane   Pane
		hung   time.Duration
		want   Status
		reason string
	}{
		{"slow build past the tool limit", pane(40*time.Minute, time.Minute, "bash"), 10 * time.Minute,
			StWorking, "bash · go test · go busy for 40m"},
		{"no CPU and nothing logged", pane(12*time.Minute, 12*time.Minute, "bash"), 10 * time.Minute,
			StStuck, "go idle, no CPU for 12m · bash · go test"},
		{"no CPU but the transcript moves", pane(2*time.Minute, 12*time.Minute, "bash"), 10 * time.Minute,
			StWorking, "bash · go test"},
		{"waits keep their own limit", pane(12*time.Minute, 12*time.Minute, "wait"), 10 * time.Minute,
			StWorking, "wait · go test"},
		{"hung = 0 turns it off", pane(40*time.Minute, time.Minute, "bash"), 0,
			StStuck, "no events for 40m · bash · go test"},
		{"no CPU while waiting on a server", func() Pane {
			p := pane(12*time.Minute, 12*time.Minute, "bash")
			p.Proc.Net = true
			return p
		}(), 10 * time.Minute, StWorking, "bash · go test"},
	}
	defer func(h time.Duration) { cfg.Stuck.Hung.Duration = h }(cfg.Stuck.Hung.Duration)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg.Stuck.Hung.Duration = c.hung
			if got, reason := classify(&c.pane, now); got != c.want || reason != c.reason {
				t.Fatalf("got %s %q, want %s %q", got, reason, c.want, c.reason)
			}
		})
	}
}
