package storage

import (
	"context"
	"iris/pkg/chunker"
	"iris/pkg/router"
	"time"
)

// ChunkRef is a reference to a stored chunk stored in the manifest.
type ChunkRef struct {
	ChunkID        string            `json:"chunk_id"`
	Index          int               `json:"index"`
	Offset         int64             `json:"offset"`
	Size           int64             `json:"size"`
	IsSyncBoundary bool              `json:"is_sync_boundary"`
	Checksum       string            `json:"checksum"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// FileManifest records the complete metadata, codec details, and chunk sequence
// necessary to reconstruct and decompress the original file.
type FileManifest struct {
	ID               string              `json:"id"`
	FileName         string              `json:"file_name"`
	OriginalMIME     string              `json:"original_mime"`
	OriginalFormat   string              `json:"original_format"`
	OriginalSize     int64               `json:"original_size"`
	OriginalChecksum string              `json:"original_checksum"`
	TotalCompressed  int64               `json:"total_compressed_size"`
	CompressionRatio float64             `json:"compression_ratio_percent"`
	CodecID          router.CodecID      `json:"codec_id"`
	CodecOptions     router.CodecOptions `json:"codec_options"`
	Chunks           []ChunkRef          `json:"chunks"`
	CreatedAt        time.Time           `json:"created_at"`
}

// ObjectStore defines the interface for content-addressed chunk and manifest storage.
type ObjectStore interface {
	// PutChunk writes a compressed chunk to content-addressed storage.
	PutChunk(ctx context.Context, chunk *chunker.Chunk) error

	// GetChunk reads chunk bytes by chunk ID.
	GetChunk(ctx context.Context, chunkID string) ([]byte, error)

	// HasChunk checks whether a chunk already exists in storage (deduplication check).
	HasChunk(ctx context.Context, chunkID string) (bool, error)

	// PutManifest persists a file manifest.
	PutManifest(ctx context.Context, manifest *FileManifest) error

	// GetManifest retrieves a manifest by its ID.
	GetManifest(ctx context.Context, manifestID string) (*FileManifest, error)

	// ListManifests lists all stored manifests.
	ListManifests(ctx context.Context) ([]*FileManifest, error)
}
