### 2026-12-01T14:14
[STARTED] New package `internal/agent`: `Agent` interface, `For(program)`, and `claude.go`, `agy.go`, `other.go`. Callers in `session`, `vterm`, `tui`, `send.go`, and `sessions.go` ask it.

### 2026-12-01T14:16
[DECISION] One package with a file per agent, not a package per agent: the agents share the recap reader and the shell quoting. Subagent rows keep calling `internal/subagent` directly, gated by `Agent.Subagents()`; the check that Claude Code is not asking a question moved from `subagent.Open` to `agent.OpenSubagent`, so `subagent` no longer imports `session`. Added `Name()` for the recap tab's "has no transcript" message. "Does it report status" is not in the interface: the server learns that from the program itself (OSC 7501), so no agent needs to say it.

### 2026-12-01T14:20
[VERIFY] `gofmt -l .` clean; `go vet ./...` exit 0; `go test -count=1 ./...` all pass, 8.35 s wall with compilation. `rg -n '"claude"|"agy"|"aider"|"gemini"' --type go` outside `internal/agent`, tests, `internal/tui/testutil`, and `internal/config`: nothing. `go list -deps ./internal/subagent | rg internal/session`: nothing. Moved tests: `TestAgyHistory_IncrementalAndResets` (was `TestAgyReader_…`), `TestAsks` (was `TestScreenDetection`), `TestOpenSubagent_LeavesQuestionsAlone` (was `TestOpen_LeavesQuestionsAlone`); new `TestAllow`.
Real terminal (`scripts/drive`, Claude Code 2.1.333, `-y -i 1`): the session started on its prompt and wrote `hello1.txt`; the recap tab showed the prompt and response; check out then resume launched `claude --resume 63395d94-…`, the saved conversation; a subagent the agent started showed as `▸ 1 subagent done` under the session. Screenshots `.grapes/97/tmp/{recap,subagent}.png`. PASS.
