## Goal
One process knows each agent's status and types into agents on Vineyard's behalf: Vineyard's server. Today four programs each guess the status from screens, and three mechanisms type into agents, so statuses are sometimes wrong and each new feature adds another copy.

## Description
Session status "is sometimes a bit broken", and Vineyard grew feature by feature. This issue records a review of the layer beneath status (2026-12-01, at `9e40f0f`), a comparison with [herdr-core](https://github.com/herdrdev/herdr-core), and the staged plan that follows. Each stage is its own sub-issue; this issue holds the shared reasoning.

### What the review found

1. **Status has no owner.** The server owns every terminal and reads every byte its program writes, yet it knows no status. Each reader captures screens and compares fingerprints for itself:

   | Reader | Where | Timing |
   | --- | --- | --- |
   | every Vineyard TUI | `applyStatus` in `internal/tui/app.go` | 1 s poll of every screen, ready after `stillFor` (600 ms) |
   | the server, per attachment | `bar.sample` in `internal/vterm/bar.go` | 1 s, ready after one equal sample |
   | `vineyard send` and `vineyard drain` | `awaitStill` in `send.go` | two captures `sendStillFor` apart, 1 s loop in the drain |
   | `vineyard sessions` | `sessions.go` | none: prints the status some TUI last saved |

   No reader sees what another concluded. Without a TUI running, nothing updates the saved status.

2. **Status is a guess.** "Screen changed" stands in for "working". It is wrong when an agent works without animating, when a resize repaints an idle screen (#62), and when a starting agent's screen is still before it accepts input (#24, problem 3). Prompts are found by fixed strings that agents reword (#24, problem 1). It has two values, so "finished" and "waiting for your answer" look the same.

3. **Three mechanisms type into agents**, each with its own readiness check and its own lock:
   - pending prompts and auto-yes: the TUI that holds `.vineyard/lock` (`session.Leader`), needed only because every TUI polls every screen (#27);
   - peer messages: `.vineyard/inbox/`, two flocks per session, and a detached `vineyard drain` process (#81).

   With no TUI open, pending prompts and auto-yes do not happen. While a user is attached, the TUI's loop is blocked, so they do not happen either.

4. **An update strands agents on the old server.** Any change to the server's calls takes a new protocol and a new socket (`protocol` in `internal/vterm/daemon.go`, 7 after seven weeks). `vineyards.go`, `internal/vterm/through.go`, `NewOlderClient`, `olderVineyard`, `sameCallsSince`, and `Session.Protocol` exist to reach agents left on older servers, and macOS cannot attach to them.

5. **Two multiplexers of unequal ability share one interface.** tmux cannot tell Vineyard a program's status (see Evidence), and everything it lacks is rebuilt on the client.

### Evidence gathered

- **Claude Code reports its status** through OSC 7501, the Program Status Protocol in Ghostty's terminal library. Claude Code 2.1.333 writes the probe `ESC ] 7501 ; ? ST` at startup and reports only once the terminal answers. Answered, it reported, in a test terminal (`.grapes/92/tmp/probe.py`):

  | Time | Input | Report |
  | --- | --- | --- |
  | 1.6 s | probe answered | `state=idle:app=claude-code` |
  | 7.3 s | a prompt | `state=working` |
  | 8.3 s | | `state=done` |
  | 28.0 s | a prompt that makes it ask a question | `state=blocked:kind=question:msg=<base64 of the question>` |
  | 50.2 s | Enter | `state=working`, then `state=done` |

  On a clean exit it writes `state=clear`. Not observed: permission prompts, the trust prompt, `error`, and reports with an `id` (herdr stores those as sub-records).
- **Vineyard's emulator can take the reports.** A spike (`.grapes/92/tmp/spike/main.go`) registered `RegisterOscHandler(7501, …)` on `charmbracelet/x/vt`, answered the probe through `InputPipe`, and received `idle`, `working`, `done` from Claude Code.
- **Not inside tmux.** In tmux 3.7c Claude Code wrote the probe, got no answer, and reported nothing through a whole turn.
- **Codex 0.143.0 and Gemini CLI 0.23.0** wrote no probe in 8 s of startup, and their packages contain no 7501 code. They need the screen guess.

### How herdr-core does it
Read at commit `9b1208b`; paths are in `crates/herdr-core/src/`.

- **The server owns status and takes it only from reports** (`status.rs`, `viewers.rs:228-281`). It never reads the screen. Its emulator answers the probe with `ESC ] 7501 ; ?:states=idle,working,done,blocked,error:kinds=permission,question,auth ST`. A `turn` counter rises each time a program leaves `working`, so a waiter can tell a new "done" from a stale one.
- **Clients subscribe; they do not poll** (`events.rs`). Each event has a sequence number; a subscriber that falls behind gets a fresh snapshot.
- **The server types** (`input.rs:481-546`). `send` waits for the program to settle, waits while a human is typing a draft, checks the status under the terminal's lock, pastes, pauses 200 ms, presses Enter, then watches 5 s for `working` and reports whether the program started.
- **A separate process holds the PTYs** (`holder.rs`, 487 lines: "No parsing, no policy"). The server restarts or updates without ending programs: it rebuilds each screen from a snapshot, or after a crash from the holder's last 1 MB of output, then makes the program repaint by resizing it one row and back.
- **The API only grows** (`tests/compat.rs`). `hello` lists methods and features, clients check a feature before using it, and one socket serves every version.
- **It has no fallback for programs that do not report**, by rule (`AGENTS.md:34`). Vineyard cannot copy that: Codex, Gemini CLI, and aider would show no status.

### Target design

1. **The server keeps one status per terminal**: the program's report when it reports, else the screen guess, made in one place. Every reader asks the server. (#93)
2. **The server types into agents**: one queue per terminal for pending prompts, peer messages, and auto-yes answers, delivered when the status allows it, also with no TUI open and while a user is attached. This removes `session.Leader`, `.vineyard/lock`, the inbox and its locks, and `vineyard drain`, and should settle #24. (planned sub-issue)
3. **An update keeps agents on one server.** Calls only get added, `Version` lists what the server can do, and the server hands its terminals to its successor. (planned research sub-issue: a holder process as herdr has, or the server replacing itself with `exec` and replaying recent output)

Stages 2 and 3 are filed once #93 has landed and the open decisions below are made.

### Open decisions

- **tmux.** Stages 1 to 3 give tmux sessions nothing; they keep today's client-side guess, leader lock included. Keeping tmux means keeping that code for good. Dropping tmux removes `internal/tmux`, the `Terminal` seam's second implementation, and the leader. Recommended: keep it through stage 1, decide before stage 2.
- **Pushed events.** Stage 1 keeps the 1 s poll but asks for statuses instead of screens. A subscription, as herdr has, would remove the delay; it is worth adding only if 1 s proves too slow once the status is exact.

## Context
- `docs/architecture.md`: Status Detection, Several Vineyards, Peer Messages, Vineyard's Server.
- herdr-core is Apache-2.0, Rust, version 0.1.22, API marked "preview". Adopting it as the multiplexer was considered and set aside: it adds a second binary, has no status for non-reporting agents, and none of Vineyard's code above the terminal changes.
- Related: #24 (prompt delivery, todo), #80 (a program that stops reading input, todo).

## Acceptance Criteria
- [ ] #93 is done: the server records statuses and every reader on Vineyard's server uses them.
- [ ] The tmux decision is recorded here as a `[DECISION]` comment.
- [ ] Stage 2 is filed as a sub-issue, with #24 linked or folded in, and done.
- [ ] Stage 3 is filed as a research sub-issue and its outcome recorded.

## Verify
Run from the repository root:
```bash
for i in .grapes/*/; do grep -q '^parent = 92' "$i/meta.toml" && echo "$i $(grep '^status' "$i/meta.toml")"; done
grep -n 'DECISION' .grapes/92/comments.md
```

## Pass Criteria
Every sub-issue listed is `done` or `cancelled`, and the comments hold a `[DECISION]` on tmux.
