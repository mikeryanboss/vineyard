### 2026-12-02T16:18
[STARTED] Timeouts on every RPC in `vterm.Client`, a non-blocking attached input send, and a check of the in-flight flags' error paths.

### 2026-12-02T16:20
[DECISION] Call timeout 5 s (`callTimeout`), as `serverStartTimeout`: the slowest calls measured take a few hundred milliseconds and `Send` waits up to 2 s on the server. A timed-out call is abandoned, not closed: closing the shared connection would fail the other calls in flight with `rpc.ErrShutdown`, which `call` retries, and could deliver input twice. The abandoned call decodes into a copy, so a late answer cannot race with the caller. The error is `session.ErrTimeout`.

### 2026-12-02T16:21
[DECISION] No per-session in-flight flags: with deadlines, `statusCmd`, `captureCmd` and the others always return their message, which clears the flags. A timed-out capture now counts as unreachable rather than gone, so a stuck server no longer marks its sessions stopped. A timed-out frame ends the attachment and says why. Input the server does not take is dropped with an error when the 256-batch queue is full; `Update` never waits.

### 2026-12-02T16:27
[VERIFY] PASS. `go test ./internal/vterm/ -run TestUnansweredCallTimesOut` passes and hangs on main's `callOnce`; `TestApp_StuckServerLeavesTheTUIResponsive` passes and times out (5 s) on main's `attach.go`; `TestApp_TimedOutCaptureKeepsTheAgentRunning` passes and fails on main's `status.go`. `gofmt -l .` clean, `go vet ./...` clean, `go test ./... -count=1` passes in 10.2 s wall (main: 11.9 s, same load from parallel agents). Driven with `scripts/drive`, server stopped with `kill -STOP`: 333 keys typed while attached showed "not taking input" and kept the TUI live; ctrl+q detached in 50 ms; the status line showed the Statuses timeout; q quit in 35 ms, exit status 0. Attached with the server stopped, the TUI detached after 5 s with "detached: Terminals.Frame: … did not answer in time (5s)". After `kill -CONT`, the session recovered. Screenshots: `.grapes/108/tmp/polling.png`, `.grapes/108/tmp/autodetach.png`.

### 2026-12-02T16:27
[DONE] `internal/vterm/client.go` (`callWithin`, `callTimeout`), `internal/session/session.go` (`ErrTimeout`), `internal/tui/attach.go` (non-blocking send), `internal/tui/app.go` (frame timeout detaches with an error), `internal/tui/status.go` (timed-out capture is unreachable), tests in `internal/vterm/client_test.go`, `internal/tui/attached_test.go`, `internal/tui/app_test.go`.
