# IRIS Representation Lifecycle

## 1. Original-First Upload
1. Receive client upload (`POST /api/v1/objects`) with enforced `MaxUploadBytes`.
2. Compute `OriginalSHA256` and exact byte count while streaming unmodified bytes to `objects/<obj>/<rep>/identity.bin`.
3. Persist immutable identity manifest and atomically commit `logical_objects` + active `identity` representation in SQLite.
4. Enqueue asynchronous optimization job and return upload success.

## 2. Candidate Optimization & Fenced Activation
1. Worker claims job atomically (receives `lease_expiry` and incremented `fencing_token`, records `expected_object_generation`).
2. Controller evaluates bounded samples and resource limits; selects engine/candidate or skips (`passthrough`).
3. Engine produces candidate under a **new** immutable physical key (`objects/<obj>/<cand_rep>/<codec>.bin`).
4. Shared Integrity Service reads candidate back from `ObjectStore`, verifies `StoredSHA256`, executes the complete inverse pipeline within decoder/output limits, and verifies `reconstructed_size == original_size` and `ReconstructedSHA256 == OriginalSHA256`.
5. Candidate total size (payload + headers + splice maps + sidecars + manifest overhead) must satisfy acceptance policy vs. `identity`.
6. Catalog activates candidate only if `fencing_token` and `expected_object_generation` still match; prior representation moves to `superseded`/`retired`.

## 3. Safe Retrieval & Retirement GC
1. Retrieval resolves `active_representation_id` in SQLite (acquires read lease once `M5` lands).
2. Fetches physical object (and verified sidecars if any), checks stored hash, runs inverse pipeline, verifies `OriginalSHA256` + length, and returns exact original bytes.
3. Retired physical objects remain retained for the recovery window and are never deleted while any active read lease depends on them.

