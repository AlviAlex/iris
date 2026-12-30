package storage_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iris/internal/storage"
	"testing"
)

func TestLocalStoreRoundTripAndErrors(t *testing.T) {
	ctx := context.Background()
	st, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	if err := st.HealthCheck(ctx); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}

	data := []byte("hello identity object store\x00\x01\x02")
	info, err := st.PutStream(ctx, "objects/test/identity.bin", bytes.NewReader(data), int64(len(data)), "application/octet-stream")
	if err != nil {
		t.Fatalf("PutStream: %v", err)
	}
	if info.Size != int64(len(data)) {
		t.Fatalf("size mismatch: got %d want %d", info.Size, len(data))
	}

	// Path traversal rejection
	if _, err := st.PutStream(ctx, "../escape.bin", bytes.NewReader(data), int64(len(data)), ""); err == nil {
		t.Fatal("expected path traversal error, got nil")
	}

	rc, statInfo, err := st.GetStream(ctx, "objects/test/identity.bin")
	if err != nil {
		t.Fatalf("GetStream: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if statInfo.Size != int64(len(data)) || !bytes.Equal(got, data) {
		t.Fatalf("round-trip mismatch")
	}

	if err := st.Delete(ctx, "objects/test/identity.bin"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	_, _, err = st.GetStream(ctx, "objects/test/identity.bin")
	if !errors.Is(err, storage.ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound after delete, got %v", err)
	}
}

