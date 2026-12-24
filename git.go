package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	gitRepoTTL   = 10 * time.Second
	gitSlowTTL   = 30 * time.Second // session stats and distance to the default branch
	gitQuietTTL  = time.Minute      // repositories of idle and finished agents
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
	sess  map[string]*sessEntry // by root + "\x00" + session start
	pr    map[string]*prEntry   // by root + "\x00" + branch
	roots map[string]*rootEntry // by directory
	swept time.Time
}

// rootEntry is the checkout holding a directory: the nearest ancestor with .git ("" when
// none), the git common dir it shares with its worktrees, and its branch.
type rootEntry struct {
	top, common, branch string
	at                  time.Time
}

type repoEntry struct {
	info     *GitInfo // nil outside a repository; PR is never set here
	detached bool
	at, used time.Time
	baseAt   time.Time // Base and BaseBehind are read less often than the rest
	fetched  bool
	busy     bool
}

// sessStats is what a session changed in its repository.
type sessStats struct {
	base                    string
	commits, added, deleted int
}

func (st sessStats) apply(g *GitInfo) {
	g.SessionBase, g.Commits, g.Added, g.Deleted = st.base, st.commits, st.added, st.deleted
}

type sessEntry struct {
	stats    sessStats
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
	_, err := lookTool("gh")
	return &gitCache{
		run:   runCmd,
		gh:    err == nil,
		sem:   make(chan struct{}, gitMaxProcs),
		repo:  map[string]*repoEntry{},
		sess:  map[string]*sessEntry{},
		pr:    map[string]*prEntry{},
		roots: map[string]*rootEntry{},
	}
}

// toplevel finds the checkout holding dir from the files under .git alone: running git for
// every edited file of every pane on every tick costs far more than the dashboard itself.
func (c *gitCache) toplevel(dir string, now time.Time) rootEntry {
	c.mu.Lock()
	e := c.roots[dir]
	c.mu.Unlock()
	if e != nil && now.Sub(e.at) < time.Minute {
		return *e
	}
	e = &rootEntry{at: now}
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			// Same spelling as git's own --show-toplevel, e.g. /private/tmp for /tmp.
			if resolved, err := filepath.EvalSymlinks(d); err == nil {
				d = resolved
			}
			gitdir, common := gitDirs(d)
			e.top, e.common, e.branch = d, common, headBranch(gitdir)
			break
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	c.mu.Lock()
	c.roots[dir] = e
	c.mu.Unlock()
	return *e
}

// gitDirs reads the git dir of the checkout at top and the common dir it shares: both are
// .git itself, or for a linked worktree its own dir and the main repository's .git.
func gitDirs(top string) (gitdir, common string) {
	dot := filepath.Join(top, ".git")
	b, err := os.ReadFile(dot)
	if err != nil {
		return dot, dot // a directory
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return "", ""
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(top, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	cd, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return gitdir, gitdir // a submodule: a repository of its own
	}
	common = strings.TrimSpace(string(cd))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitdir, common)
	}
	if resolved, err := filepath.EvalSymlinks(common); err == nil {
		return gitdir, resolved
	}
	return gitdir, filepath.Clean(common)
}

