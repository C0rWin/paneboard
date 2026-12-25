package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// demoBackend drives the dashboard with invented sessions: for screenshots, the README GIF and
// trying paneboard without agents running. Replies and approvals change its state.
type demoBackend struct {
	mu     sync.Mutex
	panes  []Pane
	fixes  map[string]*demoFix // by file
	answer time.Duration       // how long the demo agent takes over comments
}

// demoFix is the line the demo agent rewrites for the first comment sent to it, and its reply.
type demoFix struct {
	pane, loc string
	line      int
	text      string
	at        time.Time
	replied   bool
}

var demoNoteLoc = regexp.MustCompile("`([^`\\s]+):(\\d+)(?:-\\d+)?`")

// demoLines is a whole demo file: filler around its changed lines from line 11, as demoPatch
// shows them.
func demoLines(f string, h [2][]string) []string {
	var out []string
	for n := 1; n < 10; n++ {
		out = append(out, fmt.Sprintf("# %s, line %d", path.Base(f), n))
	}
	out = append(append(out, ""), h[1]...)
	return append(out, "", "# end")
}

// hunk is a file's change with the agent's fix in once it is due; the caller holds d.mu.
func (d *demoBackend) hunk(abs, rel string) [2][]string {
	h := demoHunk(rel)
	if fx := d.fixes[abs]; fx != nil && !time.Now().Before(fx.at) {
		h[1] = slices.Clone(h[1])
		h[1][fx.line-11] = fx.text
	}
	return h
}

const demoOutside = "# Importing the staging VPC\n\n1. terraform import the VPC and subnets\n" +
	"2. plan must show no changes\n3. then move the NAT gateway"

func (d *demoBackend) fileLines(file string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.panes {
		if slices.ContainsFunc(demoElsewhere[p.ID], func(e fileEntry) bool { return e.Path == file && e.State == stateOutside }) {
			return strings.Split(demoOutside, "\n"), nil
		}
		if rel, ok := strings.CutPrefix(file, p.Path+"/"); ok && p.Sess != nil && slices.Contains(demoRel(p), rel) {
			return demoLines(rel, d.hunk(file, rel)), nil
		}
	}
	return nil, fs.ErrNotExist
}

func runDemo() error {
	return runModel(newDemo(time.Now()))
}

type demoSpec struct {
	id, target, agent, title, path string
	status                         Status
	reason, goal, action, reply    string
	ago, actionAgo                 time.Duration
	todo                           []string // "x done", "> current", "- pending"
	pending                        []string
	cost                           float64
	jobs                           []Job
}

