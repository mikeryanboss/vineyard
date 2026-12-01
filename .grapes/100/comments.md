### 2026-12-01T15:14
[STARTED] Spike: a Bubble Tea program draws a program's `charmbracelet/x/vt` emulator, full size, and passes on input as Bubble Tea parsed it, re-encoded by the emulator (`SendKey`, `SendMouse`, `Paste`) for the modes the program set. Raw bytes were the other option: Bubble Tea sets the user's terminal's modes for itself (its keyboard enhancements, its mouse encoding), so raw bytes would arrive encoded for Bubble Tea, not the program.

### 2026-12-01T15:21
[FINDINGS] Spike `.grapes/100/spike/main.go`, run with Claude Code 2.1.333 through `scripts/drive` (tmux as the outer terminal), log in `.grapes/100/tmp/demo/spike.log`. Worked:
- typing; ctrl+w, ctrl+a, ctrl+u, ctrl+c, End, PgUp, PgDn; Up for history;
- shift+tab cycling the mode (manual, accept edits, plan);
- alt+enter inserting a newline (sent as ESC CR);
- Esc interrupting a running command;
- a two-line paste, which reached Claude Code bracketed;
- the `/` command menu;
- the trust prompt and a Write permission prompt, moved with Down and Up and answered with Enter ("hi" written);
- the mouse wheel scrolling Claude Code's transcript (it ran full screen with mouse modes 1000, 1002, 1003, 1006, all forwarded);
- resizing to 90×25.
About 4% of one core at a 16 ms frame tick, idle or working.
The spike first drew stale text into Claude Code's menus ("3. Nod.txt file creation"). The emulator's own text had it too. It lacked `internal/vterm`'s parser fix for byte `0x9C`; with the fix the menu read "3. No", as today's attach shows it.
Not tried: shift+enter under the kitty keyboard protocol (tmux has none; `vt` v0.1.0 encodes legacy keys only, as today's attach effectively does), focus events, clicks, and getting the screen from another process.
Screenshot: `.grapes/100/tmp/spike.png`.

### 2026-12-01T15:23
[DECISION] Build it: #102. The TUI draws the attached terminal and sends input to a new server call, `Input`, which encodes it with the terminal's emulator. The open input risk the issue named did not materialise for Claude Code; kitty-only keys stay as they are today.
