# Permissions & Least-Privilege Policy (`docs/harness/permissions.md`)

## Permitted Without Additional Approval
- Repository inspection, editing approved project files, local unit/integration/harness tests, local benchmarks on approved datasets, static analysis, and documentation updates.

## Requires Explicit Human Approval
- Production deployment, production data or database changes, bucket policy changes, credential rotation, destructive infrastructure operations, expensive cloud benchmarks, and changes outside the repository.
- Never place real credentials in source code, logs, prompts, or generated docs.

