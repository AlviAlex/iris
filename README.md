# IRIS

**Resource-Aware, Format-Aware, Byte-Exact Lossless Object-Storage Optimization Middleware**

IRIS sits between client applications and S3-compatible object storage (MinIO or local disk), ensuring that every stored object is always recoverable **byte-for-byte** (`SHA256(original_bytes) == SHA256(reconstructed_bytes)` and identical byte length).

> **Status**: **`M0–M13 COMPLETE`** — Full 3-engine architecture + Shared Generic Binary Capability + JPEG XL JBRD + PDF stream partitioning + Fluent 2 Web UI ([STATUS.md](docs/status/STATUS.md)).

---

## Non-Negotiable Guarantees

1. **Exact-Byte Preservation**: Every accepted transformation must reconstruct the exact original bytes (`SHA256(original_bytes) == SHA256(reconstructed_bytes)`). Visually identical pixels, decoded video frames, or modified document containers are never substituted.
2. **Original-First Storage**: Every upload streams to an immutable `identity` representation, verifies read-back `SHA-256`, and commits to the SQLite catalog before background optimization begins.
3. **Zero Expansion**: Candidates larger than or equal to the original size (including headers, sidecars, and metadata) or failing verification are rejected safely; the verified `identity` representation remains active.
4. **Strict Component Ownership**: Analyzer inspects; Dispatcher routes; **Text**, **Image**, and **Video** engines + **Shared Generic Binary Capability** compress/decompress without cloud credentials; Optimization Controller orchestrates bounded trials and economic policy; Shared Integrity Service owns final `SHA-256` verification; Storage Adapter solely handles storage I/O.

---

## Prerequisites & What to Install Before Running

### Required (Core Build & Runtime)
1. **Go `1.27+`** — backend server, tests, and CLI tools ([go.mod](go.mod)).
2. **Node.js `20+` & `npm`** — needed to build the React + TypeScript UI into `web/dist/` before running `iris-server`.

### Strongly Recommended (Image & PDF Compression)
3. **`libjxl` (`cjxl` and `djxl`)** — required for **lossless JPEG bitstream reconstruction (`jxl-jbrd`)** and **embedded JPEG compression inside scanned PDFs (`pdf-partition`)**:
   - **Windows (PowerShell)**:
     ```powershell
     winget install --id libjxl.libjxl -e
     ```
   - On startup, IRIS probes `IRIS_CJXL_PATH`/`IRIS_DJXL_PATH`, system `PATH`, and the Windows WinGet `libjxl.libjxl` install directory automatically. Without `cjxl`/`djxl`, JPEGs retain `identity` safely.

### Optional (Video V2 FFmpeg & Cloud Object Storage)
4. **`ffmpeg` and `ffprobe`** — optional; enables Video V2 lossless `FFV1` / `x265` raw-video comparisons alongside built-in `v2-raw-zstd`:
   ```powershell
   winget install --id Gyan.FFmpeg -e
   ```
   IRIS auto-discovers `IRIS_FFMPEG_PATH`/`IRIS_FFPROBE_PATH`, system `PATH`, and WinGet install paths automatically.
5. **Docker & Docker Compose** — optional; needed only if running IRIS against live **MinIO (S3)** via [deployments/docker-compose.yml](deployments/docker-compose.yml). Default mode runs locally on `./data/objects` with zero external services.

---

## Supported Formats & Behavior

