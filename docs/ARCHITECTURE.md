# IRIS Architecture Index

The canonical IRIS architecture documentation has been consolidated into [docs/architecture/](architecture/):

- [overview.md](architecture/overview.md) — M0 baseline reconciliation and system mapping
- [constraints.md](architecture/constraints.md) — Permanent non-negotiable invariants and prohibitions
- [component-ownership.md](architecture/component-ownership.md) — Strict component boundaries and dependency flow
- [data-model.md](architecture/data-model.md) — Logical objects, representations, multi-stage manifests, and journal schema
- [interfaces.md](architecture/interfaces.md) — Core Go contracts across Analyzer, Dispatcher, Engines, Integrity, Storage, and Catalog
- [representation-lifecycle.md](architecture/representation-lifecycle.md) — Original-first upload, verified activation, safe retrieval, and retired-object GC
