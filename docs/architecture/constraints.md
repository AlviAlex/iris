# IRIS Constraint Registry

All constraints below are permanent (`DD` — Established Design Decision) and must be enforced across all milestones (`M0`–`M13`).

## 1. Preservation Contract
- `SHA256(original_bytes) == SHA256(reconstructed_bytes)` and `len(original_bytes) == len(reconstructed_bytes)` for every accepted transformation.
- Lossy or pixel-only/frame-only lossless transforms that alter container or compressed bitstreams without exact byte reconstruction are forbidden in the default path.

## 2. Mandatory Three-Engine Boundary
- **Text Engine**: Owns text format validation, text profiles, Zstandard text compression/decompression, and optional text dictionaries.
- **Image Engine**: Owns image format validation, JPEG JBRD (where validated), lossless image wrappers/methods, and exact image byte reconstruction.
- **Video Engine**:
  - **V1**: Bounded container parsing + exhaustive non-overlapping byte-range partitioning + exact splice reconstruction + opaque preservation of unknown regions.
  - **V2**: Raw-video layout validation + lossless pixel/container reconstruction preserving exact plane offsets, strides, padding, and trailing bytes.
- **Generic Binary Capability**: Shared internal capability for non-specialized compressible binaries (`sqlite3`, `elf`, `exe`, `tar`, raw dumps). Not a 4th engine.

## 3. Component Ownership & Security
- **Storage Adapter (`internal/storage`)**: Sole owner of MinIO/S3 credentials, network access, and physical `PUT`/`GET`/`HEAD`/`DELETE`. Processing workers must never receive unrestricted cloud or catalog credentials.
- **Shared Integrity Service (`internal/integrity`)**: Authoritative owner of `OriginalSHA256`, `StoredSHA256`, and `ReconstructedSHA256` verification prior to activation and retrieval return.
- **Optimization Controller (`internal/controller`)**: Shared orchestration only; does not own format codecs or replace engine decompression during retrieval.
- **Decompression Bomb Defense**: Never rely solely on `ZSTD_decompressBound()` or header size fields; enforce absolute output byte counters, streaming limits, and decoder memory/window caps.

## 4. Catalog, Manifests & Lifecycle Invariants
- Original bytes are committed as `identity` (`active`) before any background optimization begins.
- Candidate representations use new immutable physical keys; physical objects are never overwritten in place.
- Activation requires: read-back -> stored hash check -> full inverse pipeline execution -> reconstructed size + SHA-256 verification -> atomic catalog generation/CAS + fencing-token transaction.
- Multi-stage pipelines (`S1 -> S2 -> S3`) must record ordered stage metadata and invert deterministically (`S3^-1 -> S2^-1 -> S1^-1`).
- Retired representations must not be deleted while active read operations depend on them (read leases / reference counts).
- Catalog is authoritative; manifest presence alone never authorizes activation during recovery.

## 5. Strict Prohibitions
1. Do not remove Text, Image, or Video Engine, or reduce any engine to passthrough-only.
2. Do not invent paths, dependencies, test passes, or benchmark numbers (`MR` requires real artifacts).
3. Do not treat file extensions as proof of internal format or claim all PDFs/archives/videos are uncompressible without inspection.
4. Do not introduce unnecessary distributed infrastructure (Kubernetes, Kafka, Redis, microservices) in the single-instance baseline.
5. Do not mark a milestone `COMPLETE` without passing execution evidence.

