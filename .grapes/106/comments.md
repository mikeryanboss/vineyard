### 2026-12-02T16:20
[STARTED] Fix in `forward`: drain the emulator's pipe into a queue that a second goroutine writes to the pseudo-terminal, so writers holding `t.mu` never wait on the program.

### 2026-12-02T16:40
[VERIFY] `go test ./internal/vterm/ -run LargePaste` fails on main ("the paste is still blocked after 3 s") and passes with the fix (3 runs). The investigation's experiment (`.grapes/106/tmp/exp`, 200 KB paste into `cat`): main blocks Input, Capture and Statuses for good; the fix returns them in 0–3 ms. `gofmt -l .` clean, `go vet ./...` clean, `go test ./...` passes (slowest package 6.8 s). `go test -race ./internal/vterm/` reports a data race in the test helper `fastTyping` and a flaky `TestAttachMouseModesAcrossAltScreen` (3–4 of 30 runs); both fail the same on main. PASS.

### 2026-12-02T16:41
[DONE] `internal/vterm/vterm.go`: `forward` writes through the new `queue`. `internal/vterm/input_test.go`: `TestLargePasteIntoAnEchoingProgram`. `docs/architecture.md`: why the queue exists.
