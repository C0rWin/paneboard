package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type proc struct {
	args    string
	started time.Time
	cpu     time.Duration
}

type procTable struct {
	children map[int][]int
	procs    map[int]proc
}

func readProcs() procTable {
	t := procTable{children: map[int][]int{}, procs: map[int]proc{}}
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,time=,lstart=,args=").Output()
	if err != nil {
		return t
	}
	return parseProcs(out)
}

func parseProcs(out []byte) procTable {
	t := procTable{children: map[int][]int{}, procs: map[int]proc{}}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		// pid ppid cputime Thu Dec 17 23:05:31 2026 args...
		f := strings.Fields(sc.Text())
		if len(f) < 9 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		started, _ := time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.Join(f[3:8], " "), time.Local)
		t.children[ppid] = append(t.children[ppid], pid)
		t.procs[pid] = proc{args: strings.Join(f[8:], " "), started: started, cpu: cpuTime(f[2])}
	}
	return t
}

// cpuTime parses ps's cumulative CPU time: "mm:ss" or "m:ss.ss" on macOS, "[dd-]hh:mm:ss" on Linux.
func cpuTime(s string) time.Duration {
	var days int
	if d, rest, ok := strings.Cut(s, "-"); ok {
		days, _ = strconv.Atoi(d)
		s = rest
	}
	var secs float64
	for _, part := range strings.Split(s, ":") {
		v, _ := strconv.ParseFloat(part, 64)
		secs = secs*60 + v
	}
	return time.Duration((float64(days)*86400 + secs) * float64(time.Second))
}

// toolProc sums the CPU of root's descendants started at or after since, the processes of
// one tool call, and names the busiest; nil when there are none.
func (t procTable) toolProc(root int, since time.Time) *ToolProc {
	// ps start times have whole seconds.
	since = since.Truncate(time.Second)
	var res *ToolProc
	var top proc
	queue := t.children[root]
	for depth := 0; depth < 8 && len(queue) > 0; depth++ {
		var next []int
		for _, pid := range queue {
			p := t.procs[pid]
			next = append(next, t.children[pid]...)
			if p.started.Before(since) {
				continue
			}
			if res == nil {
				res = &ToolProc{}
			}
			res.CPU += p.cpu
			res.pids = append(res.pids, pid)
			if res.Cmd == "" || p.cpu > top.cpu || p.cpu == top.cpu && p.started.After(top.started) {
				top, res.Cmd = p, firstNonEmpty(scriptName(p.args), argv0(p.args))
			}
		}
		queue = next
	}
	return res
}

// netPIDs reports which of pids hold an internet socket, in one lsof call.
func netPIDs(pids []int) map[int]bool {
	res := map[int]bool{}
	if len(pids) == 0 {
		return res
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	out, _ := exec.Command("lsof", "-nP", "-w", "-a", "-i", "-Fp", "-p", strings.Join(ids, ",")).Output()
	for _, line := range strings.Split(string(out), "\n") {
		if pid, ok := strings.CutPrefix(line, "p"); ok {
			n, _ := strconv.Atoi(pid)
			res[n] = true
		}
	}
	return res
}

// find returns the first process at or below root, breadth first, that match accepts.
func (t procTable) find(root int, match func(args string) bool) int {
	queue := []int{root}
	for depth := 0; depth < 5 && len(queue) > 0; depth++ {
		var next []int
		for _, pid := range queue {
			if p, ok := t.procs[pid]; ok && match(p.args) {
				return pid
			}
			next = append(next, t.children[pid]...)
		}
		queue = next
	}
	return 0
}

// argv0 is the executable's base name; paths may contain spaces, so it is a best effort.
func argv0(args string) string {
	exe, _, _ := strings.Cut(args, " ")
	if i := strings.LastIndexByte(exe, '/'); i >= 0 {
		exe = exe[i+1:]
	}
	return exe
}

// scriptName is the base name of the script a node/bun/python interpreter runs, if any.
func scriptName(args string) string {
	f := strings.Fields(args)
	if len(f) < 2 {
		return ""
	}
	switch argv0(args) {
	case "node", "bun", "deno", "python", "python3":
		for _, a := range f[1:] {
			if !strings.HasPrefix(a, "-") {
				return argv0(a)
			}
		}
	}
	return ""
}

// openFiles lists the regular files each pid holds open, in one lsof call.
func openFiles(pids []int) map[int][]string {
	res := map[int][]string{}
	if len(pids) == 0 {
		return res
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	out, _ := exec.Command("lsof", "-nP", "-w", "-Fpn", "-p", strings.Join(ids, ",")).Output()
	var pid int
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
		case 'n':
			if strings.HasPrefix(line, "n/") {
				res[pid] = append(res[pid], line[1:])
			}
		}
	}
	return res
}

func kittyWindowFor(lsJSON []byte, clientPID int) int {
	var osWins []struct {
		Tabs []struct {
			Windows []struct {
				ID int `json:"id"`
				FG []struct {
					PID int `json:"pid"`
				} `json:"foreground_processes"`
			} `json:"windows"`
		} `json:"tabs"`
	}
	if json.Unmarshal(lsJSON, &osWins) != nil {
		return 0
	}
	for _, ow := range osWins {
		for _, tab := range ow.Tabs {
			for _, w := range tab.Windows {
				for _, fg := range w.FG {
					if fg.PID == clientPID {
						return w.ID
					}
				}
			}
		}
	}
	return 0
}
