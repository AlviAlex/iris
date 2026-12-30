# M7 Text Engine Baseline Benchmark (`MR`)

- **Command**: `go test -count=1 -v ./tests/benchmarks/... ./tests/fuzz/...`
- **Codecs**: `zstd` (`klauspost/compress-v1.19.2`) vs baseline `gzip` (`stdlib-compress/gzip-go1`)
- **Verification**: `100%` exact `SHA256(original_bytes) == SHA256(reconstructed_bytes)` across all runs.

| Fixture | Variant | Original (B) | Stored (B) | Ratio | Encode Time | Decode Time | SHA-256 |
|---|---|---:|---:|---:|---:|---:|---|
| `small_json_1k` | `zstd-fast` | 1210 | 122 | 0.1008 | 518µs | 0s | `EXACT` |
| `small_json_1k` | `zstd-default` | 1210 | 122 | 0.1008 | 0s | 0s | `EXACT` |
| `small_json_1k` | `zstd-best` | 1210 | 120 | 0.0992 | 4.452ms | 570µs | `EXACT` |
| `small_json_1k` | `zstd-dict` (JSON-trained) | 1210 | 32 | 0.0264 | 1.62ms | 0s | `EXACT` |
| `small_json_1k` | `gzip-default` | 1210 | 138 | 0.1140 | 591µs | 0s | `EXACT` |
| `log_100k` | `zstd-fast` | 96000 | 133 | 0.0014 | 548µs | 798µs | `EXACT` |
| `log_100k` | `zstd-default` | 96000 | 123 | 0.0013 | 0s | 0s | `EXACT` |
| `log_100k` | `zstd-best` | 96000 | 123 | 0.0013 | 3.628ms | 0s | `EXACT` |
| `log_100k` | `zstd-dict` | 96000 | 115 | 0.0012 | 3.035ms | 0s | `EXACT` |
| `log_100k` | `gzip-default` | 96000 | 480 | 0.0050 | 822µs | 0s | `EXACT` |
| `csv_64k` | `zstd-fast` | 63648 | 108 | 0.0017 | 0s | 1.091ms | `EXACT` |
| `csv_64k` | `zstd-default` | 63648 | 108 | 0.0017 | 535µs | 0s | `EXACT` |
| `csv_64k` | `zstd-best` | 63648 | 108 | 0.0017 | 8.868ms | 0s | `EXACT` |
| `csv_64k` | `zstd-dict` | 63648 | 104 | 0.0016 | 1.591ms | 0s | `EXACT` |
| `csv_64k` | `gzip-default` | 63648 | 313 | 0.0049 | 520µs | 0s | `EXACT` |
| `xml_48k` | `zstd-fast` | 47289 | 111 | 0.0023 | 0s | 0s | `EXACT` |
| `xml_48k` | `zstd-default` | 47289 | 111 | 0.0023 | 541µs | 532µs | `EXACT` |
| `xml_48k` | `zstd-best` | 47289 | 110 | 0.0023 | 7.381ms | 544µs | `EXACT` |
| `xml_48k` | `zstd-dict` (JSON-trained) | 47289 | 113 | 0.0024 | 3.249ms | 550µs | `EXACT` |
| `xml_48k` | `gzip-default` | 47289 | 265 | 0.0056 | 0s | 0s | `EXACT` |

*Key Observation (`MR`)*: For repetitive small JSON (`1,210` B), a format-matched Zstd dictionary reduces payload size from `120` B (`zstd-best`) down to `32` B (73% additional savings), whereas applying an unrelated JSON dictionary to `xml_48k` slightly worsens stored size (`113` B vs `110` B). Dictionaries must therefore be format-scoped and shared across enough objects to amortize the stored dictionary size.

