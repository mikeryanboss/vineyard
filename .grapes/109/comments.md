### 2026-12-02T16:31
[STARTED] Measured first with the investigation's timing hook (copied to `.grapes/109/tmp/`, not committed) and `.grapes/109/tmp/measure.sh`: three sessions (two fake agents redrawing 12 times a second, one idle bash), attached 10 s to the idle one, 10 s to a busy one, then 30 wheel-ups over a fake agent.

### 2026-12-02T16:36
[FINDINGS] Baseline while attached to the idle terminal: 76 messages/s (frameTickMsg 29.4, frameMsg 29.4, previewTickMsg 6.6, screenMsg 6.6), Update 20.1 ms/s, View 14.7 ms/s. The attached `View` itself costs 0.19 ms; the cost is the message rate, each update copying the root model (#110). 30 wheel-ups started 6 scrollback reads at 6.9 ms each in `Update`.

### 2026-12-02T16:38
[DECISION] `frameCmd` loops in its goroutine, asking every `frameInterval` (via `frameWait`, which tests replace as they do `tick`), and returns only a frame that differs from the one shown, or an error. That drops `frameTickMsg` and makes an unchanged terminal cost nothing. `attachEnded`, closed on detach, stops the loop. The preview ticks pause while attached (`previewPaused`), and detach restarts them, which a pending tick cannot double. `historyLoading` allows one scrollback read at a time. No server-side push: it would change the protocol for little more.

### 2026-12-02T16:47
[VERIFY] PASS. Same script after the change. Idle attached: 4.0 messages/s, Update 2.4 ms/s, View 0.7 ms/s (5% of before). Busy attached: 75.2 to 16.4 messages/s, Update 25.6 to 16.5 ms/s, View 15.0 to 5.3 ms/s. 30 wheel-ups started 1 scrollback read. Key to screen while attached, 24 keys each: 47 ms mean before, 36 ms after. After detaching, the preview followed a `date` loop again. `TestApp_AttachedTerminalCostsNothingUnchanged` covers the frame, preview and wheel behaviour, and fails with either guard removed. `gofmt -l .` clean, `go vet ./...` clean, `go test ./... -count=1` passes in 10.1 s wall under load from parallel agents (main 11.9 s under the same load). Numbers in `.grapes/109/tmp/before/` and `after/`, screenshots `.grapes/109/tmp/attached.png`, `detached.png`.

### 2026-12-02T16:47
[DONE] `internal/tui/attach.go` (`frameCmd` loop, `frameWait`, history guard, detach restarts the preview), `internal/tui/app.go` (fields, no `frameTickMsg`, preview pause), tests in `internal/tui/attached_test.go` and `app_test.go`, `docs/architecture.md`.
