# Contributing

Bug reports with a screenshot or the output of `paneboard doctor` help the most. For a wrong status, say which agent and version, what the pane showed, and what paneboard said.

## Building

```sh
go build -o paneboard .
go test ./...
./paneboard demo      # the dashboard on invented sessions
```

To run a development daemon beside an installed one, give it its own cache directory:

```sh
PANEBOARD_CACHE_DIR=/tmp/pb-dev go run . daemon
```

and read `/tmp/pb-dev/state.json`.

The README images are rendered from demo mode with [vhs](https://github.com/charmbracelet/vhs): `docs/demo.tape` for the GIF, `docs/screens.tape` and `docs/light.tape` for the screenshots, `rsvg-convert docs/social.svg -o docs/social.png` for the social preview. Build `./paneboard` first.

## Adding an agent

An agent is one adapter file plus a transcript reader. Start from the closest existing one: `agent_omp.go` reads a terminal title, `agent_claude.go` finds its transcript through a pid file, `agent_codex.go` through the session's own metadata.

1. Create `agent_<name>.go` and register it from `init`:

   ```go
   func init() { register(myAdapter{}) }
   ```

2. Implement `Adapter` (see `agent.go`):
   - `Matches(args)` recognises the agent's process from its full argv. Node-based CLIs show up as `node /path/to/cli.js`; `scriptName` helps.
   - `ParseTitle` reads the terminal title, if the agent puts its state there. Return `ok=false` when it carries nothing reliable.
   - `Transcript` finds the session file from the files the process has open, the pane's directory and the process start time.
   - `NewTailer` returns a reader that fills a `Session` incrementally. For append-only JSON lines, embed a `lineFile` (`follow.go`); for files rewritten as a whole, re-parse on mtime change.
3. Optional capabilities, only if the agent needs them:
   - `Screen(text)` spots approval dialogs and question forms in the visible pane text.
   - `Input(screen)` finds a draft in the input box, so a reply replaces it instead of appending.
   - `ApproveKeys()` are the tmux keys that accept a pending approval.
   - `LiveState(pid)` reads a state file the agent keeps for its process.
4. Tests go next to the adapter, with fixtures under `testdata/<name>/`. Write fixtures by hand in the real format with made-up content. Never commit a real transcript: it holds someone's work.

## Pull requests

- `gofmt`, `go vet`, `golangci-lint run` and `go test -race ./...` must pass; CI runs them on Linux (lint on Linux only) and the tests on macOS too.
- Keep comments short and about why, not what.
- One topic per pull request. Describe what changed for the user, not how you got there.
