package catalog_test

import (
	"context"
	"errors"
	"iris/internal/catalog"
	"iris/internal/manifest"
	"path/filepath"
	"testing"
	"time"
)

func TestCatalogCommitLookupAndConstraints(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "iris_test.db")

	cat, err := catalog.Open(dbPath)
	if err != nil {
		t.Fatalf("open catalog: %v", err)
	}
	defer cat.Close()

	now := time.Now().UTC()
	obj1 := manifest.LogicalObject{
		ID:               "obj-1",
		LogicalKey:       "docs/report.pdf",
		OriginalFilename: "report.pdf",
		ContentType:      "application/pdf",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	rep1 := manifest.Representation{
		ID:                  "rep-1",
		LogicalObjectID:     "obj-1",
		Engine:              "identity",
		Codec:               "none",
		CodecVersion:        "1",
		EncoderParameters:   map[string]string{"mode": "identity"},
		OriginalSize:        1234,
		StoredSize:          1234,
		OriginalSHA256:      "abcd",
		StoredSHA256:        "abcd",
		ReconstructedSHA256: "abcd",
		State:               manifest.StateActive,
		PhysicalObjectKey:   "objects/obj-1/rep-1/identity.bin",
		ManifestKey:         "manifests/obj-1/rep-1.json",
		CreatedAt:           now,
	}

	if err := cat.CommitIdentityObject(ctx, obj1, rep1); err != nil {
		t.Fatalf("commit obj1: %v", err)
	}

	// Duplicate logical_key must fail with ErrDuplicateKey
	objDup := obj1
	objDup.ID = "obj-2"
	repDup := rep1
	repDup.ID = "rep-2"
	repDup.LogicalObjectID = "obj-2"
	err = cat.CommitIdentityObject(ctx, objDup, repDup)
	if !errors.Is(err, catalog.ErrDuplicateKey) {
		t.Fatalf("expected ErrDuplicateKey, got %v", err)
	}

	// Same filename with different logical_key must succeed
	obj2 := obj1
	obj2.ID = "obj-2"
	obj2.LogicalKey = "archive/report.pdf"
	rep2 := rep1
	rep2.ID = "rep-2"
	rep2.LogicalObjectID = "obj-2"
	rep2.PhysicalObjectKey = "objects/obj-2/rep-2/identity.bin"
	if err := cat.CommitIdentityObject(ctx, obj2, rep2); err != nil {
		t.Fatalf("commit obj2 with same filename: %v", err)
	}

	got, err := cat.GetObjectWithActive(ctx, "obj-1")
	if err != nil {
		t.Fatalf("GetObjectWithActive: %v", err)
	}
	if got.LogicalObject.ActiveRepresentationID != "rep-1" || got.LogicalObject.Generation != 1 || got.ActiveRepresentation.OriginalSize != 1234 {
		t.Fatalf("unexpected summary: %+v", got)
	}

	items, err := cat.ListObjects(ctx)
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 objects, got %d", len(items))
	}
}

