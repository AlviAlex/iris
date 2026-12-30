# Image Processing Engine (`docs/engines/image.md`)

- **Current Status (`VF`)**: **COMPLETE (`M8`)** (`internal/engines/image/{image.go,jpeg_inspect.go,jbrd.go}`).
- **Supported Formats**: `jpeg`, `png`, `tiff`, `webp`, `gif`, `avif`.
- **Structural Inspection**: Bounded JPEG marker scanner (`InspectJPEG`) classifies `baseline` (`SOF0`), `progressive` (`SOF2`), 4-component CMYK (`IsCMYKOrYCCK`), `APP1` EXIF, `APP2` ICC profiles, marker ordering anomalies, and truncated streams missing `EOI`. Validations also inspect PNG `IHDR`, TIFF IFD offset, GIF descriptor bounds, and WebP chunks.
- **Candidate Paths**:
  1. JPEG XL JBRD (`jxl-jbrd`, `cjxl --lossless_jpeg=1` / `djxl --reconstruct_jpeg`) gated by `ProbeJBRDBinaries()` (`available=true`, `libjxl v0.13.0` installed and verified end-to-end; Optimization Controller schedules `jxl-jbrd` cleanly even when raw-byte Zstd sampling is below generic thresholds).
  2. Whole-file lossless reversible wrappers (`zstd`, baseline `gzip`) preserving every original EXIF, ICC, chunk, and trailing byte.
  3. `identity` fallback for pre-compressed defaults, unsupported JPEG sub-variants (`ErrUnsupportedVariant`), malformed headers, and larger candidates.
- **Exclusion Rule**: Pixel-identical tools (`OxiPNG`, `Zopfli PNG`, quantization) are explicitly excluded from the default byte-exact path.
- **Benchmarks (`MR`)**: Saved in [docs/benchmarks/results/m8_image_baseline.md](../benchmarks/results/m8_image_baseline.md).

