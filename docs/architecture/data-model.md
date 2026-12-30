# IRIS Canonical Data Model

## 1. Authoritative Catalog Entities (SQLite WAL)

- **`logical_objects`**: `id`, `logical_key` (UNIQUE), `original_filename`, `content_type`, `detected_format`, `detected_category`, `generation` (monotonic integer, target `M3`), `active_representation_id`, `created_at`, `updated_at`.
- **`representations`**: `id`, `logical_object_id`, `engine`, `codec`, `codec_version`, `encoder_params_json`, `original_size`, `stored_size`, `original_sha256`, `stored_sha256`, `reconstructed_sha256`, `state` (`pending`, `verifying`, `active`, `superseded`/`retired`, `failed`), `physical_object_key`, `manifest_key`, `created_at`.
- **`optimization_jobs`**: `id`, `logical_object_id`, `state`, `priority`, `requested_level`, `attempt_count`, `max_attempts`, `lease_owner`, `lease_expiry`, `expected_object_generation`, `fencing_token`, `decision_json`, `error_details`, `next_run_at`, `created_at`, `updated_at`.
- **`operation_journal`** *(planned `M3`/`M5`)*: Durable append-only log of upload commits, candidate activations, retirements, and deletions for crash reconciliation.
- **`read_leases`** *(planned `M3`/`M5`)*: Short-lived read/refcount leases preventing premature deletion of retired physical objects during active downloads.
- **`dictionaries`** & **`benchmarks`** *(planned `M7`/`M12`)*: Immutable Zstd dictionary hashes/locations and raw measured benchmark artifacts.

## 2. Database Integrity Invariants

1. A representation belongs to exactly one `logical_object`.
2. At most one representation per `logical_object` may be `active`.
3. `logical_objects.active_representation_id` must reference a representation belonging to the same `logical_object` in `active` state (enforced via composite foreign keys + transactional updates in `M3`).
4. Physical object keys are immutable; new candidates always allocate new keys.

## 3. Immutable Multi-Stage Manifest (`M3` Target)

Each manifest records the ordered forward pipeline (`S1 -> S2 -> ... -> Sn`) so retrieval executes exact deterministic inversion (`Sn^-1 -> ... -> S1^-1`):
- `stage_id`, `engine`, `transformation_id`, `codec_id`, `codec_version`, `encoder_settings`
- `input_format`, `output_format`, `input_size`, `output_size`
- `decoder_requirements`, `side_info_refs` (key + SHA-256), `dictionary_deps`

