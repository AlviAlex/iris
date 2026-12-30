# Schema & Data Migration Runbook (`docs/runbooks/migration.md`)

1. **Deterministic Startup Schema Migration**: `catalog.Open(sqlitePath)` configures `WAL`, `busy_timeout = 5000ms`, and `foreign_keys = ON`, then applies idempotent tables (`logical_objects`, `representations`, `optimization_jobs`, `operation_journal`, `read_leases`, `pending_deletions`, `dictionaries`), composite FKs, and immutability/state-transition triggers (`internal/catalog/sqlite.go`).
2. **Backup-Before-Upgrade Procedure**:
   - Drain active jobs / stop writer traffic (`SIGTERM`).
   - Capture verified SQLite snapshot:
     `.\bin\iris-server.exe -sqlite .\data\iris.db -backup-catalog .\backups\pre-upgrade.db`
   - Run verification suite (`powershell -ExecutionPolicy Bypass -File scripts/verify.ps1`).
   - Start new binary and run `.\bin\iris-server.exe -reconcile` to confirm `quarantined_objects` is empty.
3. **Rollback**: Stop binary, restore pre-upgrade snapshot, verify via `-verify-export` or `GET /healthz`.
