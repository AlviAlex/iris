package engine

import (
	"errors"
	"io"
	"sync"
)

var ErrBufferClosed = errors.New("bounded buffer is closed")

// BoundedBuffer implements a thread-safe, circular ring buffer with strict bounded capacity.
// It applies backpressure to the writer when full, and blocks the reader when empty.
type BoundedBuffer struct {
	buf      []byte
	size     int
	r        int
	w        int
	count    int
	closed   bool
	mu       sync.Mutex
	notEmpty *sync.Cond
	notFull  *sync.Cond
	err      error
}

// NewBoundedBuffer creates a bounded buffer with fixed byte capacity.
func NewBoundedBuffer(capacity int) *BoundedBuffer {
	if capacity <= 0 {
		capacity = 1024 * 1024 // 1 MiB default bounded capacity
	}
	b := &BoundedBuffer{
		buf:  make([]byte, capacity),
		size: capacity,
	}
	b.notEmpty = sync.NewCond(&b.mu)
	b.notFull = sync.NewCond(&b.mu)
	return b
}

// Write writes bytes into the ring buffer, blocking if capacity is full until consumed.
func (b *BoundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	totalWritten := 0
	for len(p) > 0 {
		for b.count == b.size && !b.closed {
			b.notFull.Wait() // Backpressure: wait for chunker to consume
		}

		if b.closed {
			return totalWritten, ErrBufferClosed
		}

		// Calculate available continuous space in ring buffer
		space := b.size - b.count
		chunk := min(len(p), space)

		// First part up to the end of slice
		firstPart := min(chunk, b.size-b.w)
		copy(b.buf[b.w:b.w+firstPart], p[:firstPart])
		b.w = (b.w + firstPart) % b.size

		// Second part wrapping around to index 0 if any
		secondPart := chunk - firstPart
		if secondPart > 0 {
			copy(b.buf[b.w:b.w+secondPart], p[firstPart:chunk])
			b.w = (b.w + secondPart) % b.size
		}

		b.count += chunk
		totalWritten += chunk
		p = p[chunk:]

		b.notEmpty.Signal() // Signal waiting reader
	}

	return totalWritten, nil
}

// Read reads available bytes from the ring buffer, blocking if empty until written or closed.
func (b *BoundedBuffer) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for b.count == 0 {
		if b.closed {
			if b.err != nil {
				return 0, b.err
			}
			return 0, io.EOF
		}
		b.notEmpty.Wait() // Wait for compression engine to produce output
	}

	chunk := min(len(p), b.count)
	firstPart := min(chunk, b.size-b.r)
	copy(p[:firstPart], b.buf[b.r:b.r+firstPart])
	b.r = (b.r + firstPart) % b.size

	secondPart := chunk - firstPart
	if secondPart > 0 {
		copy(p[firstPart:chunk], b.buf[b.r:b.r+secondPart])
		b.r = (b.r + secondPart) % b.size
	}

	b.count -= chunk
	b.notFull.Signal() // Signal producer that buffer space has freed

	return chunk, nil
}

// CloseWithError closes the buffer with an optional error (e.g. from compression failure).
func (b *BoundedBuffer) CloseWithError(err error) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil
	}
	b.closed = true
	b.err = err
	b.notEmpty.Broadcast()
	b.notFull.Broadcast()
	return nil
}

// Close closes the bounded buffer cleanly (signaling EOF to reader once empty).
func (b *BoundedBuffer) Close() error {
	return b.CloseWithError(nil)
}

// Capacity returns the maximum byte capacity of the buffer.
func (b *BoundedBuffer) Capacity() int {
	return b.size
}

// Len returns the current buffered byte count.
func (b *BoundedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.count
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
