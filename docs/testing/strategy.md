# Testing Strategy (`docs/testing/strategy.md`)

- **Harness Guardrails**: `tests/harness/` verifies documentation continuity, secret hygiene, and golden-corpus manifest integrity.
- **Unit Tests**: Per-package tests inside `internal/*/*_test.go`.
- **Integration Tests**: End-to-end HTTP + Gateway + SQLite + Storage round-trip tests in `tests/integration/`.
- **Planned Expansion (`M3`–`M12`)**: Property-based partition tests (`M9`), parser fuzz tests (`M9`/`M12`), failure-injection & crash-recovery tests (`M5`/`M12`), decompression-bomb & resource-exhaustion tests (`M12`).

