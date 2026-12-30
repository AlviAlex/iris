# Video Processing Engine (`docs/engines/video.md`)

- **Current Status (`VF`)**: **Path V1 COMPLETE (`M9`) + Path V2 COMPLETE (`M10`)** (`FFV1`/`x265`/`x264` live binary comparisons honestly `BLK` until `ffmpeg`/`ffprobe` installed per `DEF-007`).
- **Path V1 — Reversible Byte-Range Partitioning (`M9`)**:
  - Narrow whitelisted top-level container scanners (`internal/engines/video/{parser_isobmff.go,parser_avi.go}`) for `mp4`/`mov` and `avi` (`RIFF....AVI `) with bounded element caps (`1024`/`4096`) and overflow-safe 64-bit box size checks.
  - Self-framed `IRISV1SP` splice map (`internal/engines/video/v1_partition.go`) covering every byte `[0..origSize)` with zero gaps, overlaps, or nested parent/child duplicates (`ValidatePartition`), keeping `mdat` / `LIST:movi` / unknown boxes opaque (`none`) and compressing `moov`/`udta`/`meta`/`free`/`skip`/`LIST:hdrl`/`idx1`/`JUNK` via Zstd.
  - Decoder reads compressed regions strictly by `StoredLength` (`O(1)` streaming decode) and verifies per-region `StoredSHA256`, `OriginalSHA256`, `OriginalLength`, and full-object `OriginalSHA256`.
- **Path V2 — Raw-Video Reversible Transformation (`M10`)**:
  - Trusted explicit `RawVideoLayout` (`internal/engines/video/v2_raw.go`) preserving dimensions, pixel format, chroma, bit depth, interlacing, file headers, per-plane strides, dirty non-zero row padding, inter-plane gaps, and trailing bytes (`IRISV2RW` envelope + `ValidateRawLayout`).
  - Self-describing `YUV4MPEG2` (`y4m`) streams route automatically to `v2-raw-zstd`; headerless `.yuv` streams without trusted layout are classified `AMBIGUOUS` (`identity`) rather than guessed.
  - External lossless codecs (`v2-raw-ffv1`, `v2-raw-x265-lossless`, `v2-raw-x264-lossless` in `internal/engines/video/v2_ffmpeg.go`) gated behind `ProbeFFmpegTools()`; benchmarks recorded in [docs/benchmarks/results/m10_video_v2_baseline.md](../benchmarks/results/m10_video_v2_baseline.md).

