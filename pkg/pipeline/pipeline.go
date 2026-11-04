package pipeline

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"iris/pkg/chunker"
	"iris/pkg/codec"
	"iris/pkg/engine"
	"iris/pkg/router"
	"iris/pkg/scanner"
	"iris/pkg/storage"
	"time"
)

// Pipeline coordinates the complete 6-stage IRIS compression-first ingestion flow.
type Pipeline struct {
	scanner  *scanner.Scanner
	router   *router.Router
	registry *codec.Registry
	engine   *engine.CompressionEngine
	store    storage.ObjectStore
}

// IngestionResult contains the telemetry and manifest generated from an ingestion run.
type IngestionResult struct {
	Manifest       *storage.FileManifest  `json:"manifest"`
	RouteDecision  *router.RouteDecision  `json:"route_decision"`
	ScannedMeta    *scanner.FileMetadata  `json:"scanned_metadata"`
	DurationMs     int64                  `json:"duration_ms"`
	DedupChunkCount int                   `json:"deduplicated_chunk_count"`
}

// NewPipeline initializes an IRIS pipeline instance with the given storage backend and ring buffer size.
func NewPipeline(store storage.ObjectStore, bufferSize int) *Pipeline {
	return &Pipeline{
		scanner:  scanner.NewScanner(),
		router:   router.NewRouter(),
		registry: codec.NewDefaultRegistry(),
		engine:   engine.NewCompressionEngine(bufferSize),
		store:    store,
	}
}

// Ingest executes the 6-stage ingestion pipeline:
// 01 File Upload -> 02 File Scanner -> 03 Compression Router ->
// 04 Compression Engine -> 05 Storage Chunker -> 06 Cloud Storage
func (p *Pipeline) Ingest(ctx context.Context, fileName string, rawInput io.Reader) (*IngestionResult, error) {
	startTime := time.Now()

	// 01 & 02: File Upload stream enters IRIS & File Scanner identifies format/signature/metadata
	scannedMeta, streamReader, err := p.scanner.Scan(rawInput)
	if err != nil {
		return nil, fmt.Errorf("[02 File Scanner] scan failed: %w", err)
	}

	// 03: Compression Router selects OpenZL, AVIF, or AV1
	decision, err := p.router.Route(scannedMeta)
	if err != nil {
		return nil, fmt.Errorf("[03 Compression Router] routing failed: %w", err)
	}

	c, err := p.registry.Get(decision.CodecID)
	if err != nil {
		return nil, fmt.Errorf("codec lookup failed: %w", err)
	}

	// We calculate uncompressed file checksum and size on the fly without extra buffers
	hasher := sha256.New()
	countingReader := &countingChecksumReader{
		r:      streamReader,
		hasher: hasher,
	}

	// 04: Compression Engine encodes the file progressively via bounded ring buffer
	compressedStream, encodeErrCh := p.engine.StreamCompress(ctx, countingReader, c, decision.Options)

	// 05: Storage Chunker divides resulting compressed data into storage objects
	// (AV1 segmented at GOP/keyframe media boundaries)
	storageChunker := chunker.NewChunker(decision.CodecID, decision.Options.TargetChunkSize)
	chunksCh, chunkErrCh := storageChunker.ChunkStream(ctx, compressedStream)

	// 06: Cloud Storage stores the compressed chunks and metadata
	var chunkRefs []storage.ChunkRef
	var totalCompressed int64
	dedupCount := 0

	for ch := range chunksCh {
		totalCompressed += ch.Size

		// Check for deduplication
		exists, err := p.store.HasChunk(ctx, ch.ID)
		if err == nil && exists {
			dedupCount++
		}

		// Store chunk in CAS
		if err := p.store.PutChunk(ctx, ch); err != nil {
			return nil, fmt.Errorf("[06 Cloud Storage] failed storing chunk %s: %w", ch.ID, err)
		}

		chunkRefs = append(chunkRefs, storage.ChunkRef{
			ChunkID:        ch.ID,
			Index:          ch.Index,
			Offset:         ch.Offset,
			Size:           ch.Size,
			IsSyncBoundary: ch.IsSyncBoundary,
			Checksum:       ch.Checksum,
			Metadata:       ch.Metadata,
		})
	}

	// Await encoding and chunking termination
	if err := <-encodeErrCh; err != nil {
		return nil, fmt.Errorf("[04 Compression Engine] progressive encoding error: %w", err)
	}
	if err := <-chunkErrCh; err != nil {
		return nil, fmt.Errorf("[05 Storage Chunker] chunking error: %w", err)
	}

	originalChecksum := hex.EncodeToString(hasher.Sum(nil))
	originalSize := countingReader.totalBytes

	// Calculate storage reduction percentage
	var compressionRatio float64
	if originalSize > 0 {
		saved := float64(originalSize - totalCompressed)
		compressionRatio = (saved / float64(originalSize)) * 100.0
	}

	manifestID := generateManifestID()
	manifest := &storage.FileManifest{
		ID:               manifestID,
		FileName:         fileName,
		OriginalMIME:     scannedMeta.MIMEType,
		OriginalFormat:   scannedMeta.Format,
		OriginalSize:     originalSize,
		OriginalChecksum: originalChecksum,
		TotalCompressed:  totalCompressed,
		CompressionRatio: compressionRatio,
		CodecID:          decision.CodecID,
		CodecOptions:     decision.Options,
		Chunks:           chunkRefs,
		CreatedAt:        time.Now(),
	}

	if err := p.store.PutManifest(ctx, manifest); err != nil {
		return nil, fmt.Errorf("[06 Cloud Storage] failed persisting manifest: %w", err)
	}

	return &IngestionResult{
		Manifest:        manifest,
		RouteDecision:   decision,
		ScannedMeta:     scannedMeta,
		DurationMs:      time.Since(startTime).Milliseconds(),
		DedupChunkCount: dedupCount,
	}, nil
}

// countingChecksumReader tracks total bytes and SHA-256 hash as the stream is consumed.
type countingChecksumReader struct {
	r          io.Reader
	hasher     io.Writer
	totalBytes int64
}

func (c *countingChecksumReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.totalBytes += int64(n)
		_, _ = c.hasher.Write(p[:n])
	}
	return n, err
}

func generateManifestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("iris_%s", hex.EncodeToString(b))
}
