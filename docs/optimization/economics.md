# Economic Eligibility Model (`docs/optimization/economics.md`)

- **Current Status (`VF`)**: **COMPLETE (`M12`)** (`internal/controller/economics.go`, `EvaluateNetBenefit`).
- **Parameterized Inputs (`EconomicAssumptions`)**: Storage rate (`$/GiB-month`), storage class, retention duration (`days`), expected monthly reads, physical retrieval fee (`$/GiB`), external egress fee (`$/GiB`), request charges (`$/1000`), CPU hour cost, minimum billable object size (bytes), minimum storage duration (`days`), temporary transition duplicate hours, and metadata/sidecar overhead bytes.
- **Architectural Separation**:
  - Physical object-store retrieval applies to stored compressed bytes.
  - External network egress always applies to **reconstructed original bytes** (`ExternalEgressTotalUSD`) and is never falsely counted as compression savings.
- **Rule**: No universal ratio or savings threshold is hardcoded; evaluation requires caller-supplied assumptions and real candidate sizes.

