## Goal
Each piece of Vineyard's state has one owner, and each kind of knowledge one place. Today the same facts are worked out separately in several programs, so statuses are sometimes wrong and every feature adds another copy.

## Description
Vineyard grew feature by feature. This issue records a review of its whole structure (2026-12-01, at `9e40f0f`), a comparison with [herdr-core](https://github.com/herdrdev/herdr-core) and [herdr-app](https://github.com/herdrdev/herdr-app), and the staged plan that follows. Each stage is its own sub-issue; this issue holds the shared reasoning.

### What holds up

- Packages depend in one direction (`docs/architecture.md`, Package Dependency Direction), and child views render without touching the backend.
- `tui.Backend` is the single seam to the outside, which is why the TUI tests run without tmux or git.
- Git owns worktree paths and branches; `sessions.json` saves neither.
- Diffs never touch the agent's index.

### What the review found

1. **The server runs the agents but knows nothing about them.** It holds terminals by name. What a terminal is doing, and when to type into it, is decided by whichever client is looking.
   - *Status has four guessers*, each comparing screen fingerprints on its own clock: every TUI (`applyStatus` in `internal/tui/app.go`), the server's attached status bar (`bar.sample` in `internal/vterm/bar.go`), `vineyard send` and `vineyard drain` (`awaitStill` in `send.go`). `vineyard sessions` prints whatever a TUI last saved.
   - *The guess is wrong* when a resize repaints an idle screen (#62) and when a starting agent sits still before it accepts input (#24). It cannot tell "finished" from "waiting for your answer". Prompts are found by fixed strings that agents reword (#24).
   - *Three mechanisms type into agents*: pending prompts and auto-yes in the TUI that holds `.vineyard/lock` (`session.Leader`, #27), and peer messages through `.vineyard/inbox/`, two flocks per session, and a detached `vineyard drain` (#81). With no TUI open, or while the user is attached, prompts and auto-yes do not happen.

2. **Attaching takes the screen away from the TUI.** `tea.Exec` blocks the TUI's loop, so the server became a second user interface: its own renderer and mouse handling (`internal/vterm/attach.go`, 599 lines), its own status bar (`bar.go`, 201), and file-descriptor passing. Nothing in the TUI updates meanwhile (#61, #62, #89).

3. **The root model does the domain's work.** `internal/tui/app.go` is 3,121 lines: about 60 fields, 93 functions, a 527-line `Update`, behind a 44-method `Backend`. Deciding statuses, delivering prompts, answering auto-yes, saving conversation IDs, and merging other processes' changes (`adopt`, `writes`, `pendingWrites`) are not interface work, yet they run only inside a TUI.

4. **What Vineyard knows about each agent is spread over eight files.** Launch and resume flags (`internal/session/manager.go`), prompt strings (`internal/session/screen.go`), transcripts (`internal/recap`, `internal/subagent`), keys that open a subagent (`internal/subagent/subagent.go`), and branches on the program's name in `internal/tui/app.go`, `internal/tui/backend.go`, and `send.go`. No one place says what Claude Code or Antigravity CLI is.

5. **An update strands agents on the old server.** Any change to the server's calls takes a new protocol and a new socket (`protocol` in `internal/vterm/daemon.go`, 7 after seven weeks). `vineyards.go` (184 lines), `internal/vterm/through.go`, `NewOlderClient`, `olderVineyard`, `sameCallsSince`, and `Session.Protocol` exist to reach the agents left behind, and macOS cannot attach to them.

6. **Session state is a file every process rewrites.** `sessions.json` under a flock, reloaded by each TUI every second and merged by rules ("the local running or ready state wins"). It works. Each new saved field needs that reasoning again, and the commands (`send.go`, `sessions.go`) open the same files.

7. **tmux holds every stage back.** It cannot pass on a program's status (see Evidence), cannot type on its own, and can only be attached to by giving it the terminal. Each improvement below needs a second path for it. `Session.TmuxName` names terminals on Vineyard's server too, in 35 places.

8. **Everything is polled**: screens every 150 ms and 1 s, `sessions.json` every 1 s, git every 2 s, transcripts on each status poll.

Not a structural fault: subagent rows read Claude Code's screen and undocumented transcripts (`docs/architecture.md`, Subagents). That is fragile because Claude Code offers nothing better, and no layout of Vineyard's code fixes it. Finding 4's remedy at least keeps it in one place.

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

### How herdr does it

herdr-core, read at commit `9b1208b`; paths are in `crates/herdr-core/src/`.

- **The server owns status and takes it only from reports** (`status.rs`, `viewers.rs:228-281`). It never reads the screen. A `turn` counter rises each time a program leaves `working`, so a waiter can tell a new "done" from a stale one. It has no fallback, by rule (`AGENTS.md:34`); Vineyard cannot copy that, since Codex, Gemini CLI, and aider would show no status.
- **Clients subscribe; they do not poll** (`events.rs`). Each event has a sequence number; a subscriber that falls behind gets a fresh snapshot.
- **The server types** (`input.rs:481-546`). `send` waits for the program to settle, waits while a human is typing a draft, checks the status under the terminal's lock, pastes, pauses 200 ms, presses Enter, then watches 5 s for `working` and reports whether the program started.
- **A separate process holds the PTYs** (`holder.rs`, 487 lines: "No parsing, no policy"). The server restarts or updates without ending programs: it rebuilds each screen from a snapshot, or after a crash from the holder's last 1 MB of output, then makes the program repaint by resizing it one row and back.
- **The API only grows** (`tests/compat.rs`). `hello` lists methods and features, clients check a feature before using them, and one socket serves every version.

herdr-app, read at commit `256acfa`; paths are in `src/`. It is a native desktop app (Rust, GPUI), not a terminal UI, so only its structure compares.

- **It never gives the terminal away.** Each pane is an emulator the app draws in its own loop (`terminal.rs`, `vt.rs`); keys are encoded by the emulator library and sent to the server. The interface stays live while the user types into an agent.
- **State sits where its lifetime is** (`docs/labels.md:67-71`). Structure shared between windows is a document on the server, written by compare-and-swap and announced by events (`mirror_sync.rs`). Small facts about one terminal are labels on that terminal and end with it. Selection and focus are local files. Nothing is locked and nothing is reloaded on a timer.
- **One way to change anything**: 61 commands in a table (`commands.rs`). Keys, menus, extensions, and the command line all run them; the command line asks the running app over a socket and opens no files.
- **It knows almost nothing about agents.** A 130-line `defaults/programs.json` names each program and how to launch it. Status comes from OSC 7501 and resuming from OSC 7577, which the program must speak; Claude Code 2.1.333 contains no 7577 code. It has no recaps, no transcript readers, and no subagent rows, which is where Vineyard's agent code goes.
- **Worktrees are a 402-line extension**, and no mapping from terminal to worktree is saved: a terminal's folder says where it is, as Vineyard asks git.
- **Its main file is no smaller than ours.** `window.rs` is about 6,200 lines without tests, with about 110 fields. Moving state to the server and features to extensions did not shrink it; splitting `app.go` will not follow from the other stages by itself.

### Target design

| Owner | Owns | Replaces |
| --- | --- | --- |
| Vineyard's server | terminals, each one's status, typing into agents | four guessers, the leader lock, the inbox, `vineyard drain` |
| one `agent` package (planned) | everything known about each agent program | branches on the program's name in eight files |
| the TUI | the user's screen, always | the server's renderer and status bar |
| git | worktree paths and branches | unchanged |

### Stages

1. **The server keeps one status per terminal**: the program's report when it reports, else the screen guess, made in one place. (#93)
2. **The server types into agents**: one queue per terminal for pending prompts, peer messages, and auto-yes answers, delivered when the status allows it, also with no TUI open and while attached. As herdr-core does, it waits while a human has an unfinished draft, counts turns so that a "done" after the prompt is told from a stale one, and confirms that the program started working. Should settle #24. (planned sub-issue)
3. **One package per agent**: launch, resume, prompts, transcripts, subagents, and whether it reports status, behind one interface. Independent of the other stages. (planned sub-issue)
4. **An update keeps agents on one server.** First, calls only get added, a test checks it, and `Version` lists what the server can do, so most updates need no new server. Then the server hands its terminals to its successor. (planned sub-issue for the first half; planned research sub-issue for the second: a holder process as herdr has, or the server replacing itself with `exec` and replaying recent output)
5. **The TUI keeps the screen while attached**: it draws the agent's terminal itself, full size, from the server. (planned research sub-issue. The open risk is input: Bubble Tea parses keys, and re-encoding them for the program may lose some. The spike must show Claude Code fully usable, or this stage is dropped.)

Stages 1, 2, 3, and 5 move work out of `internal/tui/app.go`, but herdr-app shows that a root file stays large unless it is split on purpose. Splitting what remains into files by concern (status, mouse, issues, subagents, rendering) is one small issue after stage 2, not before: the pieces that leave need no splitting.

Finding 6 gets no stage yet. After stage 2 the shared file carries no status and no pending input, which is where its merge rules hurt. If it still hurts then, herdr's split is the model: what belongs to one running agent becomes a label on its terminal, and the server announces changes.

tmux is removed in #94, after stage 1. Stages 2 to 5 are filed once #93 has landed.

### Open decisions

- **tmux: decided, dropped** (2026-12-01, #94). Stages 1, 2, and 5 would have given tmux sessions nothing.
- **Pushed events.** Stage 1 keeps the 1 s poll but asks for statuses instead of screens. A subscription, as herdr has, would remove the delay; it is worth adding only if 1 s proves too slow once the status is exact.

## Context
- `docs/architecture.md`: Status Detection, Several Vineyards, Peer Messages, Vineyard's Server, Subagents, TUI Message Flow.
- herdr-core is Apache-2.0, Rust, version 0.1.22, API marked "preview". Adopting it as the multiplexer was considered and set aside: it adds a second binary, has no status for non-reporting agents, and none of Vineyard's code above the terminal changes.
- Related: #24 (prompt delivery, todo), #80 (a program that stops reading input, todo).

## Acceptance Criteria
- [x] #93 is done: the server records statuses and every reader on Vineyard's server uses them.
- [x] The tmux decision is recorded here as a `[DECISION]` comment.
- [x] #94 is done: tmux is removed.
- [ ] Stages 2 and 3 are filed as sub-issues, with #24 linked or folded into stage 2, and done.
- [ ] Stages 4 and 5 are filed as research sub-issues and their outcomes recorded.

## Verify
Run from the repository root:
```bash
for i in .grapes/*/; do grep -q '^parent = 92' "$i/meta.toml" && echo "$i $(grep '^status' "$i/meta.toml")"; done
grep -n 'DECISION' .grapes/92/comments.md
```

## Pass Criteria
Every sub-issue listed is `done` or `cancelled`, and the comments hold a `[DECISION]` on tmux.
