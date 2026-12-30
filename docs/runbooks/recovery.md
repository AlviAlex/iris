# Recovery & Backup Runbook (`docs/runbooks/recovery.md`)

1. **Online Catalog Snapshot (WAL-Safe)**:
   ```powershell
   .\bin\iris-server.exe -sqlite .\data\iris.db -local-dir .\data\objects -backup-catalog .\backups\iris-backup.db
   ```
   Creates an atomic `VACUUM INTO` / consistent snapshot verified by `catalog.RestoreFromBackup` (`internal/catalog/sqlite.go`).
2. **Candidate Failure Fallback**: Original bytes are always committed first as `identity`. Any candidate failing encode, size gate (`EvaluateCandidateSize`), read-back hash, or reconstruction SHA-256 leaves `identity` `active` and untouched.
3. **Concurrent Read Lease Safety**: Downloads hold explicit rows in `read_leases`. Physical objects queued for deletion or replacement while a download is active are deferred into `pending_deletions` until the reader finishes or the lease TTL expires.
4. **Restoring from Backup**: Stop `iris-server`, run `catalog.RestoreFromBackup` (or replace DB + WAL/SHM after verification), then run `.\bin\iris-server.exe -reconcile`.
