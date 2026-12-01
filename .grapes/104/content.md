## Goal
The suite stays under the 10 s the project allows, with room. After #103,
`go test -count=1 ./...` took 8.9 s with a warm build cache and 10.4 s right
after a change; `internal/vterm` was the slowest package at 7 to 8 s.

## Description
The slowest server tests wait out the real timings:
- `TestTextsWaitForAStillScreen` waited `stillFor` (600 ms) twice and
  `TestPastesAndKeysReachTheProgram` once, through the server's typing.
- `TestAttachStalledViewer` set `stallTimeout` to 1 s.

`stillFor` becomes a variable, like `settleFor` and `startWithin`, which
`fastTyping` shortens for a test (to 300 ms) and restores after. The two
tests call `fastTyping`, and the stalled-viewer test sets `stallTimeout` to
400 ms. The still-screen test checks half of `stillFor` after the screen
changed instead of 200 ms, which a shorter `stillFor` would have passed.

Also corrects the comment on `quickChecks` in `internal/tui/app.go`, which
#103 noted: since #102, checks stop while attached only to a server that
draws no frames.

## Acceptance Criteria
- [x] `internal/vterm` runs faster, and every test still checks what it did.
- [x] The comment on `quickChecks` is right.

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./...
go test -count=1 ./internal/vterm
time go test -count=1 ./...
```

## Pass Criteria
All pass; `internal/vterm` takes less than before.
