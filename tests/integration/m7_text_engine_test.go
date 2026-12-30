package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"iris/internal/catalog"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/gateway"
	"iris/internal/storage"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestM7DictionaryProvenanceAndTamperRejection(t *testing.T) {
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
	gw.SetManifestHMACKey([]byte("m7-dict-provenance-hmac-key-2026"))

	// Train and register an immutable Zstd dictionary for JSON events.
	var samples [][]byte
	for i := 0; i < 64; i++ {
		samples = append(samples, []byte(fmt.Sprintf(`{"ts":"2026-12-15T10:%02d:%02dZ","service":"iris-edge","region":"us-east-1","method":"PUT","bucket":"corp-logs","seq":%d,"status":201}`, i%60, (i*7)%60, i)))
	}
	dictBytes, err := zstdcodec.BuildDictionary(1001, samples, "default")
	if err != nil {
		t.Fatalf("BuildDictionary: %v", err)
	}

	dictRec, err := gw.RegisterDictionary(ctx, "json", "1.0.0", dictBytes)
	if err != nil {
		t.Fatalf("RegisterDictionary: %v", err)
	}

	// Upload structured JSON synchronously; Gateway uses registered dictionary & records DictionaryDeps in manifest.
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString(fmt.Sprintf(`{"service":"iris-edge","region":"us-east-1","method":"PUT","bucket":"corp-logs","seq":%d,"status":201}`, 5000+i))
		sb.WriteByte('\n')
	}
	orig := []byte(sb.String())
	origSum := sha256.Sum256(orig)
	wantSHA := hex.EncodeToString(origSum[:])

	uploaded, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "events.json",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(orig),
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	rep := uploaded.ActiveRepresentation
	if rep.Engine != "text" || rep.Codec != "zstd" || rep.EncoderParameters["dict_id"] != dictRec.ID {
		t.Fatalf("expected dict-bound text/zstd representation referencing %s, got %+v", dictRec.ID, rep)
	}
	if rep.ReconstructedSHA256 != wantSHA {
		t.Fatalf("reconstructed SHA mismatch")
	}

	// Signed manifest must persist exact DictionaryDeps provenance
	m, err := gw.VerifyStoredManifest(ctx, rep.ManifestKey)
	if err != nil {
		t.Fatalf("VerifyStoredManifest: %v", err)
	}
	if len(m.Pipeline) != 1 || len(m.Pipeline[0].DictionaryDeps) != 1 || m.Pipeline[0].DictionaryDeps[0].SHA256 != dictRec.SHA256 {
		t.Fatalf("expected DictionaryDeps inside manifest pipeline stage, got %+v", m.Pipeline)
	}

	// Clean download restores byte-exact JSON
	var restored bytes.Buffer
	if _, err := gw.Download(ctx, uploaded.LogicalObject.ID, &restored); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if !bytes.Equal(restored.Bytes(), orig) {
		t.Fatal("dictionary-backed download mismatch")
	}

	// Tamper stored dictionary bytes on disk -> retrieval MUST fail verification loudly
	dictPath := filepath.Join(objDir, filepath.FromSlash(dictRec.StorageKey))
	tampered := append([]byte(nil), dictBytes...)
	tampered[len(tampered)-1] ^= 0xFF
	if err := os.WriteFile(dictPath, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	var failBuf bytes.Buffer
	if _, err := gw.Download(ctx, uploaded.LogicalObject.ID, &failBuf); err == nil {
		t.Fatal("expected tampered dictionary on disk to fail download SHA-256 verification")
	}
}
