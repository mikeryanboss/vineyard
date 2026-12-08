### 2026-12-08T13:45
[STARTED] Reproduced devcontainer build failure: `go install github.com/mikeryanboss/vineyard@latest` fails because `v0.1.70` requires `go >= 1.26.0` while the base image `mcr.microsoft.com/devcontainers/go:1.25-trixie` ships Go 1.25.14 with `GOTOOLCHAIN=local`. Verified `mcr.microsoft.com/devcontainers/go:1.26-trixie` exists on MCR for amd64 and arm64. Updating `.devcontainer/Dockerfile` and `docs/development.md`, then rebuilding and verifying the image.

### 2026-12-08T13:55
[VERIFY]
- `docker build --progress=plain -t vineyard-devcontainer-test -f .devcontainer/Dockerfile .devcontainer`: PASS (exit 0, 2m46s).
- `docker run --rm --cap-drop=ALL --security-opt=no-new-privileges:true vineyard-devcontainer-test bash -lc 'go version && git --version && which grapes vineyard freeze gh hunk claude agy'`: PASS (`go version go1.26.11 linux/amd64`, `git version 2.49.0`, all 7 binaries found).
- `gofmt -l .` (empty), `go vet ./...` (clean), `go test ./...` (PASS).

[DONE] Updated `.devcontainer/Dockerfile` (both stages to `mcr.microsoft.com/devcontainers/go:1.26-trixie`) and `docs/development.md` (Go 1.25 -> Go 1.26).
