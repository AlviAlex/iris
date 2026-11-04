package chunker

import (
	"context"
	"io"
)

// BoundedChunker chunks arbitrary compressed bitstreams (OpenZL, AVIF) into bounded storage objects.
type BoundedChunker struct {
	targetSize int
}

// NewBoundedChunker creates a new chunker with the given chunk size.
func NewBoundedChunker(targetSize int) *BoundedChunker {
	return &BoundedChunker{
		targetSize: targetSize,
	}
}

// ChunkStream progressively reads from r and produces chunks onto the returned channel.
func (c *BoundedChunker) ChunkStream(ctx context.Context, r io.Reader) (<-chan *Chunk, <-chan error) {
	out := make(chan *Chunk, 16)
	errCh := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errCh)

		buf := make([]byte, c.targetSize)
		var currentOffset int64
		chunkIdx := 0

		for {
			select {
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			default:
			}

			n, err := io.ReadFull(r, buf)
			if n > 0 {
				chunkData := make([]byte, n)
				copy(chunkData, buf[:n])

				chunk := &Chunk{
					ID:             CalculateChunkID(chunkData),
					Index:          chunkIdx,
					Offset:         currentOffset,
					Size:           int64(n),
					Data:           chunkData,
					IsSyncBoundary: chunkIdx == 0, // First chunk is file start
					Checksum:       CalculateChecksum(chunkData),
					Metadata:       make(map[string]string),
				}

				select {
				case out <- chunk:
				case <-ctx.Done():
					errCh <- ctx.Err()
					return
				}

				currentOffset += int64(n)
				chunkIdx++
			}

			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			if err != nil {
				errCh <- err
				return
			}
		}

		errCh <- nil
	}()

	return out, errCh
}