var demoSpecs = []demoSpec{
	{id: "%1", target: "work:1.1", agent: "claude", title: "API: Migrate billing service to Postgres 16", path: "~/src/billing",
		status: StStuck, reason: "no events for 34m · Bash · Running the integration suite",
		goal:   "Move billing to Postgres 16 and keep the old read path behind a flag until the backfill finishes.",
		action: "Bash · Running the integration suite", actionAgo: 34 * time.Minute, ago: 52 * time.Minute, pending: []string{"Bash"},
		todo: []string{"x Dump schema", "x Port migrations", "> Run integration suite", "- Backfill invoices", "- Flip read flag"}, cost: 4.12},
	{id: "%2", target: "work:2.1", agent: "omp", title: "AUTH: Add OAuth device flow to the CLI", path: "~/src/cli",
		status: StNeed, reason: "pick where tokens live: macOS keychain or ~/.config file?",
		goal:   "Add the OAuth device flow to `cli login`, with refresh and a logout that revokes.",
		action: "edit · Wiring token refresh", actionAgo: 3 * time.Minute, ago: 3 * time.Minute,
		reply: "Device flow works end to end against staging: code shown, browser opens, token arrives.\n\nNEED YOU: pick where tokens live: macOS keychain or ~/.config file? Keychain is safer, the file works over ssh.",
		todo:  []string{"x Device code request", "x Poll for token", "x Store token", "> Refresh on 401", "- Logout revokes", "- Docs"}, cost: 2.37},
	{id: "%3", target: "work:3.1", agent: "codex", title: "WEB: Fix flaky checkout e2e test", path: "~/src/shop-web",
		status: StNeed, reason: "waiting for you · shell · npm run test:e2e -- checkout",
		goal:   "The checkout e2e test fails one run in five on CI. Find out why and fix it without retries.",
		action: "shell · npm run test:e2e -- checkout", actionAgo: time.Minute, ago: time.Minute, pending: []string{"shell"},
		todo: []string{"x Reproduce locally", "> Confirm the race in the payment iframe", "- Fix the wait", "- Run 50 times"}},
	{id: "%4", target: "work:4.1", agent: "omp", title: "SEC: Rotate the leaked staging token", path: "~/src/infra",
		status: StBlocked, reason: "need admin on the vault namespace staging/ci to revoke the old token",
		goal:   "Rotate the staging deploy token that leaked in the CI log and make sure nothing still uses it.",
		action: "bash · vault token revoke", actionAgo: 18 * time.Minute, ago: 18 * time.Minute,
		reply: "New token is issued and CI uses it. The old one is still valid.\n\nBLOCKED: need admin on the vault namespace staging/ci to revoke the old token.", cost: 0.91},
	{id: "%5", target: "work:5.1", agent: "pi", title: "DOCS: Rewrite the getting started guide", path: "~/src/docs",
		status: StTurn, reason: "your turn",
		goal:   "Rewrite getting-started.md for people who have never used the CLI.",
		action: "write · Saving getting-started.md", actionAgo: 6 * time.Minute, ago: 6 * time.Minute,
		reply: "Draft is in docs/getting-started.md: install, first login, first deploy, where to get help. 640 words, down from 1900. Want screenshots for each step?", cost: 0.44},
	{id: "%6", target: "work:6.1", agent: "omp", title: "INFRA: Terraform module for the staging VPC", path: "~/src/infra",
		status: StWorking, reason: "bash · Running terraform plan",
		goal:   "Turn the hand-made staging VPC into a Terraform module and import the existing resources.",
		action: "bash · Running terraform plan", actionAgo: 20 * time.Second, ago: 41 * time.Minute, pending: []string{"bash"},
		todo: []string{"x Inventory resources", "x Write module", "x Import subnets", "> Plan shows no changes", "- Import NAT", "- Import routes", "- PR"}, cost: 3.05},
	{id: "%7", target: "work:7.1", agent: "claude", title: "PERF: Profile the slow search endpoint", path: "~/src/search",
		status: StWorking, reason: "Task · Benchmarking the new index",
		goal:   "/search p99 is 2.4s. Find the hot path and get it under 300ms.",
		action: "Task · Benchmarking the new index", actionAgo: 2 * time.Minute, ago: 17 * time.Minute, pending: []string{"Task"},
		todo: []string{"x Profile", "x Add trigram index", "> Benchmark", "- Rollout plan"}, cost: 1.86,
		jobs: []Job{{ID: "bench", Type: "task", Status: "running", Label: "bench-search", Stage: "run 3 of 5, p99 280ms so far"}}},
	{id: "%8", target: "work:8.1", agent: "codex", title: "DEPS: Bump React to 19 across packages", path: "~/src/shop-web",
		status: StDone, reason: "all 14 packages build and pass; PR #482 is open",
		goal:   "Upgrade React to 19 in every package of the monorepo.",
		action: "shell · gh pr create", actionAgo: 25 * time.Minute, ago: 25 * time.Minute,
		reply: "DONE: all 14 packages build and pass; PR #482 is open. Two packages needed the new ref-as-prop change."},
	{id: "%9", target: "lab:1.1", agent: "pi", title: "SPIKE: Evaluate SQLite for the edge cache", path: "~/src/edge",
		status: StIdle, reason: "quiet 3h",
		goal:   "Is SQLite with WAL fast enough for the edge cache? Write down numbers, not opinions.",
		action: "write · notes/sqlite-spike.md", actionAgo: 3 * time.Hour, ago: 3 * time.Hour,
		reply: "Numbers are in notes/sqlite-spike.md: 41k reads/s, 6k writes/s on the small box.", cost: 0.63},
}

