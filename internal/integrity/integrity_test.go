package integrity_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"iris/internal/integrity"
	"iris/internal/storage"
	"testing"
)

func TestCountingHasherAndVerifyCopy(t *testing.T) {
	payload := []byte("IRIS lossless identity byte-exact verification payload\n\x00\xff")
	sum := sha256.Sum256(payload)
	expectedSHA := hex.EncodeToString(sum[:])

	ch := integrity.NewCountingHasher(bytes.NewReader(payload))
	var out bytes.Buffer
	n, gotSHA, err := integrity.VerifyCopy(&out, ch, int64(len(payload)), expectedSHA)
	if err != nil {
		t.Fatalf("VerifyCopy failed: %v", err)
	}
	if n != int64(len(payload)) || ch.BytesRead() != int64(len(payload)) {
		t.Fatalf("byte count mismatch: copy=%d hasher=%d expected=%d", n, ch.BytesRead(), len(payload))
	}
	if ch.SumHex() != expectedSHA || gotSHA != expectedSHA {
		t.Fatalf("SHA-256 mismatch: ch=%s copy=%s expected=%s", ch.SumHex(), gotSHA, expectedSHA)
	}
	if !bytes.Equal(out.Bytes(), payload) {
		t.Fatal("copied bytes differ from original")
	}

	var badOut bytes.Buffer
	if _, _, err := integrity.VerifyCopy(&badOut, bytes.NewReader(payload), int64(len(payload)+1), expectedSHA); err == nil {
		t.Fatal("expected size mismatch error, got nil")
	}
	if _, _, err := integrity.VerifyCopy(&badOut, bytes.NewReader(payload), int64(len(payload)), "0000"); err == nil {
		t.Fatal("expected sha256 mismatch error, got nil")
	}
}

func TestIntegrityServiceVerifyStoredObjectAndReader(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := integrity.NewService()

	orig := []byte("shared integrity service test payload 0123456789")
	origSum := sha256.Sum256(orig)
	origSHA := hex.EncodeToString(origSum[:])

	if _, err := store.PutStream(ctx, "obj/id.bin", bytes.NewReader(orig), int64(len(orig)), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}

	ev, err := svc.VerifyStoredObject(ctx, store, "obj/id.bin", int64(len(orig)), origSHA)
	if err != nil {
		t.Fatalf("VerifyStoredObject: %v", err)
	}
	if ev.StoredSHA256 != origSHA || ev.ReconstructedSHA256 != origSHA || ev.StoredSize != int64(len(orig)) {
		t.Fatalf("unexpected evidence: %+v", ev)
	}

	// Wrong expected SHA must fail
	if _, err := svc.VerifyStoredObject(ctx, store, "obj/id.bin", int64(len(orig)), "deadbeef"); err == nil {
		t.Fatal("expected SHA mismatch error, got nil")
	}

	// NewVerifyingReader detects corruption
	rc, _, err := store.GetStream(ctx, "obj/id.bin")
	if err != nil {
		t.Fatal(err)
	}
	vrc := svc.NewVerifyingReader(rc, int64(len(orig)), "deadbeef", nil)
	_, readErr := io.ReadAll(vrc)
	_ = vrc.Close()
	if readErr == nil {
		t.Fatal("expected NewVerifyingReader to fail on wrong SHA-256")
	}

	// VerifyCandidate with identity decode pass
	candEv, err := svc.VerifyCandidate(ctx, store, "obj/id.bin", int64(len(orig)), origSHA, int64(len(orig)), origSHA, func(_ context.Context, src io.Reader, dst io.Writer) error {
		_, err := io.Copy(dst, src)
		return err
	})
	if err != nil {
		t.Fatalf("VerifyCandidate: %v", err)
	}
	if candEv.ReconstructedSHA256 != origSHA {
		t.Fatalf("VerifyCandidate SHA mismatch: %s", candEv.ReconstructedSHA256)
	}
}
