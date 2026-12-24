package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRollup(t *testing.T) {
	run := func(status, concl string) ghCheck { return ghCheck{Status: status, Conclusion: concl} }
	ctx := func(state string) ghCheck { return ghCheck{State: state} }
	cases := []struct {
		name   string
		checks []ghCheck
		want   string
	}{
		{"none", nil, ""},
		{"all success", []ghCheck{run("COMPLETED", "SUCCESS"), ctx("SUCCESS")}, "pass"},
		{"neutral and skipped pass", []ghCheck{run("COMPLETED", "NEUTRAL"), run("COMPLETED", "SKIPPED")}, "pass"},
		{"one failure", []ghCheck{run("COMPLETED", "SUCCESS"), run("COMPLETED", "FAILURE")}, "fail"},
		{"cancelled", []ghCheck{run("COMPLETED", "CANCELLED")}, "fail"},
		{"timed out", []ghCheck{run("COMPLETED", "TIMED_OUT")}, "fail"},
		{"status error", []ghCheck{ctx("ERROR")}, "fail"},
		{"status failure", []ghCheck{ctx("FAILURE")}, "fail"},
		{"queued", []ghCheck{run("COMPLETED", "SUCCESS"), run("QUEUED", "")}, "pending"},
		{"in progress", []ghCheck{run("IN_PROGRESS", "")}, "pending"},
		{"status pending", []ghCheck{ctx("PENDING"), ctx("SUCCESS")}, "pending"},
		{"failure beats pending", []ghCheck{run("IN_PROGRESS", ""), run("COMPLETED", "FAILURE")}, "fail"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rollup(tc.checks); got != tc.want {
				t.Errorf("rollup = %q, want %q", got, tc.want)
			}
		})
	}
}

const ghJSON = `{"number":42,"reviewDecision":"CHANGES_REQUESTED","state":"OPEN",` +
	`"statusCheckRollup":[` +
	`{"__typename":"CheckRun","completedAt":"2026-01-02T03:04:05Z","conclusion":"SUCCESS","detailsUrl":"https://example.com/1","name":"build","startedAt":"2026-01-02T03:00:00Z","status":"COMPLETED","workflowName":"ci"},` +
	`{"__typename":"CheckRun","completedAt":"0001-01-01T00:00:00Z","conclusion":"","detailsUrl":"https://example.com/2","name":"lint","startedAt":"2026-01-02T03:00:00Z","status":"IN_PROGRESS","workflowName":"ci"},` +
	`{"__typename":"StatusContext","context":"deploy/preview","startedAt":"2026-01-02T03:00:00Z","state":"SUCCESS","targetUrl":"https://example.com/3"}` +
	`],"url":"https://github.com/example/widgets/pull/42"}`

func TestParsePR(t *testing.T) {
	pr, err := parsePR([]byte(ghJSON))
	if err != nil {
		t.Fatal(err)
	}
	want := PRInfo{Number: 42, State: "OPEN", Checks: "pending", Review: "CHANGES_REQUESTED", URL: "https://github.com/example/widgets/pull/42"}
	if !reflect.DeepEqual(*pr, want) {
		t.Errorf("parsePR = %+v, want %+v", *pr, want)
	}
	if _, err := parsePR([]byte(`not json`)); err == nil {
		t.Error("parsePR accepted garbage")
	}
}

// fakeRepo answers git like a checkout of branch at /repo, and gh with ghOut/ghErr.
type fakeRepo struct {
	branch string // "" means detached HEAD
	ghOut  string
	ghErr  error
	mu     sync.Mutex
	calls  []string
}

