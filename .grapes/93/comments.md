
### 2026-12-01T13:05
[STARTED] The server answers the probe and records reports in `internal/vterm`; the screen guess moves into the server and is computed when statuses are asked for; the TUI and the attached bar read `Statuses`.

### 2026-12-01T13:06
[FINDINGS] Claude Code 2.1.333 at its prompts, measured with `.grapes/92/tmp/probe.py` in a new, untrusted directory:
- Trust prompt: `state=blocked:app=claude-code:kind=permission:msg=<"trust this folder">`, 0.2 s after start. Once answered with yes: `state=clear`, then `state=idle`.
- Permission prompt (`--permission-mode default`, asked to write a file): `state=blocked:kind=permission:msg=<"approve Write: /path/hello.txt">`. Once approved: `state=working`, then `state=done`.
- While working it may repeat `state=working` with a `msg` naming the step ("Creating empty file named probe-file").
- The trust prompt reads "Quick safety check: Is this a project you created or one you trust?" and selected "No, exit" by default there: Enter ended Claude Code. The permission prompt offered "1. Yes / 2. Yes, and switch to accept edits / 3. No". Neither holds the strings in `internal/session/screen.go` ("Do you trust the files in this folder?", "No, and tell Claude what to do differently"), so today's auto-yes and trust handling do not fire for these prompts in this version. Not changed here; it belongs to stage 2 of #92, which can use `kind=permission` and the message instead.

### 2026-12-01T13:20
[DECISION] Three departures from the first plan. The screen guess has no sampler goroutine: it is computed when a status is asked for, from the time of the program's last write, so it is right however rarely anyone asks. `Statuses` returns no `Since`: nothing reads it. The blocked message takes the place of the branch on the list's branch line; lists without that line show only the mark.

### 2026-12-01T13:21
[VERIFY] PASS. From the worktree: `gofmt -l .` prints nothing; `go vet ./...` passes; `go test ./...` passes in 9.9 s wall time with compilation (`internal/tui` takes 7.3 s, 7.1 s before this change). New tests: `internal/vterm/status_test.go` (probe reply, reports, skipped reports, clear, the guess, a resize of an idle screen), `bar_test.go`, `client_test.go` (`Statuses` with no server, on this server, and `ErrNoStatuses` on a protocol 6 server), and `TestApp_StatusFollowsWhatTheMultiplexerSays`, `TestApp_PendingPromptWaitsForAReportedIdle` in `internal/tui/app_test.go`.
Driven with `scripts/drive` and Claude Code 2.1.333 on Vineyard's server: a new session showed blocked with "trust this folder"; after trusting, ready; with a prompt, running; at an AskUserQuestion, blocked with "answer: Which colour do you p…"; after the answer, ready. Resizing the window twice while ready left it ready over seven checks. Attached to one session with another blocked, the bar showed "◆ bar demo". Screenshots are in the pull request.
Not driven: a tmux session and a protocol 7 server. Their path is the unchanged fingerprint branch, covered by `TestApp_StatusFollowsScreenChanges` and `TestApp_ReadyNeedsTheScreenStillForStillFor`; tmux is to be removed (#94).
Seen while testing, not caused by this change: `go test ./internal/vterm -run TestAttachMouseModesAcrossAltScreen` fails when run alone, at `9e40f0f` too, and passes in the whole package.
