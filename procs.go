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
}

type procTable struct {
	children map[int][]int
	procs    map[int]proc
}

func readProcs() procTable {
	t := procTable{children: map[int][]int{}, procs: map[int]proc{}}
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,lstart=,args=").Output()
	if err != nil {
		return t
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		// pid ppid Thu Dec 17 23:05:31 2026 args...
		f := strings.Fields(sc.Text())
		if len(f) < 8 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		started, _ := time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.Join(f[2:7], " "), time.Local)
		t.children[ppid] = append(t.children[ppid], pid)
		t.procs[pid] = proc{args: strings.Join(f[7:], " "), started: started}
	}
	return t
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
