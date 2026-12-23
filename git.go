package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	gitRepoTTL   = 10 * time.Second
	gitEvictIdle = 10 * time.Minute
	gitMaxProcs  = 4
	gitTimeout   = 15 * time.Second
)

var defaultBranches = []string{"main", "master", "trunk", "develop"}

// runFunc runs name with args in dir and returns stdout; failures carry stderr in the error.
type runFunc func(dir, name string, args ...string) ([]byte, error)

// gitCache answers GitInfo per pane path from cache and refreshes stale entries in the background,
// so a slow git or gh never delays the daemon tick.
type gitCache struct {
	run   runFunc
	gh    bool // gh is on PATH
	sem   chan struct{}
	wg    sync.WaitGroup // in-flight refreshes, for tests
	mu    sync.Mutex
	repo  map[string]*repoEntry // by pane path
	pr    map[string]*prEntry   // by root + "\x00" + branch
	swept time.Time
}

type repoEntry struct {
	info     *GitInfo // nil outside a repository; PR is never set here
	detached bool
	at, used time.Time
	fetched  bool
	busy     bool
}

type prEntry struct {
	pr       *PRInfo
	at, used time.Time
	fetched  bool
	busy     bool
}

func newGitCache() *gitCache {
	_, err := exec.LookPath("gh")
	return &gitCache{
		run:  runCmd,
		gh:   err == nil,
		sem:  make(chan struct{}, gitMaxProcs),
		repo: map[string]*repoEntry{},
		pr:   map[string]*prEntry{},
	}
}

func runCmd(dir, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return out, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

// exec runs a command under the process limit.
func (c *gitCache) exec(dir, name string, args ...string) ([]byte, error) {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()
	return c.run(dir, name, args...)
}

// info returns the last known state of the repository at path, or nil when path is not
// in a repository or has not been looked at yet. It never waits on git or gh.
func (c *gitCache) info(path string, now time.Time) *GitInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweep(now)

	e := c.repo[path]
	if e == nil {
		e = &repoEntry{}
		c.repo[path] = e
	}
	e.used = now
	if !e.busy && (!e.fetched || now.Sub(e.at) >= gitRepoTTL) {
		e.busy = true
		c.wg.Go(func() { c.refreshRepo(e, path, now) })
	}
	if e.info == nil {
		return nil
	}
	g := *e.info
	if cfg.Git.PR && c.gh && !e.detached && !slices.Contains(defaultBranches, g.Branch) {
		g.PR = c.prFor(g.Root, g.Branch, now)
	}
	return &g
}

// prFor is info's PR half; c.mu is held.
func (c *gitCache) prFor(root, branch string, now time.Time) *PRInfo {
	key := root + "\x00" + branch
	e := c.pr[key]
	if e == nil {
		e = &prEntry{}
		c.pr[key] = e
	}
	e.used = now
	every := max(cfg.Git.PRRefresh.Duration, gitRepoTTL)
	if !e.busy && (!e.fetched || now.Sub(e.at) >= every) {
		e.busy = true
		c.wg.Go(func() { c.refreshPR(e, root, branch, now) })
	}
	return e.pr
}

// sweep drops entries nobody asked for lately; c.mu is held.
func (c *gitCache) sweep(now time.Time) {
	if now.Sub(c.swept) < time.Minute {
		return
	}
	c.swept = now
	for k, e := range c.repo {
		if !e.busy && now.Sub(e.used) > gitEvictIdle {
			delete(c.repo, k)
		}
	}
	for k, e := range c.pr {
		if !e.busy && now.Sub(e.used) > gitEvictIdle {
			delete(c.pr, k)
		}
	}
}

func (c *gitCache) refreshRepo(e *repoEntry, path string, now time.Time) {
	info, detached := c.readRepo(path)
	c.mu.Lock()
	e.info, e.detached = info, detached
	e.at, e.fetched, e.busy = now, true, false
	c.mu.Unlock()
}

func (c *gitCache) readRepo(path string) (*GitInfo, bool) {
	out, err := c.exec(path, "git", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil || len(lines) != 3 {
		return nil, false
	}
	g := &GitInfo{Root: lines[0], Worktree: lines[1] != lines[2]}
	detached := false
	if out, err := c.exec(path, "git", "symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		g.Branch = strings.TrimSpace(string(out))
	} else if out, err := c.exec(path, "git", "rev-parse", "--short", "HEAD"); err == nil {
		g.Branch, detached = strings.TrimSpace(string(out)), true
	}
	// No optional locks: never contend with the agent's own git commands for index.lock.
	if out, err := c.exec(g.Root, "git", "--no-optional-locks", "status", "--porcelain=v1", "-uno"); err == nil {
		g.Dirty = strings.Count(string(out), "\n")
	}
	return g, detached
}

func (c *gitCache) refreshPR(e *prEntry, root, branch string, now time.Time) {
	out, err := c.exec(root, "gh", "pr", "view", branch, "--json", "number,state,reviewDecision,statusCheckRollup,url")
	var pr *PRInfo
	keep := false
	switch {
	case err == nil:
		pr, err = parsePR(out)
		keep = err != nil
	case strings.Contains(err.Error(), "no pull requests found"):
	default:
		keep = true // transient (network, auth): show the last answer until the next try
	}
	c.mu.Lock()
	if !keep {
		e.pr = pr
	}
	e.at, e.fetched, e.busy = now, true, false
	c.mu.Unlock()
}

type ghCheck struct {
	Status     string `json:"status"`     // CheckRun: QUEUED, IN_PROGRESS, COMPLETED, ...
	Conclusion string `json:"conclusion"` // CheckRun, once COMPLETED
	State      string `json:"state"`      // StatusContext: SUCCESS, FAILURE, ERROR, PENDING, EXPECTED
}

func parsePR(b []byte) (*PRInfo, error) {
	var v struct {
		Number            int       `json:"number"`
		State             string    `json:"state"`
		ReviewDecision    string    `json:"reviewDecision"`
		StatusCheckRollup []ghCheck `json:"statusCheckRollup"`
		URL               string    `json:"url"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	if v.Number == 0 {
		return nil, errors.New("gh: no pr number")
	}
	return &PRInfo{Number: v.Number, State: v.State, Review: v.ReviewDecision, URL: v.URL, Checks: rollup(v.StatusCheckRollup)}, nil
}

// rollup reduces checks to fail over pending over pass; "" when there are none.
func rollup(checks []ghCheck) string {
	if len(checks) == 0 {
		return ""
	}
	pending := false
	for _, ch := range checks {
		r := ch.Conclusion
		if r == "" {
			r = ch.State
		}
		if ch.Status != "" && ch.Status != "COMPLETED" {
			r = "PENDING"
		}
		switch r {
		case "FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE":
			return "fail"
		case "SUCCESS", "NEUTRAL", "SKIPPED":
		default:
			pending = true
		}
	}
	if pending {
		return "pending"
	}
	return "pass"
}
