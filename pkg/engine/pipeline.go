package engine

import (
	"context"
	"fmt"
	"io"
	"iris/pkg/codec"
	"iris/pkg/router"
)

// CompressionEngine orchestrates progressive encoding over bounded buffers.
type CompressionEngine struct {
	bufferCapacity int
}

// NewCompressionEngine creates a new progressive compression engine with the given bounded buffer size.
func NewCompressionEngine(bufferCapacity int) *CompressionEngine {
	if bufferCapacity <= 0 {
		bufferCapacity = 2 * 1024 * 1024 // 2 MiB bounded buffer
	}
	return &CompressionEngine{
		bufferCapacity: bufferCapacity,
	}
}

// StreamCompress progressively encodes rawInput through the given codec into a bounded stream.
// It returns an io.Reader that downstream chunkers can immediately consume concurrently while
// encoding is still in progress.
func (e *CompressionEngine) StreamCompress(
	ctx context.Context,
	rawInput io.Reader,
	c codec.Codec,
	opts router.CodecOptions,
) (io.Reader, <-chan error) {
	buf := NewBoundedBuffer(e.bufferCapacity)
	errCh := make(chan error, 1)

	go func() {
		defer close(errCh)

		// Run progressive codec encoding directly writing into the bounded ring buffer
		err := c.Encode(ctx, rawInput, buf, opts)
		if err != nil {
			_ = buf.CloseWithError(err)
			errCh <- fmt.Errorf("progressive encoding error in codec %s: %w", c.ID(), err)
			return
		}

		// Clean close of bounded buffer to indicate EOF to reader
		_ = buf.Close()
		errCh <- nil
	}()

	return buf, errCh
}
