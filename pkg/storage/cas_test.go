package storage

import (
	"context"
	"iris/pkg/chunker"
	"iris/pkg/router"
	"os"
	"testing"
	"time"
)

func TestDiskCAS(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "iris_cas_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	cas, err := NewDiskCAS(tmpDir)
	if err != nil {
		t.Fatalf("failed initializing CAS: %v", err)
	}

	ctx := context.Background()

	// 1. Put chunk
	data := []byte("chunk payload for content addressable storage test")
	c := &chunker.Chunk{
		ID:       chunker.CalculateChunkID(data),
		Index:    0,
		Size:     int64(len(data)),
		Data:     data,
		Checksum: chunker.CalculateChecksum(data),
	}

	if err := cas.PutChunk(ctx, c); err != nil {
		t.Fatalf("PutChunk failed: %v", err)
	}

	// 2. Has chunk & deduplication
	exists, err := cas.HasChunk(ctx, c.ID)
	if err != nil || !exists {
		t.Fatalf("HasChunk expected true, got %v (err: %v)", exists, err)
	}

	// Redundant put should succeed silently without error
	if err := cas.PutChunk(ctx, c); err != nil {
		t.Fatalf("PutChunk deduplicated failed: %v", err)
	}

	// 3. Get chunk
	retrieved, err := cas.GetChunk(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetChunk failed: %v", err)
	}
	if string(retrieved) != string(data) {
		t.Fatalf("retrieved chunk payload does not match")
	}

	// 4. Put & Get Manifest
	m := &FileManifest{
		ID:               "man_test_123",
		FileName:         "test.txt",
		OriginalMIME:     "text/plain",
		OriginalSize:     int64(len(data)),
		TotalCompressed:  int64(len(data)),
		CompressionRatio: 0.0,
		CodecID:          router.CodecOpenZL,
		Chunks: []ChunkRef{
			{
				ChunkID:  c.ID,
				Index:    0,
				Offset:   0,
				Size:     c.Size,
				Checksum: c.Checksum,
			},
		},
		CreatedAt: time.Now(),
	}

	if err := cas.PutManifest(ctx, m); err != nil {
		t.Fatalf("PutManifest failed: %v", err)
	}

	gotM, err := cas.GetManifest(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetManifest failed: %v", err)
	}
	if gotM.FileName != m.FileName || len(gotM.Chunks) != 1 {
		t.Fatalf("manifest data mismatch")
	}

	// 5. List Manifests
	list, err := cas.ListManifests(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListManifests expected 1 item, got %d", len(list))
	}
}
