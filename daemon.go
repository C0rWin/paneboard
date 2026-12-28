package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	tickEvery    = 2 * time.Second
	lsofEvery    = 20 * time.Second
	staleAfter   = 15 * time.Second
	tmuxGoneTick = 5
)

// cacheDir holds state.json, acks and the daemon lock; PANEBOARD_CACHE_DIR lets a second
// instance (tests, a dev build) run beside the installed one.
func cacheDir() string {
	d := os.Getenv("PANEBOARD_CACHE_DIR")
	if d == "" {
		d = filepath.Join(os.Getenv("HOME"), ".cache", "paneboard")
	}
	_ = os.MkdirAll(d, 0o700)
	return d
}

func statePath() string   { return filepath.Join(cacheDir(), "state.json") }
func acksPath() string    { return filepath.Join(cacheDir(), "acks.json") }
func snoozesPath() string { return filepath.Join(cacheDir(), "snoozes.json") }

type daemon struct {
	tails    map[string]Tailer
	files    map[int]string // agent pid → transcript path ("" while unknown)
	lsofAt   time.Time
	marks    map[string]Status
	git      *gitCache
	hist     *history
	cpu      map[int]cpuMark   // agent pid → its pending tool call's CPU
	asked    map[string]string // pane → the question it is asking, already logged
	started  bool
	failures int
}

type cpuMark struct {
	since time.Time // the tool call it belongs to
	cpu   time.Duration
	at    time.Time // when cpu last changed
	net   bool
	netAt time.Time // when net was last checked
}

// netCheckEvery spaces the lsof calls for a tool that has gone quiet.
const netCheckEvery = time.Minute

// hasNet is swapped in tests; it runs lsof.
var hasNet = func(pids []int) bool { return len(netPIDs(pids)) > 0 }

