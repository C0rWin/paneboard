package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const tmuxSnippet = `# paneboard: Alt+a opens the dashboard; the status line counts agents by state.
bind -n M-a display-popup -E -w 95% -h 90% "paneboard ui"
set -ag status-right " #(paneboard status)"
`

func installTmux() { fmt.Print(tmuxSnippet) }

// doctor checks what paneboard depends on and prints one line per check.
func doctor() error {
	failed := 0
	check := func(ok bool, what, hint string) {
		if ok {
			fmt.Println("✓ " + what)
			return
		}
		failed++
		fmt.Println("✗ " + what)
		if hint != "" {
			fmt.Println("    " + hint)
		}
	}

	out, err := exec.Command("tmux", "-V").Output()
	ver := strings.TrimSpace(string(out))
	check(err == nil && tmuxAtLeast(ver, 3, 2), "tmux 3.2+ (popups): "+firstNonEmpty(ver, "not found"), "install tmux 3.2 or newer")
	_, err = tmux("list-panes", "-a")
	check(err == nil, "tmux server reachable", "start tmux, then run paneboard inside it")
	hint := ""
	cfgErr := loadConfig()
	if cfgErr != nil {
		hint = strings.TrimPrefix(cfgErr.Error(), configPath()+": ")
	}
	check(cfgErr == nil, "config "+configPath(), hint)
	fmt.Println()
	failed += doctorTools()
	fmt.Println()

	ensureDaemon()
	time.Sleep(3 * tickEvery)
	st, err := loadState()
	fresh := err == nil && time.Since(st.Updated) < staleAfter
	check(fresh, "daemon running ("+statePath()+")", "see "+cacheDir()+"/daemon.log")
	if fresh {
		for _, a := range adapters {
			panes, withLog := 0, 0
			for _, p := range st.Panes {
				if p.Agent == a.Name() {
					panes++
					if p.Sess != nil {
						withLog++
					}
				}
			}
			fmt.Printf("  %-7s %d pane(s), %d with a transcript\n", a.Name(), panes, withLog)
			// What a bug report about a changed transcript format needs.
			for _, p := range st.Panes {
				if p.Agent != a.Name() || p.Sess == nil {
					continue
				}
				if p.Sess.ReadErr != "" {
					fmt.Printf("    %s: can't read the transcript: %s\n", p.Target, p.Sess.ReadErr)
				}
				if len(p.Sess.Unknown) > 0 {
					fmt.Printf("    %s: unrecognized records %s (version %s)\n", p.Target,
						unknownTypes(p.Sess, maxUnknown), firstNonEmpty(p.Sess.Version, "unknown"))
				}
			}
		}
	}

	keys, _ := tmux("list-keys")
	check(strings.Contains(keys, "paneboard ui"), "a tmux key opens the dashboard", "add the lines from `paneboard install-tmux` to ~/.tmux.conf")
	right, _ := tmux("show-options", "-gv", "status-right")
	check(strings.Contains(right, "paneboard status"), "status line shows the counter (optional)", "")
	if failed > 0 {
		return fmt.Errorf("%d check(s) failed", failed)
	}
	return nil
}

var tmuxVer = regexp.MustCompile(`(\d+)\.(\d+)`)

func tmuxAtLeast(version string, major, minor int) bool {
	m := tmuxVer.FindStringSubmatch(version)
	if m == nil {
		return strings.Contains(version, "master") || strings.Contains(version, "next")
	}
	ma, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	return ma > major || ma == major && mi >= minor
}
