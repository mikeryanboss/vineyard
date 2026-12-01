## Goal
Vineyard's server types into the agents it runs: a session's first prompt,
peer messages, and auto-yes answers. They then arrive with no TUI open and
while the user is attached, through one path instead of three. Stage 2 of #92;
settles #24.

## Description
Three mechanisms type into agents today, each judging on its own when an
agent is ready:

- The TUI that holds `.vineyard/lock` (`session.Leader`) delivers
  `Session.PendingPrompt` and answers auto-yes prompts in `applyStatus`
  (`internal/tui/app.go`), with `promptCmd` and `enterCmd`. With no TUI open,
  or while the user is attached (`tea.Exec` blocks the TUI), neither happens.
- `vineyard send` (`send.go`) guesses readiness with `awaitStill`, queues in
  `.vineyard/inbox/<id>.json` (`internal/session/inbox.go`, two flocks per
  session), and starts a detached `vineyard drain` that polls every second.
- Prompts are recognised by fixed strings (`internal/session/screen.go`) that
  Claude Code no longer shows (#24).

Since #93 the server knows each terminal's status: what Claude Code reports
through OSC 7501, else a guess from the screen. The server takes over typing:

- **One queue per terminal**, in the server's memory: it ends with the
  terminal, as the program does. `Start` takes the first prompt, queued
  before anything else. A new call, `Send`, queues a text and waits briefly to
  say whether it was delivered.
- **Delivered when the terminal is ready**: the program reports `idle` or
  `done`; or, reporting nothing, its screen is non-blank, has stayed still for
  `stillFor`, and shows no known permission or trust prompt; and for Claude
  Code, its subagent list is not focused. One text at a time, so each waits
  for the agent to finish the last.
- **Not into a human's draft**: while the user has typed into an attached
  terminal and not pressed Enter, nothing is typed.
- **Confirmed**: the server counts the times a reporting program starts
  working. If no new start follows a delivery's Enter within a moment, it
  presses Enter once more: Claude Code sometimes takes the Enter after a
  paste as a newline (#24, problem 2).
- **Auto-yes on the server**: `Start` takes it, and a new call, `SetAutoYes`,
  changes it. The server answers each `blocked:kind=permission` report once.
  Claude Code's trust prompt preselects "No, exit", so it is answered with
  Down and Enter; its permission prompts preselect "Yes", answered with Enter.
  Programs that report nothing are answered by the screen strings, as before.

Removed: the inbox, `vineyard drain`, `awaitStill`, the TUI's delivery and
auto-yes code, and its trust and permission detection. The lead role stays
for saving conversation IDs, which is not typing.

## Context
- Measured with Claude Code 2.1.333 (`.grapes/96/tmp/probe.py`, a fresh
  `git init` directory): the trust prompt reports
  `blocked:kind=permission:msg="trust this folder"` at 0.2 s and lists
  "❯ No, exit" then "Yes, I trust this folder", unnumbered. The digit 1 did
  nothing. Down at 3 s and Enter at 4 s gave `clear` at 4.0 s and `idle` at
  4.2 s; a prompt typed at 10 s gave `working`, then `done`.
- From #93: permission prompts report `blocked:kind=permission:msg="approve
  Write: <path>"` and offer "1. Yes", "2. Yes, and switch to accept edits",
  "3. No", with "Yes" selected.
- `internal/vterm/status.go`: `terminal.status`, `programStatus`.
  `internal/vterm/attach.go`: the attach loop writes the user's keys to
  `t.emu.InputPipe()`.
- Sessions on an older protocol's server keep running, but take no peer
  messages and get no auto-yes; `vineyard send` says so. They gain both when
  restarted.
- Protocol 9: `Send` and `SetAutoYes` are new calls and `StartArgs` gains
  fields, which older servers ignore. `sameCallsSince` stays 1.

## Acceptance Criteria
- [x] A session started with a prompt gets it once the agent is ready, with
  no TUI open after the start.
- [x] `vineyard send` queues on the server; the message is delivered once the
  recipient is ready, also while the user is attached; nothing is left in
  `.vineyard/inbox/` and no `vineyard drain` process runs.
- [x] Nothing is typed while the attached user has an unsent draft.
- [x] Enter is pressed again when a reporting program does not start working
  after a delivery.
- [x] With auto-yes, Claude Code's trust prompt is answered "Yes, I trust this
  folder" and its permission prompts "Yes"; without it, the list shows the
  prompt's message (#93) and nothing is typed.
- [x] Toggling auto-yes in the TUI changes it on the server.
- [x] Tests cover queued delivery, the draft hold, the second Enter, and the
  auto-yes answers.
- [x] Docs: Status Detection and Peer Messages in `docs/architecture.md`.

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./... && go test ./...
```
Then with a development build and Claude Code, in a repository Claude Code
does not trust: start a session from an issue with `-y` and quit the TUI at
once; start one without `-y` and answer the trust prompt by attaching; send a
peer message with `vineyard send` to a working session while attached to it.

## Pass Criteria
Checks pass; both sessions start working on their prompts; the peer message
arrives once the recipient finishes its turn, while attached.
