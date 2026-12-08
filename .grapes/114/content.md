## Goal
Fix `.devcontainer/Dockerfile` so the devcontainer image builds cleanly with Go 1.26, matching `go.mod` (`go 1.26.0`) and `github.com/mikeryanboss/vineyard@latest`.

## Description
Building `.devcontainer/Dockerfile` currently fails during `go install github.com/mikeryanboss/vineyard@latest` with:
`go: github.com/mikeryanboss/vineyard@latest: github.com/mikeryanboss/vineyard@v0.1.70 requires go >= 1.26.0 (running go 1.25.14; GOTOOLCHAIN=local)`.

Update both base image stages in `.devcontainer/Dockerfile` from `mcr.microsoft.com/devcontainers/go:1.25-trixie` to `mcr.microsoft.com/devcontainers/go:1.26-trixie` (which is published on MCR for both `amd64` and `arm64`), and update the Go version mentioned in `docs/development.md` under `## Dev Container` from Go 1.25 to Go 1.26.

## Context
- `.devcontainer/Dockerfile` lines 5 and 23 use `FROM mcr.microsoft.com/devcontainers/go:1.25-trixie`.
- `go.mod` line 3 requires `go 1.26.0`.
- `docs/development.md` line 15 documents the devcontainer image as having Go 1.25.
- `docker manifest inspect mcr.microsoft.com/devcontainers/go:1.26-trixie` confirms the `1.26-trixie` tag exists for `linux/amd64` and `linux/arm64`.

## Acceptance Criteria
- [x] `.devcontainer/Dockerfile` uses `mcr.microsoft.com/devcontainers/go:1.26-trixie` for both stages.
- [x] `docs/development.md` reflects Go 1.26 in the Dev Container section.
- [x] `docker build -f .devcontainer/Dockerfile .devcontainer` succeeds end-to-end.
- [x] Built container reports `go1.26.*` and has `grapes`, `vineyard`, `freeze`, `git` (>= 2.49), `gh`, `hunk`, `claude`, and `agy` installed and executable as `vscode`.

## Verify
Run from the worktree root:
```bash
docker build -t vineyard-devcontainer-test -f .devcontainer/Dockerfile .devcontainer
docker run --rm --cap-drop=ALL --security-opt=no-new-privileges:true vineyard-devcontainer-test bash -lc 'go version && git --version && which grapes vineyard freeze gh hunk claude agy'
```

## Pass Criteria
- `docker build` exits with code 0.
- `go version` prints `go1.26.*`.
- `git --version` prints `git version 2.49.0` (or newer).
- `which grapes vineyard freeze gh hunk claude agy` exits with code 0 and prints paths for all tools.
