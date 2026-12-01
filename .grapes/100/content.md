## Question
Can the TUI draw an attached agent's terminal itself, full size, and pass the
user's keys and mouse to it, so the TUI never gives the screen away? Stage 5
of #92.

## Known evidence
- Attaching runs `tea.Exec` (`internal/tui/app.go`, `AttachCommand` in
  `internal/tui/backend.go`), which blocks the TUI's event loop until the user
  detaches. So the server became a second user interface: its own renderer
  and mouse handling (`internal/vterm/attach.go`, 600 lines), its own status
  bar (`internal/vterm/bar.go`, 195), and file-descriptor passing. Nothing in
  the TUI updates meanwhile (#61, #62, #89), and detaching has to check
  statuses quickly to catch up.
- The TUI already mirrors each agent's screen in the preview pane
  (`internal/tui/preview/`), from `Capture` once a second and 150 ms for the
  selected session.
- herdr-app (commit `256acfa`, `src/terminal.rs`, `src/vt.rs`) never gives the
  terminal away: each pane is an emulator the app draws in its own loop, and
  keys are encoded by the emulator library and sent to the server. It is a
  GPUI desktop app, not a terminal program, so its input arrives as events,
  not bytes.
- The open risk is input. Bubble Tea parses the user's terminal input into
  key and mouse events; the program behind needs bytes. Re-encoding events
  may lose keys Bubble Tea does not model, bracketed pastes, kitty keyboard
  protocol flags the program asked for, or mouse modes.

## Scope
- How the TUI would get the screen: pushed updates from the server (a
  subscription, which #92 left open) or faster `Capture` polling, and what
  each costs at 60 fps with several Vineyards open.
- How input would reach the program: Bubble Tea events re-encoded, or raw
  bytes from the TUI's input read before Bubble Tea parses them.
- What the server's attach code, status bar, and `through.go` would become.

## Deliverable
A spike in which Claude Code is fully usable from inside the TUI: typing,
pasting, arrow keys, ctrl keys, Esc, scrolling with the mouse, its permission
prompts, and resizing. A `[FINDINGS]` comment with what worked and what did
not, and a `[DECISION]`: an implementation issue, or drop the stage.

## Stopping condition
Claude Code works fully in the spike, or an input that cannot be passed
through is found and recorded with evidence.
