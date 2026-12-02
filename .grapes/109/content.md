## Goal
While the user is attached, Vineyard does work only when the attached terminal changes, instead of about 80 updates and full redraws a second.

## Description
Measured during the investigation with two to five busy sessions:

- `frameTick` asks the server for a frame 30 times a second (`frameInterval`, `internal/tui/attach.go`), and each `frameMsg` causes a full `View` (2.5–4 ms), whether or not the frame changed.
- The preview tick (`previewTickMsg`, `internal/tui/app.go`) keeps capturing the selected session's screen every 150 ms behind the attached screen, where nobody sees it.
- Each wheel-up over a program without mouse support sends `attachedHistoryCmd`, which reads 5,000 lines of scrollback (39 ms under the terminal's lock on the server, 11 ms of `SetScrollback` in the TUI), with no guard against the next read starting before this one ends. A trackpad flick queues dozens.

## Context
- Keep asking for frames, but treat a frame equal to the one shown as no change. Bubble Tea runs `View` after every `Update`, so also make the attached `View` cheap when nothing changed, for example by keeping its last output keyed by what it depends on.
- Skip preview captures while attached; resume them on detach.
- Allow one history read at a time; ignore wheel-ups while one runs.
- Measure messages and `View` time per second while attached before and after (the investigation's timing hook is in `.grapes/tmp/perf/perf_hook.go` in the main checkout).

## Acceptance Criteria
- [ ] Attached to an idle terminal, Vineyard handles at most ~35 messages a second and spends under 10% of the previous `View` time per second.
- [ ] No preview capture runs while attached.
- [ ] A burst of wheel-ups starts one history read at a time.
- [ ] Attached typing still shows on screen as fast as before (key to screen within ~50 ms), driven in tmux; screenshot in the PR.

## Verify
Run from the worktree root:
```bash
go test ./internal/tui/... -count=1
gofmt -l . && go vet ./... && go test ./...
```
Then drive attached as in `docs/development.md` with the timing hook applied, and compare the before and after numbers in the PR.

## Pass Criteria
Tests pass; measured numbers meet the criteria above.
