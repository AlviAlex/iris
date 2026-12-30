package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"testing"
)

// corruptingPutStore wraps an ObjectStore and flips 1 byte during PutStream of physical objects
// to verify that post-write read-back integrity checks catch silent storage corruption.
type corruptingPutStore struct {
	storage.ObjectStore
}

func (c *corruptingPutStore) PutStream(ctx context.Context, key string, r io.Reader, size int64, contentType string) (storage.ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	if len(data) > 0 {
		data[0] ^= 0xFF // silent bit flip on write
	}
	return c.ObjectStore.PutStream(ctx, key, bytes.NewReader(data), int64(len(data)), contentType)
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			count++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return count
}

func TestM2PostWriteCorruptionRollback(t *testing.T) {
	tmp := t.TempDir()
	objDir := filepath.Join(tmp, "objects")
	local, err := storage.NewLocalStore(objDir)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(&corruptingPutStore{ObjectStore: local}, cat)
	ctx := context.Background()

	_, err = gw.Upload(ctx, gateway.UploadInput{
		Filename: "important.bin",
		Body:     bytes.NewReader([]byte("byte-exact payload that must not survive silent corruption")),
	})
	if err == nil {
		t.Fatal("expected post-write integrity error when store corrupted bytes, got nil")
	}

	// Zero physical files or catalog records may remain after rollback
	if n := countFiles(t, objDir); n != 0 {
		t.Fatalf("expected 0 physical files after rollback, found %d", n)
	}
	objs, err := gw.ListObjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 0 {
		t.Fatalf("expected 0 catalog objects after rollback, found %d", len(objs))
	}
}

func TestM2CatalogFailureCleansUpPhysicalObjects(t *testing.T) {
	tmp := t.TempDir()
	objDir := filepath.Join(tmp, "objects")
	local, err := storage.NewLocalStore(objDir)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(local, cat)
	ctx := context.Background()

	_, err = gw.Upload(ctx, gateway.UploadInput{
		Filename:      "doc.bin",
		LogicalKey:    "unique/key-1",
		OptimizeLevel: "none",
		Body:          bytes.NewReader([]byte("first valid object")),
	})
	if err != nil {
		t.Fatalf("first upload: %v", err)
	}
	filesAfterFirst := countFiles(t, objDir) // 1 identity.bin + 1 manifest.json = 2

	// Second upload reuses unique logical_key -> catalog commit fails -> physical files must be cleaned up
	_, err = gw.Upload(ctx, gateway.UploadInput{
		Filename:      "doc.bin",
		LogicalKey:    "unique/key-1",
		OptimizeLevel: "none",
		Body:          bytes.NewReader([]byte("conflicting duplicate logical key")),
	})
	if err == nil {
		t.Fatal("expected duplicate logical key error, got nil")
	}

	if n := countFiles(t, objDir); n != filesAfterFirst {
		t.Fatalf("leaked physical files on failed catalog commit: had %d, now %d", filesAfterFirst, n)
	}
}

func TestM2TruncatedStreamAndZeroByteIdentity(t *testing.T) {
	tmp := t.TempDir()
	objDir := filepath.Join(tmp, "objects")
	local, err := storage.NewLocalStore(objDir)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(local, cat)
	ctx := context.Background()

	// 1. Truncated stream (ExpectedSize=100, actual body=5 bytes) -> rejected & cleaned up
	expected100 := int64(100)
	_, err = gw.Upload(ctx, gateway.UploadInput{
		Filename:     "truncated.bin",
		ExpectedSize: &expected100,
		Body:         bytes.NewReader([]byte("short")),
	})
	if err == nil {
		t.Fatal("expected truncated upload rejection, got nil")
	}
	if n := countFiles(t, objDir); n != 0 {
		t.Fatalf("expected 0 files after truncated upload rejection, found %d", n)
	}

	// 2. Explicit 0-byte identity upload and round-trip retrieval
	zero := int64(0)
	summary, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:      "empty.bin",
		ExpectedSize:  &zero,
		OptimizeLevel: "none",
		Body:          bytes.NewReader(nil),
	})
	if err != nil {
		t.Fatalf("0-byte upload failed: %v", err)
	}
	emptySum := sha256.Sum256(nil)
	if summary.ActiveRepresentation.OriginalSHA256 != hex.EncodeToString(emptySum[:]) {
		t.Fatalf("unexpected 0-byte SHA-256: %s", summary.ActiveRepresentation.OriginalSHA256)
	}

	var out bytes.Buffer
	if _, err := gw.Download(ctx, summary.LogicalObject.ID, &out); err != nil {
		t.Fatalf("0-byte download failed: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("expected 0 downloaded bytes, got %d", out.Len())
	}
}