func newDemo(now time.Time) *demoBackend {
	d := &demoBackend{fixes: map[string]*demoFix{}, answer: 5 * time.Second}
	for _, sp := range demoSpecs {
		p := Pane{ID: sp.id, Target: sp.target, Window: sp.agent, Cmd: sp.agent, Path: sp.path, Agent: sp.agent,
			Task: sp.title, Status: sp.status, Reason: sp.reason, Activity: now.Add(-sp.ago)}
		s := &Session{Goal: sp.goal, GoalAt: now.Add(-sp.ago - 10*time.Minute), Action: sp.action, ActionAt: now.Add(-sp.actionAgo),
			Pending: sp.pending, LastEvent: now.Add(-sp.ago), Cost: sp.cost, Jobs: sp.jobs, JobsAt: now.Add(-time.Minute)}
		if sp.reply != "" {
			s.LastText, s.LastTextAt, s.TurnEnded = sp.reply, now.Add(-sp.ago), true
		}
		if sp.status == StNeed && len(sp.pending) > 0 {
			p.TitleState = string(StateAttention)
		}
		if len(sp.todo) > 0 {
			ph := Phase{Name: "Plan"}
			for _, t := range sp.todo {
				st := map[byte]string{'x': "completed", '>': "in_progress", '-': "pending"}[t[0]]
				ph.Tasks = append(ph.Tasks, Task{Content: t[2:], Status: st})
			}
			s.Phases = []Phase{ph}
		}
		p.Sess = s
		d.panes = append(d.panes, p)
	}
	d.panes = append(d.panes, Pane{ID: "%10", Target: "lab:2.1", Window: "logs", Cmd: "tail", Path: "~/src/edge", Status: StShell, Activity: now})
	git := map[string]*GitInfo{
		"%1": {Branch: "billing-pg16", Worktree: true, Dirty: 7, Upstream: "origin/billing-pg16", Ahead: 1,
			Base: "origin/main", BaseBehind: 14, SessionBase: "3b9e0c41d2f7a8e5b6c1d0f9e8a7b6c5d4e3f2a1", Commits: 2, Added: 412, Deleted: 88,
			PR: &PRInfo{Number: 470, State: "OPEN", Checks: "fail", Review: "REVIEW_REQUIRED",
				Failing: []string{"e2e", "lint"}, Comments: 3, CommentAt: now.Add(-5 * time.Minute)}},
		"%2": {Branch: "feat/device-flow", Dirty: 2, Upstream: "origin/feat/device-flow", Ahead: 1, Behind: 2, Base: "origin/main", BaseBehind: 3,
			PR: &PRInfo{Number: 477, State: "OPEN", Checks: "pending", Comments: 1, CommentAt: now.Add(-40 * time.Minute)}},
		"%3": {Branch: "fix/checkout-flake", Worktree: true, Dirty: 2, Base: "origin/main"},
		"%4": {Branch: "sec/rotate-staging-token", Dirty: 1, Upstream: "origin/sec/rotate-staging-token", Base: "origin/main"},
		"%5": {Branch: "docs/getting-started", Dirty: 1, Base: "origin/main"},
		"%6": {Branch: "infra/staging-vpc", Dirty: 3, Base: "origin/main",
			SessionBase: "9a41c07e5b2d3f8e1a6c4b7d0e9f2a3b5c6d7e8f", Commits: 3, Added: 286, Deleted: 41},
		"%7": {Branch: "perf/search-index", Upstream: "origin/perf/search-index", Base: "origin/main",
			PR: &PRInfo{Number: 479, State: "OPEN", Checks: "pass", Review: "APPROVED"}},
		"%8": {Branch: "deps/react-19", Upstream: "origin/deps/react-19", Ahead: 2, Base: "origin/main",
			SessionBase: "e7d2b19f4c3a5e6d8b0c1f2a3e4d5c6b7a8f9e0d", Commits: 5, Added: 1210, Deleted: 974,
			PR: &PRInfo{Number: 482, State: "OPEN", Checks: "pass", Review: "REVIEW_REQUIRED"}},
		"%9": {Branch: "spike/sqlite", Upstream: "origin/spike/sqlite", Base: "origin/main"},
	}
	codexLimits := []Limit{{Name: "5h", Used: 63, Resets: now.Add(2*time.Hour + 10*time.Minute)}, {Name: "week", Used: 21, Resets: now.Add(4 * 24 * time.Hour)}}
	details := map[string]func(p *Pane, s *Session){
		"%1": func(_ *Pane, s *Session) {
			s.Model, s.Context, s.Turns, s.Waited = "claude-sonnet-4-5", 128_600, 6, 22*time.Minute
			s.Usage = Usage{Input: 48_210, Output: 96_400, CacheRead: 11_820_000, CacheWrite: 640_000}
			s.Compactions, s.CompactedAt, s.Started = 2, now.Add(-14*time.Minute), now.Add(-2*time.Hour-10*time.Minute)
			s.Files = demoFiles("~/src/billing", "db/schema.sql", "db/migrate/0042_pg16.sql", "internal/store/invoices.go",
				"internal/store/invoices_test.go", "internal/store/read_flag.go", "db/backfill_test.go")
		},
		"%2": func(_ *Pane, s *Session) {
			s.Model, s.Context, s.Turns, s.Waited = "claude-opus-4-5", 174_200, 9, time.Hour+12*time.Minute
			s.Usage = Usage{Input: 31_400, Output: 84_300, CacheRead: 9_810_000, CacheWrite: 1_150_000}
			s.Compactions, s.CompactedAt, s.Started = 1, now.Add(-52*time.Minute), now.Add(-3*time.Hour-40*time.Minute)
			s.Files = demoFiles("~/src/cli", "cmd/login.go", "internal/auth/device.go", "internal/auth/token.go",
				"internal/auth/refresh.go", "internal/auth/refresh_test.go")
		},
		"%3": func(p *Pane, s *Session) {
			s.Model, s.ContextMax, s.Context, s.Turns = "gpt-5-codex", 272_000, 96_300, 2
			s.Usage = Usage{Input: 1_210_000, Output: 84_000, CacheRead: 9_800_000, Reasoning: 31_000}
			s.Limits, s.Started = codexLimits, now.Add(-48*time.Minute)
			s.Files = demoFiles("~/src/shop-web", "package.json", "src/checkout/PaymentFrame.tsx", "tests/e2e/checkout.spec.ts")
			p.Overlap = []Overlap{{Target: "work:8.1", Files: demoFiles("~/src/shop-web", "src/checkout/PaymentFrame.tsx", "package.json")}}
		},
		"%4": func(_ *Pane, s *Session) {
			s.Model, s.Context, s.Turns, s.Started = "claude-opus-4-5", 61_800, 3, now.Add(-time.Hour)
			s.Usage = Usage{Input: 9_100, Output: 22_600, CacheRead: 1_420_000, CacheWrite: 210_000}
			s.Files = demoFiles("~/src/infra", "ci/deploy.yml")
		},
		"%5": func(_ *Pane, s *Session) {
			s.Model, s.Context, s.Turns, s.Started = "gemini-2.5-pro", 48_300, 4, now.Add(-35*time.Minute)
			s.Usage = Usage{Input: 214_000, Output: 18_900, CacheRead: 96_000, Reasoning: 7_400}
			s.Files = demoFiles("~/src/docs", "docs/getting-started.md")
		},
		"%6": func(_ *Pane, s *Session) {
			s.Model, s.Context, s.Turns, s.Started = "claude-sonnet-4-5", 118_900, 5, now.Add(-time.Hour-50*time.Minute)
			s.Usage = Usage{Input: 22_700, Output: 61_200, CacheRead: 7_310_000, CacheWrite: 520_000}
			s.Files = demoFiles("~/src/infra", "modules/vpc/versions.tf", "modules/vpc/variables.tf", "modules/vpc/outputs.tf",
				"modules/vpc/main.tf", "modules/vpc/subnets.tf", "modules/vpc/nat.tf", "modules/vpc/routes.tf",
				"envs/staging/main.tf", "envs/staging/imports.tf", "envs/staging/backend.tf", "README.md")
		},
		"%7": func(_ *Pane, s *Session) {
			s.Model, s.Context, s.Turns, s.Started = "claude-opus-4-5[1m]", 310_400, 3, now.Add(-time.Hour)
			s.Usage = Usage{Input: 12_800, Output: 40_100, CacheRead: 4_960_000, CacheWrite: 380_000}
			s.Files = demoFiles("~/src/search", "migrations/0007_trigram.sql", "internal/search/query.go", "bench/search_test.go")
		},
		"%8": func(p *Pane, s *Session) {
			s.Model, s.ContextMax, s.Context, s.Turns, s.Waited = "gpt-5-codex", 272_000, 201_400, 3, 8*time.Minute
			s.Usage = Usage{Input: 2_480_000, Output: 152_000, CacheRead: 18_300_000, Reasoning: 64_000}
			s.Limits, s.Started = codexLimits, now.Add(-2*time.Hour)
			s.Files = demoFiles("~/src/shop-web", "packages/ui/package.json", "packages/forms/package.json",
				"src/checkout/PaymentFrame.tsx", "package.json", "pnpm-lock.yaml")
			p.Overlap = []Overlap{{Target: "work:3.1", Files: demoFiles("~/src/shop-web", "package.json", "src/checkout/PaymentFrame.tsx")}}
		},
		"%9": func(_ *Pane, s *Session) {
			s.Model, s.Context, s.Turns, s.Started = "gpt-5", 22_000, 2, now.Add(-4*time.Hour)
			s.Usage = Usage{Input: 140_000, Output: 12_400, CacheRead: 510_000}
			s.Files = demoFiles("~/src/edge", "bench/sqlite_test.go", "notes/sqlite-spike.md")
		},
	}
	for i := range d.panes {
		p := &d.panes[i]
		p.Git = git[p.ID]
		if f := details[p.ID]; f != nil {
			f(p, p.Sess)
		}
		if p.ID == "%9" {
			p.Snoozed = now.Add(90 * time.Minute)
		}
	}
	return d
}

