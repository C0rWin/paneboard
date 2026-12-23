# Changelog

## Unreleased

- Session details for every agent: model, context fill with a warning near the limit, tokens by kind and cache hit rate, compactions, Codex rate limits, duration, prompts, cost per hour, time spent waiting for you, edited files.
- Git: ahead/behind upstream, how far the branch trails the default branch, commits and line counts since the session started, failing PR check names and review comments.
- A warning when two agents edit the same file, across worktrees too.
- Finished sessions with uncommitted or unpushed work get a mark; `[git] unpushed = "needs-you"` raises them instead.
- `d` shows the session's diff since it started.
- Header totals and `paneboard report [day|week|Nd]`.

## 0.2.1

- Homebrew: paneboard is now a formula built from source instead of a cask. If you installed the cask, run `brew uninstall --cask paneboard && brew install c0rwin/tap/paneboard`.

## 0.2.0

- opencode 2.x and Gemini CLI support.
- Claude Code: status comes straight from Claude's per-process session file, so "working" and "needs you" no longer wait for the next transcript line. Task tools (TaskCreate, TaskUpdate, TaskList) show as progress; subagents, background shells and monitors show as jobs.
- Codex: two sessions in one directory keep their own rollout, compressed `.jsonl.zst` rollouts are read, token totals are shown, subagents and background exec cells show as jobs.
- pi: two sessions in one directory keep their own transcript.
- Branch, worktree, changed files and the branch's pull request with checks and review state, per session.
- `z` snoozes a session; snoozed sessions leave counters, notifications and push.
- `paneboard log` lists replies and approvals sent from the dashboard.
- Push to the phone through ntfy or Telegram (`[push]` in the config).
- Light theme, picked automatically from the terminal background; every color can be overridden (`[theme]`).
- omp's cost now includes the main conversation, not only background calls.

## 0.1.0

First release: dashboard, daemon and status-line counter for omp, pi, Claude Code and Codex in tmux; reply and approve from the dashboard; search across every pane; demo mode, doctor, config file, desktop notifications.
