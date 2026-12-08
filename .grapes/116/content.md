## Goal
Remove the `60×12` minimum terminal size gate and make Vineyard's TUI work cleanly at any terminal size, including mobile SSH screens, by responsively switching between a side-by-side split view and a full-screen single-pane view.

## Description
Vineyard currently refuses to render below `60×12` cells (`"Vineyard needs at least 60×12 cells."`), which blocks using Vineyard on narrow desktop panes and mobile SSH clients (typically 36–60 columns wide).

When the terminal is narrower than `splitWidth` (70 columns), Vineyard switches to a full-screen single-pane layout driven by `focus`:
- On `focusList`, the session list fills the width of the screen.
- On `focusPane` (or `zoomed`), the detail pane fills the width of the screen, with a clickable back header showing the selected session's status and title.
- Pressing `enter`, `l`/`right`, `tab`/`shift+tab`, or double-clicking a session on the narrow list opens its full-screen pane; `esc`/`h`/`left`/`q`, `ctrl+q`, or clicking the header returns to the list.
- Quick-check actions (`o` attach, `t` shell, `i` issues) still work directly from the list; inside the pane, `enter` attaches on Preview, opens the shell on Terminal, and opens grapes on Issue.
- Resizing across `splitWidth` transitions seamlessly between split and single-pane layouts without reflowing agents when only browsing the narrow list.
- Header, tab bar, status bar hints, dialogs, settings, and pane subviews (`preview`, `diffview`, `recapview`, `textview`) adapt gracefully to narrow widths and short heights without panicking or overflowing the terminal bounds.

## Context
- `internal/tui/app.go`: `minWidth`, `minHeight`, `layout`, `paneContentSize`, `agentSize`, `setFocus`, `Update` (`tea.WindowSizeMsg`, `previewTickMsg`).
- `internal/tui/view.go`: `View`, `render`, `renderHeader`, `tabLabels`, `tabAt`, `renderPane`, `renderStatusBar`.
- `internal/tui/keys.go`: `handleKey` for `focusList` and `focusPane`.
- `internal/tui/mouse.go`: `handleMouse`, `dragResize`, `enter`.
- `internal/tui/screens.go`: `refreshShown`, `captureCmd`, `shellCmd`.
- `internal/tui/dialog/dialog.go`: `NewSessionDialog`, `NewRename`, `NewConfirm`, `NewPick` width/inner clamping.
- `internal/tui/settings/settings.go`: responsive single-pane narrow settings view and clamped picker.
- `internal/tui/textview/textview.go`, `internal/tui/preview/preview.go`, `internal/tui/diffview/diffview.go`, `internal/tui/recapview/recapview.go`: wrapping and clamping at small sizes.

## Acceptance Criteria
- [x] Terminals smaller than `60×12` render the TUI instead of the minimum-size error message, including while attached.
- [x] Below `70` columns (`splitWidth`), Vineyard displays either the full-screen session list (`focusList`) or the full-screen detail pane (`focusPane`), and switches back to side-by-side layout at `>= 70` columns on resize.
- [x] In narrow mode, navigating from the list to the pane (`enter`, `l`/`right`, `tab`, double-click), switching tabs inside the pane (`tab`/`shift+tab` or clicking tabs), acting from the pane (`enter` on Preview/Terminal/Issue), and returning to the list (`esc`/`h`/`left`/`q`, `ctrl+q`, clicking the back header) all work.
- [x] Browsing the session list in narrow mode does not resize or capture hidden agent previews; opening the pane captures at full mobile pane width.
- [x] Header, tab bar, status bar, dialogs, settings, and subviews fit cleanly within terminal width and height across mobile portrait (~40×30), mobile landscape (~80×16), and extreme small sizes (e.g. 20×8, 12×4) without panics or line-width overflow.
- [x] `gofmt -l .`, `go vet ./...`, and `go test ./...` pass, and the TUI is verified in a real tmux terminal at narrow/mobile and wide sizes.

## Verify
Run from the repository root:
```bash
gofmt -l .
go vet ./...
go test ./...
```
Plus drive the built binary in tmux at mobile (e.g. `42×32`) and desktop (`120×35`) sizes and capture screenshots.

## Pass Criteria
- `gofmt -l .` prints nothing; `go vet ./...` and `go test ./...` exit 0 in under 10s.
- Screenshots confirm clean mobile list, mobile detail pane (with compact tabs and back header), mobile dialogs/settings, and seamless responsive resize to desktop split view.
