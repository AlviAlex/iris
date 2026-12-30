package integration_test

import (
	"bytes"
	"context"
	"errors"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/manifest"
	"iris/internal/storage"
	"path/filepath"
	"strings"
	"testing"
)

func TestM3SignedMultiStageManifestAndCatalogRecovery(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	store, err := storage.NewLocalStore(filepath.Join(tmp, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}

	gw := gateway.New(store, cat)
	hmacKey := []byte("m3-integration-hmac-key-do-not-leak-to-workers")
	gw.SetManifestHMACKey(hmacKey)

	payload := []byte(strings.Repeat("IRIS M3 multi-stage manifest & HMAC verification line.\n", 150))
	summary, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "events.txt",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(payload),
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}

	if summary.LogicalObject.Generation != 2 {
		t.Fatalf("expected generation=2 after identity+zstd promotion, got %d", summary.LogicalObject.Generation)
	}

	// Verify stored candidate manifest passes HMAC & ordered pipeline validation
	m, err := gw.VerifyStoredManifest(ctx, summary.ActiveRepresentation.ManifestKey)
	if err != nil {
		t.Fatalf("VerifyStoredManifest: %v", err)
	}
	if m.SchemaVersion != "2.0" || len(m.Pipeline) != 1 || m.Pipeline[0].StageID != "S1" || m.HMACSHA256 == "" {
		t.Fatalf("unexpected manifest schema/pipeline: %+v", m)
	}
	if err := manifest.VerifyManifest(m, []byte("wrong-key")); !errors.Is(err, manifest.ErrInvalidHMAC) {
		t.Fatalf("expected ErrInvalidHMAC with wrong key, got %v", err)
	}

	// Backup and restore catalog cleanly
	backupPath := filepath.Join(tmp, "catalog_snapshot.db")
	if err := gw.BackupCatalog(ctx, backupPath); err != nil {
		t.Fatalf("BackupCatalog: %v", err)
	}
	_ = cat.Close()

	restoredDB := filepath.Join(tmp, "iris_restored.db")
	if err := catalog.RestoreFromBackup(ctx, backupPath, restoredDB); err != nil {
		t.Fatalf("RestoreFromBackup: %v", err)
	}
	restoredCat, err := catalog.Open(restoredDB)
	if err != nil {
		t.Fatal(err)
	}
	defer restoredCat.Close()

	gwRestored := gateway.New(store, restoredCat)
	gwRestored.SetManifestHMACKey(hmacKey)
	var out bytes.Buffer
	if _, err := gwRestored.Download(ctx, summary.LogicalObject.ID, &out); err != nil {
		t.Fatalf("Download from restored catalog: %v", err)
	}
	if !bytes.Equal(out.Bytes(), payload) {
		t.Fatal("downloaded bytes from restored catalog differ from original")
	}
}

