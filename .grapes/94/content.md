## Goal
Vineyard runs every session on its own server. tmux is no longer a multiplexer, so the later stages of #92 need no second path for it.

## Description
The user decided on 2026-12-01 to drop tmux (see the `[DECISION]` in #92). tmux cannot pass on a program's OSC 7501 status reports, so its sessions keep the client-side screen guess (#93), and it would need a second implementation of every stage that follows.

Changes:

- Remove `internal/tmux` (`tmux.go`, 321 lines, and its tests) and the `tmux.New` wiring in `main.go` (`terminals`, near line 290), together with the tmux line of `vineyard debug` (near line 314) and the tmux sentence of the help text (near line 490).
- Remove `config.MultiplexerTmux`, `Config.Multiplexer`, `Profile.Multiplexer`, and `Config.MultiplexerFor` (`internal/config/config.go`); the Multiplexer field and the profile multiplexer choice in settings (`internal/tui/settings/settings.go`, lines 82 and 175, and the `multiplexer` key in `internal/config/keys.go`); and the ", in tmux" summary in the new-session dialog (`internal/tui/dialog/dialog.go`, line 429).
- A `config.toml` that still sets `multiplexer = "tmux"`, for every session or one profile, fails to load with an error that names the key and says to delete it. `multiplexer = "vineyard"`, which every file Vineyard saved holds, is ignored and gone at the next save. A saved session whose `multiplexer` is `tmux` fails to load likewise, naming the session and saying to end it with `tmux -L vineyard kill-session` and remove it. No migration: this is a research codebase.
- `Session.Multiplexer` goes, with the `Terminals` maps keyed by it: `session.Manager.Terminal` and `tui.LiveBackend.Terminal` are this build's server, and `Older` returns earlier ones. `session.Unavailable` and the TUI's `unavailable` terminal go with them.
- Docs: replace the tmux section and Multiplexers per Session in `docs/architecture.md` with Where a Session Runs, and remove the tmux rows and invariants from `docs/README.md`; update `README.md`, and `docs/development.md` and `scripts/drive` where they offer `init … tmux`.

Unchanged: `scripts/drive` still uses tmux as the outer terminal for driving the TUI in tests; that is a development tool, not a multiplexer for sessions. `Session.TmuxName` and its JSON key `tmux_name` keep their names here; renaming them touches 35 places and saved files, and is a separate change. The client-side screen guess in `applyStatus` stays for servers before protocol 8.

## Context
- `internal/tui/backend.go`: `Terminal`, `LiveBackend.terminal`, `unavailable`. `internal/session/manager.go`: `Manager.terminal`, `Unavailable`. `send.go` line 335 uses `session.Unavailable` too.
- `internal/session/leader.go` and the inbox stay: stage 2 of #92 removes them, not this issue.
- Comments across `internal/vterm` and `internal/session` compare behaviour with tmux ("as tmux does"); those that explain a design choice may stay.

## Acceptance Criteria
- [x] `internal/tmux` is gone and no Go file outside `scripts/` and tests of `scripts/drive` runs the `tmux` program.
- [x] Settings and the new-session dialog offer no multiplexer choice.
- [x] A `config.toml` with `multiplexer = "tmux"`, and a `sessions.json` holding a tmux session, each fail to load with the errors described.
- [x] Sessions on Vineyard's server start, attach, pause, resume, and are killed as before.
- [x] The docs describe one multiplexer.

## Verify
Run from the repository root:
```bash
gofmt -l .
go vet ./...
go test ./...
grep -rn '"tmux"' --include=*.go . | grep -v '^./.grapes'
```
Then, with `scripts/drive` (see `docs/development.md`): start a session, attach, detach, pause, resume, and kill it; open settings and the new-session dialog.

## Pass Criteria
`gofmt` prints nothing, `go vet` and `go test` pass with the suite under 10 seconds, the `grep` prints only the two load checks and their test fixture, and the driven session completes every step.
