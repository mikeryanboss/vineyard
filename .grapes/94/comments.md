### 2026-12-01T13:11
[STARTED] Removing `internal/tmux` and the multiplexer choice; sessions keep `Multiplexer` only if `Protocol` handling needs it.

### 2026-12-01T13:17
[DECISION] Only `multiplexer = "tmux"` fails the configuration's load. Every `config.toml` Vineyard saved holds `multiplexer = "vineyard"`; failing on the key itself would have stopped every existing installation over a value that asks for what Vineyard now always does. `Session.Multiplexer` and the `Terminals` maps are removed outright: no value but `vineyard` remained.

### 2026-12-01T13:17
[VERIFY] PASS. `gofmt -l .` prints nothing; `go vet ./...` passes; `go test -count=1 ./...` passes in 8.3 s. `grep -rn '"tmux"' --include=*.go .` prints the checks in `internal/session/store.go` and `internal/config/config.go` and one test fixture. New tests: `TestStore_RefusesSessionsRecordedInTmux`, `TestLoad_RefusesTmux`. Removed with their subject: the tmux package's tests, `TestSessionsRunInTheirOwnMultiplexer`, `TestRestore_FindsEachSessionsMultiplexer`, `TestUnavailableMultiplexer`, `TestMultiplexerFor`, `TestSettings_Multiplexers`, `TestMultiplexers_WithoutTmux`.
Driven with `scripts/drive -p bash`: created a session (the dialog reads "Runs bash in a new worktree."), attached, typed, detached, checked out (paused), resumed (ready), opened settings (no Multiplexer field), killed a session (list empty, worktree gone). `vineyard debug` with `multiplexer = "tmux"` printed the load error and with `"vineyard"` none; `vineyard sessions` with a tmux session in `sessions.json` printed the error naming it.
