# Feedback & Retry Policy (`docs/harness/retry-policy.md`)

1. Follow `INSPECT -> PLAN -> IMPLEMENT -> TEST -> REVIEW -> CORRECT -> VERIFY -> RECORD` for every unit of work.
2. Retry the same failure at most **3 times** without a new root-cause diagnosis.
3. After 3 unsuccessful attempts:
   - Stop the affected task and preserve the last working state.
   - Record the failure details and evidence in `docs/decisions/DEFECTS.md` and `docs/status/STATUS.md`.
   - Mark the task/milestone `BLOCKED` and report possible resolutions.
4. Never weaken or skip a failing acceptance test.

