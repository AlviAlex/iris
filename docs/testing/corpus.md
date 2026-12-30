# Golden Corpus Specification (`docs/testing/corpus.md`)

- Manifest path: `tests/fixtures/corpus_manifest.json`.
- Every corpus asset must record: `name`, `format`, `sha256`, `size_bytes`, `license`, and `expected_behavior`.
- Every accepted transformation against the corpus must reconstruct **100% byte-for-byte** (`SHA256(original) == SHA256(reconstructed)`).

