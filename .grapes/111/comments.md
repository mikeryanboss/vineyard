### 2026-12-02T16:20
[STARTED] Measuring where `SetDiff` spends its time (parse, prepare/highlight, render) on a 30-file, 2,454-line diff, then moving the expensive part off the UI goroutine.

### 2026-12-02T16:30
[FINDINGS] On a 30-file, 2,454-line diff (`git diff 070a026~3 070a026`), main's `SetDiff` on the shown tab took 380–690 ms on a loaded machine: highlighting (`prepareFile`) about 60%, wrapping and styling rows about 25%, and the viewport's `SetContentLines` measuring every line's width (`maxLineWidth`) most of the rest. Unchanged text was already a no-op; any change re-highlighted every file.

### 2026-12-02T16:30
[DECISION] Prepare diffs in the diff commands, not in `Update`. `diffview.Model.Preparer` captures the view's width, theme, and last `Prepared` diff and returns a function the command runs; it reuses each unchanged file's highlighting, and its rows at the same width. `diffMsg` carries the `Prepared` diff instead of the raw text, and `SetPrepared` only lays out the summary and cards. Diffs are now prepared while the tab is hidden too, off the UI goroutine, so switching to the tab is instant; the cost is background work for files that changed. A resize or theme change still prepares in place, as before. The view scrolls itself instead of using `viewport`, whose `SetContentLines` measured every line's width on each refresh (about 10 ms of the remaining time); output is byte-identical (checked against the viewport at every 7th offset of the large diff, and by the goldens).

### 2026-12-02T16:30
[VERIFY] Unit timing, same diff, interleaved runs: main `SetDiff` 443–690 ms first, 383–568 ms after one file changed, tab switch 10–19 ms; branch `SetPrepared` in `Update` 1.4–2.7 ms, tab switch 1.4–2.7 ms, background preparation 22–33 ms after one file changed (365–563 ms for the first). Driven in tmux with the investigation's timing hook, a bash session appending to a file every 1.5 s and the diff tab open for 30 s: main `Update diffMsg` n=31 mean 360 ms max 1.55 s; branch n=22 mean 2.5 ms max 6.4 ms. Screenshots of main and the branch at file 17 of 30 are byte-identical captures. Theme switching is checked by `TestDiffView_PreparedOffTheUIGoroutine` (tmux does not report a background colour to switch). `gofmt -l`, `go vet ./...`, `go test ./...` (9.1 s), `go test -race ./internal/tui/ ./internal/tui/diffview/` PASS. Evidence in `.grapes/111/tmp/` (perf-old/, perf-new/, diff-*.png).

### 2026-12-02T16:30
[DONE] Changed `internal/tui/diffview/diffview.go` (Prepared, prepare, Preparer, SetPrepared, own scrolling), `internal/tui/diff.go` and `app.go` (commands prepare, `diffMsg.diff`), tests, and `docs/architecture.md`.
