## Goal
An update of Vineyard never leaves agents on an old server: the running
server replaces itself with the new executable, which adopts every terminal,
and the agents keep running. Follows the research in #99.

## Description
#99's spike (`.grapes/99/spike/main.go`) showed that a server can `exec` a
new executable and keep its programs: `exec` keeps the process ID, so the
programs stay its children, and a pseudo-terminal descriptor without
close-on-exec stays open. The successor rebuilds each screen by replaying the
terminal's recent output into a fresh emulator, then resizes it one row and
back so the program repaints. Claude Code 2.1.333 kept its conversation, took
a new prompt, kept reporting its status, and its exit was noticed.

Proposed:
- **A new call, `HandOver(executable)`**, on `vterm.Service`. The server ends
  its attachments (each client detaches with a message), writes its state to
  a file, clears close-on-exec on each terminal's pseudo-terminal and on its
  listener, and execs `<executable> server --adopt <state file> <socket>`. If
  `exec` fails, it keeps running as it was.
- **The state** per terminal: name, command, process ID, descriptor, size,
  start time, the last 1 MB of output, the reported status and the report and
  start counters, auto-yes and what it last answered, and the queued texts.
  Its format only grows, as the calls do (#98).
- **The successor** rebuilds each terminal: replays its output with the
  emulator's answers dropped and the OSC 7501 probe unanswered (the spike saw
  the emulator answer a device-attributes query during the replay, which
  would have been typed into Claude Code), sets the reported status from the
  state rather than from the replay (1 MB may no longer hold the last
  report), resizes, and waits for each program with `wait4` on its process ID,
  since `exec.Cmd` does not survive. It serves on the inherited listener, so
  clients reconnect as after a dropped connection.
- **The trigger.** `VersionReply` gains `Build`, the server executable's
  version (`main.version`, or a hash of the executable for development
  builds). A Vineyard whose build differs asks the server to hand over to its
  own executable before it uses the server. A server without `HandOver`
  answers "can't find method" and keeps running side by side as today.

## Context
- `internal/vterm/vterm.go` (`Server.Start`, `terminal`), `daemon.go`
  (`Serve`, `Service`), `client.go` (`handshake`), `main.go` (`server`
  command).
- Risk: if the successor fails while adopting, the descriptors close and the
  programs are hung up. The successor must not exit before it has adopted
  every terminal; an adoption error for one terminal ends that terminal only.
- Later, once servers without `HandOver` are gone: `vineyards.go`,
  `internal/vterm/through.go`, `NewOlderClient`, `olderVineyard`, and
  `Session.Protocol` can go. Not part of this issue.

## Acceptance Criteria
- [x] A Vineyard of another build makes the server hand over; the server keeps
  its process ID and every agent keeps running with its screen, scrollback
  up to 1 MB, status, auto-yes, and queued texts.
- [x] No answer of the emulator to replayed output reaches a program.
- [x] Attached users are detached with a message saying why, and can attach
  again at once.
- [x] A program that exits after the handover ends its terminal.
- [x] Tests cover adoption of a terminal in-process and the answers dropped
  during replay; `TestCallsOnlyGrow` records `HandOver` and `Built` (see the `[DECISION]` comments).

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./... && go test ./...
```
Then start a Claude Code session with a development build, rebuild with a
visible change, start the rebuilt build, and check: the server's process ID is
unchanged, the session's screen and status are as before, a new prompt is
answered, and quitting Claude Code ends the session.

## Pass Criteria
Checks pass, and the session survives the update as described.
