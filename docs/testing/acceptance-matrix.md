# Milestone Acceptance Matrix (`docs/testing/acceptance-matrix.md`)

| Milestone | Core Verification Gate | Current Status |
|---|---|---|
| `M0` | Reconnaissance, baseline test pass, constraint registry | `COMPLETE` |
| `M1` | Harness docs, stale spec removed, `tests/harness` + `scripts/verify.ps1` pass | `COMPLETE` |
| `M2` | Identity read-back verification, rollback cleanup, `integrity.Service`, `scripts/verify.ps1` pass | `COMPLETE` |
| `M3` | Composite FK, generation CAS, triggers, multi-stage HMAC manifests, backup/restore | `COMPLETE` |
| `M4` | Logical API (`POST/PUT/GET/HEAD/LIST/DELETE`), `416` transformed Range boundary, UI Delete | `COMPLETE` |
| `M5` | Operation Journal, read leases / refcounts, safe retirement GC, crash recovery | `COMPLETE` |
| `M6` | Engine interfaces (`text`, `image`, `video`), 4-outcome Analyzer, Dispatcher, shared generic binary capability | `COMPLETE` |
| `M7` | Text Engine (strict profiles, Zstd dictionary provenance, text benchmarks) | `COMPLETE` |
| `M8` | Image Engine (deep variant/marker checks, JBRD adapter Probe, lossless wrappers) | `COMPLETE` |
| `M9` | Video Engine V1 (bounded MP4/AVI parsers, exhaustive splice maps, V1 fuzzing) | `COMPLETE` |
| `M10` | Video Engine V2 (raw-video layout model & lossless codec comparison) | `COMPLETE` |
| `M11` | Optimization Controller (multi-candidate bounded trials, structured outcomes, TAR/binary gates) | `COMPLETE` |
| `M12` | Economic eligibility & hardening (cost model, real dashboard metrics, credential isolation audit, stress tests) | `COMPLETE` |
| `M13` | Export, migration, recovery runbooks, and release acceptance | `COMPLETE` |
