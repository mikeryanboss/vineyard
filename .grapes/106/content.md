## Goal
The server never deadlocks when a program reads its input slower than the user sends it, so a large paste cannot freeze a terminal and, through it, every Vineyard.

## Description
The emulator's input is an unbuffered `io.Pipe`. Every write to it waits until `forward` (`internal/vterm/vterm.go`) reads it, and `forward` copies straight into the pseudo-terminal, which blocks once the program stops reading. The writers hold `t.mu`:

- `Server.Input` (`internal/vterm/input.go`) sends keys, pastes, mouse and focus events under `t.mu`.
- `mirror` writes the program's output to the emulator under `t.mu`, and the emulator answers queries in it (cursor position, device attributes) through the same pipe.
- `SendKeys`, typing (`typing.go`), and resizes write under `t.mu` too.

A program that echoes its input, such as `cat` or a shell, stops reading input while its output is unread. With an 80 KB or larger paste the cycle closes: `Input` holds `t.mu` waiting on the pipe, `forward` waits on the pseudo-terminal, the program waits on its output, and `mirror` waits on `t.mu`. Every later call on the terminal (Capture, Frame, Input) and `Statuses`, which reads every terminal, then blocks for good. Reproduced during the performance investigation with a 200 KB paste into `cat` (`.grapes/tmp/audit-blocking/exp/main.go` in the main checkout).

## Context
- Fix: make `forward` drain the emulator's pipe into an unbounded queue without waiting on the pseudo-terminal, and write the queue to the pseudo-terminal from a second goroutine. Writers to the pipe then wait only for a copy, never for the program.
- The adopt path's marker handling in `forward` must keep working: answers before `adoptedMarker` are dropped.
- Ending: the run goroutine closes the input pipe after the program exits, which must still end both goroutines.

## Acceptance Criteria
- [ ] A regression test pastes at least 200 KB into a terminal running `cat` and sees Capture answer within a second, while the paste completes.
- [ ] Existing vterm tests, including adoption, pass.

## Verify
Run from the worktree root:
```bash
go test ./internal/vterm/ -run 'Paste|Adopt' -count=1 -v
gofmt -l . && go vet ./... && go test ./...
```

## Pass Criteria
The new test passes, fails on `main`'s `forward`, and the full suite passes in under 10 seconds.
