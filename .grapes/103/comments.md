### 2026-12-01T16:22
[STARTED] Moving declarations with a script (`.grapes/103/tmp/split.py`) that cuts each one with its doc comment, verbatim, into its file; unused imports dropped until the package builds.

### 2026-12-01T16:26
[VERIFY] `.grapes/103/tmp/verify.py`: all 115 top-level declarations of the original `app.go` (3,150 lines with their doc comments) appear verbatim in exactly one file of `internal/tui`; only the four `// --- Section ---` markers are gone. `app.go` is 1,277 lines (Model, messages, NewModel, Init, helpers, Update); the new files are 54 to 397 lines. `gofmt -l .` clean (it regrouped two import blocks); `go vet ./...` exit 0; `go test -count=1 ./...` all pass, 8.9 s wall with a warm build cache, 10.4 s cold. Docs point at the new files; the remaining mentions of `app.go` name what stays there. PASS.
Noticed, not changed (a move only): the comment on `quickChecks` in `app.go` still says no check runs while attached, which since #102 holds only for servers that draw no frames.
