### 2026-12-01T14:39
[DECISION] No feature list in `Version` yet. Calls already report their absence ("can't find method"), and the rule that a change a server must not ignore is a call of its own covers fields. A list without a reader would be a feature nobody uses.

### 2026-12-01T14:40
[VERIFY] `gofmt -l .` clean; `go vet ./...` exit 0; `go test -count=1 ./...` all pass. `TestCallsOnlyGrow` recorded protocol 9 (63 lines). Renaming `SendArgs.Text` to `Body` in the record failed the test: `"type vterm.SendArgs field Body string" is gone …` and `new on the wire, not yet in testdata/calls.txt … type vterm.SendArgs field Text string`. PASS.
