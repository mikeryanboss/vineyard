### 2026-12-01T13:55
[STARTED] Server-side typing in `internal/vterm/typing.go`: a queue per terminal, auto-yes, draft hold, second Enter. `vineyard send` calls the server's new `Send`; the inbox, `vineyard drain`, and the TUI's delivery and auto-yes code go.

### 2026-12-01T14:05
[FINDINGS] First real run: with auto-yes, Claude Code 2.1.333 stayed at its trust prompt. The server had answered at once, 0.1 s after the report, and Claude Code dropped the keys. Probe (`.grapes/96/tmp/probe.py`): Down and Enter together 0.1 s after the report were lost; 0.5 s and 2.8 s after, taken. Down and Enter in one write work.

### 2026-12-01T14:06
[DECISION] The server types and answers only once the screen has stayed the same for `settleFor` (600 ms, as `stillFor`), also for programs that report their status. This is herdr-core's "wait for the program to settle". It also covers #24's third problem, a prompt sent during startup. Kept the lead role for saving conversation IDs, which is not typing. `PendingPrompt` is no longer saved: the TUI saves a session only after `Start` has handed the prompt to the server. Removed the server's `Paste` call, which nothing calls now.

### 2026-12-01T14:09
[VERIFY] `gofmt -l .` clean; `go vet ./...` exit 0; `go test -count=1 ./...` all pass, 9.3 s wall with compilation (`internal/vterm` 7.4 s, `internal/tui` 6.7 s). New tests: `internal/vterm/typing_test.go` (texts typed when the program waits, a still screen for non-reporters, the draft hold, auto-yes answers including Claude Code's trust prompt), `TestStart_HandsThePromptAndAutoYesToTheServer`, `TestApp_ToggleAutoYesIsSavedAndTold`, `TestRun_SendSaysWhenTheMessageIsQueued`.
Real terminal (`scripts/drive`, Claude Code 2.1.333, fresh untrusted repositories):
- `-y -i 1`, create, quit the TUI 3 s after the start: the server answered the trust prompt, typed the prompt, and the agent wrote `hello1.txt` 8 s after the start, with no Vineyard open.
- Without `-y`: the list showed `◆ trust this folder`; nothing was typed. Attached, Down and Enter by hand: the prompt arrived while attached.
- Attached and the agent working, typed `draft text`, then `vineyard send 3/write-hello3-txt …` printed `Queued for 3/write-hello3-txt: delivered once it waits for input`. After the turn ended the draft held the message back; ctrl+u cleared it and the message was typed and submitted.
No "pressing Enter again" in the server log: every first Enter submitted. Screenshots: `.grapes/96/tmp/{blocked,draft,delivered}.png`. PASS.
