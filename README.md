# IRIS

**Resource-Aware, Format-Aware, Byte-Exact Lossless Object-Storage Optimization Middleware**

IRIS sits between client applications and an S3-compatible object store (MinIO), ensuring that every stored object is always recoverable **byte-for-byte** (`SHA256(original) == SHA256(reconstructed)`).

> **Current Stage**: **Phase 2 — Zstandard Text Engine + React/TypeScript Web UI**

---

## Guarantees

1. **Original-First Storage**: Every uploaded file is first streamed to an immutable `identity` representation and committed to the SQLite catalog before any compression runs.
2. **Strict Byte-Exact Verification**: Every compressed candidate is written under a new physical key, read back, verified against `StoredSHA256`, decompressed within bounded memory/size limits, and checked against exact `OriginalSize` and `OriginalSHA256`.
3. **Zero Expansion**: If a candidate is larger than or equal to the original size, or if the file is pre-compressed/unsupported (e.g., PDF, JPEG, ZIP, random data), IRIS rejects the candidate and keeps `identity` active.

---

## Repository Layout

```text
IRIS/
├── cmd/
│   └── iris-server/          # HTTP API + static React UI server
├── internal/
│   ├── api/                  # REST endpoints, max-upload guards & static UI serving
│   ├── catalog/              # SQLite WAL catalog & atomic representation activation
│   ├── compression/
│   │   ├── registry/         # Interchangeable Codec interface & Registry
│   │   └── zstd/             # klauspost/compress Zstandard codec with decode limits
│   ├── config/               # Environment & CLI flag configuration
│   ├── detector/             # Explicit format registry (magic bytes + UTF-8/structural checks)
│   ├── engines/
│   │   └── text/             # Raw-byte Text Engine (TXT, JSON, CSV, XML, LOG)
│   ├── gateway/              # Original-first ingest, optimization gate & verified retrieval
│   ├── integrity/            # Streaming SHA-256 & byte-length verification
│   ├── manifest/             # LogicalObject, Representation, and Manifest models
│   └── storage/              # Credential-isolated ObjectStore (MinIO S3 & LocalStore)
├── web/                      # React + TypeScript frontend (Vite)
├── deployments/              # Dockerfile & docker-compose.yml (MinIO + iris-server)
└── tests/integration/        # Phase 1 & Phase 2 end-to-end tests
```

---

## Running IRIS

### 1. Build Frontend & Backend and Start Server
```powershell
cd web
npm install
npm run build
cd ..
go build -o bin/iris-server.exe ./cmd/iris-server
.\bin\iris-server.exe
```
Open **http://localhost:8080** in your browser to upload, inspect representations, test Zstd compression levels (`fast`, `default`, `better`, `best`), and download SHA-256-verified files.

### 2. Run Tests
```powershell
go test -v ./...
```

### 3. Run with MinIO via Docker Compose
```bash
docker compose -f deployments/docker-compose.yml up --build
```
