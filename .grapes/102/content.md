## Goal
Attaching to a session no longer hands the user's terminal to Vineyard's
server. The TUI draws the agent's terminal itself, full size, and passes the
user's input on, so it keeps running: statuses, the session list, and peer
updates stay live, and the server stops being a second user interface.
Follows the research in #100; stage 5 of #92.

## Description
Today attaching runs `tea.Exec` with `Backend.AttachCommand`
(`internal/tui/app.go`, four call sites), which blocks the TUI's loop and
passes the user's terminal's file descriptors to the server. The server then
renders the terminal (`internal/vterm/attach.go`, 607 lines), draws a status
bar (`internal/vterm/bar.go`, 195), and forwards the user's raw input.

#100's spike (`.grapes/100/spike/main.go`) showed the other way works with
Claude Code 2.1.333: a Bubble Tea program drew the program's emulator, full
size, and passed on input as Bubble Tea parsed it, re-encoded by the
emulator for the modes the program set (`vt.Emulator.SendKey`, `SendMouse`,
`Paste`).

Proposed:
- **A server call `Input(name, events)`**, which encodes each event with the
  terminal's emulator: keys (`uv.Key` fields), pastes (bracketed when the
  program asked), mouse clicks, releases, motion, and wheel, and focus in and
  out (the program asked for focus reports, mode 1004). It only adds to the
  wire (#98).
- **The screen** from `Capture` while attached, at frame rate. If that costs
  too much with several Vineyards open, a call that returns the screen only
  when its fingerprint changed (the server already keeps it, `renderHash`).
- **An attached mode in the TUI**: the terminal takes the whole screen but
  for a status line, which replaces the server's bar (title, the other
  sessions' statuses, the detach and toggle keys). `tea.View` takes the
  program's cursor position and visibility, its mouse mode (none, cell
  motion, all motion), and focus reporting. The detach and toggle keys stay
  with the TUI; every other key, paste, and mouse event goes to `Input`. A
  wheel over a program that takes no mouse scrolls its scrollback, as the
  preview pane does.
- **Removed once nothing uses them**: the server's attach rendering and bar,
  and the attach connection's file-descriptor passing. Attaching to a
  session on a server of an older protocol still goes through its executable
  (`AttachThroughServer`) until those servers are gone.

## Context
- Measured in the spike (`scripts/drive`, tmux as the outer terminal):
  typing, ctrl+w, ctrl+a, ctrl+u, ctrl+c, End, PgUp, PgDn, Up for history,
  shift+tab, alt+enter for a newline, Esc to interrupt, a bracketed two-line
  paste, a slash-command menu, the trust and permission prompts with arrows
  and Enter, the mouse wheel scrolling the transcript, and resizing all
  worked. About 4% of one core at 60 frames a second, idle or not.
- The emulator needs `internal/vterm`'s parser fix for byte `0x9C`; without
  it the spike drew stale text into Claude Code's menus.
- Not covered by the spike: keys that only the kitty keyboard protocol tells
  apart, such as shift+enter. `charmbracelet/x/vt` v0.1.0 encodes legacy
  keys only ("TODO: Support Kitty"), and today's attach does no better: the
  emulator does not answer the program's kitty queries, so Claude Code uses
  legacy keys either way. Focus events and clicks were not tried.

## Acceptance Criteria
- [x] Attaching keeps the TUI running: a status that changes while attached
  shows in the status line at once.
- [x] Claude Code is fully usable attached: the spike's list above, plus
  focus events.
- [x] Detach and toggle keys work as configured.
- [x] The TUI no longer hands the user's terminal to a server that draws
  frames; `TestCallsOnlyGrow` records `Frame` and `Input`. (The server's
  attach rendering and bar stay; see the `[DECISION]` comment.)
- [x] Screenshots in the PR of a session attached, with its status line.

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./... && go test ./...
```
Then attach to a Claude Code session in a development build and go through
the list in Context, and start a second session that finishes while attached.

## Pass Criteria
Checks pass; every listed input reaches Claude Code as typed; the second
session's status changes in the status line while attached.
