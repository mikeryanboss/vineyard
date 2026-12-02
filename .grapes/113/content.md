## Goal
When Vineyard stalls on a user's machine, one command shows what every goroutine in the TUI and in the server waits on.

## Description
The investigation could not reproduce the reported stall when leaving an attached session. The next time it happens, the stacks of the stuck process say exactly where it waits. Go prints them on SIGQUIT, but that also kills the process and prints to a terminal the TUI owns.

## Context
- On SIGUSR1, the TUI and the server each write all goroutine stacks (`runtime.Stack` with `all=true`, or `pprof.Lookup("goroutine").WriteTo(w, 2)`) to their log, and keep running.
- The TUI logs through `log` to the file `main.go` opens (`tuiLog`); the server logs to `Client.Log()`'s file.
- Document it in `docs/development.md`'s debugging section: `pkill -USR1 -x vineyard`, then `vineyard debug` or the log files.

## Acceptance Criteria
- [ ] Sending SIGUSR1 to a running TUI and to its server appends goroutine stacks to each log, and both keep running.
- [ ] The debugging docs say how.

## Verify
Run from the worktree root, with a driven Vineyard (`scripts/drive`):
```bash
pkill -USR1 -f '<driven binary>'
grep -c 'goroutine ' <tui log> <server log>
```

## Pass Criteria
Both logs gain stacks and both processes still answer.