func (f *fakeRepo) run(_, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.mu.Lock()
	f.calls = append(f.calls, cmd)
	f.mu.Unlock()
	switch {
	case strings.HasPrefix(cmd, "git rev-parse --path-format"):
		return []byte("/repo\n/repo/.git\n/repo/.git\n"), nil
	case strings.HasPrefix(cmd, "git symbolic-ref"): // no origin/HEAD
		return nil, errors.New("exit status 1")
	case strings.HasPrefix(cmd, "git rev-parse --short"):
		return []byte("abc1234\n"), nil
	case strings.Contains(cmd, " status "):
		head := f.branch
		if head == "" {
			head = "(detached)"
		}
		return []byte("# branch.oid abc1234def\n# branch.head " + head + "\n" +
			"1 .M N... 100644 100644 100644 1111111 1111111 a.go\n" +
			"1 M. N... 100644 100644 100644 2222222 3333333 b.go\n"), nil
	case name == "gh":
		return []byte(f.ghOut), f.ghErr
	}
	return nil, errors.New("unexpected " + cmd)
}

func (f *fakeRepo) ghCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "gh ") {
			n++
		}
	}
	return n
}

func testCache(run runFunc) *gitCache {
	c := newGitCache()
	c.run, c.gh = run, true
	return c
}

// settle asks twice with the refreshes in between, so the second answer includes the PR.
func settle(c *gitCache, path string, now time.Time) *GitInfo {
	return settleSince(c, path, time.Time{}, now)
}

func settleSince(c *gitCache, path string, since, now time.Time) *GitInfo {
	c.info(path, since, now, false)
	c.wg.Wait()
	c.info(path, since, now, false)
	c.wg.Wait()
	return c.info(path, since, now, false)
}

func TestGitCachePR(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })
	noPR := errors.New(`gh: exit status 1: no pull requests found for branch "feature/x"`)
	cases := []struct {
		name     string
		branch   string
		prOff    bool
		noGH     bool
		ghOut    string
		ghErr    error
		wantPR   int
		wantCall bool
	}{
		{name: "feature branch", branch: "feature/x", ghOut: ghJSON, wantPR: 42, wantCall: true},
		{name: "no pull request", branch: "feature/x", ghErr: noPR, wantCall: true},
		{name: "main skipped", branch: "main", ghOut: ghJSON},
		{name: "master skipped", branch: "master", ghOut: ghJSON},
		{name: "trunk skipped", branch: "trunk", ghOut: ghJSON},
		{name: "develop skipped", branch: "develop", ghOut: ghJSON},
		{name: "detached skipped", branch: "", ghOut: ghJSON},
		{name: "pr disabled", branch: "feature/x", prOff: true, ghOut: ghJSON},
		{name: "gh missing", branch: "feature/x", noGH: true, ghOut: ghJSON},
	}
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg = defaultConfig()
			cfg.Git.PR = !tc.prOff
			f := &fakeRepo{branch: tc.branch, ghOut: tc.ghOut, ghErr: tc.ghErr}
			c := testCache(f.run)
			c.gh = !tc.noGH
			g := settle(c, "/repo/sub", now)
			if g == nil {
				t.Fatal("info = nil")
			}
			wantBranch := tc.branch
			if wantBranch == "" {
				wantBranch = "abc1234"
			}
			if g.Root != "/repo" || g.Branch != wantBranch || g.Dirty != 2 || g.Worktree {
				t.Errorf("info = %+v", *g)
			}
			gotPR := 0
			if g.PR != nil {
				gotPR = g.PR.Number
			}
			if gotPR != tc.wantPR {
				t.Errorf("PR = %d, want %d", gotPR, tc.wantPR)
			}
			if got := f.ghCalls() > 0; got != tc.wantCall {
				t.Errorf("gh called = %v, want %v (calls %q)", got, tc.wantCall, f.calls)
			}
		})
	}
}

