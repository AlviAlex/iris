# AGENTS.md — IRIS Engineering Control Harness

IRIS is a **resource-aware, format-aware, byte-exact lossless object-storage optimization middleware** positioned in front of S3-compatible object storage (MinIO).

## Mandatory Read-Before-Write Protocol

Before starting any task or milestone:
1. Read `AGENTS.md` (this file).
2. Read `docs/status/STATUS.md`.
3. Read `docs/architecture/constraints.md`.
4. Read the active milestone plan in `docs/plan/M*.md` and relevant `docs/decisions/` files.

## Non-Negotiable Architectural Rules

1. **Exact-Byte Preservation**: Every accepted transformation must satisfy `SHA256(original_bytes) == SHA256(reconstructed_bytes)` and identical byte length. Visually identical images/frames are invalid.
2. **Original-First Storage**: Store unmodified `identity` first, commit catalog, then optimize asynchronously. Never overwrite physical representations.
3. **Three Mandatory Engines**: IRIS must contain independent **Text**, **Image**, and **Video** processing engines (each implementing real compression + decompression). Never remove an engine or replace it with passthrough-only behavior. Generic binary compression is a shared capability, not a 4th engine.
4. **Strict Component Ownership**: Analyzer detects; Dispatcher routes; Engines own format-specific compression/decompression; Optimization Controller orchestrates trials and policy; Shared Integrity Service owns authoritative hashing/verification; Storage Adapter solely owns cloud credentials and physical S3 I/O.
5. **Catalog vs. Manifest**: SQLite Catalog is authoritative for active representation state; immutable manifests alone never prove activation.
6. **Evidence & Labeling**: Label technical claims as `VF`, `DD`, `INF`, `UNK`, `MR`, or `BLK`. Never fabricate compression ratios, benchmarks, or test passes.
7. **Retry & Blocker Rule**: Follow `INSPECT -> PLAN -> IMPLEMENT -> TEST -> REVIEW -> CORRECT -> VERIFY -> RECORD`. After 3 unsuccessful retries on the same failure without a new diagnosis, stop and mark the task `BLOCKED`.
8. **One Milestone at a Time**: Follow `M0 -> M1 -> ... -> M13` in dependency order. Do not skip prerequisites or weaken acceptance tests.

## Navigation

- Status & active milestone: [docs/status/STATUS.md](docs/status/STATUS.md)
- Permanent constraints: [docs/architecture/constraints.md](docs/architecture/constraints.md)
- Architecture reconciliation: [docs/architecture/overview.md](docs/architecture/overview.md)
- Defects & blockers: [docs/decisions/DEFECTS.md](docs/decisions/DEFECTS.md)
- Milestones: [docs/plan/](docs/plan/)

