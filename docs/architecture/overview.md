# IRIS Architecture Reconciliation (M0 Baseline)

This document maps the canonical **Master Architecture v2.0 + Video Engine v2.1** against the inspected repository state (`M0`).

## 1. Component Mapping

| Canonical Component | Current Repository Artifact | M0 Status | Notes / Gaps |
|---|---|---|---|
| **IRIS Gateway** | `internal/gateway/gateway.go` | Partial (`VF`) | Implements original-first identity upload and streaming retrieval, but directly executes compression/decompression instead of delegating strictly via Dispatcher -> Engines -> Shared Integrity Service. |
| **Logical Application API** | `internal/api/server.go`, `cmd/iris-server/main.go` | Partial (`VF`) | Has `POST /api/v1/objects`, `GET`, `LIST`, `/metadata`, `/optimize`, `/jobs`, `/healthz`; missing `HEAD` and `DELETE` object endpoints and explicit read-lease lifecycle. |
| **File Analyzer** | `internal/detector/detector.go` | Partial (`VF`) | Implements bounded 8 KiB prefix sniffing (`DetectStream`, `DetectBytes`) and explicit format specs; lacks canonical 4-state outcome (`SUPPORTED_CANDIDATE`, `UNSUPPORTED`, `AMBIGUOUS`, `MALFORMED`). |
| **Dispatcher** | *(none)* | Missing (`VF`) | Routing between text/generic/passthrough is currently embedded inside `internal/controller` and `internal/gateway`. |
| **Text Processing Engine** | `internal/engines/text/text.go`, `internal/compression/zstd/zstd.go` | Partial (`VF`) | Supports `txt`, `json`, `csv`, `xml`, `log` via `klauspost/compress/zstd` (`fast`/`default`/`better`/`best`); lacks dictionary version/storage lifecycle and engine-level benchmark harness. |
| **Image Processing Engine** | *(none)* | Missing (`VF`) | Not implemented. Host lacks `cjxl`/`djxl` binaries (`NOT FOUND`). |
| **Video Processing Engine (V1 & V2)** | *(none)* | Missing (`VF`) | Not implemented. Host lacks `ffmpeg`/`ffprobe` binaries (`NOT FOUND`). |
| **Shared Generic Binary Capability** | `internal/gateway/gateway.go` (`"generic"`) | Partial (`VF`) | Ad-hoc `"generic"` branch in gateway using `zstd`; needs clean isolation outside specialized engines. |
| **Optimization Controller** | `internal/controller/controller.go`, `sampler.go`, `monitor.go` | Partial (`VF`) | Implements 3-region sampling, resource snapshot, and adaptive Zstd level selection; missing full economic cost model, multi-candidate trial policy, and canonical 7-value outcome enum. |
| **Representation Manager** | `internal/catalog/sqlite.go` | Partial (`VF`) | Manages states (`pending`, `verifying`, `active`, `superseded`, `failed`) and atomic activation; lacks `retired` grace period, read leases/refcounts, and composite FK pointer invariants. |
| **Metadata Catalog** | `internal/catalog/sqlite.go`, `internal/catalog/jobs.go` | Partial (`VF`) | Uses SQLite WAL (`modernc.org/sqlite`) with `logical_objects`, `representations`, and `optimization_jobs`; lacks `operation_journal`, `dictionaries`, `benchmarks`, and DB-level pointer-ownership FKs. |
| **Immutable Manifest Service** | `internal/manifest/manifest.go`, `internal/gateway/gateway.go` | Partial (`VF`) | Single-stage manifest JSON written to `ObjectStore`; lacks multi-stage ordered transformation pipeline (`S1 -> S2 -> S3`), sidecar references, and HMAC signing. |
| **Operation Journal** | *(none)* | Missing (`VF`) | No durable operation/commit journal table for crash reconciliation. |
| **Job Manager / Scheduler** | `internal/scheduler/scheduler.go` | Partial (`VF`) | Bounded concurrency, memory budget reservation, leases, fencing tokens, retries, cancellation implemented; executes in-process rather than isolated credential-free workers. |
| **Storage Adapter** | `internal/storage/store.go`, `local.go`, `minio.go` | Exists (`VF`) | `ObjectStore` isolates MinIO (`minio-go/v7`) and `LocalStore` (`PutStream`, `GetStream`, `GetRange`, `Stat`, `Delete`, `HealthCheck`). Live MinIO untested (`docker`/`minio` not installed on host). |
| **Shared Integrity Service** | `internal/integrity/integrity.go` | Partial (`VF`) | `CountingHasher` and `VerifyCopy` exist, but candidate read-back verification (`verifyStoredCandidate`) and download verification (`verifyingReadCloser`) currently live inside `internal/gateway`. |
| **Reconciliation & Recovery** | *(none)* | Missing (`VF`) | Only expired-lease sweep exists in `ClaimNextJob`; no crash reconciliation or quarantine workflow. |
| **Web Frontend** | `web/` (React 19 + TypeScript + Vite) | Exists (`VF`) | Builds cleanly (`web/dist/`) and serves from `iris-server`; lacks benchmark/economics dashboard (later milestone). |
| **Harness & CI** | `Makefile`, `deployments/` | Partial (`VF`) | No `AGENTS.md`, `STATUS.md`, `M00-M13` plans, or mechanical CI architecture guardrails existed prior to M0. |

## 2. Stale / Conflicting Artifacts Found in M0
1. `docs/PIPELINE_SPEC.md` (`VF`): Describes the discarded compression-first OpenZL/AVIF/AV1 chunking prototype and directly conflicts with the approved original-first Master Architecture v2.0. Marked for removal/replacement in M1.
2. `docs/ARCHITECTURE.md` (`VF`): Only describes the old Phase 1 prototype. Will be updated under the structured `docs/architecture/` tree in M1.
3. `git status` (`VF`): Tracks 3 historical commits (`515d233`, `83ff287`, `5033f30`) from the earlier prototype; current Go/React workspace (`internal/`, `cmd/iris-server/`, `web/`, `tests/integration/`) is uncommitted in the working tree.