// demoFiles writes full paths under the pane's directory, the way most agents log them.
func demoFiles(dir string, rel ...string) []string {
	out := make([]string, len(rel))
	for i, r := range rel {
		out[i] = dir + "/" + r
	}
	return out
}

// demoOutput is what a running tool prints, long enough that the screen has history to scroll.
var demoOutput = map[string][]string{
	"%6": {
		"Acquiring state lock. This may take a few moments...",
		"module.vpc.aws_vpc.this: Refreshing state... [id=vpc-0a41c2e]",
		"module.vpc.aws_subnet.private[0]: Refreshing state... [id=subnet-07c1]",
		"module.vpc.aws_subnet.private[1]: Refreshing state... [id=subnet-0d92]",
		"module.vpc.aws_subnet.public[0]: Refreshing state... [id=subnet-0f13]",
		"module.vpc.aws_subnet.public[1]: Refreshing state... [id=subnet-0a77]",
		"module.vpc.aws_internet_gateway.this: Refreshing state... [id=igw-03be]",
		"module.vpc.aws_route_table.public: Refreshing state... [id=rtb-0c55]",
		"",
		"Terraform will perform the following actions:",
		"",
		"  # module.vpc.aws_nat_gateway.this[0] will be created",
		"  + resource \"aws_nat_gateway\" \"this\" {",
		"      + allocation_id = (known after apply)",
		"      + subnet_id     = \"subnet-0f13\"",
		"      + tags          = { \"Name\" = \"staging-nat-a\" }",
		"    }",
		"",
		"  # module.vpc.aws_route_table.private[0] will be updated in-place",
		"  ~ resource \"aws_route_table\" \"private\" {",
		"      ~ route = [",
		"          + { cidr_block = \"0.0.0.0/0\", nat_gateway_id = (known after apply) },",
		"        ]",
		"    }",
		"",
		"  # module.vpc.aws_eip.nat[0] will be created",
		"  + resource \"aws_eip\" \"nat\" {",
		"      + domain = \"vpc\"",
		"    }",
		"",
		"Plan: 2 to add, 1 to change, 0 to destroy.",
	},
}

