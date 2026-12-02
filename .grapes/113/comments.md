### 2026-12-02T16:24
[STARTED] `logfile.StacksOnSIGUSR1`, called by `runTUI` after it opens the TUI's log and by `vterm.Serve`, logs `pprof.Lookup("goroutine").WriteTo(w, 2)` on each SIGUSR1.

### 2026-12-02T16:30
[VERIFY] Driven with `scripts/drive` (one bash session): `kill -USR1` to the TUI and its server appended 17 and 7 goroutine stacks to `.vineyard/vineyard.log` and `<socket>.log`; both processes kept running and the TUI kept answering keys. `TestStacksOnSIGUSR1` passes; `gofmt -l .`, `go vet ./...`, `go test ./...` clean. PASS.

### 2026-12-02T16:31
[DONE] `internal/logfile/logfile.go` (`StacksOnSIGUSR1`) and its test, `main.go`, `internal/vterm/daemon.go`, `docs/development.md` (Debugging).
