# IRIS Component Ownership

Every component in IRIS has strict single-owner boundaries (`DD`). Circular ownership is prohibited.

| Component | Owns | Must Never Do |
|---|---|---|
| **IRIS Gateway** | Request lifecycle coordination, upload/download streaming orchestration | Compress/decompress bytes directly or bypass Shared Integrity Service |
| **File Analyzer** | Bounded prefix sniffing, safe container/encoding inspection, returning `SUPPORTED_CANDIDATE`, `UNSUPPORTED`, `AMBIGUOUS`, or `MALFORMED` | Implement compression algorithms or rely solely on file extensions |
| **Dispatcher** | Routing Analyzer outcomes to Text, Image, Video, Generic Binary Capability, or Identity | Inspect internal codec bitstreams or run compression trials |
| **Text / Image / Video Engines** | Format-specific validation, candidate generation, codec compression/decompression, codec metadata | Access cloud credentials, update catalog pointers, or weaken SHA-256 verification |
| **Generic Binary Capability** | Shared reversible codecs for non-specialized compressible binaries (`sqlite3`, `elf`, `exe`, `tar`) | Act as a 4th engine or silently claim files owned by Text/Image/Video engines |
| **Optimization Controller** | Bounded sample pre-screening, trial ordering, resource budget enforcement, total-size/economic comparison, structured outcomes | Own format codecs or decompress during normal retrieval |
| **Shared Integrity Service** | Authoritative original SHA-256, stored SHA-256, and reconstructed SHA-256 + byte-length verification | Skip read-back checks or trust provider ETags as universal SHA-256 |
| **Representation Manager** | Representation creation, verification states, CAS/generation activation, retirement, deletion eligibility | Compress files or hold cloud storage credentials |
| **Storage Adapter** | MinIO/S3 credentials, network access, physical `PUT`/`GET`/`HEAD`/`DELETE`/`GetRange` | Leak S3 credentials or unrestricted network handles to workers |
| **Metadata Catalog** | Authoritative mutable state (logical objects, generations, active pointers, jobs, journal, read leases) | Rely on manifest existence alone to prove activation |
| **Immutable Manifest Service** | Immutable ordered pipeline records (`S1..Sn`), sidecar checksums, optional HMAC verification | Mutate active catalog state |
| **Job Manager** | Durable scheduling, worker leases, fencing tokens, retries, cancellation, backpressure | Bypass fencing/generation checks on activation |

