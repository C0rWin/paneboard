# paneboard

[![CI](https://github.com/C0rWin/paneboard/actions/workflows/ci.yml/badge.svg)](https://github.com/C0rWin/paneboard/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/C0rWin/paneboard)](https://github.com/C0rWin/paneboard/releases/latest)
[![Go](https://img.shields.io/github/go-mod/go-version/C0rWin/paneboard)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

An inbox for the coding agents running in your tmux.

You have eight agents in eight panes. One has been stuck on a test run for half an hour, two are waiting for an answer, and one finished an hour ago. paneboard shows all of that in one popup, tells you how far each agent has got, and lets you reply without visiting the pane.

![paneboard demo](docs/demo.gif)

| Reply without leaving the popup | Search every pane | Light theme |
|---|---|---|
| ![Replying to an agent](docs/reply.png) | ![Searching the scrollback of all panes](docs/search.png) | ![The light theme](docs/light.png) |

It needs no setup inside the agents: no hooks, no plugins, no wrapper you have to launch them through. paneboard finds the agent process under each pane and reads the transcript the agent already writes to disk. That also means it picks up sessions that were running before you installed it.

## What you get

- **Status per session**: stuck, needs you, blocked, your turn, working, done, idle. "Stuck" has real rules: a tool call with no result for too long, a model that has gone silent, or three tool errors in a row. A long tool call is judged by its processes: a build still using CPU stays working, a command with no CPU and no network connection for 10 minutes (usually one waiting for input) is stuck. When an agent's update changes its transcript format, the session shows **unknown** with the record types paneboard didn't recognize, rather than a guess.
- **Where each agent is**: your last request, the agent's plan with the current step, the tool it is running right now, its last reply, and session cost or tokens. Running subagents and background jobs are listed under their agent.
- **How much of the session is used up**: the model, how full its context window is, tokens by kind (input, output, cache, thinking) with the cache hit rate, how many times the context was compacted, Codex's 5-hour and weekly limits, how long the session has run, how many prompts it took, the cost per hour, and how long the agent sat finished waiting for you.
- **What it touched**: the files the agent edited in this session, and a warning when two agents edit the same file, even from different worktrees of one repository.
- **Its repository**: branch, linked worktree, changed files, commits ahead of and behind upstream, how far the branch trails `origin/main`, and what the session has done so far (`+3 commits · +412 −88`). The branch's pull request with checks, the names of the failing ones, review state and comments (through `gh`, cached). A finished session that left work uncommitted or unpushed gets a mark, or can be raised to "needs you".
- **The session's diff**: `d` shows everything the agent changed since the session started, committed or not, right in the dashboard.
- **Totals and a report**: the header adds up cost and tokens of the open sessions and names the one closest to its context limit; `paneboard report [day|week|Nd]` breaks cost, tokens, time spent waiting for you and how often agents got stuck down by agent and repository, and lists the questions agents asked more than once, with where they came from and the answer you last sent. A question three agents asked is usually a line missing from your docs or `AGENTS.md`.
- **Reply from the dashboard**: `r` opens a composer next to the agent's message. A draft you had already typed in the pane gets replaced rather than appended to, multi-line text arrives intact, and after sending you move to the next session that waits on you. Pending tool approvals can be accepted with `y`. Everything sent this way is logged; `paneboard log` shows it.
- **Search every pane**: `f` greps the scrollback of all panes and jumps to the match in copy mode.
- **Snooze**: `z` mutes a session for half an hour, or however long you say.
- **A live preview** of the selected pane, scrollable into history. It keeps at least a third of the detail pane, and `s` gives it the whole pane.
- **A status-line counter** (`⚠1 ❓3 ⠋5`), desktop notifications, and optional push to your phone through ntfy or Telegram.
- **Dark and light themes**, picked from your terminal's background, with every color overridable.

## A closer look

### The repository behind each session

Branch, worktree, commits ahead and behind, the pull request with its checks and review comments, what the session has committed since it started, and a warning when two agents edit the same file. `d` opens the session's whole diff in place of the screen; `ctrl+u` `ctrl+d` scroll it.

![Git details, a session's diff and two agents editing the same file](docs/git.gif)

### Every file the session changed

`e` lists the files the session changed, committed or not, with their line counts, in every repository and worktree it touched. The files git has no diff for come after them: already merged or reverted, ignored, outside any repository (shown as they are now), or deleted along with their worktree. `enter` opens one file, and `←→` step to the previous or next file without leaving it. A file another agent is editing too is marked.

![The session's files, one file's diff and a file two agents are editing](docs/files.gif)

### Comments on files, sent to the agent

In a file opened from `e`, `↑↓` move a line cursor and `c` comments on that line, a removed one included; `v` first marks a range of lines to comment on together. `alt+enter` starts a new line in a comment, `c` again edits it and an empty one deletes it. Comments pile up across the session's files and survive a restart, counted in the list and the detail pane. `r` puts them all in the reply to the session, each with its code, so the agent knows exactly what you mean.

Once sent, a comment shows what the agent did with it: ✓ when the lines it is about have changed, ○ while they have not, under the lines, in the file list and in the detail pane. paneboard finds the lines by their content, so code moving up or down is not a change. `R` opens the highlighted file in tuicr instead, at the cursor's line, and its comments join the same reply.

![Comments on a line and a range, sent to the session; the agent changes one line and it turns ✓](docs/comments.gif)

### Comments on the agent's plan and reply

`c` in the details opens the agent's plan and its last reply with the same line cursor. Comment on a step you don't want, or on the sentence you disagree with, instead of copying it into a reply; `v` marks several lines first. `r` sends them, each quoting what it is about, together with any comments on files.

![Comments on a plan step and on two lines of the reply, sent quoted](docs/message.gif)

### One reply to several sessions

`space` marks sessions, `r` writes one message to all of them. A session with a dialog open or a half-typed draft is skipped and stays marked, so nothing gets answered by accident.

![Marking four sessions and replying to them at once](docs/broadcast.gif)

### The agent's screen

The live screen keeps at least a third of the detail pane. `s` gives it the whole pane, to follow a long tool run or read an approval in full, and `ctrl+u` `ctrl+d` page back through the scrollback.

![The screen preview opened over the detail pane and scrolled back](docs/screen.gif)

## Supported agents

| Agent | Status from | Plan / progress | Subagents, jobs | Cost | Approve |
|---|---|---|---|---|---|
| [omp](https://omp.sh) | title + transcript | `todo` | ✓ | $ | ✓ |
| [pi](https://github.com/badlogic/pi-mono) | transcript + screen | — | — | $ | pi has no permission prompts |
| [Claude Code](https://code.claude.com) | session file + transcript + screen | TodoWrite, Task tools | ✓ | $ | ✓ |
| [Codex CLI](https://github.com/openai/codex) | transcript + screen | `update_plan` | ✓ | tokens | ✓ |
| [opencode](https://opencode.ai) 2.x | database + screen | `todowrite` | ✓ | $ | ✓ |
| [Gemini CLI](https://github.com/google-gemini/gemini-cli) | title + transcript + screen | `write_todos` | — | tokens | ✓ |

Reply works for all of them. "Screen" means the visible pane text is checked for approval dialogs and question forms, which only reach a transcript after you answer them. opencode needs the `sqlite3` command-line tool to read its database (see [Requirements](#requirements)).

Any other program in a pane still shows up with a live preview and is covered by search. Adding an agent means one file implementing the `Adapter` interface in [agent.go](agent.go); see [agent_omp.go](agent_omp.go) for a complete example.

## Install

```sh
brew install c0rwin/tap/paneboard
```

or with Go 1.26+:

```sh
go install github.com/c0rwin/paneboard@latest
```

or grab a binary from [Releases](https://github.com/c0rwin/paneboard/releases) (macOS and Linux, amd64 and arm64).

On Linux, Releases also has packages that pull in tmux for you (amd64 and arm64; pick the file for your architecture):

```sh
sudo apt install ./paneboard_<version>_amd64.deb                 # Debian, Ubuntu
sudo dnf install ./paneboard-<version>-1.x86_64.rpm              # Fedora, RHEL
sudo apk add --allow-untrusted ./paneboard_<version>_x86_64.apk  # Alpine
sudo pacman -U ./paneboard-<version>-1-x86_64.pkg.tar.zst        # Arch
```

<details>
<summary>Verifying a release download</summary>

Every archive and Linux package, each archive's SBOM (`*.sbom.json`) and `checksums.txt` are signed with [cosign](https://github.com/sigstore/cosign) by the release workflow, without a long-lived key; the signature bundle sits next to each file as `*.sigstore.json`. To check an archive:

```sh
cosign verify-blob \
  --bundle paneboard_0.4.2_darwin_arm64.tar.gz.sigstore.json \
  --certificate-identity-regexp '^https://github.com/C0rWin/paneboard/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  paneboard_0.4.2_darwin_arm64.tar.gz
```

Archives and packages also carry GitHub build provenance, which needs only `gh`:

```sh
gh attestation verify paneboard_0.4.2_darwin_arm64.tar.gz -R C0rWin/paneboard
```

Releases before 0.4.2 are not signed.
</details>

Then add the key binding and the status counter to tmux:

```sh
paneboard install-tmux >> ~/.tmux.conf
tmux source-file ~/.tmux.conf
```

That binds `Alt+a` to open the dashboard in a popup (tmux 3.2+). With [TPM](https://github.com/tmux-plugins/tpm) you can use `set -g @plugin 'c0rwin/paneboard'` instead; set `@paneboard-key` to pick another key.

Check that everything is wired up:

```sh
paneboard doctor
```

Want to look around first? `paneboard demo` runs the dashboard on made-up sessions, no tmux needed.

## Requirements

paneboard is one binary. These are the programs it runs:

| Program | Needed for | | Install |
|---|---|---|---|
| `tmux` 3.2+ | the panes it watches, the popup | required | `brew install tmux` / `apt install tmux` |
| `ps`, `lsof` | finding the agent under each pane and the transcript it has open | required | part of macOS; `apt install lsof` |
| `git` | branch, commits and changes per session, `d` diff, `R` review | optional | `brew install git` / `apt install git` |
| `gh` | pull request, checks and review comments of the branch | optional, network | `brew install gh`, then `gh auth login` |
| [`tuicr`](https://tuicr.dev/) | `R`: side-by-side review, comments go back to the agent | optional | `brew install tuicr` |
| `sqlite3` | opencode sessions | optional | part of macOS; `apt install sqlite3` |
| `terminal-notifier` | macOS notifications that jump to the pane when clicked | optional | `brew install terminal-notifier` |
| `osascript` | plain macOS notifications without terminal-notifier | optional | part of macOS |
| `notify-send` | Linux notifications | optional | `apt install libnotify-bin` |
| `kitten` | raising the kitty window when jumping to a pane (with `open` on macOS) | optional | comes with kitty |

A missing optional program only turns its feature off. To keep paneboard from running one even when it is installed, list it in the config:

```toml
[tools]
disabled = ["gh", "tuicr"]
```

The feature then says why it is off (`R` shows "review is off: tuicr is disabled in …"). Required programs cannot be disabled, and an unknown name is a config error. `paneboard doctor` lists every program with its state: found, not installed or disabled.

## Keys

| Key | Action |
|---|---|
| `↑↓` `j` `k`, wheel | move the selection |
| `pgup` `pgdn`, `home` `end` (`g` `G`) | move a page, or to the first or last session |
| `enter`, click | open the pane |
| `r` | reply to the agent, approve its tool call, or open its question |
| `space` | mark sessions; `r` then sends one reply to all of them, `esc` clears the marks. Panes with a dialog open or a half-typed draft are skipped and stay marked |
| `n` | jump to the next session waiting on you |
| `a` | mark seen: mute a waiting session until it changes |
| `z` | snooze a session (`30m`, `2h`, minutes); `z` again wakes it |
| `d` | the session's diff since it started; `d` or `esc` closes it |
| `e` | the session's changed files; `↑↓` pick one, `enter` opens its diff, where `↑↓` move the line cursor and `←→` step through the files; `R` opens the file in tuicr; `esc` steps back |
| `c` | the agent's plan and last reply, to comment on line by line. There and in a file opened from `e`, `c` comments on the cursor's line, or on the range marked with `v`; `alt+enter` adds a line, an empty comment deletes it. `r` sends every comment with the reply; sent ones on files show ✓ once the agent changed their lines, ○ until then |
| `s` | the pane preview over the whole detail pane, to follow what the agent prints; `s` or `esc` goes back |
| `R` | review the session's changes in [tuicr](https://tuicr.dev/) (needs `git` and `tuicr`); your comments open in the reply composer for the agent, a long review goes to a file the agent reads. A session that edited several repositories or worktrees asks which one first; later rounds offer only what is new |
| `/` | filter by task, request, reply, path or status |
| `f`, `ctrl+f` | search the scrollback of every pane |
| `ctrl+u` `ctrl+d`, `shift+↑↓` | scroll the pane preview by half its height, or the diff when it is open |
| `tab` | show or hide plain shell panes |
| `?` | help |
| `esc` | close the diff or the full screen, clear marks, clear the filter, then quit |
| `q` | quit |

In the reply box, `enter` sends (to every marked session when some are marked), `alt+enter` adds a line, `tab` inserts the agent's suggested next message, `y` approves a pending tool call, and `ctrl+o` opens the pane instead.

## Configuration

Optional, in `~/.config/paneboard/config.toml`:

```toml
[stuck]
quiet = "10m"   # working, but nothing logged and no tool running
tool  = "30m"   # a tool call without a result
wait  = "45m"   # waiting on subagents or background jobs
idle  = "1h"    # waiting on you this long counts as idle
hung  = "10m"   # a tool's processes with no CPU and no network; "0" turns it off

[notify]
on = ["stuck"]  # also: "needs-you", "your-turn", "done"

[agents]
disabled = []   # e.g. ["codex"]

[git]
pr = true             # ask gh for the branch's pull request; needs gh logged in
pr_refresh = "2m"     # per branch; default branches are never queried
unpushed = "mark"     # finished with unpushed work: mark, needs-you or off

[push]                # send events to your phone; both are optional
on = ["stuck", "needs-you"]
ntfy = ""             # e.g. "https://ntfy.sh/my-agents"
telegram_token = ""   # bot token from @BotFather
telegram_chat = ""    # your chat id

[theme]
name = "auto"         # auto, dark or light
# colors = { stuck = "#ff5555", selection = "#44475a" }
# roles: stuck need blocked turn working done idle unknown accent dim fg selection badge-text

[tools]
disabled = []         # optional programs never to run, see Requirements
```

The daemon picks up an edited config within a couple of seconds. A config with an error is not applied; `paneboard doctor` shows what is wrong with it.

On macOS, install `terminal-notifier` and clicking a notification jumps to the pane. On Linux notifications go through `notify-send`.

## How it works

```mermaid
flowchart LR
  tmux[tmux panes] --> d[paneboard daemon<br/>every 2s]
  ps[process tree + lsof] --> d
  tr[agent transcripts<br/>~/.claude ~/.codex ~/.pi ~/.omp<br/>~/.gemini opencode.db] --> d
  git[git + gh, cached] --> d
  d --> s[(~/.cache/paneboard/state.json)]
  s --> ui[paneboard ui]
  s --> st[paneboard status]
```

The daemon starts on its own the first time `paneboard ui` or `paneboard status` runs, and it keeps itself to one instance. Transcripts are read incrementally, so a 30 MB session costs nothing after the first pass. Approval dialogs only reach a transcript after you answer them, so for those the daemon also looks at the pane's visible text.

Everything stays on your machine. paneboard reads transcripts and pane contents; the only network traffic is `gh` asking GitHub about pull requests (turn it off with `[tools] disabled = ["gh"]` or `[git] pr = false`) and the push targets you configure.

## Quick access from anywhere (kitty, optional)

kitty's [quick access terminal](https://sw.kovidgoyal.net/kitty/kittens/quick-access-terminal/) can show the dashboard over any app with a global hotkey. Put this in `~/.config/kitty/quick-access-terminal.conf`:

```
kitty_override shell=paneboard ui
edge center-sized
lines 48
columns 210
hide_on_focus_loss yes
```

Run `kitten quick-access-terminal` once, then assign a shortcut to "Quick access to kitty" in System Settings → Keyboard → Keyboard Shortcuts → Services. Opening a pane from there switches your most recent tmux client to it and brings its kitty window to the front.

## Known limitations

- pi, Codex, opencode and Gemini do not keep their transcript open, so paneboard matches it by working directory and start time, sharing a directory's sessions among the panes running there. A session started after a second pane opened in the same directory counts as that pane's, and an agent started outside tmux in the same directory can be mistaken for a pane's.
- Gemini CLI before the chat-recording releases (e.g. 0.1.x) writes no session file; paneboard then shows only the pane.
- opencode 1.x databases are not read.
- The hung check reads CPU time from `ps` in whole seconds, so a command that uses under a second in 10 minutes and holds no network connection counts as idle, e.g. `sleep 900` or `tail -f`.

## Troubleshooting

- **No colors.** paneboard honors `NO_COLOR`. Agent shells often export `NO_COLOR=1`, and tmux may have inherited it if an agent started the server. Check with `tmux show-environment -g | grep NO_COLOR`.
- **An agent is listed but has no details.** Run `paneboard doctor`: it counts detected panes and transcripts per agent. Transcripts are found through `lsof` and the agent's session directory, so the agent needs to have written at least one message.
- **A session shows unknown.** The agent writes records paneboard doesn't recognize, usually after the agent was updated. `paneboard doctor` lists them with the agent's version; please open an issue with that output.

## License

MIT