var demoUntracked = map[string][]string{
	"%1": {"db/fixtures/invoices.csv"},
	"%5": {"docs/img/first-login.png"},
}

// demoElsewhere are files a session edited that git has no diff for, by state.
var demoElsewhere = map[string][]fileEntry{
	"%6": {
		{Path: "~/notes/vpc-import-plan.md", State: stateOutside},
		{Path: "~/src/infra-old/staging/main.tf", State: stateGone},
	},
}

// demoHunks are invented changes by file type, removed lines first.
var demoHunks = map[string][2][]string{
	".go":   {{"\treturn nil, fmt.Errorf(\"lookup: %w\", err)"}, {"\tif errors.Is(err, sql.ErrNoRows) {", "\t\treturn nil, ErrNotFound", "\t}", "\treturn nil, fmt.Errorf(\"lookup %s: %w\", id, err)"}},
	".sql":  {{"CREATE INDEX invoices_customer ON invoices (customer_id);"}, {"CREATE INDEX CONCURRENTLY invoices_customer_created", "    ON invoices (customer_id, created_at DESC);"}},
	".tsx":  {{"  await frame.waitForTimeout(500);"}, {"  await frame.waitForSelector('[data-ready=\"true\"]');"}},
	".ts":   {{"  await page.click('#pay');"}, {"  await expect(page.locator('#pay')).toBeEnabled();", "  await page.click('#pay');"}},
	".tf":   {{"  cidr_block = \"10.20.0.0/16\""}, {"  cidr_block           = var.cidr_block", "  enable_dns_hostnames = true"}},
	".md":   {{"Run the installer and follow the prompts."}, {"Install with one command:", "", "    brew install acme/tap/cli"}},
	".json": {{"    \"react\": \"^18.3.1\","}, {"    \"react\": \"^19.0.0\","}},
	".yml":  {{"      DEPLOY_TOKEN: ${{ secrets.STAGING_TOKEN }}"}, {"      DEPLOY_TOKEN: ${{ secrets.STAGING_TOKEN_V2 }}"}},
	".yaml": {{"  react: 18.3.1"}, {"  react: 19.0.0"}},
}

