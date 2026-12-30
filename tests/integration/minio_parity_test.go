//go:build minio

package integration_test

import (
	"bytes"
	"context"
	"iris/internal/catalog"
	"iris/internal/config"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"testing"
	"time"
)

// Run with: go test -tags=minio -v ./tests/integration/...
// Requires a reachable MinIO server configured via IRIS_MINIO_* env vars.
func TestM2LiveMinIOIdentityParity(t *testing.T) {
	cfg := config.LoadFromEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	store, err := storage.NewMinIOStore(ctx, cfg.MinIO, cfg.MultipartPart)
	if err != nil {
		t.Fatalf("NewMinIOStore: %v", err)
	}
	cat, err := catalog.Open(filepath.Join(t.TempDir(), "iris_minio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(store, cat)
	payload := []byte("IRIS live MinIO parity round-trip bytes\x00\xff")

	summary, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:      "minio_parity.bin",
		OptimizeLevel: "none",
		Body:          bytes.NewReader(payload),
	})
	if err != nil {
		t.Fatalf("MinIO Upload: %v", err)
	}

	var out bytes.Buffer
	if _, err := gw.Download(ctx, summary.LogicalObject.ID, &out); err != nil {
		t.Fatalf("MinIO Download: %v", err)
	}
	if !bytes.Equal(out.Bytes(), payload) {
		t.Fatal("MinIO downloaded bytes differ from original")
	}
}

