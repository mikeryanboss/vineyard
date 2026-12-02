## Goal
Handling a message no longer copies hundreds of kilobytes, so the TUI stops spending a quarter of its CPU on garbage collection.

## Description
The root `tui.Model` (`internal/tui/app.go`) is a 267,856-byte value with value receivers. Every `Update`, every `View`, and most helper calls (`selected`, `paneContentSize`, `layout`, …) copy it, and returning it as a `tea.Model` boxes another copy on the heap. Profiled over about 90 s with five busy sessions: 4.4 GB allocated (about 50 MB/s), 771 collections, a 7.5 MB live heap, about 90% of allocations from `Model` copies, and garbage collection at about 27% of the TUI's CPU. An `Update` that does nothing costs 0.6–0.9 ms.

The size comes mainly from:
- `common.Theme`: 11,256 bytes (17 `lipgloss.Style` values of 648 bytes), held by value in the root model and in every sub-model (`list`, `preview` ×2, `diffview`, `textview` ×2, `recapview`, `settings`, `attached`).
- The embedded grapes model (`embedded.Model`), about 115 KB.

## Context
- The theme never changes once built (`common.NewTheme`); share it by pointer.
- Hold the grapes model by pointer, or otherwise keep its bytes out of the root model's copies.
- Measure `unsafe.Sizeof(Model{})` and the remaining big fields. After the theme and grapes, what remains is mostly seven `bubbles` viewports (2.6 KB each) and the settings screen's text input (7.8 KB), about 28 KB in all. Converting the root model to pointer receivers is the alternative if shrinking falls short; tests rely on value semantics (`update(m, msg)` returning a new model), so prefer shrinking.
- Sharing a pointer between a model and its copies is safe only for data no one mutates through an old copy; check each one.

## Acceptance Criteria
- [x] `unsafe.Sizeof(tui.Model{})` is under 32 KB, checked by a test.
- [x] Profiled as in the investigation (five busy sessions, 60 s), allocation rate and GC CPU drop by at least 5×; numbers in the PR.
- [x] Theme switching (dark/light) still restyles every view, driven in tmux; screenshot in the PR.

## Verify
Run from the worktree root:
```bash
go test ./internal/tui/... -count=1
gofmt -l . && go vet ./... && go test ./...
```
Then profile with the hook in `.grapes/tmp/perf/` of the main checkout and compare.

## Pass Criteria
Tests pass; the measured drop meets the criterion.