// diff invents a colored git diff from the pane's edited files.
func (d *demoBackend) diff(p Pane) (string, error) {
	if p.Sess == nil || len(p.Sess.Files) == 0 {
		return joinDiff(diffBase(p.Git), "", "", nil), nil
	}
	var stat, patch []string
	adds, dels := 0, 0
	files := demoRel(p)
	for i, f := range files {
		h := demoHunk(f)
		adds, dels = adds+len(h[1]), dels+len(h[0])
		stat = append(stat, fmt.Sprintf(" %-40s | %2d %s%s", f, len(h[0])+len(h[1]),
			demoColor("32", strings.Repeat("+", len(h[1]))), demoColor("31", strings.Repeat("-", len(h[0])))))
		patch = append(patch, demoPatch(i, f, h)...)
	}
	stat = append(stat, fmt.Sprintf(" %d files changed, %d insertions(+), %d deletions(-)", len(p.Sess.Files), adds, dels))
	return joinDiff(diffBase(p.Git), strings.Join(stat, "\n"), strings.Join(patch, "\n"), demoUntracked[p.ID]), nil
}

func demoColor(code, s string) string { return "\x1b[" + code + "m" + s + "\x1b[0m" }

// demoRel is the session's edited files relative to its directory, sorted.
func demoRel(p Pane) []string {
	files := make([]string, len(p.Sess.Files))
	for i, f := range p.Sess.Files {
		files[i] = relPath(f, p.Path)
	}
	slices.Sort(files)
	return files
}

func demoHunk(f string) [2][]string {
	if h, ok := demoHunks[path.Ext(f)]; ok {
		return h
	}
	return demoHunks[".md"]
}

// demoPatch is the colored patch of the i-th changed file.
func demoPatch(i int, f string, h [2][]string) []string {
	c := demoColor
	patch := []string{c("1", "diff --git a/"+f+" b/"+f), c("1", "index 3b9e0c4..8d2f1a7 100644"),
		c("1", "--- a/"+f), c("1", "+++ b/"+f),
		c("36", fmt.Sprintf("@@ -%d,%d +%d,%d @@", 10+i*7, len(h[0])+2, 10+i*7, len(h[1])+2)), " "}
	for _, l := range h[0] {
		patch = append(patch, c("31", "-"+l))
	}
	for _, l := range h[1] {
		patch = append(patch, c("32", "+"+l))
	}
	return append(patch, " ")
}

