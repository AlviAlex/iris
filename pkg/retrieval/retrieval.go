package retrieval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"iris/pkg/chunker"
	"iris/pkg/codec"
	"iris/pkg/storage"
)

// RetrievalEngine implements the IRIS retrieval path:
// Cloud Storage -> Reassemble encoded data -> Decompress/decode -> Return file.
type RetrievalEngine struct {
	store    storage.ObjectStore
	registry *codec.Registry
}

// NewRetrievalEngine creates a new retrieval engine.
func NewRetrievalEngine(store storage.ObjectStore, registry *codec.Registry) *RetrievalEngine {
	if registry == nil {
		registry = codec.NewDefaultRegistry()
	}
	return &RetrievalEngine{
		store:    store,
		registry: registry,
	}
}

// Retrieve handles full file reconstruction:
// 1. Fetches manifest
// 2. Streams and reassembles compressed chunks from storage
// 3. Decompresses bitstream using the matched codec
// 4. Writes original byte stream to w while verifying checksum
func (r *RetrievalEngine) Retrieve(ctx context.Context, manifestID string, w io.Writer) (*storage.FileManifest, error) {
	manifest, err := r.store.GetManifest(ctx, manifestID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching manifest: %w", err)
	}

	c, err := r.registry.Get(manifest.CodecID)
	if err != nil {
		return nil, fmt.Errorf("failed retrieving codec: %w", err)
	}

	pr, pw := io.Pipe()
	errCh := make(chan error, 1)

	// Goroutine: Reassemble encoded bitstream from storage chunks
	go func() {
		defer pw.Close()

		for _, chunkRef := range manifest.Chunks {
			select {
			case <-ctx.Done():
				_ = pw.CloseWithError(ctx.Err())
				errCh <- ctx.Err()
				return
			default:
			}

			chunkBytes, err := r.store.GetChunk(ctx, chunkRef.ChunkID)
			if err != nil {
				_ = pw.CloseWithError(err)
				errCh <- fmt.Errorf("failed fetching chunk %s (idx %d): %w", chunkRef.ChunkID, chunkRef.Index, err)
				return
			}

			// Verify chunk integrity
			if chunkRef.Checksum != "" {
				computed := chunker.CalculateChecksum(chunkBytes)
				if computed != chunkRef.Checksum {
					err := fmt.Errorf("chunk %s checksum mismatch: expected %s, got %s", chunkRef.ChunkID, chunkRef.Checksum, computed)
					_ = pw.CloseWithError(err)
					errCh <- err
					return
				}
			}

			// Stream reassembled compressed bytes into decoder pipe
			if _, err := pw.Write(chunkBytes); err != nil {
				errCh <- err
				return
			}
		}

		errCh <- nil
	}()

	// Decompress reassembled stream into original raw output
	hasher := sha256.New()
	multiWriter := io.MultiWriter(w, hasher)

	if err := c.Decode(ctx, pr, multiWriter); err != nil {
		return nil, fmt.Errorf("decompression error for %s: %w", manifest.CodecID, err)
	}

	if err := <-errCh; err != nil {
		return nil, fmt.Errorf("chunk reassembly error: %w", err)
	}

	// Verify original file checksum
	computedHash := hex.EncodeToString(hasher.Sum(nil))
	if manifest.OriginalChecksum != "" && computedHash != manifest.OriginalChecksum {
		return nil, fmt.Errorf("file integrity verification failed: expected %s, got %s", manifest.OriginalChecksum, computedHash)
	}

	return manifest, nil
}
