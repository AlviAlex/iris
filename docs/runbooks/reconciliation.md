# Crash Reconciliation Runbook (`docs/runbooks/reconciliation.md`)

1. **Non-Negotiable Rule**: Reconciliation (`internal/recovery/recovery.go`) **NEVER** activates a representation from stray manifests, highest IDs, highest generations, or newest timestamps alone. Every active representation requires committed `operation_journal` evidence (`UPLOAD_COMMIT` or `CANDIDATE_ACTIVATE`).
2. **Executing Maintenance Reconciliation & Safe Lease-Aware GC**:
   ```powershell
   .\bin\iris-server.exe -sqlite .\data\iris.db -local-dir .\data\objects -reconcile
   ```
   - Reclaims expired optimization job leases (`ReclaimExpiredJobLeases`).
   - Purges expired reader leases (`PurgeExpiredReadLeases`).
   - Quarantines objects whose active representation lacks a reachable physical object or committed journal record (`QUARANTINE` journal entry).
   - Deletes eligible unleased keys from `pending_deletions` idempotently.
3. **Handling Quarantined Objects**: Inspect `operation_journal` (`LIST` or SQLite query) and restore the last verified `identity` representation or backup snapshot (`docs/runbooks/recovery.md`).
