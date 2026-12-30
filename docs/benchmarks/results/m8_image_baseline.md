# M8 Image Engine Baseline Benchmark (`MR`)

- **Command**: `go test -count=1 -v ./tests/benchmarks -run TestM8MeasuredImageCorpus`
- **Host JBRD Status**: `cjxl` / `djxl` (`libjxl v0.13.0`) probed via `ProbeJBRDBinaries()` -> **`available=true`**
- **Verification**: `100%` exact `SHA256(original_bytes) == SHA256(reconstructed_bytes)` across all measured runs.

| Fixture | Variant | Original (B) | Stored (B) | Ratio | Smaller | Encode Time | Decode Time | SHA-256 |
|---|---|---:|---:|---:|---|---:|---:|---|
| `tiff_uncompressed_32k` | `zstd-default` | 32776 | 35 | 0.0011 | `true` | 523µs | 0s | `EXACT` |
| `tiff_uncompressed_32k` | `zstd-best` | 32776 | 35 | 0.0011 | `true` | 1.072ms | 0s | `EXACT` |
| `tiff_uncompressed_32k` | `gzip-default` | 32776 | 80 | 0.0024 | `true` | 0s | 0s | `EXACT` |
| `png_encoded` (128x128 gradient) | `zstd-default` | 306 | 129 | 0.4216 | `true` | 1.612ms | 0s | `EXACT` |
| `png_encoded` (128x128 gradient) | `zstd-best` | 306 | 126 | 0.4118 | `true` | 6.548ms | 0s | `EXACT` |
| `png_encoded` (128x128 gradient) | `gzip-default` | 306 | 127 | 0.4150 | `true` | 0s | 540µs | `EXACT` |
| `jpeg_baseline_q90` (128x128 gradient) | `zstd-default` | 2102 | 1153 | 0.5485 | `true` | 517µs | 0s | `EXACT` |
| `jpeg_baseline_q90` (128x128 gradient) | `zstd-best` | 2102 | 1088 | 0.5176 | `true` | 3.787ms | 0s | `EXACT` |
| `jpeg_baseline_q90` (128x128 gradient) | `gzip-default` | 2102 | 1120 | 0.5328 | `true` | 0s | 0s | `EXACT` |
| `jpeg_baseline_q90` (128x128 gradient) | `jxl-jbrd` | 2102 | 1122 | 0.5338 | `true` | 37.21ms | 34.794ms | `EXACT` |
| `jpeg_photo_512x512` (512x512 RGB q90) | `jxl-jbrd` | 62499 | 28020 | 0.4483 | `true` | 40.591ms | 36.274ms | `EXACT` |

*Scope Note (`INF`)*: `jxl-jbrd` preserves exact JPEG bitstreams and markers via `cjxl --lossless_jpeg=1` / `djxl --reconstruct_jpeg` (`TestM8LiveJBRDEndToEnd` also verified 62,889 B -> 28,066 B with EXIF APP1 preserved). Natural PNG/WebP/AVIF files retain `identity` under default pre-compressed policy unless explicitly beneficial.

