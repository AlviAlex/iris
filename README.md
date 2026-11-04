# IRIS

> **Compression-First Content-Addressed Storage Pipeline with Progressive Streaming and Media-Boundary Alignment**

IRIS operates storage chunking on **compressed representations** rather than chunking raw streams first. By applying domain codecs (**OpenZL**, **AVIF**, **AV1**) before chunking, IRIS captures global redundancy, spatial coherence, and temporal motion vectors while maintaining bounded memory consumption and independent chunk decodability.

---

## The 6-Stage Ingestion Pipeline

```
01 File Upload ──> 02 File Scanner ──> 03 Compression Router
                       │                       │
                       ▼                       ▼
06 Cloud Storage <── 05 Storage Chunker <── 04 Compression Engine
```

### 01. File Upload
Original file enters IRIS via stream, multipart HTTP, or CLI. Raw bytes are read in bounded segments.

### 02. File Scanner
Sniffs the stream's magic bytes and header signatures to determine MIME type, media class, and format metadata without loading the entire payload into memory.

### 03. Compression Router
Evaluates scanned metadata and routes the payload to the domain-optimal codec:
- **OpenZL**: Structured tables (CSV, JSON), logs, SQLite databases, and generic binary streams.
- **AVIF**: Static images (PNG, JPEG, WebP) utilizing intra-frame compression and ISOBMFF containers.
- **AV1**: Continuous video streams utilizing progressive IVF/OBU bitstream encoding.

### 04. Compression Engine (Progressive Bounded Buffers)
Encodes the file progressively. **The compressor does not need to finish the entire file before chunking starts.** A bounded ring buffer with backpressure connects the compressor (producer) directly to the chunker (consumer), guaranteeing $O(1)$ memory overhead regardless of file size.

### 05. Storage Chunker (Media-Boundary Aligned)
Divides the compressed bitstream into storage objects.
* **Important Distinction for AV1 Video**: Arbitrarily slicing encoded video bitstreams separates delta frames from reference keyframes, making independent decoding difficult or impossible. IRIS parses IVF/OBU bitstream headers and segments video strictly at **GOP (Group of Pictures) Keyframe boundaries** (`IsSyncBoundary: true`), ensuring independent seekability and version-level frame reuse.
* **OpenZL & AVIF**: Sliced into uniform bounded storage objects (e.g. 256 KiB).

### 06. Cloud Storage (CAS) & Manifests
Stores compressed chunks in Content-Addressed Storage (CAS) using SHA-256 hashes for automatic deduplication. Persists an immutable JSON manifest mapping the chunk sequence, offsets, sync flags, and checksums.

---

## Retrieval Pipeline

```
Cloud Storage / CAS ──> Reassemble Encoded Data ──> Decompress/Decode ──> Return Original File
```

1. **Manifest Lookup**: Fetches chunk map and codec profile by manifest ID.
2. **Chunk Fetching**: Reads chunks in sequence from CAS and verifies CRC-32/SHA-256 integrity.
3. **Stream Reassembly**: Streams chunks through a reassembly pipe.
4. **Decompression / Decoding**: Reconstructs the exact original file using the designated codec.
5. **Egress**: Streams original payload to the client with end-to-end checksum verification.

---

## Quick Start

### 1. Build and Run Tests

```bash
# Run all unit and end-to-end integration tests
go test -v ./...

# Build the IRIS CLI
go build -o bin/iris.exe ./cmd/iris
```

### 2. CLI Usage

#### Ingest a File (Runs Stages 01 – 06)
```bash
./bin/iris.exe upload data/telemetry.csv
```
*Output:*
```
[01 File Upload] Processing file: telemetry.csv

=== IRIS Pipeline Execution Succeeded ===
02 File Scanner:       csv (MIME: text/csv, Sig: EFBBBF69642C6E61)
03 Compression Router: Selected OPENZL (Structured/tabular data detected)
04 Compression Engine: Progressive bounded buffer encoding (5 ms)
05 Storage Chunker:    Generated 1 chunks (GOP/Boundary aligned)
06 Cloud Storage:      Chunks stored in CAS (0 deduplicated)

Original Size:         86 bytes
Compressed Size:       114 bytes
Manifest ID:           iris_a1cbc36c84f83e8867369a50b3427c2f
```

#### Inspect Manifest and Media Boundaries
```bash
./bin/iris.exe inspect iris_a1cbc36c84f83e8867369a50b3427c2f
```

#### Retrieve and Decompress Original File
```bash
./bin/iris.exe retrieve iris_a1cbc36c84f83e8867369a50b3427c2f recovered.csv
```

#### List Stored Manifests
```bash
./bin/iris.exe list
```

#### Start REST API & Visual Dashboard
```bash
./bin/iris.exe serve --port 8080
```
Open [http://localhost:8080](http://localhost:8080) to inspect pipeline stages, view stored chunks, and upload files interactively.

---

## REST API Endpoints

| Method | Endpoint | Description |
|---|---|---|
| `POST` | `/api/upload` | Multipart or streaming file upload through Stages 01–06 |
| `GET` | `/api/retrieve/:id` | Streams reconstructed and decompressed original file |
| `GET` | `/api/manifests` | Lists all stored file manifests |
| `GET` | `/api/manifests/:id` | Fetches manifest details with chunk sync flags |
| `GET` | `/` | Interactive Web Dashboard |

---

## Repository Structure

```
IRIS/
├── cmd/
│   └── iris/
│       └── main.go                 # CLI & HTTP server (upload, retrieve, inspect, serve)
├── pkg/
│   ├── scanner/
│   │   ├── scanner.go              # Stage 02: Magic bytes sniffing & metadata extraction
│   │   └── scanner_test.go
│   ├── router/
│   │   ├── router.go               # Stage 03: Compression Router (OpenZL, AVIF, AV1)
│   │   └── router_test.go
│   ├── codec/
│   │   ├── codec.go                # Codec interfaces & Registry
│   │   ├── openzl.go               # OpenZL structured data & binary codec
│   │   ├── avif.go                 # AVIF image codec (ISOBMFF intra-frame)
│   │   ├── av1.go                  # AV1 video codec (IVF/OBU with Keyframe GOP markers)
│   │   └── codec_test.go
│   ├── engine/
│   │   ├── buffer.go               # Bounded ring buffer with backpressure
│   │   ├── pipeline.go             # Stage 04: Progressive compression engine
│   │   └── pipeline_test.go
│   ├── chunker/
│   │   ├── chunker.go              # Stage 05: Chunker interface & chunk definitions
│   │   ├── bounded.go              # Fixed/bounded chunker for generic data
│   │   ├── media_boundary.go       # AV1 GOP / Keyframe media boundary chunker
│   │   └── chunker_test.go
│   ├── storage/
│   │   ├── store.go                # Stage 06: ObjectStore interface & Manifest model
│   │   ├── cas.go                  # Content-Addressed Storage (CAS) implementation
│   │   └── cas_test.go
│   ├── retrieval/
│   │   ├── retrieval.go            # Retrieval: CAS -> Reassemble -> Decompress -> Egress
│   │   └── retrieval_test.go
│   └── server/
│       └── server.go               # HTTP REST API & Web Dashboard
├── tests/
│   └── e2e_test.go                 # End-to-end integration tests (OpenZL, AVIF, AV1)
├── docs/
│   ├── ARCHITECTURE.md             # System design & streaming pipeline blueprint
│   └── PIPELINE_SPEC.md            # Technical specification of all 6 stages
├── Makefile                        # Build, test, and run automation
├── go.mod                          # Go module configuration
└── README.md                       # Documentation
```
