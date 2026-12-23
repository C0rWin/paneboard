// paneboard shows what the coding agents in tmux panes are doing: a state daemon, a TUI
// dashboard and a status-line counter.
package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

const usage = `usage: paneboard <command>
  ui       dashboard (run it in a tmux popup)
  status   status-line counter, starts the daemon when needed
  daemon   collect pane state into ~/.cache/paneboard/state.json
  version  print the version`

func main() {
	// GUI launches (kitty quick access) get launchd's bare PATH.
	if !strings.Contains(os.Getenv("PATH"), "/opt/homebrew/bin") {
		os.Setenv("PATH", os.Getenv("PATH")+":/opt/homebrew/bin:/Applications/kitty.app/Contents/MacOS")
	}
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
		if !(p.Acked && p.Status.waitsOnUser()) {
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
