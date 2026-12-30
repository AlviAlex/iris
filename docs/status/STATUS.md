# IRIS Project Status

- **Current Milestone**: `M13 — Export, migration, and production readiness`
- **Status**: `COMPLETE (ALL MILESTONES M0–M13 COMPLETE)`
- **Next Permitted Milestone**: `NONE — Release acceptance verified` (external host binary integration for `docker`/`minio`/`ffmpeg` documented under `DEF-007`; `cjxl`/`djxl` `libjxl v0.13.0` installed and verified)
- **Architecture Baseline**: Master Architecture v2.0 + Video Engine v2.1

## Verified Evidence (`VF` / `MR`)

- `scripts/verify.ps1`: exited `0` (`go vet ./...` clean; all uncached Go tests across `internal/*`, `tests/harness`, `tests/benchmarks`, `tests/fuzz`, and `tests/integration` passed including `TestM13LosslessExportMigrationAndBackupRestore`; `web` build succeeded in `1.53s`).
- `go build -o bin/iris-server.exe ./cmd/iris-server`: exited `0`.

## Completed Milestones

- [x] `M0 — Repository reconnaissance and architecture lock` ([docs/plan/M00.md](../plan/M00.md))
- [x] `M1 — Project foundation and harness` ([docs/plan/M01.md](../plan/M01.md))
- [x] `M2 — Identity storage lifecycle (audit & hardening)` ([docs/plan/M02.md](../plan/M02.md))
- [x] `M3 — Catalog and manifests` ([docs/plan/M03.md](../plan/M03.md))
- [x] `M4 — Logical application API` ([docs/plan/M04.md](../plan/M04.md))
- [x] `M5 — Jobs, operation journal, read leases, and recovery` ([docs/plan/M05.md](../plan/M05.md))
- [x] `M6 — Engine interfaces and dispatcher` ([docs/plan/M06.md](../plan/M06.md))
- [x] `M7 — Text Engine` ([docs/plan/M07.md](../plan/M07.md))
- [x] `M8 — Image Engine` ([docs/plan/M08.md](../plan/M08.md))
- [x] `M9 — Video Engine V1` ([docs/plan/M09.md](../plan/M09.md))
- [x] `M10 — Video Engine V2` ([docs/plan/M10.md](../plan/M10.md))
- [x] `M11 — Optimization Controller and approved additional file families` ([docs/plan/M11.md](../plan/M11.md))
- [x] `M12 — Economic eligibility and hardening` ([docs/plan/M12.md](../plan/M12.md))
- [x] `M13 — Export, migration, and production readiness` ([docs/plan/M13.md](../plan/M13.md))

## Open Defects & Tooling Blockers

See [docs/decisions/DEFECTS.md](../decisions/DEFECTS.md) (`DEF-001`–`DEF-006`, `DEF-008`, and `DEF-007` JBRD `cjxl`/`djxl` resolved; `DEF-007` tracks missing `docker`/`minio`/`ffmpeg`/`ffprobe` binaries on host).

## Next Permitted Action

System ready for local deployment (`.\bin\iris-server.exe`) or provisioning optional host binaries per [docs/decisions/DEFECTS.md](../decisions/DEFECTS.md).
