### 2026-12-01T09:31
[FINDINGS] Review of the status layer and comparison with herdr-core (commit 9b1208b), summarised in content.md. Evidence:
- `.grapes/92/tmp/probe.py` (not committed; `tmp/` is ignored): runs a program in a PTY, answers the OSC 7501 probe, prints each report. Claude Code 2.1.333 reported idle, working, done, and blocked with kind=question; unanswered, it reported nothing.
- `.grapes/92/tmp/spike/main.go`: the same through `charmbracelet/x/vt` with `RegisterOscHandler(7501, …)`; reports arrived.
- tmux 3.7c: Claude Code wrote the probe, tmux did not answer, no reports in a full turn.
- Codex 0.143.0, Gemini CLI 0.23.0: no probe in 8 s of startup, no 7501 code in their packages. Neither was given a prompt.
- herdr-core's probe reply comes from Ghostty (`program_status.zig`, pinned commit 1e5cdb8): `?:states=idle,working,done,blocked,error:kinds=permission,question,auth`.
