### 2026-12-01T09:31
[FINDINGS] Review of the status layer and comparison with herdr-core (commit 9b1208b), summarised in content.md. Evidence:
- `.grapes/92/tmp/probe.py` (not committed; `tmp/` is ignored): runs a program in a PTY, answers the OSC 7501 probe, prints each report. Claude Code 2.1.333 reported idle, working, done, and blocked with kind=question; unanswered, it reported nothing.
- `.grapes/92/tmp/spike/main.go`: the same through `charmbracelet/x/vt` with `RegisterOscHandler(7501, …)`; reports arrived.
- tmux 3.7c: Claude Code wrote the probe, tmux did not answer, no reports in a full turn.
- Codex 0.143.0, Gemini CLI 0.23.0: no probe in 8 s of startup, no 7501 code in their packages. Neither was given a prompt.
- herdr-core's probe reply comes from Ghostty (`program_status.zig`, pinned commit 1e5cdb8): `?:states=idle,working,done,blocked,error:kinds=permission,question,auth`.

### 2026-12-01T10:05
[FINDINGS] Widened from the status layer to Vineyard's whole structure, at the user's request; content.md rewritten. Added: the review's eight findings, what holds up, herdr-app (commit 256acfa, a GPUI desktop app), and stages 3 (one package per agent) and 5 (the TUI keeps the screen while attached). Claude Code 2.1.333 contains no OSC 7577 (program resume) code, so resuming stays Vineyard's.
