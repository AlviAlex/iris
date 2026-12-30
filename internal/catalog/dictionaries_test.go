package catalog

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestDictionaryImmutabilityTriggers(t *testing.T) {
	ctx := context.Background()
	cat, err := Open(filepath.Join(t.TempDir(), "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	rec := DictionaryRecord{
		ID:                "dict-immutable-1",
		Version:           "1.0.0",
		Format:            "json",
		SHA256:            "deadbeef",
		SizeBytes:         512,
		StorageKey:        "dictionaries/dict-immutable-1/1.0.0.zdict",
		MinDecoderVersion: "klauspost/compress-v1.19.2",
		CreatedAt:         time.Now().UTC(),
	}
	if err := cat.RegisterDictionary(ctx, rec); err != nil {
		t.Fatalf("RegisterDictionary: %v", err)
	}

	if _, err := cat.db.ExecContext(ctx, "UPDATE dictionaries SET sha256 = 'tampered' WHERE id = ?", rec.ID); err == nil {
		t.Fatal("expected SQLite trigger to reject UPDATE on immutable dictionary")
	}
	if _, err := cat.db.ExecContext(ctx, "DELETE FROM dictionaries WHERE id = ?", rec.ID); err == nil {
		t.Fatal("expected SQLite trigger to reject DELETE on immutable dictionary")
	}
}

