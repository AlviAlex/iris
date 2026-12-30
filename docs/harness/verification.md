# Verification Standard (`docs/harness/verification.md`)

- Every technical claim uses explicit epistemic labels: `VF` (verified fact), `DD` (design decision), `INF` (inference), `UNK` (unknown), `MR` (measured result), `BLK` (blocker).
- A milestone is `COMPLETE` only when all tasks pass, uncached tests (`go test -count=1 ./...`) run after final edits with 0 skipped/weakened acceptance tests, `go vet ./...` succeeds, and evidence is recorded in `STATUS.md` and `docs/plan/M*.md`.

