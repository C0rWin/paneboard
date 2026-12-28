# Changelog

## 0.9.2

- The daemon reaps the notifier it starts for each desktop notification. It never waited on them, so every osascript, terminal-notifier or notify-send stayed behind as a zombie for as long as the daemon ran; a few days of notifications left over a hundred.

## 0.9.1

- A draft typed in an omp pane is picked up again when you reply from the dashboard, and replaced on send. omp 19 draws typed text in the same kind of color as its next-message suggestion, so paneboard took the draft for a suggestion and pasted the reply after it; it now tells them apart by where the cursor is.

## 0.9.0

- `c` opens the agent's plan and its last reply with a line cursor: comment on a step or on lines of the reply, `v` for a range, the same way as on a file. `r` sends the comments quoted, together with the ones on files, so there is nothing to copy and point at by hand. The state now keeps up to 16,000 characters of the last reply, up from 2,000.

## 0.8.0

- Sent comments show what the agent did with them: ✓ once the lines they are about have changed, ○ while they have not, under the lines, in the file list and in the detail pane ("comments sent 5m ago: ✓ 2 changed ○ 1 not changed yet"). The lines are found by their content, so code moving up or down is not a change. A new round of comments drops the earlier ones the agent already dealt with.
- A comment can cover a range of lines: `v` marks where it starts and `c` comments on everything up to the cursor. `alt+enter` adds a line to a comment; the editor opens under the diff and grows with the text.

## 0.7.0

- Comments on files: in a file opened from `e`, `↑↓` move a line cursor and `c` comments on the line; an empty comment deletes it. Comments collect across the session's files and survive a restart, the list and the detail pane count them, and `r` adds them to the reply with the code each is about. Sending clears them.
- `R` in `e` opens tuicr on the highlighted file alone, at the cursor's line: the session's changes to it, or the file as it is when git has no diff for it, as for a file outside any repository. A review of one file leaves "new since last review" for the whole session as it was.

## 0.6.1

- `e` opens for every session that edited files, not only ones in a git repository: files outside git show their text, and files git has no diff for are listed as unchanged (merged or reverted), git-ignored, or gone (deleted, or their worktree removed).
- In a file's diff `↑↓` scroll it and `←→` step to the previous or next file; `enter` no longer closes it, only `esc` does. The title shows the file's position in the list.

## 0.6.0

- `e` lists every file the session changed, committed or not, across the repositories and worktrees it touched, with line counts, its state and a mark on files another agent edits too; `enter` shows one file's diff and `↑↓` flip through the others.
- A repository without a commit yet no longer breaks `d`: its files show as new.
- `paneboard report` lists the questions agents asked more than once in the period, grouped by their words (English and Russian), with the repositories and agents that asked and the answer you last sent from the dashboard. The daemon keeps each question an agent puts to you (an ask dialog, a NEED YOU or BLOCKED line, a reply ending on a question; tool approvals are left out) in `~/.local/state/paneboard/questions.jsonl`, readable only by you.

## 0.5.1

- The screen preview keeps at least a third of the detail pane (8 rows or more) instead of being pushed off it: the sections above shrink in turn, files first and the agent's reply last, down to one line. `s` shows the screen over the whole detail pane, and `ctrl+u` `ctrl+d` page through it by half its height (#1).
- Replying to several marked omp sessions skipped every one with an empty editor as "has a draft": newer omp closes its input box with a corner that was read as typed text. A single reply also no longer opens with that corner in the composer, and tab no longer inserts it with a suggestion.

## 0.5.0

- A new status, unknown: when a CLI update changes its transcript format and paneboard can no longer read most of it, the pane says so, naming the record types it didn't recognize and the CLI version, instead of showing a guessed "working" or "stuck". A transcript that can't be read at all does the same. `paneboard doctor` lists unrecognized records for bug reports.
- A tool call that runs long is judged by its processes: one still using CPU (a slow build or test run) stays working past the `tool` limit; one with no CPU and no network connection for `[stuck] hung` (10 minutes) is stuck, typically a command waiting for input.

## 0.4.3

- A pane opened next to another agent of the same kind in the same directory no longer shows its neighbor's transcript before it writes its own (pi, Codex, opencode, Gemini).
- Linux packages: `.deb`, `.rpm`, `.apk` and Arch `.pkg.tar.zst` for amd64 and arm64, depending on tmux; signed like the archives.

## 0.4.2

- Release archives, their SBOMs and `checksums.txt` are signed with cosign (keyless, via the release workflow) and carry GitHub build provenance; the README shows how to verify a download.
- The daemon creates its cache directory, state, lock and log files readable only by you (an existing state file switches on its next write).

## 0.4.1

- `space` marks sessions and `r` sends one reply to all of them. Panes with a dialog open or a half-typed draft are skipped and stay marked.

## 0.4.0

- `R` reviews a session's changes side by side in [tuicr](https://tuicr.dev/) and sends your comments back to the agent; later rounds offer only what came since.
- Sessions started outside a repository, e.g. above a folder of worktrees, now get git details, diff and review from the repositories they edited.
- A branch rebased onto or merged with the default branch during the session no longer counts the default branch's commits as the session's.
- `[tools] disabled` keeps paneboard from running optional programs such as `gh` or `tuicr`; `paneboard doctor` lists every program it uses and its state. The README has a Requirements section.
- The daemon applies an edited config on its own; a broken one is skipped and logged.
- git is polled less often for idle and finished agents.

## 0.3.0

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
