// paneboard shows what the coding agents in tmux panes are doing: a state daemon, a TUI
// dashboard and a status-line counter.
package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const usage = `usage: paneboard <command>
  ui            dashboard (run it in a tmux popup)
  status        status-line counter, starts the daemon when needed
  daemon        collect pane state into ~/.cache/paneboard/state.json
  demo          dashboard with invented sessions, no tmux needed
  doctor        check tmux, the daemon and which agents are detected
  install-tmux  print the tmux.conf lines
  log [N]       show the last N replies and approvals sent from the dashboard
  report [day|week|<N>d]
                sessions, cost, tokens, time waiting on you and stuck count, by agent and repo,
                and the questions agents asked more than once
  version       print the version`

// extraPath covers GUI launches (e.g. a kitty quick-access window) that get launchd's bare PATH.
var extraPath = []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin", "/Applications/kitty.app/Contents/MacOS"}

func main() {
	path := os.Getenv("PATH")
	for _, d := range extraPath {
		if !strings.Contains(path, d) {
			path += ":" + d
		}
	}
	_ = os.Setenv("PATH", path)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "daemon":
		err = runDaemon()
	case "status":
		fmt.Print(statusLine())
	case "ui":
		err = runUI()
	case "demo":
		err = runDemo()
	case "doctor":
		err = doctor()
	case "install-tmux":
		installTmux()
	case "log":
		n := 20
		if len(os.Args) > 2 {
			if n, err = strconv.Atoi(os.Args[2]); err != nil {
				fmt.Fprintln(os.Stderr, usage)
				os.Exit(2)
			}
		}
		err = printActions(n)
	case "report":
		if len(os.Args) > 3 {
			fmt.Fprintln(os.Stderr, usage)
			os.Exit(2)
		}
		err = runReport(strings.Join(os.Args[2:], ""))
	case "version", "--version":
		fmt.Println(version)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "paneboard:", err)
		os.Exit(1)
	}
}

var statusIcon = map[Status]string{
	StStuck: "⚠", StNeed: "❓", StBlocked: "⛔", StTurn: "💬", StWorking: "⠋", StDone: "✓", StIdle: "·", StShell: " ",
	StUnknown: "?",
}

func statusLine() string {
	ensureDaemon()
	st, err := loadState()
	if err != nil || time.Since(st.Updated) > staleAfter {
		return ""
	}
	n := map[Status]int{}
	for i := range st.Panes {
		p := &st.Panes[i]
		if !p.muted() {
			n[p.Status]++
		}
	}
	var out []string
	for _, s := range []Status{StStuck, StNeed, StBlocked, StTurn, StWorking} {
		if n[s] > 0 {
			out = append(out, fmt.Sprintf("%s%d", statusIcon[s], n[s]))
		}
	}
	return strings.Join(out, " ")
}
