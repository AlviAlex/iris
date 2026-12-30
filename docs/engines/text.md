# Text Processing Engine (`docs/engines/text.md`)

- **Current Status (`VF`)**: **COMPLETE (`M7`)** (`internal/engines/text/{text.go,profiles.go}`, `internal/compression/zstd/zstd.go`, `internal/compression/gzip/gzip.go`).
- **Supported Formats**: `txt`, `json`, `csv`, `xml`, `log` (validated via UTF-8 & structural inspection, never extension alone).
- **Methods**:
  - Primary: Streaming Zstandard (`klauspost/compress-v1.19.2`) across levels `fast`, `default`, `better`, `best` with frame CRC, optional immutable format-scoped dictionaries (`DictionaryDep`), and bounded decoder limits.
  - Baseline comparison: Streaming Gzip (`stdlib-compress/gzip-go1`).
- **Byte-Exact Rules**: Never parses/reserializes JSON, never normalizes whitespace, never changes CRLF/LF, BOM, or trailing newlines.
- **Dictionary Provenance (`M7`)**: Registered immutable dictionaries are stored in ObjectStore, verified read-back via `internal/integrity`, protected by SQLite `BEFORE UPDATE`/`BEFORE DELETE` immutability triggers (`dictionaries`), recorded in signed `PipelineStage.DictionaryDeps`, and SHA-256 verified on every retrieval.
- **Benchmarks (`MR`)**: Saved in [docs/benchmarks/results/m7_text_baseline.md](../benchmarks/results/m7_text_baseline.md).

