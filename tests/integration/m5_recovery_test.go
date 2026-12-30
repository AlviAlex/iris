package integration_test

import (
	"bytes"
	"context"
	"io"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"strings"
	"testing"
)

func TestM5ReadLeaseProtectsConcurrentDeleteAndJournalTracksLifecycle(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	objDir := filepath.Join(tmp, "objects")

	store, err := storage.NewLocalStore(objDir)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(store, cat)
	payload := []byte(strings.Repeat("IRIS M5 read-lease concurrent deletion safety test.\n", 80))

	summary, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "leased.txt",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(payload),
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	activePhysKey := summary.ActiveRepresentation.PhysicalObjectKey

	// 1. Open active download stream (acquires read lease)
	_, rc, err := gw.OpenDownload(ctx, summary.LogicalObject.ID)
	if err != nil {
		t.Fatalf("OpenDownload: %v", err)
	}

	// 2. Delete logical object while download stream is still open!
	if _, err := gw.DeleteObject(ctx, summary.LogicalObject.ID); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}

	// Physical object for active read MUST NOT be deleted yet while read lease is active
	if _, err := store.Stat(ctx, activePhysKey); err != nil {
		t.Fatalf("physical object deleted prematurely while read lease was active: %v", err)
	}

	// Running GC while read lease is still open must also skip the leased key
	gcWhileOpen, err := gw.CollectGarbage(ctx)
	if err != nil {
		t.Fatalf("CollectGarbage while open: %v", err)
	}
	if len(gcWhileOpen) != 0 {
		t.Fatalf("GC deleted key despite active read lease: %v", gcWhileOpen)
	}

	// 3. Finish reading full original payload from already-opened stream
	gotBytes, err := io.ReadAll(rc)
	_ = rc.Close() // releases read lease
	if err != nil {
		t.Fatalf("ReadAll during concurrent delete: %v", err)
	}
	if !bytes.Equal(gotBytes, payload) {
		t.Fatal("downloaded bytes during concurrent delete differ from original")
	}

	// 4. Now that read lease is released, GC safely deletes the deferred physical object
	gcAfterClose, err := gw.CollectGarbage(ctx)
	if err != nil {
		t.Fatalf("CollectGarbage after close: %v", err)
	}
	if len(gcAfterClose) != 1 || gcAfterClose[0] != activePhysKey {
		t.Fatalf("expected GC to delete %q after lease release, got %v", activePhysKey, gcAfterClose)
	}

	// 5. Journal recorded UPLOAD_COMMIT, CANDIDATE_ACTIVATE, OBJECT_DELETE, and GC_DELETE
	entries, err := gw.ListJournal(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[catalog.JournalOpType]bool)
	for _, e := range entries {
		seen[e.OpType] = true
	}
	for _, want := range []catalog.JournalOpType{
		catalog.OpUploadCommit,
		catalog.OpCandidateActivate,
		catalog.OpObjectDelete,
		catalog.OpGCDelete,
	} {
		if !seen[want] {
			t.Errorf("missing expected journal operation %s", want)
		}
	}
}

