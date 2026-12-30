# M10 Video Engine V2 Baseline Benchmark (`MR` / `BLK`)

- **Command**: `go test -count=1 -v ./tests/benchmarks -run TestM10MeasuredVideoV2Corpus`
- **Host FFmpeg Status (`DEF-007`)**: `ffmpeg` / `ffprobe` probed via `ProbeFFmpegTools()` -> **`available=false`** (`BLK` for live `FFV1` / `libx265` / `libx264` lossless execution until binaries are installed on host).
- **Verification**: `100%` exact `SHA256(original_bytes) == SHA256(reconstructed_bytes)` across all measured runs.

| Fixture | Variant | Original (B) | Stored (B) | Ratio | Encode Time | Decode Time | SHA-256 |
|---|---|---:|---:|---:|---:|---:|---|
| `y4m_64x64_60f` | `v2-raw-zstd-fast` | 369037 | 4468 | 0.0121 | 3.772ms | 1.633ms | `EXACT` |
| `y4m_64x64_60f` | `v2-raw-zstd-default` | 369037 | 3797 | 0.0103 | 6.009ms | 3.242ms | `EXACT` |
| `y4m_64x64_60f` | `v2-raw-zstd-best` | 369037 | 7618 | 0.0206 | 10.04ms | 2.15ms | `EXACT` |
| `y4m_64x64_60f` | `zstd-whole-stream` | 369037 | 3849 | 0.0104 | 1.514ms | 1.076ms | `EXACT` |
| `y4m_64x64_60f` | `gzip-whole-stream` | 369037 | 14745 | 0.0400 | 2.208ms | 1.099ms | `EXACT` |

*Key Observation (`MR`)*: Separating pixel rows from `FRAME\n` tags via `v2-raw-zstd-default` yielded `3,797` B (`0.0103`), outperforming whole-stream `zstd` (`3,849` B) and `gzip` (`14,745` B), while demonstrating empirically that `best` does not always beat `default` (`7,618` B vs `3,797` B). Live `FFV1`/`x265`/`x264` comparisons remain honestly marked `BLK` (`DEF-007`).

