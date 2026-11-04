# IRIS Architecture Blueprint

## Compression-First Bounded Streaming & Content-Addressed Storage Pipeline

IRIS is a high-throughput, versioned content-addressed storage system designed specifically for **operating storage chunking on domain-compressed representations**.

---

## 1. Core Architectural Paradigm

Storage systems typically choose between two paradigms:

```
[Traditional Paradigm A: Chunk-First]
Raw Input Stream ──> Fixed/CDC Chunker ──> Compress Each Raw Chunk Independently ──> CAS
Disadvantage: Destroys cross-block temporal redundancy, motion vectors, and global dictionaries.

[IRIS Paradigm B: Compression-First with Progressive Bounded Buffers]
Raw Input Stream ──> Progressive Codec Engine ──> Bounded Buffer ──> Boundary Chunker ──> CAS
Advantage: Maximize codec efficiency (AV1 inter-frame prediction, AVIF spatial coding, OpenZL tables)
           while retaining bounded O(1) RAM consumption.
```

---

## 2. Ingestion Flow (Stages 01 – 06)

```mermaid
flowchart TD
    subgraph Ingestion ["Ingestion Flow (Stages 01 - 06)"]
        S1["01. File Upload<br/>(Multipart / Stream)"] --> S2["02. File Scanner<br/>(Magic bytes & signature sniffing)"]
        S2 --> S3{"03. Compression Router<br/>(Modality analysis)"}
        
        S3 -->|"Structured / Tabular / Binary"| C1["OpenZL Codec<br/>(Dictionary & Entropy)"]
        S3 -->|"Static Images"| C2["AVIF Codec<br/>(Intra-frame ISOBMFF)"]
        S3 -->|"Continuous Video"| C3["AV1 Codec<br/>(Progressive IVF/OBU)"]
        
        C1 --> S4["04. Compression Engine<br/>(Bounded Ring Buffer with Backpressure)"]
        C2 --> S4
        C3 --> S4
        
        S4 --> S5["05. Storage Chunker<br/>- General: Bounded Sized Chunks<br/>- AV1: Media GOP/Keyframe Boundaries"]
        S5 --> S6["06. Cloud Storage (CAS)<br/>- Content-Addressed Chunks<br/>- File Manifest & CRC32/SHA256"]
    end
```

### Stage 01: File Upload
- Ingests raw files via streaming or multipart HTTP/CLI without preloading the entire file into heap memory.

### Stage 02: File Scanner
- Inspects header magic numbers and signatures (e.g. `DKIF`, `ftyp`, `PNG`, `JFIF`, `RIFF`, SQLite, JSON, CSV).
- Returns metadata and rewinds/replays the stream without re-reading from disk.

### Stage 03: Compression Router
- Maps file modalities to target codecs:
  - **OpenZL**: High-ratio dictionary & entropy compression for structured tables (CSV, JSON, logs) and generic binary streams.
  - **AVIF**: Still image format leveraging AV1 intra-frame coding and ISOBMFF container boxes.
  - **AV1**: Continuous video streams with temporal prediction, motion compensation, and GOP structuring.

### Stage 04: Compression Engine (Bounded Ring Buffer)
- **Progressive Streaming**: The compressor does not need to complete encoding before chunking begins.
- Connected via a bounded ring buffer (`BoundedBuffer`). When buffer capacity fills, the compressor blocks (backpressure), preventing RAM growth even when processing 100+ GB files.

### Stage 05: Storage Chunker (Media-Boundary Aware)
- **Arbitrary bitstreams (OpenZL, AVIF)**: Sliced into uniform storage objects (e.g. 256 KiB).
- **AV1 Video Streams (Important Distinction)**:
  - Arbitrarily cutting encoded video bitstreams separates delta frames from prior keyframes, making independent decoding impossible.
  - The chunker parses IVF/OBU framing and aligns chunk boundaries strictly to **GOP (Group of Pictures) Keyframes** (`IsSyncBoundary: true`).
  - Enables independent range retrieval and version-level frame reuse.

### Stage 06: Cloud Storage (CAS)
- Chunks are stored in Content-Addressed Storage under SHA-256 / BLAKE3 hashes.
- Duplicate chunks are deduplicated instantly.
- A comprehensive JSON manifest maps the ordered chunk references, offsets, sizes, sync flags, and checksums.

---

## 3. Retrieval Flow

```mermaid
flowchart LR
    CS["06. Cloud Storage / CAS"] -->|"Read Manifest & Fetch Chunks"| RA["Reassemble Encoded Stream<br/>(io.Pipe)"]
    RA --> DE["Decoder Engine<br/>(OpenZL / AVIF / AV1)"]
    DE --> OUT["Return Original File / Stream"]
```

1. **Manifest Resolution**: The client supplies a manifest ID.
2. **Chunk Fetching**: Chunks are retrieved from CAS in order and integrity-checked (CRC32/SHA-256).
3. **Stream Reassembly**: Chunks are reassembled through a streaming pipe.
4. **Decompression / Decoding**: The appropriate codec decompresses the stream back to original bytes.
5. **Egress**: The original file is streamed to the caller with verified end-to-end checksum.
