# Export & Zero-Lock-In Exit Runbook (`docs/runbooks/export.md`)

1. **Online Logical Retrieval**: Any active object can be retrieved as verified raw original bytes via `GET /api/v1/objects/{id}` (`Gateway.OpenDownload`), checked against `OriginalSHA256` before EOF.
2. **Offline Bulk Original-Byte Export**:
   ```powershell
   .\bin\iris-server.exe -sqlite .\data\iris.db -local-dir .\data\objects -export-dir .\export-bundle
   ```
   This iterates every active object, runs the complete inverse stage pipeline (`S_n^-1 -> ... -> S_1^-1`), verifies exact `OriginalSize` and `OriginalSHA256`, sanitizes logical keys cleanly under `.\export-bundle\files\`, and writes `.\export-bundle\export_manifest.json`.
3. **Independent Verification**:
   ```powershell
   .\bin\iris-server.exe -verify-export .\export-bundle
   ```
   Exits `0` only if every file in `export_manifest.json` exists inside the bundle root, matches exact byte count, and matches `original_sha256`.