// files invents the changed-file list: the first two still uncommitted, untracked ones new.
func (d *demoBackend) files(p Pane) ([]fileEntry, error) {
	if p.Sess == nil {
		return nil, nil
	}
	var out []fileEntry
	for i, f := range demoRel(p) {
		h, state := demoHunk(f), stateCommitted
		if i < 2 {
			state = stateModified
		}
		out = append(out, fileEntry{Repo: p.Path, Base: diffBase(p.Git), Path: f, Added: len(h[1]), Deleted: len(h[0]), State: state})
	}
	for _, f := range demoUntracked[p.ID] {
		out = append(out, fileEntry{Repo: p.Path, Path: f, Added: 3, State: stateNew})
	}
	out = append(out, demoElsewhere[p.ID]...)
	markOverlaps(out, p.Overlap)
	return out, nil
}

func (d *demoBackend) fileDiff(f fileEntry) (string, error) {
	switch f.State {
	case stateGone:
		return "this file no longer exists: deleted, moved, or its worktree was removed", nil
	case stateOutside:
		return demoOutside, nil
	}
	if f.State == stateNew {
		c := demoColor
		return strings.Join([]string{c("1", "diff --git a/"+f.Path+" b/"+f.Path), c("1", "new file mode 100644"),
			c("1", "--- /dev/null"), c("1", "+++ b/"+f.Path), c("36", "@@ -0,0 +1,3 @@"),
			c("32", "+id,amount,currency"), c("32", "+1001,4200,EUR"), c("32", "+1002,990,USD")}, "\n"), nil
	}
	d.mu.Lock()
	h := d.hunk(filepath.Join(f.Repo, f.Path), f.Path)
	d.mu.Unlock()
	return strings.Join(demoPatch(0, f.Path, h), "\n"), nil
}

func (d *demoBackend) state() (State, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	for _, fx := range d.fixes {
		if p := d.pane(fx.pane); p != nil && p.Sess != nil && !fx.replied && !now.Before(fx.at) {
			fx.replied = true
			p.Status, p.Reason, p.TitleState = StTurn, "", ""
			p.Sess.LastText, p.Sess.LastTextAt, p.Sess.TurnEnded = "Changed "+fx.loc+" as you asked. "+
				"The rest I left as it is on purpose; my notes above say why. Tell me if you still want it changed.", fx.at, true
			p.Sess.Action, p.Sess.ActionAt = "edit "+fx.loc, fx.at
		}
	}
	panes := append([]Pane(nil), d.panes...)
	for i := range panes {
		if s := panes[i].Sess; s != nil {
			cp := *s
			panes[i].Sess = &cp
		}
	}
	sortPanes(panes)
	return State{Updated: time.Now(), Panes: panes}, nil
}

func (d *demoBackend) pane(id string) *Pane {
	for i := range d.panes {
		if d.panes[i].ID == id {
			return &d.panes[i]
		}
	}
	return nil
}

