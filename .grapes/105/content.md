## Goal
Once Vineyard's protocol changes for another reason, delete the code that
attaches by handing the user's terminal to the server, which the TUI no
longer uses for this protocol's servers (#102).

## Description
Since #102 the TUI draws an attached terminal itself (`Frame`, `Input`).
The server still renders attachments and draws its own status bar for
Vineyards of earlier builds of protocol 9, which attach through `a`
connections. #98's rule forbids removing calls or messages within a
protocol, so this waits for the next protocol change; it is not a reason for
one.

## Context
To remove then, after checking each is unused:
- `internal/vterm/attach.go` (rendering, mouse parsing, scrollback while
  attached) and `internal/vterm/bar.go`;
- the `a` connection kind, `AttachRequest`, `AttachResult`, `size`, and
  terminal file-descriptor passing in `internal/vterm/daemon.go` and
  `client.go`;
- `Backend.AttachCommand` and `ShellAttachCommand`, `attachExecMsg`, and
  `session.Attachment`'s use in the TUI, unless older-protocol servers still
  need them through `vterm.AttachThroughServer` (`internal/vterm/through.go`,
  `vineyards.go`).

## Acceptance Criteria
- [ ] The listed code is gone, and `testdata/calls.txt` starts afresh for
  the new protocol.
- [ ] Attaching to a session on the new protocol's server works as before.

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./... && go test ./...
```
Then attach to a Claude Code session in a development build.

## Pass Criteria
Checks pass and attaching works.
