# Candidate Acceptance Policy (`docs/optimization/candidate-policy.md`)

1. Candidate must satisfy `SHA256(original_bytes) == SHA256(reconstructed_bytes)` and `len(original) == len(reconstructed)`.
2. Complete stored size accounting includes payload, codec headers, splice maps, sidecars, dictionaries, and manifest overhead.
3. Candidates with `stored_size >= original_size` or failing economic thresholds are rejected and `identity` remains active.
4. Sampling is strictly a preliminary filter and never substitutes for full-file encoding, read-back, and verification.

