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

func (f *fakeRepo) run(dir, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.mu.Lock()
	f.calls = append(f.calls, cmd)
	f.mu.Unlock()
	switch {
	case strings.HasPrefix(cmd, "git rev-parse --path-format"):
		return []byte("/repo\n/repo/.git\n/repo/.git\n"), nil
	case strings.HasPrefix(cmd, "git symbolic-ref"):
		if f.branch == "" {
			return nil, errors.New("exit status 1")
		}
		return []byte(f.branch + "\n"), nil
	case strings.HasPrefix(cmd, "git rev-parse --short"):
		return []byte("abc1234\n"), nil
	case strings.Contains(cmd, " status "):
		return []byte(" M a.go\nM  b.go\n"), nil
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
	c.info(path, now)
	c.wg.Wait()
	c.info(path, now)
	c.wg.Wait()
	return c.info(path, now)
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
		if g := c.info("/repo", now.Add(time.Second)); g != nil {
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
	if g := c.info("/repo", now.Add(5*time.Second)); g == nil || g.Branch != "feature/x" {
		t.Errorf("info after refresh = %+v", g)
	}
	c.wg.Wait()
	if n := calls.Load(); n != 3 {
		t.Errorf("fresh entry refreshed again: %d calls", n)
	}
	c.info("/repo", now.Add(12*time.Second))
	c.wg.Wait()
	if n := calls.Load(); n != 6 {
		t.Errorf("stale entry not refreshed: %d calls, want 6", n)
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
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		active.Add(-1)
		return f.run(dir, name, args...)
	})
	now := time.Unix(1_800_000_000, 0)
	for i := range 20 {
		c.info(filepath.Join("/repo", string(rune('a'+i))), now)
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
	c.info("/old", now)
	c.wg.Wait()
	c.info("/new", now.Add(5*time.Minute))
	c.wg.Wait()
	c.info("/new", now.Add(11*time.Minute))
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

func TestGitCacheRealGit(t *testing.T) {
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
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := runCmd(dir, "git", args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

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

	cases := []struct {
		name string
		path string
		want *GitInfo
	}{
		{"checkout subdir, dirty", filepath.Join(top, "sub"), &GitInfo{Root: top, Branch: "feature", Dirty: 2}},
		{"linked worktree", wt, &GitInfo{Root: wt, Branch: "other", Worktree: true}},
		{"detached head", det, &GitInfo{Root: det, Branch: sha, Worktree: true}},
		{"not a repo", plain, nil},
	}
	c := newGitCache()
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c.info(tc.path, now)
			c.wg.Wait()
			got := c.info(tc.path, now)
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
