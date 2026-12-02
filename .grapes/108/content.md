## Goal
No server call, however long it hangs, freezes the TUI: Vineyard keeps drawing, keeps polling the other sessions, and lets the user detach and quit.

## Description
Three things let one stuck call stop everything:

1. **No deadlines.** `vterm.Client` (`internal/vterm/client.go`) clears the connection deadline after the handshake, and `callOnce` waits on net/rpc without a timeout. A call that never returns never returns its command's message.
2. **Shared in-flight flags.** `statusInFlight` (one poll covers every session) and `previewLoads` (`internal/tui/app.go`, `screens.go`) stay set while their call hangs, so no further status poll or preview starts, for any session.
3. **A blocking send in Update.** While attached, `updateAttached` (`internal/tui/attach.go`) sends inputs with `m.inputs <- events` on a channel of 256 batches that one goroutine drains with serial `backend.Input` calls. When the server stops answering, the channel fills and `Update` blocks: no redraw, no detach, no quit.

The investigation reproduced the server side of this (#106) and timed a healthy detach, attach and quit at 16–29 ms, so a freeze on detach points at these paths.

## Context
- Give every RPC a deadline. Most calls answer in milliseconds; choose a timeout that is generous for the slow ones (starting a program, capture of 5,000 lines of history, handover) and report a timed-out call as an error, which the TUI already shows and logs. Measure the slowest legitimate calls before choosing.
- Bound the attached input queue without blocking `Update`: when it is full, drop the inputs and show an error, or merge pending batches; never wait.
- Re-check that every in-flight flag is cleared on the error path, so a timed-out call lets the next poll start. With deadlines, every command returns its message, so the shared flags clear within the timeout; per-session flags are not needed.
- A timed-out capture is no sign the agent ended: the status poll must not mark its session stopped, as it does for other capture errors.
- Out of scope: the server-side deadlock (#106).

## Acceptance Criteria
- [x] A test with a backend whose calls never return shows that `Update` returns promptly for keys while attached, that the detach key detaches, and that quit quits.
- [x] A test shows that a client call to a server that accepts but never answers fails with a timeout error.
- [x] After a timed-out status poll, the next status tick starts a new poll.
- [x] Driven in tmux with a server stopped by `kill -STOP`, Vineyard stays responsive: the status line shows an error and detach and quit work. Screenshot in the PR.

## Verify
Run from the worktree root:
```bash
go test ./internal/tui/ ./internal/vterm/ -count=1
gofmt -l . && go vet ./... && go test ./...
```
Then drive as in `docs/development.md`: attach, `kill -STOP` the development server, type, detach, quit.

## Pass Criteria
Tests pass; the driven Vineyard detaches and quits within a second of the keys while the server is stopped.