func TestGitCachePRRefresh(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })
	cfg = defaultConfig()
	cfg.Git.PRRefresh.Duration = 2 * time.Minute
	f := &fakeRepo{branch: "feature/x", ghOut: ghJSON}
	c := testCache(f.run)
	now := time.Unix(1_800_000_000, 0)
	settle(c, "/repo", now)
	settle(c, "/repo", now.Add(time.Minute))
	if n := f.ghCalls(); n != 1 {
		t.Errorf("gh calls within refresh = %d, want 1", n)
	}
	f.ghErr = errors.New("gh: exit status 1: error connecting to api.github.com")
	g := settle(c, "/repo", now.Add(3*time.Minute))
	if n := f.ghCalls(); n != 2 {
		t.Errorf("gh calls after refresh = %d, want 2", n)
	}
	if g.PR == nil || g.PR.Number != 42 {
		t.Errorf("transient gh error dropped the PR: %+v", g.PR)
	}
}

func TestGitCacheNonBlocking(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })
	cfg = defaultConfig()
	cfg.Git.PR = false
	release := make(chan struct{})
	var calls atomic.Int32
	f := &fakeRepo{branch: "feature/x"}
	slow := func(dir, name string, args ...string) ([]byte, error) {
		calls.Add(1)
		<-release
		return f.run(dir, name, args...)
	}
	c := testCache(slow)
	now := time.Unix(1_800_000_000, 0)
	start := time.Now()
	for range 3 {
		if g := c.info("/repo", time.Time{}, now.Add(time.Second), false); g != nil {
			t.Fatalf("info before the first refresh = %+v, want nil", *g)
		}
	}
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("info blocked for %v", d)
	}
	close(release)
	c.wg.Wait()
	if n := calls.Load(); n != 3 {
		t.Errorf("runner calls = %d, want 3 (one refresh, single-flight)", n)
	}
	if g := c.info("/repo", time.Time{}, now.Add(5*time.Second), false); g == nil || g.Branch != "feature/x" {
		t.Errorf("info after refresh = %+v", g)
	}
	c.wg.Wait()
	if n := calls.Load(); n != 3 {
		t.Errorf("fresh entry refreshed again: %d calls", n)
	}
	c.info("/repo", time.Time{}, now.Add(12*time.Second), true)
	c.wg.Wait()
	if n := calls.Load(); n != 3 {
		t.Errorf("a quiet pane refreshed before a minute: %d calls", n)
	}
	c.info("/repo", time.Time{}, now.Add(12*time.Second), false)
	c.wg.Wait()
	if n := calls.Load(); n != 5 {
		t.Errorf("stale entry not refreshed without the base: %d calls, want 5", n)
	}
	c.info("/repo", time.Time{}, now.Add(31*time.Second), false)
	c.wg.Wait()
	if n := calls.Load(); n != 8 {
		t.Errorf("base not reread after %v: %d calls, want 8", gitSlowTTL, n)
	}
}

func TestGitCacheConcurrencyBound(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })
	cfg = defaultConfig()
	cfg.Git.PR = false
	var active, peak atomic.Int32
	f := &fakeRepo{branch: "feature/x"}
	c := testCache(func(dir, name string, args ...string) ([]byte, error) {
		n := active.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); {
			p = peak.Load()
		}
		time.Sleep(5 * time.Millisecond)
		active.Add(-1)
		return f.run(dir, name, args...)
	})
	now := time.Unix(1_800_000_000, 0)
	for i := range 20 {
		c.info(filepath.Join("/repo", string(rune('a'+i))), time.Time{}, now, false)
	}
	c.wg.Wait()
	if p := peak.Load(); p > gitMaxProcs || p < 2 {
		t.Errorf("peak concurrent processes = %d, want 2..%d", p, gitMaxProcs)
	}
}

func TestGitCacheEvict(t *testing.T) {
	f := &fakeRepo{branch: "feature/x"}
	c := testCache(f.run)
	now := time.Unix(1_800_000_000, 0)
	c.info("/old", time.Time{}, now, false)
	c.wg.Wait()
	c.info("/new", time.Time{}, now.Add(5*time.Minute), false)
	c.wg.Wait()
	c.info("/new", time.Time{}, now.Add(11*time.Minute), false)
	c.wg.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.repo["/old"]; ok {
		t.Error("/old not evicted after 10 idle minutes")
	}
	if _, ok := c.repo["/new"]; !ok {
		t.Error("/new evicted while in use")
	}
}

