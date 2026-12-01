### 2026-12-01T14:50
[STARTED] `internal/vterm/handover.go`: `HandOver`, the state file, `adopt`; `newTerminal` and `Server.run` shared by starting and adopting; a client with a newer server command triggers it.

### 2026-12-01T14:52
[DECISION] Two changes from the description. The trigger compares when the executables were written (`VersionReply.Built`, the server's executable's modification time, against the client's server command's): a hash or `main.version` says two builds differ but not which is newer, and two Vineyards of different builds open at once would hand the server back and forth; an older Vineyard now uses a newer server, whose calls only grow. The successor learns of the state from `VINEYARD_ADOPT` rather than `--adopt` arguments, so `vineyard server <socket>` and the test binary's server mode need no change.

### 2026-12-01T15:00
[FINDINGS] Every client's connection closes at the exec, and the first call after it failed: `Exists` said false, which the TUI's status poll would take for an ended agent. Calls failing with `rpc.ErrShutdown`, which means the connection had closed before the call went out, are now made again on a new connection.

### 2026-12-01T15:04
[FINDINGS] First real run: after a handover while attached, the session's screen was garbled at the pane's width. Two causes. Replaying all output at the terminal's last size put output written at another size elsewhere, and Claude Code never redraws its conversation; the output is now kept in parts with the size each was written at, and replayed at those sizes. And the repaint set the pseudo-terminal back to the size handed over after the TUI had resized the terminal to its pane, so Claude Code drew 120 columns into an 82-column emulator; the repaint now takes the terminal's lock and its current size. `TestHandOverKeepsTheTerminals` compares the screen before and after with output at two sizes, and fails with a one-size replay.

### 2026-12-01T15:07
[VERIFY] `gofmt -l .` clean; `go vet ./...` exit 0; `go test -count=1 ./...` all pass, 8.3 s wall (`internal/vterm` 7.5 s). `TestHandOverKeepsTheTerminals` (0.55 s): a newer copy of the test binary takes over; same process ID; screen identical with output at two sizes; reported status kept; the program got the attribute answer once (twice when `forward` drops nothing: checked); the older client reconnects; the program's exit is noticed.
Real terminal (`scripts/drive`, Claude Code 2.1.333): attached to a session, `vineyard2 send …` from a newer copy handed over in 22 ms ("handing 1 terminals over", "20607 bytes of output replayed", "server took over", same process 474459). The TUI showed "attach: Vineyard's server was updated; attach again", the pane showed the conversation cleanly, and the message was delivered and answered ("● after the update"). Attached again at once. A second handover while detached left the screen identical, then repainted. Screenshot `.grapes/101/tmp/detached.png`. PASS.
