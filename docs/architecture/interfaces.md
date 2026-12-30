# IRIS Core Interfaces

Implemented modular boundaries enforced across `internal/` packages:

1. **Analyzer (`internal/detector`)**:
   - `DetectStream(src io.Reader, filenameHint, mimeHint string) (DetectionResult, io.Reader, error)`
   - Outcomes (`AnalysisOutcome`): `SUPPORTED_CANDIDATE`, `UNSUPPORTED`, `AMBIGUOUS`, `MALFORMED`.
2. **Dispatcher (`internal/dispatcher`, implemented in `M6`)**:
   - `Route(DetectionResult) -> DispatchDecision{Path: text|image|video|generic|identity, Engine, Reason}`
   - `ResolveEngine(engineName) -> (contract.Engine, bool)`
3. **Engine (`internal/engines/contract`, `internal/engines/{text,image,video}`, `internal/compression/generic`)**:
   - `Name() string`
   - `Supports(det detector.DetectionResult) bool`
   - `Candidates(ctx, det, origSize, requestedLevel) -> ([]CandidateSpec, error)`
   - `Compress(ctx, spec, r, w, budget) -> (StageOutput, error)`
   - `Decompress(ctx, codecName, r, w, limits) -> error`
4. **Shared Integrity Service (`internal/integrity`)**:
   - `CountingHasher` (single-pass original SHA-256 + exact byte counter)
   - `VerifyCandidate(ctx, store, key, expectedStoredSize, expectedStoredSHA, expectedOrigSize, expectedOrigSHA, decodeFn) -> VerificationEvidence`
5. **Storage Adapter (`internal/storage`)**:
   - `ObjectStore`: `PutStream`, `GetStream`, `GetRange`, `Stat`, `Delete`, `HealthCheck`
6. **Metadata Catalog & Recovery (`internal/catalog`, `internal/recovery`)**:
   - Transactional identity commit, fenced candidate activation, job queue claim/lease/cancel/retry, operation journal, read leases, and crash reconciliation (`M3`–`M5`).