// gitEnv isolates git from the user's config and returns a real-path temp dir and helpers.
func gitEnv(t *testing.T) (tmp string, git func(dir string, args ...string) string, write func(path, s string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	saved := cfg
	t.Cleanup(func() { cfg = saved })
	cfg = defaultConfig()
	cfg.Git.PR = false
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "test@example.com")
	}
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git = func(dir string, args ...string) string {
		t.Helper()
		out, err := runCmd(dir, "git", args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	write = func(path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return tmp, git, write
}

func TestGitCacheRealGit(t *testing.T) {
	tmp, git, write := gitEnv(t)
	top := filepath.Join(tmp, "main")
	if err := os.MkdirAll(filepath.Join(top, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(top, "init", "-q", "-b", "feature")
	write(filepath.Join(top, "a.txt"), "a\n")
	write(filepath.Join(top, "sub", "b.txt"), "b\n")
	git(top, "add", ".")
	git(top, "commit", "-q", "-m", "init")
	write(filepath.Join(top, "a.txt"), "changed\n")
	write(filepath.Join(top, "sub", "b.txt"), "changed\n")
	write(filepath.Join(top, "untracked.txt"), "ignored\n")

	wt := filepath.Join(tmp, "wt")
	git(top, "worktree", "add", "-q", "-b", "other", wt)

	det := filepath.Join(tmp, "det")
	git(top, "worktree", "add", "-q", "--detach", det)
	sha := git(det, "rev-parse", "--short", "HEAD")

	plain := filepath.Join(tmp, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	common := filepath.Join(top, ".git")

	cases := []struct {
		name string
		path string
		want *GitInfo
	}{
		{"checkout subdir, dirty", filepath.Join(top, "sub"), &GitInfo{Root: top, Common: common, Branch: "feature", Dirty: 2}},
		{"linked worktree", wt, &GitInfo{Root: wt, Common: common, Branch: "other", Worktree: true}},
		{"detached head", det, &GitInfo{Root: det, Common: common, Branch: sha, Worktree: true}},
		{"not a repo", plain, nil},
	}
	c := newGitCache()
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c.info(tc.path, time.Time{}, now, false)
			c.wg.Wait()
			got := c.info(tc.path, time.Time{}, now, false)
			switch {
			case tc.want == nil && got != nil:
				t.Errorf("info = %+v, want nil", *got)
			case tc.want != nil && got == nil:
				t.Errorf("info = nil, want %+v", *tc.want)
			case tc.want != nil && *got != *tc.want:
				t.Errorf("info = %+v, want %+v", *got, *tc.want)
			}
		})
	}
}

func TestGitUpstreamBaseSession(t *testing.T) {
	tmp, git, write := gitEnv(t)
	at := func(ts string) {
		t.Setenv("GIT_AUTHOR_DATE", ts)
		t.Setenv("GIT_COMMITTER_DATE", ts)
	}
	up := filepath.Join(tmp, "up")
	at("2026-12-23T08:00:00Z")
	git(tmp, "init", "-q", "-b", "main", up)
	write(filepath.Join(up, "a.txt"), "a\n")
	git(up, "add", ".")
	git(up, "commit", "-q", "-m", "first")
	first := git(up, "rev-parse", "HEAD")

	cl := filepath.Join(tmp, "clone")
	git(tmp, "clone", "-q", up, cl)
	at("2026-12-23T08:30:00Z")
	write(filepath.Join(up, "c.txt"), "c\n")
	git(up, "add", ".")
	git(up, "commit", "-q", "-m", "upstream moves on")
	git(cl, "fetch", "-q")

	// The session starts at 09:00: one commit and an uncommitted edit after that.
	git(cl, "checkout", "-q", "-b", "feature", "--track", "origin/main")
	git(cl, "reset", "-q", "--hard", first)
	at("2026-12-23T10:00:00Z")
	write(filepath.Join(cl, "b.txt"), "1\n2\n")
	git(cl, "add", ".")
	git(cl, "commit", "-q", "-m", "session work")
	write(filepath.Join(cl, "a.txt"), "x\n")
	onMain := filepath.Join(tmp, "on-main")
	git(cl, "worktree", "add", "-q", onMain, "main")

	since := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	now := time.Unix(1_800_000_000, 0)
	c := newGitCache()
	g := settleSince(c, cl, since, now)
	want := GitInfo{Root: cl, Common: filepath.Join(cl, ".git"), Branch: "feature", Dirty: 1,
		Upstream: "origin/main", Ahead: 1, Behind: 1, Base: "origin/main", BaseBehind: 1,
		SessionBase: first, Commits: 1, Added: 3, Deleted: 1}
	if g == nil || *g != want {
		t.Fatalf("feature branch:\n got %+v\nwant %+v", g, want)
	}
	if !g.Unsaved() {
		t.Error("ahead of upstream with a dirty file should be unsaved")
	}

	// On the base branch itself only the upstream counts apply; no session, no session stats.
	g = settleSince(c, onMain, time.Time{}, now)
	want = GitInfo{Root: onMain, Common: filepath.Join(cl, ".git"), Branch: "main", Worktree: true,
		Upstream: "origin/main", Behind: 1, Base: "origin/main"}
	if g == nil || *g != want {
		t.Fatalf("base branch:\n got %+v\nwant %+v", g, want)
	}
	if g.Unsaved() {
		t.Error("a clean branch behind its upstream is not unsaved")
	}

	// A session that started before any commit has no base to compare with.
	if g = settleSince(c, cl, time.Date(2026, 12, 23, 7, 0, 0, 0, time.UTC), now); g.SessionBase != "" || g.Commits != 0 {
		t.Errorf("session before history: %+v", g)
	}
}

func TestParseStatus(t *testing.T) {
	cases := []struct {
		name     string
		out      string
		want     GitInfo
		detached bool
	}{
		{"tracking", "# branch.oid 1a2b\n# branch.head feat\n# branch.upstream origin/feat\n# branch.ab +2 -5\n1 .M N... 100644 100644 100644 1 1 x.go\n",
			GitInfo{Branch: "feat", Upstream: "origin/feat", Ahead: 2, Behind: 5, Dirty: 1}, false},
		{"upstream gone", "# branch.oid 1a2b\n# branch.head feat\n# branch.upstream origin/feat\n",
			GitInfo{Branch: "feat"}, false},
		{"no upstream", "# branch.oid (initial)\n# branch.head main\n", GitInfo{Branch: "main"}, false},
		{"detached", "# branch.oid 1a2b\n# branch.head (detached)\n2 R. N... 100644 100644 100644 1 1 R100 new.go\told.go\n",
			GitInfo{Dirty: 1}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var g GitInfo
			if d := parseStatus(tc.out, &g); g != tc.want || d != tc.detached {
				t.Errorf("parseStatus = %+v detached=%v, want %+v detached=%v", g, d, tc.want, tc.detached)
			}
		})
	}
}

func TestParseShortstat(t *testing.T) {
	for in, want := range map[string][2]int{
		" 3 files changed, 10 insertions(+), 2 deletions(-)\n": {10, 2},
		" 1 file changed, 1 insertion(+)\n":                    {1, 0},
		" 1 file changed, 4 deletions(-)\n":                    {0, 4},
		"":                                                     {0, 0},
	} {
		if a, d := parseShortstat(in); a != want[0] || d != want[1] {
			t.Errorf("parseShortstat(%q) = %d, %d, want %v", in, a, d, want)
		}
	}
}

const ghFailJSON = `{"number":7,"reviewDecision":"","state":"OPEN",` +
	`"statusCheckRollup":[` +
	`{"__typename":"CheckRun","conclusion":"FAILURE","name":"test","status":"COMPLETED","workflowName":"ci"},` +
	`{"__typename":"CheckRun","conclusion":"FAILURE","name":"test","status":"COMPLETED","workflowName":"nightly"},` +
	`{"__typename":"CheckRun","conclusion":"SUCCESS","name":"build","status":"COMPLETED","workflowName":"ci"},` +
	`{"__typename":"CheckRun","conclusion":"TIMED_OUT","name":"e2e","status":"COMPLETED","workflowName":"ci"},` +
	`{"__typename":"CheckRun","conclusion":"","name":"lint","status":"IN_PROGRESS","workflowName":"ci"},` +
	`{"__typename":"StatusContext","context":"ci/legacy","state":"ERROR","targetUrl":"https://example.com/4"},` +
	`{"__typename":"StatusContext","context":"deploy/preview","state":"SUCCESS","targetUrl":"https://example.com/5"}` +
	`],"url":"https://github.com/example/widgets/pull/7",` +
	`"comments":[` +
	`{"id":"IC_1","author":{"login":"alice"},"authorAssociation":"MEMBER","body":"looks off","createdAt":"2026-12-20T10:00:00Z","includesCreatedEdit":false,"isMinimized":false,"minimizedReason":"","reactionGroups":[],"url":"https://github.com/example/widgets/pull/7#issuecomment-1"},` +
	`{"id":"IC_2","author":{"login":"bob"},"authorAssociation":"MEMBER","body":"agreed","createdAt":"2026-12-21T09:30:00Z","includesCreatedEdit":false,"isMinimized":false,"minimizedReason":"","reactionGroups":[],"url":"https://github.com/example/widgets/pull/7#issuecomment-2"}` +
	`],"reviews":[` +
	`{"id":"PRR_1","author":{"login":"carol"},"authorAssociation":"MEMBER","body":"","submittedAt":"2026-12-22T15:45:00Z","includesCreatedEdit":false,"reactionGroups":[],"state":"COMMENTED","commit":{"oid":"0123abcd"}}` +
	`]}`

func TestParsePRFailingAndComments(t *testing.T) {
	pr, err := parsePR([]byte(ghFailJSON))
	if err != nil {
		t.Fatal(err)
	}
	want := PRInfo{Number: 7, State: "OPEN", Checks: "fail", URL: "https://github.com/example/widgets/pull/7",
		Failing: []string{"test", "e2e", "ci/legacy"}, Comments: 3, CommentAt: time.Date(2026, 12, 22, 15, 45, 0, 0, time.UTC)}
	if !reflect.DeepEqual(*pr, want) {
		t.Errorf("parsePR =\n %+v, want\n %+v", *pr, want)
	}
}

func TestSetOverlaps(t *testing.T) {
	tmp, git, write := gitEnv(t)
	top := filepath.Join(tmp, "app")
	git(tmp, "init", "-q", "-b", "main", top)
	write(filepath.Join(top, "a.go"), "package a\n")
	git(top, "add", ".")
	git(top, "commit", "-q", "-m", "init")
	wt := filepath.Join(tmp, "app-feature")
	git(top, "worktree", "add", "-q", "-b", "feature", wt)
	other := filepath.Join(tmp, "lib")
	git(tmp, "init", "-q", "-b", "main", other)
	if err := os.MkdirAll(filepath.Join(top, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	c := newGitCache()
	now := time.Unix(1_800_000_000, 0)
	pane := func(target, path string, files ...string) Pane {
		return Pane{Target: target, Path: path, Agent: "claude", Sess: &Session{Files: files}, Git: settle(c, path, now), Repos: c.sessionRepos(path, files, now)}
	}
	panes := []Pane{
		pane("w:1.0", filepath.Join(top, "sub"), "x.go", filepath.Join(top, "a.go"), "/etc/hosts"),
		pane("w:2.0", wt, "a.go", "sub/x.go", "b.go"),
		pane("w:3.0", other, "a.go"),
		pane("w:4.0", top, "c.go"),
		// Started outside any checkout, working in a worktree below it.
		pane("w:5.0", tmp, "notes.md", "app-feature/b.go", "lib/README"),
	}
	setOverlaps(panes)
	shared := []string{"a.go", "sub/x.go"}
	if want := []Overlap{{Target: "w:2.0", Files: shared}}; !reflect.DeepEqual(panes[0].Overlap, want) {
		t.Errorf("main checkout overlap = %+v, want %+v", panes[0].Overlap, want)
	}
	if want := []Overlap{{Target: "w:1.0", Files: shared}, {Target: "w:5.0", Files: []string{"b.go"}}}; !reflect.DeepEqual(panes[1].Overlap, want) {
		t.Errorf("worktree overlap = %+v, want %+v", panes[1].Overlap, want)
	}
	if want := []Overlap{{Target: "w:2.0", Files: []string{"b.go"}}}; !reflect.DeepEqual(panes[4].Overlap, want) {
		t.Errorf("outside pane overlap = %+v, want %+v", panes[4].Overlap, want)
	}
	if panes[2].Overlap != nil || panes[3].Overlap != nil {
		t.Errorf("unrelated panes overlap: %+v / %+v", panes[2].Overlap, panes[3].Overlap)
	}
}

// TestSessionRepos: edits resolve to their checkouts, newest edit first, skipping paths
// outside any repository; the pane path does not need to be in one, and no git runs.
func TestSessionRepos(t *testing.T) {
	tmp, git, _ := gitEnv(t)
	top := filepath.Join(tmp, "app")
	git(tmp, "init", "-q", "-b", "main", top)
	git(top, "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(tmp, "wt", "feature")
	git(top, "worktree", "add", "-q", "-b", "feature", wt)

	c := newGitCache()
	ran := false
	c.run = func(string, string, ...string) ([]byte, error) { ran = true; return nil, errors.New("no git") }
	now := time.Unix(1_800_000_000, 0)
	files := []string{"wt/feature/a.go", filepath.Join(top, "deleted/dir/x.go"), "/etc/hosts", "notes.md", "wt/feature/b.go"}
	repos := c.sessionRepos(tmp, files, now)
	if ran || len(repos) != 2 {
		t.Fatalf("repos = %d (git ran: %v), want 2 without git", len(repos), ran)
	}
	if repos[0].Root != wt || repos[0].Files != 2 || !repos[0].Worktree || repos[0].Branch != "feature" {
		t.Errorf("newest = %+v, want the worktree with 2 files", *repos[0])
	}
	if repos[1].Root != top || repos[1].Files != 1 || repos[1].Worktree || repos[1].Branch != "main" {
		t.Errorf("second = %+v, want the main checkout with 1 file", *repos[1])
	}
	// The common dir must match git's, or worktrees of one repository would not be grouped.
	if want := settle(newGitCache(), wt, now).Common; repos[0].Common != want || repos[1].Common != want {
		t.Errorf("common = %q / %q, want %q", repos[0].Common, repos[1].Common, want)
	}
}

// TestSessRebased: a branch rebased onto the default branch during the session counts
// only its own commits, not the default branch's that came with the rebase.
func TestSessRebased(t *testing.T) {
	tmp, git, write := gitEnv(t)
	t0 := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	commit := func(dir, file string, at time.Time) {
		t.Setenv("GIT_AUTHOR_DATE", at.Format(time.RFC3339))
		t.Setenv("GIT_COMMITTER_DATE", at.Format(time.RFC3339))
		write(filepath.Join(dir, file), file+"\n")
		git(dir, "add", ".")
		git(dir, "commit", "-q", "-m", file)
	}
	up := filepath.Join(tmp, "up")
	git(tmp, "init", "-q", "-b", "main", up)
	commit(up, "c1", t0)
	w := filepath.Join(tmp, "w")
	git(tmp, "clone", "-q", up, w)
	git(w, "switch", "-q", "-c", "feature")
	since := t0.Add(time.Hour)
	commit(w, "f1", t0.Add(2*time.Hour))
	commit(up, "c2", t0.Add(3*time.Hour))
	git(w, "fetch", "-q")
	t.Setenv("GIT_COMMITTER_DATE", t0.Add(4*time.Hour).Format(time.RFC3339))
	git(w, "rebase", "-q", "origin/main")

	g := settle(newGitCache(), w, t0)
	if fork := forkRef(g); fork != "origin/main" {
		t.Fatalf("forkRef = %q, want origin/main (base %q, branch %q)", fork, g.Base, g.Branch)
	}
	c := newGitCache()
	if st := c.readSess(w, since, ""); st.commits != 2 {
		t.Errorf("without the fork: %d commits, want 2 (c2 and f1)", st.commits)
	}
	st := c.readSess(w, since, "origin/main")
	if st.commits != 1 || st.base != git(w, "rev-parse", "origin/main") {
		t.Errorf("rebased: %d commits from %s, want 1 from origin/main", st.commits, st.base)
	}
	if forkRef(&GitInfo{Base: "origin/main", Branch: "main"}) != "" {
		t.Error("on the default branch its own pushed commits must stay in the session")
	}
}

func TestClassifyUnpushed(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	goal := now.Add(-20 * time.Minute)
	done := func(g *GitInfo) Pane {
		return Pane{Agent: "omp", TitleState: "idle", Git: g, Sess: &Session{
			GoalAt: goal, LastTextAt: goal.Add(time.Minute), LastEvent: now.Add(-time.Minute), LastText: "DONE: shipped"}}
	}
	turn := func(g *GitInfo) Pane {
		return Pane{Agent: "omp", TitleState: "idle", Git: g, Sess: &Session{
			GoalAt: goal, LastTextAt: goal.Add(time.Minute), LastEvent: now.Add(-time.Minute), LastText: "all set"}}
	}
	working := Pane{Agent: "omp", TitleState: "working", Git: &GitInfo{Dirty: 2}, Sess: &Session{LastEvent: now}}
	cases := []struct {
		name, mode string
		pane       Pane
		want       Status
		reason     string
	}{
		{"needs-you dirty", "needs-you", done(&GitInfo{Dirty: 3}), StNeed, "finished, 3 files uncommitted"},
		{"needs-you ahead", "needs-you", turn(&GitInfo{Upstream: "origin/x", Ahead: 2}), StNeed, "finished, 2 commits not pushed"},
		{"needs-you no upstream", "needs-you", done(&GitInfo{Commits: 1, Dirty: 1}), StNeed, "finished, 1 file uncommitted, 1 commit not pushed"},
		{"needs-you clean", "needs-you", done(&GitInfo{Upstream: "origin/x", Commits: 4}), StDone, "shipped"},
		{"needs-you no repo", "needs-you", done(nil), StDone, "shipped"},
		{"needs-you working", "needs-you", working, StWorking, "thinking"},
		{"mark leaves status", "mark", done(&GitInfo{Dirty: 3}), StDone, "shipped"},
		{"off leaves status", "off", turn(&GitInfo{Ahead: 1, Upstream: "origin/x"}), StTurn, "your turn"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg = defaultConfig()
			cfg.Git.Unpushed = tc.mode
			if got, reason := classify(&tc.pane, now); got != tc.want || reason != tc.reason {
				t.Errorf("classify = %s %q, want %s %q", got, reason, tc.want, tc.reason)
			}
		})
	}
}
