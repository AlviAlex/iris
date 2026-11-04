package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"iris/pkg/codec"
	"iris/pkg/pipeline"
	"iris/pkg/retrieval"
	"iris/pkg/router"
	"iris/pkg/storage"
	"os"
	"testing"
)

func TestE2EPipelineAndRetrieval(t *testing.T) {
	ctx := context.Background()

	tmpDir, err := os.MkdirTemp("", "iris_e2e_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	store, err := storage.NewDiskCAS(tmpDir)
	if err != nil {
		t.Fatalf("failed initializing CAS: %v", err)
	}

	pipe := pipeline.NewPipeline(store, 128*1024) // 128 KiB bounded buffer
	retriever := retrieval.NewRetrievalEngine(store, codec.NewDefaultRegistry())

	// -------------------------------------------------------------
	// Scenario 1: Structured Data -> OpenZL
	// -------------------------------------------------------------
	t.Run("Scenario 1: Structured CSV to OpenZL Pipeline", func(t *testing.T) {
		var csvData bytes.Buffer
		csvData.WriteString("id,sensor,temperature,pressure,timestamp\n")
		for i := 0; i < 5000; i++ {
			csvData.WriteString(fmt.Sprintf("%d,sensor_%d,24.5,101.3,2026-11-04T12:00:00Z\n", i, i%10))
		}
		originalBytes := csvData.Bytes()

		// Ingestion: 01 Upload -> 02 Scanner -> 03 Router -> 04 Engine -> 05 Chunker -> 06 Storage
		res, err := pipe.Ingest(ctx, "telemetry.csv", bytes.NewReader(originalBytes))
		if err != nil {
			t.Fatalf("Ingestion failed: %v", err)
		}

		if res.RouteDecision.CodecID != router.CodecOpenZL {
			t.Errorf("expected route OpenZL, got %s", res.RouteDecision.CodecID)
		}
		if res.Manifest.OriginalSize != int64(len(originalBytes)) {
			t.Errorf("manifest original size mismatch: expected %d, got %d", len(originalBytes), res.Manifest.OriginalSize)
		}
		if res.Manifest.TotalCompressed >= int64(len(originalBytes)) {
			t.Logf("Notice: total compressed %d vs original %d", res.Manifest.TotalCompressed, len(originalBytes))
		}

		// Retrieval: Storage -> Reassemble chunks -> Decompress -> Return file
		var retrieved bytes.Buffer
		m, err := retriever.Retrieve(ctx, res.Manifest.ID, &retrieved)
		if err != nil {
			t.Fatalf("Retrieval failed: %v", err)
		}

		if m.ID != res.Manifest.ID {
			t.Errorf("manifest ID mismatch")
		}

		if !bytes.Equal(originalBytes, retrieved.Bytes()) {
			t.Fatalf("Retrieved CSV content does not match original bytes!")
		}
	})

	// -------------------------------------------------------------
	// Scenario 2: Image Data -> AVIF
	// -------------------------------------------------------------
	t.Run("Scenario 2: PNG Image to AVIF Pipeline", func(t *testing.T) {
		// Valid PNG signature
		pngData := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0, 100, 0, 0, 0, 100}
		payload := make([]byte, 2048)
		_, _ = rand.Read(payload)
		pngData = append(pngData, payload...)

		res, err := pipe.Ingest(ctx, "sample.png", bytes.NewReader(pngData))
		if err != nil {
			t.Fatalf("Image ingestion failed: %v", err)
		}

		if res.RouteDecision.CodecID != router.CodecAVIF {
			t.Errorf("expected route AVIF, got %s", res.RouteDecision.CodecID)
		}

		var retrieved bytes.Buffer
		_, err = retriever.Retrieve(ctx, res.Manifest.ID, &retrieved)
		if err != nil {
			t.Fatalf("Image retrieval failed: %v", err)
		}

		if !bytes.Equal(pngData, retrieved.Bytes()) {
			t.Fatalf("Retrieved PNG content does not match original bytes!")
		}
	})

	// -------------------------------------------------------------
	// Scenario 3: Video Data -> AV1 with GOP Media Boundary Segmentation
	// -------------------------------------------------------------
	t.Run("Scenario 3: Video to AV1 GOP Boundary Pipeline", func(t *testing.T) {
		// Create IVF AV1 video header
		ivfData := []byte{'D', 'K', 'I', 'F', 0, 0, 32, 0, 'A', 'V', '0', '1', 192, 7, 56, 4}
		payload := make([]byte, 64*1024)
		for i := range payload {
			payload[i] = byte(i % 256)
		}
		videoData := append(ivfData, payload...)

		res, err := pipe.Ingest(ctx, "stream.ivf", bytes.NewReader(videoData))
		if err != nil {
			t.Fatalf("Video ingestion failed: %v", err)
		}

		if res.RouteDecision.CodecID != router.CodecAV1 {
			t.Errorf("expected route AV1, got %s", res.RouteDecision.CodecID)
		}

		// Verify media boundary segmentation: chunks must have IsSyncBoundary set
		for _, ch := range res.Manifest.Chunks {
			if !ch.IsSyncBoundary {
				t.Errorf("chunk %s expected to be GOP sync boundary", ch.ChunkID)
			}
		}

		var retrieved bytes.Buffer
		_, err = retriever.Retrieve(ctx, res.Manifest.ID, &retrieved)
		if err != nil {
			t.Fatalf("Video retrieval failed: %v", err)
		}

		if !bytes.Equal(videoData, retrieved.Bytes()) {
			t.Fatalf("Retrieved video stream does not match original bytes!")
		}
	})
}
