package recovery_test

import (
	"bytes"
	"context"
	"iris/internal/catalog"
	"iris/internal/manifest"
	"iris/internal/recovery"
	"iris/internal/storage"
	"path/filepath"
	"testing"
	"time"
)

func TestReconcileNeverAutoActivatesStrayManifestAndQuarantinesMissingActive(t *testing.T) {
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
	defer cat.Close()

	now := time.Now().UTC()
	obj := manifest.LogicalObject{
		ID:               "obj-1",
		LogicalKey:       "docs/a.txt",
		OriginalFilename: "a.txt",
		ContentType:      "text/plain",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	rep := manifest.Representation{
		ID:                  "rep-1",
		LogicalObjectID:     "obj-1",
		Engine:              "identity",
		Codec:               "none",
		CodecVersion:        "1",
		OriginalSize:        10,
		StoredSize:          10,
		OriginalSHA256:      "abc",
		StoredSHA256:        "abc",
		ReconstructedSHA256: "abc",
		State:               manifest.StateActive,
		PhysicalObjectKey:   "objects/obj-1/rep-1/identity.bin",
		ManifestKey:         "manifests/obj-1/rep-1.json",
		CreatedAt:           now,
	}
	if _, err := store.PutStream(ctx, rep.PhysicalObjectKey, bytes.NewReader([]byte("0123456789")), 10, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if err := cat.CommitIdentityObject(ctx, obj, rep); err != nil {
		t.Fatal(err)
	}

	// Simulate crash after writing uncommitted candidate + manifest to ObjectStore
	orphanPhys := "objects/obj-1/rep-orphan/zstd.bin"
	orphanMan := "manifests/obj-1/rep-orphan.json"
	orphanManBytes := []byte(`{"representation_id":"rep-orphan"}`)
	if _, err := store.PutStream(ctx, orphanPhys, bytes.NewReader([]byte("zst")), 3, "application/zstd"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutStream(ctx, orphanMan, bytes.NewReader(orphanManBytes), int64(len(orphanManBytes)), "application/json"); err != nil {
		t.Fatal(err)
	}

	rec := recovery.New(cat, store)
	report, err := rec.Reconcile(ctx, recovery.ReconcileOptions{
		ObservedObjectKeys: []string{rep.PhysicalObjectKey, orphanPhys, orphanMan},
		DryRun:             false,
	})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if len(report.QuarantinedObjects) != 0 {
		t.Fatalf("expected 0 quarantined objects, got %v", report.QuarantinedObjects)
	}
	if len(report.OrphanedKeysDeleted) != 2 {
		t.Fatalf("expected 2 crash-orphan keys cleaned, got %v", report.OrphanedKeysDeleted)
	}

	// Active representation must STILL be rep-1 (stray manifest must never auto-activate)
	summary, err := cat.GetObjectWithActive(ctx, "obj-1")
	if err != nil {
		t.Fatal(err)
	}
	if summary.ActiveRepresentation.ID != "rep-1" {
		t.Fatalf("stray manifest altered active representation to %s", summary.ActiveRepresentation.ID)
	}

	// Simulate missing physical object for active representation -> must quarantine
	if err := store.Delete(ctx, rep.PhysicalObjectKey); err != nil {
		t.Fatal(err)
	}
	report2, err := rec.Reconcile(ctx, recovery.ReconcileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report2.QuarantinedObjects) != 1 || report2.QuarantinedObjects[0] != "obj-1" {
		t.Fatalf("expected obj-1 quarantined, got %v", report2.QuarantinedObjects)
	}

	journal, err := cat.ListJournalByObject(ctx, "obj-1")
	if err != nil {
		t.Fatal(err)
	}
	foundQuarantine := false
	for _, j := range journal {
		if j.OpType == catalog.OpQuarantine {
			foundQuarantine = true
		}
	}
	if !foundQuarantine {
		t.Fatal("expected QUARANTINE entry in operation_journal")
	}
}
