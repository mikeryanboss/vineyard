## Goal
`internal/tui/app.go` is easier to find one's way in: each concern of the
root model sits in a file named for it. #92 planned this as one small issue
after its stages, since moving work out of the root model would not shrink
it on its own; it is 3,315 lines.

## Description
Move the root model's methods, unchanged, from `internal/tui/app.go` into
files of the same package by concern. `app.go` keeps the model, its types
and messages, `NewModel`, `Init`, the small helpers, and `Update`.

| File (planned) | What moves there |
| --- | --- |
| `status.go` | `statusCmd`, `seeSubagents`, `applyStatus` |
| `screens.go` | `refreshShown`, `captureCmd`, `shellCmd` |
| `saved.go` | `writeCmd`, `replaceCmd`, `reloadCmd`, `adopt` |
| `diff.go` | `fetchSelectedDiff`, `selectedDiffCmd`, `diffCmd`, `diffable` |
| `recap.go` | `recapCmd`, `refreshRecap` |
| `subagents.go` | `transcriptCmd`, `shownSubagent`, `openSubagent`, `refreshTranscript`, `statusNames`, `renderAgentRecap` |
| `issues.go` | `updateGrapes`, `refreshIssue`, `issuesOf`, `shownIssues`, `mainIssues`, `showSessions`, `promptData`, `showIssues`, `openIssue` |
| `lifecycle.go` | `startCmd`, `profiles`, `createSession`, `runConfirmed`, `ready`, `open`, `shell` |
| `attach.go` | `attach`, `attachment`, and the attached mode (`attachCmd` to `attachedPeers`) |
| `keys.go` | `handleKey`, `moveKey`, `finishMove`, `moveBy`, `cancelMove`, `order` |
| `mouse.go` | `handleMouse`, `clickAt`, `doubleClick`, `enter`, `moved`, `dragSession`, `dragResize`, `finishResize`, `cancelResize` |
| `view.go` | `View`, `render`, the header, tabs, pane, and status bar, `placeholder`, `noSession`, `overlayCenter` |

## Context
- A move only: no function changes, and the tests stay as they are.
- Docs name functions by file (`docs/README.md`, `docs/architecture.md`):
  they follow the move.

## Acceptance Criteria
- [x] Every function listed lives in its file, unchanged; `app.go` holds the
  rest.
- [x] `go vet ./...` and `go test ./...` pass, with the same tests.
- [x] No doc names `app.go` for a function that moved.

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./... && go test ./...
wc -l internal/tui/*.go
```
A script compares each moved function's text with the original.

## Pass Criteria
Checks pass, and every moved function's text is identical to the original.
