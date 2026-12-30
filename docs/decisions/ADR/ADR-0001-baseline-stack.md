# ADR-0001: Baseline Technology Stack (M0 Reconnaissance)

- **Status**: Confirmed (`DD`, verified against repository state in `M0`)
- **Date**: 2026-12-15

## Context
The Master Implementation Prompt requires inspecting the existing repository before locking the implementation language, runtime, catalog, and object-store dependencies.

## Verified Observations (`VF`)
1. Existing backend code is written in **Go (`go1.27.0` on `windows/amd64`)** under module `iris` (`go.mod`).
2. Existing dependencies in `go.mod`:
   - `github.com/minio/minio-go/v7 v7.4.1` (S3/MinIO object storage client)
   - `modernc.org/sqlite v1.64.0` (pure-Go SQLite driver, avoiding Windows MinGW CGO build issues)
   - `github.com/klauspost/compress v1.19.2` (Zstandard codec)
3. Existing frontend is **React `^19.0.0` + TypeScript `^5.7.2` + Vite `^6.0.5`** in `web/`, built and verified with `node v24.22.1` and `npm 11.19.1`.
4. Existing test suite (`go test -count=1 ./...`) passes across 7 tested packages (`catalog`, `zstd`, `controller`, `detector`, `integrity`, `scheduler`, `storage`, `tests/integration`).

## Decisions
- **Confirmed**: Retain **Go 1.27.0**, **SQLite WAL (`modernc.org/sqlite`)**, **MinIO S3 (`minio-go/v7`) + `LocalStore` dev adapter**, **`klauspost/compress`**, and **React + TypeScript (`web/`)** in a single-service modular architecture.
- **Provisional / Unresolved (`UNK`)**:
  - Image Engine JPEG JBRD tooling (`cjxl`/`djxl` or Go/C library binding) — `cjxl`/`djxl` are not installed on the current host.
  - Video Engine V2 codecs (`FFV1`, `x265`, `x264`) — `ffmpeg`/`ffprobe` are not installed on the current host.
  - Live MinIO container verification — `docker` and `minio` are not installed on the current host.

