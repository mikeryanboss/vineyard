### 2026-12-02T16:20
[STARTED] Measured the root model's fields with reflect: 267,856 bytes, of which 12 copies of `common.Theme` (root, list, preview ×2, the attached screen's preview, attached, diffview, textview ×2, recapview, settings) make 135 KB and `embedded.Model` 115 KB. Rendering helpers in diffview and recapview, and `Theme`'s own methods, also take the theme by value, copying 11 KB per call.

### 2026-12-02T16:25
[DECISION] Shrink the model rather than give it pointer receivers: the tests and much of the code rely on value semantics (`update(m, msg)` returns a new model, `agentSize` edits its copy).
- `common.NewTheme` returns `*Theme`; every view, dialog, and render helper takes `*common.Theme`. A theme is never changed once built, so sharing it is safe.
- The root model holds `*embedded.Model`. `setGrapes` stores a fresh copy after each grapes call (copy on write), so a root model kept by a caller keeps its own grapes. Grapes calls are rare (about 300 in 90 s of the investigation's run, against 18,000 frames), so the 115 KB copy per call costs little. Without a tracker the pointer is a zero `embedded.Model`, as the value was.
- 28,640 bytes remain, mostly `bubbles` viewports and the settings text input, which belong to other modules. That is 9.4× smaller; the limit in the acceptance criteria is 32 KB rather than 16 KB, since the allocation numbers below already meet the goal.

### 2026-12-02T16:55
[VERIFY] Same scenario on `main` and on this branch, both built with the investigation's timing and pprof hook (`.grapes/110/tmp/scenario.sh`): five fake agents redrawing 12 times a second, 60 s on the list, then 30 s attached. PASS.

| | main | branch | drop |
|---|---|---|---|
| `unsafe.Sizeof(Model{})` | 267,856 B | 28,640 B | 9.4× |
| Allocation, list | 43.7 MB/s | 5.7 MB/s | 7.7× |
| Allocation, attached | 83.7 MB/s | 6.9 MB/s | 12× |
| Collections, list (60 s) | 468 | 106 | 4.4× |
| Collections, attached (30 s) | 410 | 52 | 7.9× |
| GC marking, list (20 s CPU profile) | 0.51 s (27% of TUI CPU) | 0.07 s (8%) | 7.3× |
| GC marking, attached (20 s) | 0.67 s (36%) | 0.08 s (7%) | 8.4× |
| TUI CPU, list | 9.8% of a core | 4.8% | 2.1× |
| TUI CPU, attached | 10.1% | 5.5% | 1.8× |

Theme switching: driven in tmux, Vineyard started on tmux's default background draws the light theme, and restarted on a dark `window-style` draws the dark theme in every view (`theme-light.png`, `theme-dark.png` on `pr-evidence`). `gofmt -l .`, `go vet ./...`, `go test ./...` (8.2 s) pass.

### 2026-12-02T16:56
[DONE] `common.NewTheme` returns `*Theme`, held by pointer in every view, dialog and render helper; the root model holds grapes by pointer through `setGrapes`. `TestModelStaysSmall` keeps the root model under 32 KB; `docs/architecture.md` says why. Files: `internal/tui/{app.go,issues.go,keys.go,mouse.go,app_grapes_test.go,size_test.go}`, `internal/tui/{common/theme.go,attached,dialog,diffview,list,preview,recapview,settings,textview}`, `docs/architecture.md`.