// headBranch reads the checked-out branch from HEAD, or a short hash when detached.
func headBranch(gitdir string) string {
	b, err := os.ReadFile(filepath.Join(gitdir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return ref
	}
	return head[:min(len(head), 7)]
}

// sessionRepos lists the checkouts holding the session's edited files, newest edit first,
// with how many of those files each holds; only Root, Common, Branch, Worktree and Files
// are set.
// Relative paths resolve against the pane path.
func (c *gitCache) sessionRepos(path string, files []string, now time.Time) []*GitInfo {
	var repos []*GitInfo
	for _, f := range slices.Backward(files) {
		if !filepath.IsAbs(f) {
			f = filepath.Join(path, f)
		}
		r := c.toplevel(filepath.Dir(f), now)
		if r.top == "" {
			continue
		}
		if i := slices.IndexFunc(repos, func(g *GitInfo) bool { return g.Root == r.top }); i >= 0 {
			repos[i].Files++
			continue
		}
		repos = append(repos, &GitInfo{Root: r.top, Common: r.common, Branch: r.branch, Worktree: r.common != filepath.Join(r.top, ".git"), Files: 1})
	}
	return repos
}

// repoState reads a repository's state and what the session changed in it, waiting on git.
func repoState(dir string, since time.Time) (*GitInfo, error) {
	c := newGitCache()
	g, _ := c.readRepo(dir, true)
	if g == nil {
		return nil, fmt.Errorf("no git repository at %s", shortPath(dir))
	}
	if !since.IsZero() {
		c.readSess(g.Root, since, forkRef(g)).apply(g)
	}
	return g, nil
}

func runCmd(dir, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && len(ee.Stderr) > 0 {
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
// in a repository or has not been looked at yet; since (zero without a session) scopes
// the session stats. quiet (an idle or finished agent) refreshes less often. It never
// waits on git or gh.
func (c *gitCache) info(path string, since, now time.Time, quiet bool) *GitInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweep(now)

	ttl := gitRepoTTL
	if quiet {
		ttl = gitQuietTTL
	}
	e := c.repo[path]
	if e == nil {
		e = &repoEntry{}
		c.repo[path] = e
	}
	e.used = now
	if !e.busy && (!e.fetched || now.Sub(e.at) >= ttl) {
		e.busy = true
		withBase := now.Sub(e.baseAt) >= max(gitSlowTTL, ttl)
		c.wg.Go(func() { c.refreshRepo(e, path, now, withBase) })
	}
	if e.info == nil {
		return nil
	}
	g := *e.info
	if !since.IsZero() {
		c.sessFor(g.Root, since, forkRef(&g), now, max(gitSlowTTL, ttl)).apply(&g)
	}
	if cfg.Git.PR && c.gh && !e.detached && !slices.Contains(defaultBranches, g.Branch) {
		g.PR = c.prFor(g.Root, g.Branch, now)
	}
	return &g
}

// sessFor is info's session half; c.mu is held.
func (c *gitCache) sessFor(root string, since time.Time, fork string, now time.Time, ttl time.Duration) sessStats {
	key := root + "\x00" + strconv.FormatInt(since.Unix(), 10)
	e := c.sess[key]
	if e == nil {
		e = &sessEntry{}
		c.sess[key] = e
	}
	e.used = now
	if !e.busy && (!e.fetched || now.Sub(e.at) >= ttl) {
		e.busy = true
		c.wg.Go(func() { c.refreshSess(e, root, since, fork, now) })
	}
	return e.stats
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
	for k, e := range c.sess {
		if !e.busy && now.Sub(e.used) > gitEvictIdle {
			delete(c.sess, k)
		}
	}
	for k, e := range c.pr {
		if !e.busy && now.Sub(e.used) > gitEvictIdle {
			delete(c.pr, k)
		}
	}
	for k, e := range c.roots {
		if now.Sub(e.at) > gitEvictIdle {
			delete(c.roots, k)
		}
	}
}

func (c *gitCache) refreshRepo(e *repoEntry, path string, now time.Time, withBase bool) {
	info, detached := c.readRepo(path, withBase)
	c.mu.Lock()
	if withBase {
		e.baseAt = now
	} else if info != nil && e.info != nil && info.Root == e.info.Root {
		info.Base, info.BaseBehind = e.info.Base, e.info.BaseBehind
	}
	e.info, e.detached = info, detached
	e.at, e.fetched, e.busy = now, true, false
	c.mu.Unlock()
}

// readRepo reads where path's checkout stands; the default branch and how far behind it
// HEAD is only withBase.
func (c *gitCache) readRepo(path string, withBase bool) (*GitInfo, bool) {
	out, err := c.exec(path, "git", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil || len(lines) != 3 {
		return nil, false
	}
	g := &GitInfo{Root: lines[0], Worktree: lines[1] != lines[2], Common: lines[2]}
	// No optional locks: never contend with the agent's own git commands for index.lock.
	out, err = c.exec(g.Root, "git", "--no-optional-locks", "status", "--porcelain=v2", "--branch", "-uno")
	if err != nil {
		return g, false
	}
	detached := parseStatus(string(out), g)
	if detached {
		if out, err := c.exec(g.Root, "git", "rev-parse", "--short", "HEAD"); err == nil {
			g.Branch = strings.TrimSpace(string(out))
		}
	}
	if !withBase {
		return g, detached
	}
	if out, err := c.exec(g.Root, "git", "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil {
		g.Base = strings.TrimSpace(string(out))
	}
	if _, name, ok := strings.Cut(g.Base, "/"); ok && name != g.Branch {
		if out, err := c.exec(g.Root, "git", "rev-list", "--count", "HEAD.."+g.Base); err == nil {
			g.BaseBehind, _ = strconv.Atoi(strings.TrimSpace(string(out)))
		}
	}
	return g, detached
}

// parseStatus fills branch, upstream, ahead/behind and dirty from `git status --porcelain=v2
// --branch`; it reports a detached HEAD.
func parseStatus(out string, g *GitInfo) (detached bool) {
	hasAB := false
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\n")
		rest, header := strings.CutPrefix(line, "# ")
		if !header {
			if line != "" {
				g.Dirty++
			}
			continue
		}
		key, val, _ := strings.Cut(rest, " ")
		switch key {
		case "branch.head":
			if val == "(detached)" {
				detached = true
			} else {
				g.Branch = val
			}
		case "branch.upstream":
			g.Upstream = val
		case "branch.ab": // "+1 -2"
			hasAB = true
			a, b, _ := strings.Cut(val, " ")
			g.Ahead, _ = strconv.Atoi(strings.TrimPrefix(a, "+"))
			g.Behind, _ = strconv.Atoi(strings.TrimPrefix(b, "-"))
		}
	}
	// A configured upstream without counts is gone on the remote: nothing is pushed there.
	if !hasAB {
		g.Upstream = ""
	}
	return detached
}

// forkRef is the default branch a feature branch left from, "" on the default branch
// itself, where the session's own pushed commits are part of it.
func forkRef(g *GitInfo) string {
	if _, name, ok := strings.Cut(g.Base, "/"); !ok || name == g.Branch {
		return ""
	}
	return g.Base
}

func (c *gitCache) refreshSess(e *sessEntry, root string, since time.Time, fork string, now time.Time) {
	st := c.readSess(root, since, fork)
	c.mu.Lock()
	e.stats = st
	e.at, e.fetched, e.busy = now, true, false
	c.mu.Unlock()
}

// readSess compares HEAD and the work tree with the last commit before the session started,
// or with where the branch leaves fork when it was rebased onto or merged fork since.
func (c *gitCache) readSess(root string, since time.Time, fork string) sessStats {
	var st sessStats
	out, err := c.exec(root, "git", "rev-list", "-1", "--before="+since.UTC().Format(time.RFC3339), "HEAD")
	if st.base = strings.TrimSpace(string(out)); err != nil || st.base == "" {
		return sessStats{}
	}
	if fork != "" {
		out, err := c.exec(root, "git", "merge-base", "HEAD", fork)
		mb := strings.TrimSpace(string(out))
		if err == nil && mb != "" && mb != st.base {
			if _, err := c.exec(root, "git", "merge-base", "--is-ancestor", st.base, mb); err == nil {
				st.base = mb
			}
		}
	}
	if out, err := c.exec(root, "git", "rev-list", "--count", st.base+"..HEAD"); err == nil {
		st.commits, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	if out, err := c.exec(root, "git", "--no-optional-locks", "diff", "--shortstat", st.base); err == nil {
		st.added, st.deleted = parseShortstat(string(out))
	}
	return st
}

// parseShortstat reads " 3 files changed, 10 insertions(+), 2 deletions(-)".
func parseShortstat(s string) (added, deleted int) {
	for part := range strings.SplitSeq(s, ",") {
		f := strings.Fields(part)
		if len(f) < 2 {
			continue
		}
		n, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		switch {
		case strings.HasPrefix(f[1], "insertion"):
			added = n
		case strings.HasPrefix(f[1], "deletion"):
			deleted = n
		}
	}
	return added, deleted
}

func (c *gitCache) refreshPR(e *prEntry, root, branch string, now time.Time) {
	out, err := c.exec(root, "gh", "pr", "view", branch, "--json", "number,state,reviewDecision,statusCheckRollup,url,comments,reviews")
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
	Name       string `json:"name"`       // CheckRun
	Context    string `json:"context"`    // StatusContext
	Status     string `json:"status"`     // CheckRun: QUEUED, IN_PROGRESS, COMPLETED, ...
	Conclusion string `json:"conclusion"` // CheckRun, once COMPLETED
	State      string `json:"state"`      // StatusContext: SUCCESS, FAILURE, ERROR, PENDING, EXPECTED
}

// failed is a completed check that did not pass.
func (ch ghCheck) failed() bool {
	switch ch.Conclusion {
	case "FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return true
	}
	return ch.Conclusion == "" && (ch.State == "FAILURE" || ch.State == "ERROR")
}

func parsePR(b []byte) (*PRInfo, error) {
	var v struct {
		Number            int       `json:"number"`
		State             string    `json:"state"`
		ReviewDecision    string    `json:"reviewDecision"`
		StatusCheckRollup []ghCheck `json:"statusCheckRollup"`
		URL               string    `json:"url"`
		Comments          []struct {
			CreatedAt time.Time `json:"createdAt"`
		} `json:"comments"`
		Reviews []struct {
			SubmittedAt time.Time `json:"submittedAt"`
		} `json:"reviews"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	if v.Number == 0 {
		return nil, errors.New("gh: no pr number")
	}
	pr := &PRInfo{Number: v.Number, State: v.State, Review: v.ReviewDecision, URL: v.URL, Checks: rollup(v.StatusCheckRollup)}
	for _, ch := range v.StatusCheckRollup {
		if name := firstNonEmpty(ch.Name, ch.Context); ch.failed() && !slices.Contains(pr.Failing, name) {
			pr.Failing = append(pr.Failing, name)
		}
	}
	pr.Comments = len(v.Comments) + len(v.Reviews)
	for _, c := range v.Comments {
		if c.CreatedAt.After(pr.CommentAt) {
			pr.CommentAt = c.CreatedAt
		}
	}
	for _, r := range v.Reviews {
		if r.SubmittedAt.After(pr.CommentAt) {
			pr.CommentAt = r.SubmittedAt
		}
	}
	return pr, nil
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
