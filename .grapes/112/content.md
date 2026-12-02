## Goal
The issue tab renders its issues' markdown only when what it shows changes.

## Description
`updateGrapes` (`internal/tui/issues.go`) passes every message Vineyard does not handle to grapes, then calls `m.refreshIssue()`, which on the issue tab renders each shown issue's markdown with `grapes.RenderIssue` (4.5–25 ms per issue, measured). Its doc comment says a grapes reload may change the issues, but it re-renders after every grapes message: cursor blinks while the issues screen is open, key presses, window sizes, and so on.

## Context
- Re-render only when the rendered input can have changed: the shown issues' content (after a grapes reload, `WorkspaceLoadedMsg` or equivalent), the selected session or subagent, the width, or the theme. Find the grapes message that signals a reload in the grapes module rather than guessing.
- Leave the other callers of `refreshIssue` alone.

## Acceptance Criteria
- [ ] A test shows that a grapes message that changes nothing does not re-render the issue tab, and that an issue edited on disk is re-rendered after grapes reloads it.
- [ ] The issue tab still follows selection changes and issue edits, driven in tmux.

## Verify
Run from the worktree root:
```bash
go test ./internal/tui/... -count=1
gofmt -l . && go vet ./... && go test ./...
```

## Pass Criteria
Tests pass.