| Category | Engine / Path | Behavior |
|---|---|---|
| **Text** (`TXT`, `JSON`, `CSV`, `XML`, `LOG`) | Text Engine | Byte-exact Zstandard (adaptive levels + auto-trained immutable dictionary provenance) and Gzip baseline without altering whitespace, CRLF, or key order. |
| **Images** (`JPEG`, `TIFF`, `PNG`, `WebP`, `GIF`, `AVIF`) | Image Engine | `JPEG` uses `jxl-jbrd` (`cjxl --lossless_jpeg=1` / `djxl --reconstruct_jpeg`) preserving EXIF/ICC; `TIFF` & compressible images use lossless `zstd`/`gzip` wrappers (`3.0%` sample floor); tightly packed photos stay `identity`. |
| **Video** (`MP4`, `MOV`, `AVI`, `MKV`, `Y4M`) | Video Engine | **V1**: bounded MP4/AVI container byte-range partitioning (`v1-partition`, `mdat`/`movi` preserved opaque). **V2**: `Y4M` & trusted raw layouts (`v2-raw-zstd`, plus `FFV1`/`x265` when `ffmpeg` is installed). Standard H.264/HEVC payloads are never lossily transcoded. |
| **PDF Documents & Store ZIPs** (`PDF`, uncompressed-entry `ZIP`) | Generic Binary Capability | Scanned PDFs with `/DCTDecode` JPEGs use `pdf-partition` (`jxl-jbrd` + `zstd`); Store-entry ZIPs use `zip-partition` (`zstd` on uncompressed entries); text/report PDFs race `zstd`/`brotli`/`gzip`; `/Encrypt` PDFs & compressed archives stay `identity`. |
| **Binaries** (`SQLite`, `ELF`, `EXE`, `TAR`, raw binary) | Generic Binary Capability | Lossless `zstd` / `brotli` / `gzip` when 5-region sample pre-screening justifies it; identical uploads (`OriginalSHA256` + size) reuse verified physical blobs via content-addressed deduplication. |
| **Already-Compressed Archives / Audio / OOXML** (`7Z`, `RAR`, `GZIP`, `MP3`, `FLAC`, `DOCX`, `XLSX`, `PPTX`) | Identity | Safely retained as original `identity`. |

---

## Repository Layout

```text
IRIS/
├── AGENTS.md                       # Engineering harness & architectural guardrails
├── cmd/iris-server/                # HTTP API, persistent local HMAC key, background GC loop & CLI flags
├── internal/
│   ├── api/                        # REST API (`/objects`, `/jobs`, `/system/{journal,gc}`, `/dictionaries/train`, UI)
│   ├── catalog/                    # SQLite WAL catalog, CAS activation, journal, leases, dedup lookups, backups
│   ├── compression/
│   │   ├── registry/               # Interchangeable Codec contract & Limits
│   │   ├── brotli/                 # Pure-Go Brotli lossless codec with bounded decode limits
│   │   ├── generic/                # Shared Generic Binary Capability + pdf-partition + zip-partition
│   │   ├── gzip/                   # Gzip baseline codec
│   │   └── zstd/                   # klauspost/compress Zstd codec & dictionary builder
│   ├── config/                     # Environment & CLI flag configuration
│   ├── controller/                 # 5-region sample estimator, adaptive levels, economics & outcome policy
│   ├── detector/                   # Bounded magic-byte Format Analyzer (4 explicit outcomes)
│   ├── dispatcher/                 # Strict routing to Text, Image, Video, Generic, or Identity
│   ├── engines/
│   │   ├── contract/               # Engine interface & ErrUnsupportedVariant
│   │   ├── text/                   # Text Engine (profiles & dictionary validation)
│   │   ├── image/                  # Image Engine (JPEG marker scanner, JBRD wrapper, lossless wrappers)
│   │   └── video/                  # Video Engine (V1 MP4/AVI splice maps & V2 raw video / FFmpeg adapters)
│   ├── gateway/                    # Original-first ingest, dedup, auto dict trainer, verified retrieval & export
│   ├── integrity/                  # Authoritative Shared Integrity Service (SHA-256 & byte-count)
│   ├── manifest/                   # Ordered multi-stage PipelineStage & HMAC-SHA256 signing
│   ├── recovery/                   # Crash reconciliation, safe refcounted GC, & lossless export verification
│   ├── scheduler/                  # Memory/concurrency-bounded job queue, leases, fencing tokens
│   └── storage/                    # Isolated ObjectStore (LocalStore & MinIO S3 adapter)
├── web/                            # React 19 + TypeScript + Vite Fluent 2 UI (Home, Files, Batch Compressor, Analytics + Journal)
├── deployments/                    # Multi-stage Dockerfile & docker-compose.yml (MinIO + iris-server)
├── scripts/verify.ps1              # Full Go vet, unit/harness/integration/fuzz/bench + UI build gate
├── tests/                          # harness/, integration/, benchmarks/, fuzz/, fixtures/
└── docs/                           # Architecture, plans (M00–M13), defects, benchmarks, runbooks
```

