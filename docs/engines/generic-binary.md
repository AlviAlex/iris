# Shared Generic Binary Capability (`docs/engines/generic-binary.md`)

- **Role**: Shared internal compression capability (explicitly NOT a 4th specialized engine; `internal/compression/generic/generic.go`).
- **Current Status (`VF`)**: **COMPLETE (`M6` + `M11` + PDF Compression)** — isolated behind `contract.Engine`, exposing `pdf-partition` (for PDF documents with `/DCTDecode` JPEG streams via JBRD + Zstd), `zstd`, and `gzip` baseline candidates cleanly.
- **Targets**: Non-specialized compressible binary formats (`sqlite3`, `elf`, `exe`, POSIX `ustar` `tar`, raw dumps) and non-encrypted `pdf` documents when sample pre-screening or JBRD stream partitioning yields verified net savings.
- **Safety Gates**: `OOXML` (`docx`/`xlsx`/`pptx`), compressed archives (`zip`/`7z`/`rar`/`gzip`/`zstd`/`xz`), compressed audio (`mp3`/`flac`), and encrypted `/Encrypt` `pdf` documents remain `OutcomeUnsupported` -> `identity`.
- **Rules**: Must never silently take over formats owned by Text, Image, or Video engines.

