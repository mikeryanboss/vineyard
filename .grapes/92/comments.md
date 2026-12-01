### 2026-12-01T09:31
[FINDINGS] Review of the status layer and comparison with herdr-core (commit 9b1208b), summarised in content.md. Evidence:
- `.grapes/92/tmp/probe.py` (not committed; `tmp/` is ignored): runs a program in a PTY, answers the OSC 7501 probe, prints each report. Claude Code 2.1.333 reported idle, working, done, and blocked with kind=question; unanswered, it reported nothing.
- `.grapes/92/tmp/spike/main.go`: the same through `charmbracelet/x/vt` with `RegisterOscHandler(7501, …)`; reports arrived.
- tmux 3.7c: Claude Code wrote the probe, tmux did not answer, no reports in a full turn.
- Codex 0.143.0, Gemini CLI 0.23.0: no probe in 8 s of startup, no 7501 code in their packages. Neither was given a prompt.
- herdr-core's probe reply comes from Ghostty (`program_status.zig`, pinned commit 1e5cdb8): `?:states=idle,working,done,blocked,error:kinds=permission,question,auth`.

### 2026-12-01T10:05
[FINDINGS] Widened from the status layer to Vineyard's whole structure, at the user's request; content.md rewritten. Added: the review's eight findings, what holds up, herdr-app (commit 256acfa, a GPUI desktop app), and stages 3 (one package per agent) and 5 (the TUI keeps the screen while attached). Claude Code 2.1.333 contains no OSC 7577 (program resume) code, so resuming stays Vineyard's.

### 2026-12-01T13:22
[DECISION] tmux is dropped: the user decided on 2026-12-01 to run every session on Vineyard's server ("we can drop tmux, just use vineyard from now fully"). Filed as #94, after #93. Stages 2 and 5 are then written for one multiplexer.

### 2026-12-01T13:23
[DECISION] Taken over from herdr-core, beyond what the stages already said: stage 2 includes a turn counter (it rises each time a program leaves `working`, so a "done" after a delivered prompt is told from a stale one), a check for a human's unfinished draft before typing, and a confirmation that the program started working. Stage 4 starts with the cheaper half: calls only get added, a test checks it, and clients ask the server which features it has instead of requiring an exact protocol; handing terminals to a successor comes after. Rule for the server from now on: hold no lock across a socket or disk write.

### 2026-12-01T13:24
[FINDINGS] From #93's measurement: Claude Code 2.1.333 reports `blocked:kind=permission` at permission prompts and at the trust prompt, and the screen strings in `internal/session/screen.go` no longer match either prompt, so auto-yes and trust handling do not fire today. Its trust prompt selected "No, exit" by default in a new directory: Enter ended Claude Code. Stage 2 must answer by the report's kind and message and must choose the option, not press Enter blindly.

### 2026-12-01T14:10
[PROGRESS] Stage 2 is #96: the server types first prompts, peer messages, and auto-yes answers, and #24 is folded into it. One change from the plan: instead of a turn counter, the server counts starts of work and confirms each delivery by a new one. Next: stage 3 (one package per agent) and the research issues for stages 4 and 5.

### 2026-12-01T14:21
[PROGRESS] Stage 3 is #97: `internal/agent` holds what Vineyard knows about each agent program. Left: stages 4 and 5, both research issues to file.

### 2026-12-01T14:40
[PROGRESS] Stage 4's first half is #98: within a protocol the wire only grows, guarded by `TestCallsOnlyGrow`. Filed the research issues: #99 (hand a server's terminals to its successor) and #100 (keep the TUI on screen while attached). One change from the plan: `Version` does not list features yet, since no Vineyard needs it; see #98.

### 2026-12-01T14:45
[PROGRESS] #99 done: the server will replace itself with `exec` and adopt its terminals; filed #101 to build it. Left: #100 (research, the TUI keeps the screen while attached) and #101.

### 2026-12-01T15:08
[PROGRESS] #101 done: a server hands its terminals to a newer executable of its protocol. Across a protocol change, servers still run side by side. Left: #100.

### 2026-12-01T15:24
[PROGRESS] #100 done: the TUI can draw an attached terminal and pass input on; filed #102 to build it. Every stage has its issue; open: #102.

### 2026-12-01T15:37
[PROGRESS] #102 done: the TUI draws the attached terminal and stays live. Every stage of this issue is done; the server's own attach code goes with the next protocol change.
