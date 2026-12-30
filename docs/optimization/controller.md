# Optimization Controller (`docs/optimization/controller.md`)

- **Current Status (`VF`)**: **M11 COMPLETE** (`internal/controller/{controller,policy,sampler,monitor}.go`) + bounded scheduler (`internal/scheduler/scheduler.go`).
- **Responsibilities**: Bounded 3-region sample pre-screening (estimate only, never proof), adaptive Zstd level & bounded `MaxTrials` selection (`3` under low pressure, `2` under moderate, `1` under high pressure or queue > 10), global memory/worker budget enforcement, complete size accounting (`EvaluateCandidateSize` including sidecar overhead), and multi-candidate selection (`Gateway.selectBestVerifiedCandidate`).
- **Structured Outcomes**: `ACCEPT_CANDIDATE`, `IDENTITY_BETTER`, `UNSUPPORTED`, `UNSAFE`, `EXPANSION`, `ECONOMICALLY_UNATTRACTIVE`, `RESOURCE_LIMIT_EXCEEDED`.
- **Planned (`M12`)**: Parameterized cloud storage/egress/retrieval/CPU economic cost evaluator.

