## Goal
Vineyard's server keeps one status for each terminal, taken from the program's own OSC 7501 reports when it sends them and from the screen otherwise. The TUI and the attached status bar show that status instead of each guessing its own. A session then shows running, ready, or blocked exactly when Claude Code says so.

## Description
Stage 1 of #92, which holds the review and the evidence. Today the server reads every byte a program writes but keeps no status; each TUI captures every screen once a second and compares fingerprints (`applyStatus` in `internal/tui/app.go`), and the attached status bar does the same again (`bar.sample` in `internal/vterm/bar.go`).

Claude Code 2.1.333 writes `ESC ] 7501 ; ? ST` at startup. Once a terminal answers, it reports `state=idle`, `working`, `done`, and `blocked` with a `kind` and a base64 `msg`, and `state=clear` on a clean exit. A spike on Vineyard's emulator received these (`.grapes/92/tmp/spike/main.go`).

Changes:

- **The server records reports.** `Server.Start` (`internal/vterm/vterm.go`) registers an OSC 7501 handler on the terminal's emulator. The probe is answered through the emulator's input pipe with herdr-core's reply, `ESC ] 7501 ; ?:states=idle,working,done,blocked,error:kinds=permission,question,auth ESC \`, so a program finds the same terminal in both. A report sets the terminal's status: its state word, `kind`, decoded `msg`, and the time. `state=clear` returns the terminal to the screen guess. Reports with an `id` are ignored: what Claude Code uses them for is not known yet.
- **The server guesses for programs that do not report.** One function in the server (`terminal.status`, `internal/vterm/status.go`), replacing the fingerprinting in `bar.sample`, calls a non-reporting terminal `working` if its screen changed less than 600 ms ago (`stillFor`) and `idle` after. It runs when a status is asked for, with no timer: a cached render (`terminal.render`) that differs from the one last looked at counts as changed when the program last wrote.
- **One call returns it.** `Service.Statuses` (planned, `internal/vterm/daemon.go`) returns every terminal's status: `State`, `Kind`, `Message`, `Reported` (`session.TerminalStatus`). `protocol` rises to 8, as the invariant in `docs/README.md` demands for any change to the calls; `sameCallsSince` stays 1, because no existing call changes.
- **The TUI asks for statuses.** `tui.Terminal` gains `Statuses`. The status poll calls it once per multiplexer instead of judging screens. `working` shows as running; `idle` and `done` as ready; `blocked` and `error` as the new `session.StatusBlocked`, with its own colour and list mark, and the report's message in place of the branch on the list row's branch line.
- **Multiplexers without statuses keep today's guess.** tmux and servers of protocols before 8 return `session.ErrNoStatuses`; for their sessions the TUI keeps fingerprinting captures as now, in one branch of `applyStatus`.
- **The attached status bar reads the server's statuses** instead of sampling, and shows blocked sessions (◆). `session.Peer.Running` goes: the bar no longer needs the status Vineyard last saw.

Unchanged in this issue: pending prompts, auto-yes, and trust prompts still use `session.AwaitingPermission` and `AwaitingTrust`, and peer messages still use `awaitStill`. #92's stage 2 moves them. The screen is still captured for subagent rows.

## Context
- `internal/vterm/vterm.go`: `terminal` (its `mu` guards the emulator; handlers run inside `emu.Write` in `mirror`, with `mu` held, and may write to the input pipe, which `forward` drains without `mu`), `Server.Start`, `terminal.render`.
- `internal/vterm/daemon.go`: `Service`, `protocol` (7), `sameCallsSince` (1). `internal/vterm/client.go`: `Client`, `NewOlderClient`. `vineyards.go`: `olderVineyard`.
- `internal/vterm/bar.go`: `bar.sample`, `peer.status`; a peer is finished (✓) when it is ready after running during the attachment.
- `internal/tui/backend.go`: `Terminal`, `LiveBackend`. `internal/tui/app.go`: `statusInterval`, `stillFor`, the status command near line 862, `applyStatus`, `seenScreen`.
- `internal/session/session.go`: `Status` and `Active`. `internal/tui/common/theme.go`, `internal/tui/list/list.go`: status colours and marks. `sessions.go` prints the saved status, so `blocked` appears there too.
- The emulator's parser ends OSC strings at `ESC \` or BEL; `vterm`'s `init` already keeps `0x9C` inside them.
- Constraint: a session whose program is a shell (the `terminal` profile) may run Claude Code inside it. A Claude Code that crashes there writes no `state=clear`, so the terminal keeps its last report until the next one. Accepted here and noted in the docs; herdr-core clears it by watching the foreground process.
- What Claude Code reports at a permission prompt and at the workspace trust prompt was measured first with `.grapes/92/tmp/probe.py` and is in the comments as `[FINDINGS]`: both are `blocked` with `kind=permission`.

## Acceptance Criteria
- [x] A program that writes the probe on Vineyard's server reads back the reply above.
- [x] After a program reports `working`, `blocked` with a kind and message, and `done`, `Statuses` returns each in turn with `Reported` true; after `state=clear` it returns the screen guess.
- [x] A program that never reports is `working` while it prints and `idle` 600 ms after it stops.
- [x] A Claude Code session on Vineyard's server shows running while it works, ready when it finishes, and blocked, with the question, when it asks one. A resize of its pane while it is ready leaves it ready.
- [x] A session in tmux, and one on a protocol 7 server, show running and ready as before.
- [x] The attached status bar shows the same statuses as the list, and `bar.sample` is gone.
- [x] What Claude Code reports at a permission prompt and at the trust prompt is recorded in the comments.
- [x] `docs/architecture.md` (Status Detection, Vineyard's Server, the status table) and `docs/README.md` describe the new flow.

## Verify
Run from the repository root:
```bash
gofmt -l .
go vet ./...
go test ./...
```
Then, in a real terminal with `scripts/drive` (see `docs/development.md`): start a Claude Code session on Vineyard's server, give it a prompt, then a prompt that makes it ask a question; resize the pane while it is ready; attach to a second session and read the status bar. Repeat the first two steps with a session whose profile sets `multiplexer = "tmux"`. Capture screenshots of the list showing running, ready, and blocked.

## Pass Criteria
`gofmt` prints nothing, `go vet` and `go test` pass with the suite under 10 seconds, new tests cover the first three criteria and the fallback, and the screenshots show the three statuses matching what Claude Code was doing.
