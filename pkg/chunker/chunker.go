package chunker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"iris/pkg/router"
)

// Chunk represents a discrete storage object produced from the compressed bitstream.
type Chunk struct {
	ID             string            `json:"id"`                // Content-addressed identifier (SHA-256)
	Index          int               `json:"index"`             // Sequential chunk index
	Offset         int64             `json:"offset"`            // Byte offset in the compressed bitstream
	Size           int64             `json:"size"`              // Byte length of chunk
	Data           []byte            `json:"-"`                 // Raw chunk payload bytes
	IsSyncBoundary bool              `json:"is_sync_boundary"`  // True if chunk starts at an independent GOP / sync boundary
	Checksum       string            `json:"checksum"`          // CRC32 checksum for fast network/storage integrity verification
	Metadata       map[string]string `json:"metadata,omitempty"`// Codec-specific properties
}

// Chunker defines the interface for dividing compressed bitstreams into storage objects.
type Chunker interface {
	// ChunkStream consumes the compressed bitstream from reader and emits chunks via the returned channel.
	ChunkStream(ctx context.Context, r io.Reader) (<-chan *Chunk, <-chan error)
}

// NewChunker creates the appropriate chunker based on codec routing:
// - AV1 receives the media-boundary-aware chunker (GOP/Keyframe aligned)
// - OpenZL and AVIF receive the bounded-size chunker
func NewChunker(codecID router.CodecID, targetSize int) Chunker {
	if targetSize <= 0 {
		targetSize = 256 * 1024 // 256 KiB
	}

	if codecID == router.CodecAV1 {
		return NewMediaBoundaryChunker(targetSize)
	}

	return NewBoundedChunker(targetSize)
}

// CalculateChunkID computes the content-addressed SHA-256 hash of a chunk.
func CalculateChunkID(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// CalculateChecksum computes the CRC-32 IEEE checksum string.
func CalculateChecksum(data []byte) string {
	c := crc32.ChecksumIEEE(data)
	return fmt.Sprintf("%08X", c)
}
