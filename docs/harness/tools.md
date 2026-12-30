# Harness Tools (`docs/harness/tools.md`)

- **Go Toolchain**: `go1.27.0 windows/amd64` (`go test`, `go vet`, `go build`) — `VF`.
- **Node/Frontend**: `node v24.22.1`, `npm 11.19.1` (`tsc -b && vite build`) — `VF`.
- **Verification Script**: `scripts/verify.ps1` (runs `go vet ./...`, `go test -count=1 ./...`, and `web` build).
- **Missing External Tools (`DEF-007` / `BLK`)**: `docker`, `minio`, `ffmpeg`, `ffprobe`, `cjxl`, `djxl` are `NOT FOUND` on `PATH`.

