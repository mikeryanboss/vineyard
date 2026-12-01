## Goal
One place says what Vineyard knows about each agent program: how to launch
and resume it, the prompts it shows and how to answer them, its transcripts,
and whether it has subagents. Stage 3 of #92 (finding 4). Today that
knowledge is spread over eight files, and each new agent or new Claude Code
version means finding every branch on the program's name.

## Description
A new package, `internal/agent`, holds an `Agent` interface and one file per
agent program: `claude.go` (Claude Code), `agy.go` (Antigravity CLI), and
`other.go` for programs Vineyard knows only by their permission prompts
(aider, Gemini CLI) or not at all. `agent.For(program)` returns the agent a
launch command runs. Callers ask it instead of comparing `ProgramName`
results.

The interface has what the callers need, no more:

| Method | Replaces |
| --- | --- |
| `Launch(program, branch)` | `launchCommand` in `internal/session/manager.go` |
| `Resume(program, branch, dir, conversation)` | `resumeCommand`, `antigravityDir`, `AgyReader` in `manager.go` |
| `Conversation(dir)` | `LiveBackend.Conversation` in `internal/tui/backend.go` |
| `Recaps()`, `Recap(dir, conversation)` | `hasRecap` in `internal/tui/app.go`, `LiveBackend.Recap` |
| `Subagents()` | `isClaude` in `app.go` and the `"claude"` checks in `statusCmd` |
| `Asks(screen)` | `AwaitingPermission`, `AwaitingTrust` in `internal/session/screen.go` |
| `Allow(message)` | `PermissionAnswer` in `screen.go` |
| `TakesText(screen)` | the subagent-list check in `internal/vterm/typing.go` |

Claude Code's other knowledge moves beside it: the registry of running Claude
Code sessions (`claudeAgents` in `sessions.go`, used by `send.go`) and the
check before opening a subagent (`subagent.Open` asked
`session.AwaitingPermission`). `internal/recap` and `internal/subagent` stay
the readers of the transcripts and of Claude Code's subagent list;
`internal/agent` is the one package that calls them for an agent's launch,
resume, conversation, and recap. Their caches (`recap.Reader`, the Antigravity
history reader) move from `LiveBackend` and `Manager` into the agents. The
subagent rows keep calling `internal/subagent`, Claude Code's own package,
when `Subagents()` says the agent has them.

Dependencies afterwards: `session`, `vterm`, `tui`, and `main` import
`agent`; `agent` imports `recap` and `subagent`; `subagent` no longer imports
`session`.

## Context
- Behaviour does not change; existing tests keep passing, moved with the code
  they test where it moves.
- `ProgramName` moves to `agent`; `ShellQuote` moves with `Launch`, which
  needs it.
- One package rather than one per agent: the agents share the readers and the
  quoting, and three small packages plus an interface package would add
  imports and no separation that a file per agent does not give.

## Acceptance Criteria
- [x] `internal/agent` exists with `Agent`, `For`, and a file per agent.
- [x] No file outside `internal/agent` compares a program's name with an
  agent's: `rg -n '"claude"|"agy"|"aider"|"gemini"' --type go` finds them only
  in `internal/agent`, tests and their fixtures (`internal/tui/testutil`),
  and configuration defaults.
- [x] `subagent` does not import `session`.
- [x] Suite passes in under 10 s; launch, resume, recaps, subagent rows, and
  auto-yes behave as before.
- [x] `docs/README.md` maps agent knowledge to `internal/agent`;
  `docs/architecture.md` names it in the package list.

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./... && go test ./...
rg -n '"claude"|"agy"|"aider"|"gemini"' --type go | rg -v '_test.go|internal/agent/|internal/config/|internal/tui/testutil/'
go list -deps ./internal/subagent | rg internal/session
```
Then start a Claude Code session in a development build, check its subagent
rows and recap tab, pause and resume it.

## Pass Criteria
Checks pass; both `rg` commands print nothing; the session resumes its
conversation and shows its recap.
