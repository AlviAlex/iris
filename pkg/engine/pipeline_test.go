package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"iris/pkg/codec"
	"iris/pkg/router"
	"testing"
	"time"
)

func TestBoundedBufferFlow(t *testing.T) {
	// Small buffer of 16 bytes to force multiple backpressure block/unblock cycles
	buf := NewBoundedBuffer(16)

	data := []byte("Hello, World! This is a test of IRIS bounded ring buffer backpressure.")
	out := make([]byte, len(data))

	go func() {
		n, err := buf.Write(data)
		if err != nil {
			t.Errorf("Write error: %v", err)
		}
		if n != len(data) {
			t.Errorf("Wrote %d bytes, expected %d", n, len(data))
		}
		_ = buf.Close()
	}()

	// Slowly consume from buffer
	readTotal := 0
	readBuf := make([]byte, 8)
	for {
		n, err := buf.Read(readBuf)
		if n > 0 {
			copy(out[readTotal:], readBuf[:n])
			readTotal += n
			time.Sleep(1 * time.Millisecond) // intentional consumer delay
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Read error: %v", err)
		}
	}

	if !bytes.Equal(data, out) {
		t.Fatalf("Buffer output mismatch.\nExpected: %s\nGot:      %s", string(data), string(out))
	}
}

func TestProgressiveCompressionEngine(t *testing.T) {
	ctx := context.Background()
	engine := NewCompressionEngine(64 * 1024) // 64 KiB bounded buffer

	raw := make([]byte, 256*1024) // 256 KiB
	_, _ = rand.Read(raw)

	ozl := codec.NewOpenZLCodec()
	opts := router.CodecOptions{Level: 6}

	stream, errCh := engine.StreamCompress(ctx, bytes.NewReader(raw), ozl, opts)

	// Consume progressively as chunks
	var compressed bytes.Buffer
	chunk := make([]byte, 16*1024)
	for {
		n, err := stream.Read(chunk)
		if n > 0 {
			compressed.Write(chunk[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Streaming read failed: %v", err)
		}
	}

	if err := <-errCh; err != nil {
		t.Fatalf("Compression engine returned error: %v", err)
	}

	if compressed.Len() == 0 {
		t.Fatalf("Compressed output was empty")
	}

	// Decompress to verify integrity
	var decompressed bytes.Buffer
	err := ozl.Decode(ctx, &compressed, &decompressed)
	if err != nil {
		t.Fatalf("Decompression failed: %v", err)
	}

	if !bytes.Equal(raw, decompressed.Bytes()) {
		t.Fatalf("Decompressed data mismatch")
	}
}
