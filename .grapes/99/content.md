## Question
How can a new build's server take over the running agents of an old one,
so that an update never leaves agents behind? Second half of stage 4 of #92.

## Known evidence
- Today a server's programs are its children, on pseudo-terminals it holds
  (`vterm.Server.Start`, `internal/vterm/vterm.go`). Killing the server hangs
  them up. A server of an older protocol keeps running beside the new one,
  on its own socket, until its last agent ends; `vineyards.go`,
  `internal/vterm/through.go`, `NewOlderClient`, `olderVineyard`, and
  `Session.Protocol` exist to reach it, and macOS, without `/proc`, cannot
  attach to it.
- #98 makes most updates need no new server: within a protocol the wire only
  grows. An old server still lacks every feature added after it started, such
  as #96's typing would have been.
- herdr-core (`crates/herdr-core/src/holder.rs`, commit `9b1208b`, 487 lines,
  "No parsing, no policy") runs the pseudo-terminals in a separate holder
  process. The server restarts or updates without ending programs: it
  rebuilds each screen from a snapshot, or after a crash from the holder's
  last 1 MB of output, then makes the program repaint by resizing it one row
  and back.

## Candidates
1. **A holder process**, as herdr has: it owns the pseudo-terminals and
   output buffers; servers come and go and connect to it.
2. **The server replaces itself** with `exec` of the new executable, keeping
   the pseudo-terminal file descriptors open across the exec, and passes the
   state (names, sizes, statuses, queues) to its successor; the successor
   replays recent output into fresh emulators and resizes to force a repaint.
3. **File-descriptor passing** over the Unix socket (`SCM_RIGHTS`, already
   used for attaching in `internal/vterm/daemon.go`) from the old server to a
   new one, which then adopts the processes. A process's parent cannot
   change, so the new server cannot `wait` for them; it would learn of their
   exit from the terminal closing.

## Scope
For each candidate: what survives (screen, scrollback, OSC 7501 status, queued
texts, auto-yes), what the user sees during the switch, how exits are noticed,
what happens to attached users, and what it costs in code. A spike for the
most promising candidate, with Claude Code running across a switch.

## Deliverable
A `[FINDINGS]` comment comparing the candidates on the points above, the
spike's result, and a `[DECISION]` with an implementation issue, or a reason
to keep side-by-side servers.

## Stopping condition
A spike shows Claude Code keep running and stay usable across a switch, or
each candidate has a blocker recorded with evidence.
