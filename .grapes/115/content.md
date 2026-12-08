## Goal
Ensure `devcontainer up` succeeds cleanly on Linux hosts whose user UID is not 1000, including `postCreateCommand` (`go mod download`).

## Description
In `.devcontainer/Dockerfile`, the Go module cache directory is pre-created at `/go/pkg/mod` and chowned to `vscode:vscode` (UID 1000) with mode `2755`. When `devcontainer up` runs on a Linux host whose UID differs from 1000 (for example UID `170285`), `@devcontainers/cli`'s `updateRemoteUserUID` remaps `vscode` to the host UID/GID and recursively chowns `/home/vscode`, but does not chown `/go`. As a result, the `vineyard-go-mod-cache` named volume initializes owned by `1000:1000` (`drwxr-sr-x`), and `postCreateCommand` (`go mod download`) fails with `mkdir /go/pkg/mod/cache: permission denied` under `--cap-drop=ALL` and `no-new-privileges:true`.

Move `GOPATH` to `/home/vscode/go`, pre-create `/home/vscode/go/pkg/mod` as `vscode`, add `/home/vscode/go/bin` to `PATH`, and mount `vineyard-go-mod-cache` at `/home/vscode/go/pkg/mod`. Because `/home/vscode/go/pkg/mod` lives inside `/home/vscode`, `updateRemoteUserUID` updates its ownership automatically before Docker initializes the named volume.

## Context
- `.devcontainer/Dockerfile`: lines 50-60 create `/go/pkg/mod` and chown `/go`; lines 70-84 set `USER vscode`, `ENV HOME`, `ENV PATH`, and pre-create mount targets under `/home/vscode`.
- `.devcontainer/devcontainer.json`: line 13 mounts `source=vineyard-go-mod-cache,target=/go/pkg/mod,type=volume`; line 31 runs `"postCreateCommand": "go mod download"`.
- Observed failure inside `devcontainer exec`: `go: writing go.mod cache: mkdir /go/pkg/mod/cache: permission denied` with `id` reporting `uid=170285(vscode) gid=12289(vscode)` and `/go/pkg/mod` owned by `1000:1000`.

## Acceptance Criteria
- [x] `.devcontainer/Dockerfile` sets `GOPATH=/home/vscode/go`, includes `/home/vscode/go/bin` in `PATH`, and pre-creates `/home/vscode/go/pkg/mod` as `vscode` (removing the `/go/pkg/mod` and `chown -R vscode:vscode /go` workaround).
- [x] `.devcontainer/devcontainer.json` mounts `vineyard-go-mod-cache` at `/home/vscode/go/pkg/mod`.
- [x] `devcontainer up --remove-existing-container` completes with `"outcome":"success"`, including `postCreateCommand` (`go mod download`) and `postStartCommand`, on a non-1000 UID host.
- [x] Inside the running container, `go env GOPATH GOMODCACHE` reports `/home/vscode/go` and `/home/vscode/go/pkg/mod`, and `go test ./internal/diff` succeeds.

## Verify
Remove any previously mis-owned `vineyard-go-mod-cache` volume if present, then run from the worktree:
```bash
npx --yes @devcontainers/cli up --remove-existing-container --workspace-folder .
npx --yes @devcontainers/cli exec --workspace-folder . bash -lc 'id && go env GOPATH GOMODCACHE && ls -ld /home/vscode/go/pkg/mod && go test ./internal/diff'
```

## Pass Criteria
- `devcontainer up` exits with code 0 and prints `"outcome":"success"`.
- `go mod download` in `postCreateCommand` completes without permission errors.
- `/home/vscode/go/pkg/mod` is owned by `vscode:vscode` (matching the container user's UID/GID).
- `go test ./internal/diff` passes.