func runDaemon() error {
	lock, err := os.OpenFile(filepath.Join(cacheDir(), "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	// Without a live reference the GC finalizer closes the fd and drops the flock.
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	if err := loadConfig(); err != nil {
		return err
	}
	adapters = slices.DeleteFunc(adapters, func(a Adapter) bool { return !cfg.agentEnabled(a.Name()) })
	exe, _ := os.Executable()
	exeTime, cfgTime := modTime(exe), modTime(configPath())
	d := &daemon{tails: map[string]Tailer{}, files: map[int]string{}, marks: map[string]Status{}, git: newGitCache(),
		hist: loadHistory(historyPath()), cpu: map[int]cpuMark{}, asked: map[string]string{}}
	for {
		if err := d.tick(time.Now()); err != nil {
			log.Print(err)
			if d.failures++; d.failures >= tmuxGoneTick {
				return fmt.Errorf("tmux unreachable, exiting: %w", err)
			}
		} else {
			d.failures = 0
		}
		// A rebuilt binary takes over without restarting tmux.
		if t := modTime(exe); !t.Equal(exeTime) && !t.IsZero() {
			return syscall.Exec(exe, os.Args, os.Environ())
		}
		// So does an edited config, unless it is broken: then the running one stays.
		if t := modTime(configPath()); !t.Equal(cfgTime) {
			cfgTime = t
			if err := loadConfig(); err != nil {
				log.Printf("config not applied: %v", err)
			} else {
				return syscall.Exec(exe, os.Args, os.Environ())
			}
		}
		time.Sleep(tickEvery)
	}
}

func modTime(path string) time.Time {
	st, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

type agentProc struct {
	a   Adapter
	pid int
}

// resolveTranscripts maps agent pids to their transcripts. Agents matched by directory and time
// are resolved together per directory, so two panes there never share one transcript.
func resolveTranscripts(raw []rawPane, found map[string]agentProc, open map[int][]string, procs procTable) map[int]string {
	files := map[int]string{}
	type group struct {
		l      sessionLister
		cwd    string
		claims []claim
	}
	groups := map[string]*group{}
	for _, rp := range raw {
		ap, ok := found[rp.ID]
		if !ok {
			continue
		}
		started := procs.procs[ap.pid].started
		l, shared := ap.a.(sessionLister)
		if !shared || rp.Path == "" {
			files[ap.pid] = ap.a.Transcript(open[ap.pid], rp.Path, started)
			continue
		}
		// An empty cwd leaves only what the process itself points at (codex's open rollout).
		if f := ap.a.Transcript(open[ap.pid], "", started); f != "" {
			files[ap.pid] = f
			continue
		}
		k := ap.a.Name() + "\x00" + rp.Path
		if groups[k] == nil {
			groups[k] = &group{l: l, cwd: rp.Path}
		}
		groups[k].claims = append(groups[k].claims, claim{ap.pid, started})
	}
	held := map[string]bool{}
	for _, f := range files {
		held[f] = true
	}
	for _, g := range groups {
		since := g.claims[0].started
		for _, c := range g.claims {
			if c.started.Before(since) {
				since = c.started
			}
		}
		ss := slices.DeleteFunc(g.l.Sessions(g.cwd, since.Add(-startSlack)), func(s session) bool { return held[s.path] })
		for pid, f := range assignSessions(ss, g.claims, g.l.policy()) {
			files[pid] = f
		}
	}
	return files
}

func (d *daemon) tick(now time.Time) error {
	raw, err := listPanes()
	if err != nil {
		return err
	}
	procs := readProcs()
	found := map[string]agentProc{}
	var pids []int
	refresh := now.Sub(d.lsofAt) > lsofEvery
	for _, p := range raw {
		for _, a := range adapters {
			if pid := procs.find(p.PID, a.Matches); pid != 0 {
				found[p.ID] = agentProc{a, pid}
				pids = append(pids, pid)
				if _, ok := d.files[pid]; !ok {
					refresh = true
				}
				break
			}
		}
	}
	if refresh {
		d.files, d.lsofAt = resolveTranscripts(raw, found, openFiles(pids), procs), now
	}

	acks, snoozes := loadStamps(acksPath()), loadStamps(snoozesPath())
	used := map[string]bool{}
	panes := make([]Pane, 0, len(raw))
	for _, rp := range raw {
		p := rp.Pane
		if ap, ok := found[p.ID]; ok {
			p.Agent = ap.a.Name()
			if st, task, ok := ap.a.ParseTitle(p.Title); ok {
				p.TitleState, p.Task = string(st), task
			}
			if ls, ok := ap.a.(liveStater); ok {
				if st, ok := ls.LiveState(ap.pid); ok {
					p.TitleState = string(st)
				}
			}
			if file := d.files[ap.pid]; file != "" {
				used[file] = true
				t := d.tails[file]
				if t == nil {
					t = ap.a.NewTailer(file)
					d.tails[file] = t
				}
				err := t.update()
				p.Sess = t.snapshot()
				if err != nil {
					log.Printf("%s: %v", file, err)
					p.Sess.ReadErr = err.Error()
				}
			}
			p.Proc = d.toolProc(procs, ap.pid, p.Sess, now)
			// Approval dialogs reach the transcript only after the answer; the screen shows them now.
			sr, ok := ap.a.(screenReader)
			if ok && p.TitleState != string(StateAttention) && (p.Sess == nil || len(p.Sess.Pending) > 0) {
				if text, err := capture(p.ID, false, 0); err == nil {
					if st := sr.Screen(text); st != StateUnknown {
						p.TitleState = string(st)
					}
				}
			}
		} else {
			// No agent process below the pane (e.g. it runs over ssh): trust a recognizable title.
			for _, a := range adapters {
				if st, task, ok := a.ParseTitle(p.Title); ok {
					p.Agent, p.TitleState, p.Task = a.Name(), string(st), task
					break
				}
			}
		}
		if p.Agent != "" && toolOn("git") {
			var since time.Time
			if p.Sess != nil {
				since = p.Sess.Started
			}
			// Idle and finished agents rarely change their checkout; poll it less.
			quiet := d.marks[p.ID] == StIdle || d.marks[p.ID] == StDone
			p.Git = d.git.info(p.Path, since, now, quiet)
			if p.Sess != nil {
				p.Repos = d.git.sessionRepos(p.Path, p.Sess.Files, now)
			}
			// Agents started outside a checkout often work in worktrees below it.
			if p.Git == nil && len(p.Repos) > 0 {
				p.Git = d.git.info(p.Repos[0].Root, since, now, quiet)
			}
		}
		p.Status, p.Reason = classify(&p, now)
		d.hist.observe(&p, now)
		d.noteQuestion(&p, now)
		if at, ok := acks[p.ID]; ok && !lastChange(&p).After(time.UnixMilli(at)) {
			p.Acked = true
		}
		if until, ok := snoozes[p.ID]; ok && time.UnixMilli(until).After(now) {
			p.Snoozed = time.UnixMilli(until)
		}
		if prev, seen := d.marks[p.ID]; d.started && seen && prev != p.Status && !p.Active && p.Snoozed.IsZero() {
			if ev := statusEvent[p.Status]; ev != "" {
				title, body := statusLabel[p.Status]+": "+p.Target, firstNonEmpty(p.Task, p.Window)+" — "+p.Reason
				if cfg.notifies(ev) {
					notify(p.ID, title, body)
				}
				if slices.Contains(cfg.Push.On, ev) {
					push(title, body)
				}
			}
		}
		d.marks[p.ID] = p.Status
		panes = append(panes, p)
	}
	for f := range d.tails {
		if !used[f] {
			delete(d.tails, f)
		}
	}
	for id := range d.marks {
		if !hasPane(panes, id) {
			delete(d.marks, id)
			delete(d.asked, id)
		}
	}
	for pid := range d.cpu {
		if !slices.Contains(pids, pid) {
			delete(d.cpu, pid)
		}
	}
	d.started = true
	if err := d.hist.save(now); err != nil {
		log.Printf("history: %v", err)
	}
	setOverlaps(panes)
	sortPanes(panes)
	return writeJSON(statePath(), State{Updated: now, Panes: panes})
}

// toolProc follows the CPU of a pending tool call's processes from tick to tick.
func (d *daemon) toolProc(procs procTable, pid int, s *Session, now time.Time) *ToolProc {
	var tp *ToolProc
	if s != nil && len(s.Pending) > 0 && !s.PendingAt.IsZero() {
		tp = procs.toolProc(pid, s.PendingAt)
	}
	if tp == nil {
		delete(d.cpu, pid)
		return nil
	}
	// A process that exits takes its CPU out of the sum; that is a change too.
	m, ok := d.cpu[pid]
	if !ok || !m.since.Equal(s.PendingAt) || m.cpu != tp.CPU {
		m = cpuMark{since: s.PendingAt, cpu: tp.CPU, at: now}
	}
	// Waiting on a server (CI, a download) uses no CPU either; only a quiet tool is worth an lsof.
	if hung := cfg.Stuck.Hung.Duration; hung > 0 && now.Sub(m.at) > hung && now.Sub(m.netAt) > netCheckEvery {
		m.net, m.netAt = hasNet(tp.pids), now
	}
	d.cpu[pid] = m
	tp.CPUAt, tp.Net = m.at, m.net
	return tp
}

// setOverlaps marks agent panes of one repository (worktrees included) that edited the same
// files, comparing paths relative to the checkout each file is in.
func setOverlaps(panes []Pane) {
	type edits struct {
		i     int
		files map[string]bool
	}
	byRepo := map[string][]edits{}
	for i := range panes {
		p := &panes[i]
		if p.Agent == "" || p.Sess == nil {
			continue
		}
		mine := map[string]map[string]bool{} // by common dir: one session may edit two worktrees
		for _, g := range p.Repos {
			if g.Common == "" {
				continue
			}
			if mine[g.Common] == nil {
				mine[g.Common] = map[string]bool{}
			}
			for _, f := range p.Sess.Files {
				if !filepath.IsAbs(f) {
					f = filepath.Join(p.Path, f)
				}
				if rel, err := filepath.Rel(g.Root, f); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
					mine[g.Common][rel] = true
				}
			}
		}
		for common, files := range mine {
			byRepo[common] = append(byRepo[common], edits{i, files})
		}
	}
	for _, group := range byRepo {
		for a := range group {
			for b := a + 1; b < len(group); b++ {
				var shared []string
				for f := range group[a].files {
					if group[b].files[f] {
						shared = append(shared, f)
					}
				}
				if len(shared) == 0 {
					continue
				}
				sort.Strings(shared)
				pa, pb := &panes[group[a].i], &panes[group[b].i]
				pa.Overlap = append(pa.Overlap, Overlap{Target: pb.Target, Files: shared})
				pb.Overlap = append(pb.Overlap, Overlap{Target: pa.Target, Files: shared})
			}
		}
	}
}

func sortPanes(panes []Pane) {
	sort.SliceStable(panes, func(i, j int) bool { return lessPane(&panes[i], &panes[j]) })
}

func lessPane(a, b *Pane) bool {
	if ka, kb := sortKey(a), sortKey(b); ka != kb {
		return ka < kb
	}
	return a.Target < b.Target
}

// lastChange is what an ack is compared against: anything newer re-raises the pane.
func lastChange(p *Pane) time.Time {
	if p.Sess != nil {
		return p.Sess.LastEvent
	}
	return p.Activity
}

func hasPane(panes []Pane, id string) bool {
	for i := range panes {
		if panes[i].ID == id {
			return true
		}
	}
	return false
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func loadState() (State, error) {
	var st State
	b, err := os.ReadFile(statePath())
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(b, &st)
}

// loadStamps reads a pane id → unix-ms map (acks: seen at; snoozes: muted until).
func loadStamps(path string) map[string]int64 {
	m := map[string]int64{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// setStamp stores or (at zero time) removes one pane's stamp.
func setStamp(path, id string, t time.Time) error {
	m := loadStamps(path)
	if t.IsZero() {
		delete(m, id)
	} else {
		m[id] = t.UnixMilli()
	}
	return writeJSON(path, m)
}

func toggleAck(p *Pane) error {
	if p.Acked {
		return setStamp(acksPath(), p.ID, time.Time{})
	}
	return setStamp(acksPath(), p.ID, time.Now())
}

// statusEvent names the [notify] on events a status change can trigger.
var statusEvent = map[Status]string{StStuck: "stuck", StNeed: "needs-you", StBlocked: "needs-you", StTurn: "your-turn", StDone: "done"}

// notify posts a desktop notification. On macOS terminal-notifier, when installed, makes a click
// jump to the pane; otherwise osascript gets argv so model text never becomes AppleScript.
func notify(paneID, title, body string) {
	body = clip(strings.Join(strings.Fields(body), " "), 200)
	switch runtime.GOOS {
	case "darwin":
		if tn, err := lookTool("terminal-notifier"); err == nil {
			cmd := exec.Command(tn, "-title", "paneboard", "-subtitle", title, "-message", body, "-group", paneID)
			if tm, err := exec.LookPath("tmux"); err == nil {
				cmd.Args = append(cmd.Args, "-execute", tm+" switch-client -t "+paneID)
			}
			spawn(cmd)
			return
		}
		if !toolOn("osascript") {
			return
		}
		script := []string{"on run argv", `display notification (item 2 of argv) with title (item 1 of argv)`, "end run"}
		var args []string
		for _, l := range script {
			args = append(args, "-e", l)
		}
		spawn(exec.Command("osascript", append(args, title, body)...))
	case "linux":
		if toolOn("notify-send") {
			spawn(exec.Command("notify-send", "-a", "paneboard", title, body))
		}
	}
}

// spawn starts cmd without blocking and reaps it when it exits; the daemon runs for days,
// and every unreaped notifier stayed behind as a zombie.
func spawn(cmd *exec.Cmd) {
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// ensureDaemon starts a detached daemon when the state file is stale; the lock keeps it single.
func ensureDaemon() {
	if st, err := loadState(); err == nil && time.Since(st.Updated) < staleAfter {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	logf, err := os.OpenFile(filepath.Join(cacheDir(), "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer logf.Close()
	cmd := exec.Command(exe, "daemon")
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}