---

## Quick Start (Windows / PowerShell)

### 1. Build Frontend & Backend and Run Server
```powershell
cd web
npm install
npm run build
cd ..

go build -o bin/iris-server.exe ./cmd/iris-server
.\bin\iris-server.exe
```

Open **`http://localhost:8080`** in your browser (`Home`, `Files`, `Compressor`, and `Analytics`).

Data is stored locally by default in `./data/objects` with the SQLite catalog at `./data/iris.db`.

### 2. Optional Frontend Dev Mode (Hot Reload)
Run the Go backend in Terminal 1 and Vite dev server (`:5173`, proxying `/api` and `/healthz` to `:8080`) in Terminal 2:
```powershell
# Terminal 1
.\bin\iris-server.exe

# Terminal 2
cd web
npm run dev
```

### 3. Run with MinIO via Docker Compose
```powershell
docker compose -f deployments/docker-compose.yml up --build
```
- **IRIS UI & API**: `http://localhost:8080`
- **MinIO Console**: `http://localhost:9001` (`minioadmin` / `minioadmin`)

---

## Configuration & Maintenance CLI

### Key Environment Variables (`internal/config/config.go`)
| Variable | Default | Purpose |
|---|---|---|
| `IRIS_LISTEN_ADDR` | `:8080` | HTTP server listen address (`-listen`) |
| `IRIS_STORAGE_BACKEND` | `local` | `local` or `minio` (`-storage`) |
| `IRIS_LOCAL_STORE_DIR` | `./data/objects` | Local physical object directory (`-local-dir`) |
| `IRIS_SQLITE_PATH` | `./data/iris.db` | SQLite catalog DB path (`-sqlite`) |
| `IRIS_WEB_DIST_DIR` | `./web/dist` | Built frontend directory (`-web-dir`) |
| `IRIS_MANIFEST_HMAC_KEY` | `""` | Optional HMAC-SHA256 signing key (auto-persisted to `./data/manifest.key` in local mode when empty) |
| `IRIS_CJXL_PATH` / `IRIS_DJXL_PATH` | auto-probed | Explicit paths to `cjxl` / `djxl` binaries |
| `IRIS_FFMPEG_PATH` / `IRIS_FFPROBE_PATH` | auto-probed | Explicit paths to `ffmpeg` / `ffprobe` binaries |

### Maintenance Commands (Run & Exit)
```powershell
.\bin\iris-server.exe -reconcile                    # Crash reconciliation + safe read-lease GC
.\bin\iris-server.exe -backup-catalog ./backup.db   # Verified SQLite catalog backup
.\bin\iris-server.exe -export-dir ./export_bundle   # Export all active objects as raw verified originals
.\bin\iris-server.exe -verify-export ./export_bundle # Verify SHA-256 parity of an export bundle
```

---

## Verification & Testing

- **Full verification suite** (`go vet`, all uncached Go unit/harness/integration/fuzz/benchmark tests, and `web` TypeScript/Vite build):
  ```powershell
  powershell -ExecutionPolicy Bypass -File scripts/verify.ps1
  ```
- **Live JPEG XL JBRD & PDF JPEG-partition tests** (requires `cjxl`/`djxl`):
  ```powershell
  go test -tags=jbrd -count=1 -v ./tests/integration -run "TestM8LiveJBRDEndToEnd|TestPDFPartitionWithEmbeddedJPEGEndToEnd"
  ```
- **Live MinIO S3 parity test** (requires running MinIO):
  ```powershell
  go test -tags=minio -v ./tests/integration/...
  ```
