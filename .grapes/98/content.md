## Goal
An update of Vineyard needs no new server unless it removes or changes what
Vineyards and servers send each other. Today every change to the calls takes
a new protocol, a new socket, and a new server, and the agents of the old one
stay behind on it (#92, finding 5). First half of stage 4 of #92.

## Description
`protocol` in `internal/vterm/daemon.go` said to change it "with any change to
the calls, their arguments, or attaching". It went from 1 to 9 in seven
weeks. Most of those changes only added: protocol 8 added `Statuses`, 9 added
`Send`, `SetAutoYes`, and a field of `Start`. A Vineyard already copes with a
server that lacks a newer call: the call fails with "can't find method", and
the client turns that into `session.ErrNoStatuses` or `session.ErrNoTyping`.

So, within a protocol, the wire only grows:
- Calls, their arguments and replies, and an attachment's messages may gain
  calls and fields. gob passes over a field one side lacks.
- A Vineyard copes with a server that lacks a newer call.
- A server that lacks a newer field ignores it without a word, so a change
  that must not be ignored is a call of its own.
- `protocol` rises only to remove or change something.

A test, `TestCallsOnlyGrow` in `internal/vterm/calls_test.go`, describes the
wire by reflection: each call of `vterm.Service` with its argument and reply,
the attachment's messages (`AttachRequest`, `size`, `AttachResult`), and every
field of their types, with the kind of named types such as `session.State`.
`internal/vterm/testdata/calls.txt` keeps every line ever described for the
current protocol. A line that disappears fails the test; new lines need
`-update`, which only adds.

## Context
- The plan in #92 also had `Version` list the server's features, as
  herdr-core's `hello` does. Not done: no Vineyard needs it. Calls report
  their own absence, and the rule above makes a field that must not be
  ignored a call. Add a feature list when a field must be checked after all.
- The second half of stage 4, handing a server's terminals to its successor,
  is #99.

## Acceptance Criteria
- [x] `TestCallsOnlyGrow` fails when a recorded call, field, or attachment
  message is removed or changed, and when a new one is not recorded.
- [x] `testdata/calls.txt` records protocol 9.
- [x] The comment on `protocol` and "Vineyard's Server" in
  `docs/architecture.md` state the rule.

## Verify
Run from the worktree root:
```bash
gofmt -l . && go vet ./... && go test ./...
sed -i 's/field Text string/field Body string/' internal/vterm/testdata/calls.txt
go test ./internal/vterm -run TestCallsOnlyGrow   # fails: the recorded field is gone
git checkout internal/vterm/testdata/calls.txt
```

## Pass Criteria
Checks pass; the edited record fails with a message naming the line that is
gone and the new one not yet recorded.
