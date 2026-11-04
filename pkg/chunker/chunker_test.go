package chunker

import (
	"bytes"
	"context"
	"iris/pkg/codec"
	"iris/pkg/router"
	"testing"
)

func TestBoundedChunker(t *testing.T) {
	ctx := context.Background()
	chunker := NewBoundedChunker(1024) // 1 KiB chunks

	data := make([]byte, 3500) // Expect 4 chunks: 1024, 1024, 1024, 428
	for i := range data {
		data[i] = byte(i % 256)
	}

	chunksCh, errCh := chunker.ChunkStream(ctx, bytes.NewReader(data))

	var chunks []*Chunk
	for ch := range chunksCh {
		chunks = append(chunks, ch)
	}

	if err := <-errCh; err != nil {
		t.Fatalf("ChunkStream error: %v", err)
	}

	if len(chunks) != 4 {
		t.Fatalf("expected 4 chunks, got %d", len(chunks))
	}

	if chunks[0].Size != 1024 || chunks[3].Size != 428 {
		t.Errorf("chunk sizes unexpected: chunk 0 = %d, chunk 3 = %d", chunks[0].Size, chunks[3].Size)
	}

	if !chunks[0].IsSyncBoundary {
		t.Errorf("first chunk should have IsSyncBoundary=true")
	}
}

func TestMediaBoundaryChunker(t *testing.T) {
	ctx := context.Background()
	av1 := codec.NewAV1Codec()

	// Encode a multi-frame video payload with small GOP size
	raw := make([]byte, 128*1024)
	for i := range raw {
		raw[i] = byte(i % 128)
	}

	var encoded bytes.Buffer
	err := av1.Encode(ctx, bytes.NewReader(raw), &encoded, router.CodecOptions{GOPSize: 2})
	if err != nil {
		t.Fatalf("AV1 encode failed: %v", err)
	}

	// Small target chunk size to force GOP split
	chunker := NewMediaBoundaryChunker(512)
	chunksCh, errCh := chunker.ChunkStream(ctx, bytes.NewReader(encoded.Bytes()))

	var chunks []*Chunk
	for ch := range chunksCh {
		chunks = append(chunks, ch)
	}

	if err := <-errCh; err != nil {
		t.Fatalf("AV1 boundary chunker failed: %v", err)
	}

	if len(chunks) < 2 {
		t.Fatalf("expected multiple media boundary chunks, got %d", len(chunks))
	}

	for i, ch := range chunks {
		if !ch.IsSyncBoundary {
			t.Errorf("chunk %d expected IsSyncBoundary=true", i)
		}
		if ch.Metadata["codec"] != "AV1" {
			t.Errorf("chunk %d metadata missing codec=AV1", i)
		}
	}
}
