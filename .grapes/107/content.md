## Goal
A new server adopting its predecessor's terminals after a handover replays them all at once, so the pause before it answers anyone lasts as long as the slowest terminal, not the sum of all.

## Description
`daemon.adopt` (`internal/vterm/handover.go`) calls `Server.adopt` for each handed-over terminal in turn, before the server serves. Each call replays up to 1 MB of the program's last output into a fresh emulator, which the investigation measured at about 0.1–0.35 s per terminal. Meanwhile no client is answered and no program's output is read, so every agent and every Vineyard stalls, once per start of a newer build.

## Context
- `daemon.adopt` loops over `h.Terminals`; `Server.adopt` builds the terminal, replays `a.Output` under its own `t.mu`, then adds it to `s.terminals` under `s.mu`. Terminals share nothing else, so they can be adopted concurrently.
- The comment at the loop requires that every terminal is adopted before anything can fail, which concurrent adoption keeps if `daemon.adopt` waits for all of them before opening the listener.

## Acceptance Criteria
- [x] `daemon.adopt` adopts the terminals concurrently and returns only after all are adopted.
- [x] Handover tests pass, also under `-race`.

## Verify
Run from the worktree root:
```bash
go test -race ./internal/vterm/ -count=1
gofmt -l . && go vet ./... && go test ./...
```

## Pass Criteria
All pass; the suite stays under 10 seconds.
