### 2026-12-08T14:25
[STARTED] Reproduced `devcontainer up` failure on non-1000 UID host (`uid=170285(vscode)`): `/go/pkg/mod` stays owned by `1000:1000` after `updateRemoteUserUID` chowns `/home/vscode`, causing `go mod download` to fail with `mkdir /go/pkg/mod/cache: permission denied`. Moving `GOPATH` and the `vineyard-go-mod-cache` mount target to `/home/vscode/go/pkg/mod`.

### 2026-12-08T14:55
[VERIFY]
- Removed previously mis-owned `vineyard-go-mod-cache` volume and ran `npx --yes @devcontainers/cli up --remove-existing-container --workspace-folder <standalone-repo>`: PASS (`"outcome":"success"`, both `postCreateCommand` `go mod download` and `postStartCommand` succeeded).
- Inside the container (`uid=170285(vscode) gid=12289(vscode)`): `go env GOPATH GOMODCACHE` printed `/home/vscode/go` and `/home/vscode/go/pkg/mod`, `ls -ld /home/vscode/go/pkg/mod` showed `drwxr-xr-x 7 vscode vscode`, and `go test ./internal/diff` passed (`0.001s`).
- `gofmt -l .` (empty), `go vet ./...` (clean), `go test ./...` (PASS).

[DONE] Moved `GOPATH` to `/home/vscode/go` and `vineyard-go-mod-cache` mount target to `/home/vscode/go/pkg/mod` in `.devcontainer/Dockerfile` and `.devcontainer/devcontainer.json`.