// screen draws a plausible agent screen from the pane's own session.
func (d *demoBackend) screen(id string, _ int, escapes bool) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.pane(id)
	if p == nil {
		return nil
	}
	c := func(code, s string) string {
		if !escapes {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	if p.Sess == nil {
		return []string{c("2", "12:04:11") + " edge-cache: hit ratio 0.93, p99 4ms", c("2", "12:04:12") + " edge-cache: compacted 1.2k entries"}
	}
	s := p.Sess
	var out []string
	for i, l := range strings.Split(s.Goal, "\n") {
		lead := "  "
		if i == 0 {
			lead = c("1;36", "› ")
		}
		out = append(out, lead+l)
	}
	out = append(out, "")
	for _, ph := range s.Phases {
		for _, t := range ph.Tasks {
			mark := map[string]string{"completed": c("32", "✓"), "in_progress": c("33", "▶"), "pending": c("2", "○")}[t.Status]
			out = append(out, "  "+mark+" "+t.Content)
		}
	}
	out = append(out, "", c("35", "● ")+s.Action)
	for _, l := range demoOutput[p.ID] {
		code := "2"
		if t := strings.TrimLeft(l, " "); t != "" {
			code = firstNonEmpty(map[byte]string{'+': "32", '~': "33", '-': "31"}[t[0]], code)
		}
		out = append(out, "    "+c(code, l))
	}
	if p.TitleState == string(StateAttention) {
		out = append(out, "", c("1;33", "  Allow this command?"), "    "+strings.SplitN(s.Action, " · ", 2)[1], "", c("1", "  [y] yes   [n] no   [a] always"))
	}
	if s.LastText != "" {
		out = append(out, "")
		for _, l := range strings.Split(s.LastText, "\n") {
			out = append(out, "  "+l)
		}
	}
	return append(out, "", c("2", "╭────────────────────────────────────────╮"), c("2", "│ > ")+c("2", fmt.Sprintf("%-37s", ""))+c("2", "│"), c("2", "╰────────────────────────────────────────╯"))
}

func (d *demoBackend) input(Adapter, string) (string, bool) { return "", false }

func (d *demoBackend) send(_ Adapter, id, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.pane(id); p != nil && p.Sess != nil {
		now := time.Now()
		p.Status, p.Reason, p.TitleState, p.Acked = StWorking, "thinking", "", false
		p.Sess.Goal, p.Sess.GoalAt, p.Sess.LastText, p.Sess.TurnEnded = text, now, "", false
		p.Sess.Action, p.Sess.ActionAt, p.Sess.LastEvent = "thinking", now, now
		// The first comment sent gets its line rewritten after a while, as a real agent would.
		if m := demoNoteLoc.FindStringSubmatch(text); m != nil {
			line, _ := strconv.Atoi(m[2])
			if h := demoHunk(m[1]); line > 10 && line-11 < len(h[1]) {
				old := h[1][line-11]
				fixed := strings.Replace(old, "var.cidr_block", `"10.20.0.0/16"`, 1)
				if fixed == old {
					fixed += "  # per review"
				}
				abs := filepath.Join(p.Path, m[1])
				d.fixes[abs] = &demoFix{pane: id, loc: m[1] + ":" + m[2], line: line, text: fixed, at: now.Add(d.answer)}
			}
		}
	}
	return nil
}

func (d *demoBackend) approve(id string, _ []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.pane(id); p != nil {
		p.Status, p.Reason, p.TitleState = StWorking, p.Sess.Action, ""
	}
	return nil
}

func (d *demoBackend) ack(p *Pane) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dp := d.pane(p.ID); dp != nil {
		dp.Acked = !dp.Acked
	}
	return nil
}

func (d *demoBackend) canJump() bool { return false }

func (d *demoBackend) record(action) error { return nil }

func (d *demoBackend) snooze(p *Pane, until time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dp := d.pane(p.ID); dp != nil {
		dp.Snoozed = until
	}
	return nil
}

func (d *demoBackend) adapter(name string) Adapter { return demoAdapter{name} }

var errDemoReview = errors.New("tuicr does not run in the demo")

func (d *demoBackend) reviewReady() error                             { return errDemoReview }
func (d *demoBackend) reviewHead(string, string) (string, int, error) { return "", 0, errDemoReview }
func (d *demoBackend) repoState(string, time.Time) (*GitInfo, error)  { return nil, errDemoReview }
func (d *demoBackend) reviewCmd(string, []string) (*exec.Cmd, error)  { return nil, errDemoReview }
func (d *demoBackend) collectReview(reviewJob) (reviewResult, error) {
	return reviewResult{}, errDemoReview
}
func (d *demoBackend) reviews() (reviewStore, error)        { return reviewStore{}, nil }
func (d *demoBackend) saveReview(string, reviewRound) error { return nil }
func (d *demoBackend) writeReview(string, string) error     { return nil }
func (d *demoBackend) notes() (noteStore, error)            { return noteStore{}, nil }
func (d *demoBackend) saveNotes(string, []fileNote) error   { return nil }

// demoAdapter stands in for the real adapters in the reply flow; the demo only needs approvals.
type demoAdapter struct{ name string }

func (a demoAdapter) Name() string                                { return a.name }
func (demoAdapter) Matches(string) bool                           { return false }
func (demoAdapter) ParseTitle(string) (TitleState, string, bool)  { return StateUnknown, "", false }
func (demoAdapter) Transcript([]string, string, time.Time) string { return "" }
func (demoAdapter) NewTailer(string) Tailer                       { return nil }
func (demoAdapter) ApproveKeys() []string                         { return []string{"y"} }
