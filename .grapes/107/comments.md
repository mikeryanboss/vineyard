### 2026-12-02T16:22
[STARTED] Adopt the handed-over terminals concurrently in `daemon.adopt`, waiting for all before the listener opens.

### 2026-12-02T16:27
[VERIFY] Timed with a throwaway test (`.grapes/107/tmp/adopt_timing_test.go.txt`): handover of 5 terminals with ~1.2 MB of coloured output each, measured from a newer client's first call. Main: 4.8, 3.0, 2.8 s. Concurrent: 1.35, 1.40, 1.39 s. One terminal alone: 0.57–0.61 s. The machine (8 cores) was loaded by other builds meanwhile. `go test -race ./internal/vterm/ -run HandOver -count=5` passes; `gofmt -l .`, `go vet ./...`, `go test ./...` clean. PASS.

### 2026-12-02T16:28
[DONE] `internal/vterm/handover.go`: `daemon.adopt` adopts the terminals concurrently. `docs/architecture.md` says so.
