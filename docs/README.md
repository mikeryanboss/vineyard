# Vineyard Project Guide

Short orientation for contributors and coding agents. Read this first; follow
links only as far as the task requires.

## What Vineyard Is

A Go terminal application that runs coding agents in parallel. A session is one
agent program in a detached terminal of Vineyard's own server, working in its own git worktree and branch. The TUI lists sessions,
mirrors the selected agent's screen, shows its diff, its issue, and its
conversation (prompts, responses, and Claude Code's recaps), lists Claude
Code's subagents under it
with their status, and hands the terminal to the server when the user
attaches. Its issues screen is the [grapes](https://github.com/Mibokess/grapes)
issue tracker, embedded, and links each issue to the sessions working on it.

## Runtime Mental Model

```text
main.go
  -> find the repository, load .vineyard/config.toml
  -> make the clients of Vineyard's servers: this protocol's, and older ones on demand
  -> reconcile sessions.json with git worktrees and live terminals, under its lock;
     each session runs on the server of the protocol it records
  -> load grapes for the repository's .grapes directory, if any
  -> run the root TUI model (internal/tui/app.go)
       polls each session's server: selected screen (150ms), all statuses and screens (1s, quicker after a detach) -> running/ready/blocked
       reloads sessions.json (1s): other Vineyards on the repository change it
       polls git: selected diff, others' line counts (2s)
       runs lifecycle operations in commands -> result messages -> state
  -> sessions keep running on their servers after exit
```

## Where to Look

| Task | Start here | Then read |
| --- | --- | --- |
| CLI, flags, startup | `main.go` | `internal/config/config.go` |
| `vineyard sessions`, Claude Code agent names | `sessions.go` | `internal/agent/claude.go`; Grapes in `architecture.md` |
| `vineyard send`, cross-harness peer messages | `send.go` | `internal/vterm/typing.go`; Peer Messages in `architecture.md` |
| Debugging a failure, logs, driving the TUI | Debugging in `development.md` | `runDebug` in `main.go`, `scripts/drive` |
| Session lifecycle (create, pause, resume, kill, push) | `internal/session/manager.go` | `internal/git/git.go` |
| Session fields, persistence, locking | `internal/session/session.go`, `store.go` | `leader.go`, `lock_unix.go` |
| Several Vineyards on one repository | Several Vineyards in `architecture.md` | `adopt` in `internal/tui/saved.go` |
| Agent status: reports and the screen guess | `internal/vterm/status.go` | `applyStatus` in `internal/tui/status.go`; Status Detection in `architecture.md` |
| Typing into agents: first prompts, auto-yes, prompts on the screen | `internal/vterm/typing.go` | `internal/agent/`; Typing Into Agents in `architecture.md` |
| What Vineyard knows about an agent program: launch, resume, prompts, transcripts | `internal/agent/` (a file per agent) | `For` in `internal/agent/agent.go` |
| A server updating to a newer executable, keeping its agents | `internal/vterm/handover.go` | `Client.newer` in `internal/vterm/client.go`; Handing over in `architecture.md` |
| The server a session runs on | `terminal` in `internal/session/manager.go` and `internal/tui/backend.go` | `vineyards.go`; Protocols side by side in `architecture.md` |
| Vineyard's server | `internal/vterm/daemon.go`, `client.go` | `vterm.go`, `attach.go`; Vineyard's Server in `architecture.md` |
| Attaching: the terminal drawn by the TUI, its status line, input | `internal/tui/attached/`, `updateAttached` in `internal/tui/attach.go` | `internal/vterm/input.go`; Attached in the TUI in `architecture.md` |
| Attaching through the server, for servers without frames | `internal/vterm/attach.go`, `bar.go` | `attachment` in `internal/tui/attach.go` |
| Servers of several protocols, after an update | `vineyards.go` | Protocols side by side in `architecture.md` |
| Diff collection | `internal/git/diff.go` | |
| Diff parsing, changed-word ranges | `internal/diff/diff.go` | |
| Diff rendering | `internal/tui/diffview/` | `spans.go` for highlighting and wrapping |
| Root model, keys, polling, layout | `internal/tui/app.go` (`Model`, `Update`), `keys.go`, `status.go`, `view.go` | `internal/tui/backend.go` |
| Mouse | `handleMouse`, `dragResize` in `internal/tui/mouse.go` | TUI Message Flow in `architecture.md` |
| Session list | `internal/tui/list/` | |
| Moving a session in the list | `moveKey` in `internal/tui/keys.go`, `dragSession` in `mouse.go`; `DragDelta` in `internal/tui/list/list.go` | `Store.Arrange` in `internal/session/store.go` |
| Live preview and scrollback | `internal/tui/preview/` | |
| Dialogs | `internal/tui/dialog/` | |
| Config screen | `internal/tui/settings/` | `SaveConfigMsg` in `internal/tui/app.go` |
| Theme, key bindings, shared messages | `internal/tui/common/` | `internal/config/keys.go`, Key Bindings in `architecture.md` |
| Issues screen, sessions linked to issues | `internal/tui/issues.go` | Grapes in `architecture.md` |
| Issue tab | `refreshIssue` in `internal/tui/issues.go` | `internal/tui/textview/` |
| Prompt of a session started from an issue | `internal/prompt/`, `promptData` in `internal/tui/issues.go` | templates in `internal/config/templates.go`, `ForIssue` in `internal/tui/dialog/` |
| Terminal tab | `shellCmd` in `internal/tui/screens.go` | Terminal Tab in `architecture.md` |
| Recap tab | `refreshRecap` in `internal/tui/recap.go`, `internal/tui/recapview/` | `internal/recap/`, Recaps in `architecture.md` |
| Subagent rows, their status, opening a subagent | `internal/subagent/` (`transcript.go` reads the transcripts, `subagent.go` the screen) | `openSubagent` in `internal/tui/subagents.go`, Subagents in `architecture.md` |
| A selected subagent's tabs | `refreshShown` in `internal/tui/screens.go`, `refreshTranscript` and `renderAgentRecap` in `subagents.go`, `shownIssues` in `issues.go` | `TreeDiff` in `internal/tui/backend.go`, Subagents in `architecture.md` |
| Releases | `.github/workflows/auto-tag.yml`, automatic on merge | Releases in `development.md` |
| Dev container (Docker / Podman) | `.devcontainer/devcontainer.json`, `.devcontainer/Dockerfile` | Dev Container in `development.md` |
| Re-record the README demo | `doc/vhs/demo.tape` | README Demo in `development.md` |

## Repository Map

```text
main.go                    CLI and TUI bootstrap
vineyards.go               Vineyard's servers, one per protocol
sessions.go                `vineyard sessions`: sessions, their program, issues, and Claude Code agents as JSON
send.go                    `vineyard send`: cross-harness peer messages between sessions
internal/config/           config schema, defaults, data directory layout
internal/git/              git CLI wrapper: worktrees, commits, pushes, diffs
internal/vterm/            Vineyard's terminal server and its client
internal/logfile/          the logs failures leave: append, restart past 1 MB, tail
internal/session/          session model, lifecycle manager, store
internal/agent/            what Vineyard knows about each agent program, a file per agent
internal/diff/             unified diff parser
internal/recap/            Claude Code and Antigravity CLI transcripts: titles, prompts, responses, and recaps
internal/subagent/         Claude Code's subagents: read from its transcripts and screen, opened by its keys
internal/prompt/           rendering an issue session's prompt from a template
internal/tui/app.go        root Bubble Tea model: its state, messages, and Update
internal/tui/*.go          the root model's work by concern: status.go, keys.go, mouse.go,
                           view.go, attach.go, issues.go, lifecycle.go, ...
internal/tui/backend.go    the root model's seam to the server, git, and storage
internal/tui/list/         session list view
internal/tui/preview/      terminal mirror view
internal/tui/attached/     the terminal the user is attached to, drawn full size, and its status line
internal/tui/diffview/     diff view
internal/tui/recapview/    collapsible recap pane view
internal/tui/textview/     scrollable text pane of the issue and subagent transcript tabs
internal/tui/dialog/       new-session and confirmation dialogs
internal/tui/settings/     config screen
internal/tui/common/       theme, keys, messages
internal/tui/testutil/     golden-file helpers and fixtures
.grapes/                   this repository's own issues
doc/                       README demo GIF and its VHS tape
scripts/drive              drives a development build in tmux, for debugging and screenshots
scripts/shot               renders a captured screen to a PNG for a pull request
.devcontainer/             hardened dev container for Docker and rootless Podman
.github/workflows/         tag each program change, release with GoReleaser
```

## Invariants Worth Knowing

- Nothing blocks `Update`. Every server, git, or file operation runs in a command
  and reports back with a message. Building an `*exec.Cmd` for attach is the
  only exception, and it runs nothing.
- Session operations return updated `Session` values instead of mutating
  shared state; the root model applies them when their message arrives.
- Results are tagged with a session ID. A capture or diff for a session that is
  no longer the one shown must be dropped, never displayed.
- Vineyard's server is the one place that decides what a terminal's program
  is doing; ask it (`Statuses`) instead of judging screens. It also types
  into agents on its own; the TUI never does, except as the user asks.
  Where the server keeps no statuses, as before protocol 8, a screen counts as "still" only
  after two equal fingerprints.
- Diffs never touch the worktree's index; the agent is working in it.
- Killing a session keeps its branch whenever the branch has commits.
- Git owns worktree paths and live branches. Never save a path in
  `sessions.json`, and read a session's branch from its worktree before acting
  on it.
- Every message the root model does not handle goes to the embedded grapes
  model, shown or not; its file watching and reloads depend on it.
- Several Vineyards may share a repository. Change saved sessions one at a
  time through `Backend.Add`, `Replace`, or `Remove`, and their order through
  `Arrange`, never by writing the whole list.
- Never press Esc in Claude Code unless the screen shows its agent list
  focused: anywhere else Esc interrupts the agent.
- Vineyard's server listens on a socket named `vineyard`, or
  `VINEYARD_SOCKET`, followed by its protocol (`vineyard-p8`).
- Change `protocol` in `internal/vterm/daemon.go` with any change to the
  server's calls. A running server outlives the Vineyard that started it, so
  each protocol's server has its own socket: after an update, agents keep
  running on the older server and new sessions start on the new one
  (`vineyards.go`). Vineyard shows those agents, and attaches to them through
  the older server's own executable (`vterm.AttachThroughServer`), whose
  `attach` command's arguments must never change.
  Raise `sameCallsSince` with any change to a call's arguments or results,
  and never change `Version` or `Exists`, through which a Vineyard asks older
  servers whether their agents still run.

## Verify a Change

```sh
go test ./...
go vet ./...
```

For runtime design, read [architecture.md](architecture.md). For testing and
change recipes, read [development.md](development.md).