func TestCatalogCompositeFKGenerationCASAndBackupRestore(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "main.db")

	cat, err := catalog.Open(dbPath)
	if err != nil {
		t.Fatalf("open catalog: %v", err)
	}

	now := time.Now().UTC()
	for _, id := range []string{"obj-A", "obj-B"} {
		obj := manifest.LogicalObject{
			ID:               id,
			LogicalKey:       "key/" + id,
			OriginalFilename: id + ".txt",
			ContentType:      "text/plain",
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		rep := manifest.Representation{
			ID:                  "rep-" + id,
			LogicalObjectID:     id,
			Engine:              "identity",
			Codec:               "none",
			CodecVersion:        "1",
			OriginalSize:        500,
			StoredSize:          500,
			OriginalSHA256:      "sha-" + id,
			StoredSHA256:        "sha-" + id,
			ReconstructedSHA256: "sha-" + id,
			State:               manifest.StateActive,
			PhysicalObjectKey:   "objects/" + id + "/identity.bin",
			ManifestKey:         "manifests/" + id + "/identity.json",
			CreatedAt:           now,
		}
		if err := cat.CommitIdentityObject(ctx, obj, rep); err != nil {
			t.Fatalf("commit %s: %v", id, err)
		}
	}

	// 1. Cross-object active_representation_id corruption must be rejected by composite FK / trigger
	if err := cat.ExecRawForTest(ctx, "UPDATE logical_objects SET active_representation_id = 'rep-obj-B' WHERE id = 'obj-A'"); err == nil {
		t.Fatal("expected composite FK/trigger to reject cross-object active pointer")
	}

	// 2. Physical identity immutability trigger rejects overwriting physical_object_key
	if err := cat.ExecRawForTest(ctx, "UPDATE representations SET physical_object_key = 'evil/key' WHERE id = 'rep-obj-A'"); err == nil {
		t.Fatal("expected immutability trigger to reject overwriting physical_object_key")
	}

	// 3. Stale generation CAS rejected
	cand := manifest.Representation{
		ID:                  "rep-obj-A-zstd",
		LogicalObjectID:     "obj-A",
		Engine:              "text",
		Codec:               "zstd",
		CodecVersion:        "v1",
		OriginalSize:        500,
		StoredSize:          120,
		OriginalSHA256:      "sha-obj-A",
		StoredSHA256:        "zsha-obj-A",
		ReconstructedSHA256: "sha-obj-A",
		State:               manifest.StateActive,
		PhysicalObjectKey:   "objects/obj-A/zstd.bin",
		ManifestKey:         "manifests/obj-A/zstd.json",
		CreatedAt:           now,
	}
	if err := cat.ActivateCandidateWithCAS(ctx, 99, cand); !errors.Is(err, catalog.ErrGenerationMismatch) {
		t.Fatalf("expected ErrGenerationMismatch for stale generation 99, got %v", err)
	}

	// Valid generation=1 CAS succeeds and bumps generation to 2
	if err := cat.ActivateCandidateWithCAS(ctx, 1, cand); err != nil {
		t.Fatalf("ActivateCandidateWithCAS(1): %v", err)
	}
	gotA, err := cat.GetObjectWithActive(ctx, "obj-A")
	if err != nil {
		t.Fatal(err)
	}
	if gotA.LogicalObject.Generation != 2 || gotA.ActiveRepresentation.ID != "rep-obj-A-zstd" {
		t.Fatalf("unexpected post-CAS state: gen=%d active=%s", gotA.LogicalObject.Generation, gotA.ActiveRepresentation.ID)
	}

	// 4. Invalid state transition (superseded -> active) and pointing active_representation_id to non-active rejected
	if err := cat.ExecRawForTest(ctx, "UPDATE representations SET state = 'active' WHERE id = 'rep-obj-A'"); err == nil {
		t.Fatal("expected trigger to reject superseded -> active state transition")
	}
	if err := cat.ExecRawForTest(ctx, "UPDATE logical_objects SET active_representation_id = 'rep-obj-A' WHERE id = 'obj-A'"); err == nil {
		t.Fatal("expected trigger to reject pointing to superseded representation")
	}

	// 5. Backup & Restore preserves all objects, representations, and generations
	backupPath := filepath.Join(tmp, "backups", "iris_backup.db")
	if err := cat.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	_ = cat.Close()

	restoredPath := filepath.Join(tmp, "restored.db")
	if err := catalog.RestoreFromBackup(ctx, backupPath, restoredPath); err != nil {
		t.Fatalf("RestoreFromBackup: %v", err)
	}
	restoredCat, err := catalog.Open(restoredPath)
	if err != nil {
		t.Fatalf("open restored catalog: %v", err)
	}
	defer restoredCat.Close()

	restoredA, err := restoredCat.GetObjectWithActive(ctx, "obj-A")
	if err != nil {
		t.Fatal(err)
	}
	if restoredA.LogicalObject.Generation != 2 || restoredA.ActiveRepresentation.ID != "rep-obj-A-zstd" {
		t.Fatalf("restored catalog state mismatch: %+v", restoredA)
	}
}
