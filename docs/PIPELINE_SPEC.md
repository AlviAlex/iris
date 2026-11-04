# IRIS Pipeline Technical Specification

## Specification: Storage Chunking on Compressed Representations

### 1. Ingestion Stages

#### 01. File Upload
- **Input**: `io.Reader` (File descriptor, HTTP stream, multipart body)
- **Memory Guarantee**: $O(B)$ where $B$ is the bounded ring buffer size (default 2 MiB).
- **Concurrency**: Producer-consumer goroutines with channel synchronization.

#### 02. File Scanner
- **Buffer Peek**: 4096 bytes without stream consumption (`bufio.Reader.Peek`).
- **Detected Signatures**:
  - `DKIF`: IVF AV1 Video Container
  - `ftypavif` / `ftypavis`: AVIF Image
  - `ftypmp4` / `ftypisom`: MP4 Video Container
  - `\x1A\x45\xDF\xA3`: EBML WebM / Matroska
  - `\x89PNG\r\n\x1a\n`: PNG Raster
  - `\xFF\xD8\xFF`: JPEG Image
  - `RIFF....WEBP`: WebP Image
  - `{` or `[`: JSON Structured Data
  - Multi-line matching comma frequency: CSV Tabular Data
  - `SQLite format 3\0`: SQLite Database
  - Fallback: Generic Binary

#### 03. Compression Router
- Maps detected MIME/Format to target codec:
  - Video $\to$ `AV1`
  - Image $\to$ `AVIF`
  - Structured/Tabular/Binary $\to$ `OPENZL`
- Configures codec options:
  - `TargetChunkSize`: Default 262,144 bytes (256 KiB)
  - `Level`: 1–9 (OpenZL)
  - `Quality`: 1–100 (AVIF / AV1)
  - `GOPSize`: Keyframe interval (AV1)

#### 04. Compression Engine
- Progressive streaming encoding:
  - Emits compressed blocks directly to `BoundedBuffer`.
  - When buffer is full, blocks producer until chunker consumes.
  - Backpressure preserves bounded heap memory.

#### 05. Storage Chunker
- **Generic Bounded Chunker**:
  - Slices stream every $N$ bytes into `Chunk`.
- **Media-Boundary-Aware Chunker (AV1 Video)**:
  - Inspects IVF frame headers and OBU headers.
  - Sequence Header / Keyframe (`obu_type == 1` or sync marker) denotes a GOP boundary.
  - Chunks cut strictly at GOP boundaries once accumulated size $\ge$ target size.
  - Chunks marked with `is_sync_boundary: true` and metadata timestamps.

#### 06. Cloud Storage (CAS)
- **Object Path**: `chunks/<hash[:2]>/<hash>`
- **Deduplication**: Content-addressed by SHA-256 hash. If chunk exists, redundant writes are skipped.
- **Manifest**: JSON object saved at `manifests/<id>.json`.

---

### 2. Retrieval Specification

```
[Cloud Storage] ──> [Ordered Chunk Fetcher] ──> [Integrity Verifier] ──> [io.Pipe] ──> [Codec Decoder] ──> [Original Byte Stream]
```

- **Steps**:
  1. Retrieve manifest by ID.
  2. Instantiate codec matching `manifest.codec_id`.
  3. Iterate `manifest.chunks` concurrently or sequentially.
  4. Stream chunks into decoder pipe.
  5. Checksum verification: Match original file SHA-256 against stream hash.

---

### 3. File Manifest Schema

```json
{
  "id": "iris_a1cbc36c84f83e8867369a50b3427c2f",
  "file_name": "telemetry.csv",
  "original_mime": "text/csv",
  "original_format": "csv",
  "original_size": 86,
  "original_checksum": "e8003cf6a3f460d4f563ef301f694d8e4b84c0df4ecc50d13ee07612c84965a5",
  "total_compressed_size": 114,
  "compression_ratio_percent": -32.56,
  "codec_id": "OPENZL",
  "codec_options": {
    "level": 6,
    "target_chunk_size": 262144
  },
  "chunks": [
    {
      "chunk_id": "6f658de565657cff9d71c48f2195df2b794d0cbb21d7b049d5c589b2542a170a",
      "index": 0,
      "offset": 0,
      "size": 114,
      "is_sync_boundary": true,
      "checksum": "785EFDC8"
    }
  ],
  "created_at": "2026-11-04T19:52:24.123456+05:30"
}
```
