## Goal
The diff tab never blocks the TUI while an agent edits files.

## Description
The diff poll (every 2 s, `diffInterval`) returns the selected session's raw diff, and the `diffMsg` handler (`internal/tui/app.go`) calls `m.diff.SetDiff(msg.raw)` on the UI goroutine, which parses and syntax-highlights every file. With a 23-file, ±2,009-line diff that took 103–169 ms per poll, repeated on every poll while the diff changes, which is the whole time an agent is editing. Keys and redraws wait meanwhile.

## Context
- Move parsing and highlighting into the diff command, off the UI goroutine, and hand the result to the view; or highlight only what is visible, lazily. Pick whichever keeps `diffview` simplest.
- An unchanged raw diff should cost nothing; check whether that already holds.
- Highlighting depends on the theme and width; a theme or resize change must still re-highlight.

## Acceptance Criteria
- [x] With a diff the size of the investigation's (its 23-file clone is gone; used 30 files, 2,454 lines), handling `diffMsg` in `Update` takes under 5 ms.
- [x] The diff tab shows the same highlighted diff as before, driven in tmux; before and after screenshots in the PR.
- [x] Theme switching re-highlights the diff.

## Verify
Run from the worktree root:
```bash
go test ./internal/tui/... -count=1
gofmt -l . && go vet ./... && go test ./...
```

## Pass Criteria
Tests pass; the measured `diffMsg` time meets the criterion.
